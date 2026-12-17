package cast

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	castserver "github.com/e12jassir/iutui/internal/cast/server"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

type fakeDevice struct {
	mu       sync.Mutex
	info     DeviceInfo
	loaded   []MediaItem
	next     []MediaItem
	paused   bool
	stopped  bool
	vol      int
	seekPos  time.Duration
	position PlaybackPosition
}

func (f *fakeDevice) SetNext(_ context.Context, item MediaItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = append(f.next, item)
	return nil
}

func (f *fakeDevice) Info() DeviceInfo { return f.info }
func (f *fakeDevice) Load(_ context.Context, item MediaItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loaded = append(f.loaded, item)
	f.paused = false
	f.stopped = false
	f.position.State = StatePlaying
	return nil
}
func (f *fakeDevice) Play(_ context.Context) error {
	f.mu.Lock()
	f.paused = false
	f.position.State = StatePlaying
	f.mu.Unlock()
	return nil
}
func (f *fakeDevice) Pause(_ context.Context) error {
	f.mu.Lock()
	f.paused = true
	f.position.State = StatePaused
	f.mu.Unlock()
	return nil
}
func (f *fakeDevice) Stop(_ context.Context) error {
	f.mu.Lock()
	f.stopped = true
	f.position.State = StateStopped
	f.mu.Unlock()
	return nil
}
func (f *fakeDevice) Seek(_ context.Context, pos time.Duration) error {
	f.mu.Lock()
	f.seekPos = pos
	f.position.Position = pos
	f.mu.Unlock()
	return nil
}
func (f *fakeDevice) SetVolume(_ context.Context, p int) error {
	f.mu.Lock()
	f.vol = p
	f.position.Volume = p
	f.mu.Unlock()
	return nil
}
func (f *fakeDevice) GetVolume(_ context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vol, nil
}
func (f *fakeDevice) Position(_ context.Context) (PlaybackPosition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.position, nil
}
func (f *fakeDevice) Close() error { return nil }

type fakeResolver struct {
	stream player.ResolvedStream
}

func (r fakeResolver) WaitOrGetForMode(_ context.Context, _ string, _ bool, _ time.Duration) (player.ResolvedStream, bool) {
	return r.stream, true
}

func TestCastEnginePlayAudioAndToggleVideo(t *testing.T) {
	srv, err := castserver.New("ffmpeg")
	if err != nil {
		t.Fatalf("server.New() error = %v", err)
	}
	defer srv.Close()

	dev := &fakeDevice{
		info: DeviceInfo{ID: "tv-1", Name: "Samsung AU9000", Host: "127.0.0.1", Protocol: ProtocolDLNA},
		vol:  30,
	}
	res := fakeResolver{
		stream: player.ResolvedStream{
			VideoURL: "https://cdn.example/video.mp4",
			AudioURL: "https://cdn.example/audio.m4a?mime=audio%2Fmp4",
		},
	}

	eng := NewEngine(dev, srv, res)
	defer eng.Close()

	ctx := context.Background()
	v := model.Video{ID: "abc12345678", Title: "Time", Channel: "Pink Floyd", Duration: "06:53"}
	if err := eng.Play(ctx, v, "audio"); err != nil {
		t.Fatalf("Play audio error = %v", err)
	}

	dev.mu.Lock()
	if len(dev.loaded) != 1 || !dev.loaded[0].AudioOnly || !strings.HasSuffix(dev.loaded[0].URL, ".m4a") {
		t.Fatalf("unexpected first loaded item: %+v", dev.loaded)
	}
	dev.mu.Unlock()

	// Toggle pause & volume
	if err := eng.TogglePause(ctx); err != nil {
		t.Fatalf("TogglePause error = %v", err)
	}
	if !eng.Status().Paused {
		t.Errorf("expected Paused=true")
	}
	if err := eng.SetVolume(ctx, 65); err != nil {
		t.Fatalf("SetVolume error = %v", err)
	}
	if eng.Status().Volume != 65 {
		t.Errorf("Volume = %v, want 65", eng.Status().Volume)
	}

	// Toggle from audio to video mode live (returns videoOn == true)
	videoOn, err := eng.ToggleVideoMode(ctx)
	if err != nil {
		t.Fatalf("ToggleVideoMode error = %v", err)
	}
	if !videoOn {
		t.Errorf("expected videoOn=true after toggle from audio")
	}
	dev.mu.Lock()
	if len(dev.loaded) != 2 || dev.loaded[1].AudioOnly {
		t.Fatalf("expected second loaded item in video mode: %+v", dev.loaded)
	}
	dev.mu.Unlock()
}

func TestCastEngineSeekOffsetAndRemoteNextAdvance(t *testing.T) {
	srv, err := castserver.New("ffmpeg")
	if err != nil {
		t.Fatalf("server.New() error = %v", err)
	}
	defer srv.Close()

	dev := &fakeDevice{
		info: DeviceInfo{ID: "tv-1", Name: "Samsung AU9000", Host: "127.0.0.1", Protocol: ProtocolDLNA},
		vol:  40,
	}
	res := fakeResolver{
		stream: player.ResolvedStream{
			VideoURL: "https://cdn.example/video.m3u8",
			AudioURL: "https://cdn.example/audio.m3u8",
		},
	}

	eng := NewEngine(dev, srv, res)
	defer eng.Close()

	ctx := context.Background()
	v1 := model.Video{ID: "vid11111111", Title: "Track One", Duration: "05:00"}
	v2 := model.Video{ID: "vid22222222", Title: "Track Two", Duration: "04:00"}

	if err := eng.PlayFrom(ctx, v1, "video", 90); err != nil {
		t.Fatalf("PlayFrom error = %v", err)
	}
	if err := eng.Enqueue(ctx, v2); err != nil {
		t.Fatalf("Enqueue error = %v", err)
	}

	// Simulate TV reporting RelTime=00:00:05 after seeking to 90s on an ffmpeg stream
	dev.mu.Lock()
	dev.position = PlaybackPosition{State: StatePlaying, Position: 5 * time.Second, Duration: 5 * time.Minute}
	dev.mu.Unlock()
	eng.pollOnce(ctx)
	if got := eng.Status().TimePos; got != 95 {
		t.Fatalf("TimePos with seekOffset = %v, want 95", got)
	}

	// Wait briefly for background SetNext preload
	deadline := time.Now().Add(1 * time.Second)
	var nextURL string
	for time.Now().Before(deadline) {
		dev.mu.Lock()
		if len(dev.next) > 0 {
			nextURL = dev.next[len(dev.next)-1].URL
		}
		dev.mu.Unlock()
		if nextURL != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if nextURL == "" {
		t.Fatal("expected SetNext to preload Track Two")
	}

	// Simulate physical TV remote Next (>>|): TV switches CurrentURI to nextURL
	dev.mu.Lock()
	dev.position = PlaybackPosition{State: StatePlaying, Position: 2 * time.Second, CurrentURI: nextURL}
	dev.mu.Unlock()
	eng.pollOnce(ctx)
	if got := eng.Status().Title; got != "Track Two" {
		t.Fatalf("expected title Track Two after TV remote Next, got %q", got)
	}
	if got := eng.Status().TimePos; got != 2 {
		t.Fatalf("expected seekOffset reset on Track Two (TimePos=2), got %v", got)
	}
}
