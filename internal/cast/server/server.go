package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ServeMode describes how the local HTTP server delivers a media stream to a TV.
type ServeMode string

const (
	ModeLocalFile ServeMode = "local_file"
	ModeProxy     ServeMode = "proxy"
	ModeFFmpeg    ServeMode = "ffmpeg"
)

const (
	dlnaFeaturesSeekable  = "DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000"
	dlnaFeaturesStreaming = "DLNA.ORG_OP=00;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000"
)

// StreamSpec describes a local file or resolved remote stream to serve over LAN.
type StreamSpec struct {
	LocalPath string
	VideoURL  string
	AudioURL  string
	UserAgent string
	AudioOnly bool
	IsLive    bool
	StartSec  float64
}

// RouteDecision captures the resolved serving mode, MIME type, and URL suffix.
type RouteDecision struct {
	Mode        ServeMode
	ContentType string
	Ext         string
}

const (
	ffmpegHeadMaxBytes = 2 * 1024 * 1024 // 2 MiB replayable head buffer absorbs DLNA probe GETs without respawning ffmpeg
	ffmpegIdleTTL      = 15 * time.Second
)

type registeredStream struct {
	spec     StreamSpec
	decision RouteDecision
	session  *ffmpegStreamSession
}

type ffmpegStreamSession struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu            sync.Mutex
	cond          *sync.Cond
	head          []byte
	headDone      bool
	eof           bool
	closed        bool
	tailClaimed   bool
	activeReaders int
	idleTimer     *time.Timer

	tailCh chan []byte
}

// Server is a lightweight LAN HTTP server that serves local files, Range-capable
// HTTP proxies, and on-the-fly ffmpeg remux/transcode streams to DLNA/Cast devices.
type Server struct {
	listener   net.Listener
	httpServer *http.Server
	httpClient *http.Client
	ffmpegBin  string
	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu           sync.RWMutex
	streams      map[string]*registeredStream
	artworks     map[string]string
	order        []string
	prewarmToken string
}

// New starts a local HTTP stream server on an ephemeral port bound to all interfaces
// so LAN devices (such as a Samsung TV) can fetch streams from this machine.
func New(ffmpegBin string) (*Server, error) {
	if strings.TrimSpace(ffmpegBin) == "" {
		ffmpegBin = "ffmpeg"
	}
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		return nil, fmt.Errorf("cast server listen: %w", err)
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Server{
		listener: ln,
		httpClient: &http.Client{
			Timeout: 0, // streaming responses may last hours
		},
		ffmpegBin:  ffmpegBin,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		streams:    make(map[string]*registeredStream),
		artworks:   make(map[string]string),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/stream/", s.handleStream)
	mux.HandleFunc("/artwork/", s.handleArtwork)
	s.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}
	go func() {
		_ = s.httpServer.Serve(ln)
	}()
	return s, nil
}

// Port returns the TCP port the server is listening on.
func (s *Server) Port() int {
	if s == nil || s.listener == nil {
		return 0
	}
	if addr, ok := s.listener.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	return 0
}

// Close cancels all active streaming requests/ffmpeg processes and shuts down the HTTP server.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	var sessions []*ffmpegStreamSession
	for _, entry := range s.streams {
		if entry != nil && entry.session != nil {
			sessions = append(sessions, entry.session)
			entry.session = nil
		}
	}
	s.mu.Unlock()
	for _, sess := range sessions {
		sess.close()
	}
	if s.baseCancel != nil {
		s.baseCancel()
	}
	if s.httpServer == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return s.httpServer.Close()
	}
	return nil
}

