package player

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

var (
	// ErrNotConnected is returned when a command is issued without an active mpv IPC connection.
	ErrNotConnected = errors.New("mpv socket not connected")
	// ErrClientClosed is returned when an operation is attempted on a closed IPCClient.
	ErrClientClosed = errors.New("mpv ipc client closed")
)

func isRawStreamMediaTitle(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	return lower == "" ||
		strings.HasPrefix(lower, "videoplayback") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.Contains(lower, "&sparams=") ||
		strings.Contains(lower, "&sig=") ||
		strings.Contains(lower, "rqh=1&") ||
		strings.HasSuffix(lower, ".m3u8")
}

var observedProperties = []string{
	"time-pos",
	"duration",
	"pause",
	"volume",
	"media-title",
	"playlist-count",
	"playlist-pos",
	"path",
	"speed",
	"loop-file",
	"mute",
}

// IPCOption configures an IPCClient.
type IPCOption func(*IPCClient)

// WithSocketPath sets an explicit UNIX socket path, bypassing FindSocket discovery.
func WithSocketPath(path string) IPCOption {
	return func(c *IPCClient) {
		c.explicitSocketPath = strings.TrimSpace(path)
		c.socketFinder = func() string { return path }
	}
}

// WithSocketFinder sets a custom socket discovery function.
func WithSocketFinder(fn func() string) IPCOption {
	return func(c *IPCClient) {
		if fn != nil {
			c.socketFinder = fn
		}
	}
}

// WithBackoff configures the initial and maximum reconnect backoff durations.
func WithBackoff(initial, max time.Duration) IPCOption {
	return func(c *IPCClient) {
		if initial > 0 {
			c.initialBackoff = initial
		}
		if max > 0 {
			c.maxBackoff = max
		}
	}
}

// WithCommandTimeout configures the default timeout for IPC commands when ctx has no deadline.
func WithCommandTimeout(d time.Duration) IPCOption {
	return func(c *IPCClient) {
		if d > 0 {
			c.cmdTimeout = d
		}
	}
}

// WithLaunchDefaults configures native mpv launch options used when no IPC
// socket is currently connected.
func WithLaunchDefaults(opts LaunchOpts) IPCOption {
	return func(c *IPCClient) {
		if opts.Mode == "audio" {
			opts.AudioOnly = true
		}
		if opts.Speed > 0 {
			clamped := clampSpeed(opts.Speed)
			opts.Speed = clamped
			c.status.Speed = clamped
		}
		c.launchDefaults = opts
		c.launchDefaultsSet = true
		if opts.FastPlayback {
			c.resolver = NewStreamResolver(opts.YtdlpBin, opts.Quality)
			c.resolver.SetCookieJar(opts.CookieJarPath)
			c.resolver.SetExtraArgs(opts.YtdlpArgs)
			c.resolver.SetLang(opts.Lang)
			if opts.AudioOnly {
				c.resolver.SetAudioOnly(true)
			}
			if opts.PrefetchLimit != nil {
				c.resolver.SetPrefetchLimit(*opts.PrefetchLimit)
			}
		}
	}
}

// WithPrefetchLimit configures the concurrency limit for background stream prefetching (0 disables Prefetch).
func WithPrefetchLimit(n int) IPCOption {
	return func(c *IPCClient) {
		c.prefetchLimit = n
		c.prefetchLimitSet = true
		if c.resolver != nil {
			c.resolver.SetPrefetchLimit(n)
		}
	}
}

// WithSponsorBlockClient configures the SponsorBlockClient used to fetch skip segments.
func WithSponsorBlockClient(sb *SponsorBlockClient) IPCOption {
	return func(c *IPCClient) {
		if sb != nil {
			c.sbClient = sb
		}
	}
}

// Resolver returns the underlying StreamResolver used by this IPCClient, if initialized.
func (c *IPCClient) Resolver() *StreamResolver {
	if c == nil {
		return nil
	}
	return c.resolver
}

// WithFadeDuration configures the smooth audio fade duration (<= 0 disables fades).
func WithFadeDuration(d time.Duration) IPCOption {
	return func(c *IPCClient) {
		c.fadeDuration = d
	}
}

// WithRadioClient configures the RadioClient used for YouTube Music smart radio curation.
func WithRadioClient(rc *RadioClient) IPCOption {
	return func(c *IPCClient) {
		if rc != nil {
			c.radioClient = rc
		}
	}
}

// WithCacheDir configures bounded disk caches for played audio tracks (LRU capped at audioCacheMB),
// resolved playlists, and resolved stream URLs inside cacheDir.
func WithCacheDir(cacheDir string, audioCacheMB int) IPCOption {
	return func(c *IPCClient) {
		dir := strings.TrimSpace(cacheDir)
		if dir == "" {
			return
		}
		c.streamCachePath = filepath.Join(dir, "streams.json")
		c.playlistCache = NewPlaylistDiskCache(filepath.Join(dir, "playlists.json"))
		if audioCacheMB > 0 {
			c.audioCache = NewAudioDiskCache(filepath.Join(dir, "audio"), audioCacheMB)
		}
	}
}

// WithInnerTubeResolver enables or disables the sub-second pure-Go VISIONOS HLS
// stream resolver fast path (bypassing Python/Deno subprocess startup).
func WithInnerTubeResolver(enabled bool) IPCOption {
	return func(c *IPCClient) {
		c.enableInnerTubeResolver = enabled
	}
}

// Chapter represents a single playback chapter marker reported by mpv.
type Chapter struct {
	Title string  `json:"title"`
	Time  float64 `json:"time"`
}

type ipcResponse struct {
	Data      any    `json:"data"`
	RequestID *int64 `json:"request_id"`
	Error     string `json:"error"`
}

type ipcMessage struct {
	Event     string `json:"event"`
	Reason    string `json:"reason"`
	Name      string `json:"name"`
	Data      any    `json:"data"`
	RequestID *int64 `json:"request_id"`
	Error     string `json:"error"`
}

