package cast

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	castserver "github.com/e12jassir/iutui/internal/cast/server"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

// StreamSource resolves a video ID into direct stream URLs for casting.
type StreamSource interface {
	WaitOrGetForMode(ctx context.Context, videoID string, audioOnly bool, maxWait time.Duration) (player.ResolvedStream, bool)
}

// Engine adapts a remote cast.Device + local HTTP StreamServer to player.Engine.
type Engine struct {
	dev      Device
	srv      *castserver.Server
	resolver StreamSource

	loadMu     sync.Mutex
	mu         sync.Mutex
	queue      []model.Video
	queuePos   int
	audioOnly  bool
	quality    int
	lastRoute  castserver.RouteDecision
	seekOffset float64
	loadGen    uint64
	loading    bool
	seekTimer  *time.Timer
	currentURI string
	nextURI    string
	nextIdx    int
	preloading bool
	status     player.Status
	subs       map[chan player.Status]struct{}
	pollCancel context.CancelFunc
	closed     bool
	wasPlaying bool
}

// NewEngine creates a Cast Engine targeting dev using srv and resolver.
func NewEngine(dev Device, srv *castserver.Server, resolver StreamSource) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		dev:        dev,
		srv:        srv,
		resolver:   resolver,
		queuePos:   -1,
		nextIdx:    -1,
		quality:    720,
		status:     player.Status{Speed: 1.0, PlaylistPos: -1, Volume: 50},
		subs:       make(map[chan player.Status]struct{}),
		pollCancel: cancel,
	}
	go e.pollLoop(ctx)
	return e
}

// DeviceInfo returns metadata about the connected cast target.
func (e *Engine) DeviceInfo() DeviceInfo {
	return e.dev.Info()
}

// Play starts playing v on the remote device in mode ("audio" or "video"/"window").
func (e *Engine) Play(ctx context.Context, v model.Video, mode string) error {
	return e.PlayFrom(ctx, v, mode, 0)
}

// PlayFrom starts playing v on the remote device beginning at startPos seconds.
func (e *Engine) PlayFrom(ctx context.Context, v model.Video, mode string, startPos float64) error {
	audioOnly := strings.EqualFold(strings.TrimSpace(mode), "audio")

	e.mu.Lock()
	e.queue = []model.Video{v}
	e.queuePos = 0
	e.audioOnly = audioOnly
	e.mu.Unlock()

	return e.loadTrack(ctx, v, audioOnly, startPos)
}

func (e *Engine) buildMediaItem(ctx context.Context, v model.Video, audioOnly bool, startPos float64, quality int) (MediaItem, castserver.RouteDecision, error) {
	spec := castserver.StreamSpec{
		LocalPath: strings.TrimSpace(v.LocalPath),
		AudioOnly: audioOnly,
		IsLive:    v.IsLive,
		StartSec:  startPos,
	}
	var precomputedArt string
	var artWG sync.WaitGroup
	if audioOnly && spec.LocalPath == "" && isStandardYouTubeID(strings.TrimSpace(v.ID)) {
		artWG.Add(1)
		go func() {
			defer artWG.Done()
			precomputedArt = bestArtworkURL(ctx, v, e.srv, e.dev.Info().Host)
		}()
	}

	if spec.LocalPath == "" {
		if e.resolver == nil {
			artWG.Wait()
			return MediaItem{}, castserver.RouteDecision{}, errors.New("cast engine has no stream resolver")
		}
		var st player.ResolvedStream
		var ok bool
		if cr, hasCast := e.resolver.(interface {
			ResolveForCast(ctx context.Context, videoID string, audioOnly bool, maxHeight int) (player.ResolvedStream, bool)
		}); hasCast {
			st, ok = cr.ResolveForCast(ctx, v.ID, audioOnly, quality)
		} else {
			st, ok = e.resolver.WaitOrGetForMode(ctx, v.ID, audioOnly, 12*time.Second)
		}
		if !ok {
			artWG.Wait()
			return MediaItem{}, castserver.RouteDecision{}, fmt.Errorf("could not resolve stream for %s", v.ID)
		}
		spec.VideoURL = st.VideoURL
		spec.AudioURL = st.AudioURL
		uaURL := st.VideoURL
		if audioOnly && st.AudioURL != "" {
			uaURL = st.AudioURL
		} else if uaURL == "" {
			uaURL = st.AudioURL
		}
		spec.UserAgent = player.StreamClientUserAgent(uaURL)
		if strings.TrimSpace(v.Title) == "" && strings.TrimSpace(st.Title) != "" {
			v.Title = st.Title
		}
	}
	artWG.Wait()

	streamURL, dec, err := e.srv.Register(spec, e.dev.Info().Host)
	if err != nil {
		return MediaItem{}, castserver.RouteDecision{}, fmt.Errorf("register cast stream: %w", err)
	}

	effectiveAudioOnly := audioOnly || strings.HasPrefix(strings.ToLower(dec.ContentType), "audio/")
	art := strings.TrimSpace(v.Thumbnail)
	if effectiveAudioOnly {
		if precomputedArt != "" {
			art = precomputedArt
		} else {
			art = bestArtworkURL(ctx, v, e.srv, e.dev.Info().Host)
		}
	}
	dur := parseModelDuration(v.Duration)
	item := MediaItem{
		URL:         streamURL,
		ContentType: dec.ContentType,
		Title:       v.Title,
		Artist:      v.Channel,
		ArtworkURL:  art,
		AudioOnly:   effectiveAudioOnly,
		Seekable:    dec.Mode != castserver.ModeFFmpeg,
		Duration:    dur,
	}
	return item, dec, nil
}

