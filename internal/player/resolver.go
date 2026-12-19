package player

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
)

const (
	streamCacheTTL             = 90 * time.Minute
	streamCacheVersion         = 4
	maxStreamDiskEntries       = 200
	streamResolveLimit         = 16 * time.Second
	fastVisionOSAttemptTimeout = 6500 * time.Millisecond
	visitorDataTTL             = 2 * time.Hour
	defaultPrefetchLimit       = 4
	maxPrefetchLimit           = 8
	defaultInnerTubePlayerURL  = "https://www.youtube.com/youtubei/v1/player?prettyPrint=false"
	defaultInnerTubeGuideURL   = "https://www.youtube.com/youtubei/v1/guide?prettyPrint=false"
	visionOSUserAgent          = "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15"
	androidVRUserAgent         = "com.google.android.apps.youtube.vr.oculus/1.60.19 (Linux; U; Android 12L; eureka-user Build/SQ3A.220605.009.A1) gzip"
	iosPlayerUserAgent         = "com.google.ios.youtube/20.10.4 (iPhone16,2; U; CPU iOS 18_3_2 like Mac OS X;)"
	fastVisionOSExtractorArgs  = "youtube:player_client=visionos,web_embedded"
)

// ResolvedStream holds pre-resolved direct CDN or HLS stream URLs from InnerTube or yt-dlp.
type ResolvedStream struct {
	VideoURL      string    `json:"video_url,omitempty"`
	AudioURL      string    `json:"audio_url,omitempty"`
	Title         string    `json:"title,omitempty"`
	LoudnessDB    float64   `json:"loudness_db,omitempty"`
	HasLoudnessDB bool      `json:"has_loudness_db,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type persistedStreamCache struct {
	Version     int                       `json:"version"`
	Quality     int                       `json:"quality"`
	VisitorData string                    `json:"visitor_data,omitempty"`
	VisitorExp  time.Time                 `json:"visitor_exp,omitempty"`
	Video       map[string]ResolvedStream `json:"video,omitempty"`
	Audio       map[string]ResolvedStream `json:"audio,omitempty"`
}

// StreamResolver asynchronously pre-resolves direct stream URLs for selected
// videos so playback starts near-instantly without sacrificing HD quality.
type StreamResolver struct {
	ytdlpBin        string
	cookieJar       string
	extraArgs       []string
	lang            string
	quality         int
	audioOnly       bool
	prefetchLimit   int
	diskCachePath   string
	hlsCacheDir     string
	generation      uint64
	genCtx          context.Context
	genCancel       context.CancelFunc
	enableInnerTube bool
	innerTubeURL    string
	guideURL        string
	httpClient      *http.Client

	visitorMu      sync.Mutex
	visitorData    string
	visitorExp     time.Time
	visitorRetryAt time.Time

	mu               sync.RWMutex
	cache            map[string]ResolvedStream
	audioCache       map[string]ResolvedStream
	castCache        map[string]ResolvedStream
	inFlight         map[string]bool
	inFlightCh       map[string]chan struct{}
	inFlightAudio    map[string]bool
	promoted         map[string]bool
	promotedCh       map[string]chan struct{}
	interactiveCount int
	interactiveIdle  chan struct{}
	sem              chan struct{}
}

// NewStreamResolver constructs a StreamResolver bounded to 4 concurrent background lookups.
// Call EnableInnerTube (or SetInnerTubeEndpoint in tests) to activate the sub-second pure-Go
// VISIONOS HLS fast path over pooled HTTP/2 connections.
func NewStreamResolver(ytdlpBin string, quality int) *StreamResolver {
	if ytdlpBin == "" {
		ytdlpBin = "yt-dlp"
	}
	genCtx, genCancel := context.WithCancel(context.Background())
	return &StreamResolver{
		ytdlpBin:        ytdlpBin,
		quality:         quality,
		prefetchLimit:   defaultPrefetchLimit,
		genCtx:          genCtx,
		genCancel:       genCancel,
		enableInnerTube: false,
		innerTubeURL:    defaultInnerTubePlayerURL,
		guideURL:        defaultInnerTubeGuideURL,
		httpClient:      innertube.DefaultClient(),
		cache:           make(map[string]ResolvedStream),
		audioCache:      make(map[string]ResolvedStream),
		inFlight:        make(map[string]bool),
		inFlightCh:      make(map[string]chan struct{}),
		inFlightAudio:   make(map[string]bool),
		promoted:        make(map[string]bool),
		promotedCh:      make(map[string]chan struct{}),
		sem:             make(chan struct{}, defaultPrefetchLimit),
	}
}

func isUsableStreamTarget(target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return true
	}
	info, err := os.Stat(trimmed)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return false
	}
	if strings.HasSuffix(strings.ToLower(trimmed), ".m3u8") {
		return isUsableLocalM3U8(trimmed)
	}
	return true
}

func isUsableLocalM3U8(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil || len(raw) == 0 {
		return false
	}
	checked := 0
	for _, line := range strings.Split(string(raw), "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "#") {
			continue
		}
		checked++
		if !strings.HasPrefix(tr, "http://") && !strings.HasPrefix(tr, "https://") {
			info, serr := os.Stat(tr)
			if serr != nil || info.IsDir() || info.Size() <= 0 {
				return false
			}
		}
		if checked >= 4 {
			break
		}
	}
	return checked > 0
}

func isUsableResolvedStream(st ResolvedStream, now time.Time) bool {
	if !now.Before(st.ExpiresAt) {
		return false
	}
	if st.VideoURL == "" && st.AudioURL == "" {
		return false
	}
	if st.VideoURL != "" && !isUsableStreamTarget(st.VideoURL) {
		return false
	}
	if st.AudioURL != "" && !isUsableStreamTarget(st.AudioURL) {
		return false
	}
	return true
}

// SetDiskCachePath enables lightweight JSON persistence of resolved stream URLs
// across restarts, loading any unexpired entries from path immediately.
func (r *StreamResolver) SetDiskCachePath(path string) {
	if r == nil {
		return
	}
	trimmed := strings.TrimSpace(path)
	hlsDir := ""
	if trimmed != "" {
		hlsDir = filepath.Join(filepath.Dir(trimmed), "hls")
	}
	r.mu.Lock()
	r.diskCachePath = trimmed
	r.hlsCacheDir = hlsDir
	q := r.quality
	r.mu.Unlock()
	if trimmed == "" {
		return
	}
	raw, err := os.ReadFile(trimmed)
	if err != nil || len(raw) == 0 {
		return
	}
	var loaded persistedStreamCache
	if err := json.Unmarshal(raw, &loaded); err != nil || loaded.Version != streamCacheVersion {
		return
	}
	now := time.Now()
	if loaded.VisitorData != "" && now.Before(loaded.VisitorExp) {
		r.visitorMu.Lock()
		if r.visitorData == "" {
			r.visitorData = loaded.VisitorData
			r.visitorExp = loaded.VisitorExp
		}
		r.visitorMu.Unlock()
	}
	r.mu.Lock()
	for id, st := range loaded.Audio {
		if isUsableResolvedStream(st, now) {
			if _, exists := r.audioCache[id]; !exists {
				r.audioCache[id] = st
			}
		}
	}
	if loaded.Quality == q {
		for id, st := range loaded.Video {
			if st.VideoURL != "" && isUsableResolvedStream(st, now) {
				if _, exists := r.cache[id]; !exists {
					r.cache[id] = st
				}
			}
		}
	}
	r.mu.Unlock()
}

func (r *StreamResolver) persistDiskCache() {
	if r == nil {
		return
	}
	r.visitorMu.Lock()
	vd := r.visitorData
	vdExp := r.visitorExp
	r.visitorMu.Unlock()

	r.mu.RLock()
	path := r.diskCachePath
	if path == "" {
		r.mu.RUnlock()
		return
	}
	now := time.Now()
	snap := persistedStreamCache{
		Version: streamCacheVersion,
		Quality: r.quality,
		Video:   make(map[string]ResolvedStream),
		Audio:   make(map[string]ResolvedStream),
	}
	if vd != "" && now.Before(vdExp) {
		snap.VisitorData = vd
		snap.VisitorExp = vdExp
	}
	for id, st := range r.audioCache {
		if now.Before(st.ExpiresAt) && len(snap.Audio) < maxStreamDiskEntries {
			snap.Audio[id] = st
		}
	}
	for id, st := range r.cache {
		if now.Before(st.ExpiresAt) && len(snap.Video) < maxStreamDiskEntries {
			snap.Video[id] = st
		}
	}
	r.mu.RUnlock()

	_ = writeJSONAtomic(path, snap)
}

// EnableInnerTube activates the sub-second pure-Go VISIONOS InnerTube HLS fast path
// and warms up a session visitorData token in the background.
func (r *StreamResolver) EnableInnerTube() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.innerTubeURL == "" {
		r.innerTubeURL = defaultInnerTubePlayerURL
	}
	if r.guideURL == "" {
		r.guideURL = defaultInnerTubeGuideURL
	}
	r.enableInnerTube = true
	genCtx := r.genCtx
	r.mu.Unlock()

	go func() {
		ctx := genCtx
		if ctx == nil {
			ctx = context.Background()
		}
		warmCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		_ = r.getVisitorData(warmCtx, false)
	}()
}

// SetInnerTubeEndpoint overrides the InnerTube player endpoint (for tests) and enables InnerTube fast path.
func (r *StreamResolver) SetInnerTubeEndpoint(rawURL string) {
	if r == nil {
		return
	}
	trimmed := strings.TrimSpace(rawURL)
	guide := defaultInnerTubeGuideURL
	if trimmed != "" && !strings.Contains(trimmed, "youtube.com") {
		base := strings.TrimSuffix(trimmed, "/")
		base = strings.TrimSuffix(base, "/player")
		guide = base + "/guide"
	}
	r.mu.Lock()
	r.innerTubeURL = trimmed
	r.guideURL = guide
	r.enableInnerTube = trimmed != ""
	r.mu.Unlock()
}

// SetCookieJar sets the Netscape cookie jar path passed to yt-dlp when non-empty and valid.
func (r *StreamResolver) SetCookieJar(path string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.cookieJar = path
	r.mu.Unlock()
}

// SetExtraArgs configures extra yt-dlp CLI arguments.
func (r *StreamResolver) SetExtraArgs(args []string) {
	if r == nil {
		return
	}
	var copied []string
	if len(args) > 0 {
		copied = make([]string, 0, len(args))
		for _, a := range args {
			if trimmed := strings.TrimSpace(a); trimmed != "" {
				copied = append(copied, trimmed)
			}
		}
	}
	r.mu.Lock()
	r.extraArgs = copied
	r.mu.Unlock()
}

// SetLang configures the preferred language ("es" or "en") for InnerTube requests and fallback audio tie-breaking.
func (r *StreamResolver) SetLang(lang string) {
	if r == nil {
		return
	}
	norm := innertube.NormalizeLang(lang)
	r.mu.Lock()
	r.lang = norm
	r.mu.Unlock()
}

func (r *StreamResolver) resolvedLang() string {
	if r == nil {
		return "es"
	}
	r.mu.RLock()
	l := r.lang
	r.mu.RUnlock()
	return innertube.NormalizeLang(l)
}

// SetPrefetchLimit configures the maximum concurrent background Prefetch lookups (0 disables Prefetch).
func (r *StreamResolver) SetPrefetchLimit(n int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 {
		r.prefetchLimit = 0
		return
	}
	limit := min(n, maxPrefetchLimit)
	r.prefetchLimit = limit
	if cap(r.sem) != limit {
		r.sem = make(chan struct{}, limit)
	}
}

func (r *StreamResolver) resetGenerationLocked() {
	r.generation++
	if r.genCancel != nil {
		r.genCancel()
	}
	r.genCtx, r.genCancel = context.WithCancel(context.Background())
	r.inFlight = make(map[string]bool)
	r.inFlightCh = make(map[string]chan struct{})
	r.inFlightAudio = make(map[string]bool)
	r.promoted = make(map[string]bool)
	r.promotedCh = make(map[string]chan struct{})
}

func (r *StreamResolver) beginInteractiveLocked() {
	r.interactiveCount++
	if r.interactiveIdle == nil {
		r.interactiveIdle = make(chan struct{})
	}
}

func (r *StreamResolver) endInteractiveLocked() {
	if r.interactiveCount > 0 {
		r.interactiveCount--
	}
	if r.interactiveCount == 0 && r.interactiveIdle != nil {
		close(r.interactiveIdle)
		r.interactiveIdle = nil
	}
}

// SetYTDLPBin updates the yt-dlp binary path when non-empty.
func (r *StreamResolver) SetYTDLPBin(bin string) {
	if r == nil || bin == "" {
		return
	}
	r.mu.Lock()
	r.ytdlpBin = bin
	r.mu.Unlock()
}

// SetQuality updates the target max height (0 = best available) and clears stale cache.
func (r *StreamResolver) SetQuality(quality int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.quality = quality
	r.cache = make(map[string]ResolvedStream)
	r.resetGenerationLocked()
	r.mu.Unlock()
}

// SetAudioOnly configures whether background Prefetch resolves audio-only streams.
func (r *StreamResolver) SetAudioOnly(audioOnly bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.audioOnly != audioOnly {
		r.audioOnly = audioOnly
		r.resetGenerationLocked()
	}
	r.mu.Unlock()
}

// GetCached returns a valid cached stream resolution in 0ms if available.
func (r *StreamResolver) GetCached(videoID string) (ResolvedStream, bool) {
	return r.GetCachedForMode(videoID, false)
}

// GetCachedForMode returns a valid cached stream resolution for audio-only or video mode.
func (r *StreamResolver) GetCachedForMode(videoID string, audioOnly bool) (ResolvedStream, bool) {
	if r == nil || videoID == "" {
		return ResolvedStream{}, false
	}
	r.mu.RLock()
	m := r.cache
	if audioOnly {
		m = r.audioCache
	}
	st, ok := m[videoID]
	r.mu.RUnlock()
	if !ok || !isUsableResolvedStream(st, time.Now()) {
		return ResolvedStream{}, false
	}
	return st, true
}

// Invalidate removes videoID from both video and audio stream caches so a
// rejected or expired direct CDN URL is never reused.
func (r *StreamResolver) Invalidate(videoID string) {
	if r == nil {
		return
	}
	if seed := model.MixSeedVideoID(videoID); seed != "" {
		videoID = seed
	}
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return
	}
	r.mu.Lock()
	delete(r.cache, videoID)
	delete(r.audioCache, videoID)
	hasDisk := r.diskCachePath != ""
	hlsDir := r.hlsCacheDir
	r.mu.Unlock()
	if hlsDir != "" {
		if safeID := sanitizeCacheVideoID(videoID); safeID != "" {
			if matches, err := filepath.Glob(filepath.Join(hlsDir, safeID+"-*.m3u8")); err == nil {
				for _, m := range matches {
					_ = os.Remove(m)
				}
			}
		}
	}
	if hasDisk {
		r.persistDiskCache()
	}
}

// ResolveForCast resolves a stream optimized for DLNA/TV casting:
// audio-only uses the normal cached audio path, while video caps resolution at
// maxHeight (defaulting to 1080p when 0 or >1080) so InnerTube HLS selects
// H.264 (avc1) + AAC instead of 4K VP9 for zero-CPU MPEG-TS remuxing on Samsung TVs.
func (r *StreamResolver) ResolveForCast(ctx context.Context, videoID string, audioOnly bool, maxHeight int) (ResolvedStream, bool) {
	if r == nil {
		return ResolvedStream{}, false
	}
	if audioOnly {
		return r.WaitOrGetForMode(ctx, videoID, true, 12*time.Second)
	}
	if maxHeight <= 0 {
		maxHeight = 720
	} else if maxHeight > 1080 {
		maxHeight = 1080
	}
	r.mu.RLock()
	hc := r.httpClient
	endpoint := r.innerTubeURL
	enabled := r.enableInnerTube
	curQuality := r.quality
	cachedMain, hitMain := r.cache[videoID]
	r.mu.RUnlock()
	now := time.Now()
	if hitMain && curQuality > 0 && curQuality <= maxHeight && isUsableResolvedStream(cachedMain, now) {
		return cachedMain, true
	}
	if enabled && hc != nil && endpoint != "" {
		cacheKey := fmt.Sprintf("%s:%d", videoID, maxHeight)
		r.mu.RLock()
		cached, hit := r.castCache[cacheKey]
		r.mu.RUnlock()
		if hit && isUsableResolvedStream(cached, now) {
			return cached, true
		}
		if st, ok := r.resolveViaInnerTube(ctx, hc, endpoint, videoID, false, maxHeight); ok && (st.VideoURL != "" || st.AudioURL != "") {
			r.mu.Lock()
			if r.castCache == nil {
				r.castCache = make(map[string]ResolvedStream)
			}
			r.castCache[cacheKey] = st
			r.mu.Unlock()
			return st, true
		}
	}
	return r.WaitOrGetForMode(ctx, videoID, false, 12*time.Second)
}

// WaitOrGet returns a cached stream for videoID, or waits up to maxWait for an
// active in-flight Prefetch of the same video (or Mix seed) to complete.
func (r *StreamResolver) WaitOrGet(ctx context.Context, videoID string, maxWait time.Duration) (ResolvedStream, bool) {
	return r.WaitOrGetForMode(ctx, videoID, false, maxWait)
}

// WaitOrGetForMode returns a cached or resolved stream matching audioOnly mode.
// Interactive playback lookups coalesce in-flight resolutions and run on a
// priority lane decoupled from maxWait while pausing new background Prefetches.
func (r *StreamResolver) WaitOrGetForMode(ctx context.Context, videoID string, audioOnly bool, maxWait time.Duration) (ResolvedStream, bool) {
	if r == nil || videoID == "" {
		return ResolvedStream{}, false
	}
	if seed := model.MixSeedVideoID(videoID); seed != "" {
		videoID = seed
	}
	if st, ok := r.GetCachedForMode(videoID, audioOnly); ok {
		return st, true
	}
	if maxWait <= 0 {
		return ResolvedStream{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	targetMap := r.cache
	if audioOnly {
		targetMap = r.audioCache
	}
	if cached, ok := targetMap[videoID]; ok && isUsableResolvedStream(cached, time.Now()) {
		r.mu.Unlock()
		return cached, true
	}

	generation := r.generation
	genCtx := r.genCtx
	if genCtx == nil {
		genCtx, r.genCancel = context.WithCancel(context.Background())
		r.genCtx = genCtx
	}

	if ch, ok := r.inFlightCh[videoID]; ok && r.inFlightAudio[videoID] == audioOnly {
		r.promoted[videoID] = true
		if pch, pok := r.promotedCh[videoID]; pok {
			close(pch)
			delete(r.promotedCh, videoID)
		}
		r.beginInteractiveLocked()
		r.mu.Unlock()

		defer func() {
			r.mu.Lock()
			r.endInteractiveLocked()
			r.mu.Unlock()
		}()

		timer := time.NewTimer(maxWait)
		defer timer.Stop()

		select {
		case <-ch:
			return r.GetCachedForMode(videoID, audioOnly)
		case <-timer.C:
			return ResolvedStream{}, false
		case <-ctx.Done():
			return ResolvedStream{}, false
		case <-genCtx.Done():
			return ResolvedStream{}, false
		}
	}

	done := make(chan struct{})
	r.inFlight[videoID] = true
	r.inFlightCh[videoID] = done
	r.inFlightAudio[videoID] = audioOnly
	r.promoted[videoID] = true
	r.beginInteractiveLocked()
	r.mu.Unlock()

	go func() {
		defer func() {
			r.mu.Lock()
			if r.generation == generation && r.inFlightCh[videoID] == done {
				delete(r.inFlight, videoID)
				delete(r.inFlightCh, videoID)
				delete(r.inFlightAudio, videoID)
				delete(r.promoted, videoID)
				delete(r.promotedCh, videoID)
			}
			r.mu.Unlock()
			close(done)
		}()

		lookupCtx, cancel := context.WithTimeout(genCtx, streamResolveLimit)
		defer cancel()

		st, resolved := r.resolveForMode(lookupCtx, videoID, audioOnly)
		if !resolved {
			return
		}
		r.mu.Lock()
		saved := false
		if generation == r.generation {
			if audioOnly {
				if r.audioCache == nil {
					r.audioCache = make(map[string]ResolvedStream)
				}
				r.audioCache[videoID] = st
			} else {
				if r.cache == nil {
					r.cache = make(map[string]ResolvedStream)
				}
				r.cache[videoID] = st
			}
			saved = r.diskCachePath != ""
		}
		r.mu.Unlock()
		if saved {
			r.persistDiskCache()
		}
	}()

	defer func() {
		r.mu.Lock()
		r.endInteractiveLocked()
		r.mu.Unlock()
	}()

	timer := time.NewTimer(maxWait)
	defer timer.Stop()

	select {
	case <-done:
		return r.GetCachedForMode(videoID, audioOnly)
	case <-timer.C:
		return ResolvedStream{}, false
	case <-ctx.Done():
		return ResolvedStream{}, false
	case <-genCtx.Done():
		return ResolvedStream{}, false
	}
}

// WaitForPrefetch waits up to maxWait for an already-queued background Prefetch
// without promoting it to interactive priority or spawning new subprocesses.
func (r *StreamResolver) WaitForPrefetch(ctx context.Context, videoID string, audioOnly bool, maxWait time.Duration) (ResolvedStream, bool) {
	if r == nil || videoID == "" {
		return ResolvedStream{}, false
	}
	if seed := model.MixSeedVideoID(videoID); seed != "" {
		videoID = seed
	}
	if st, ok := r.GetCachedForMode(videoID, audioOnly); ok {
		return st, true
	}
	if maxWait <= 0 {
		return ResolvedStream{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.RLock()
	ch, ok := r.inFlightCh[videoID]
	matches := r.inFlightAudio[videoID] == audioOnly
	genCtx := r.genCtx
	r.mu.RUnlock()
	if !ok || !matches {
		return r.GetCachedForMode(videoID, audioOnly)
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()

	if genCtx != nil {
		select {
		case <-ch:
			return r.GetCachedForMode(videoID, audioOnly)
		case <-timer.C:
			return ResolvedStream{}, false
		case <-ctx.Done():
			return ResolvedStream{}, false
		case <-genCtx.Done():
			return ResolvedStream{}, false
		}
	}
	select {
	case <-ch:
		return r.GetCachedForMode(videoID, audioOnly)
	case <-timer.C:
		return ResolvedStream{}, false
	case <-ctx.Done():
		return ResolvedStream{}, false
	}
}

// Prefetch resolves stream URLs for v in the background if not already cached or in flight.
func (r *StreamResolver) Prefetch(ctx context.Context, v model.Video) {
	r.prefetchInternal(ctx, v, nil)
}

// PrefetchForMode resolves stream URLs for v in the specified audioOnly mode in the background.
func (r *StreamResolver) PrefetchForMode(ctx context.Context, v model.Video, audioOnly bool) {
	r.prefetchInternal(ctx, v, &audioOnly)
}

func (r *StreamResolver) prefetchInternal(ctx context.Context, v model.Video, modeOverride *bool) {
	if r == nil || v.ID == "" {
		return
	}
	if seed := model.MixSeedVideoID(v.ID); seed != "" {
		v.ID = seed
		v.IsLive = false
	} else if v.IsLive || model.IsPlaylistID(v.ID) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	if r.prefetchLimit <= 0 {
		r.mu.Unlock()
		return
	}
	wantAudio := r.audioOnly
	if modeOverride != nil {
		wantAudio = *modeOverride
	}
	targetMap := r.cache
	if wantAudio {
		targetMap = r.audioCache
	}
	if cached, ok := targetMap[v.ID]; ok && isUsableResolvedStream(cached, time.Now()) {
		r.mu.Unlock()
		return
	}
	if r.inFlight[v.ID] && r.inFlightAudio[v.ID] == wantAudio {
		r.mu.Unlock()
		return
	}
	done := make(chan struct{})
	promCh := make(chan struct{})
	if r.inFlightAudio == nil {
		r.inFlightAudio = make(map[string]bool)
	}
	if r.promoted == nil {
		r.promoted = make(map[string]bool)
	}
	if r.promotedCh == nil {
		r.promotedCh = make(map[string]chan struct{})
	}
	if r.genCtx == nil {
		r.genCtx, r.genCancel = context.WithCancel(context.Background())
	}
	r.inFlight[v.ID] = true
	r.inFlightCh[v.ID] = done
	r.inFlightAudio[v.ID] = wantAudio
	r.promoted[v.ID] = false
	r.promotedCh[v.ID] = promCh
	generation := r.generation
	genCtx := r.genCtx
	sem := r.sem
	r.mu.Unlock()

	waitForInteractiveIdle := func() bool {
		for {
			r.mu.RLock()
			waitIdle := r.interactiveIdle
			isPromoted := r.promoted[v.ID]
			r.mu.RUnlock()
			if waitIdle == nil || isPromoted {
				return true
			}
			select {
			case <-waitIdle:
			case <-promCh:
				return true
			case <-ctx.Done():
				return false
			case <-genCtx.Done():
				return false
			}
		}
	}

	go func() {
		defer func() {
			r.mu.Lock()
			if r.generation == generation && r.inFlightCh[v.ID] == done {
				delete(r.inFlight, v.ID)
				delete(r.inFlightCh, v.ID)
				delete(r.inFlightAudio, v.ID)
				delete(r.promoted, v.ID)
				delete(r.promotedCh, v.ID)
			}
			r.mu.Unlock()
			close(done)
		}()

		if !waitForInteractiveIdle() {
			return
		}

		r.mu.RLock()
		isPromoted := r.promoted[v.ID]
		r.mu.RUnlock()

		if !isPromoted {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-promCh:
				isPromoted = true
			case <-ctx.Done():
				return
			case <-genCtx.Done():
				return
			}
			if !isPromoted && !waitForInteractiveIdle() {
				return
			}
		}

		r.mu.RLock()
		isPromoted = r.promoted[v.ID]
		r.mu.RUnlock()

		baseCtx := genCtx
		var stopCtxWatch func() bool
		var mergeCancel context.CancelFunc
		if !isPromoted && ctx != context.Background() && ctx != context.TODO() {
			if ctx.Err() != nil {
				return
			}
			baseCtx, mergeCancel = context.WithCancel(genCtx)
			stopCtxWatch = context.AfterFunc(ctx, mergeCancel)
		}
		if mergeCancel != nil {
			defer func() {
				if stopCtxWatch != nil {
					stopCtxWatch()
				}
				mergeCancel()
			}()
		}

		lookupCtx, cancel := context.WithTimeout(baseCtx, streamResolveLimit)
		defer cancel()

		st, ok := r.resolveForMode(lookupCtx, v.ID, wantAudio)
		if !ok {
			return
		}
		r.mu.Lock()
		saved := false
		if generation == r.generation {
			if wantAudio {
				if r.audioCache == nil {
					r.audioCache = make(map[string]ResolvedStream)
				}
				r.audioCache[v.ID] = st
			} else {
				if r.cache == nil {
					r.cache = make(map[string]ResolvedStream)
				}
				r.cache[v.ID] = st
			}
			saved = r.diskCachePath != ""
		}
		r.mu.Unlock()
		if saved {
			r.persistDiskCache()
		}
	}()
}

func (r *StreamResolver) resolve(ctx context.Context, videoID string) (ResolvedStream, bool) {
	return r.resolveForMode(ctx, videoID, false)
}

func (r *StreamResolver) resolveForMode(ctx context.Context, videoID string, audioOnly bool) (ResolvedStream, bool) {
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.RLock()
	q := r.quality
	bin := r.ytdlpBin
	cookieJar := r.cookieJar
	extraArgs := append([]string(nil), r.extraArgs...)
	useInnerTube := r.enableInnerTube
	endpoint := r.innerTubeURL
	hc := r.httpClient
	r.mu.RUnlock()

	fmtStr := "bestvideo+bestaudio/best"
	if audioOnly {
		fmtStr = "bestaudio/best"
	} else if q > 0 {
		fmtStr = fmt.Sprintf("bestvideo[height<=%d]+bestaudio/best[height<=%d]/best", q, q)
	}

	normalizeResult := func(st ResolvedStream, ok bool) (ResolvedStream, bool) {
		if !ok {
			return ResolvedStream{}, false
		}
		if audioOnly {
			// Ensure an audio-only lookup never exposes VideoURL so callers never treat it as video.
			audioURL := st.AudioURL
			if audioURL == "" {
				audioURL = st.VideoURL
			}
			if audioURL == "" {
				return ResolvedStream{}, false
			}
			return ResolvedStream{
				AudioURL:      audioURL,
				Title:         st.Title,
				LoudnessDB:    st.LoudnessDB,
				HasLoudnessDB: st.HasLoudnessDB,
				ExpiresAt:     st.ExpiresAt,
			}, true
		}
		return st, true
	}

	// Attempt 0: Sub-second pure Go InnerTube VISIONOS HLS fast path (~350-800ms, zero Python/Deno).
	if useInnerTube && endpoint != "" {
		if st, ok := normalizeResult(r.resolveViaInnerTube(ctx, hc, endpoint, videoID, audioOnly, q)); ok {
			return st, true
		}
	}

	// Attempt 1: Cookieless JS-less yt-dlp visionos,web_embedded fast path (avoids broken player_skip=configs and PO-Token 403 tv_samsung).
	visionCtx, visionCancel := context.WithTimeout(ctx, fastVisionOSAttemptTimeout)
	st, ok := normalizeResult(runResolve(visionCtx, bin, videoID, fmtStr, "", fastVisionOSExtractorArgs, extraArgs))
	visionCancel()
	if ok {
		return st, true
	}

	// Final attempt: Retry with cookies only for age-restricted/private videos when valid.
	if ctx.Err() == nil && isValidCookieJar(cookieJar) {
		return normalizeResult(runResolve(ctx, bin, videoID, fmtStr, cookieJar, "", extraArgs))
	}
	return ResolvedStream{}, false
}

type innerTubePlayerResp struct {
	ResponseContext struct {
		VisitorData string `json:"visitorData"`
	} `json:"responseContext"`
	PlayabilityStatus struct {
		Status string `json:"status"`
	} `json:"playabilityStatus"`
	VideoDetails struct {
		Title  string `json:"title"`
		Author string `json:"author"`
	} `json:"videoDetails"`
	PlayerConfig struct {
		AudioConfig struct {
			LoudnessDB *float64 `json:"loudnessDb"`
		} `json:"audioConfig"`
	} `json:"playerConfig"`
	StreamingData struct {
		HLSManifestURL  string            `json:"hlsManifestUrl"`
		Formats         []innerTubeFormat `json:"formats"`
		AdaptiveFormats []innerTubeFormat `json:"adaptiveFormats"`
	} `json:"streamingData"`
}

type innerTubeAudioTrack struct {
	DisplayName    string `json:"displayName"`
	ID             string `json:"id"`
	AudioIsDefault bool   `json:"audioIsDefault"`
}

type innerTubeFormat struct {
	URL        string               `json:"url"`
	MimeType   string               `json:"mimeType"`
	Width      int                  `json:"width"`
	Height     int                  `json:"height"`
	Bitrate    int                  `json:"bitrate"`
	AudioTrack *innerTubeAudioTrack `json:"audioTrack,omitempty"`
}

type innerTubeClientSpec struct {
	name      string
	clientID  string
	version   string
	userAgent string
	extra     map[string]any
}

var (
	visionOSClientSpec = innerTubeClientSpec{
		name:      "VISIONOS",
		clientID:  "101",
		version:   "1.02",
		userAgent: visionOSUserAgent,
		extra: map[string]any{
			"deviceMake":  "Apple",
			"deviceModel": "RealityDevice17,1",
			"userAgent":   visionOSUserAgent,
			"osName":      "visionOS",
			"osVersion":   "26.5.23O471",
		},
	}
	androidVRClientSpec = innerTubeClientSpec{
		name:      "ANDROID_VR",
		clientID:  "28",
		version:   "1.60.19",
		userAgent: androidVRUserAgent,
		extra: map[string]any{
			"deviceMake":        "Oculus",
			"deviceModel":       "Quest 3",
			"osName":            "Android",
			"osVersion":         "12L",
			"androidSdkVersion": 32,
		},
	}
	iosClientSpec = innerTubeClientSpec{
		name:      "IOS",
		clientID:  "5",
		version:   "20.10.4",
		userAgent: iosPlayerUserAgent,
		extra: map[string]any{
			"deviceMake":  "Apple",
			"deviceModel": "iPhone16,2",
			"osName":      "iPhone",
			"osVersion":   "18.3.2.22D82",
		},
	}
	innerTubeVideoClients = []innerTubeClientSpec{
		visionOSClientSpec,
		androidVRClientSpec,
		iosClientSpec,
	}
	innerTubeAudioClients = []innerTubeClientSpec{
		visionOSClientSpec,
		androidVRClientSpec,
		iosClientSpec,
	}
)

func innerTubeClientsForMode(audioOnly bool) []innerTubeClientSpec {
	if audioOnly {
		return innerTubeAudioClients
	}
	return innerTubeVideoClients
}

// StreamClientUserAgent returns the required HTTP User-Agent for a resolved
// YouTube stream URL (matching the InnerTube client encoded in its `c=` query param).
func StreamClientUserAgent(rawURL string) string {
	return streamClientUserAgent(rawURL)
}

func streamClientUserAgent(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	switch strings.ToUpper(strings.TrimSpace(u.Query().Get("c"))) {
	case "ANDROID_VR":
		return androidVRUserAgent
	case "IOS":
		return iosPlayerUserAgent
	case "VISIONOS":
		return visionOSUserAgent
	}
	lower := strings.ToLower(rawURL)
	if strings.Contains(lower, "manifest.googlevideo.com") || strings.Contains(lower, "/hls_playlist/") {
		return visionOSUserAgent
	}
	return ""
}

func (r *StreamResolver) peekVisitorData() string {
	if r == nil {
		return ""
	}
	r.visitorMu.Lock()
	defer r.visitorMu.Unlock()
	if r.visitorData != "" && time.Now().Before(r.visitorExp) {
		return r.visitorData
	}
	return ""
}

func (r *StreamResolver) getVisitorData(ctx context.Context, forceRefresh bool) string {
	if r == nil {
		return ""
	}
	r.visitorMu.Lock()
	defer r.visitorMu.Unlock()

	now := time.Now()
	if !forceRefresh {
		if r.visitorData != "" && now.Before(r.visitorExp) {
			return r.visitorData
		}
		if !r.visitorRetryAt.IsZero() && now.Before(r.visitorRetryAt) {
			return r.visitorData
		}
	}

	r.mu.RLock()
	guideEndpoint := r.guideURL
	hc := r.httpClient
	r.mu.RUnlock()
	if guideEndpoint == "" {
		return r.visitorData
	}
	if hc == nil {
		hc = innertube.DefaultClient()
	}

	hl := r.resolvedLang()
	body, err := json.Marshal(map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "WEB",
				"clientVersion": "2.20260708.01.00",
				"hl":            hl,
				"gl":            "CO",
			},
		},
	})
	if err != nil {
		return r.visitorData
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, guideEndpoint, bytes.NewReader(body))
	if err != nil {
		return r.visitorData
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", innertube.UserAgent)
	req.Header.Set("Origin", "https://www.youtube.com")

	resp, err := hc.Do(req)
	if err != nil {
		r.visitorRetryAt = now.Add(15 * time.Second)
		return r.visitorData
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		r.visitorRetryAt = now.Add(15 * time.Second)
		return r.visitorData
	}

	var parsed struct {
		ResponseContext struct {
			VisitorData string `json:"visitorData"`
		} `json:"responseContext"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		r.visitorRetryAt = now.Add(15 * time.Second)
		return r.visitorData
	}
	vd := strings.TrimSpace(parsed.ResponseContext.VisitorData)
	if vd != "" {
		r.visitorData = vd
		r.visitorExp = now.Add(visitorDataTTL)
		r.visitorRetryAt = time.Time{}
	} else {
		r.visitorRetryAt = now.Add(15 * time.Second)
	}
	return r.visitorData
}