// IPCClient implements Engine over a persistent mpv JSON IPC UNIX domain socket.
type IPCClient struct {
	socketFinder            func() string
	explicitSocketPath      string
	initialBackoff          time.Duration
	maxBackoff              time.Duration
	cmdTimeout              time.Duration
	launchMu                sync.RWMutex
	launchDefaults          LaunchOpts
	launchDefaultsSet       bool
	ownSession              atomic.Bool
	lastVideo               model.Video
	lastMode                string
	resolver                *StreamResolver
	enableInnerTubeResolver bool
	streamCachePath         string
	audioCache              *AudioDiskCache
	playlistCache           *PlaylistDiskCache
	prefetchLimitSet        bool
	prefetchLimit           int

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	wakeCh chan struct{}
	wg     sync.WaitGroup

	connMu  sync.RWMutex
	writeMu sync.Mutex
	conn    net.Conn

	procMu        sync.Mutex
	mpvProc       *os.Process
	procAudioOnly bool

	playMu               sync.Mutex
	playSeq              atomic.Uint64
	playCancel           context.CancelFunc
	step3Mu              sync.Mutex
	fallbackPlayMu       sync.Mutex
	playFallback         playFallbackState
	currentPath          string
	playlistRecoveredVID string
	playLoadedMu         sync.Mutex
	playLoadedSeq        uint64
	playLoadedCh         chan struct{}
	requireLoadedForMix  bool

	autoplay            atomic.Bool
	fallbackMu          sync.RWMutex
	autoplayFallbackIDs []string

	radioClient           *RadioClient
	tasteMu               sync.RWMutex
	taste                 TasteProfile
	sessionSkippedArtists map[string]float64
	sessionSkippedTracks  map[string]bool
	completedSeeds        []RadioTrack
	metaMu                sync.RWMutex
	trackMeta             map[string]RadioTrack
	resolvedURLToID       map[string]string
	resolvedURLOrder      []string
	playlistMu            sync.Mutex
	playlistOpMu          sync.Mutex
	mpvPlaylist           []PlaylistItem
	lookaheadLastKey      string
	userQueuedIDs         []string
	playedHistoryIDs      []string
	extendingSeq          uint64

	sponsorBlock   atomic.Bool
	sbClient       *SponsorBlockClient
	sbMu           sync.Mutex
	sbCancel       context.CancelFunc
	sbSeq          uint64
	sbVideoID      string
	sbSegments     []Segment
	sbLastSkipped  map[string]time.Time
	sbTimeObserved bool
	sbFetched      bool
	sbFetching     bool
	nowFn          func() time.Time

	nextReqID atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan ipcResponse

	statusMu             sync.RWMutex
	status               Status
	lastTimePosBroadcast time.Time
	lastBroadcastTimePos float64

	subMu     sync.Mutex
	subs      map[uint64]chan Status
	nextSubID uint64
	closed    bool

	fadeDuration  time.Duration
	fadeMu        sync.Mutex
	fadeSeq       atomic.Uint64
	fadeCancel    context.CancelFunc
	fadeGain      float64
	fadingIn      bool
	endFadeTrack  string
	pendingFadeIn atomic.Bool

	closeOnce sync.Once
}

// NewIPCClient creates and starts a persistent mpv IPC client.
func NewIPCClient(opts ...IPCOption) *IPCClient {
	ctx, cancel := context.WithCancel(context.Background())
	c := &IPCClient{
		socketFinder:    FindSocket,
		initialBackoff:  100 * time.Millisecond,
		maxBackoff:      5 * time.Second,
		cmdTimeout:      2 * time.Second,
		fadeDuration:    45 * time.Millisecond,
		sbClient:        NewSponsorBlockClient(),
		nowFn:           time.Now,
		ctx:             ctx,
		cancel:          cancel,
		done:            make(chan struct{}),
		wakeCh:          make(chan struct{}, 1),
		pending:         make(map[int64]chan ipcResponse),
		status:          Status{Speed: 1.0, PlaylistPos: -1},
		subs:            make(map[uint64]chan Status),
		trackMeta:       make(map[string]RadioTrack),
		resolvedURLToID: make(map[string]string),
	}
	c.autoplay.Store(true)
	c.sponsorBlock.Store(true)
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.prefetchLimitSet && c.resolver != nil {
		c.resolver.SetPrefetchLimit(c.prefetchLimit)
	}
	if c.streamCachePath != "" && c.resolver != nil {
		c.resolver.SetDiskCachePath(c.streamCachePath)
	}
	if c.enableInnerTubeResolver && c.resolver != nil {
		c.resolver.EnableInnerTube()
	}
	if c.radioClient != nil {
		if trimmedJar := strings.TrimSpace(c.launchDefaults.CookieJarPath); trimmedJar != "" {
			c.radioClient.SetCookiesPath(trimmedJar)
		} else if c.launchDefaultsSet && !c.radioClient.hasExplicitCookies() {
			c.radioClient.SetCookiesPath("")
		}
	}

	// Attempt an immediate non-blocking connect so callers see an active socket right away.
	if conn, err := c.dialAndObserve(); err == nil {
		c.setConn(conn)
		c.setRunning(true)
	}

	c.wg.Add(1)
	go c.run()
	return c
}

func (c *IPCClient) run() {
	defer c.wg.Done()
	backoff := c.initialBackoff

	for {
		if c.ctx.Err() != nil {
			return
		}

		conn := c.getConn()
		if conn == nil {
			dialed, err := c.dialAndObserve()
			if err != nil {
				select {
				case <-c.ctx.Done():
					return
				case <-c.wakeCh:
					backoff = c.initialBackoff
				case <-time.After(backoff):
					backoff *= 2
					if backoff > c.maxBackoff {
						backoff = c.maxBackoff
					}
				}
				continue
			}
			c.connMu.Lock()
			if c.ctx.Err() != nil {
				c.connMu.Unlock()
				_ = dialed.Close()
				return
			}
			if c.conn != nil {
				conn = c.conn
				c.connMu.Unlock()
				_ = dialed.Close()
			} else {
				c.conn = dialed
				c.connMu.Unlock()
				conn = dialed
				c.setRunning(true)
			}
		}

		backoff = c.initialBackoff
		c.readLoop(conn)
		c.handleDisconnect(conn)

		if c.ctx.Err() != nil {
			return
		}

		select {
		case <-c.ctx.Done():
			return
		case <-c.wakeCh:
			backoff = c.initialBackoff
		case <-time.After(backoff):
			backoff *= 2
			if backoff > c.maxBackoff {
				backoff = c.maxBackoff
			}
		}
	}
}

func (c *IPCClient) dialAndObserve() (net.Conn, error) {
	sockPath := c.socketFinder()
	if sockPath == "" {
		return nil, ErrNotConnected
	}

	conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}

	for i, prop := range observedProperties {
		reqID := c.nextReqID.Add(1)
		payload, err := json.Marshal(map[string]any{
			"command":    []any{"observe_property", i + 1, prop},
			"request_id": reqID,
		})
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if _, err := conn.Write(append(payload, '\n')); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	return conn, nil
}

func (c *IPCClient) readLoop(conn net.Conn) {
	reader := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			c.handleLine(trimmed)
		}
		if err != nil {
			return
		}
	}
}

func (c *IPCClient) handleLine(line []byte) {
	var msg ipcMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}

	if msg.RequestID != nil {
		c.pendingMu.Lock()
		ch, ok := c.pending[*msg.RequestID]
		if ok {
			delete(c.pending, *msg.RequestID)
		}
		c.pendingMu.Unlock()

		if ok {
			ch <- ipcResponse{
				Data:      msg.Data,
				RequestID: msg.RequestID,
				Error:     msg.Error,
			}
		}
		return
	}

	switch msg.Event {
	case "property-change":
		c.applyPropertyChange(msg.Name, msg.Data)
	case "playback-restart", "file-loaded":
		c.clearDirectStreamFallback(0)
		c.clearPlaylistFallbackRecovery()
		c.markPlayLoaded()
		c.ensureAudibleGain()
	case "end-file":
		c.fadeMu.Lock()
		wasEndFading := c.endFadeTrack != ""
		c.endFadeTrack = ""
		gain := c.fadeGain
		c.fadeMu.Unlock()
		if wasEndFading {
			c.cancelFade()
		}
		c.clearSponsorBlockState(0)

		c.statusMu.Lock()
		c.status.TimePos = 0
		st := c.status
		c.statusMu.Unlock()
		if msg.Reason == "error" {
			if fb, ok := c.takeDirectStreamFallback(); ok {
				c.spawnDirectStreamFallback(fb)
			} else if vid := c.takePlaylistDirectStreamFallback(st.VideoID); vid != "" {
				c.spawnPlaylistDirectStreamFallback(vid)
			} else if c.fadeDuration > 0 && !c.pendingFadeIn.Load() && !st.Paused && gain < -0.5 {
				fseq, fctx := c.beginFade()
				c.spawnFadeIn(fctx, fseq, c.fadeInDuration())
			}
		} else if msg.Reason == "eof" {
			c.spawnClearForcedTitle()
			if c.fadeDuration > 0 && !c.pendingFadeIn.Load() && !st.Paused && gain < -0.5 {
				c.pendingFadeIn.Store(true)
				fseq, _ := c.beginFade()
				c.scheduleFadeInSafety(fseq, max(200*time.Millisecond, 6*c.fadeDuration))
			}
		} else if c.fadeDuration > 0 && !c.pendingFadeIn.Load() && !st.Paused && gain < -0.5 {
			fseq, fctx := c.beginFade()
			c.spawnFadeIn(fctx, fseq, c.fadeInDuration())
		}
		c.broadcast(st)
	}
}