func (e *Engine) loadTrack(ctx context.Context, v model.Video, audioOnly bool, startPos float64) error {
	e.mu.Lock()
	e.loadGen++
	gen := e.loadGen
	if e.seekTimer != nil {
		e.seekTimer.Stop()
		e.seekTimer = nil
	}
	quality := e.quality
	e.mu.Unlock()

	e.loadMu.Lock()
	defer e.loadMu.Unlock()

	e.mu.Lock()
	stale := gen != e.loadGen || e.closed
	if !stale {
		e.loading = true
	}
	e.mu.Unlock()
	if stale {
		return nil
	}
	defer func() {
		e.mu.Lock()
		e.loading = false
		e.mu.Unlock()
	}()

	item, dec, err := e.buildMediaItem(ctx, v, audioOnly, startPos, quality)
	if err != nil {
		return err
	}
	// Pre-start ffmpeg while DLNA Stop + SetAVTransportURI SOAP calls travel over Wi-Fi
	// so the TV's initial probe GET receives muxed bytes immediately from RAM.
	if dec.Mode == castserver.ModeFFmpeg && e.srv != nil {
		e.srv.Prewarm(item.URL)
	}
	if err := e.dev.Load(ctx, item); err != nil {
		return err
	}

	e.mu.Lock()
	if gen != e.loadGen || e.closed {
		e.mu.Unlock()
		return nil
	}
	e.lastRoute = dec
	e.currentURI = item.URL
	e.nextURI = ""
	e.nextIdx = -1
	if dec.Mode == castserver.ModeFFmpeg {
		e.seekOffset = startPos
	} else {
		e.seekOffset = 0
	}
	e.wasPlaying = true
	e.status.Title = item.Title
	e.status.VideoID = v.ID
	e.status.TimePos = startPos
	if item.Duration > 0 {
		e.status.Duration = item.Duration.Seconds()
	}
	e.status.Paused = false
	e.status.IsRunning = true
	e.status.PlaylistCount = len(e.queue)
	e.status.PlaylistPos = e.queuePos
	stCopy := e.status
	e.mu.Unlock()

	e.broadcast(stCopy)
	go e.schedulePostLoadWarmup(gen, v, !audioOnly, quality)
	return nil
}

func (e *Engine) schedulePostLoadWarmup(gen uint64, v model.Video, targetAudioOnly bool, quality int) {
	// Give the TV a 300ms uncontested window to open its playback GET before
	// issuing SetNextAVTransportURI, and 2.5s before warming the opposite mode.
	time.Sleep(300 * time.Millisecond)
	e.mu.Lock()
	active := !e.closed && e.loadGen == gen
	e.mu.Unlock()
	if !active {
		return
	}
	e.preloadNext()

	time.Sleep(2200 * time.Millisecond)
	e.mu.Lock()
	stillActive := !e.closed && e.loadGen == gen
	e.mu.Unlock()
	if !stillActive {
		return
	}
	e.warmAlternateMode(v, targetAudioOnly, quality)
}

