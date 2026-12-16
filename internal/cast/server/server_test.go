package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSelectRoute(t *testing.T) {
	tests := []struct {
		name     string
		spec     StreamSpec
		wantMode ServeMode
		wantMIME string
		wantExt  string
		wantErr  bool
	}{
		{
			name:     "local mp3 file",
			spec:     StreamSpec{LocalPath: "/music/song.mp3", AudioOnly: true},
			wantMode: ModeLocalFile,
			wantMIME: "audio/mpeg",
			wantExt:  ".mp3",
		},
		{
			name:     "local opus audio transcodes for Samsung DLNA compatibility",
			spec:     StreamSpec{LocalPath: "/music/song.opus", AudioOnly: true},
			wantMode: ModeFFmpeg,
			wantMIME: "audio/mpeg",
			wantExt:  ".mp3",
		},
		{
			name:     "direct progressive mp4 video proxies",
			spec:     StreamSpec{VideoURL: "https://cdn.example/video.mp4"},
			wantMode: ModeProxy,
			wantMIME: "video/mp4",
			wantExt:  ".mp4",
		},
		{
			name:     "split DASH video and audio uses ffmpeg remux",
			spec:     StreamSpec{VideoURL: "https://cdn.example/v.mp4", AudioURL: "https://cdn.example/a.m4a"},
			wantMode: ModeFFmpeg,
			wantMIME: "video/mpeg",
			wantExt:  ".ts",
		},
		{
			name:     "HLS m3u8 video uses ffmpeg remux",
			spec:     StreamSpec{VideoURL: "https://manifest.googlevideo.com/api/manifest/hls_playlist/index.m3u8"},
			wantMode: ModeFFmpeg,
			wantMIME: "video/mpeg",
			wantExt:  ".ts",
		},
		{
			name:     "audio-only m4a proxies directly",
			spec:     StreamSpec{AudioURL: "https://rr1.googlevideo.com/videoplayback?mime=audio%2Fmp4", AudioOnly: true},
			wantMode: ModeProxy,
			wantMIME: "audio/mp4",
			wantExt:  ".m4a",
		},
		{
			name:     "audio-only webm transcodes to mp3",
			spec:     StreamSpec{AudioURL: "https://rr1.googlevideo.com/videoplayback?mime=audio%2Fwebm", AudioOnly: true},
			wantMode: ModeFFmpeg,
			wantMIME: "audio/mpeg",
			wantExt:  ".mp3",
		},
		{
			name:    "empty spec returns error",
			spec:    StreamSpec{},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SelectRoute(tt.spec)
			if (err != nil) != tt.wantErr {
				t.Fatalf("SelectRoute() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got.Mode != tt.wantMode || got.ContentType != tt.wantMIME || got.Ext != tt.wantExt {
				t.Fatalf("SelectRoute() = %+v, want {Mode:%s ContentType:%s Ext:%s}", got, tt.wantMode, tt.wantMIME, tt.wantExt)
			}
		})
	}
}

func TestBuildFFmpegArgs(t *testing.T) {
	t.Run("split DASH video and audio with seek and UA", func(t *testing.T) {
		args, err := BuildFFmpegArgs(StreamSpec{
			VideoURL:  "https://example.com/v.mp4",
			AudioURL:  "https://example.com/a.m4a",
			UserAgent: "TestUA/1.0",
			StartSec:  42.5,
		})
		if err != nil {
			t.Fatalf("BuildFFmpegArgs() error = %v", err)
		}
		for _, want := range []string{"-user_agent", "TestUA/1.0", "-ss", "42.50", "-map", "0:v:0", "1:a:0", "-c:v", "copy", "-c:a", "aac", "-f", "mpegts", "pipe:1"} {
			if !slices.Contains(args, want) {
				t.Errorf("expected arg %q in %v", want, args)
			}
		}
	})

	t.Run("live HLS stream maps primary video and optional audio with live_start_index", func(t *testing.T) {
		args, err := BuildFFmpegArgs(StreamSpec{
			VideoURL:  "https://manifest.googlevideo.com/api/manifest/hls_playlist/live/index.m3u8",
			UserAgent: "VisionOS/1.0",
			IsLive:    true,
		})
		if err != nil {
			t.Fatalf("BuildFFmpegArgs() error = %v", err)
		}
		for _, want := range []string{"-live_start_index", "-1", "-user_agent", "VisionOS/1.0", "-map", "0:v:0", "0:a:0?", "-f", "mpegts", "pipe:1"} {
			if !slices.Contains(args, want) {
				t.Errorf("expected arg %q in %v", want, args)
			}
		}
	})

	t.Run("audio-only transcodes to mp3", func(t *testing.T) {
		args, err := BuildFFmpegArgs(StreamSpec{
			AudioURL:  "https://example.com/a.webm",
			AudioOnly: true,
		})
		if err != nil {
			t.Fatalf("BuildFFmpegArgs() error = %v", err)
		}
		for _, want := range []string{"-i", "https://example.com/a.webm", "-vn", "-c:a", "libmp3lame", "-f", "mp3", "pipe:1"} {
			if !slices.Contains(args, want) {
				t.Errorf("expected arg %q in %v", want, args)
			}
		}
	})
}

func TestServerLocalFileAndRange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "track.mp3")
	payload := []byte("0123456789abcdef")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := New("ffmpeg")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer srv.Close()

	streamURL, dec, err := srv.Register(StreamSpec{LocalPath: path, AudioOnly: true}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if dec.Mode != ModeLocalFile || !strings.HasSuffix(streamURL, ".mp3") {
		t.Fatalf("unexpected registration: url=%s dec=%+v", streamURL, dec)
	}

	req, _ := http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Range", "bytes=4-9")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET range error = %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", resp.StatusCode)
	}
	if got := resp.Header.Get("transferMode.dlna.org"); got != "Streaming" {
		t.Errorf("transferMode.dlna.org = %q, want Streaming", got)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "456789" {
		t.Fatalf("body = %q, want %q", string(body), "456789")
	}
}

func TestServerProxyForwardsRangeAndUserAgent(t *testing.T) {
	var gotUA, gotRange string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("proxied-chunk"))
	}))
	defer upstream.Close()

	srv, err := New("ffmpeg")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer srv.Close()

	streamURL, _, err := srv.Register(StreamSpec{
		VideoURL:  upstream.URL + "/video.mp4",
		UserAgent: "CustomAgent/2.0",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Range", "bytes=0-12")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET proxy error = %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if string(body) != "proxied-chunk" {
		t.Fatalf("body = %q, want proxied-chunk", string(body))
	}
	if gotUA != "CustomAgent/2.0" {
		t.Errorf("upstream UA = %q, want CustomAgent/2.0", gotUA)
	}
	if gotRange != "bytes=0-12" {
		t.Errorf("upstream Range = %q, want bytes=0-12", gotRange)
	}
}

func TestServerFFmpegHeadDoesNotSpawnProcess(t *testing.T) {
	srv, err := New("/nonexistent-ffmpeg-binary")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer srv.Close()

	streamURL, dec, err := srv.Register(StreamSpec{
		VideoURL: "https://manifest.googlevideo.com/hls_playlist/index.m3u8",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if dec.Mode != ModeFFmpeg {
		t.Fatalf("mode = %s, want ffmpeg", dec.Mode)
	}

	resp, err := http.Head(streamURL)
	if err != nil {
		t.Fatalf("HEAD error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mpeg" {
		t.Errorf("Content-Type = %q, want video/mpeg", ct)
	}
}