func (c *IPCClient) spawnClearForcedTitle() {
	c.subMu.Lock()
	canSpawn := !c.closed && c.ctx.Err() == nil
	if canSpawn {
		c.wg.Add(1)
	}
	c.subMu.Unlock()
	if !canSpawn {
		return
	}
	go func() {
		defer c.wg.Done()
		ctx, cancel := context.WithTimeout(c.ctx, 400*time.Millisecond)
		defer cancel()
		_, _ = c.sendCommand(ctx, "set_property", "force-media-title", "")
	}()
}

func (c *IPCClient) applyPropertyChange(name string, data any) {
	c.statusMu.Lock()
	prevPaused := c.status.Paused
	prevCount := c.status.PlaylistCount
	changed := false
	timePosUpdated := false
	playlistPosChanged := false
	playlistCountGrew := false
	newPos := -1
	pathVideoID := ""
	hasObservedPath := false
	observedPathVID := ""
	observedPathEmpty := false
	switch name {
	case "time-pos":
		if f, ok := toFloat64(data); ok {
			c.status.TimePos = f
			changed = true
			timePosUpdated = true
		} else if data == nil && c.status.TimePos != 0 {
			c.status.TimePos = 0
			changed = true
		}
	case "duration":
		if f, ok := toFloat64(data); ok {
			c.status.Duration = f
			changed = true
		} else if data == nil && c.status.Duration != 0 {
			c.status.Duration = 0
			changed = true
		}
	case "pause":
		if b, ok := data.(bool); ok {
			c.status.Paused = b
			changed = true
		}
	case "volume":
		if f, ok := toFloat64(data); ok {
			c.status.Volume = f
			changed = true
		}
	case "media-title":
		if s, ok := data.(string); ok {
			trimmed := strings.TrimSpace(s)
			if !isRawStreamMediaTitle(trimmed) {
				if display, okMeta := c.lookupDisplayTitle(c.status.VideoID); okMeta && display != "" {
					if c.status.Title != display {
						c.status.Title = display
						changed = true
					}
				} else if trimmed != c.status.Title {
					c.status.Title = trimmed
					changed = true
				}
			}
		} else if data == nil && c.status.Title != "" {
			c.status.Title = ""
			changed = true
		}
	case "playlist-count":
		if f, ok := toFloat64(data); ok {
			cnt := int(f)
			if c.status.PlaylistCount != cnt {
				c.status.PlaylistCount = cnt
				changed = true
				if prevCount <= 1 && cnt > 1 {
					playlistCountGrew = true
				}
			}
		}
	case "playlist-pos":
		if f, ok := toFloat64(data); ok {
			pos := int(f)
			if c.status.PlaylistPos != pos {
				c.status.PlaylistPos = pos
				changed = true
				playlistPosChanged = true
				newPos = pos
			}
		} else if data == nil && c.status.PlaylistPos != -1 {
			c.status.PlaylistPos = -1
			changed = true
		}
	case "path":
		hasObservedPath = true
		if s, ok := data.(string); ok {
			c.setCurrentPath(s)
			if strings.TrimSpace(s) == "" {
				observedPathEmpty = true
			} else if vid := c.extractTrackVideoID(s); vid != "" {
				observedPathVID = vid
				if c.status.VideoID != vid {
					c.status.VideoID = vid
					changed = true
					pathVideoID = vid
				}
				if display, okMeta := c.lookupDisplayTitle(vid); okMeta && display != "" && c.status.Title != display {
					c.status.Title = display
					changed = true
				}
			}
		} else if data == nil {
			observedPathEmpty = true
			c.setCurrentPath("")
			if c.status.VideoID != "" {
				c.status.VideoID = ""
				changed = true
			}
		}
	case "speed":
		if f, ok := toFloat64(data); ok {
			if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
				f = 1.0
			}
			c.status.Speed = f
			changed = true
		}
	case "loop-file":
		if b, ok := parseLoopFileValue(data); ok {
			c.status.LoopFile = b
			changed = true
		}
	case "mute":
		if b, ok := data.(bool); ok && c.status.Muted != b {
			c.status.Muted = b
			changed = true
		}
	}
	st := c.status
	shouldBroadcast := changed
	if changed && name == "time-pos" && timePosUpdated {
		now := time.Now()
		if !c.lastTimePosBroadcast.IsZero() &&
			now.Sub(c.lastTimePosBroadcast) < 120*time.Millisecond &&
			math.Abs(st.TimePos-c.lastBroadcastTimePos) < 0.75 {
			shouldBroadcast = false
		} else {
			c.lastTimePosBroadcast = now
			c.lastBroadcastTimePos = st.TimePos
		}
	}
	c.statusMu.Unlock()

	if shouldBroadcast {
		c.broadcast(st)
	}
	if playlistPosChanged || pathVideoID != "" {
		c.fadeMu.Lock()
		wasEndFading := c.endFadeTrack != ""
		c.endFadeTrack = ""
		gain := c.fadeGain
		c.fadeMu.Unlock()
		if wasEndFading {
			c.cancelFade()
			if c.fadeDuration > 0 && !st.Paused && gain < -0.5 {
				c.pendingFadeIn.Store(true)
			}
		}
	}
	if hasObservedPath {
		if observedPathVID != "" {
			c.syncLastVideoForTrack(observedPathVID, st.Title)
			c.syncSponsorBlockForVideo(observedPathVID)
		} else if observedPathEmpty {
			c.clearSponsorBlockState(0)
		}
	} else if name == "media-title" && st.VideoID != "" && st.Title != "" {
		c.fillLastVideoTitleIfEmpty(st.VideoID, st.Title)
	}
	if pathVideoID != "" {
		c.recordPlayedTrackID(pathVideoID)
	}
	if playlistPosChanged && newPos >= 0 {
		if c.resolver != nil {
			c.spawnPrefetchUpcomingTracks(newPos, st.PlaylistCount)
		}
		if c.autoplay.Load() && c.radioClient != nil && st.PlaylistCount > 1 && newPos >= st.PlaylistCount-2 {
			c.spawnMaybeExtendRadio(st.VideoID)
		}
	} else if playlistCountGrew && st.PlaylistPos >= 0 && c.resolver != nil {
		c.spawnPrefetchUpcomingTracks(st.PlaylistPos, st.PlaylistCount)
	}
	if name == "pause" && prevPaused && !st.Paused && c.fadeDuration > 0 {
		c.fadeMu.Lock()
		needFadeIn := c.fadeGain < -1.0 && !c.fadingIn
		c.fadeMu.Unlock()
		if needFadeIn {
			fseq, fctx := c.beginFade()
			c.spawnFadeIn(fctx, fseq, c.fadeInDuration())
		}
	}
	if timePosUpdated {
		if st.TimePos > 0 {
			c.clearDirectStreamFallback(0)
			c.markPlayLoaded()
		}
		c.markSponsorTimeObserved()
		if !st.Paused && c.SponsorBlockEnabled() {
			c.checkAndSkipSponsorSegment(st.TimePos)
		}
		if c.audioCache != nil && c.resolver != nil && !st.Paused && !st.LoopFile &&
			c.wantAudioOnlyPlayback() && st.PlaylistPos >= 0 &&
			st.Duration > 25 && st.TimePos > 5 && st.Duration-st.TimePos <= 20.0 {
			c.maybeSpawnLookaheadAudioCache(st.VideoID, st.PlaylistPos, st.PlaylistCount)
		}
		if st.TimePos > 0 && !st.Paused && c.fadeDuration > 0 {
			c.ensureAudibleGain()
			if !st.LoopFile && st.Duration > 15 && st.PlaylistCount > 1 {
				rem := st.Duration - st.TimePos
				if rem > 0.15 && rem <= 2.0 {
					trackKey := fmt.Sprintf("%d|%s|%s", st.PlaylistPos, st.VideoID, st.Title)
					c.fadeMu.Lock()
					if c.endFadeTrack != trackKey {
						c.endFadeTrack = trackKey
						startDB := c.fadeGain
						c.fadeMu.Unlock()
						dur := min(1600*time.Millisecond, time.Duration((rem-0.1)*float64(time.Second)))
						fseq, fctx := c.beginFade()
						c.spawnEndOfTrackFade(fctx, fseq, startDB, dur)
					} else {
						c.fadeMu.Unlock()
					}
				} else if rem > 3.0 {
					c.fadeMu.Lock()
					if c.endFadeTrack != "" {
						c.endFadeTrack = ""
						c.fadeMu.Unlock()
						c.pendingFadeIn.Store(false)
						fseq, fctx := c.beginFade()
						c.spawnFadeIn(fctx, fseq, c.fadeInDuration())
					} else {
						c.fadeMu.Unlock()
					}
				}
			}
		}
	}
}