// LocalIPForTarget determines the local LAN IPv4 address used to reach targetHost.
func LocalIPForTarget(targetHost string) (string, error) {
	probe := "1.1.1.1:80"
	if host := strings.TrimSpace(targetHost); host != "" {
		if _, _, err := net.SplitHostPort(host); err == nil {
			probe = host
		} else {
			probe = net.JoinHostPort(host, "80")
		}
	}
	conn, err := net.DialTimeout("udp4", probe, 1500*time.Millisecond)
	if err != nil {
		return "", fmt.Errorf("resolve local LAN IP for %s: %w", targetHost, err)
	}
	defer func() { _ = conn.Close() }()
	udpAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || udpAddr.IP == nil {
		return "", errors.New("could not determine local LAN IP")
	}
	return udpAddr.IP.String(), nil
}

// Register binds a StreamSpec to a fresh LAN URL reachable by targetHost.
func (s *Server) Register(spec StreamSpec, targetHost string) (streamURL string, decision RouteDecision, err error) {
	decision, err = SelectRoute(spec)
	if err != nil {
		return "", RouteDecision{}, err
	}
	lanIP, err := LocalIPForTarget(targetHost)
	if err != nil {
		return "", RouteDecision{}, err
	}
	token := randomToken() + decision.Ext
	var evicted []*ffmpegStreamSession
	s.mu.Lock()
	s.streams[token] = &registeredStream{spec: spec, decision: decision}
	s.order = append(s.order, token)
	const maxRegistered = 16
	for len(s.order) > maxRegistered {
		oldest := s.order[0]
		s.order = s.order[1:]
		if old := s.streams[oldest]; old != nil && old.session != nil {
			evicted = append(evicted, old.session)
		}
		delete(s.streams, oldest)
	}
	s.mu.Unlock()
	for _, sess := range evicted {
		sess.close()
	}

	streamURL = fmt.Sprintf("http://%s:%d/stream/%s", lanIP, s.Port(), token)
	return streamURL, decision, nil
}

// Prewarm starts the background ffmpeg remux/transcode pipeline for streamURL immediately
// so initial segments are already buffered in RAM while DLNA SOAP Stop/SetAVTransportURI
// round-trips are in flight. Any idle prewarmed session from an earlier track is canceled.
func (s *Server) Prewarm(streamURL string) {
	if s == nil {
		return
	}
	idx := strings.LastIndex(streamURL, "/stream/")
	if idx < 0 {
		return
	}
	token := strings.TrimSpace(streamURL[idx+len("/stream/"):])
	if token == "" || strings.Contains(token, "/") {
		return
	}

	var stale *ffmpegStreamSession
	s.mu.Lock()
	if s.prewarmToken != "" && s.prewarmToken != token {
		if prev := s.streams[s.prewarmToken]; prev != nil && prev.session != nil && prev.session.isIdle() {
			stale = prev.session
			prev.session = nil
		}
	}
	entry, ok := s.streams[token]
	if ok && entry != nil && entry.decision.Mode == ModeFFmpeg && entry.session == nil && s.baseCtx.Err() == nil {
		if sess, err := s.startFFmpegSession(entry.spec, 0); err == nil {
			entry.session = sess
			s.prewarmToken = token
		}
	}
	s.mu.Unlock()
	if stale != nil {
		stale.close()
	}
}

// RegisterArtwork exposes embedded cover art from a local audio/media file as a LAN JPEG URL.
func (s *Server) RegisterArtwork(localMediaPath, targetHost string) (string, error) {
	p := strings.TrimSpace(localMediaPath)
	if p == "" {
		return "", errors.New("empty local media path")
	}
	lanIP, err := LocalIPForTarget(targetHost)
	if err != nil {
		return "", err
	}
	token := randomToken() + ".jpg"
	s.mu.Lock()
	s.artworks[token] = p
	if len(s.artworks) > 32 {
		for k := range s.artworks {
			if k != token {
				delete(s.artworks, k)
				break
			}
		}
	}
	s.mu.Unlock()
	return fmt.Sprintf("http://%s:%d/artwork/%s", lanIP, s.Port(), token), nil
}

