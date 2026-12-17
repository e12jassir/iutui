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

type registeredStream struct {
	spec     StreamSpec
	decision RouteDecision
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

	mu       sync.RWMutex
	streams  map[string]registeredStream
	artworks map[string]string
	order    []string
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
		streams:    make(map[string]registeredStream),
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
	s.mu.Lock()
	s.streams[token] = registeredStream{spec: spec, decision: decision}
	s.order = append(s.order, token)
	const maxRegistered = 16
	for len(s.order) > maxRegistered {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.streams, oldest)
	}
	s.mu.Unlock()

	streamURL = fmt.Sprintf("http://%s:%d/stream/%s", lanIP, s.Port(), token)
	return streamURL, decision, nil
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
	analyzeDur := "600000"
	probeSize := "524288"
	if spec.AudioOnly || strings.EqualFold(filepath.Ext(strings.TrimSpace(spec.LocalPath)), ".opus") {
		// 128 kbps audio is ~16 KB/s: a 1 MB probesize would download 12 sequential HLS
		// segments (~62s of audio) before emitting byte 1. 64 KB probes a single segment.
		analyzeDur = "200000"
		probeSize = "65536"
	}
	args := []string{
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
		"-analyzeduration", analyzeDur,
		"-probesize", probeSize,
	}

	addInput := func(target string) {
		isHTTP := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
		isHLS := isHLSURL(target)
		if isHLS {
			// Required so ffmpeg can read cached local .m3u8 playlists pointing to https:// segments.
			args = append(args, "-protocol_whitelist", "file,http,https,tcp,tls,crypto,data")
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
		if spec.StartSec > 0 {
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
		addInput(src)
		args = append(args, "-vn", "-c:a", "libmp3lame", "-b:a", "192k", "-avoid_negative_ts", "make_zero", "-f", "mp3", "pipe:1")
		return args, nil
	}

	videoSrc := strings.TrimSpace(spec.LocalPath)
	if videoSrc == "" {
		videoSrc = strings.TrimSpace(spec.VideoURL)
	}
	if videoSrc == "" {
		return nil, errors.New("no video input for ffmpeg")
	}
	addInput(videoSrc)

	audioSrc := strings.TrimSpace(spec.AudioURL)
	if audioSrc != "" && spec.LocalPath == "" {
		addInput(audioSrc)
		args = append(args, "-map", "0:v:0", "-map", "1:a:0")
	} else {
		// Explicitly map primary video + optional audio so HLS live playlists do not
		// copy incompatible timed_id3/data streams into MPEG-TS.
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
	}

	// Always encode audio to clean ADTS-framed AAC for MPEG-TS; raw copied AAC/Opus
	// from YouTube fMP4/HLS triggers "unsupported format" on Samsung Tizen DLNA.
	args = append(args, "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-max_muxing_queue_size", "1024", "-avoid_negative_ts", "make_zero", "-mpegts_flags", "+resend_headers", "-f", "mpegts", "pipe:1")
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
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	switch entry.decision.Mode {
	case ModeLocalFile:
		s.serveLocalFile(w, r, entry)
	case ModeProxy:
		s.serveProxy(w, r, entry)
	case ModeFFmpeg:
		s.serveFFmpeg(w, r, entry)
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

func (s *Server) serveFFmpeg(w http.ResponseWriter, r *http.Request, entry registeredStream) {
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

	args, err := BuildFFmpegArgs(entry.spec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cmdCtx, cmdCancel := context.WithCancel(r.Context())
	defer cmdCancel()

	cmd := exec.CommandContext(cmdCtx, s.ffmpegBin, args...)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "ffmpeg stdout pipe failed", http.StatusInternalServerError)
		return
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, "ffmpeg start failed", http.StatusBadGateway)
		return
	}

	w.WriteHeader(http.StatusOK)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}

	// Read-ahead ring buffer (~4 MB across 64 chunks of 64 KB) decouples YouTube HLS
	// segment fetches from the Samsung TV's consumption so segment boundaries never stall playback.
	chunks := make(chan []byte, 64)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(chunks)
		for {
			buf := make([]byte, 64*1024)
			n, rerr := stdout.Read(buf)
			if n > 0 {
				select {
				case chunks <- buf[:n]:
				case <-cmdCtx.Done():
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	var written int64
	for chunk := range chunks {
		wn, werr := w.Write(chunk)
		written += int64(wn)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		if werr != nil {
			break
		}
	}
	cmdCancel()
	<-readerDone
	if err := cmd.Wait(); err != nil && r.Context().Err() == nil && written == 0 {
		slog.Warn("cast ffmpeg produced 0 bytes", "err", err, "stderr", strings.TrimSpace(stderrBuf.String()))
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
