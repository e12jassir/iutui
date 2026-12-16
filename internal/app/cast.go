package app

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/cast"
	"github.com/e12jassir/iutui/internal/model"
)

const castDiscoverTimeout = 3 * time.Second

// CastManager discovers LAN cast targets and switches playback routing between
// local mpv and remote DLNA/Cast devices.
type CastManager interface {
	Discover(ctx context.Context) ([]cast.DeviceInfo, error)
	Connect(ctx context.Context, dev cast.DeviceInfo, handoff *model.Video, mode string, startPos float64) error
	Disconnect(ctx context.Context) error
	ActiveDevice() *cast.DeviceInfo
}

// CastDevicesMsg arrives when LAN cast discovery finishes.
type CastDevicesMsg struct {
	Devices []cast.DeviceInfo
	Err     error
}

// CastConnectedMsg arrives after switching to a remote device or back to local mpv.
type CastConnectedMsg struct {
	Device *cast.DeviceInfo
	Err    error
}

// OpenCastModal opens the cast device picker modal and starts a fresh LAN scan.
func (s *State) OpenCastModal() (*State, tea.Cmd) {
	s.OpenExclusiveModal(ModalCast)
	s.CastErr = ""
	if s.Deps.Cast == nil {
		s.CastLoading = false
		s.CastErr = "Cast manager not available"
		return s, nil
	}
	s.CastActive = s.Deps.Cast.ActiveDevice()
	s.CastLoading = true
	return s, tea.Batch(s.discoverCastCmd(), s.ensureAnimTick())
}

func (s *State) discoverCastCmd() tea.Cmd {
	mgr := s.Deps.Cast
	if mgr == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), castDiscoverTimeout)
		defer cancel()
		devs, err := mgr.Discover(ctx)
		return CastDevicesMsg{Devices: devs, Err: err}
	}
}

func (s *State) handleCastModalKey(key string) (*State, tea.Cmd) {
	total := 1 + len(s.CastDevices) // row 0 = Local (mpv)
	switch key {
	case "esc", "q", "D":
		s.ShowCastModal = false
		return s, nil
	case "r", "R":
		if s.Deps.Cast == nil {
			return s, nil
		}
		s.CastLoading = true
		s.CastErr = ""
		return s, tea.Batch(s.discoverCastCmd(), s.ensureAnimTick())
	case "j", "down":
		if s.CastIdx < total-1 {
			s.CastIdx++
		}
		return s, nil
	case "k", "up":
		if s.CastIdx > 0 {
			s.CastIdx--
		}
		return s, nil
	case "enter", " ":
		return s.selectCastDevice(s.CastIdx)
	}
	return s, nil
}

func (s *State) selectCastDevice(idx int) (*State, tea.Cmd) {
	s.ShowCastModal = false
	mgr := s.Deps.Cast
	if mgr == nil {
		return s, nil
	}
	if idx <= 0 {
		return s, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := mgr.Disconnect(ctx)
			return CastConnectedMsg{Device: nil, Err: err}
		}
	}
	devIdx := idx - 1
	if devIdx < 0 || devIdx >= len(s.CastDevices) {
		return s, nil
	}
	dev := s.CastDevices[devIdx]

	var handoff *model.Video
	var startPos float64
	if s.PlayerStatus.IsRunning && s.CurrentPlaying.ID != "" {
		cp := s.CurrentPlaying
		handoff = &cp
		startPos = s.PlayerStatus.TimePos
	}
	mode := "video"
	if s.AudioOnly {
		mode = "audio"
	}

	return s, tea.Batch(
		s.toastCmd(fmt.Sprintf("Connecting to %s…", dev.Name)),
		func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := mgr.Connect(ctx, dev, handoff, mode, startPos)
			if err != nil {
				return CastConnectedMsg{Err: err}
			}
			devCopy := dev
			return CastConnectedMsg{Device: &devCopy}
		},
	)
}