func (c *IPCClient) syncLastVideoForTrack(vid, currentTitle string) {
	if !isSingleYouTubeVideoID(vid) {
		return
	}
	var metaTitle, metaArtist string
	c.metaMu.RLock()
	if tr, ok := c.trackMeta[vid]; ok {
		metaTitle = tr.DisplayTitle()
		metaArtist = tr.Artist
	}
	c.metaMu.RUnlock()

	title := metaTitle
	if title == "" && !isRawStreamMediaTitle(currentTitle) {
		title = strings.TrimSpace(currentTitle)
	}

	c.launchMu.Lock()
	if c.lastVideo.ID == vid {
		if c.lastVideo.Title == "" && title != "" {
			c.lastVideo.Title = title
		}
		if c.lastVideo.Channel == "" && metaArtist != "" {
			c.lastVideo.Channel = metaArtist
		}
	} else {
		c.lastVideo = model.Video{
			ID:      vid,
			Title:   title,
			Channel: metaArtist,
		}
	}
	c.launchMu.Unlock()
}

func (c *IPCClient) fillLastVideoTitleIfEmpty(vid, title string) {
	if vid == "" || isRawStreamMediaTitle(title) {
		return
	}
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return
	}
	c.launchMu.Lock()
	if c.lastVideo.ID == vid && c.lastVideo.Title == "" {
		c.lastVideo.Title = trimmed
	}
	c.launchMu.Unlock()
}

func (c *IPCClient) handleDisconnect(conn net.Conn) {
	c.connMu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.connMu.Unlock()

	_ = conn.Close()
	c.failPending(ErrNotConnected)
	c.clearSponsorBlockState(0)
	c.clearDirectStreamFallback(0)
	c.setCurrentPath("")
	c.clearPlaylistFallbackRecovery()
	c.resetFadeState()
	c.playlistMu.Lock()
	c.mpvPlaylist = nil
	c.lookaheadLastKey = ""
	c.playlistMu.Unlock()

	c.statusMu.Lock()
	c.status = Status{IsRunning: false, Speed: 1.0, PlaylistPos: -1}
	st := c.status
	c.statusMu.Unlock()

	c.broadcast(st)
}

func (c *IPCClient) failPending(err error) {
	c.pendingMu.Lock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		select {
		case ch <- ipcResponse{Error: err.Error()}:
		default:
		}
	}
	c.pendingMu.Unlock()
}

func (c *IPCClient) getConn() net.Conn {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}

func (c *IPCClient) setConn(conn net.Conn) {
	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
}

func (c *IPCClient) setRunning(running bool) {
	c.statusMu.Lock()
	c.status.IsRunning = running
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
}

func (c *IPCClient) isConnected() bool {
	return c.getConn() != nil
}

func (c *IPCClient) signalWake() {
	if c.wakeCh == nil {
		return
	}
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
}