// warmAlternateMode pre-resolves the opposite mode (Video while playing Audio, or
// Audio while playing Video) in the background so hot-swapping modes has 0ms resolve latency.
func (e *Engine) warmAlternateMode(v model.Video, targetAudioOnly bool, quality int) {
	if strings.TrimSpace(v.LocalPath) != "" || strings.TrimSpace(v.ID) == "" || e.resolver == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if cr, hasCast := e.resolver.(interface {
		ResolveForCast(ctx context.Context, videoID string, audioOnly bool, maxHeight int) (player.ResolvedStream, bool)
	}); hasCast {
		_, _ = cr.ResolveForCast(ctx, v.ID, targetAudioOnly, quality)
		return
	}
	_, _ = e.resolver.WaitOrGetForMode(ctx, v.ID, targetAudioOnly, 10*time.Second)
}

func (e *Engine) preloadNext() {
	setter, ok := e.dev.(NextURISetter)
	if !ok {
		return
	}
	e.mu.Lock()
	if e.closed || e.preloading || e.queuePos < 0 || e.queuePos+1 >= len(e.queue) {
		e.mu.Unlock()
		return
	}
	nextIdx := e.queuePos + 1
	if e.nextIdx == nextIdx && e.nextURI != "" {
		e.mu.Unlock()
		return
	}
	e.preloading = true
	nextVideo := e.queue[nextIdx]
	audioOnly := e.audioOnly
	quality := e.quality
	gen := e.loadGen
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.preloading = false
		e.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	item, _, err := e.buildMediaItem(ctx, nextVideo, audioOnly, 0, quality)
	if err != nil {
		return
	}
	e.mu.Lock()
	if e.closed || gen != e.loadGen || e.queuePos+1 != nextIdx {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	if err := setter.SetNext(ctx, item); err != nil {
		return
	}
	e.mu.Lock()
	if gen == e.loadGen && e.queuePos+1 == nextIdx {
		e.nextURI = item.URL
		e.nextIdx = nextIdx
	}
	e.mu.Unlock()
}

// Enqueue appends v to the cast queue. If nothing is playing, starts it immediately.
func (e *Engine) Enqueue(ctx context.Context, v model.Video) error {
	e.mu.Lock()
	if len(e.queue) == 0 || e.queuePos < 0 {
		e.mu.Unlock()
		return e.Play(ctx, v, e.modeString())
	}
	e.queue = append(e.queue, v)
	e.status.PlaylistCount = len(e.queue)
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	go e.preloadNext()
	return nil
}

// EnqueueNext inserts v immediately after the current track in the cast queue.
func (e *Engine) EnqueueNext(ctx context.Context, v model.Video) error {
	e.mu.Lock()
	if len(e.queue) == 0 || e.queuePos < 0 {
		e.mu.Unlock()
		return e.Play(ctx, v, e.modeString())
	}
	insertAt := e.queuePos + 1
	if insertAt > len(e.queue) {
		insertAt = len(e.queue)
	}
	e.queue = append(e.queue, model.Video{})
	copy(e.queue[insertAt+1:], e.queue[insertAt:])
	e.queue[insertAt] = v
	e.nextURI = ""
	e.nextIdx = -1
	e.status.PlaylistCount = len(e.queue)
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	go e.preloadNext()
	return nil
}

// EnqueueBatch appends multiple videos to the cast queue and preloads the next track.
func (e *Engine) EnqueueBatch(ctx context.Context, videos []model.Video) error {
	if len(videos) == 0 {
		return nil
	}
	e.mu.Lock()
	if len(e.queue) == 0 || e.queuePos < 0 {
		e.mu.Unlock()
		if err := e.Play(ctx, videos[0], e.modeString()); err != nil {
			return err
		}
		if len(videos) > 1 {
			return e.EnqueueBatch(ctx, videos[1:])
		}
		return nil
	}
	e.queue = append(e.queue, videos...)
	e.status.PlaylistCount = len(e.queue)
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	go e.preloadNext()
	return nil
}

// TogglePause toggles playback between paused and playing on the remote device.
func (e *Engine) TogglePause(ctx context.Context) error {
	e.mu.Lock()
	paused := e.status.Paused
	e.mu.Unlock()

	var err error
	if paused {
		err = e.dev.Play(ctx)
	} else {
		err = e.dev.Pause(ctx)
	}
	if err != nil {
		return err
	}

	e.mu.Lock()
	e.status.Paused = !paused
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	return nil
}

// Pause pauses playback on the remote device.
func (e *Engine) Pause(ctx context.Context) error {
	if err := e.dev.Pause(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	e.status.Paused = true
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	return nil
}

// Next advances to the next track in the cast queue.
func (e *Engine) Next(ctx context.Context) error {
	e.mu.Lock()
	if e.queuePos+1 >= len(e.queue) {
		e.mu.Unlock()
		return nil
	}
	e.queuePos++
	v := e.queue[e.queuePos]
	audioOnly := e.audioOnly
	e.mu.Unlock()
	return e.loadTrack(ctx, v, audioOnly, 0)
}

// Prev returns to the previous track in the cast queue.
func (e *Engine) Prev(ctx context.Context) error {
	e.mu.Lock()
	if e.queuePos <= 0 || len(e.queue) == 0 {
		e.mu.Unlock()
		return nil
	}
	e.queuePos--
	v := e.queue[e.queuePos]
	audioOnly := e.audioOnly
	e.mu.Unlock()
	return e.loadTrack(ctx, v, audioOnly, 0)
}

// Seek seeks relative by seconds. Debounces rapid presses on ffmpeg streams so
// multiple arrow taps coalesce into a single clean TV reload without races.
func (e *Engine) Seek(ctx context.Context, seconds int) error {
	e.mu.Lock()
	target := e.status.TimePos + float64(seconds)
	if target < 0 {
		target = 0
	}
	if e.status.Duration > 2 && target > e.status.Duration-2 {
		target = e.status.Duration - 2
	}
	e.mu.Unlock()
	return e.SeekAbsolute(ctx, target)
}

// SeekAbsolute seeks to pos seconds on the remote device.
func (e *Engine) SeekAbsolute(ctx context.Context, pos float64) error {
	if pos < 0 {
		pos = 0
	}
	e.mu.Lock()
	if e.status.Duration > 2 && pos > e.status.Duration-2 {
		pos = e.status.Duration - 2
	}
	routeMode := e.lastRoute.Mode
	var cur model.Video
	hasCur := e.queuePos >= 0 && e.queuePos < len(e.queue)
	if hasCur {
		cur = e.queue[e.queuePos]
	}
	audioOnly := e.audioOnly
	e.status.TimePos = pos
	stCopy := e.status
	e.mu.Unlock()

	e.broadcast(stCopy)

	if routeMode != castserver.ModeFFmpeg {
		if err := e.dev.Seek(ctx, time.Duration(pos*float64(time.Second))); err == nil {
			return nil
		}
	}
	if !hasCur {
		return nil
	}

	// Coalesce rapid seeks (e.g. pressing -> -> ->) into a single reload 350ms
	// after the last keypress so we never slam Samsung with concurrent SetAVTransportURI calls.
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.seekOffset = pos
	if e.seekTimer != nil {
		e.seekTimer.Stop()
	}
	e.seekTimer = time.AfterFunc(350*time.Millisecond, func() {
		reloadCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		_ = e.loadTrack(reloadCtx, cur, audioOnly, pos)
	})
	e.mu.Unlock()
	return nil
}

// SetQuality updates the target cast resolution and reloads the current video if playing.
func (e *Engine) SetQuality(ctx context.Context, quality int) {
	e.mu.Lock()
	changed := e.quality != quality
	e.quality = quality
	hasCur := e.queuePos >= 0 && e.queuePos < len(e.queue) && e.status.IsRunning
	var cur model.Video
	if hasCur {
		cur = e.queue[e.queuePos]
	}
	audioOnly := e.audioOnly
	pos := e.status.TimePos
	e.mu.Unlock()

	if changed && hasCur && !audioOnly {
		_ = e.loadTrack(ctx, cur, false, pos)
	}
}

// SetPlaybackProfile updates both cast quality and audioOnly mode, reloading live if needed.
func (e *Engine) SetPlaybackProfile(ctx context.Context, quality int, audioOnly bool) error {
	e.mu.Lock()
	changed := e.quality != quality || e.audioOnly != audioOnly
	e.quality = quality
	e.audioOnly = audioOnly
	hasCur := e.queuePos >= 0 && e.queuePos < len(e.queue) && e.status.IsRunning
	var cur model.Video
	if hasCur {
		cur = e.queue[e.queuePos]
	}
	pos := e.status.TimePos
	e.mu.Unlock()

	if changed && hasCur {
		return e.loadTrack(ctx, cur, audioOnly, pos)
	}
	return nil
}

// AddVolume adjusts remote volume by delta percentage points.
func (e *Engine) AddVolume(ctx context.Context, delta float64) error {
	e.mu.Lock()
	cur := e.status.Volume
	e.mu.Unlock()
	return e.SetVolume(ctx, cur+delta)
}

// SetVolume sets remote volume (0..100).
func (e *Engine) SetVolume(ctx context.Context, vol float64) error {
	clamped := int(math.Round(vol))
	if clamped < 0 {
		clamped = 0
	}
	if clamped > 100 {
		clamped = 100
	}
	if err := e.dev.SetVolume(ctx, clamped); err != nil {
		return err
	}
	e.mu.Lock()
	e.status.Volume = float64(clamped)
	stCopy := e.status
	e.mu.Unlock()
	e.broadcast(stCopy)
	return nil
}

// ToggleVideoMode switches the current cast track between audio-only and video mode live.
// Returns videoOn == true when video mode is now active, matching internal/app's contract.
func (e *Engine) ToggleVideoMode(ctx context.Context) (bool, error) {
	e.mu.Lock()
	e.audioOnly = !e.audioOnly
	audioOnly := e.audioOnly
	videoOn := !audioOnly
	hasCur := e.queuePos >= 0 && e.queuePos < len(e.queue)
	var cur model.Video
	if hasCur {
		cur = e.queue[e.queuePos]
	}
	pos := e.status.TimePos
	isPureAudioLocal := strings.TrimSpace(cur.LocalPath) != "" && strings.HasPrefix(e.lastRoute.ContentType, "audio/")
	e.mu.Unlock()

	// Pure local audio files (.mp3/.flac/.opus) have no video track to reload on the TV.
	if hasCur && !isPureAudioLocal {
		if err := e.loadTrack(ctx, cur, audioOnly, pos); err != nil {
			e.mu.Lock()
			e.audioOnly = !audioOnly
			e.mu.Unlock()
			return !videoOn, err
		}
	}
	return videoOn, nil
}

// Playlist returns the current cast queue as player.PlaylistItems.
func (e *Engine) Playlist(_ context.Context) ([]player.PlaylistItem, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	items := make([]player.PlaylistItem, len(e.queue))
	for i, v := range e.queue {
		items[i] = player.PlaylistItem{
			Index:    i,
			VideoID:  v.ID,
			Title:    v.Title,
			Artist:   v.Channel,
			Duration: v.Duration,
			Current:  i == e.queuePos,
		}
	}
	return items, nil
}

// PlayPlaylistIndex jumps to index in the cast queue.
func (e *Engine) PlayPlaylistIndex(ctx context.Context, index int) error {
	e.mu.Lock()
	if index < 0 || index >= len(e.queue) {
		e.mu.Unlock()
		return nil
	}
	e.queuePos = index
	v := e.queue[index]
	audioOnly := e.audioOnly
	e.mu.Unlock()
	return e.loadTrack(ctx, v, audioOnly, 0)
}

// Status returns a snapshot of the current cast playback state.
func (e *Engine) Status() player.Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// Subscribe returns a channel receiving cast status updates until ctx is canceled.
func (e *Engine) Subscribe(ctx context.Context) <-chan player.Status {
	ch := make(chan player.Status, 8)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		close(ch)
		return ch
	}
	e.subs[ch] = struct{}{}
	ch <- e.status
	e.mu.Unlock()

	go func() {
		<-ctx.Done()
		e.mu.Lock()
		delete(e.subs, ch)
		e.mu.Unlock()
	}()
	return ch
}

// Close stops polling and disconnects cleanly from the remote device.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	if e.seekTimer != nil {
		e.seekTimer.Stop()
		e.seekTimer = nil
	}
	if e.pollCancel != nil {
		e.pollCancel()
	}
	for ch := range e.subs {
		close(ch)
		delete(e.subs, ch)
	}
	e.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = e.dev.Stop(stopCtx)
	return e.dev.Close()
}