func shouldEagerFetchVisitorData(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/player")
}

func (r *StreamResolver) resolveViaInnerTube(ctx context.Context, hc *http.Client, endpoint, videoID string, audioOnly bool, maxHeight int) (ResolvedStream, bool) {
	if hc == nil {
		hc = innertube.DefaultClient()
	}
	id := ExtractYouTubeID(videoID)
	if id == "" {
		id = strings.TrimSpace(videoID)
	}
	if id == "" {
		return ResolvedStream{}, false
	}

	prefLang := r.resolvedLang()
	visitorData := r.peekVisitorData()
	if visitorData == "" && shouldEagerFetchVisitorData(endpoint) {
		visitorData = r.getVisitorData(ctx, false)
	}
	refreshedVisitor := false

	for _, cl := range innerTubeClientsForMode(audioOnly) {
		for attempt := 0; attempt < 2; attempt++ {
			if ctx.Err() != nil {
				return ResolvedStream{}, false
			}
			clientObj := map[string]any{
				"clientName":    cl.name,
				"clientVersion": cl.version,
				"hl":            prefLang,
				"gl":            "CO",
			}
			for k, v := range cl.extra {
				clientObj[k] = v
			}
			payload := map[string]any{
				"context": map[string]any{"client": clientObj},
				"videoId": id,
				"playbackContext": map[string]any{
					"contentPlaybackContext": map[string]any{
						"html5Preference": "HTML5_PREF_WANTS",
					},
				},
				"contentCheckOk": true,
				"racyCheckOk":    true,
			}
			body, err := json.Marshal(payload)
			if err != nil {
				break
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
			if err != nil {
				break
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("User-Agent", cl.userAgent)
			req.Header.Set("Origin", "https://www.youtube.com")
			if cl.clientID != "" {
				req.Header.Set("X-YouTube-Client-Name", cl.clientID)
			}
			req.Header.Set("X-YouTube-Client-Version", cl.version)
			if visitorData != "" {
				req.Header.Set("X-Goog-Visitor-Id", visitorData)
			}

			resp, err := hc.Do(req)
			if err != nil {
				break
			}
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
				break
			}

			var parsed innerTubePlayerResp
			if err := json.Unmarshal(raw, &parsed); err != nil {
				break
			}
			if parsed.PlayabilityStatus.Status != "" && parsed.PlayabilityStatus.Status != "OK" {
				if parsed.PlayabilityStatus.Status == "LOGIN_REQUIRED" && !refreshedVisitor {
					refreshedVisitor = true
					nextVD := r.getVisitorData(ctx, true)
					if nextVD != "" && nextVD != visitorData {
						visitorData = nextVD
						continue
					}
				}
				break
			}
			trackTitle := strings.TrimSpace(parsed.VideoDetails.Title)
			var loudnessDB float64
			var hasLoudnessDB bool
			if parsed.PlayerConfig.AudioConfig.LoudnessDB != nil {
				ldb := *parsed.PlayerConfig.AudioConfig.LoudnessDB
				if !math.IsNaN(ldb) && !math.IsInf(ldb, 0) {
					loudnessDB = ldb
					hasLoudnessDB = true
				}
			}
			if strings.TrimSpace(parsed.StreamingData.HLSManifestURL) != "" && (cl.name == "VISIONOS" || cl.name == "IOS") {
				if st, ok := r.resolveInnerTubeHLS(ctx, hc, id, parsed.StreamingData.HLSManifestURL, audioOnly, maxHeight, prefLang); ok {
					st.Title = trackTitle
					st.LoudnessDB = loudnessDB
					st.HasLoudnessDB = hasLoudnessDB
					return st, true
				}
			}
			if cl.name != "IOS" {
				if st, ok := pickInnerTubeStreamsWithLang(parsed, audioOnly, maxHeight, prefLang); ok {
					st.Title = trackTitle
					st.LoudnessDB = loudnessDB
					st.HasLoudnessDB = hasLoudnessDB
					if st.AudioURL != "" {
						st.ExpiresAt = extractStreamExpiry(st.AudioURL)
					} else if st.VideoURL != "" {
						st.ExpiresAt = extractStreamExpiry(st.VideoURL)
					}
					return st, true
				}
			}
			if strings.TrimSpace(parsed.StreamingData.HLSManifestURL) != "" {
				if st, ok := r.resolveInnerTubeHLS(ctx, hc, id, parsed.StreamingData.HLSManifestURL, audioOnly, maxHeight, prefLang); ok {
					st.Title = trackTitle
					st.LoudnessDB = loudnessDB
					st.HasLoudnessDB = hasLoudnessDB
					return st, true
				}
			}
			break
		}
	}
	return ResolvedStream{}, false
}

var (
	m3u8AttrRe              = regexp.MustCompile(`([A-Z0-9-]+)=("[^"]*"|[^,]*)`)
	urlPathExpRe            = regexp.MustCompile(`/expire/(\d{9,12})(?:/|$)`)
	maxHLSFiles             = 400
	maxHLSFileAge           = 3 * time.Hour
	firstSegPrefetchTimeout = 1100 * time.Millisecond
)

func parseM3U8Attrs(attrLine string) map[string]string {
	out := make(map[string]string, 8)
	for _, m := range m3u8AttrRe.FindAllStringSubmatch(attrLine, -1) {
		val := strings.TrimSpace(m[2])
		val = strings.Trim(val, `"`)
		out[m[1]] = val
	}
	return out
}

func extractStreamExpiry(raw string) time.Time {
	now := time.Now()
	defaultExp := now.Add(streamCacheTTL)
	var unixSec int64
	if m := urlPathExpRe.FindStringSubmatch(raw); len(m) == 2 {
		unixSec, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if unixSec <= 0 {
		if u, err := url.Parse(raw); err == nil {
			if qExp := u.Query().Get("expire"); qExp != "" {
				unixSec, _ = strconv.ParseInt(qExp, 10, 64)
			}
		}
	}
	if unixSec <= 0 {
		return defaultExp
	}
	exp := time.Unix(unixSec, 0).Add(-5 * time.Minute)
	if !exp.After(now.Add(time.Minute)) {
		return now.Add(5 * time.Minute)
	}
	return exp
}

type audioTrackKind int

const (
	audioTrackAutoDubbed audioTrackKind = iota + 1
	audioTrackDubbed
	audioTrackUnknown
	audioTrackOriginal
)

// classifyAudioTrackKind identifies whether a YouTube audio rendition is the
// creator's original track, a human dub, or an AI auto-dub using YouTube's
// structured content-id suffixes (.4 original, .3 dubbed, .10 dubbed-auto),
// xtags query/path markers, and human-readable track names.
func classifyAudioTrackKind(contentID, name, rawURL string) audioTrackKind {
	cid := strings.ToLower(strings.TrimSpace(contentID))
	switch {
	case strings.HasSuffix(cid, ".4"):
		return audioTrackOriginal
	case strings.HasSuffix(cid, ".10"):
		return audioTrackAutoDubbed
	case strings.HasSuffix(cid, ".3"), strings.HasSuffix(cid, ".2"):
		return audioTrackDubbed
	}

	u := strings.ToLower(rawURL)
	switch {
	case strings.Contains(u, "acont=original"), strings.Contains(u, "acont%3doriginal"):
		return audioTrackOriginal
	case strings.Contains(u, "acont=dubbed-auto"), strings.Contains(u, "acont%3ddubbed-auto"):
		return audioTrackAutoDubbed
	case strings.Contains(u, "acont=dubbed"), strings.Contains(u, "acont%3ddubbed"),
		strings.Contains(u, "acont=descriptive"), strings.Contains(u, "acont%3ddescriptive"):
		return audioTrackDubbed
	}

	n := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(n, "original"):
		return audioTrackOriginal
	case strings.Contains(n, "dubbed-auto"), strings.Contains(n, "auto-dub"):
		return audioTrackAutoDubbed
	case strings.Contains(n, "dubbed"),
		strings.HasSuffix(n, " dub"),
		strings.Contains(n, " dub "),
		strings.Contains(n, "(dub"),
		strings.Contains(n, "descriptive"),
		strings.Contains(n, "doblado"):
		return audioTrackDubbed
	}
	return audioTrackUnknown
}

func audioTrackBaseRank(kind audioTrackKind) int {
	switch kind {
	case audioTrackOriginal:
		return 500
	case audioTrackUnknown:
		return 300
	case audioTrackDubbed:
		return 200
	case audioTrackAutoDubbed:
		return 100
	default:
		return 300
	}
}

func audioLangMatches(trackLang, prefLang string) bool {
	tl := strings.ToLower(strings.TrimSpace(trackLang))
	pl := strings.ToLower(strings.TrimSpace(prefLang))
	if tl == "" || pl == "" {
		return false
	}
	if base, _, ok := strings.Cut(tl, "-"); ok {
		tl = base
	}
	if base, _, ok := strings.Cut(pl, "-"); ok {
		pl = base
	}
	return tl == pl
}

func hlsAudioTrackRank(attrs map[string]string, uri, prefLang string) int {
	kind := classifyAudioTrackKind(attrs["YT-EXT-AUDIO-CONTENT-ID"], attrs["NAME"], uri)
	rank := audioTrackBaseRank(kind)
	if strings.EqualFold(attrs["DEFAULT"], "YES") {
		rank += 40
	}
	if strings.EqualFold(attrs["AUTOSELECT"], "YES") {
		rank += 20
	}
	trackLang := attrs["LANGUAGE"]
	if trackLang == "" {
		if cid := attrs["YT-EXT-AUDIO-CONTENT-ID"]; cid != "" {
			trackLang, _, _ = strings.Cut(cid, ".")
		}
	}
	if audioLangMatches(trackLang, prefLang) {
		rank += 10
	}
	return rank
}

func adaptiveAudioTrackRank(f innerTubeFormat, prefLang string) int {
	var cid, displayName, trackLang string
	isDefault := false
	if f.AudioTrack != nil {
		cid = f.AudioTrack.ID
		displayName = f.AudioTrack.DisplayName
		isDefault = f.AudioTrack.AudioIsDefault
		if cid != "" {
			trackLang, _, _ = strings.Cut(cid, ".")
		}
	}
	kind := classifyAudioTrackKind(cid, displayName, f.URL)
	rank := audioTrackBaseRank(kind)
	if isDefault {
		rank += 40
	}
	if audioLangMatches(trackLang, prefLang) {
		rank += 10
	}
	return rank
}

func (r *StreamResolver) resolveInnerTubeHLS(ctx context.Context, hc *http.Client, videoID, masterURL string, audioOnly bool, maxHeight int, prefLang string) (ResolvedStream, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, masterURL, nil)
	if err != nil {
		return ResolvedStream{}, false
	}
	req.Header.Set("User-Agent", visionOSUserAgent)
	resp, err := hc.Do(req)
	if err != nil {
		return ResolvedStream{}, false
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ResolvedStream{}, false
	}

	masterText := string(raw)
	audioByGroup := make(map[string]string)
	audioRankByGroup := make(map[string]int)
	bestAudioURI := ""
	bestAudioScore := -1

	type hlsVideoVariant struct {
		uri        string
		audioGroup string
		shortEdge  int
		bandwidth  int
		isAVC      bool
	}
	var variants []hlsVideoVariant

	lines := strings.Split(masterText, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "#EXT-X-MEDIA:") {
			attrs := parseM3U8Attrs(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
			if !strings.EqualFold(attrs["TYPE"], "AUDIO") || attrs["URI"] == "" {
				continue
			}
			uri := resolveRelativeM3U8URL(masterURL, attrs["URI"])
			gid := attrs["GROUP-ID"]
			trackRank := hlsAudioTrackRank(attrs, uri, prefLang)
			if gid != "" && trackRank > audioRankByGroup[gid] {
				audioByGroup[gid] = uri
				audioRankByGroup[gid] = trackRank
			}
			groupQuality := 100
			if n, err := strconv.Atoi(gid); err == nil {
				groupQuality = n * 10
			}
			score := trackRank*1_000_000 + groupQuality
			if score > bestAudioScore {
				bestAudioScore = score
				bestAudioURI = uri
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			attrs := parseM3U8Attrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
			var nextURI string
			for j := i + 1; j < len(lines); j++ {
				cand := strings.TrimSpace(lines[j])
				if cand == "" {
					continue
				}
				if !strings.HasPrefix(cand, "#") {
					nextURI = resolveRelativeM3U8URL(masterURL, cand)
					i = j
				}
				break
			}
			if nextURI == "" {
				continue
			}
			bw, _ := strconv.Atoi(attrs["BANDWIDTH"])
			shortEdge := 0
			if res := attrs["RESOLUTION"]; res != "" {
				if wStr, hStr, ok := strings.Cut(res, "x"); ok {
					w, _ := strconv.Atoi(wStr)
					h, _ := strconv.Atoi(hStr)
					if w > 0 && h > 0 {
						shortEdge = min(w, h)
					}
				}
			}
			variants = append(variants, hlsVideoVariant{
				uri:        nextURI,
				audioGroup: attrs["AUDIO"],
				shortEdge:  shortEdge,
				bandwidth:  bw,
				isAVC:      strings.Contains(strings.ToLower(attrs["CODECS"]), "avc1"),
			})
		}
	}

	if audioOnly {
		targetAudio := bestAudioURI
		if targetAudio == "" {
			targetAudio = masterURL
		}
		localOrRemote, exp := r.cacheVODMediaM3U8(ctx, hc, videoID, "a", targetAudio)
		return ResolvedStream{
			AudioURL:  localOrRemote,
			ExpiresAt: exp,
		}, true
	}

	if len(variants) == 0 {
		return ResolvedStream{
			VideoURL:  masterURL,
			ExpiresAt: extractStreamExpiry(masterURL),
		}, true
	}

	var chosen *hlsVideoVariant
	for idx := range variants {
		v := &variants[idx]
		if maxHeight > 0 && v.shortEdge > maxHeight {
			continue
		}
		if chosen == nil ||
			v.shortEdge > chosen.shortEdge ||
			(v.shortEdge == chosen.shortEdge && v.isAVC && !chosen.isAVC) ||
			(v.shortEdge == chosen.shortEdge && v.isAVC == chosen.isAVC && v.bandwidth > chosen.bandwidth) {
			chosen = v
		}
	}
	if chosen == nil {
		// All variants exceed maxHeight; pick lowest resolution variant so playback still works.
		chosen = &variants[0]
		for idx := 1; idx < len(variants); idx++ {
			if variants[idx].shortEdge > 0 && (chosen.shortEdge == 0 || variants[idx].shortEdge < chosen.shortEdge) {
				chosen = &variants[idx]
			}
		}
	}

	vTag := fmt.Sprintf("v%d", maxHeight)
	audioURI := ""
	if chosen.audioGroup != "" && audioByGroup[chosen.audioGroup] != "" {
		audioURI = audioByGroup[chosen.audioGroup]
	} else if bestAudioURI != "" && chosen.audioGroup != "" {
		audioURI = bestAudioURI
	}

	var (
		videoTarget string
		vExp        time.Time
		audioTarget string
	)
	if audioURI != "" {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			videoTarget, vExp = r.cacheVODMediaM3U8(ctx, hc, videoID, vTag, chosen.uri)
		}()
		go func() {
			defer wg.Done()
			audioTarget, _ = r.cacheVODMediaM3U8(ctx, hc, videoID, "a", audioURI)
		}()
		wg.Wait()
	} else {
		videoTarget, vExp = r.cacheVODMediaM3U8(ctx, hc, videoID, vTag, chosen.uri)
	}
	return ResolvedStream{
		VideoURL:  videoTarget,
		AudioURL:  audioTarget,
		ExpiresAt: vExp,
	}, true
}