func (c *IPCClient) tryConnectImmediateCtx(ctx context.Context, maxWait time.Duration) bool {
	if c.ctx.Err() != nil {
		return false
	}
	if ctx == nil {
		ctx = c.ctx
	}
	if ctx.Err() != nil {
		return false
	}
	if c.isConnected() {
		return true
	}
	if maxWait <= 0 {
		return false
	}

	deadline := time.Now().Add(maxWait)
	for {
		if c.ctx.Err() != nil || ctx.Err() != nil {
			return false
		}
		if c.isConnected() {
			return true
		}
		if dialed, err := c.dialAndObserve(); err == nil {
			c.connMu.Lock()
			if c.ctx.Err() != nil || ctx.Err() != nil {
				c.connMu.Unlock()
				_ = dialed.Close()
				return false
			}
			if c.conn != nil {
				c.connMu.Unlock()
				_ = dialed.Close()
				return true
			}
			c.conn = dialed
			c.connMu.Unlock()
			c.setRunning(true)
			c.signalWake()
			return true
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		wait := 25 * time.Millisecond
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return false
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

func (c *IPCClient) sendCommand(ctx context.Context, args ...any) (ipcResponse, error) {
	if c.ctx.Err() != nil {
		return ipcResponse{}, ErrClientClosed
	}

	conn := c.getConn()
	if conn == nil {
		return ipcResponse{}, ErrNotConnected
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.cmdTimeout)
		defer cancel()
	}

	reqID := c.nextReqID.Add(1)
	payload, err := json.Marshal(map[string]any{
		"command":    args,
		"request_id": reqID,
	})
	if err != nil {
		return ipcResponse{}, err
	}

	respCh := make(chan ipcResponse, 1)
	c.pendingMu.Lock()
	c.pending[reqID] = respCh
	c.pendingMu.Unlock()

	c.writeMu.Lock()
	_, writeErr := conn.Write(append(payload, '\n'))
	c.writeMu.Unlock()

	if writeErr != nil {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return ipcResponse{}, writeErr
	}

	select {
	case resp := <-respCh:
		if resp.Error != "" && resp.Error != "success" {
			return resp, fmt.Errorf("mpv ipc error: %s", resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return ipcResponse{}, ctx.Err()
	case <-c.done:
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
		return ipcResponse{}, ErrClientClosed
	}
}

func formatSelector(quality int, audioOnly bool) string {
	if audioOnly {
		return "bestaudio/best"
	}
	if quality > 0 {
		return fmt.Sprintf("bestvideo[height<=%d]+bestaudio/best[height<=%d]/best", quality, quality)
	}
	return "bestvideo+bestaudio/best"
}

func formatSelectorForVideo(quality int, audioOnly, isLive bool) string {
	if audioOnly {
		return "bestaudio/best"
	}
	if isLive {
		if quality <= 0 {
			return "best/bestvideo+bestaudio"
		}
		return fmt.Sprintf("best[height<=%d]/bestvideo[height<=%d]+bestaudio/best", quality, quality)
	}
	return formatSelector(quality, false)
}

// SetQuality updates the preferred max vertical resolution (0 = best available)
// for future launches, clears stale stream prefetch cache, and updates a live mpv.
func (c *IPCClient) SetQuality(ctx context.Context, quality int) {
	c.launchMu.Lock()
	c.launchDefaults.Quality = quality
	audioOnly := c.launchDefaults.AudioOnly
	if c.resolver != nil {
		c.resolver.SetQuality(quality)
	}
	c.launchMu.Unlock()
	if c.isConnected() {
		_, _ = c.sendCommand(ctx, "set_property", "ytdl-format", formatSelector(quality, audioOnly))
	}
}

// SetPlaybackProfile updates both resolution quality and audio-only mode, persists
// them into launch defaults + resolver, and seamlessly relaunches an active managed
// mpv process at the current timestamp so video windows open/close cleanly on Wayland.
func (c *IPCClient) SetPlaybackProfile(ctx context.Context, quality int, audioOnly bool) error {
	if c.ctx.Err() != nil {
		return ErrClientClosed
	}

	c.launchMu.Lock()
	c.launchDefaults.Quality = quality
	c.launchDefaults.AudioOnly = audioOnly
	if audioOnly {
		c.launchDefaults.Mode = "audio"
	} else if c.launchDefaults.Mode == "audio" || c.launchDefaults.Mode == "" {
		c.launchDefaults.Mode = "window"
	}
	lastVid := c.lastVideo
	if c.resolver != nil {
		c.resolver.SetQuality(quality)
		c.resolver.SetAudioOnly(audioOnly)
	}
	c.launchMu.Unlock()

	if !c.hasManagedProc() {
		if c.isConnected() {
			_, _ = c.sendCommand(ctx, "set_property", "ytdl-format", formatSelectorForVideo(quality, audioOnly, lastVid.IsLive))
			wantVid := "auto"
			if audioOnly {
				wantVid = "no"
			}
			_, err := c.sendCommand(ctx, "set_property", "vid", wantVid)
			return err
		}
		return nil
	}

	st := c.Status()
	if lastVid.ID == "" {
		if c.isConnected() {
			_, _ = c.sendCommand(ctx, "set_property", "ytdl-format", formatSelector(quality, audioOnly))
			wantVid := "auto"
			if audioOnly {
				wantVid = "no"
			}
			_, err := c.sendCommand(ctx, "set_property", "vid", wantVid)
			return err
		}
		return nil
	}
	if conn := c.getConn(); conn != nil {
		c.handleDisconnect(conn)
	}
	c.killManagedMPV()
	mode := "video"
	if audioOnly {
		mode = "audio"
	}
	return c.playWithResume(ctx, lastVid, mode, st.TimePos, st.Paused)
}

// TogglePause toggles playback pause state in mpv.
func (c *IPCClient) TogglePause(ctx context.Context) error {
	st := c.Status()
	if !st.IsRunning || c.fadeDuration <= 0 {
		_, err := c.sendCommand(ctx, "cycle", "pause")
		return err
	}
	if !st.Paused {
		if c.isAudioActivelyPlaying() {
			seq, fctx := c.beginFade()
			mergedCtx, cancelMerged := c.mergeFadeCtx(fctx, ctx)
			c.fadeOutSync(mergedCtx, seq)
			cancelMerged()
		}
		if _, err := c.sendCommand(ctx, "set_property", "pause", true); err != nil {
			c.setGainBestEffort(c.ctx, 0.0)
			return err
		}
		return nil
	}

	seq, fctx := c.beginFade()
	c.setGainBestEffort(ctx, fadeFloorDB)
	if _, err := c.sendCommand(ctx, "set_property", "pause", false); err != nil {
		c.setGainBestEffort(c.ctx, 0.0)
		return err
	}
	c.spawnFadeIn(fctx, seq, c.fadeInDuration())
	return nil
}

// Pause pauses playback in mpv.
func (c *IPCClient) Pause(ctx context.Context) error {
	if c.fadeDuration > 0 && c.isAudioActivelyPlaying() {
		seq, fctx := c.beginFade()
		mergedCtx, cancelMerged := c.mergeFadeCtx(fctx, ctx)
		c.fadeOutSync(mergedCtx, seq)
		cancelMerged()
	}
	if _, err := c.sendCommand(ctx, "set_property", "pause", true); err != nil {
		if c.fadeDuration > 0 {
			c.setGainBestEffort(c.ctx, 0.0)
		}
		return err
	}
	return nil
}

func (c *IPCClient) switchPlaylistTrack(ctx context.Context, cmd string) error {
	if c.resolver != nil {
		c.maybeSwapPlaylistTargetWithCachedCDN(ctx, cmd, -1)
	}
	if c.fadeDuration > 0 && c.isAudioActivelyPlaying() {
		seq, fctx := c.beginFade()
		mergedCtx, cancelMerged := c.mergeFadeCtx(fctx, ctx)
		c.fadeOutSync(mergedCtx, seq)
		cancelMerged()

		c.pendingFadeIn.Store(true)
		if _, err := c.sendCommand(ctx, cmd); err != nil {
			c.pendingFadeIn.Store(false)
			c.setGainBestEffort(c.ctx, 0.0)
			return err
		}
		c.clearSponsorBlockState(0)
		_, _ = c.sendCommand(ctx, "set_property", "force-media-title", "")
		c.scheduleFadeInSafety(seq, max(200*time.Millisecond, 6*c.fadeDuration))
		return nil
	}
	_, err := c.sendCommand(ctx, cmd)
	if err == nil {
		c.clearSponsorBlockState(0)
		_, _ = c.sendCommand(ctx, "set_property", "force-media-title", "")
	}
	return err
}

// Next skips to the next track in the playlist.
func (c *IPCClient) Next(ctx context.Context) error {
	return c.switchPlaylistTrack(ctx, "playlist-next")
}

// Prev skips to the previous track in the playlist.
func (c *IPCClient) Prev(ctx context.Context) error {
	return c.switchPlaylistTrack(ctx, "playlist-prev")
}

// Seek seeks relative seconds in mpv and optimistically updates cached position.
func (c *IPCClient) Seek(ctx context.Context, seconds int) error {
	_, err := c.sendCommand(ctx, "seek", seconds)
	if err == nil {
		c.statusMu.Lock()
		nextPos := c.status.TimePos + float64(seconds)
		if nextPos < 0 {
			nextPos = 0
		}
		if c.status.Duration > 0 && nextPos > c.status.Duration {
			nextPos = c.status.Duration
		}
		c.status.TimePos = nextPos
		st := c.status
		c.statusMu.Unlock()
		c.broadcast(st)
	}
	return err
}

// SeekAbsolute seeks playback to an absolute timestamp in seconds in mpv.
func (c *IPCClient) SeekAbsolute(ctx context.Context, seconds float64) error {
	_, err := c.sendCommand(ctx, "seek", seconds, "absolute")
	return err
}

// ToggleVideoMode toggles audio-only vs video mode in launch defaults and on mpv.
// When managing a live mpv child process, it relaunches cleanly at the current
// timestamp with --no-video --force-window=no (or video window) so window managers
// never keep an orphan black window open.
func (c *IPCClient) ToggleVideoMode(ctx context.Context) (bool, error) {
	if c.ctx.Err() != nil {
		return false, ErrClientClosed
	}
	if c.hasManagedProc() {
		newAudioOnly := !c.isProcAudioOnly()
		c.launchMu.RLock()
		q := c.launchDefaults.Quality
		c.launchMu.RUnlock()
		err := c.SetPlaybackProfile(ctx, q, newAudioOnly)
		return !newAudioOnly, err
	}
	if !c.isConnected() {
		c.launchMu.Lock()
		c.launchDefaults.AudioOnly = !c.launchDefaults.AudioOnly
		if c.launchDefaults.AudioOnly {
			c.launchDefaults.Mode = "audio"
		} else if c.launchDefaults.Mode == "audio" {
			c.launchDefaults.Mode = "window"
		}
		audioOnly := c.launchDefaults.AudioOnly
		if c.resolver != nil {
			c.resolver.SetAudioOnly(audioOnly)
		}
		videoOn := !audioOnly
		c.launchMu.Unlock()
		return videoOn, nil
	}

	resp, err := c.sendCommand(ctx, "get_property", "vid")
	if err != nil {
		c.launchMu.RLock()
		videoOn := !c.launchDefaults.AudioOnly
		c.launchMu.RUnlock()
		return videoOn, err
	}

	var newAudioOnly bool
	if resp.Data == nil {
		c.launchMu.RLock()
		newAudioOnly = !c.launchDefaults.AudioOnly
		c.launchMu.RUnlock()
	} else {
		newAudioOnly = !isVideoDisabledValue(resp.Data)
	}

	wantVid := "auto"
	if newAudioOnly {
		wantVid = "no"
	}
	if _, err := c.sendCommand(ctx, "set_property", "vid", wantVid); err != nil {
		c.launchMu.RLock()
		videoOn := !c.launchDefaults.AudioOnly
		c.launchMu.RUnlock()
		return videoOn, err
	}

	c.launchMu.Lock()
	c.launchDefaults.AudioOnly = newAudioOnly
	if newAudioOnly {
		c.launchDefaults.Mode = "audio"
	} else if c.launchDefaults.Mode == "audio" {
		c.launchDefaults.Mode = "window"
	}
	if c.resolver != nil {
		c.resolver.SetAudioOnly(newAudioOnly)
	}
	c.launchMu.Unlock()
	return !newAudioOnly, nil
}

func isVideoDisabledValue(v any) bool {
	switch val := v.(type) {
	case string:
		return val == "no" || val == "false"
	case bool:
		return !val
	default:
		return false
	}
}

// Chapters queries mpv's "chapter-list" property and parses chapter titles and timestamps.
func (c *IPCClient) Chapters(ctx context.Context) ([]Chapter, error) {
	resp, err := c.sendCommand(ctx, "get_property", "chapter-list")
	if err != nil {
		return nil, err
	}
	if resp.Data == nil {
		return []Chapter{}, nil
	}
	rawList, ok := resp.Data.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected chapter-list payload type %T", resp.Data)
	}
	chapters := make([]Chapter, 0, len(rawList))
	for _, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var ch Chapter
		if title, ok := m["title"].(string); ok {
			ch.Title = title
		}
		if t, ok := toFloat64(m["time"]); ok {
			ch.Time = t
		}
		chapters = append(chapters, ch)
	}
	return chapters, nil
}

// AddVolume adjusts playback volume by delta.
func (c *IPCClient) AddVolume(ctx context.Context, delta float64) error {
	_, err := c.sendCommand(ctx, "add", "volume", delta)
	return err
}

// SetVolume sets launch default and live mpv volume clamped to [5, 100].
func (c *IPCClient) SetVolume(ctx context.Context, vol int) error {
	if c.ctx.Err() != nil {
		return ErrClientClosed
	}
	if vol < 5 {
		vol = 5
	} else if vol > 100 {
		vol = 100
	}
	if c.isConnected() {
		if _, err := c.sendCommand(ctx, "set_property", "volume", vol); err != nil {
			return err
		}
	}
	c.launchMu.Lock()
	c.launchDefaults.Volume = vol
	c.launchMu.Unlock()

	c.statusMu.Lock()
	c.status.Volume = float64(vol)
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
	return nil
}

// SetLaunchMode updates the default launch mode ("window", "audio", "pip", "fs")
// and applies window/fullscreen/ontop/audio-only state live on an active mpv instance.
func (c *IPCClient) SetLaunchMode(ctx context.Context, mode string) error {
	if c.ctx.Err() != nil {
		return ErrClientClosed
	}
	norm := strings.ToLower(strings.TrimSpace(mode))
	switch norm {
	case "window", "audio", "pip", "fs":
	default:
		norm = "window"
	}
	wantAudio := norm == "audio"

	c.launchMu.Lock()
	prevAudio := c.launchDefaults.AudioOnly
	c.launchDefaults.Mode = norm
	c.launchDefaults.AudioOnly = wantAudio
	quality := c.launchDefaults.Quality
	if c.resolver != nil {
		c.resolver.SetAudioOnly(wantAudio)
	}
	c.launchMu.Unlock()

	if prevAudio != wantAudio || (c.hasManagedProc() && c.isProcAudioOnly() != wantAudio) {
		err := c.SetPlaybackProfile(ctx, quality, wantAudio)
		if !wantAudio {
			c.launchMu.Lock()
			c.launchDefaults.Mode = norm
			c.launchMu.Unlock()
		}
		return err
	}

	if wantAudio || !c.isConnected() {
		return nil
	}

	switch norm {
	case "fs":
		if _, err := c.sendCommand(ctx, "set_property", "ontop", false); err != nil {
			return err
		}
		_, err := c.sendCommand(ctx, "set_property", "fullscreen", true)
		return err
	case "pip":
		if _, err := c.sendCommand(ctx, "set_property", "fullscreen", false); err != nil {
			return err
		}
		_, err := c.sendCommand(ctx, "set_property", "ontop", true)
		return err
	default: // "window"
		if _, err := c.sendCommand(ctx, "set_property", "fullscreen", false); err != nil {
			return err
		}
		_, err := c.sendCommand(ctx, "set_property", "ontop", false)
		return err
	}
}

// SetCookieJar updates the cookie jar path for future mpv launches, the stream resolver, and smart radio.
func (c *IPCClient) SetCookieJar(path string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(path)
	c.launchMu.Lock()
	c.launchDefaults.CookieJarPath = trimmed
	if c.resolver != nil {
		c.resolver.SetCookieJar(trimmed)
	}
	rc := c.radioClient
	c.launchMu.Unlock()
	if rc != nil {
		rc.SetCookiesPath(trimmed)
	}
}

// SetPrefetchLimit updates the concurrency limit for background stream prefetching (0 disables Prefetch).
func (c *IPCClient) SetPrefetchLimit(n int) {
	if c == nil {
		return
	}
	c.launchMu.Lock()
	c.prefetchLimit = n
	c.prefetchLimitSet = true
	if c.resolver != nil {
		c.resolver.SetPrefetchLimit(n)
	}
	c.launchMu.Unlock()
}

// SetSpeed sets playback speed clamped between 0.5 and 2.0, persisting it for
// future launches and updating a live mpv instance when connected.
func (c *IPCClient) SetSpeed(ctx context.Context, speed float64) error {
	if c.ctx.Err() != nil {
		return ErrClientClosed
	}
	clamped := clampSpeed(speed)
	if c.isConnected() {
		if _, err := c.sendCommand(ctx, "set_property", "speed", clamped); err != nil {
			return err
		}
	}
	c.launchMu.Lock()
	c.launchDefaults.Speed = clamped
	c.launchMu.Unlock()

	c.statusMu.Lock()
	c.status.Speed = clamped
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
	return nil
}

// SetAudioProfile updates the active audio mastering/EQ profile and applies it
// immediately to a running mpv instance via set_property af without interrupting playback.
func (c *IPCClient) SetAudioProfile(ctx context.Context, profile string) error {
	if c.ctx.Err() != nil {
		return ErrClientClosed
	}
	norm := NormalizeAudioProfile(profile)
	af := AudioProfileFilter(norm)
	if c.isConnected() {
		if _, err := c.sendCommand(ctx, "set_property", "af", af); err != nil {
			return err
		}
	}
	c.launchMu.Lock()
	c.launchDefaults.AudioProfile = norm
	c.launchMu.Unlock()
	return nil
}

// ToggleLoop toggles single-file looping between "inf" and "no" on mpv.
func (c *IPCClient) ToggleLoop(ctx context.Context) (bool, error) {
	cur := c.Status().LoopFile
	next := !cur
	val := "no"
	if next {
		val = "inf"
	}
	if _, err := c.sendCommand(ctx, "set_property", "loop-file", val); err != nil {
		return cur, err
	}
	c.statusMu.Lock()
	c.status.LoopFile = next
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
	return next, nil
}

// ToggleMute toggles mpv's audio mute property and broadcasts the updated state.
func (c *IPCClient) ToggleMute(ctx context.Context) (bool, error) {
	cur := c.Status().Muted
	if resp, err := c.sendCommand(ctx, "get_property", "mute"); err == nil {
		if b, ok := resp.Data.(bool); ok {
			cur = b
		}
	}
	next := !cur
	if _, err := c.sendCommand(ctx, "set_property", "mute", next); err != nil {
		return cur, err
	}
	c.statusMu.Lock()
	c.status.Muted = next
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
	return next, nil
}

// SetABLoop configures mpv's ab-loop-a and ab-loop-b properties and updates status.
func (c *IPCClient) SetABLoop(ctx context.Context, aSet bool, a float64, bSet bool, b float64) error {
	var aVal any = "no"
	if aSet {
		aVal = a
	}
	if _, err := c.sendCommand(ctx, "set_property", "ab-loop-a", aVal); err != nil {
		return err
	}
	var bVal any = "no"
	if bSet {
		bVal = b
	}
	if _, err := c.sendCommand(ctx, "set_property", "ab-loop-b", bVal); err != nil {
		return err
	}
	c.statusMu.Lock()
	c.status.ABLoopASet = aSet
	if aSet {
		c.status.ABLoopA = a
	} else {
		c.status.ABLoopA = 0
	}
	c.status.ABLoopBSet = bSet
	if bSet {
		c.status.ABLoopB = b
	} else {
		c.status.ABLoopB = 0
	}
	st := c.status
	c.statusMu.Unlock()
	c.broadcast(st)
	return nil
}

// ClearABLoop disables any active A-B loop points in mpv.
func (c *IPCClient) ClearABLoop(ctx context.Context) error {
	return c.SetABLoop(ctx, false, 0, false, 0)
}

// CycleSubtitles toggles mpv's sub-visibility property and ensures sid=auto when enabling.
func (c *IPCClient) CycleSubtitles(ctx context.Context) (bool, error) {
	var cur bool
	if resp, err := c.sendCommand(ctx, "get_property", "sub-visibility"); err == nil {
		if b, ok := resp.Data.(bool); ok {
			cur = b
		}
	}
	next := !cur
	if _, err := c.sendCommand(ctx, "set_property", "sub-visibility", next); err != nil {
		return false, err
	}
	if next {
		_, _ = c.sendCommand(ctx, "set_property", "sid", "auto")
	}
	return next, nil
}

// TogglePiP toggles mpv's ontop property for Picture-in-Picture / floating mode.
// On Hyprland (Wayland), where client-side ontop is ignored by the compositor,
// it also dispatches native hyprctl float/pin/resize commands for mpv's PID.
func (c *IPCClient) TogglePiP(ctx context.Context) (bool, error) {
	var cur bool
	if resp, err := c.sendCommand(ctx, "get_property", "ontop"); err == nil {
		if b, ok := resp.Data.(bool); ok {
			cur = b
		}
	}
	next := !cur
	if _, err := c.sendCommand(ctx, "set_property", "ontop", next); err != nil {
		return false, err
	}
	_, _ = c.sendCommand(ctx, "set_property", "border", !next)
	_, _ = c.sendCommand(ctx, "set_property", "keepaspect-window", true)
	if os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") != "" {
		if resp, err := c.sendCommand(ctx, "get_property", "pid"); err == nil {
			if pidFloat, ok := resp.Data.(float64); ok && pidFloat > 0 {
				applyHyprlandPiP(ctx, int(pidFloat), next)
			}
		}
	}
	return next, nil
}

func applyHyprlandPiP(ctx context.Context, pid int, enable bool) {
	hyprctl, err := exec.LookPath("hyprctl")
	if err != nil {
		return
	}
	target := fmt.Sprintf("pid:%d", pid)

	// Hyprland >= 0.57 uses Lua eval syntax for window dispatchers.
	var luaCode string
	if enable {
		luaCode = fmt.Sprintf(`hl.dispatch(hl.dsp.window.float({window=%q})); hl.dispatch(hl.dsp.window.pin({window=%q})); hl.dispatch(hl.dsp.window.resize({window=%q, size="exact 480 270"}))`, target, target, target)
	} else {
		luaCode = fmt.Sprintf(`hl.dispatch(hl.dsp.window.pin({window=%q})); hl.dispatch(hl.dsp.window.float({window=%q}))`, target, target)
	}
	if err := exec.CommandContext(ctx, hyprctl, "eval", luaCode).Run(); err == nil {
		return
	}

	// Fallback for legacy Hyprland (< 0.57) batch dispatcher syntax.
	var batch string
	if enable {
		batch = fmt.Sprintf("dispatch setfloating %s; dispatch pin %s; dispatch resizewindowpixel exact 480 270,%s", target, target, target)
	} else {
		batch = fmt.Sprintf("dispatch pin %s; dispatch settiled %s", target, target)
	}
	_ = exec.CommandContext(ctx, hyprctl, "--batch", batch).Run()
}

// Playlist queries mpv's "playlist" property and returns the active playlist entries.
func (c *IPCClient) Playlist(ctx context.Context) ([]PlaylistItem, error) {
	resp, err := c.sendCommand(ctx, "get_property", "playlist")
	if err != nil {
		return nil, err
	}
	if resp.Data == nil {
		return []PlaylistItem{}, nil
	}
	rawList, ok := resp.Data.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected playlist payload type %T", resp.Data)
	}
	items := make([]PlaylistItem, 0, len(rawList))
	for i, raw := range rawList {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		item := PlaylistItem{Index: i}
		if fn, ok := m["filename"].(string); ok {
			item.Filename = fn
			item.VideoID = c.extractTrackVideoID(fn)
		}
		if title, ok := m["title"].(string); ok {
			item.Title = title
		}
		if cur, ok := m["current"].(bool); ok {
			item.Current = cur
		}
		if item.VideoID == "" && item.Current {
			c.statusMu.RLock()
			curVID := c.status.VideoID
			c.statusMu.RUnlock()
			if curVID != "" {
				item.VideoID = curVID
			}
		}
		if item.VideoID != "" {
			c.metaMu.RLock()
			meta, okMeta := c.trackMeta[item.VideoID]
			c.metaMu.RUnlock()
			if okMeta {
				if strings.TrimSpace(item.Title) == "" || item.Title == item.Filename || strings.HasPrefix(item.Title, "http") {
					if disp := meta.DisplayTitle(); disp != "" {
						item.Title = disp
					}
				}
				if meta.Artist != "" {
					item.Artist = meta.Artist
				}
				if meta.DurationSec > 0 {
					item.Duration = FormatTime(float64(meta.DurationSec))
				}
			}
		}
		if strings.TrimSpace(item.Title) == "" {
			item.Title = item.Filename
		}
		items = append(items, item)
	}
	c.playlistMu.Lock()
	c.mpvPlaylist = append(make([]PlaylistItem, 0, len(items)), items...)
	c.playlistMu.Unlock()
	return items, nil
}

