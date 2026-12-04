package app

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/i18n"
)

type muteToggler interface {
	ToggleMute(ctx context.Context) (bool, error)
}

type abLoopController interface {
	SetABLoop(ctx context.Context, aSet bool, a float64, bSet bool, b float64) error
	ClearABLoop(ctx context.Context) error
}

// MuteToggledMsg reports completion of toggling player mute state.
type MuteToggledMsg struct {
	Muted bool
	Err   error
}

// SleepTimerTickMsg drives the 1-second sleep timer countdown when active.
type SleepTimerTickMsg struct {
	Seq uint64
}

// ToggleMute toggles audio mute via the player engine if supported.
func (s *State) ToggleMute() (*State, tea.Cmd) {
	as := s.Catalog().App
	mt, ok := s.Deps.Engine.(muteToggler)
	if !ok || s.Deps.Engine == nil {
		return s, s.toastCmd(as.ToastMuteUnsupported)
	}
	ctx := s.appCtx
	return s, func() tea.Msg {
		muted, err := mt.ToggleMute(ctx)
		return MuteToggledMsg{Muted: muted, Err: err}
	}
}

// CycleABLoop cycles A-B loop state: unset -> set A -> set B -> clear.
func (s *State) CycleABLoop() (*State, tea.Cmd) {
	if !s.PlayerStatus.IsRunning || s.Deps.Engine == nil {
		return s, nil
	}
	as := s.Catalog().App
	pos := s.PlayerStatus.TimePos
	if pos < 0 {
		pos = 0
	}

	if !s.ABLoopASet {
		s.ABLoopASet = true
		s.ABLoopA = pos
		s.ABLoopBSet = false
		s.ABLoopB = 0
		s.PlayerStatus.ABLoopASet = true
		s.PlayerStatus.ABLoopA = pos
		s.PlayerStatus.ABLoopBSet = false
		s.PlayerStatus.ABLoopB = 0
		var cmd tea.Cmd
		if ab, ok := s.Deps.Engine.(abLoopController); ok {
			ctx := s.appCtx
			aVal := pos
			cmd = func() tea.Msg {
				if err := ab.SetABLoop(ctx, true, aVal, false, 0); err != nil {
					return ActionResultMsg{Err: err}
				}
				return nil
			}
		}
		toast := i18n.Format(as.ToastABLoopA, map[string]string{"pos": formatSecondsClock(pos)})
		return s, tea.Batch(cmd, s.toastCmd(toast))
	}

	if !s.ABLoopBSet {
		if pos <= s.ABLoopA+0.5 {
			return s, s.toastCmd(as.ToastABLoopInvalidB)
		}
		s.ABLoopBSet = true
		s.ABLoopB = pos
		s.PlayerStatus.ABLoopBSet = true
		s.PlayerStatus.ABLoopB = pos
		var cmd tea.Cmd
		if ab, ok := s.Deps.Engine.(abLoopController); ok {
			ctx := s.appCtx
			aVal := s.ABLoopA
			bVal := pos
			cmd = func() tea.Msg {
				if err := ab.SetABLoop(ctx, true, aVal, true, bVal); err != nil {
					return ActionResultMsg{Err: err}
				}
				return nil
			}
		}
		toast := i18n.Format(as.ToastABLoopSet, map[string]string{
			"a": formatSecondsClock(s.ABLoopA),
			"b": formatSecondsClock(pos),
		})
		return s, tea.Batch(cmd, s.toastCmd(toast))
	}

	clearCmd := s.clearABLoopCmd()
	return s, tea.Batch(clearCmd, s.toastCmd(as.ToastABLoopCleared))
}

func (s *State) clearABLoopCmd() tea.Cmd {
	if !s.ABLoopASet && !s.ABLoopBSet && !s.PlayerStatus.ABLoopASet && !s.PlayerStatus.ABLoopBSet {
		return nil
	}
	s.ABLoopASet = false
	s.ABLoopBSet = false
	s.ABLoopA = 0
	s.ABLoopB = 0
	s.PlayerStatus.ABLoopASet = false
	s.PlayerStatus.ABLoopBSet = false
	s.PlayerStatus.ABLoopA = 0
	s.PlayerStatus.ABLoopB = 0
	if ab, ok := s.Deps.Engine.(abLoopController); ok && s.Deps.Engine != nil {
		ctx := s.appCtx
		return func() tea.Msg {
			_ = ab.ClearABLoop(ctx)
			return nil
		}
	}
	return nil
}

// CycleSleepTimer cycles sleep timer modes: off -> 15m -> 30m -> 60m -> end of track -> off.
func (s *State) CycleSleepTimer() (*State, tea.Cmd) {
	as := s.Catalog().App
	s.sleepTimerSeq++
	seq := s.sleepTimerSeq

	var nextMode string
	var dur time.Duration
	var label string
	switch s.SleepTimerMode {
	case "":
		nextMode = "15m"
		dur = 15 * time.Minute
		label = as.SleepMode15m
	case "15m":
		nextMode = "30m"
		dur = 30 * time.Minute
		label = as.SleepMode30m
	case "30m":
		nextMode = "60m"
		dur = 60 * time.Minute
		label = as.SleepMode60m
	case "60m":
		nextMode = "track"
		label = as.SleepModeTrack
	default:
		nextMode = ""
	}

	s.SleepTimerMode = nextMode
	if nextMode == "" {
		s.SleepTimerEndsAt = time.Time{}
		return s, s.toastCmd(as.ToastSleepOff)
	}
	if nextMode == "track" {
		s.SleepTimerEndsAt = time.Time{}
		return s, s.toastCmd(i18n.Format(as.ToastSleepSet, map[string]string{"mode": label}))
	}

	s.SleepTimerEndsAt = time.Now().Add(dur)
	tickCmd := tea.Tick(time.Second, func(time.Time) tea.Msg {
		return SleepTimerTickMsg{Seq: seq}
	})
	return s, tea.Batch(tickCmd, s.toastCmd(i18n.Format(as.ToastSleepSet, map[string]string{"mode": label})))
}

// SleepTimerRemainingLabel returns a compact badge string when sleep timer is active.
func (s *State) SleepTimerRemainingLabel() string {
	if s.SleepTimerMode == "" {
		return ""
	}
	if s.SleepTimerMode == "track" {
		return "track"
	}
	if s.SleepTimerEndsAt.IsZero() {
		return ""
	}
	rem := time.Until(s.SleepTimerEndsAt)
	if rem < 0 {
		rem = 0
	}
	totalSec := int(rem.Seconds())
	mins := totalSec / 60
	secs := totalSec % 60
	return fmt.Sprintf("%02d:%02d", mins, secs)
}

func (s *State) pauseForSleepCmd() tea.Cmd {
	if s.Deps.Engine == nil || !s.PlayerStatus.IsRunning || s.PlayerStatus.Paused {
		return nil
	}
	if p, ok := s.Deps.Engine.(pauser); ok {
		return s.engineCmd(p.Pause, "")
	}
	return s.engineCmd(s.Deps.Engine.TogglePause, "")
}

func formatSecondsClock(sec float64) string {
	total := int(sec + 0.5)
	if total < 0 {
		total = 0
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