func resolveRelativeM3U8URL(baseURL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return ref
	}
	rel, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return base.ResolveReference(rel).String()
}

func (r *StreamResolver) cacheVODMediaM3U8(ctx context.Context, hc *http.Client, videoID, kindTag, mediaURL string) (string, time.Time) {
	fallbackExp := extractStreamExpiry(mediaURL)
	r.mu.RLock()
	hlsDir := r.hlsCacheDir
	r.mu.RUnlock()
	safeID := sanitizeCacheVideoID(videoID)
	if hlsDir == "" || safeID == "" {
		return mediaURL, fallbackExp
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return mediaURL, fallbackExp
	}
	req.Header.Set("User-Agent", visionOSUserAgent)
	resp, err := hc.Do(req)
	if err != nil {
		return mediaURL, fallbackExp
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mediaURL, fallbackExp
	}

	text := string(body)
	if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") || !strings.Contains(text, "#EXT-X-ENDLIST") {
		// Live or non-VOD playlist: return remote URL so mpv polls live segment updates.
		return mediaURL, fallbackExp
	}

	if err := os.MkdirAll(hlsDir, 0o700); err != nil {
		return mediaURL, fallbackExp
	}

	// Resolve any relative segment URLs against mediaURL, inspect expiry from the
	// first segment URL, and opportunistically pre-cache segment 0 via our pooled
	// HTTP/2 client so mpv and ffmpeg skip cold CDN DNS/TLS handshakes on byte 1.
	exp := fallbackExp
	rawLines := strings.Split(text, "\n")
	outLines := make([]string, 0, len(rawLines))
	foundSeg := false
	firstSegIdx := -1
	firstSegURL := ""
	hasEncryption := false
	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "#EXT-X-KEY:") && !strings.Contains(trimmed, "METHOD=NONE") {
			hasEncryption = true
		}
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			absSeg := resolveRelativeM3U8URL(mediaURL, trimmed)
			if !foundSeg {
				foundSeg = true
				exp = extractStreamExpiry(absSeg)
				firstSegIdx = len(outLines)
				firstSegURL = absSeg
			}
			outLines = append(outLines, absSeg)
			continue
		}
		outLines = append(outLines, trimmed)
	}
	if !foundSeg {
		return mediaURL, fallbackExp
	}

	if !hasEncryption && firstSegIdx >= 0 && firstSegURL != "" {
		if localSeg0 := r.prefetchFirstHLSSegment(ctx, hc, hlsDir, safeID, kindTag, firstSegURL); localSeg0 != "" {
			outLines[firstSegIdx] = localSeg0
		}
	}

	rewritten := strings.Join(outLines, "\n") + "\n"
	destPath := filepath.Join(hlsDir, fmt.Sprintf("%s-%s.m3u8", safeID, kindTag))
	tmpFile, err := os.CreateTemp(hlsDir, ".tmp-hls-*")
	if err != nil {
		return mediaURL, exp
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.WriteString(rewritten); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return mediaURL, exp
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return mediaURL, exp
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return mediaURL, exp
	}
	r.pruneHLSCacheDir(hlsDir)
	return destPath, exp
}