// PlayPlaylistIndex switches playback to the playlist entry at index.
func (c *IPCClient) PlayPlaylistIndex(ctx context.Context, index int) error {
	if index < 0 {
		return fmt.Errorf("invalid playlist index: %d", index)
	}
	if c.resolver != nil {
		c.maybeSwapPlaylistTargetWithCachedCDN(ctx, "", index)
	}
	if _, err := c.sendCommand(ctx, "set_property", "playlist-pos", index); err != nil {
		return err
	}
	c.clearSponsorBlockState(0)
	_, _ = c.sendCommand(ctx, "set_property", "force-media-title", "")
	return nil
}

// RemovePlaylistIndex removes the playlist entry at index.
func (c *IPCClient) RemovePlaylistIndex(ctx context.Context, index int) error {
	if index < 0 {
		return fmt.Errorf("invalid playlist index: %d", index)
	}
	c.playlistOpMu.Lock()
	defer c.playlistOpMu.Unlock()
	if _, err := c.sendCommand(ctx, "playlist-remove", index); err != nil {
		return err
	}
	c.playlistMu.Lock()
	if index < len(c.mpvPlaylist) {
		c.mpvPlaylist = append(c.mpvPlaylist[:index], c.mpvPlaylist[index+1:]...)
		for i := range c.mpvPlaylist {
			c.mpvPlaylist[i].Index = i
		}
	}
	c.playlistMu.Unlock()
	return nil
}