func (s *Server) handleArtwork(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/artwork/")
	if token == "" || strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	mediaPath, ok := s.artworks[token]
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("transferMode.dlna.org", "Interactive")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	cmd := exec.CommandContext(r.Context(), s.ffmpegBin,
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", mediaPath, "-an", "-c:v", "mjpeg", "-frames:v", "1", "-f", "image2", "pipe:1",
	)
	img, err := cmd.Output()
	if err != nil || len(img) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(img)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img)
}

// SelectRoute chooses the optimal delivery mode, MIME type, and extension for spec.
func SelectRoute(spec StreamSpec) (RouteDecision, error) {
	if strings.TrimSpace(spec.LocalPath) != "" {
		ext := strings.ToLower(filepath.Ext(spec.LocalPath))
		if ext == ".opus" || (spec.AudioOnly && ext == ".webm") || (spec.StartSec > 0 && (ext == ".webm" || ext == ".opus")) {
			return RouteDecision{Mode: ModeFFmpeg, ContentType: "audio/mpeg", Ext: ".mp3"}, nil
		}
		ct, normExt := mimeForExt(ext, spec.AudioOnly)
		return RouteDecision{Mode: ModeLocalFile, ContentType: ct, Ext: normExt}, nil
	}

	videoURL := strings.TrimSpace(spec.VideoURL)
	audioURL := strings.TrimSpace(spec.AudioURL)
	if videoURL == "" && audioURL == "" {
		return RouteDecision{}, errors.New("stream spec has no local path or stream URL")
	}

	if spec.AudioOnly {
		src := audioURL
		if src == "" {
			src = videoURL
		}
		if isHLSURL(src) || isWebMOrOpusURL(src) || spec.StartSec > 0 {
			return RouteDecision{Mode: ModeFFmpeg, ContentType: "audio/mpeg", Ext: ".mp3"}, nil
		}
		if ct, ext, ok := directAudioMIME(src); ok {
			return RouteDecision{Mode: ModeProxy, ContentType: ct, Ext: ext}, nil
		}
		return RouteDecision{Mode: ModeFFmpeg, ContentType: "audio/mpeg", Ext: ".mp3"}, nil
	}

	// Video mode: split DASH, HLS, or seek-offset streams go through ffmpeg remux
	// into MPEG-TS (video/mpeg), Samsung Tizen's native broadcast container.
	if (videoURL != "" && audioURL != "") || isHLSURL(videoURL) || spec.StartSec > 0 {
		return RouteDecision{Mode: ModeFFmpeg, ContentType: "video/mpeg", Ext: ".ts"}, nil
	}
	if isWebMOrOpusURL(videoURL) {
		return RouteDecision{Mode: ModeProxy, ContentType: "video/webm", Ext: ".webm"}, nil
	}
	return RouteDecision{Mode: ModeProxy, ContentType: "video/mp4", Ext: ".mp4"}, nil
}