func isValidMediaSegmentPayload(data []byte) bool {
	if len(data) >= 188 && data[0] == 0x47 && (len(data) < 189 || data[188] == 0x47) {
		return true // MPEG-TS 188-byte sync byte framing
	}
	if len(data) >= 10 && data[0] == 'I' && data[1] == 'D' && data[2] == '3' {
		return true // RFC 8216 HLS packed audio (ID3 timestamp header + ADTS AAC/MP3)
	}
	if len(data) >= 4 && data[0] == 0xFF && (data[1]&0xF0) == 0xF0 {
		return true // Raw ADTS AAC / MPEG audio frame syncword
	}
	if len(data) >= 8 {
		box := string(data[4:8])
		if box == "ftyp" || box == "styp" || box == "moof" || box == "sidx" {
			return true // ISO BMFF / fMP4 segment
		}
	}
	return false
}

func seg0CapForKind(kindTag string) int64 {
	if kindTag == "a" {
		return 512 * 1024 // Audio seg0 is ~80-170 KiB
	}
	// Prefetch video seg0 for <=720p (e.g. v360, v480, v720 used by Cast and default 720p),
	// while skipping 1080p+ (v0, v1080) where multi-MB segments stream faster directly in mpv.
	switch kindTag {
	case "v144", "v240", "v360", "v480", "v720":
		return 2 * 1024 * 1024
	default:
		return 0
	}
}