// ClearPlaylist removes all playlist entries except the currently playing item.
func (c *IPCClient) ClearPlaylist(ctx context.Context) error {
	c.playlistOpMu.Lock()
	defer c.playlistOpMu.Unlock()
	c.playlistMu.Lock()
	c.userQueuedIDs = nil
	var kept []PlaylistItem
	for _, it := range c.mpvPlaylist {
		if it.Current {
			it.Index = 0
			kept = append(kept, it)
			break
		}
	}
	c.mpvPlaylist = kept
	c.lookaheadLastKey = ""
	c.playlistMu.Unlock()
	_, err := c.sendCommand(ctx, "playlist-clear")
	return err
}

// Status returns the latest cached playback Status.
func (c *IPCClient) Status() Status {
	c.statusMu.RLock()
	defer c.statusMu.RUnlock()
	return c.status
}

// Subscribe returns a channel that receives Status updates until ctx is canceled or Close is called.
func (c *IPCClient) Subscribe(ctx context.Context) <-chan Status {
	if ctx == nil {
		ctx = context.Background()
	}

	c.subMu.Lock()
	if c.closed || ctx.Err() != nil {
		c.subMu.Unlock()
		ch := make(chan Status)
		close(ch)
		return ch
	}

	ch := make(chan Status, 16)
	id := c.nextSubID
	c.nextSubID++
	c.subs[id] = ch
	c.subMu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
		case <-c.done:
		}
		c.subMu.Lock()
		if subCh, ok := c.subs[id]; ok {
			delete(c.subs, id)
			close(subCh)
		}
		c.subMu.Unlock()
	}()

	return ch
}

