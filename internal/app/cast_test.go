package app

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/cast"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

type fakeCastManager struct {
	devices      []cast.DeviceInfo
	active       *cast.DeviceInfo
	lastHandoff  *model.Video
	lastMode     string
	lastStartPos float64
}

func (f *fakeCastManager) Discover(_ context.Context) ([]cast.DeviceInfo, error) {
	return f.devices, nil
}

func (f *fakeCastManager) Connect(_ context.Context, dev cast.DeviceInfo, handoff *model.Video, mode string, startPos float64) error {
	cp := dev
	f.active = &cp
	f.lastHandoff = handoff
	f.lastMode = mode
	f.lastStartPos = startPos
	return nil
}

func (f *fakeCastManager) Disconnect(_ context.Context) error {
	f.active = nil
	return nil
}

func (f *fakeCastManager) ActiveDevice() *cast.DeviceInfo {
	return f.active
}

func TestCastModalDiscoverConnectAndDisconnect(t *testing.T) {
	mgr := &fakeCastManager{
		devices: []cast.DeviceInfo{
			{ID: "uuid:tv1", Name: "Samsung AU9000 55 TV", Host: "192.168.1.35", Protocol: cast.ProtocolDLNA},
		},
	}
	s := NewState(Dependencies{
		Engine: player.NewFakeEngine(),
		Cast:   mgr,
	})
	s.CurrentPlaying = model.Video{ID: "vid1", Title: "Shine On"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Shine On", TimePos: 42}
	s.AudioOnly = true

	// Open cast modal with D
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	if !s.ShowCastModal || !s.CastLoading {
		t.Fatalf("expected cast modal open & loading; show=%v loading=%v", s.ShowCastModal, s.CastLoading)
	}
	if cmd == nil {
		t.Fatal("expected discovery cmd")
	}

	// Deliver discovered devices (OpenCastModal returns a tea.Batch with ensureAnimTick)
	msg := cmd()
	if bm, ok := msg.(tea.BatchMsg); ok {
		for _, c := range bm {
			if c != nil {
				s, _ = s.Update(c())
			}
		}
	} else {
		s, _ = s.Update(msg)
	}
	if s.CastLoading || len(s.CastDevices) != 1 {
		t.Fatalf("expected 1 device loaded; loading=%v devices=%v", s.CastLoading, s.CastDevices)
	}

	// Move down to Samsung TV (index 1) and press Enter
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if s.CastIdx != 1 {
		t.Fatalf("CastIdx = %d, want 1", s.CastIdx)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowCastModal {
		t.Fatalf("expected cast modal to close after Enter")
	}
	if cmd == nil {
		t.Fatal("expected connect batch cmd")
	}
	// Run connect directly via manager check from CastConnectedMsg
	batchMsg := cmd()
	if bm, ok := batchMsg.(tea.BatchMsg); ok {
		for _, c := range bm {
			if c != nil {
				s, _ = s.Update(c())
			}
		}
	}
	if s.CastActive == nil || s.CastActive.Name != "Samsung AU9000 55 TV" {
		t.Fatalf("expected CastActive = Samsung AU9000 55 TV, got %+v", s.CastActive)
	}
	if mgr.lastHandoff == nil || mgr.lastHandoff.ID != "vid1" || mgr.lastMode != "audio" || mgr.lastStartPos != 42 {
		t.Fatalf("unexpected handoff: video=%+v mode=%q pos=%v", mgr.lastHandoff, mgr.lastMode, mgr.lastStartPos)
	}
}

func TestSidebarArrowDownKeepsFocusInSidebar(t *testing.T) {
	s := NewState(Dependencies{Engine: player.NewFakeEngine()})
	s.Focus = FocusSidebar
	s.ActiveTab = model.TabHome

	// First down -> TabMusic, still in FocusSidebar
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDown})
	if s.ActiveTab != model.TabMusic {
		t.Fatalf("after 1st down: ActiveTab = %v, want TabMusic", s.ActiveTab)
	}
	if s.Focus != FocusSidebar {
		t.Fatalf("after 1st down: Focus = %v, want FocusSidebar", s.Focus)
	}

	// Second down -> TabSubscriptions (3rd tab), still in FocusSidebar
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDown})
	if s.ActiveTab != model.TabSubscriptions {
		t.Fatalf("after 2nd down: ActiveTab = %v, want TabSubscriptions", s.ActiveTab)
	}
	if s.Focus != FocusSidebar {
		t.Fatalf("after 2nd down: Focus = %v, want FocusSidebar", s.Focus)
	}

	// Right or Enter enters FocusMain
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	if s.Focus != FocusMain {
		t.Fatalf("after right: Focus = %v, want FocusMain", s.Focus)
	}

	// Left from the first column of row 4 in ViewHome jumps straight back to FocusSidebar
	s.Width = 120
	s.View = ViewHome
	s.ActiveTab = model.TabHome
	cols := s.GridCols()
	s.Feeds[model.TabHome] = make([]model.Video, cols*5)
	s.SelectedIdx = cols * 3 // row 4, col 0
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if s.Focus != FocusSidebar {
		t.Fatalf("after left from row 4 col 0 (idx=%d, cols=%d): Focus = %v, want FocusSidebar", cols*3, cols, s.Focus)
	}

	// In mini-guide width (<140), down from TabHistory goes straight to TabDownloads (skipping hidden tabs)
	s.Width = 120
	s.Focus = FocusSidebar
	s.ActiveTab = model.TabHistory
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDown})
	if s.ActiveTab != model.TabDownloads {
		t.Fatalf("mini-guide down from TabHistory = %v, want TabDownloads", s.ActiveTab)
	}
}