func (e *Engine) modeString() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.audioOnly {
		return "audio"
	}
	return "video"
}

func (e *Engine) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.pollOnce(ctx)
		}
	}
}

func (e *Engine) pollOnce(ctx context.Context) {
	e.mu.Lock()
	running := e.status.IsRunning
	loading := e.loading
	e.mu.Unlock()
	if !running || loading {
		return
	}

	pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pos, err := e.dev.Position(pollCtx)
	if err != nil {
		return
	}

	var advanceNext bool
	var triggerPreload bool
	e.mu.Lock()
	// Detect if the TV natively advanced to the preloaded NextURI (e.g. via physical TV remote >>|).
	if pos.CurrentURI != "" && e.nextURI != "" && pos.CurrentURI == e.nextURI && e.nextIdx >= 0 && e.nextIdx < len(e.queue) {
		e.queuePos = e.nextIdx
		v := e.queue[e.queuePos]
		e.currentURI = e.nextURI
		e.nextURI = ""
		e.nextIdx = -1
		e.seekOffset = 0
		e.status.Title = v.Title
		e.status.VideoID = v.ID
		e.status.PlaylistPos = e.queuePos
		e.status.TimePos = pos.Position.Seconds()
		if dur := parseModelDuration(v.Duration); dur > 0 {
			e.status.Duration = dur.Seconds()
		}
		triggerPreload = true
	} else if pos.Position > 0 && e.seekTimer == nil {
		// Add seekOffset for ffmpeg streams whose timestamps restart from 00:00:00.
		e.status.TimePos = e.seekOffset + pos.Position.Seconds()
	}
	if pos.Duration > 0 {
		e.status.Duration = pos.Duration.Seconds()
	}
	if pos.Volume > 0 {
		e.status.Volume = float64(pos.Volume)
	}
	switch pos.State {
	case StatePlaying:
		e.status.Paused = false
		e.wasPlaying = true
		if e.nextURI == "" && !e.preloading && e.queuePos >= 0 && e.queuePos+1 < len(e.queue) {
			triggerPreload = true
		}
	case StatePaused:
		e.status.Paused = true
	case StateStopped, StateNoMedia:
		if e.wasPlaying && e.seekTimer == nil && e.queuePos+1 < len(e.queue) {
			e.wasPlaying = false
			advanceNext = true
		}
	}
	stCopy := e.status
	e.mu.Unlock()

	e.broadcast(stCopy)
	if triggerPreload {
		go e.preloadNext()
	} else if advanceNext {
		_ = e.Next(ctx)
	}
}