func (c *IPCClient) broadcast(st Status) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.closed {
		return
	}
	for _, ch := range c.subs {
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

// Close shuts down the IPC client, stops any managed mpv process, closes the
// socket, and releases all subscribers.
func (c *IPCClient) Close() error {
	c.closeOnce.Do(func() {
		if c.isConnected() {
			quitCtx, quitCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			_, _ = c.sendCommand(quitCtx, "quit")
			quitCancel()
		}
		c.cancel()
		c.resetFadeState()
		close(c.done)
		c.killManagedMPV()

		c.connMu.Lock()
		conn := c.conn
		c.conn = nil
		c.connMu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}

		c.failPending(ErrClientClosed)

		c.subMu.Lock()
		c.closed = true
		for id, ch := range c.subs {
			delete(c.subs, id)
			close(ch)
		}
		c.subMu.Unlock()
	})

	c.wg.Wait()
	if c.audioCache != nil {
		c.audioCache.Close()
	}
	return nil
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

const (
	minPlaybackSpeed = 0.5
	maxPlaybackSpeed = 2.0
)

func clampSpeed(speed float64) float64 {
	if math.IsNaN(speed) {
		return 1.0
	}
	if speed < minPlaybackSpeed {
		return minPlaybackSpeed
	}
	if speed > maxPlaybackSpeed {
		return maxPlaybackSpeed
	}
	return speed
}

func parseLoopFileValue(v any) (bool, bool) {
	switch val := v.(type) {
	case bool:
		return val, true
	case string:
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "inf", "yes", "true":
			return true, true
		case "no", "false", "":
			return false, true
		default:
			return false, false
		}
	default:
		return false, false
	}
}
