package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/catalog"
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

func TestCLICompletionCommand(t *testing.T) {
	tests := []struct {
		name        string
		shell       string
		wantContain string
		wantErr     bool
	}{
		{name: "bash", shell: "bash", wantContain: "iutui"},
		{name: "zsh", shell: "zsh", wantContain: "#compdef iutui"},
		{name: "fish", shell: "fish", wantContain: "complete -c iutui"},
		{name: "powershell", shell: "powershell", wantContain: "Register-ArgumentCompleter"},
		{name: "unsupported shell", shell: "tcsh", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRootCLI(t, "completion", tc.shell)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for shell %q, got nil", tc.shell)
				}
				return
			}
			if err != nil {
				t.Fatalf("completion %s error: %v", tc.shell, err)
			}
			if !strings.Contains(out, tc.wantContain) {
				t.Fatalf("completion %s output missing %q (len=%d)", tc.shell, tc.wantContain, len(out))
			}
		})
	}
}

func TestCLIBackupExportImportRoundTrip(t *testing.T) {
	srcTmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(srcTmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(srcTmp, "cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(srcTmp, "state"))

	ctx := context.Background()
	srcPaths := platform.ResolvePaths()
	srcStore := store.NewTSVStore(srcPaths.StateDir)
	if err := srcStore.RecordHistory(ctx, model.Video{ID: "histVid0001", Title: "History One", Channel: "Chan A"}); err != nil {
		t.Fatalf("RecordHistory: %v", err)
	}
	if _, err := srcStore.ToggleLiked(ctx, model.Video{ID: "likeVid0001", Title: "Liked One", Channel: "Chan B"}); err != nil {
		t.Fatalf("ToggleLiked: %v", err)
	}
	if _, err := srcStore.ToggleSaved(ctx, model.Video{ID: "saveVid0001", Title: "Saved One", Channel: "Chan C"}); err != nil {
		t.Fatalf("ToggleSaved: %v", err)
	}
	if _, err := srcStore.ToggleSubscription(ctx, "UCbackupChan0000000001"); err != nil {
		t.Fatalf("ToggleSubscription: %v", err)
	}

	srcPlaylists := store.NewPlaylistStore(srcPaths.StateDir)
	pl, err := srcPlaylists.Create("Favorites")
	if err != nil {
		t.Fatalf("PlaylistStore.Create: %v", err)
	}
	if _, err := srcPlaylists.ToggleVideo(pl.ID, model.Video{ID: "plVid000001", Title: "Track One", Channel: "Artist"}); err != nil {
		t.Fatalf("PlaylistStore.ToggleVideo: %v", err)
	}

	// Export to stdout
	stdoutJSON, err := runRootCLI(t, "backup", "export")
	if err != nil {
		t.Fatalf("backup export stdout: %v", err)
	}
	var stdoutPayload struct {
		Version       int                  `json:"version"`
		History       []model.Video        `json:"history"`
		Liked         []model.Video        `json:"liked"`
		WatchLater    []model.Video        `json:"watch_later"`
		Subscriptions []string             `json:"subscriptions"`
		Playlists     []store.UserPlaylist `json:"playlists"`
	}
	if err := json.Unmarshal([]byte(stdoutJSON), &stdoutPayload); err != nil {
		t.Fatalf("unmarshal stdout backup: %v\nraw: %s", err, stdoutJSON)
	}
	if stdoutPayload.Version != 1 || len(stdoutPayload.History) != 1 || len(stdoutPayload.Liked) != 1 || len(stdoutPayload.WatchLater) != 1 || len(stdoutPayload.Subscriptions) != 1 || len(stdoutPayload.Playlists) != 1 {
		t.Fatalf("unexpected stdout backup payload: %+v", stdoutPayload)
	}

	// Export to file
	backupFile := filepath.Join(srcTmp, "backup.json")
	if out, err := runRootCLI(t, "backup", "export", backupFile); err != nil || !strings.Contains(out, backupFile) {
		t.Fatalf("backup export file failed: out=%q err=%v", out, err)
	}

	// Switch to a fresh destination state with one pre-existing item to verify non-destructive merge.
	dstTmp := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dstTmp, "state"))
	dstPaths := platform.ResolvePaths()
	dstStore := store.NewTSVStore(dstPaths.StateDir)
	if _, err := dstStore.ToggleSubscription(ctx, "UCexistingChan00000000"); err != nil {
		t.Fatalf("seed dst subscription: %v", err)
	}

	// First import merges everything.
	outImport, err := runRootCLI(t, "backup", "import", backupFile)
	if err != nil {
		t.Fatalf("backup import: %v (out=%q)", err, outImport)
	}
	if !strings.Contains(outImport, "imported:") {
		t.Fatalf("expected summary in backup import output, got %q", outImport)
	}

	// Second import must be idempotent (deduplicated).
	if _, err := runRootCLI(t, "backup", "import", backupFile); err != nil {
		t.Fatalf("second backup import: %v", err)
	}

	gotHist, _ := dstStore.History(ctx)
	gotLiked, _ := dstStore.Liked(ctx)
	gotSaved, _ := dstStore.Saved(ctx)
	gotSubs, _ := dstStore.Subscriptions(ctx)
	gotPls, _ := store.NewPlaylistStore(dstPaths.StateDir).List()

	if len(gotHist) != 1 || gotHist[0].ID != "histVid0001" {
		t.Errorf("history = %+v, want [histVid0001]", gotHist)
	}
	if len(gotLiked) != 1 || gotLiked[0].ID != "likeVid0001" {
		t.Errorf("liked = %+v, want [likeVid0001]", gotLiked)
	}
	if len(gotSaved) != 1 || gotSaved[0].ID != "saveVid0001" {
		t.Errorf("watch_later = %+v, want [saveVid0001]", gotSaved)
	}
	if len(gotSubs) != 2 {
		t.Errorf("subscriptions = %+v, want 2 merged entries", gotSubs)
	}
	if len(gotPls) != 1 || gotPls[0].Name != "Favorites" || len(gotPls[0].Videos) != 1 || gotPls[0].Videos[0].ID != "plVid000001" {
		t.Errorf("playlists = %+v, want 1 playlist Favorites with plVid000001", gotPls)
	}
}

type cliRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cliRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCLIFeedCommand(t *testing.T) {
	t.Run("empty subscriptions returns empty json array", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
		t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
		t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

		out, err := runRootCLI(t, "feed", "--json")
		if err != nil {
			t.Fatalf("feed --json empty subs: %v", err)
		}
		var videos []model.Video
		if err := json.Unmarshal([]byte(out), &videos); err != nil {
			t.Fatalf("expected valid json array, got %q: %v", out, err)
		}
		if len(videos) != 0 {
			t.Fatalf("expected 0 videos, got %+v", videos)
		}
	})

	t.Run("mocked subscriptions respect since, limit, json and tsv", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
		t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
		t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

		const chanID = "UCfeedCliTest000000001"
		paths := platform.ResolvePaths()
		st := store.NewTSVStore(paths.StateDir)
		if _, err := st.ToggleSubscription(context.Background(), chanID); err != nil {
			t.Fatalf("ToggleSubscription: %v", err)
		}

		now := time.Now().UTC()
		feedXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">
  <title>CLI Feed Channel</title>
  <entry>
    <yt:videoId>recentVid01</yt:videoId>
    <title>Newest Clip</title>
    <author><name>CLI Feed Channel</name></author>
    <published>%s</published>
  </entry>
  <entry>
    <yt:videoId>recentVid02</yt:videoId>
    <title>Earlier Today</title>
    <author><name>CLI Feed Channel</name></author>
    <published>%s</published>
  </entry>
  <entry>
    <yt:videoId>oldVid00003</yt:videoId>
    <title>Last Week</title>
    <author><name>CLI Feed Channel</name></author>
    <published>%s</published>
  </entry>
</feed>`,
			now.Add(-1*time.Hour).Format(time.RFC3339),
			now.Add(-3*time.Hour).Format(time.RFC3339),
			now.Add(-72*time.Hour).Format(time.RFC3339),
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(feedXML))
		}))
		defer srv.Close()

		targetURL, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatalf("url.Parse: %v", err)
		}
		base := srv.Client().Transport
		if base == nil {
			base = http.DefaultTransport
		}
		origFactory := newFeedRSSFetcher
		newFeedRSSFetcher = func(cacheDir string) *catalog.RSSFetcher {
			f := catalog.NewRSSFetcher()
			f.CacheDir = cacheDir
			f.Client = &http.Client{
				Timeout: 5 * time.Second,
				Transport: cliRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					cloned := req.Clone(req.Context())
					cloned.URL.Scheme = targetURL.Scheme
					cloned.URL.Host = targetURL.Host
					return base.RoundTrip(cloned)
				}),
			}
			return f
		}
		t.Cleanup(func() { newFeedRSSFetcher = origFactory })

		outJSON, err := runRootCLI(t, "feed", "--since", "24h", "--limit", "1", "--json")
		if err != nil {
			t.Fatalf("feed --since 24h --limit 1 --json: %v", err)
		}
		var videos []model.Video
		if err := json.Unmarshal([]byte(outJSON), &videos); err != nil {
			t.Fatalf("unmarshal feed json: %v\nraw: %s", err, outJSON)
		}
		if len(videos) != 1 || videos[0].ID != "recentVid01" {
			t.Fatalf("got %+v, want [recentVid01]", videos)
		}

		outTSV, err := runRootCLI(t, "feed", "--since", "24h", "--limit", "10")
		if err != nil {
			t.Fatalf("feed TSV: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(outTSV), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 recent TSV lines, got %d: %q", len(lines), outTSV)
		}
		if lines[0] != "recentVid01\tCLI Feed Channel\tNewest Clip" {
			t.Errorf("line[0] = %q, want %q", lines[0], "recentVid01\tCLI Feed Channel\tNewest Clip")
		}
	})
}
