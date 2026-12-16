//go:build linux

package platform

import (
	"bufio"
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestNotifySyncTag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		title string
		body  string
		want  string
	}{
		{name: "track playback", title: "Now Playing", body: "Pink Floyd - Time", want: "iutui-track"},
		{name: "english download title", title: "Download complete", body: "Echoes.opus", want: "iutui-download"},
		{name: "spanish descarga title", title: "Descarga completada", body: "Signos.mp4", want: "iutui-download"},
		{name: "download in body", title: "iutui", body: "Finished downloading track", want: "iutui-download"},
		{name: "descarga in body", title: "iutui", body: "Error en descarga de audio", want: "iutui-download"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := notifySyncTag(tc.title, tc.body); got != tc.want {
				t.Fatalf("notifySyncTag(%q, %q) = %q, want %q", tc.title, tc.body, got, tc.want)
			}
		})
	}
}

func TestMPRISSetPositionPrefersSeekAbsolute(t *testing.T) {
	t.Parallel()

	var absCalls []float64
	var relCalls []time.Duration

	b := &MPRISBridge{
		active:   true,
		hasProps: true,
		lastProps: MPRISProps{
			Position: 10_000_000,
			Metadata: map[string]any{
				"mpris:trackid": "/org/mpris/MediaPlayer2/Track/abc",
				"mpris:length":  int64(120_000_000),
			},
		},
		cb: MPRISCallbacks{
			SeekAbsolute: func(posSec float64) { absCalls = append(absCalls, posSec) },
			OnSeek:       func(d time.Duration) { relCalls = append(relCalls, d) },
		},
	}

	p := &mprisPlayer{bridge: b}
	if err := p.SetPosition(dbus.ObjectPath("/org/mpris/MediaPlayer2/Track/abc"), 42_500_000); err != nil {
		t.Fatalf("SetPosition returned error: %v", err)
	}
	if len(absCalls) != 1 || math.Abs(absCalls[0]-42.5) > 1e-6 {
		t.Fatalf("SeekAbsolute calls = %v, want [42.5]", absCalls)
	}
	if len(relCalls) != 0 {
		t.Fatalf("OnSeek should not be called when SeekAbsolute is wired, got %v", relCalls)
	}
}

func TestMPRISFullSpecLiveSession(t *testing.T) {
	dbusDaemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed")
	}
	dbusSend, err := exec.LookPath("dbus-send")
	if err != nil {
		t.Skip("dbus-send not installed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sockPath := filepath.Join(t.TempDir(), "bus.sock")
	daemonCmd := exec.CommandContext(ctx,
		dbusDaemon,
		"--session",
		"--nofork",
		"--nopidfile",
		"--address=unix:path="+sockPath,
		"--print-address",
	)
	stdout, err := daemonCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := daemonCmd.Start(); err != nil {
		t.Fatalf("start dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		if daemonCmd.Process != nil {
			_ = daemonCmd.Process.Kill()
		}
		_ = daemonCmd.Wait()
	})

	addrCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			addrCh <- strings.TrimSpace(scanner.Text())
		}
	}()

	var busAddr string
	select {
	case busAddr = <-addrCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for dbus-daemon address")
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", busAddr)

	var (
		mu       sync.Mutex
		absSeeks []float64
		loops    []bool
		volumes  []float64
	)
	bridge := NewMPRISBridge(MPRISCallbacks{
		SeekAbsolute: func(posSec float64) {
			mu.Lock()
			absSeeks = append(absSeeks, posSec)
			mu.Unlock()
		},
		SetLoop: func(loop bool) {
			mu.Lock()
			loops = append(loops, loop)
			mu.Unlock()
		},
		SetVolume: func(vol float64) {
			mu.Lock()
			volumes = append(volumes, vol)
			mu.Unlock()
		},
	})
	defer func() { _ = bridge.Close() }()
	if !bridge.Active() {
		t.Fatal("bridge.Active() = false on live dbus-daemon")
	}

	bridge.UpdateStatus(MPRISStatus{
		IsRunning: true,
		Title:     "Time",
		Duration:  200,
		Position:  10,
		Volume:    75,
		Rate:      1.0,
		Loop:      true,
		TrackID:   "trk1",
	})

	callBus := func(args ...string) (string, error) {
		fullArgs := append([]string{"--session", "--print-reply", "--dest=org.mpris.MediaPlayer2.iutui", "/org/mpris/MediaPlayer2"}, args...)
		out, err := exec.CommandContext(ctx, dbusSend, fullArgs...).CombinedOutput()
		return string(out), err
	}

	loopOut, err := callBus("org.freedesktop.DBus.Properties.Get", "string:org.mpris.MediaPlayer2.Player", "string:LoopStatus")
	if err != nil || !strings.Contains(loopOut, `"Track"`) {
		t.Fatalf("LoopStatus get = (%q, %v), want Track", loopOut, err)
	}

	if out, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:LoopStatus", "variant:string:None"); err != nil {
		t.Fatalf("LoopStatus set None failed: %v\n%s", err, out)
	}
	if out, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:LoopStatus", "variant:string:Track"); err != nil {
		t.Fatalf("LoopStatus set Track failed: %v\n%s", err, out)
	}
	if _, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:LoopStatus", "variant:string:Playlist"); err == nil {
		t.Fatal("expected unsupported LoopStatus=Playlist to return D-Bus error")
	}

	if out, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:Volume", "variant:double:0.85"); err != nil {
		t.Fatalf("Volume set 0.85 failed: %v\n%s", err, out)
	}
	if out, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:Volume", "variant:double:2.5"); err != nil {
		t.Fatalf("Volume set 2.5 failed: %v\n%s", err, out)
	}
	if out, err := callBus("org.freedesktop.DBus.Properties.Set", "string:org.mpris.MediaPlayer2.Player", "string:Volume", "variant:double:-0.25"); err != nil {
		t.Fatalf("Volume set -0.25 failed: %v\n%s", err, out)
	}

	if out, err := callBus("org.mpris.MediaPlayer2.Player.SetPosition", "objpath:/org/mpris/MediaPlayer2/Track/trk1", "int64:65000000"); err != nil {
		t.Fatalf("SetPosition failed: %v\n%s", err, out)
	}

	mu.Lock()
	gotAbs := append([]float64(nil), absSeeks...)
	gotLoops := append([]bool(nil), loops...)
	gotVols := append([]float64(nil), volumes...)
	mu.Unlock()

	if !reflect.DeepEqual(gotAbs, []float64{65.0}) {
		t.Fatalf("SeekAbsolute = %v, want [65.0]", gotAbs)
	}
	if !reflect.DeepEqual(gotLoops, []bool{false, true}) {
		t.Fatalf("SetLoop = %v, want [false true]", gotLoops)
	}
	if !reflect.DeepEqual(gotVols, []float64{0.85, 1.5, 0.0}) {
		t.Fatalf("SetVolume = %v, want [0.85 1.5 0.0]", gotVols)
	}
}
