package player

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

func TestIPCClient_PreEOFFadeNeverSlamsToMinus42BeforeTrackEnd(t *testing.T) {
	var (
		mu    sync.Mutex
		gains []float64
		srv   *testMPVServer
	)
	srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
		if len(cmd) >= 3 && fmt.Sprint(cmd[0]) == "set_property" && fmt.Sprint(cmd[1]) == "volume-gain" {
			if db, ok := toFloat64(cmd[2]); ok {
				mu.Lock()
				gains = append(gains, db)
				mu.Unlock()
			}
		}
		_ = srv.SendJSON(conn, map[string]any{"error": "success", "request_id": reqID})
	})

	client := NewIPCClient(
		WithSocketPath(srv.sockPath),
		WithFadeDuration(25*time.Millisecond),
	)
	defer client.Close()

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(time.Second):
		t.Fatal("server did not accept client connection")
	}

	for _, ev := range []map[string]any{
		{"event": "property-change", "name": "playlist-count", "data": float64(3)},
		{"event": "property-change", "name": "playlist-pos", "data": float64(0)},
		{"event": "property-change", "name": "media-title", "data": "Outgoing Track"},
		{"event": "property-change", "name": "duration", "data": 120.0},
		{"event": "property-change", "name": "pause", "data": false},
		{"event": "property-change", "name": "time-pos", "data": 100.0},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st := client.Status()
		if st.Duration == 120.0 && st.TimePos == 100.0 && st.PlaylistCount == 3 && !st.Paused {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Enter the final 2.0s window (rem = 1.8s), then emit subsequent outgoing time-pos ticks.
	for _, pos := range []float64{118.2, 118.5, 118.9, 119.4} {
		if err := srv.SendJSON(serverConn, map[string]any{
			"event": "property-change",
			"name":  "time-pos",
			"data":  pos,
		}); err != nil {
			t.Fatalf("send time-pos %v: %v", pos, err)
		}
		time.Sleep(45 * time.Millisecond)
	}

	mu.Lock()
	outgoingGains := slices.Clone(gains)
	mu.Unlock()

	if len(outgoingGains) == 0 {
		t.Fatal("expected pre-EOF end-of-track fade to emit volume-gain steps")
	}
	for i, db := range outgoingGains {
		if db <= fadeFloorDB+0.5 {
			t.Fatalf("pre-EOF tick %d slammed volume-gain to %.2f dB (fadeFloorDB=%.1f): %v", i, db, fadeFloorDB, outgoingGains)
		}
		if i > 0 && db > outgoingGains[i-1]+0.05 {
			t.Fatalf("pre-EOF volume-gain prematurely faded back up during outgoing track at step %d: %v", i, outgoingGains)
		}
	}

	// Now transition naturally via EOF to Track 2 and verify incoming track fades cleanly back up to 0.0 dB.
	postEOFIdx := len(outgoingGains)
	for _, ev := range []map[string]any{
		{"event": "end-file", "reason": "eof"},
		{"event": "property-change", "name": "playlist-pos", "data": float64(1)},
		{"event": "property-change", "name": "media-title", "data": "Incoming Track"},
		{"event": "file-loaded"},
		{"event": "playback-restart"},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}

	deadline = time.Now().Add(2 * time.Second)
	settledAtZero := false
	for time.Now().Before(deadline) {
		mu.Lock()
		cur := slices.Clone(gains)
		mu.Unlock()
		if len(cur) > postEOFIdx && math.Abs(cur[len(cur)-1]-0.0) < 0.05 {
			settledAtZero = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !settledAtZero {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("expected incoming track after EOF to fade back up to 0.0 dB, got gains=%v", gains)
	}
}

func TestIPCClient_ReactiveMultiTrackSponsorBlock(t *testing.T) {
	var (
		sbMu        sync.Mutex
		sbRequested []string
	)
	sbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vid := r.URL.Query().Get("videoID")
		sbMu.Lock()
		sbRequested = append(sbRequested, vid)
		sbMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch vid {
		case "track1_1234":
			_, _ = w.Write([]byte(`[{"segment":[10.0,30.0],"category":"sponsor","UUID":"sb-track-1"}]`))
		case "track3_5678":
			_, _ = w.Write([]byte(`[{"segment":[20.0,45.0],"category":"sponsor","UUID":"sb-track-3"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sbSrv.Close()

	var (
		seekMu sync.Mutex
		seeks  []float64
		srv    *testMPVServer
	)
	srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
		if len(cmd) >= 3 && fmt.Sprint(cmd[0]) == "seek" && fmt.Sprint(cmd[2]) == "absolute" {
			if pos, ok := toFloat64(cmd[1]); ok {
				seekMu.Lock()
				seeks = append(seeks, pos)
				seekMu.Unlock()
			}
		}
		_ = srv.SendJSON(conn, map[string]any{"error": "success", "request_id": reqID})
	})

	sbClient := NewSponsorBlockClient()
	sbClient.BaseURL = sbSrv.URL

	client := NewIPCClient(
		WithSocketPath(srv.sockPath),
		WithFadeDuration(0),
		WithSponsorBlockClient(sbClient),
		WithLaunchDefaults(LaunchOpts{
			SocketPath: srv.sockPath,
			Mode:       "audio",
			AudioOnly:  true,
		}),
	)
	defer client.Close()
	client.SetAutoplay(false)

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(time.Second):
		t.Fatal("server did not accept connection")
	}

	if err := client.Play(context.Background(), model.Video{ID: "track1_1234", Title: "Track 1"}, "audio"); err != nil {
		t.Fatalf("Play Track 1: %v", err)
	}

	// Wait for Track 1 segments to load.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.sbMu.Lock()
		ready := client.sbFetched && len(client.sbSegments) == 1
		client.sbMu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Simulate manual skip (end-file reason="stop") to Track 2 (which has NO SponsorBlock segments).
	for _, ev := range []map[string]any{
		{"event": "end-file", "reason": "stop"},
		{"event": "property-change", "name": "playlist-pos", "data": float64(1)},
		{"event": "property-change", "name": "path", "data": "https://www.youtube.com/watch?v=track2_none"},
		{"event": "property-change", "name": "pause", "data": false},
		{"event": "property-change", "name": "time-pos", "data": 15.0},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}
	time.Sleep(80 * time.Millisecond)

	seekMu.Lock()
	gotSeeksAfterStop := slices.Clone(seeks)
	seekMu.Unlock()
	if len(gotSeeksAfterStop) != 0 {
		t.Fatalf("Track 1 SponsorBlock segment leaked onto Track 2 after end-file reason=stop: seeks=%v", gotSeeksAfterStop)
	}

	// Simulate queue/Mix advance to Track 3 via pre-resolved CDN URL mapped to track3_5678.
	cdnTrack3 := "https://rr2---sn-test.googlevideo.com/videoplayback?id=o-track3&itag=251"
	client.registerResolvedURL(cdnTrack3, "track3_5678")
	for _, ev := range []map[string]any{
		{"event": "end-file", "reason": "eof"},
		{"event": "property-change", "name": "playlist-pos", "data": float64(2)},
		{"event": "property-change", "name": "path", "data": cdnTrack3},
		{"event": "property-change", "name": "pause", "data": false},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}

	// Wait for Track 3 SponsorBlock segments to fetch reactively.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.sbMu.Lock()
		ready := client.sbVideoID == "track3_5678" && client.sbFetched && len(client.sbSegments) == 1
		client.sbMu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := srv.SendJSON(serverConn, map[string]any{
		"event": "property-change",
		"name":  "time-pos",
		"data":  22.0,
	}); err != nil {
		t.Fatalf("send time-pos 22.0: %v", err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		seekMu.Lock()
		n := len(seeks)
		seekMu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	seekMu.Lock()
	finalSeeks := slices.Clone(seeks)
	seekMu.Unlock()
	if !slices.Equal(finalSeeks, []float64{45.0}) {
		t.Fatalf("expected reactive SponsorBlock skip to 45.0 on Track 3, got %v", finalSeeks)
	}

	sbMu.Lock()
	reqs := slices.Clone(sbRequested)
	sbMu.Unlock()
	if !slices.Contains(reqs, "track3_5678") {
		t.Fatalf("expected SponsorBlock to fetch track3_5678 on track advance, requested=%v", reqs)
	}
}

func TestIPCClient_ConcurrentEnqueueMixAppendAndRemoveSerialization(t *testing.T) {
	var (
		plMu     sync.Mutex
		playlist = []string{
			"https://www.youtube.com/watch?v=seed0000000",
			"https://www.youtube.com/watch?v=radioInit01",
		}
		firstAppendPlaySeen = make(chan struct{})
		allowPlaylistCount  = make(chan struct{})
		onceAppendPlay      sync.Once
		onceCount           sync.Once
		srv                 *testMPVServer
	)

	srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
		if len(cmd) > 0 {
			switch fmt.Sprint(cmd[0]) {
			case "loadfile":
				if len(cmd) >= 3 {
					mode := fmt.Sprint(cmd[2])
					if mode == "append" || mode == "append-play" {
						plMu.Lock()
						playlist = append(playlist, fmt.Sprint(cmd[1]))
						plMu.Unlock()
					}
					if mode == "append-play" {
						_ = srv.SendJSON(conn, map[string]any{"data": nil, "error": "success", "request_id": reqID})
						onceAppendPlay.Do(func() { close(firstAppendPlaySeen) })
						return
					}
					if mode == "append" {
						_ = srv.SendJSON(conn, map[string]any{"data": nil, "error": "success", "request_id": reqID})
						onceCount.Do(func() { close(allowPlaylistCount) })
						return
					}
				}
			case "get_property":
				if len(cmd) >= 2 && fmt.Sprint(cmd[1]) == "playlist-count" {
					go func(rid int64) {
						select {
						case <-allowPlaylistCount:
						case <-time.After(30 * time.Millisecond):
						}
						plMu.Lock()
						cnt := len(playlist)
						plMu.Unlock()
						_ = srv.SendJSON(conn, map[string]any{"data": float64(cnt), "error": "success", "request_id": rid})
					}(reqID)
					return
				}
			case "playlist-move":
				if len(cmd) >= 3 {
					fromF, ok1 := toFloat64(cmd[1])
					toF, ok2 := toFloat64(cmd[2])
					if ok1 && ok2 {
						from, to := int(fromF), int(toF)
						plMu.Lock()
						if from >= 0 && from < len(playlist) && to >= 0 && to <= len(playlist) && from != to {
							item := playlist[from]
							playlist = append(playlist[:from], playlist[from+1:]...)
							if to > from {
								to--
							}
							if to >= len(playlist) {
								playlist = append(playlist, item)
							} else {
								playlist = append(playlist[:to], append([]string{item}, playlist[to:]...)...)
							}
						}
						plMu.Unlock()
					}
				}
			case "playlist-remove":
				if len(cmd) >= 2 {
					if idxF, ok := toFloat64(cmd[1]); ok {
						idx := int(idxF)
						plMu.Lock()
						if idx >= 0 && idx < len(playlist) {
							playlist = append(playlist[:idx], playlist[idx+1:]...)
						}
						plMu.Unlock()
					}
				}
			}
		}
		_ = srv.SendJSON(conn, map[string]any{"data": nil, "error": "success", "request_id": reqID})
	})

	client := NewIPCClient(WithSocketPath(srv.sockPath), WithCommandTimeout(2*time.Second))
	defer client.Close()

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(time.Second):
		t.Fatal("server did not accept connection")
	}

	ch := client.Subscribe(context.Background())
	_ = srv.SendJSON(serverConn, map[string]any{"event": "property-change", "name": "playlist-count", "data": float64(2)})
	_ = srv.SendJSON(serverConn, map[string]any{"event": "property-change", "name": "playlist-pos", "data": float64(0)})
	deadline := time.After(time.Second)
	for {
		st := client.Status()
		if st.PlaylistCount == 2 && st.PlaylistPos == 0 {
			break
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatal("timed out waiting for initial playlist status")
		}
	}

	var wg sync.WaitGroup
	wg.Add(1)
	client.wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-firstAppendPlaySeen:
		case <-time.After(100 * time.Millisecond):
		}
		client.appendMixTracks(
			context.Background(),
			client.playSeq.Load(),
			"https://www.youtube.com/watch?v=seed0000000&list=RDseed0000000",
			"seed0000000",
			[]string{"radioMix001", "radioMix002", "radioMix003", "radioMix004"},
			true,
		)
	}()

	if err := client.Enqueue(context.Background(), model.Video{ID: "userQueue01", Title: "User First"}); err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	if err := client.Enqueue(context.Background(), model.Video{ID: "userQueue02", Title: "User Second"}); err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	wg.Wait()

	plMu.Lock()
	gotPlaylist := slices.Clone(playlist)
	plMu.Unlock()

	if len(gotPlaylist) < 3 ||
		gotPlaylist[0] != "https://www.youtube.com/watch?v=seed0000000" ||
		gotPlaylist[1] != "https://www.youtube.com/watch?v=userQueue01" ||
		gotPlaylist[2] != "https://www.youtube.com/watch?v=userQueue02" {
		t.Fatalf("expected user-enqueued tracks at slots [1, 2] ahead of radio tracks, got playlist=%v", gotPlaylist)
	}

	// Remove the last radio slot safely via serialized RemovePlaylistIndex.
	if err := client.RemovePlaylistIndex(context.Background(), len(gotPlaylist)-1); err != nil {
		t.Fatalf("RemovePlaylistIndex: %v", err)
	}
}

func TestIPCClient_QueueAdvanceUpdatesLastVideoWithoutM3U8Clobber(t *testing.T) {
	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "bin")
	argsLog := filepath.Join(tmpDir, "mpv-launches.log")
	sockPath := tempSocketPath(t, "adv.sock")

	_ = writeStubBin(t, binDir, "mpv", fmt.Sprintf(`
printf -- '---LAUNCH---\n' >> %q
printf '%%s\n' "$@" >> %q
sleep 5
`, argsLog, argsLog))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client := NewIPCClient(
		WithSocketPath(sockPath),
		WithFadeDuration(0),
		WithLaunchDefaults(LaunchOpts{
			SocketPath: sockPath,
			Mode:       "audio",
			AudioOnly:  true,
		}),
	)
	defer client.Close()
	client.SetAutoplay(false)

	// 1. Launch initial managed mpv on Track 1.
	if err := client.Play(context.Background(), model.Video{ID: "track1_1234", Title: "Song 1"}, "audio"); err != nil {
		t.Fatalf("Play Track 1: %v", err)
	}

	// Start IPC socket server representing the running managed mpv process.
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv := &testMPVServer{
		sockPath: sockPath,
		listener: ln,
		accepts:  make(chan net.Conn, 4),
	}
	t.Cleanup(func() { srv.Close() })
	go srv.acceptLoop()
	client.signalWake()

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not connect to managed socket")
	}

	// 2. Simulate mpv advancing to Track #5 in Mix/Queue, followed by an unmapped transient .m3u8 path.
	client.cacheRadioTracks([]RadioTrack{{ID: "track5_5678", Title: "Canción Animal", Artist: "Soda Stereo"}})
	for _, ev := range []map[string]any{
		{"event": "property-change", "name": "playlist-pos", "data": float64(4)},
		{"event": "property-change", "name": "path", "data": "https://www.youtube.com/watch?v=track5_5678"},
		{"event": "property-change", "name": "time-pos", "data": 84.5},
		{"event": "property-change", "name": "path", "data": "/tmp/unmapped-transient-manifest.m3u8"},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if client.Status().TimePos == 84.5 && client.Status().VideoID == "track5_5678" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Close mock listener before ToggleVideoMode relaunches managed mpv (which removes sockPath).
	srv.Close()

	// 3. Toggle video mode -> must relaunch Track #5 (track5_5678) at 84.5s, NOT Track #1 and NOT the transient .m3u8.
	videoOn, err := client.ToggleVideoMode(context.Background())
	if err != nil || !videoOn {
		t.Fatalf("ToggleVideoMode = (%v, %v), want (true, nil)", videoOn, err)
	}

	deadline = time.Now().Add(2 * time.Second)
	var raw []byte
	for time.Now().Before(deadline) {
		raw, _ = os.ReadFile(argsLog)
		if strings.Count(string(raw), "---LAUNCH---") >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	launches := strings.Split(strings.TrimPrefix(string(raw), "---LAUNCH---\n"), "---LAUNCH---\n")
	if len(launches) < 2 {
		t.Fatalf("expected 2 mpv launches, got %d:\n%s", len(launches), string(raw))
	}
	secondLaunch := launches[1]
	if !strings.Contains(secondLaunch, "https://www.youtube.com/watch?v=track5_5678") {
		t.Fatalf("expected relaunch to load Track #5 watch URL, got:\n%s", secondLaunch)
	}
	if !strings.Contains(secondLaunch, "--start=84.5") {
		t.Fatalf("expected relaunch to preserve Track #5 timestamp --start=84.5, got:\n%s", secondLaunch)
	}
	if strings.Contains(secondLaunch, "track1_1234") || strings.Contains(secondLaunch, "unmapped-transient-manifest.m3u8") {
		t.Fatalf("relaunch leaked stale Track #1 or transient .m3u8:\n%s", secondLaunch)
	}
}

func TestIPCClient_CleanupOrphanSocketQuitsOrphanAndSparesOwnSession(t *testing.T) {
	t.Run("NewIPCClient(WithSocketPath) + CleanupOrphanSocket quits and unlinks pre-existing orphan socket", func(t *testing.T) {
		var quitCount atomic.Int32
		var srv *testMPVServer
		srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
			if len(cmd) >= 1 && fmt.Sprint(cmd[0]) == "quit" {
				quitCount.Add(1)
			}
			_ = srv.SendJSON(conn, map[string]any{"error": "success", "request_id": reqID})
		})

		c := NewIPCClient(WithSocketPath(srv.sockPath))
		defer c.Close()

		c.CleanupOrphanSocket()

		if quitCount.Load() == 0 {
			t.Fatal("expected CleanupOrphanSocket() to send 'quit' to pre-existing orphan mpv socket")
		}
		if _, err := os.Stat(srv.sockPath); !os.IsNotExist(err) {
			t.Fatalf("expected orphan socket %q to be removed, stat err=%v", srv.sockPath, err)
		}
	})

	t.Run("CleanupOrphanSocket is a safe no-op after client launches its own WarmUp mpv", func(t *testing.T) {
		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		sockPath := tempSocketPath(t, "own.sock")

		_ = writeStubBin(t, binDir, "mpv", "sleep 5\n")
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		c := NewIPCClient(
			WithSocketPath(sockPath),
			WithLaunchDefaults(LaunchOpts{
				SocketPath: sockPath,
				Mode:       "audio",
				AudioOnly:  true,
			}),
		)
		defer c.Close()

		c.WarmUp()
		if !c.hasManagedProc() {
			t.Fatal("expected WarmUp to start managed mpv process")
		}
		// Simulate managed mpv creating its IPC socket file.
		if err := os.WriteFile(sockPath, []byte(""), 0o600); err != nil {
			t.Fatalf("touch own socket: %v", err)
		}

		c.CleanupOrphanSocket()

		if !c.hasManagedProc() {
			t.Fatal("expected CleanupOrphanSocket not to kill client's own managed mpv")
		}
		if _, err := os.Stat(sockPath); err != nil {
			t.Fatalf("expected CleanupOrphanSocket not to delete client's own socket file: %v", err)
		}
	})
}

func TestIPCClient_CookiePrivacyClearAndFetchPlaylistDoubleDash(t *testing.T) {
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	ambientDir := filepath.Join(cacheHome, "iutui")
	_ = os.MkdirAll(ambientDir, 0o700)
	ambientJar := filepath.Join(ambientDir, "cookies.txt")
	_ = os.WriteFile(ambientJar, []byte("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tambient_secret\n"), 0o600)

	argsFile := filepath.Join(t.TempDir(), "playlist-ytdlp.args")
	ytdlpBin := writeFakeYTDLP(t, fmt.Sprintf(`
printf '%%s\n' "$@" > %q
printf '{"id":"plTrack0001"}\n'
`, argsFile))

	rc := NewRadioClient()
	client := NewIPCClient(
		WithSocketPath(tempSocketPath(t, "privacy.sock")),
		WithRadioClient(rc),
		WithLaunchDefaults(LaunchOpts{
			Mode:          "audio",
			AudioOnly:     true,
			CookieJarPath: "",
			YtdlpBin:      ytdlpBin,
		}),
	)
	defer client.Close()

	if got := rc.getCookiesPath(); got != "" {
		t.Fatalf("expected empty LaunchOpts.CookieJarPath to clear ambient RadioClient cookiesPath, got %q", got)
	}

	client.SetCookieJar(ambientJar)
	if got := rc.getCookiesPath(); got != ambientJar {
		t.Fatalf("SetCookieJar(ambientJar) -> RadioClient cookiesPath = %q, want %q", got, ambientJar)
	}

	client.SetCookieJar("")
	if got := rc.getCookiesPath(); got != "" {
		t.Fatalf("SetCookieJar(\"\") -> RadioClient cookiesPath = %q, want empty", got)
	}

	targetURL := "https://www.youtube.com/playlist?list=PLdoubleDash1"
	ids := client.fetchPlaylistIDs(context.Background(), targetURL, 10)
	if !slices.Equal(ids, []string{"plTrack0001"}) {
		t.Fatalf("fetchPlaylistIDs = %v, want [plTrack0001]", ids)
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read yt-dlp args: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	if len(lines) < 2 || lines[len(lines)-2] != "--" || lines[len(lines)-1] != targetURL {
		t.Fatalf("expected '--' immediately before targetURL in fetchPlaylistIDs args, got %v", lines)
	}
}

func TestIPCClient_GaplessLookaheadAudioPreCache(t *testing.T) {
	tmpDir := t.TempDir()
	failBin := writeFakeYTDLP(t, "exit 1\n")
	opusPayload := strings.Repeat("OggS-lookahead-opus-frame-", 128)

	var resolveCalls atomic.Int32
	var downloadCalls atomic.Int32
	var httpSrv *httptest.Server
	httpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio/next.webm":
			downloadCalls.Add(1)
			w.Header().Set("Content-Type", "audio/webm")
			_, _ = w.Write([]byte(opusPayload))
		default:
			resolveCalls.Add(1)
			_, _ = fmt.Fprintf(w, `{
				"playabilityStatus": {"status": "OK"},
				"streamingData": {
					"adaptiveFormats": [
						{"url": %q, "mimeType": "audio/webm; codecs=\"opus\"", "bitrate": 160000}
					]
				}
			}`, httpSrv.URL+"/audio/next.webm?c=ANDROID_VR")
		}
	}))
	defer httpSrv.Close()

	var srv *testMPVServer
	srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
		if len(cmd) >= 2 && fmt.Sprint(cmd[0]) == "get_property" && fmt.Sprint(cmd[1]) == "playlist" {
			_ = srv.SendJSON(conn, map[string]any{
				"data": []map[string]any{
					{"filename": "https://www.youtube.com/watch?v=curVid00001", "title": "Current Song", "current": true},
					{"filename": "https://www.youtube.com/watch?v=nextVid0001", "title": "Next Song", "current": false},
				},
				"error":      "success",
				"request_id": reqID,
			})
			return
		}
		_ = srv.SendJSON(conn, map[string]any{"error": "success", "request_id": reqID})
	})

	client := NewIPCClient(
		WithSocketPath(srv.sockPath),
		WithFadeDuration(0),
		WithCacheDir(tmpDir, 50),
		WithLaunchDefaults(LaunchOpts{
			SocketPath:   srv.sockPath,
			Mode:         "audio",
			AudioOnly:    true,
			FastPlayback: true,
			YtdlpBin:     failBin,
		}),
	)
	defer client.Close()
	client.resolver.SetInnerTubeEndpoint(httpSrv.URL)

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(time.Second):
		t.Fatal("server did not accept client connection")
	}

	// Emit initial single-track playback state (playlist-pos=0, playlist-count=1) before
	// next track is queued into mpvPlaylist, then test rem=30s (>20s) does NOT trigger lookahead.
	for _, ev := range []map[string]any{
		{"event": "property-change", "name": "playlist-count", "data": float64(1)},
		{"event": "property-change", "name": "playlist-pos", "data": float64(0)},
		{"event": "property-change", "name": "path", "data": "https://www.youtube.com/watch?v=curVid00001"},
		{"event": "property-change", "name": "duration", "data": 120.0},
		{"event": "property-change", "name": "pause", "data": false},
	} {
		if err := srv.SendJSON(serverConn, ev); err != nil {
			t.Fatalf("send %v: %v", ev, err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st := client.Status()
		if st.Duration == 120.0 && st.PlaylistPos == 0 && st.VideoID == "curVid00001" && !st.Paused {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Populate cached mpvPlaylist via Playlist() (now containing nextVid0001 at playlistPos+1).
	items, err := client.Playlist(context.Background())
	if err != nil || len(items) != 2 {
		t.Fatalf("Playlist() = (%v, %v), want 2 items", items, err)
	}

	// Emit time-pos with > 20s remaining (rem = 30s) -> must NOT trigger lookahead.
	if err := srv.SendJSON(serverConn, map[string]any{
		"event": "property-change",
		"name":  "time-pos",
		"data":  90.0,
	}); err != nil {
		t.Fatalf("send time-pos 90.0: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if resolveCalls.Load() != 0 || downloadCalls.Load() != 0 {
		t.Fatalf("lookahead triggered prematurely at rem=30s (resolve=%d, download=%d)", resolveCalls.Load(), downloadCalls.Load())
	}

	// Cross the <= 20s remaining threshold across multiple ticks -> must trigger exactly once and cache on disk.
	for _, pos := range []float64{101.0, 104.0, 108.0, 112.0} {
		if err := srv.SendJSON(serverConn, map[string]any{
			"event": "property-change",
			"name":  "time-pos",
			"data":  pos,
		}); err != nil {
			t.Fatalf("send time-pos %v: %v", pos, err)
		}
		time.Sleep(15 * time.Millisecond)
	}

	deadline = time.Now().Add(3 * time.Second)
	cached := false
	for time.Now().Before(deadline) {
		if p, ok := client.audioCache.Lookup("nextVid0001"); ok && p != "" {
			cached = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !cached {
		t.Fatalf("expected nextVid0001 to be pre-cached on disk once rem <= 20s (resolve=%d, download=%d)", resolveCalls.Load(), downloadCalls.Load())
	}
	if resolveCalls.Load() != 1 {
		t.Fatalf("expected lookahead to resolve nextVid0001 exactly once, got %d", resolveCalls.Load())
	}
	if downloadCalls.Load() != 1 {
		t.Fatalf("expected lookahead to download nextVid0001 exactly once, got %d", downloadCalls.Load())
	}
}

func TestIPCClient_DJQueuePrimitives(t *testing.T) {
	type mpvEntry struct {
		filename string
		title    string
	}
	var (
		mu       sync.Mutex
		playlist = []mpvEntry{
			{filename: "https://www.youtube.com/watch?v=trackA00001", title: "Track A"},
			{filename: "https://www.youtube.com/watch?v=trackB00002", title: "Track B"},
			{filename: "https://www.youtube.com/watch?v=trackC00003", title: "Track C"},
			{filename: "https://www.youtube.com/watch?v=trackD00004", title: "Track D"},
		}
		moveArgs [][2]int
		srv      *testMPVServer
	)

	srv = startTestMPVServer(t, func(conn net.Conn, cmd []any, reqID int64) {
		if len(cmd) > 0 {
			switch fmt.Sprint(cmd[0]) {
			case "get_property":
				if len(cmd) >= 2 {
					switch fmt.Sprint(cmd[1]) {
					case "playlist":
						mu.Lock()
						out := make([]map[string]any, len(playlist))
						for i, e := range playlist {
							out[i] = map[string]any{"filename": e.filename, "title": e.title, "current": i == 0}
						}
						mu.Unlock()
						_ = srv.SendJSON(conn, map[string]any{"data": out, "error": "success", "request_id": reqID})
						return
					case "playlist-count":
						mu.Lock()
						cnt := len(playlist)
						mu.Unlock()
						_ = srv.SendJSON(conn, map[string]any{"data": float64(cnt), "error": "success", "request_id": reqID})
						return
					}
				}
			case "loadfile":
				if len(cmd) >= 3 {
					fn := fmt.Sprint(cmd[1])
					title := fn
					if len(cmd) >= 5 {
						if opts, ok := cmd[4].(map[string]any); ok {
							if ft, ok := opts["force-media-title"].(string); ok && ft != "" {
								title = ft
							}
						}
					}
					mu.Lock()
					playlist = append(playlist, mpvEntry{filename: fn, title: title})
					mu.Unlock()
				}
			case "playlist-move":
				if len(cmd) >= 3 {
					fromF, ok1 := toFloat64(cmd[1])
					toF, ok2 := toFloat64(cmd[2])
					if ok1 && ok2 {
						from, to := int(fromF), int(toF)
						mu.Lock()
						moveArgs = append(moveArgs, [2]int{from, to})
						if from >= 0 && from < len(playlist) && to >= 0 && to <= len(playlist) && from != to {
							item := playlist[from]
							playlist = append(playlist[:from], playlist[from+1:]...)
							if to > from {
								to--
							}
							if to >= len(playlist) {
								playlist = append(playlist, item)
							} else {
								playlist = append(playlist[:to], append([]mpvEntry{item}, playlist[to:]...)...)
							}
						}
						mu.Unlock()
					}
				}
			}
		}
		_ = srv.SendJSON(conn, map[string]any{"data": nil, "error": "success", "request_id": reqID})
	})

	client := NewIPCClient(WithSocketPath(srv.sockPath), WithCommandTimeout(2*time.Second))
	defer client.Close()

	var serverConn net.Conn
	select {
	case serverConn = <-srv.accepts:
	case <-time.After(time.Second):
		t.Fatal("server did not accept connection")
	}

	_ = srv.SendJSON(serverConn, map[string]any{"event": "property-change", "name": "playlist-count", "data": float64(4)})
	_ = srv.SendJSON(serverConn, map[string]any{"event": "property-change", "name": "playlist-pos", "data": float64(0)})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if st := client.Status(); st.PlaylistCount == 4 && st.PlaylistPos == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Prime cached mpvPlaylist.
	if _, err := client.Playlist(context.Background()); err != nil {
		t.Fatalf("Playlist(): %v", err)
	}

	// 1. Move DOWN: index 1 (Track B) -> index 2 (after Track C). mpv must receive playlist-move(1, 3).
	if err := client.MovePlaylistIndex(context.Background(), 1, 2); err != nil {
		t.Fatalf("MovePlaylistIndex(1, 2): %v", err)
	}
	mu.Lock()
	if len(moveArgs) != 1 || moveArgs[0] != [2]int{1, 3} {
		t.Fatalf("move-down mpv args = %v, want [[1 3]]", moveArgs)
	}
	gotOrder := []string{playlist[0].title, playlist[1].title, playlist[2].title, playlist[3].title}
	mu.Unlock()
	if !slices.Equal(gotOrder, []string{"Track A", "Track C", "Track B", "Track D"}) {
		t.Fatalf("after move-down playlist = %v, want [Track A Track C Track B Track D]", gotOrder)
	}
	client.playlistMu.Lock()
	cachedDown := []string{client.mpvPlaylist[0].Title, client.mpvPlaylist[1].Title, client.mpvPlaylist[2].Title, client.mpvPlaylist[3].Title}
	client.playlistMu.Unlock()
	if !slices.Equal(cachedDown, []string{"Track A", "Track C", "Track B", "Track D"}) {
		t.Fatalf("cached mpvPlaylist after move-down = %v", cachedDown)
	}

	// 2. Move UP: index 3 (Track D) -> index 1. mpv must receive playlist-move(3, 1).
	if err := client.MovePlaylistIndex(context.Background(), 3, 1); err != nil {
		t.Fatalf("MovePlaylistIndex(3, 1): %v", err)
	}
	mu.Lock()
	if len(moveArgs) != 2 || moveArgs[1] != [2]int{3, 1} {
		t.Fatalf("move-up mpv args = %v, want second [3 1]", moveArgs)
	}
	gotOrder = []string{playlist[0].title, playlist[1].title, playlist[2].title, playlist[3].title}
	mu.Unlock()
	if !slices.Equal(gotOrder, []string{"Track A", "Track D", "Track C", "Track B"}) {
		t.Fatalf("after move-up playlist = %v, want [Track A Track D Track C Track B]", gotOrder)
	}

	// 3. EnqueueNext: inserts immediately after current track (index 1).
	if err := client.EnqueueNext(context.Background(), model.Video{ID: "trackNext05", Title: "Track Next"}); err != nil {
		t.Fatalf("EnqueueNext: %v", err)
	}
	mu.Lock()
	gotAfterNext := make([]string, len(playlist))
	for i, e := range playlist {
		gotAfterNext[i] = e.title
	}
	mu.Unlock()
	if !slices.Equal(gotAfterNext, []string{"Track A", "Track Next", "Track D", "Track C", "Track B"}) {
		t.Fatalf("after EnqueueNext playlist = %v, want [Track A Track Next Track D Track C Track B]", gotAfterNext)
	}

	// 4. ShufflePlaylist: keeps current track (Track A at index 0) untouched and preserves all upcoming tracks.
	if err := client.ShufflePlaylist(context.Background()); err != nil {
		t.Fatalf("ShufflePlaylist: %v", err)
	}
	mu.Lock()
	gotShuffled := make([]string, len(playlist))
	for i, e := range playlist {
		gotShuffled[i] = e.title
	}
	mu.Unlock()
	if len(gotShuffled) != 5 || gotShuffled[0] != "Track A" {
		t.Fatalf("ShufflePlaylist altered current track at index 0: %v", gotShuffled)
	}
	upcoming := slices.Clone(gotShuffled[1:])
	slices.Sort(upcoming)
	wantUpcoming := []string{"Track B", "Track C", "Track D", "Track Next"}
	if !slices.Equal(upcoming, wantUpcoming) {
		t.Fatalf("ShufflePlaylist lost/duplicated upcoming tracks: got %v, want %v", upcoming, wantUpcoming)
	}
}

func TestFakeEngine_DJQueuePrimitives(t *testing.T) {
	f := NewFakeEngine()
	defer f.Close()
	f.SetPlaylist([]PlaylistItem{
		{Index: 0, Title: "A", Filename: "https://www.youtube.com/watch?v=trackA00001", Current: true},
		{Index: 1, Title: "B", Filename: "https://www.youtube.com/watch?v=trackB00002"},
		{Index: 2, Title: "C", Filename: "https://www.youtube.com/watch?v=trackC00003"},
		{Index: 3, Title: "D", Filename: "https://www.youtube.com/watch?v=trackD00004"},
	})

	if err := f.MovePlaylistIndex(context.Background(), 1, 2); err != nil {
		t.Fatalf("MovePlaylistIndex(1, 2): %v", err)
	}
	pl, _ := f.Playlist(context.Background())
	if got := []string{pl[0].Title, pl[1].Title, pl[2].Title, pl[3].Title}; !slices.Equal(got, []string{"A", "C", "B", "D"}) {
		t.Fatalf("FakeEngine move-down = %v, want [A C B D]", got)
	}

	if err := f.MovePlaylistIndex(context.Background(), 3, 1); err != nil {
		t.Fatalf("MovePlaylistIndex(3, 1): %v", err)
	}
	pl, _ = f.Playlist(context.Background())
	if got := []string{pl[0].Title, pl[1].Title, pl[2].Title, pl[3].Title}; !slices.Equal(got, []string{"A", "D", "C", "B"}) {
		t.Fatalf("FakeEngine move-up = %v, want [A D C B]", got)
	}

	if err := f.EnqueueNext(context.Background(), model.Video{ID: "trackNext05", Title: "Next"}); err != nil {
		t.Fatalf("EnqueueNext: %v", err)
	}
	pl, _ = f.Playlist(context.Background())
	if got := []string{pl[0].Title, pl[1].Title, pl[2].Title, pl[3].Title, pl[4].Title}; !slices.Equal(got, []string{"A", "Next", "D", "C", "B"}) {
		t.Fatalf("FakeEngine EnqueueNext = %v, want [A Next D C B]", got)
	}

	if err := f.ShufflePlaylist(context.Background()); err != nil {
		t.Fatalf("ShufflePlaylist: %v", err)
	}
	pl, _ = f.Playlist(context.Background())
	if len(pl) != 5 || pl[0].Title != "A" || !pl[0].Current {
		t.Fatalf("FakeEngine ShufflePlaylist altered current track: %+v", pl)
	}
}