// BuildFFmpegArgs constructs the ffmpeg CLI arguments for streaming remux/transcode.
func BuildFFmpegArgs(spec StreamSpec) ([]string, error) {
	args := []string{
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
	}

	// Note: -fflags, -analyzeduration, and -probesize are per-input options in ffmpeg
	// and reset after each -i, so they MUST be emitted before every input stream.
	addInput := func(target string, isAudioInput bool) {
		analyzeDur := "250000"
		probeSize := "262144"
		if isAudioInput {
			analyzeDur = "150000"
			probeSize = "65536"
		}
		args = append(args,
			"-fflags", "+nobuffer",
			"-analyzeduration", analyzeDur,
			"-probesize", probeSize,
		)
		isHTTP := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
		isHLS := isHLSURL(target)
		if isHLS {
			// Required so ffmpeg can read cached local .m3u8 playlists pointing to https:// segments.
			// Enable http_multiple segment pipelining on video inputs while keeping audio inputs
			// non-blocking so local seg0 emits byte 1 in <100ms without waiting on remote seg1 TLS.
			args = append(args,
				"-protocol_whitelist", "file,http,https,tcp,tls,crypto,data",
				"-http_persistent", "1",
			)
			if !isAudioInput {
				args = append(args, "-http_multiple", "1")
			}
			if spec.IsLive {
				args = append(args, "-live_start_index", "-1")
			}
		}
		if isHTTP {
			if ua := strings.TrimSpace(spec.UserAgent); ua != "" {
				args = append(args, "-user_agent", ua)
			}
			if !isHLS {
				args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "3")
			}
		}
		if spec.StartSec > 0 && !isHLS {
			args = append(args, "-ss", strconv.FormatFloat(spec.StartSec, 'f', 2, 64))
		}
		args = append(args, "-i", target)
	}

	if spec.AudioOnly || strings.EqualFold(filepath.Ext(strings.TrimSpace(spec.LocalPath)), ".opus") {
		src := strings.TrimSpace(spec.LocalPath)
		if src == "" {
			src = strings.TrimSpace(spec.AudioURL)
		}
		if src == "" {
			src = strings.TrimSpace(spec.VideoURL)
		}
		if src == "" {
			return nil, errors.New("no audio input for ffmpeg")
		}
		addInput(src, true)
		if spec.StartSec > 0 && isHLSURL(src) {
			args = append(args, "-ss", strconv.FormatFloat(spec.StartSec, 'f', 2, 64))
		}
		args = append(args, "-vn", "-c:a", "libmp3lame", "-b:a", "256k", "-avoid_negative_ts", "make_zero", "-flush_packets", "1", "-f", "mp3", "pipe:1")
		return args, nil
	}

	videoSrc := strings.TrimSpace(spec.LocalPath)
	if videoSrc == "" {
		videoSrc = strings.TrimSpace(spec.VideoURL)
	}
	if videoSrc == "" {
		return nil, errors.New("no video input for ffmpeg")
	}
	addInput(videoSrc, false)

	audioSrc := strings.TrimSpace(spec.AudioURL)
	if audioSrc != "" && spec.LocalPath == "" {
		addInput(audioSrc, true)
		if spec.StartSec > 0 && (isHLSURL(videoSrc) || isHLSURL(audioSrc)) {
			args = append(args, "-ss", strconv.FormatFloat(spec.StartSec, 'f', 2, 64))
		}
		args = append(args, "-map", "0:v:0", "-map", "1:a:0")
	} else {
		if spec.StartSec > 0 && isHLSURL(videoSrc) {
			args = append(args, "-ss", strconv.FormatFloat(spec.StartSec, 'f', 2, 64))
		}
		// Explicitly map primary video + optional audio so HLS live playlists do not
		// copy incompatible timed_id3/data streams into MPEG-TS.
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
	}

	// Always encode audio to clean ADTS-framed AAC for MPEG-TS with zero muxpreload delay;
	// raw copied AAC/Opus from YouTube fMP4/HLS triggers "unsupported format" on Samsung Tizen DLNA.
	args = append(args, "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-max_muxing_queue_size", "1024", "-avoid_negative_ts", "make_zero", "-flush_packets", "1", "-muxdelay", "0", "-muxpreload", "0", "-mpegts_flags", "+resend_headers", "-f", "mpegts", "pipe:1")
	return args, nil
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/stream/")
	if token == "" || strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	entry, ok := s.streams[token]
	var snap registeredStream
	if ok && entry != nil {
		snap = registeredStream{spec: entry.spec, decision: entry.decision}
	} else {
		ok = false
	}
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	switch snap.decision.Mode {
	case ModeLocalFile:
		s.serveLocalFile(w, r, snap)
	case ModeProxy:
		s.serveProxy(w, r, snap)
	case ModeFFmpeg:
		s.serveFFmpeg(w, r, token, snap)
	default:
		http.Error(w, "unsupported stream mode", http.StatusInternalServerError)
	}
}

