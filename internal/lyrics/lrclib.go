package lyrics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaseURL   = "https://lrclib.net"
	defaultUserAgent = "iutui/0.4"
	defaultTimeout   = 6 * time.Second
	maxResponseBytes = 4 << 20

	SourceAuto       = ""
	SourceLRCLib     = "lrclib"
	SourceYouTube    = "youtube"
	SourceYouTubeCC  = "youtube-cc"
	SourceYouTubeASR = "youtube-asr"
)

// ErrNotFound is returned when LRCLib has no synced or plain lyrics for a track.
var ErrNotFound = errors.New("lyrics: not found")

var defaultHTTPClient = &http.Client{Timeout: defaultTimeout}

// WordCue represents a single word- or syllable-level karaoke timestamp cue within a lyric line.
type WordCue struct {
	Time float64 `json:"time"`
	Text string  `json:"text"`
}

// Line represents a single timestamped lyric line.
// EndTime is optional (> 0 when an explicit break/end cue was parsed from LRC or captions).
// Words is populated when word- or syllable-level karaoke timing cues are available.
type Line struct {
	Time    float64
	EndTime float64
	Text    string
	Words   []WordCue `json:"words,omitempty"`
}

// TrackLyrics contains parsed synced and/or plain lyrics for a track.
type TrackLyrics struct {
	Synced       []Line
	Plain        []string
	TrackName    string
	ArtistName   string
	Source       string
	Duration     float64
	HasAlternate bool
	AltSource    string
	Language     string
}

// FetchOptions configures source preference, target duration matching, and caption language.
type FetchOptions struct {
	Duration     float64
	PreferSource string
	Lang         string
}

type cacheEntry struct {
	lyrics   TrackLyrics
	err      error
	videoDur float64
}

// Client fetches and caches synced and plain lyrics from LRCLib and YouTube captions.
type Client struct {
	BaseURL            string
	HTTP               *http.Client
	UserAgent          string
	YouTubeEndpointURL string
	CacheDir           string

	mu      sync.RWMutex
	cache   map[string]cacheEntry
	ytCache map[string]cacheEntry

	offsetsMu     sync.Mutex
	offsetsLoaded bool
	offsets       map[string]float64

	disk diskCache
}

// NewClient constructs a Client configured for lrclib.net with a 4s timeout and
// initialized in-memory caches. YouTube captions remain disabled until EnableYouTubeCaptions is called.
func NewClient() *Client {
	return &Client{
		BaseURL:   defaultBaseURL,
		HTTP:      &http.Client{Timeout: defaultTimeout},
		UserAgent: defaultUserAgent,
		cache:     make(map[string]cacheEntry),
		ytCache:   make(map[string]cacheEntry),
		offsets:   make(map[string]float64),
	}
}

// EnableYouTubeCaptions enables pure-Go YouTube InnerTube caption fetching and
// configures cacheDir for persisting per-video sync offsets.
func (c *Client) EnableYouTubeCaptions(cacheDir string) {
	if c == nil {
		return
	}
	c.YouTubeEndpointURL = defaultYouTubePlayerURL
	c.CacheDir = strings.TrimSpace(cacheDir)
}

