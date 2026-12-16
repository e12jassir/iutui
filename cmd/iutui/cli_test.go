package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/e12jassir/iutui/internal/config"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
	"github.com/e12jassir/iutui/internal/store"
)

func startMockMPVSocket(t *testing.T, handler func(cmd []any) any) string {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "iutui-cli-sock-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "mpv.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("unix socket listen unavailable on this OS: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req struct {
						Command   []any `json:"command"`
						RequestID int64 `json:"request_id"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						continue
					}
					data := handler(req.Command)
					resp, _ := json.Marshal(map[string]any{
						"request_id": req.RequestID,
						"data":       data,
						"error":      "success",
					})
					_, _ = c.Write(append(resp, '\n'))
				}
			}(conn)
		}
	}()
	return sockPath
}

func runRootCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(args)
	err := root.Execute()
	return buf.String(), err
}

func TestCLIStatusSeekPauseCommands(t *testing.T) {
	var mu sync.Mutex
	var recorded [][]any
	paused := false
	sockPath := startMockMPVSocket(t, func(cmd []any) any {
		mu.Lock()
		recorded = append(recorded, cmd)
		mu.Unlock()
		if len(cmd) >= 2 && cmd[0] == "get_property" {
			switch cmd[1] {
			case "media-title":
				return "Soda Stereo - Signos"
			case "time-pos":
				return 45.0
			case "duration":
				return 300.0
			case "pause":
				mu.Lock()
				p := paused
				mu.Unlock()
				return p
			case "volume":
				return 85.0
			case "playlist-count":
				return 2.0
			case "playlist-pos":
				return 0.0
			}
		}
		if len(cmd) >= 2 && cmd[0] == "cycle" && cmd[1] == "pause" {
			mu.Lock()
			paused = !paused
			mu.Unlock()
		}
		return nil
	})
	t.Setenv("YT_SOCK", sockPath)

	outJSON, err := runRootCLI(t, "status", "--json")
	if err != nil {
		t.Fatalf("status --json: %v", err)
	}
	if !strings.Contains(outJSON, `"title": "Soda Stereo - Signos"`) {
		t.Fatalf("unexpected status --json output: %s", outJSON)
	}

	outWaybar, err := runRootCLI(t, "status", "--waybar")
	if err != nil {
		t.Fatalf("status --waybar: %v", err)
	}
	if !strings.Contains(outWaybar, `"class":"playing"`) {
		t.Fatalf("unexpected status --waybar output: %s", outWaybar)
	}

	outPlain, err := runRootCLI(t, "status")
	if err != nil {
		t.Fatalf("status plain: %v", err)
	}
	if !strings.Contains(outPlain, "Soda Stereo - Signos") {
		t.Fatalf("unexpected plain status output: %s", outPlain)
	}

	if _, err := runRootCLI(t, "seek", "15"); err != nil {
		t.Fatalf("seek 15: %v", err)
	}
	if _, err := runRootCLI(t, "pause"); err != nil {
		t.Fatalf("pause: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	sawSeek, sawPause := false, false
	for _, c := range recorded {
		if len(c) >= 2 && c[0] == "seek" {
			sawSeek = true
		}
		if len(c) >= 2 && c[0] == "cycle" && c[1] == "pause" {
			sawPause = true
		}
	}
	if !sawSeek || !sawPause {
		t.Fatalf("expected seek and cycle pause commands, recorded=%+v", recorded)
	}
}

func TestCLISubscribeChannelsQueueAndPlaylistsCommands(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

	if out, err := runRootCLI(t, "subscribe", "UCtestChannel00000001"); err != nil || !strings.Contains(out, "UCtestChannel00000001") {
		t.Fatalf("subscribe failed: out=%q err=%v", out, err)
	}
	if out, err := runRootCLI(t, "channels"); err != nil || !strings.Contains(out, "UCtestChannel00000001") {
		t.Fatalf("channels failed: out=%q err=%v", out, err)
	}
	if out, err := runRootCLI(t, "queue"); err != nil || !strings.Contains(out, "(empty)") {
		t.Fatalf("queue failed: out=%q err=%v", out, err)
	}

	if out, err := runRootCLI(t, "playlists"); err != nil || !strings.Contains(out, "(empty)") {
		t.Fatalf("empty playlists failed: out=%q err=%v", out, err)
	}

	paths := platform.ResolvePaths()
	ps := store.NewPlaylistStore(paths.StateDir)
	pl, err := ps.Create("CLI Export")
	if err != nil {
		t.Fatalf("PlaylistStore.Create: %v", err)
	}
	_, _ = ps.ToggleVideo(pl.ID, model.Video{ID: "dQw4w9WgXcQ", Title: "Demo", Channel: "Ch"})

	if out, err := runRootCLI(t, "playlists"); err != nil || !strings.Contains(out, "CLI Export") {
		t.Fatalf("playlists list failed: out=%q err=%v", out, err)
	}

	dest := filepath.Join(tmp, "cli.m3u")
	if out, err := runRootCLI(t, "playlists", "export", "CLI Export", dest); err != nil || !strings.Contains(out, dest) {
		t.Fatalf("playlists export failed: out=%q err=%v", out, err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || !strings.Contains(string(raw), "https://www.youtube.com/watch?v=dQw4w9WgXcQ") {
		t.Fatalf("expected valid M3U file at %s, err=%v raw=%q", dest, err, string(raw))
	}
}

func TestResolveDownloadDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if got := resolveDownloadDir(config.Config{DownloadDir: "/custom/dl"}); got != "/custom/dl" {
		t.Fatalf("resolveDownloadDir(explicit) = %q, want /custom/dl", got)
	}
	wantDefault := filepath.Join(home, "Videos", "yt")
	if got := resolveDownloadDir(config.Config{}); got != wantDefault {
		t.Fatalf("resolveDownloadDir(empty) = %q, want %q", got, wantDefault)
	}
}

func TestBuildPlayLaunchOptsIncludesVideoID(t *testing.T) {
	cfg := config.Default()
	paths := platform.Paths{SocketPath: "/tmp/test.sock"}

	opts := buildPlayLaunchOpts(
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		false,
		"audio",
		cfg,
		paths,
		"",
		"https://stream.example/audio",
		"",
		"Demo",
	)
	if opts.VideoID != "dQw4w9WgXcQ" {
		t.Fatalf("VideoID = %q, want %q", opts.VideoID, "dQw4w9WgXcQ")
	}
}