func (s *Server) serveLocalFile(w http.ResponseWriter, r *http.Request, entry registeredStream) {
	f, err := os.Open(entry.spec.LocalPath)
	if err != nil {
		http.Error(w, "file unavailable", http.StatusNotFound)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "stat failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", entry.decision.ContentType)
	w.Header().Set("transferMode.dlna.org", "Streaming")
	w.Header().Set("contentFeatures.dlna.org", dlnaFeaturesSeekable)
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) serveProxy(w http.ResponseWriter, r *http.Request, entry registeredStream) {
	target := strings.TrimSpace(entry.spec.VideoURL)
	if entry.spec.AudioOnly && strings.TrimSpace(entry.spec.AudioURL) != "" {
		target = strings.TrimSpace(entry.spec.AudioURL)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Many CDNs (including googlevideo.com) reject HTTP HEAD with 403/405.
	// Translate HEAD into a 1-byte Range GET to obtain Content-Length cleanly.
	if r.Method == http.MethodHead {
		ct := entry.decision.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("transferMode.dlna.org", "Streaming")
		w.Header().Set("contentFeatures.dlna.org", dlnaFeaturesSeekable)

		probeCtx, probeCancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		defer probeCancel()
		probeReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target, nil)
		if err == nil {
			if ua := strings.TrimSpace(entry.spec.UserAgent); ua != "" {
				probeReq.Header.Set("User-Agent", ua)
			}
			probeReq.Header.Set("Range", "bytes=0-0")
			if probeResp, err := s.httpClient.Do(probeReq); err == nil {
				defer func() { _ = probeResp.Body.Close() }()
				_, _ = io.Copy(io.Discard, io.LimitReader(probeResp.Body, 16))
				if cr := probeResp.Header.Get("Content-Range"); cr != "" {
					if idx := strings.LastIndexByte(cr, '/'); idx >= 0 {
						if total := strings.TrimSpace(cr[idx+1:]); total != "" && total != "*" {
							w.Header().Set("Content-Length", total)
						}
					}
				} else if cl := probeResp.Header.Get("Content-Length"); cl != "" && probeResp.StatusCode == http.StatusOK {
					w.Header().Set("Content-Length", cl)
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		http.Error(w, "invalid upstream URL", http.StatusBadGateway)
		return
	}
	if ua := strings.TrimSpace(entry.spec.UserAgent); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		http.Error(w, "upstream fetch failed", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	ct := entry.decision.ContentType
	if ct == "" {
		ct = resp.Header.Get("Content-Type")
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if val := resp.Header.Get(h); val != "" {
			w.Header().Set(h, val)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("transferMode.dlna.org", "Streaming")
	w.Header().Set("contentFeatures.dlna.org", dlnaFeaturesSeekable)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (sess *ffmpegStreamSession) isIdle() bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return !sess.closed && sess.activeReaders == 0 && !sess.tailClaimed
}

func (sess *ffmpegStreamSession) armIdleTimerLocked() {
	if sess.idleTimer != nil {
		sess.idleTimer.Stop()
	}
	if sess.closed || sess.activeReaders > 0 {
		return
	}
	sess.idleTimer = time.AfterFunc(ffmpegIdleTTL, func() {
		sess.mu.Lock()
		shouldClose := !sess.closed && sess.activeReaders == 0
		sess.mu.Unlock()
		if shouldClose {
			sess.close()
		}
	})
}

func (sess *ffmpegStreamSession) tryAttachLocked() bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closed || sess.tailClaimed {
		return false
	}
	sess.activeReaders++
	if sess.idleTimer != nil {
		sess.idleTimer.Stop()
		sess.idleTimer = nil
	}
	return true
}

func (sess *ffmpegStreamSession) releaseReader(claimedTail bool) {
	if claimedTail {
		sess.close()
		return
	}
	sess.mu.Lock()
	if sess.activeReaders > 0 {
		sess.activeReaders--
	}
	sess.armIdleTimerLocked()
	sess.mu.Unlock()
}

func (sess *ffmpegStreamSession) close() {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.closed = true
	if sess.idleTimer != nil {
		sess.idleTimer.Stop()
		sess.idleTimer = nil
	}
	sess.cond.Broadcast()
	sess.mu.Unlock()
	if sess.cancel != nil {
		sess.cancel()
	}
	<-sess.done
}

// sliceLocalM3U8ForSeek trims leading VOD HLS segments up to startSec and writes
// a temporary playlist so ffmpeg starts directly near startSec without hitting the
// libavformat HLS input-side -ss bug on RFC 8216 packed ADTS audio streams.
func sliceLocalM3U8ForSeek(path string, startSec float64) (slicedPath string, ok bool) {
	if startSec <= 0 || !isHLSURL(path) || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return "", false
	}
	lines := strings.Split(string(raw), "\n")
	type hlsSeg struct {
		dur   float64
		lines []string
	}
	var header []string
	var segs []hlsSeg
	var pending []string
	inHeader := true
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			inHeader = false
			pending = append(pending, line)
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-ENDLIST") {
			continue
		}
		if inHeader && strings.HasPrefix(line, "#") {
			header = append(header, line)
			continue
		}
		if strings.HasPrefix(line, "#") {
			pending = append(pending, line)
			continue
		}
		// Segment URI line.
		var dur float64
		for _, p := range pending {
			if strings.HasPrefix(p, "#EXTINF:") {
				val := strings.TrimPrefix(p, "#EXTINF:")
				if comma := strings.IndexByte(val, ','); comma >= 0 {
					val = val[:comma]
				}
				dur, _ = strconv.ParseFloat(strings.TrimSpace(val), 64)
				break
			}
		}
		pending = append(pending, line)
		segs = append(segs, hlsSeg{dur: dur, lines: pending})
		pending = nil
	}
	if len(segs) == 0 {
		return "", false
	}

	skipIdx := 0
	var elapsed float64
	for skipIdx < len(segs)-1 && elapsed+segs[skipIdx].dur <= startSec {
		elapsed += segs[skipIdx].dur
		skipIdx++
	}

	var out strings.Builder
	for _, h := range header {
		out.WriteString(h)
		out.WriteByte('\n')
	}
	for _, s := range segs[skipIdx:] {
		for _, ln := range s.lines {
			out.WriteString(ln)
			out.WriteByte('\n')
		}
	}
	out.WriteString("#EXT-X-ENDLIST\n")

	tmp, err := os.CreateTemp("", "iutui-cast-seek-*.m3u8")
	if err != nil {
		return "", false
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(out.String()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", false
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", false
	}
	_ = os.Chmod(tmpPath, 0o600)
	return tmpPath, true
}

func (s *Server) startFFmpegSession(spec StreamSpec, initialReaders int) (*ffmpegStreamSession, error) {
	var tempPlaylists []string
	effectiveSpec := spec
	if effectiveSpec.StartSec > 0 && effectiveSpec.LocalPath == "" {
		slicedAny := false
		if effectiveSpec.VideoURL != "" {
			if p, ok := sliceLocalM3U8ForSeek(effectiveSpec.VideoURL, effectiveSpec.StartSec); ok {
				effectiveSpec.VideoURL = p
				tempPlaylists = append(tempPlaylists, p)
				slicedAny = true
			}
		}
		if effectiveSpec.AudioURL != "" {
			if p, ok := sliceLocalM3U8ForSeek(effectiveSpec.AudioURL, effectiveSpec.StartSec); ok {
				effectiveSpec.AudioURL = p
				tempPlaylists = append(tempPlaylists, p)
				slicedAny = true
			}
		}
		if slicedAny {
			effectiveSpec.StartSec = 0
		}
	}
	cleanupTemps := func() {
		for _, p := range tempPlaylists {
			_ = os.Remove(p)
		}
	}

	args, err := BuildFFmpegArgs(effectiveSpec)
	if err != nil {
		cleanupTemps()
		return nil, err
	}
	cmdCtx, cmdCancel := context.WithCancel(s.baseCtx)
	cmd := exec.CommandContext(cmdCtx, s.ffmpegBin, args...)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cmdCancel()
		cleanupTemps()
		return nil, errors.New("ffmpeg stdout pipe failed")
	}
	if err := cmd.Start(); err != nil {
		cmdCancel()
		cleanupTemps()
		return nil, errors.New("ffmpeg start failed")
	}

	sess := &ffmpegStreamSession{
		cancel:        cmdCancel,
		done:          make(chan struct{}),
		head:          make([]byte, 0, 256*1024),
		activeReaders: initialReaders,
		tailCh:        make(chan []byte, 64),
	}
	sess.cond = sync.NewCond(&sess.mu)
	sess.mu.Lock()
	sess.armIdleTimerLocked()
	sess.mu.Unlock()

	go func() {
		defer cleanupTemps()
		defer close(sess.done)
		defer cmdCancel()
		var totalRead int64
		inHead := true
		tailClosed := false
		closeTail := func() {
			if !tailClosed {
				tailClosed = true
				close(sess.tailCh)
			}
		}
		defer closeTail()

		for {
			buf := make([]byte, 64*1024)
			n, rerr := stdout.Read(buf)
			if n > 0 {
				totalRead += int64(n)
				data := buf[:n]
				if inHead {
					sess.mu.Lock()
					remCap := ffmpegHeadMaxBytes - len(sess.head)
					if remCap > 0 {
						take := min(len(data), remCap)
						sess.head = append(sess.head, data[:take]...)
						data = data[take:]
					}
					if len(sess.head) >= ffmpegHeadMaxBytes {
						sess.headDone = true
						inHead = false
					}
					sess.cond.Broadcast()
					sess.mu.Unlock()
				}
				if len(data) > 0 {
					tailCopy := append([]byte(nil), data...)
					select {
					case sess.tailCh <- tailCopy:
					case <-cmdCtx.Done():
						_ = cmd.Wait()
						return
					}
				}
			}
			if rerr != nil {
				sess.mu.Lock()
				if inHead {
					sess.headDone = true
					sess.eof = true
				}
				sess.cond.Broadcast()
				sess.mu.Unlock()
				break
			}
		}

		err := cmd.Wait()
		sess.mu.Lock()
		wasCanceled := sess.closed || cmdCtx.Err() != nil
		if totalRead == 0 || !sess.eof {
			sess.closed = true
			if sess.idleTimer != nil {
				sess.idleTimer.Stop()
				sess.idleTimer = nil
			}
		}
		sess.cond.Broadcast()
		sess.mu.Unlock()

		if err != nil && !wasCanceled && totalRead == 0 {
			slog.Warn("cast ffmpeg produced 0 bytes", "err", err, "stderr", strings.TrimSpace(stderrBuf.String()))
		}
	}()

	return sess, nil
}

func (s *Server) acquireFFmpegSession(token string, spec StreamSpec) (*ffmpegStreamSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.streams[token]
	if ok && entry != nil && entry.session != nil {
		if entry.session.tryAttachLocked() {
			return entry.session, nil
		}
	}
	sess, err := s.startFFmpegSession(spec, 1)
	if err != nil {
		return nil, err
	}
	if ok && entry != nil {
		entry.session = sess
	}
	return sess, nil
}

func (s *Server) serveFFmpeg(w http.ResponseWriter, r *http.Request, token string, entry registeredStream) {
	w.Header().Set("Content-Type", entry.decision.ContentType)
	w.Header().Set("transferMode.dlna.org", "Streaming")
	w.Header().Set("contentFeatures.dlna.org", dlnaFeaturesStreaming)
	w.Header().Set("Accept-Ranges", "none")

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if _, err := BuildFFmpegArgs(entry.spec); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sess, err := s.acquireFFmpegSession(token, entry.spec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	claimedTail := false
	defer func() {
		sess.releaseReader(claimedTail)
	}()

	stopWake := context.AfterFunc(r.Context(), func() {
		sess.mu.Lock()
		sess.cond.Broadcast()
		sess.mu.Unlock()
	})
	defer stopWake()

	w.WriteHeader(http.StatusOK)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}

	scratch := make([]byte, 64*1024)
	offset := 0
	for {
		sess.mu.Lock()
		for r.Context().Err() == nil && offset == len(sess.head) && !sess.headDone && !sess.closed {
			sess.cond.Wait()
		}
		if r.Context().Err() != nil {
			sess.mu.Unlock()
			return
		}
		if offset < len(sess.head) {
			n := copy(scratch, sess.head[offset:])
			sess.mu.Unlock()
			if _, werr := w.Write(scratch[:n]); werr != nil {
				return
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			offset += n
			continue
		}
		if sess.eof {
			sess.mu.Unlock()
			return
		}
		if sess.headDone && !sess.tailClaimed {
			sess.tailClaimed = true
			claimedTail = true
			sess.mu.Unlock()
			break
		}
		sess.mu.Unlock()
		return
	}

	for {
		select {
		case chunk, ok := <-sess.tailCh:
			if !ok {
				return
			}
			if _, werr := w.Write(chunk); werr != nil {
				return
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		case <-r.Context().Done():
			return
		}
	}
}

func isHLSURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.Contains(lower, ".m3u8") || strings.Contains(lower, "/hls_playlist/") || strings.Contains(lower, "manifest.googlevideo.com")
}

func isWebMOrOpusURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if strings.Contains(lower, "mime=audio%2fwebm") || strings.Contains(lower, "mime=audio/webm") ||
		strings.Contains(lower, "mime=video%2fwebm") || strings.Contains(lower, "mime=video/webm") {
		return true
	}
	if u, err := url.Parse(lower); err == nil {
		if m := u.Query().Get("mime"); strings.Contains(m, "webm") || strings.Contains(m, "opus") {
			return true
		}
		ext := filepath.Ext(u.Path)
		if ext == ".webm" || ext == ".opus" {
			return true
		}
	}
	return false
}

func directAudioMIME(raw string) (string, string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if u, err := url.Parse(lower); err == nil {
		m := u.Query().Get("mime")
		switch {
		case strings.Contains(m, "audio/mp4"), strings.Contains(m, "audio/m4a"):
			return "audio/mp4", ".m4a", true
		case strings.Contains(m, "audio/mpeg"), strings.Contains(m, "audio/mp3"):
			return "audio/mpeg", ".mp3", true
		}
		switch filepath.Ext(u.Path) {
		case ".mp3":
			return "audio/mpeg", ".mp3", true
		case ".m4a", ".aac":
			return "audio/mp4", ".m4a", true
		case ".flac":
			return "audio/x-flac", ".flac", true
		case ".wav":
			return "audio/x-wav", ".wav", true
		case ".ogg":
			return "audio/ogg", ".ogg", true
		}
	}
	return "", "", false
}

func mimeForExt(ext string, audioOnly bool) (string, string) {
	switch ext {
	case ".mp3":
		return "audio/mpeg", ".mp3"
	case ".m4a", ".aac":
		return "audio/mp4", ".m4a"
	case ".flac":
		return "audio/x-flac", ".flac"
	case ".wav":
		return "audio/x-wav", ".wav"
	case ".ogg":
		return "audio/ogg", ".ogg"
	case ".mkv":
		return "video/x-mkv", ".mkv"
	case ".webm":
		return "video/webm", ".webm"
	case ".mp4", ".m4v":
		if audioOnly {
			return "audio/mp4", ".m4a"
		}
		return "video/mp4", ".mp4"
	default:
		if audioOnly {
			return "audio/mpeg", ".mp3"
		}
		return "video/mp4", ".mp4"
	}
}

func randomToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}