type lrclibSearchItem struct {
	TrackName    string  `json:"trackName"`
	Name         string  `json:"name"`
	ArtistName   string  `json:"artistName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	SyncedLyrics string  `json:"syncedLyrics"`
	PlainLyrics  string  `json:"plainLyrics"`
}

// Fetch retrieves lyrics for a track from cache or LRCLib's /api/search endpoint.
// Synced lyrics are preferred over plain lyrics. Empty/404 misses are cached to
// avoid redundant network calls.
func (c *Client) Fetch(ctx context.Context, videoID, title, channel string) (TrackLyrics, error) {
	return c.fetchLRCLib(ctx, videoID, title, channel, 0)
}

// FetchWithOptions retrieves lyrics concurrently from LRCLib and YouTube captions
// (when enabled and videoID is valid), ranking candidates by duration and source preference.
func (c *Client) FetchWithOptions(ctx context.Context, videoID, title, channel string, opts FetchOptions) (TrackLyrics, error) {
	if c == nil {
		return TrackLyrics{}, errors.New("lyrics: nil client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TrackLyrics{}, err
	}

	ytEndpoint := strings.TrimSpace(c.YouTubeEndpointURL)
	if ytEndpoint == "" || !isValidYouTubeVideoID(videoID) {
		return c.fetchLRCLib(ctx, videoID, title, channel, opts.Duration)
	}

	switch opts.PreferSource {
	case SourceLRCLib:
		lrc, err := c.fetchLRCLib(ctx, videoID, title, channel, opts.Duration)
		if err != nil {
			return TrackLyrics{}, err
		}
		if c.hasValidYTCache(videoID, opts.Lang) {
			lrc.HasAlternate = true
			lrc.AltSource = SourceYouTube
		}
		return cloneTrackLyrics(lrc), nil

	case SourceYouTube:
		preferOrig := strings.TrimSpace(opts.Lang) == "" || strings.EqualFold(strings.TrimSpace(opts.Lang), "auto")
		yt, _, err := c.fetchYouTubeCached(ctx, ytEndpoint, videoID, opts.Lang, preferOrig)
		if err != nil {
			return TrackLyrics{}, err
		}
		if c.hasValidLRCCache(videoID, title, channel, opts.Duration) {
			yt.HasAlternate = true
			yt.AltSource = SourceLRCLib
		}
		return cloneTrackLyrics(yt), nil
	}

	var (
		wg     sync.WaitGroup
		lrc    TrackLyrics
		lrcErr error
		yt     TrackLyrics
		ytDur  float64
		ytErr  error
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		lrc, lrcErr = c.fetchLRCLib(ctx, videoID, title, channel, opts.Duration)
	}()
	go func() {
		defer wg.Done()
		yt, ytDur, ytErr = c.fetchYouTubeCached(ctx, ytEndpoint, videoID, opts.Lang, true)
	}()
	wg.Wait()

	effectiveDur := opts.Duration
	if effectiveDur <= 0 && ytDur > 0 {
		effectiveDur = ytDur
		// If the caller lacked duration (common on Music feed cards), re-run LRCLib
		// with YouTube's exact lengthSeconds when the initial match missed, lacked duration, or drifted >6s.
		needDurRefetch := lrcErr != nil || len(lrc.Synced) == 0 ||
			lrc.Duration <= 0 || math.Abs(lrc.Duration-effectiveDur) > 6.0
		if needDurRefetch && ctx.Err() == nil {
			if exactLRC, exactErr := c.fetchLRCLib(ctx, videoID, title, channel, effectiveDur); exactErr == nil && (len(exactLRC.Synced) > 0 || len(exactLRC.Plain) > 0) {
				lrc = exactLRC
				lrcErr = nil
			} else if errors.Is(exactErr, ErrNotFound) {
				lrc = TrackLyrics{}
				lrcErr = ErrNotFound
			}
		} else if lrcErr == nil && (len(lrc.Synced) > 0 || len(lrc.Plain) > 0) {
			c.storeValidatedLRCCache(videoID, CleanQuery(title, channel), effectiveDur, lrc)
		}
	}

	hasLRC := lrcErr == nil && (len(lrc.Synced) > 0 || len(lrc.Plain) > 0)
	hasLRCSynced := lrcErr == nil && len(lrc.Synced) > 0
	hasYT := ytErr == nil && len(yt.Synced) > 0
	ytManual := hasYT && yt.Source == SourceYouTubeCC

	lrcDurDiff := -1.0
	if effectiveDur > 0 && lrc.Duration > 0 {
		lrcDurDiff = math.Abs(lrc.Duration - effectiveDur)
	}
	lrcCloseDur := lrcDurDiff <= 6.0 && (effectiveDur <= 0 || lrcDurDiff >= 0)
	lrcCanBeatManualCC := hasLRCSynced && lrcCloseDur && isLRCHighConfidenceMatch(lrc, title, channel)

	var winner TrackLyrics
	switch {
	case hasYT && effectiveDur > 600:
		winner = yt
		if hasLRC {
			winner.HasAlternate = true
			winner.AltSource = SourceLRCLib
		}
	case hasLRCSynced && (lrcDurDiff < 0 || lrcDurDiff <= 6.0) && (!ytManual || lrcCanBeatManualCC):
		winner = lrc
		if hasYT {
			winner.HasAlternate = true
			winner.AltSource = SourceYouTube
		}
	case ytManual:
		winner = yt
		if hasLRC {
			winner.HasAlternate = true
			winner.AltSource = SourceLRCLib
		}
	case hasLRCSynced && lrcDurDiff <= 25.0:
		winner = lrc
		if hasYT {
			winner.HasAlternate = true
			winner.AltSource = SourceYouTube
		}
	case hasYT:
		winner = yt
		if hasLRC {
			winner.HasAlternate = true
			winner.AltSource = SourceLRCLib
		}
	case hasLRC:
		winner = lrc
		if hasYT {
			winner.HasAlternate = true
			winner.AltSource = SourceYouTube
		}
	default:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, ctxErr
		}
		if lrcErr != nil && !errors.Is(lrcErr, ErrNotFound) {
			return TrackLyrics{}, lrcErr
		}
		return TrackLyrics{}, ErrNotFound
	}

	return cloneTrackLyrics(winner), nil
}

func (c *Client) fetchLRCLib(ctx context.Context, videoID, title, channel string, targetDuration float64) (TrackLyrics, error) {
	if c == nil {
		return TrackLyrics{}, errors.New("lyrics: nil client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TrackLyrics{}, err
	}

	query := CleanQuery(title, channel)
	baseKey, ok := buildCacheKey(videoID, query)
	if !ok {
		return TrackLyrics{}, ErrNotFound
	}
	cacheKey := buildDurationCacheKey(baseKey, targetDuration)
	noDurKey := buildNoDurCacheKey(baseKey)

	if targetDuration > 0 {
		if entry, hit := c.getCached(cacheKey); hit {
			return cloneTrackLyrics(entry.lyrics), entry.err
		}
		if entry, hit := c.getCached(baseKey); hit && entry.videoDur > 0 && math.Abs(entry.videoDur-targetDuration) <= 2.0 {
			return cloneTrackLyrics(entry.lyrics), entry.err
		}
		if diskLyrics, diskDur, hit := c.loadDiskCache("lrc:" + baseKey); hit && diskDur > 0 && math.Abs(diskDur-targetDuration) <= 6.0 {
			c.setCached(cacheKey, cacheEntry{lyrics: cloneTrackLyrics(diskLyrics), videoDur: targetDuration})
			c.setCached(baseKey, cacheEntry{lyrics: cloneTrackLyrics(diskLyrics), videoDur: diskDur})
			return cloneTrackLyrics(diskLyrics), nil
		}
	} else {
		// Prefer an already duration-validated canonical entry when present.
		if entry, hit := c.getCached(baseKey); hit && entry.err == nil && (len(entry.lyrics.Synced) > 0 || len(entry.lyrics.Plain) > 0) {
			return cloneTrackLyrics(entry.lyrics), nil
		}
		if entry, hit := c.getCached(noDurKey); hit {
			return cloneTrackLyrics(entry.lyrics), entry.err
		}
		if diskLyrics, diskDur, hit := c.loadDiskCache("lrc:" + baseKey); hit && diskDur > 0 {
			c.setCached(baseKey, cacheEntry{lyrics: cloneTrackLyrics(diskLyrics), videoDur: diskDur})
			return cloneTrackLyrics(diskLyrics), nil
		}
		if diskLyrics, _, hit := c.loadDiskCache("lrc:" + noDurKey); hit {
			c.setCached(noDurKey, cacheEntry{lyrics: cloneTrackLyrics(diskLyrics)})
			return cloneTrackLyrics(diskLyrics), nil
		}
	}

	if query == "" {
		return TrackLyrics{}, ErrNotFound
	}

	baseURL := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	ua := strings.TrimSpace(c.UserAgent)
	if ua == "" {
		ua = defaultUserAgent
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = defaultHTTPClient
	}

	artist, track := ExtractArtistTrack(title, channel)
	collabArtist := splitCollaboratorArtist(artist)
	var (
		lyrics         TrackLyrics
		found          bool
		statusNotFound bool
	)

	// Priority 1: Exact duration-matched LRCLib /api/get when duration, artist, and track are known.
	// Try full artist name first (preserving band names like "Simon & Garfunkel", "Vilma Palma e Vampiros", "Tyler, The Creator"),
	// then try the primary split collaborator only if the full artist name missed.
	if targetDuration > 0 && artist != "" && track != "" {
		getLyrics, getFound, getErr := c.getExactLRCLib(ctx, baseURL, ua, httpClient, artist, track, query, targetDuration)
		if getErr == nil && getFound {
			lyrics = getLyrics
			found = true
		}
		if (!found || len(lyrics.Synced) == 0) && collabArtist != "" && !strings.EqualFold(collabArtist, artist) {
			collabGet, collabFound, collabErr := c.getExactLRCLib(ctx, baseURL, ua, httpClient, collabArtist, track, collabArtist+" "+track, targetDuration)
			if collabErr == nil && collabFound && (len(collabGet.Synced) > 0 || !found) {
				lyrics = collabGet
				found = true
			}
		}
	}

	triedQueries := make([]string, 0, 5)
	alreadyTried := func(q string) bool {
		for _, prev := range triedQueries {
			if strings.EqualFold(prev, q) {
				return true
			}
		}
		return false
	}

	if !found || len(lyrics.Synced) == 0 {
		triedQueries = append(triedQueries, query)
		searchLyrics, searchFound, notFound, searchErr := c.searchOnce(ctx, baseURL, ua, httpClient, query, artist, track, targetDuration)
		if searchErr != nil && !found {
			return TrackLyrics{}, searchErr
		}
		statusNotFound = notFound
		if searchFound && (len(searchLyrics.Synced) > 0 || !found) {
			lyrics = searchLyrics
			found = true
		}
	}
	fb := FallbackQuery(title, channel)
	if (!found || len(lyrics.Synced) == 0) && fb != "" && !alreadyTried(fb) {
		triedQueries = append(triedQueries, fb)
		fbLyrics, fbFound, _, fbErr := c.searchOnce(ctx, baseURL, ua, httpClient, fb, artist, track, targetDuration)
		if fbErr != nil && !found {
			return TrackLyrics{}, fbErr
		}
		if fbFound && (len(fbLyrics.Synced) > 0 || !found) {
			lyrics = fbLyrics
			found = true
		}
	}
	if !found {
		if core := CoreQuery(title, channel); core != "" && !alreadyTried(core) {
			triedQueries = append(triedQueries, core)
			coreLyrics, coreFound, _, coreErr := c.searchOnce(ctx, baseURL, ua, httpClient, core, artist, track, targetDuration)
			if coreErr != nil {
				return TrackLyrics{}, coreErr
			}
			if coreFound {
				lyrics = coreLyrics
				found = true
			}
		}
	}
	if !found && artist != "" && track != "" {
		pairQuery := artist + " " + track
		if !alreadyTried(pairQuery) {
			triedQueries = append(triedQueries, pairQuery)
			pairLyrics, pairFound, _, pairErr := c.searchOnce(ctx, baseURL, ua, httpClient, pairQuery, artist, track, targetDuration)
			if pairErr != nil {
				return TrackLyrics{}, pairErr
			}
			if pairFound {
				lyrics = pairLyrics
				found = true
			}
		}
	}
	if !found && collabArtist != "" && track != "" && !strings.EqualFold(collabArtist, artist) {
		collabQuery := collabArtist + " " + track
		if !alreadyTried(collabQuery) {
			triedQueries = append(triedQueries, collabQuery)
			collabLyrics, collabFound, _, collabErr := c.searchOnce(ctx, baseURL, ua, httpClient, collabQuery, collabArtist, track, targetDuration)
			if collabErr != nil {
				return TrackLyrics{}, collabErr
			}
			if collabFound {
				lyrics = collabLyrics
				found = true
			}
		}
	}
	if !found {
		_ = statusNotFound
		c.setCached(cacheKey, cacheEntry{err: ErrNotFound, videoDur: targetDuration})
		return TrackLyrics{}, ErrNotFound
	}

	if targetDuration > 0 {
		c.storeValidatedLRCCache(videoID, query, targetDuration, lyrics)
	} else {
		c.setCached(noDurKey, cacheEntry{lyrics: cloneTrackLyrics(lyrics)})
		c.saveDiskCache("lrc:"+noDurKey, lyrics, 0)
	}
	return cloneTrackLyrics(lyrics), nil
}

func (c *Client) storeValidatedLRCCache(videoID, cleanedQuery string, targetDuration float64, lyrics TrackLyrics) {
	if targetDuration <= 0 {
		return
	}
	baseKey, ok := buildCacheKey(videoID, cleanedQuery)
	if !ok {
		return
	}
	durKey := buildDurationCacheKey(baseKey, targetDuration)
	noDurKey := buildNoDurCacheKey(baseKey)
	c.setCached(durKey, cacheEntry{lyrics: cloneTrackLyrics(lyrics), videoDur: targetDuration})
	c.setCached(baseKey, cacheEntry{lyrics: cloneTrackLyrics(lyrics), videoDur: targetDuration})
	c.setCached(noDurKey, cacheEntry{lyrics: cloneTrackLyrics(lyrics), videoDur: targetDuration})
	c.saveDiskCache("lrc:"+baseKey, lyrics, targetDuration)
}

func (c *Client) fetchYouTubeCached(ctx context.Context, endpoint, videoID, prefLang string, preferOrig bool) (TrackLyrics, float64, error) {
	normLang := normalizeCaptionLang(prefLang)
	vid := strings.TrimSpace(videoID)
	ytKey := "yt:" + normLang + ":" + vid
	if entry, hit := c.getYTCached(ytKey); hit {
		return cloneTrackLyrics(entry.lyrics), entry.videoDur, entry.err
	}
	if diskLyrics, diskDur, hit := c.loadDiskCache(ytKey); hit {
		c.setYTCached(ytKey, cacheEntry{lyrics: cloneTrackLyrics(diskLyrics), videoDur: diskDur})
		return cloneTrackLyrics(diskLyrics), diskDur, nil
	}

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = defaultHTTPClient
	}

	lyrics, videoDur, err := fetchYouTubeCaptionsWithMeta(ctx, httpClient, endpoint, vid, normLang, preferOrig)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			c.setYTCached(ytKey, cacheEntry{err: ErrNotFound, videoDur: videoDur})
		}
		return TrackLyrics{}, videoDur, err
	}

	c.setYTCached(ytKey, cacheEntry{lyrics: cloneTrackLyrics(lyrics), videoDur: videoDur})
	c.saveDiskCache(ytKey, lyrics, videoDur)
	return cloneTrackLyrics(lyrics), videoDur, nil
}

func (c *Client) getExactLRCLib(ctx context.Context, baseURL, ua string, httpClient *http.Client, artist, track, query string, targetDuration float64) (TrackLyrics, bool, error) {
	params := url.Values{}
	params.Set("artist_name", artist)
	params.Set("track_name", track)
	params.Set("duration", strconv.Itoa(int(math.Round(targetDuration))))
	getURL := baseURL + "/api/get?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, getURL, nil)
	if err != nil {
		return TrackLyrics{}, false, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, false, ctxErr
		}
		return TrackLyrics{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return TrackLyrics{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return TrackLyrics{}, false, fmt.Errorf("lyrics: /api/get status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return TrackLyrics{}, false, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return TrackLyrics{}, false, nil
	}
	// Compatibility with test servers returning a JSON array regardless of path.
	if trimmed[0] == '[' {
		var items []lrclibSearchItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return TrackLyrics{}, false, err
		}
		tl, ok := selectBestLyrics(items, query, artist, track, targetDuration)
		return tl, ok, nil
	}

	var item lrclibSearchItem
	if err := json.Unmarshal(trimmed, &item); err != nil {
		return TrackLyrics{}, false, err
	}
	if item.Instrumental {
		return TrackLyrics{}, false, nil
	}
	tl, ok := selectBestLyrics([]lrclibSearchItem{item}, query, artist, track, targetDuration)
	if !ok {
		return TrackLyrics{}, false, nil
	}
	// If /api/get returned incomplete synced lyrics, let /api/search look for a fuller version.
	if len(tl.Synced) > 0 && !isSyncedComplete(tl.Synced, tl.Plain, tl.Duration) {
		return TrackLyrics{}, false, nil
	}
	return tl, true, nil
}

func (c *Client) searchOnce(ctx context.Context, baseURL, ua string, httpClient *http.Client, query, artist, track string, targetDuration float64) (TrackLyrics, bool, bool, error) {
	searchURL := baseURL + "/api/search?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return TrackLyrics{}, false, false, fmt.Errorf("lyrics: build request: %w", err)
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, false, false, ctxErr
		}
		return TrackLyrics{}, false, false, fmt.Errorf("lyrics: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return TrackLyrics{}, false, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return TrackLyrics{}, false, false, fmt.Errorf("lyrics: unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, false, false, ctxErr
		}
		return TrackLyrics{}, false, false, fmt.Errorf("lyrics: read response: %w", err)
	}

	var items []lrclibSearchItem
	if err := json.Unmarshal(body, &items); err != nil {
		return TrackLyrics{}, false, false, fmt.Errorf("lyrics: decode response: %w", err)
	}

	lyrics, found := selectBestLyrics(items, query, artist, track, targetDuration)
	return lyrics, found, false, nil
}

func (c *Client) getCached(key string) (cacheEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.cache == nil {
		return cacheEntry{}, false
	}
	entry, ok := c.cache[key]
	return entry, ok
}

func (c *Client) setCached(key string, entry cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		c.cache = make(map[string]cacheEntry)
	}
	c.cache[key] = entry
}

func (c *Client) getYTCached(key string) (cacheEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.ytCache == nil {
		return cacheEntry{}, false
	}
	entry, ok := c.ytCache[key]
	return entry, ok
}

func (c *Client) setYTCached(key string, entry cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ytCache == nil {
		c.ytCache = make(map[string]cacheEntry)
	}
	c.ytCache[key] = entry
}

func (c *Client) hasValidYTCache(videoID, prefLang string) bool {
	vid := strings.TrimSpace(videoID)
	if vid == "" {
		return false
	}
	normLang := normalizeCaptionLang(prefLang)
	if entry, ok := c.getYTCached("yt:" + normLang + ":" + vid); ok && entry.err == nil && len(entry.lyrics.Synced) > 0 {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	suffix := ":" + vid
	for k, entry := range c.ytCache {
		if strings.HasPrefix(k, "yt:") && strings.HasSuffix(k, suffix) && entry.err == nil && len(entry.lyrics.Synced) > 0 {
			return true
		}
	}
	return false
}

func (c *Client) hasValidLRCCache(videoID, title, channel string, duration float64) bool {
	baseKey, ok := buildCacheKey(videoID, CleanQuery(title, channel))
	if !ok {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.cache == nil {
		return false
	}
	isValid := func(e cacheEntry) bool {
		return e.err == nil && (len(e.lyrics.Synced) > 0 || len(e.lyrics.Plain) > 0)
	}
	if duration > 0 {
		if entry, hit := c.cache[buildDurationCacheKey(baseKey, duration)]; hit && isValid(entry) {
			return true
		}
	} else {
		if entry, hit := c.cache[buildNoDurCacheKey(baseKey)]; hit && isValid(entry) {
			return true
		}
	}
	if entry, hit := c.cache[baseKey]; hit && isValid(entry) {
		return true
	}
	prefix := baseKey + "@dur:"
	for k, entry := range c.cache {
		if strings.HasPrefix(k, prefix) && isValid(entry) {
			return true
		}
	}
	return false
}

func buildCacheKey(videoID, cleanedQuery string) (string, bool) {
	if vid := strings.TrimSpace(videoID); vid != "" {
		return "id:" + vid, true
	}
	if q := strings.ToLower(strings.TrimSpace(cleanedQuery)); q != "" {
		return "q:" + q, true
	}
	return "", false
}

func buildNoDurCacheKey(baseKey string) string {
	if after, ok := strings.CutPrefix(baseKey, "id:"); ok {
		return "id-nodur:" + after
	}
	if after, ok := strings.CutPrefix(baseKey, "q:"); ok {
		return "q-nodur:" + after
	}
	return baseKey + "-nodur"
}

func buildDurationCacheKey(baseKey string, targetDuration float64) string {
	if targetDuration <= 0 {
		return buildNoDurCacheKey(baseKey)
	}
	return fmt.Sprintf("%s@dur:%d", baseKey, int(math.Round(targetDuration)))
}

func cloneTrackLyrics(in TrackLyrics) TrackLyrics {
	out := in
	if len(in.Synced) > 0 {
		out.Synced = make([]Line, len(in.Synced))
		copy(out.Synced, in.Synced)
		for i := range out.Synced {
			if len(in.Synced[i].Words) > 0 {
				out.Synced[i].Words = make([]WordCue, len(in.Synced[i].Words))
				copy(out.Synced[i].Words, in.Synced[i].Words)
			}
		}
	}
	if len(in.Plain) > 0 {
		out.Plain = make([]string, len(in.Plain))
		copy(out.Plain, in.Plain)
	}
	return out
}

const (
	rejectedLRCLibScore          = -1000.0
	minAcceptableSyncedWithDur   = 35.0
	minAcceptableSyncedNoDur     = 25.0
	minAcceptablePlainWithLex    = 10.0
	minLexicalTitleOverlapSolo   = 0.45
	minLexicalTitleWithArtist    = 0.34
	minLexicalArtistOverlapFloor = 0.50
)

func selectBestLyricsForDuration(items []lrclibSearchItem, targetDuration float64) (TrackLyrics, bool) {
	return selectBestLyrics(items, "", "", "", targetDuration)
}

func selectBestLyrics(items []lrclibSearchItem, query, wantArtist, wantTrack string, targetDuration float64) (TrackLyrics, bool) {
	queryTokens := tokenizeForMatch(query)
	artistTokens := tokenizeForMatch(wantArtist)
	trackTokens := tokenizeForMatch(wantTrack)
	foldedWantTrack := foldDiacritics(wantTrack)
	hasLexicalQuery := len(queryTokens) > 0 || len(artistTokens) > 0 || len(trackTokens) > 0 || foldedWantTrack != ""
	wantRemix := containsRemixToken(query + " " + wantTrack)

	minSyncedScore := -1.0
	minPlainScore := -1.0
	if hasLexicalQuery {
		minPlainScore = minAcceptablePlainWithLex
		if targetDuration > 0 {
			minSyncedScore = minAcceptableSyncedWithDur
		} else {
			minSyncedScore = minAcceptableSyncedNoDur
		}
	}

	var (
		bestSynced      TrackLyrics
		bestSyncedScore float64
		hasSynced       bool
		bestPlain       TrackLyrics
		bestPlainScore  float64
		hasPlain        bool
	)

	for idx, item := range items {
		if item.Instrumental {
			continue
		}
		synced := ParseLRC(item.SyncedLyrics)
		plain := splitNonEmptyLines(item.PlainLyrics)
		if len(synced) == 0 && len(plain) == 0 {
			continue
		}

		candTrack := firstNonEmpty(item.TrackName, item.Name)
		candArtist := strings.TrimSpace(item.ArtistName)
		score := scoreLRCLibCandidate(candArtist, candTrack, item.Duration, synced, plain, queryTokens, artistTokens, trackTokens, foldedWantTrack, wantRemix, targetDuration, idx)
		if hasLexicalQuery && score < 0 {
			continue
		}

		if len(synced) > 0 {
			if score >= minSyncedScore && (!hasSynced || score > bestSyncedScore) {
				bestSynced = TrackLyrics{
					Synced:     synced,
					Plain:      plain,
					TrackName:  candTrack,
					ArtistName: candArtist,
					Source:     SourceLRCLib,
					Duration:   item.Duration,
				}
				bestSyncedScore = score
				hasSynced = true
			} else if len(plain) > 0 && score < minSyncedScore {
				// If synced lyrics on this item are rejected (e.g. severely truncated),
				// evaluate whether its plain lyrics still pass on their own.
				plainScore := scoreLRCLibCandidate(candArtist, candTrack, item.Duration, nil, plain, queryTokens, artistTokens, trackTokens, foldedWantTrack, wantRemix, targetDuration, idx)
				if plainScore >= minPlainScore && (!hasPlain || plainScore > bestPlainScore) {
					bestPlain = TrackLyrics{
						Plain:      plain,
						TrackName:  candTrack,
						ArtistName: candArtist,
						Source:     SourceLRCLib,
						Duration:   item.Duration,
					}
					bestPlainScore = plainScore
					hasPlain = true
				}
			}
		} else if len(plain) > 0 {
			if score >= minPlainScore && (!hasPlain || score > bestPlainScore) {
				bestPlain = TrackLyrics{
					Plain:      plain,
					TrackName:  candTrack,
					ArtistName: candArtist,
					Source:     SourceLRCLib,
					Duration:   item.Duration,
				}
				bestPlainScore = score
				hasPlain = true
			}
		}
	}

	if hasSynced && bestSyncedScore >= minSyncedScore {
		return bestSynced, true
	}
	if hasPlain && bestPlainScore >= minPlainScore {
		return bestPlain, true
	}
	return TrackLyrics{}, false
}

func evaluateLexicalSimilarity(
	candArtist, candTrack string,
	queryTokens, artistTokens, trackTokens []string,
	foldedWantTrack string,
) (titleOv, strictArtistOv, softArtistOv, queryOv float64, passesFloor bool) {
	hasLex := len(queryTokens) > 0 || len(artistTokens) > 0 || len(trackTokens) > 0 || foldedWantTrack != ""
	if !hasLex {
		return 0, 0, 0, 0, true
	}

	candTrackTokens := tokenizeForMatch(candTrack)
	candArtistTokens := tokenizeForMatch(candArtist)
	combinedCand := tokenizeForMatch(candArtist + " " + candTrack)

	titleOv = tokenOverlapScore(trackTokens, candTrackTokens)
	if len(trackTokens) == 0 && foldedWantTrack != "" && foldedWantTrack == foldDiacritics(candTrack) {
		titleOv = 1.0
	}

	strictArtistOv = tokenOverlapScore(artistTokens, candArtistTokens)
	softArtistOv = strictArtistOv
	if softArtistOv == 0 && len(artistTokens) > 0 {
		softArtistOv = tokenOverlapScore(artistTokens, combinedCand) * 0.7
	}

	if len(queryTokens) > 0 {
		queryOv = tokenOverlapScore(queryTokens, combinedCand)
	}

	// Support reversed "Track - Artist" titles uploaded by third-party channels.
	if len(trackTokens) > 0 && len(artistTokens) > 0 {
		swappedTitle := tokenOverlapScore(artistTokens, candTrackTokens)
		swappedArtist := tokenOverlapScore(trackTokens, candArtistTokens)
		if swappedTitle >= 0.50 && swappedArtist >= 0.50 && (swappedTitle+swappedArtist) > (titleOv+strictArtistOv) {
			titleOv = swappedTitle
			strictArtistOv = swappedArtist
			softArtistOv = swappedArtist
		}
	}

	// Support unseparated "Artist Track" titles where wantTrack holds both artist and track tokens.
	if titleOv < minLexicalTitleOverlapSolo && len(trackTokens) >= 3 && len(candTrackTokens) > 0 && len(candArtistTokens) > 0 {
		trackCov := tokenSubsetRatio(candTrackTokens, trackTokens)
		artistCov := tokenSubsetRatio(candArtistTokens, trackTokens)
		if trackCov >= 0.60 && artistCov >= 0.50 {
			if promoted := trackCov * 0.75; promoted > titleOv {
				titleOv = promoted
			}
			if artistCov > strictArtistOv {
				strictArtistOv = artistCov
				softArtistOv = artistCov
			}
		}
	}

	switch {
	case len(trackTokens) > 0 || foldedWantTrack != "":
		passesFloor = titleOv >= minLexicalTitleOverlapSolo ||
			(titleOv >= minLexicalTitleWithArtist && strictArtistOv >= minLexicalArtistOverlapFloor)
	case len(queryTokens) > 0:
		passesFloor = queryOv >= minLexicalTitleOverlapSolo
	case len(artistTokens) > 0:
		passesFloor = strictArtistOv >= minLexicalArtistOverlapFloor
	default:
		passesFloor = true
	}
	return titleOv, strictArtistOv, softArtistOv, queryOv, passesFloor
}

func isLRCHighConfidenceMatch(lrc TrackLyrics, title, channel string) bool {
	wantArtist, wantTrack := ExtractArtistTrack(title, channel)
	query := CleanQuery(title, channel)
	titleOv, strictArtistOv, _, _, passesFloor := evaluateLexicalSimilarity(
		lrc.ArtistName,
		lrc.TrackName,
		tokenizeForMatch(query),
		tokenizeForMatch(wantArtist),
		tokenizeForMatch(wantTrack),
		foldDiacritics(wantTrack),
	)
	if !passesFloor || titleOv < minLexicalTitleOverlapSolo {
		return false
	}
	artistTokens := tokenizeForMatch(wantArtist)
	if len(artistTokens) > 0 && strictArtistOv < 0.45 {
		return false
	}
	return true
}

func scoreLRCLibCandidate(
	candArtist, candTrack string,
	candDur float64,
	synced []Line,
	plain []string,
	queryTokens, artistTokens, trackTokens []string,
	foldedWantTrack string,
	wantRemix bool,
	targetDuration float64,
	rankIdx int,
) float64 {
	titleOv, _, softArtistOv, queryOv, passesFloor := evaluateLexicalSimilarity(
		candArtist, candTrack, queryTokens, artistTokens, trackTokens, foldedWantTrack,
	)
	if !passesFloor {
		return rejectedLRCLibScore
	}

	// Slight tie-breaker favoring LRCLib's earlier search rank.
	score := -float64(rankIdx) * 0.05

	// 1. Duration proximity (strongest signal for sync accuracy once lexical floor passes).
	if targetDuration > 0 {
		if candDur > 0 {
			diff := math.Abs(candDur - targetDuration)
			switch {
			case diff <= 2.0:
				score += 60.0 - diff*2.0
			case diff <= 6.0:
				score += 48.0 - (diff-2.0)*3.0
			case diff <= 15.0:
				score += 28.0 - (diff-6.0)*2.0
			case diff <= 30.0:
				score += 8.0 - (diff-15.0)*1.0
			default:
				score -= math.Min(60.0, diff*0.8)
			}
		} else {
			score -= 10.0
		}
	}

	// 2. Artist & track text relevance (diacritic-folded).
	if len(artistTokens) > 0 || len(trackTokens) > 0 || len(queryTokens) > 0 || foldedWantTrack != "" {
		if len(trackTokens) > 0 || foldedWantTrack != "" {
			score += 24.0 * titleOv
		}
		if len(artistTokens) > 0 {
			score += 20.0 * softArtistOv
		}
		if len(queryTokens) > 0 {
			score += 12.0 * queryOv
		}
		if !wantRemix && containsRemixToken(candTrack+" "+candArtist) {
			score -= 22.0
		}
	}

	// 3. Completeness check (prevents picking truncated 18-line synced hits over full 50-line ones).
	if len(synced) > 0 {
		if isSyncedComplete(synced, plain, candDur) {
			score += 18.0
		} else {
			score -= 24.0
		}
		if len(synced) >= 8 {
			score += 4.0
		}
	}

	return score
}

func isSyncedComplete(synced []Line, plain []string, dur float64) bool {
	if len(synced) == 0 {
		return false
	}
	if len(plain) >= 12 && float64(len(synced)) < float64(len(plain))*0.55 {
		return false
	}
	if dur >= 90 && len(synced) >= 4 {
		lastTime := synced[len(synced)-1].Time
		if lastTime < dur*0.48 {
			return false
		}
	}
	return true
}

func containsRemixToken(s string) bool {
	low := strings.ToLower(s)
	for _, tok := range []string{"remix", "karaoke", "instrumental", "sped up", "slowed", "nightcore", "8d", "cover", "tribute", "acoustic version"} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func splitNonEmptyLines(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.TrimPrefix(raw, "\ufeff")
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	rawLines := strings.Split(normalized, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		cleaned := sanitizeLyricLine(line)
		if cleaned != "" {
			lines = append(lines, cleaned)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return lines
}

var (
	parenNoiseRe      = regexp.MustCompile(`\([^)]*\)`)
	bracketNoiseRe    = regexp.MustCompile(`\[[^\]]*\]`)
	cjkBracketNoiseRe = regexp.MustCompile(`【[^】]*】`)
	noiseKeywordRe    = regexp.MustCompile(`(?i)\b(?:official|oficial|lyrics?|letra|audio|video|videoclip|visualizer|en\s+vivo|concierto|vivo|directo|ac[uú]stico|unplugged|session|sesi[oó]n|versi[oó]n|version|edit(?:ed)?|restored|completo|karaoke|hd|hq|4k|8k|1080p|720p|uhd|mv|m/v|remaster(?:ed)?|explicit|clean|topic|subtitul\w*|sub\.?\s*espa[ñn]ol|featuring)\b|(?i)^(?:live(?:\s+(?:at|in|from|session|version|performance))?)$|(?i)\b(?:ft|feat)(?:\.|\b)`)
	trailingPipeRe    = regexp.MustCompile(`(?i)(?:\s+[\|\-–—]\s*)(?:official(?:\s+(?:music\s+)?(?:video|audio|lyric\s+video|visualizer))?|video\s+oficial|audio\s+oficial|lyrics?|hd|4k|en\s+vivo)\s*$`)
	trailingPipeAnyRe = regexp.MustCompile(`\s*\|.*$`)
	channelSuffixRe   = regexp.MustCompile(`(?i)(?:\s+-\s*topic|\s+(?:oficial|official))$`)
	vevoSuffixRe      = regexp.MustCompile(`(?i)vevo$`)
	featClauseRe      = regexp.MustCompile(`(?i)\b(?:ft\.?|feat\.?|featuring|prod\.?\s+by)\s+[^-–—\(\[\|]+`)
)

// CoreQuery aggressively strips parentheticals, feat./prod. credits, extra hyphenated
// subtitles, and VEVO suffixes for a third-chance LRCLib search when prior queries miss.
func CoreQuery(rawTitle, channel string) string {
	s := strings.TrimSpace(rawTitle)
	if s != "" {
		s = parenNoiseRe.ReplaceAllString(s, " ")
		s = bracketNoiseRe.ReplaceAllString(s, " ")
		s = cjkBracketNoiseRe.ReplaceAllString(s, " ")
		s = trailingPipeAnyRe.ReplaceAllString(s, "")
		s = featClauseRe.ReplaceAllString(s, " ")
		s = stripStandaloneFeatTokens(s)
		s = trimDanglingSeparators(s)
		s = collapseSpaces(s)
		if parts := strings.Split(s, " - "); len(parts) >= 3 {
			s = strings.TrimSpace(parts[0]) + " - " + strings.TrimSpace(parts[1])
		}
	}
	ch := cleanChannelName(channel)
	if ch != "" {
		ch = vevoSuffixRe.ReplaceAllString(ch, "")
		ch = collapseSpaces(ch)
	}
	if s == "" {
		return ch
	}
	if ch == "" || strings.Contains(strings.ToLower(s), strings.ToLower(ch)) || hasArtistSeparator(s) {
		return s
	}
	return ch + " " + s
}

// FallbackQuery strips all parenthetical/bracketed tags and trailing pipe metadata
// for a secondary LRCLib search when the primary cleaned query yields no matches.
func FallbackQuery(rawTitle, channel string) string {
	s := strings.TrimSpace(rawTitle)
	if s != "" {
		s = parenNoiseRe.ReplaceAllString(s, " ")
		s = bracketNoiseRe.ReplaceAllString(s, " ")
		s = cjkBracketNoiseRe.ReplaceAllString(s, " ")
		s = trailingPipeAnyRe.ReplaceAllString(s, "")
		s = stripStandaloneFeatTokens(s)
		s = trimDanglingSeparators(s)
		s = collapseSpaces(s)
	}
	ch := cleanChannelName(channel)
	if s == "" {
		return ch
	}
	if ch == "" || strings.Contains(strings.ToLower(s), strings.ToLower(ch)) || hasArtistSeparator(s) {
		return s
	}
	return ch + " " + s
}

// CleanQuery strips common YouTube title noise (such as "(Official Video)",
// "[Official Audio]", "(Lyrics)", "[HD]", "[4K]", "(En Vivo)", "(Audio Oficial)",
// "ft.", "feat.", and redundant whitespace) and combines the cleaned channel when
// it is not already represented in the title.
func CleanQuery(rawTitle, channel string) string {
	title := cleanTitleText(rawTitle)
	ch := cleanChannelName(channel)

	if title == "" {
		return ch
	}
	if ch == "" {
		return title
	}

	lowerTitle := strings.ToLower(title)
	lowerCh := strings.ToLower(ch)
	if strings.Contains(lowerTitle, lowerCh) || hasArtistSeparator(title) {
		return title
	}
	return ch + " " + title
}

func cleanTitleText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	stripIfNoise := func(match string) string {
		runes := []rune(match)
		if len(runes) < 2 {
			return match
		}
		inner := strings.TrimSpace(string(runes[1 : len(runes)-1]))
		if inner == "" || noiseKeywordRe.MatchString(inner) {
			return " "
		}
		return match
	}

	s = parenNoiseRe.ReplaceAllStringFunc(s, stripIfNoise)
	s = bracketNoiseRe.ReplaceAllStringFunc(s, stripIfNoise)
	s = cjkBracketNoiseRe.ReplaceAllStringFunc(s, stripIfNoise)
	s = stripStandaloneFeatTokens(s)
	s = trailingPipeRe.ReplaceAllString(s, "")

	s = trimDanglingSeparators(s)
	return collapseSpaces(s)
}

func stripStandaloneFeatTokens(s string) string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		lower := strings.ToLower(f)
		if lower == "ft." || lower == "ft" || lower == "feat." || lower == "feat" || lower == "featuring" {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

func cleanChannelName(raw string) string {
	s := collapseSpaces(raw)
	if s == "" {
		return ""
	}
	if strings.EqualFold(s, "YouTube") {
		return ""
	}
	s = channelSuffixRe.ReplaceAllString(s, "")
	s = collapseSpaces(s)
	if strings.EqualFold(s, "YouTube") {
		return ""
	}
	return s
}

func hasArtistSeparator(s string) bool {
	return strings.Contains(s, " - ") || strings.Contains(s, " – ") || strings.Contains(s, " — ")
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func trimDanglingSeparators(s string) string {
	for {
		trimmed := strings.TrimSpace(s)
		next := strings.TrimRight(trimmed, "-–—|/")
		next = strings.TrimLeft(next, "-–—|/")
		next = strings.TrimSpace(next)
		if next == trimmed {
			return next
		}
		s = next
	}
}

// ParseLRC parses LRC lyric text supporting [mm:ss.xx], [mm:ss.xxx], [mm:ss:xx],
// [mm:ss,xx], [h:mm:ss.xx], and [m:ss] timestamps (including multi-timestamp and
// inline-timestamp lines), applies [offset:±ms], strips Enhanced LRC <mm:ss.xx>
// tags and terminal control noise, records empty timestamp breaks as EndTime on
// the preceding verse, and returns lines sorted ascending by Time.
func ParseLRC(raw string) []Line {
	raw = strings.TrimPrefix(raw, "\ufeff")
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	type rawEvent struct {
		time    float64
		endTime float64
		text    string
		words   []WordCue
		isBreak bool
	}

	var events []rawEvent
	offsetSec := 0.0

	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(strings.TrimPrefix(rawLine, "\ufeff"))
		if line == "" || !strings.HasPrefix(line, "[") {
			continue
		}

		// Parse [offset:±ms] metadata tag (standard LRC: positive shifts lyrics earlier).
		if strings.HasPrefix(strings.ToLower(line), "[offset:") {
			if closeIdx := strings.IndexByte(line, ']'); closeIdx > 8 {
				valStr := strings.TrimSpace(line[8:closeIdx])
				if ms, err := strconv.ParseFloat(valStr, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
					if ms < -60000 {
						ms = -60000
					} else if ms > 60000 {
						ms = 60000
					}
					offsetSec = ms / 1000.0
				}
			}
			continue
		}

		var timestamps []float64
		rest := line
		for strings.HasPrefix(rest, "[") {
			closeIdx := strings.IndexByte(rest, ']')
			if closeIdx <= 1 {
				break
			}
			tag := strings.TrimSpace(rest[1:closeIdx])
			ts, ok := parseLRCTimestamp(tag)
			if !ok {
				break
			}
			timestamps = append(timestamps, ts)
			rest = strings.TrimSpace(rest[closeIdx+1:])
		}

		if len(timestamps) == 0 {
			continue
		}

		// Handle inline mid-line [mm:ss.xx] timestamps when present.
		segments := splitInlineLRCTimestamps(timestamps, rest)
		for _, seg := range segments {
			text := sanitizeLyricLine(seg.text)
			baseTS := seg.times[0]
			parsedWords, trailingEnd := parseEnhancedLRCWords(seg.text, baseTS)
			for _, ts := range seg.times {
				if text == "" {
					events = append(events, rawEvent{time: ts, isBreak: true})
				} else {
					delta := ts - baseTS
					var evWords []WordCue
					if len(parsedWords) >= 2 {
						evWords = make([]WordCue, len(parsedWords))
						for i, w := range parsedWords {
							wt := w.Time + delta
							if wt < 0 {
								wt = 0
							}
							evWords[i] = WordCue{Time: wt, Text: w.Text}
						}
					}
					var evEnd float64
					if trailingEnd > baseTS {
						evEnd = trailingEnd + delta
					}
					events = append(events, rawEvent{time: ts, endTime: evEnd, text: text, words: evWords})
				}
			}
		}
	}

	if len(events) == 0 {
		return nil
	}

	if offsetSec != 0 {
		for i := range events {
			t := events[i].time - offsetSec
			if t < 0 {
				t = 0
			}
			events[i].time = t
			if events[i].endTime > 0 {
				et := events[i].endTime - offsetSec
				if et < 0 {
					et = 0
				}
				events[i].endTime = et
			}
			for j := range events[i].words {
				wt := events[i].words[j].Time - offsetSec
				if wt < 0 {
					wt = 0
				}
				events[i].words[j].Time = wt
			}
		}
	}

	sort.SliceStable(events, func(i, j int) bool {
		return events[i].time < events[j].time
	})

	lines := make([]Line, 0, len(events))
	for _, ev := range events {
		if ev.isBreak {
			if len(lines) > 0 && lines[len(lines)-1].EndTime == 0 && ev.time > lines[len(lines)-1].Time {
				lines[len(lines)-1].EndTime = ev.time
			}
			continue
		}
		lines = append(lines, Line{Time: ev.time, EndTime: ev.endTime, Text: ev.text, Words: ev.words})
	}

	if len(lines) == 0 {
		return nil
	}
	return lines
}

type inlineLRCSegment struct {
	times []float64
	text  string
}

func splitInlineLRCTimestamps(leading []float64, rest string) []inlineLRCSegment {
	if !strings.ContainsRune(rest, '[') {
		return []inlineLRCSegment{{times: leading, text: rest}}
	}
	var out []inlineLRCSegment
	curTimes := leading
	var textBuf strings.Builder
	i := 0
	for i < len(rest) {
		if rest[i] == '[' {
			if closeRel := strings.IndexByte(rest[i+1:], ']'); closeRel > 0 {
				tag := strings.TrimSpace(rest[i+1 : i+1+closeRel])
				if ts, ok := parseLRCTimestamp(tag); ok {
					out = append(out, inlineLRCSegment{times: curTimes, text: textBuf.String()})
					textBuf.Reset()
					curTimes = []float64{ts}
					i = i + 1 + closeRel + 1
					continue
				}
			}
		}
		textBuf.WriteByte(rest[i])
		i++
	}
	out = append(out, inlineLRCSegment{times: curTimes, text: textBuf.String()})
	return out
}

func parseLRCTimestamp(tag string) (float64, bool) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return 0, false
	}

	// Support [h:mm:ss.xx] or [mm:ss:xx] (colon centiseconds) as well as [mm:ss.xx] / [mm:ss,xx].
	parts := strings.Split(tag, ":")
	switch len(parts) {
	case 2:
		mins, ok := parseNonNegIntToken(parts[0])
		if !ok {
			return 0, false
		}
		secStr := strings.ReplaceAll(parts[1], ",", ".")
		if !isValidSecondsToken(secStr) {
			return 0, false
		}
		secs, err := strconv.ParseFloat(secStr, 64)
		if err != nil || math.IsNaN(secs) || secs < 0 || secs >= 60 {
			return 0, false
		}
		return float64(mins)*60 + secs, true

	case 3:
		// Disambiguate [mm:ss:xx] (2-3 digit centi/milliseconds, no dot in parts[2]) vs [h:mm:ss.xx].
		if strings.ContainsAny(parts[2], ".,") {
			hrs, ok1 := parseNonNegIntToken(parts[0])
			mins, ok2 := parseNonNegIntToken(parts[1])
			if !ok1 || !ok2 || mins >= 60 {
				return 0, false
			}
			secStr := strings.ReplaceAll(parts[2], ",", ".")
			if !isValidSecondsToken(secStr) {
				return 0, false
			}
			secs, err := strconv.ParseFloat(secStr, 64)
			if err != nil || math.IsNaN(secs) || secs < 0 || secs >= 60 {
				return 0, false
			}
			return float64(hrs)*3600 + float64(mins)*60 + secs, true
		}
		// [mm:ss:xx] or [mm:ss:xxx]
		mins, ok1 := parseNonNegIntToken(parts[0])
		secsInt, ok2 := parseNonNegIntToken(parts[1])
		fracStr := parts[2]
		if !ok1 || !ok2 || secsInt >= 60 || len(fracStr) == 0 || len(fracStr) > 3 {
			return 0, false
		}
		if _, ok3 := parseNonNegIntToken(fracStr); !ok3 {
			return 0, false
		}
		secVal, err := strconv.ParseFloat(fmt.Sprintf("%d.%s", secsInt, fracStr), 64)
		if err != nil || math.IsNaN(secVal) {
			return 0, false
		}
		return float64(mins)*60 + secVal, true

	default:
		return 0, false
	}
}

func parseNonNegIntToken(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

func isValidSecondsToken(s string) bool {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	dotSeen := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			continue
		}
		if c == '.' && !dotSeen && i < len(s)-1 {
			dotSeen = true
			continue
		}
		return false
	}
	return true
}

// ActiveLineIndex returns the index of the active synced lyric line for posSeconds
// (the last line with Time <= posSeconds), or -1 if lines is empty or posSeconds
// precedes lines[0].Time.
func ActiveLineIndex(lines []Line, posSeconds float64) int {
	if len(lines) == 0 || math.IsNaN(posSeconds) || posSeconds < lines[0].Time {
		return -1
	}

	idx := sort.Search(len(lines), func(i int) bool {
		return lines[i].Time > posSeconds
	})
	return idx - 1
}

// parseEnhancedLRCWords extracts word- or syllable-level karaoke cues from inline
// Enhanced LRC <mm:ss.xx> tags and detects an optional trailing end-time tag.
func parseEnhancedLRCWords(raw string, defaultTime float64) (words []WordCue, trailingEnd float64) {
	if !strings.ContainsRune(raw, '<') {
		return nil, 0
	}
	locs := enhancedLRCTagRe.FindAllStringIndex(raw, -1)
	if len(locs) == 0 {
		return nil, 0
	}

	appendCue := func(ts float64, segText string) {
		cleaned := sanitizeWordCueText(segText)
		if cleaned == "" {
			return
		}
		if len(words) == 0 {
			cleaned = strings.TrimLeft(cleaned, " ")
		} else if strings.HasSuffix(words[len(words)-1].Text, " ") && strings.HasPrefix(cleaned, " ") {
			cleaned = strings.TrimLeft(cleaned, " ")
		}
		if cleaned == "" {
			return
		}
		words = append(words, WordCue{Time: ts, Text: cleaned})
	}

	if locs[0][0] > 0 {
		appendCue(defaultTime, raw[:locs[0][0]])
	}

	for i, loc := range locs {
		tag := strings.TrimSpace(raw[loc[0]+1 : loc[1]-1])
		ts, ok := parseLRCTimestamp(tag)
		if !ok {
			ts = defaultTime
		}
		nextStart := len(raw)
		if i+1 < len(locs) {
			nextStart = locs[i+1][0]
		}
		segText := raw[loc[1]:nextStart]
		if i == len(locs)-1 && strings.TrimSpace(segText) == "" {
			if ok && ts > defaultTime {
				trailingEnd = ts
			}
			continue
		}
		appendCue(ts, segText)
	}

	if len(words) > 0 {
		words[len(words)-1].Text = strings.TrimRight(words[len(words)-1].Text, " ")
	}
	if len(words) < 2 {
		return nil, trailingEnd
	}
	return words, trailingEnd
}

// ActiveLineProgress computes [0, 1] vocal sweep progress across lines[active] at pos.
// When lines[active].Words has >= 2 cues, it smoothly interpolates across the exact
// word/syllable character positions at pos; otherwise it falls back to clamped
// line-duration interpolation matching the classic karaoke sweep.
func ActiveLineProgress(lines []Line, active int, pos float64) float64 {
	if active < 0 || active >= len(lines) || math.IsNaN(pos) {
		return 0
	}
	cur := lines[active]
	if len(cur.Words) >= 2 {
		if progress, ok := wordCueLineProgress(lines, active, pos); ok {
			return progress
		}
	}

	elapsed := pos - cur.Time
	if elapsed <= 0 {
		return 0
	}
	dur := 4.0
	if cur.EndTime > cur.Time {
		dur = cur.EndTime - cur.Time
	} else if active+1 < len(lines) {
		dur = lines[active+1].Time - cur.Time
	}
	if dur < 1.2 {
		dur = 1.2
	} else if dur > 9.0 {
		dur = 9.0
	}
	p := elapsed / dur
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

func wordCueLineProgress(lines []Line, active int, pos float64) (float64, bool) {
	cur := lines[active]
	words := cur.Words
	if len(words) < 2 {
		return 0, false
	}

	totalRunes := 0
	runeLens := make([]int, len(words))
	for i, w := range words {
		n := len([]rune(w.Text))
		runeLens[i] = n
		totalRunes += n
	}
	if totalRunes <= 0 {
		return 0, false
	}
	if pos <= words[0].Time {
		return 0, true
	}

	// Find the last word cue with Time <= pos.
	idx := sort.Search(len(words), func(i int) bool {
		return words[i].Time > pos
	}) - 1
	if idx < 0 {
		return 0, true
	}

	startRunes := 0
	for i := 0; i < idx; i++ {
		startRunes += runeLens[i]
	}

	cueStart := words[idx].Time
	var cueEnd float64
	if idx+1 < len(words) {
		cueEnd = words[idx+1].Time
	} else {
		if cur.EndTime > cueStart {
			cueEnd = cur.EndTime
		} else if active+1 < len(lines) && lines[active+1].Time > cueStart {
			cueEnd = lines[active+1].Time
		} else {
			est := math.Max(0.35, float64(runeLens[idx])*0.08)
			if est > 1.5 {
				est = 1.5
			}
			cueEnd = cueStart + est
		}
	}

	frac := 1.0
	if cueEnd > cueStart {
		frac = (pos - cueStart) / (cueEnd - cueStart)
		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}
	}

	p := (float64(startRunes) + frac*float64(runeLens[idx])) / float64(totalRunes)
	if p < 0 {
		return 0, true
	}
	if p > 1 {
		return 1, true
	}
	return p, true
}
