package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
	"github.com/e12jassir/iutui/internal/player"
)

func TestLiveRuntimeCastManagerEndToEnd(t *testing.T) {
	if os.Getenv("IUTUI_LIVE_CAST_E2E") == "" {
		t.Skip("set IUTUI_LIVE_CAST_E2E=1 to run live Samsung DLNA E2E diagnostics")
	}
	paths := platform.ResolvePaths()
	eng := player.NewIPCClient(
		player.WithSocketPath(paths.SocketPath),
		player.WithCacheDir(paths.CacheDir, 64),
		player.WithInnerTubeResolver(true),
		player.WithLaunchDefaults(player.LaunchOpts{
			Mode:         "video",
			SocketPath:   paths.SocketPath,
			Quality:      720,
			Volume:       70,
			Speed:        1.0,
			YtdlpBin:     "yt-dlp",
			FastPlayback: true,
			Lang:         "es",
		}),
	)
	defer eng.Close()

	router := player.NewRouterEngine(eng)
	defer router.Close()
	mgr := newRuntimeCastManager(router, eng)
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	t0 := time.Now()
	stVid, okVid := eng.Resolver().WaitOrGetForMode(ctx, "jNQXAC9IVRw", false, 15*time.Second)
	t.Logf("[+%v] Resolved VIDEO ok=%v VideoURL=%q AudioURL=%q UA=%q", time.Since(t0).Round(time.Millisecond), okVid, stVid.VideoURL, stVid.AudioURL, player.StreamClientUserAgent(stVid.VideoURL))
	stAud, okAud := eng.Resolver().WaitOrGetForMode(ctx, "jNQXAC9IVRw", true, 15*time.Second)
	t.Logf("[+%v] Resolved AUDIO ok=%v VideoURL=%q AudioURL=%q UA=%q", time.Since(t0).Round(time.Millisecond), okAud, stAud.VideoURL, stAud.AudioURL, player.StreamClientUserAgent(stAud.AudioURL))

	devs, err := mgr.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover error: %v", err)
	}
	t.Logf("Discovered %d device(s): %+v", len(devs), devs)
	if len(devs) == 0 {
		t.Fatal("no devices discovered")
	}

	sample := model.Video{
		ID:       "jNQXAC9IVRw", // "Me at the zoo" (19s, public, clean)
		Title:    "Me at the zoo",
		Channel:  "jawed",
		Duration: "00:19",
	}

	t.Logf("Testing Connect + handoff in VIDEO mode to %s...", devs[0].Name)
	if err := mgr.Connect(ctx, devs[0], &sample, "video", 0); err != nil {
		t.Fatalf("Connect(video) FAILED with exact error: %v", err)
	}
	for i := 1; i <= 6; i++ {
		time.Sleep(1 * time.Second)
		t.Logf("[video +%ds] status=%+v", i, router.Status())
	}

	t.Logf("Testing Play in AUDIO mode...")
	if err := router.Play(ctx, sample, "audio"); err != nil {
		t.Fatalf("Play(audio) FAILED with exact error: %v", err)
	}
	for i := 1; i <= 5; i++ {
		time.Sleep(1 * time.Second)
		t.Logf("[audio +%ds] status=%+v", i, router.Status())
	}

	_ = mgr.Disconnect(ctx)
}