func (r *StreamResolver) prefetchFirstHLSSegment(ctx context.Context, hc *http.Client, hlsDir, safeID, kindTag, segURL string) string {
	maxBytes := seg0CapForKind(kindTag)
	if maxBytes <= 0 {
		return ""
	}
	if !strings.HasPrefix(segURL, "http://") && !strings.HasPrefix(segURL, "https://") {
		return ""
	}
	segCtx, cancel := context.WithTimeout(ctx, firstSegPrefetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(segCtx, http.MethodGet, segURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", visionOSUserAgent)
	resp, err := hc.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	if resp.ContentLength > maxBytes {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
		return ""
	}
	if resp.ContentLength > 0 && int64(len(data)) != resp.ContentLength {
		return ""
	}
	if !isValidMediaSegmentPayload(data) {
		return ""
	}

	destPath := filepath.Join(hlsDir, fmt.Sprintf("%s-%s-seg0.ts", safeID, kindTag))
	tmpFile, err := os.CreateTemp(hlsDir, ".tmp-seg0-*")
	if err != nil {
		return ""
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	return destPath
}

func (r *StreamResolver) pruneHLSCacheDir(hlsDir string) {
	entries, err := os.ReadDir(hlsDir)
	if err != nil {
		return
	}
	now := time.Now()
	type fileInfo struct {
		path    string
		modTime time.Time
	}
	var kept []fileInfo
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(hlsDir, e.Name())
		if now.Sub(info.ModTime()) > maxHLSFileAge {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, fileInfo{path: full, modTime: info.ModTime()})
	}
	if len(kept) <= maxHLSFiles {
		return
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].modTime.Before(kept[j].modTime) })
	for _, f := range kept[:len(kept)-maxHLSFiles] {
		_ = os.Remove(f.path)
	}
}