func (e *Engine) broadcast(st player.Status) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.subs {
		select {
		case ch <- st:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- st:
			default:
			}
		}
	}
}

func parseModelDuration(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	parts := strings.Split(raw, ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.Atoi(parts[0])
		s, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil {
			return time.Duration(m*60+s) * time.Second
		}
	case 3:
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		s, err3 := strconv.Atoi(parts[2])
		if err1 == nil && err2 == nil && err3 == nil {
			return time.Duration(h*3600+m*60+s) * time.Second
		}
	}
	return 0
}

var (
	artworkHTTPClient = &http.Client{Timeout: 400 * time.Millisecond}
	artworkURLCache   sync.Map
)

// bestArtworkURL upgrades low-res YouTube thumbnails (mqdefault/hqdefault) to
// maxresdefault.jpg (1280x720) or sddefault.jpg, and extracts embedded cover art
// over LAN for offline local audio files so album art always renders on 4K TVs.
func bestArtworkURL(ctx context.Context, v model.Video, srv *castserver.Server, targetHost string) string {
	id := strings.TrimSpace(v.ID)
	if isStandardYouTubeID(id) {
		if cached, ok := artworkURLCache.Load(id); ok {
			if s, ok := cached.(string); ok && s != "" {
				return s
			}
		}
		variants := []string{"maxresdefault.jpg", "sddefault.jpg"}
		okVariant := make([]bool, len(variants))
		var wg sync.WaitGroup
		for idx, variant := range variants {
			wg.Add(1)
			go func(i int, vr string) {
				defer wg.Done()
				candidate := "https://i.ytimg.com/vi/" + id + "/" + vr
				req, err := http.NewRequestWithContext(ctx, http.MethodHead, candidate, nil)
				if err != nil {
					return
				}
				resp, err := artworkHTTPClient.Do(req)
				if err == nil {
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						okVariant[i] = true
					}
				}
			}(idx, variant)
		}
		wg.Wait()
		chosen := "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
		for idx, variant := range variants {
			if okVariant[idx] {
				chosen = "https://i.ytimg.com/vi/" + id + "/" + variant
				break
			}
		}
		artworkURLCache.Store(id, chosen)
		return chosen
	}
	thumb := strings.TrimSpace(v.Thumbnail)
	if strings.HasPrefix(thumb, "http://") || strings.HasPrefix(thumb, "https://") {
		return thumb
	}
	if strings.TrimSpace(v.LocalPath) != "" && srv != nil {
		if artURL, err := srv.RegisterArtwork(v.LocalPath, targetHost); err == nil {
			return artURL
		}
	}
	return thumb
}

func isStandardYouTubeID(id string) bool {
	if len(id) != 11 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