func pickInnerTubeStreams(resp innerTubePlayerResp, audioOnly bool, maxHeight int) (ResolvedStream, bool) {
	return pickInnerTubeStreamsWithLang(resp, audioOnly, maxHeight, "es")
}

func pickInnerTubeStreamsWithLang(resp innerTubePlayerResp, audioOnly bool, maxHeight int, prefLang string) (ResolvedStream, bool) {
	var bestAudio innerTubeFormat
	bestAudioRank := -1
	bestAudioScore := -1
	for _, f := range resp.StreamingData.AdaptiveFormats {
		if f.URL == "" || !strings.HasPrefix(f.MimeType, "audio/") {
			continue
		}
		rank := adaptiveAudioTrackRank(f, prefLang)
		score := f.Bitrate
		if strings.Contains(strings.ToLower(f.MimeType), "opus") {
			score += 64000 // Prefer Opus 48 kHz (itag 251) over equivalent-bitrate AAC 128k
		}
		if rank > bestAudioRank || (rank == bestAudioRank && score > bestAudioScore) {
			bestAudioRank = rank
			bestAudioScore = score
			bestAudio = f
		}
	}

	if audioOnly {
		if bestAudio.URL != "" {
			return ResolvedStream{
				AudioURL:  bestAudio.URL,
				ExpiresAt: time.Now().Add(streamCacheTTL),
			}, true
		}
	} else {
		var bestVideo innerTubeFormat
		for _, f := range resp.StreamingData.AdaptiveFormats {
			if f.URL == "" || !strings.HasPrefix(f.MimeType, "video/") {
				continue
			}
			if maxHeight > 0 && f.Height > maxHeight {
				continue
			}
			if f.Height > bestVideo.Height || (f.Height == bestVideo.Height && f.Bitrate > bestVideo.Bitrate) {
				bestVideo = f
			}
		}
		if bestVideo.URL != "" {
			return ResolvedStream{
				VideoURL:  bestVideo.URL,
				AudioURL:  bestAudio.URL,
				ExpiresAt: time.Now().Add(streamCacheTTL),
			}, true
		}
	}

	// Fallback to muxed formats if adaptive streams didn't match.
	var bestMuxed innerTubeFormat
	for _, f := range resp.StreamingData.Formats {
		if f.URL == "" {
			continue
		}
		if !audioOnly && maxHeight > 0 && f.Height > maxHeight {
			continue
		}
		if f.Height > bestMuxed.Height || (f.Height == bestMuxed.Height && f.Bitrate > bestMuxed.Bitrate) {
			bestMuxed = f
		}
	}
	if bestMuxed.URL != "" {
		if audioOnly {
			return ResolvedStream{AudioURL: bestMuxed.URL, ExpiresAt: time.Now().Add(streamCacheTTL)}, true
		}
		return ResolvedStream{VideoURL: bestMuxed.URL, ExpiresAt: time.Now().Add(streamCacheTTL)}, true
	}
	return ResolvedStream{}, false
}

func runResolve(ctx context.Context, bin, videoID, fmtStr, cookieJar, extractorArgs string, extraArgs []string) (ResolvedStream, bool) {
	target := "https://www.youtube.com/watch?v=" + videoID

	args := []string{
		"--no-warnings",
		"--no-playlist",
		"--no-check-certificates",
		"--socket-timeout", "8",
	}
	if extractorArgs != "" {
		args = append(args, "--extractor-args", extractorArgs)
	}
	if cookieJar != "" {
		args = append(args, "--cookies", cookieJar)
	}
	if len(extraArgs) > 0 {
		args = append(args, extraArgs...)
	}
	args = append(args, "-S", "lang,acodec:opus,abr", "-f", fmtStr, "-g", "--", target)

	cmd := exec.CommandContext(ctx, bin, args...)
	platform.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return platform.KillProcessGroup(cmd.Process.Pid)
	}
	cmd.WaitDelay = 100 * time.Millisecond

	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ResolvedStream{}, false
	}

	var urls []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			urls = append(urls, line)
		}
	}
	if len(urls) == 0 {
		return ResolvedStream{}, false
	}

	st := ResolvedStream{
		VideoURL:  urls[0],
		ExpiresAt: time.Now().Add(streamCacheTTL),
	}
	if len(urls) > 1 {
		st.AudioURL = urls[1]
	}
	return st, true
}

func isValidCookieJar(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}
