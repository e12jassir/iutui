package app

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/store"
)

func TestLyricsFullscreenModeAndStatusUpgrade(t *testing.T) {
	lrcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/get" && r.URL.Query().Get("duration") == "210" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trackName":    "Asómate A La Ventana",
				"artistName":   "Kevin Florez",
				"duration":     211.0,
				"syncedLyrics": "[00:01.94] Exact 211s verse\n[00:15.50] Second chorus verse",
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"trackName":    "Asómate A La Ventana",
				"artistName":   "Kevin Florez",
				"duration":     226.0,
				"syncedLyrics": "[00:18.81] Wrong 226s video intro",
			},
		})
	}))
	defer lrcSrv.Close()

	lrc := lyrics.NewClient()
	lrc.BaseURL = lrcSrv.URL
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{
		Engine:       eng,
		LyricsClient: lrc,
	})
	s.Width = 120
	s.Height = 36
	defer s.Close()

	s.CurrentPlaying = model.Video{
		ID:      "1vTTAk2jhX0",
		Title:   "Asómate A La Ventana",
		Channel: "Kevin Florez - Topic",
	}
	s.PlayerStatus = player.Status{
		IsRunning: true,
		VideoID:   "1vTTAk2jhX0",
		Title:     "Asómate A La Ventana",
		Duration:  0, // Unknown at launch (like Music feed cards).
	}

	// 1. Ctrl+L opens fullscreen lyrics directly.
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if !s.ShowLyrics || !s.LyricsFullscreen || !s.LyricsLoading {
		t.Fatalf("expected fullscreen lyrics loading, got show=%v fs=%v loading=%v", s.ShowLyrics, s.LyricsFullscreen, s.LyricsLoading)
	}
	if s.LyricsSideWidth() != 0 {
		t.Fatalf("LyricsSideWidth must be 0 in fullscreen mode, got %d", s.LyricsSideWidth())
	}
	s = pumpLyricsMsg(t, s, cmd)
	if len(s.Lyrics.Synced) == 0 || s.Lyrics.Synced[0].Text != "Wrong 226s video intro" {
		t.Fatalf("unexpected initial 0-dur lyrics: %+v", s.Lyrics)
	}

	// 2. When mpv reports the real Duration=210s, PlayerStatusMsg must auto-upgrade the 0-dur fetch.
	s, cmd = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		VideoID:   "1vTTAk2jhX0",
		Title:     "Asómate A La Ventana",
		Duration:  210.0,
		TimePos:   3.0,
	}})
	if !s.LyricsLoading {
		t.Fatalf("expected lyrics refetch when real duration 210s arrived after 0s fetch")
	}
	s = pumpLyricsMsg(t, s, cmd)
	if len(s.Lyrics.Synced) == 0 || s.Lyrics.Synced[0].Text != "Exact 211s verse" {
		t.Fatalf("expected upgraded exact 211s lyrics, got %+v", s.Lyrics)
	}

	// 3. Interactive verse selection + seek in fullscreen Zen mode.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if s.LyricsCursor != 1 {
		t.Fatalf("expected LyricsCursor=1 after j on synced lyrics, got %d", s.LyricsCursor)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.LyricsCursor != -1 || s.LyricsScroll != 0 {
		t.Fatalf("expected Enter verse seek to reset cursor=-1 scroll=0, got cursor=%d scroll=%d", s.LyricsCursor, s.LyricsScroll)
	}
	if s.PlayerStatus.TimePos < 15.0 || s.PlayerStatus.TimePos > 16.0 {
		t.Fatalf("expected optimistic TimePos jumped to ~15.5s, got %.2f", s.PlayerStatus.TimePos)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'0'}})
	if s.LyricsCursor != -1 || s.LyricsScroll != 0 {
		t.Fatalf("expected 0 recenter to clear cursor & scroll, got cursor=%d scroll=%d", s.LyricsCursor, s.LyricsScroll)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'.'}})
	if s.LyricsCursor != -1 || s.LyricsScroll != 0 {
		t.Fatalf("expected SeekRelative to reset cursor & scroll, got cursor=%d scroll=%d", s.LyricsCursor, s.LyricsScroll)
	}
	// F toggles fullscreen -> side panel while keeping lyrics open.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'F'}})
	if !s.ShowLyrics || s.LyricsFullscreen || s.LyricsSideWidth() <= 0 {
		t.Fatalf("expected side panel after F, got show=%v fs=%v sideW=%d", s.ShowLyrics, s.LyricsFullscreen, s.LyricsSideWidth())
	}
	// Ctrl+L returns to fullscreen, v toggles Centered <-> Split Zen layout, Esc closes completely.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if !s.ShowLyrics || !s.LyricsFullscreen {
		t.Fatalf("expected fullscreen restored on Ctrl+L, got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
	}
	if !s.LyricsZenCentered {
		t.Fatalf("expected LyricsZenCentered=true (pure centered lyrics) by default")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	if s.LyricsZenCentered {
		t.Fatalf("expected v to toggle split cover-art layout (LyricsZenCentered=false)")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	if !s.LyricsZenCentered {
		t.Fatalf("expected second v to restore pure centered layout (LyricsZenCentered=true)")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.ShowLyrics || s.LyricsFullscreen {
		t.Fatalf("expected lyrics closed after Esc, got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
	}

	// 4. Player bar quick icons (Lyrics, Fullscreen Zen, Loop) click hitboxes.
	lay := s.PlayerBarLayout()
	if !lay.ShowExtras {
		t.Fatalf("expected ShowExtras=true at width 120")
	}
	yBar := s.Height - 2
	s, _ = s.Update(tea.MouseMsg{X: lay.LyricsX0 + 1, Y: yBar, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !s.ShowLyrics || s.LyricsFullscreen {
		t.Fatalf("expected Lyrics icon click to open side lyrics, got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
	}
	s, _ = s.Update(tea.MouseMsg{X: lay.LyricsFSX0 + 1, Y: yBar, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !s.ShowLyrics || !s.LyricsFullscreen {
		t.Fatalf("expected Fullscreen Zen icon click to open fullscreen lyrics, got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
	}
}

func pumpLyricsMsg(t *testing.T, s *State, cmd tea.Cmd) *State {
	t.Helper()
	if cmd == nil {
		return s
	}
	ch := make(chan LyricsLoadedMsg, 4)
	var run func(c tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			switch m := msg.(type) {
			case LyricsLoadedMsg:
				ch <- m
			case tea.BatchMsg:
				for _, sub := range m {
					run(sub)
				}
			}
		}()
	}
	run(cmd)
	select {
	case lm := <-ch:
		s, _ = s.Update(lm)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for LyricsLoadedMsg")
	}
	return s
}

func TestLyricsFullscreenInteractiveDockedPlayerButtons(t *testing.T) {
	eng := player.NewFakeEngine()
	st := store.NewFakeStore()
	s := NewState(Dependencies{
		Engine: eng,
		Store:  st,
	})
	defer s.Close()
	s.Width = 120
	s.Height = 36
	tracks := []model.Video{
		{ID: "zenTrack001", Title: "De Música Ligera", Channel: "Soda Stereo", ChannelID: "UCsoda123456", Duration: "03:32"},
		{ID: "zenTrack002", Title: "Persiana Americana", Channel: "Soda Stereo", ChannelID: "UCsoda123456", Duration: "04:53"},
	}
	s.Feeds[model.TabHome] = tracks
	s.CurrentPlaying = tracks[0]
	s.Queue = []model.Video{tracks[1]}
	s.PlayerStatus = player.Status{
		IsRunning:     true,
		VideoID:       "zenTrack001",
		Title:         "De Música Ligera",
		TimePos:       40,
		Duration:      212,
		Volume:        80,
		PlaylistCount: 2,
		PlaylistPos:   0,
	}
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, VideoID: "zenTrack001", Filename: "zenTrack001", Title: "De Música Ligera", Current: true},
		{Index: 1, VideoID: "zenTrack002", Filename: "zenTrack002", Title: "Persiana Americana"},
	})
	s.ShowLyrics = true
	s.LyricsFullscreen = true
	s.LyricsTrack = "De Música Ligera"
	s.LyricsVideoID = "zenTrack001"

	if !s.LyricsFullscreenHasPlayerBar() {
		t.Fatal("expected LyricsFullscreenHasPlayerBar() == true at 120x36")
	}

	lay := s.PlayerBarLayout()
	yRow3 := s.Height - 2

	// Left buttons: Like, Save, Subscribe
	var cmd tea.Cmd
	s, cmd = s.Update(tea.MouseMsg{X: (lay.LikeX0 + lay.LikeX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.LikedIDs["zenTrack001"] {
		t.Fatal("expected Like click inside Ctrl+L to like active track")
	}

	s, cmd = s.Update(tea.MouseMsg{X: (lay.SaveX0 + lay.SaveX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.SavedIDs["zenTrack001"] {
		t.Fatal("expected Save click inside Ctrl+L to save active track")
	}

	s, cmd = s.Update(tea.MouseMsg{X: (lay.SubX0 + lay.SubX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.IsActiveSubscribed() {
		t.Fatal("expected Subscribe click inside Ctrl+L to subscribe to active channel")
	}

	// Recompute layout after subscribe label change
	lay = s.PlayerBarLayout()

	// Center transport: -10s, +10s, Play/Pause, Next, Prev
	s, cmd = s.Update(tea.MouseMsg{X: (lay.Back10X0 + lay.Back10X1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.PlayerStatus.TimePos != 30 {
		t.Fatalf("TimePos after -10s click in Ctrl+L = %v, want 30", s.PlayerStatus.TimePos)
	}

	s, cmd = s.Update(tea.MouseMsg{X: (lay.Fwd10X0 + lay.Fwd10X1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.PlayerStatus.TimePos != 40 {
		t.Fatalf("TimePos after +10s click in Ctrl+L = %v, want 40", s.PlayerStatus.TimePos)
	}

	callsBeforePause := len(eng.Calls())
	s, cmd = s.Update(tea.MouseMsg{X: (lay.PlayPauseX0 + lay.PlayPauseX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	foundTogglePause := false
	for _, c := range eng.Calls()[callsBeforePause:] {
		if c.Method == "TogglePause" {
			foundTogglePause = true
		}
	}
	if !foundTogglePause {
		t.Fatal("expected Play/Pause click inside Ctrl+L to invoke Engine.TogglePause")
	}

	callsBeforeNext := len(eng.Calls())
	s, cmd = s.Update(tea.MouseMsg{X: (lay.NextX0 + lay.NextX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	foundNext := false
	for _, c := range eng.Calls()[callsBeforeNext:] {
		if c.Method == "Next" || c.Method == "Play" {
			foundNext = true
		}
	}
	if !foundNext {
		t.Fatal("expected Next click inside Ctrl+L to advance track")
	}

	callsBeforePrev := len(eng.Calls())
	s.PlayerStatus.PlaylistPos = 1
	s, cmd = s.Update(tea.MouseMsg{X: (lay.PrevX0 + lay.PrevX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	foundPrev := false
	for _, c := range eng.Calls()[callsBeforePrev:] {
		if c.Method == "Prev" || c.Method == "SeekAbsolute" {
			foundPrev = true
		}
	}
	if !foundPrev {
		t.Fatal("expected Prev click inside Ctrl+L to invoke Prev")
	}

	// Right controls: Loop, Vol-, Vol+
	s, cmd = s.Update(tea.MouseMsg{X: (lay.LoopX0 + lay.LoopX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.PlayerStatus.LoopFile {
		t.Fatal("expected Loop click inside Ctrl+L to enable LoopFile")
	}

	callsBeforeVol := len(eng.Calls())
	s, cmd = s.Update(tea.MouseMsg{X: (lay.VolDownX0 + lay.VolDownX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	s, cmd = s.Update(tea.MouseMsg{X: (lay.VolUpX0 + lay.VolUpX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	volDownSeen, volUpSeen := false, false
	for _, c := range eng.Calls()[callsBeforeVol:] {
		if c.Method == "AddVolume" && c.Delta < 0 {
			volDownSeen = true
		}
		if c.Method == "AddVolume" && c.Delta > 0 {
			volUpSeen = true
		}
	}
	if !volDownSeen || !volUpSeen {
		t.Fatalf("expected Vol- and Vol+ clicks inside Ctrl+L, got down=%v up=%v", volDownSeen, volUpSeen)
	}

	// Clicking Side-Panel Lyrics icon (󰲹) inside Ctrl+L exits fullscreen to docked side-panel lyrics without closing lyrics!
	s, _ = s.Update(tea.MouseMsg{X: (lay.LyricsX0 + lay.LyricsX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !s.ShowLyrics || s.LyricsFullscreen {
		t.Fatalf("expected side-panel lyrics icon in Ctrl+L to switch to docked side-panel (ShowLyrics=true, LyricsFullscreen=false), got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
	}

	// Re-enter Ctrl+L via Fullscreen icon (󰊓), then click Queue badge at y == Height-4
	s, _ = s.Update(tea.MouseMsg{X: (lay.LyricsFSX0 + lay.LyricsFSX1) / 2, Y: yRow3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !s.ShowLyrics || !s.LyricsFullscreen {
		t.Fatal("expected Fullscreen Zen icon to re-enter Ctrl+L")
	}
	s.Toast = ""
	lay = s.PlayerBarLayout()
	if !lay.HasQueue {
		t.Fatal("expected Queue badge visible when Toast is empty")
	}
	s, cmd = s.Update(tea.MouseMsg{X: (lay.QueueX0 + lay.QueueX1) / 2, Y: s.Height - 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.LyricsFullscreen || !s.ShowQueue {
		t.Fatalf("expected Queue badge click in Ctrl+L to exit fullscreen and open Queue, got fs=%v queue=%v", s.LyricsFullscreen, s.ShowQueue)
	}
}

func TestSeekBarClickAndLiveDragScrubbing(t *testing.T) {
	for _, fullscreen := range []bool{false, true} {
		name := "normal_view"
		if fullscreen {
			name = "ctrl_l_fullscreen"
		}
		t.Run(name, func(t *testing.T) {
			eng := player.NewFakeEngine()
			s := NewState(Dependencies{Engine: eng})
			defer s.Close()
			s.Width = 120
			s.Height = 36
			s.CurrentPlaying = model.Video{ID: "dragVid0001", Title: "Time", Channel: "Pink Floyd"}
			s.PlayerStatus = player.Status{
				IsRunning: true,
				VideoID:   "dragVid0001",
				Title:     "Time",
				TimePos:   20,
				Duration:  200,
			}
			s.ShowLyrics = fullscreen
			s.LyricsFullscreen = fullscreen
			s.syncMouseSnapshot()

			ySeek := s.Height - 3
			// Press near 25% of bar
			var cmd tea.Cmd
			s, cmd = s.Update(tea.MouseMsg{X: 35, Y: ySeek, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
			if !s.SeekDragging {
				t.Fatal("expected SeekDragging=true on left press inside seek bar")
			}
			if !s.WouldMouseMotionChange(70, ySeek) {
				t.Fatal("expected WouldMouseMotionChange=true while SeekDragging is active")
			}

			// Live drag motion toward ~75% of bar
			posAfterPress := s.PlayerStatus.TimePos
			s, cmd = s.Update(tea.MouseMsg{X: 90, Y: ySeek, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
			_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
			if s.PlayerStatus.TimePos <= posAfterPress+40 {
				t.Fatalf("expected live drag motion to scrub forward beyond %.1f, got %.1f", posAfterPress, s.PlayerStatus.TimePos)
			}

			// Drag past left edge clamps cleanly to 0.0
			s, cmd = s.Update(tea.MouseMsg{X: 0, Y: ySeek, Action: tea.MouseActionMotion})
			_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
			if s.PlayerStatus.TimePos != 0 {
				t.Fatalf("expected drag past left edge to clamp TimePos=0, got %.2f", s.PlayerStatus.TimePos)
			}

			// Drag past right edge clamps cleanly to Duration (200s)
			s, cmd = s.Update(tea.MouseMsg{X: s.Width - 1, Y: ySeek, Action: tea.MouseActionMotion})
			_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
			if math.Abs(s.PlayerStatus.TimePos-200) > 0.01 {
				t.Fatalf("expected drag past right edge to clamp TimePos=200, got %.2f", s.PlayerStatus.TimePos)
			}

			// Release ends scrubbing
			s, _ = s.Update(tea.MouseMsg{X: s.Width - 1, Y: ySeek, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
			if s.SeekDragging {
				t.Fatal("expected SeekDragging=false after MouseActionRelease")
			}
			s, _ = s.Update(tea.MouseMsg{X: 30, Y: ySeek, Action: tea.MouseActionMotion})
			if math.Abs(s.PlayerStatus.TimePos-200) > 0.01 {
				t.Fatalf("motion after release should not scrub TimePos, got %.2f", s.PlayerStatus.TimePos)
			}
		})
	}
}

func TestLyricsFullscreenVerseHoverClickSeekAndActionPills(t *testing.T) {
	lrcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"trackName":    "Signos",
				"artistName":   "Soda Stereo",
				"duration":     316.0,
				"syncedLyrics": "[00:10.00] No hay un modo\n[00:24.50] No hay un punto exacto\n[00:38.00] Te doy todo",
			},
		})
	}))
	defer lrcSrv.Close()
	lrc := lyrics.NewClient()
	lrc.BaseURL = lrcSrv.URL

	for _, centered := range []bool{true, false} {
		modeName := "centered_zen"
		if !centered {
			modeName = "split_zen"
		}
		t.Run(modeName, func(t *testing.T) {
			eng := player.NewFakeEngine()
			s := NewState(Dependencies{Engine: eng, LyricsClient: lrc})
			defer s.Close()
			s.Width = 120
			s.Height = 36
			s.ShowLyrics = true
			s.LyricsFullscreen = true
			s.LyricsZenCentered = centered
			s.LyricsVideoID = "signos12345"
			s.LyricsTrack = "Signos"
			s.LyricsOffset = 1.5
			s.CurrentPlaying = model.Video{ID: "signos12345", Title: "Signos", Channel: "Soda Stereo"}
			s.PlayerStatus = player.Status{IsRunning: true, VideoID: "signos12345", Title: "Signos", TimePos: 12, Duration: 316}
			s.Lyrics = lyrics.TrackLyrics{
				TrackName:  "Signos",
				ArtistName: "Soda Stereo",
				Source:     lyrics.SourceLRCLib,
				Synced: []lyrics.Line{
					{Time: 10.0, Text: "No hay un modo"},
					{Time: 24.5, Text: "No hay un punto exacto"},
					{Time: 38.0, Text: "Te doy todo"},
				},
			}
			s.syncMouseSnapshot()

			geom := s.LyricsFullscreenLayout()
			if geom.UseSplit == centered {
				t.Fatalf("expected UseSplit=%v for centered=%v", !centered, centered)
			}
			targetRow := -1
			for ry, vIdx := range geom.RowVerse {
				if vIdx == 2 {
					targetRow = geom.StageY0 + ry
					break
				}
			}
			if targetRow < 0 {
				t.Fatalf("expected verse 2 visible in RowVerse, got %+v", geom.RowVerse)
			}
			clickX := geom.StageX0 + geom.StageW/2

			// Hovering highlights LyricsHoverIdx without hijacking LyricsCursor or LyricsScroll
			if !s.WouldMouseMotionChange(clickX, targetRow) {
				t.Fatal("expected WouldMouseMotionChange=true when hovering over synced verse 2")
			}
			s, _ = s.Update(tea.MouseMsg{X: clickX, Y: targetRow, Action: tea.MouseActionMotion})
			if s.LyricsHoverIdx != 2 || s.LyricsCursor != -1 || s.LyricsScroll != 0 {
				t.Fatalf("after hover expected hover=2 cursor=-1 scroll=0, got hover=%d cursor=%d scroll=%d", s.LyricsHoverIdx, s.LyricsCursor, s.LyricsScroll)
			}

			// Left clicking verse 2 seeks to line.Time - LyricsOffset (38.0 - 1.5 = 36.5s)
			s.LyricsCursor = 1
			s.LyricsScroll = 3
			// Re-locate verse 2 row with cursor=1, scroll=3
			geom = s.LyricsFullscreenLayout()
			targetRow = -1
			for ry, vIdx := range geom.RowVerse {
				if vIdx == 2 {
					targetRow = geom.StageY0 + ry
					break
				}
			}
			if targetRow < 0 {
				t.Fatalf("expected verse 2 visible before click, got %+v", geom.RowVerse)
			}
			var cmd tea.Cmd
			s, cmd = s.Update(tea.MouseMsg{X: clickX, Y: targetRow, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
			if math.Abs(s.PlayerStatus.TimePos-36.5) > 0.05 {
				t.Fatalf("expected verse click to seek to 36.5s (38.0 - 1.5), got %.2f", s.PlayerStatus.TimePos)
			}
			if s.LyricsCursor != -1 || s.LyricsScroll != 0 {
				t.Fatalf("expected verse click to reset cursor=-1 scroll=0, got cursor=%d scroll=%d", s.LyricsCursor, s.LyricsScroll)
			}

			// Action pills on header: Offset -0.5s, Offset +0.5s, Layout toggle, Source toggle, Close
			findPill := func(act LyricsPillAction) LyricsPillRect {
				g := s.LyricsFullscreenLayout()
				for _, p := range g.Pills {
					if p.Action == act {
						return p
					}
				}
				t.Fatalf("missing action pill %v in %+v", act, g.Pills)
				return LyricsPillRect{}
			}

			minusPill := findPill(LyricsPillOffsetMinus)
			s, _ = s.Update(tea.MouseMsg{X: (minusPill.X0 + minusPill.X1) / 2, Y: minusPill.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if math.Abs(s.LyricsOffset-1.0) > 0.05 {
				t.Fatalf("LyricsOffset after [-0.5s] pill click = %.1f, want 1.0", s.LyricsOffset)
			}

			plusPill := findPill(LyricsPillOffsetPlus)
			s, _ = s.Update(tea.MouseMsg{X: (plusPill.X0 + plusPill.X1) / 2, Y: plusPill.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if math.Abs(s.LyricsOffset-1.5) > 0.05 {
				t.Fatalf("LyricsOffset after [+0.5s] pill click = %.1f, want 1.5", s.LyricsOffset)
			}

			viewPill := findPill(LyricsPillToggleLayout)
			prevCentered := s.LyricsZenCentered
			s, _ = s.Update(tea.MouseMsg{X: (viewPill.X0 + viewPill.X1) / 2, Y: viewPill.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if s.LyricsZenCentered == prevCentered {
				t.Fatal("expected [⇄ Vista] pill click to toggle LyricsZenCentered")
			}

			srcPill := findPill(LyricsPillCycleSource)
			prevPrefer := s.LyricsPreferSource
			s, cmd = s.Update(tea.MouseMsg{X: (srcPill.X0 + srcPill.X1) / 2, Y: srcPill.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			s = pumpLyricsMsg(t, s, cmd)
			if s.LyricsPreferSource == prevPrefer {
				t.Fatal("expected [󰑐 Fuente] pill click to cycle LyricsPreferSource")
			}

			closePill := findPill(LyricsPillClose)
			s, _ = s.Update(tea.MouseMsg{X: (closePill.X0 + closePill.X1) / 2, Y: closePill.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if s.ShowLyrics || s.LyricsFullscreen {
				t.Fatalf("expected [✕] pill click to close Ctrl+L, got show=%v fs=%v", s.ShowLyrics, s.LyricsFullscreen)
			}
		})
	}
}

func TestLyricsFullscreenKeyboardTransportParityAndModalsOverFullscreen(t *testing.T) {
	eng := player.NewFakeEngine()
	eng.SetChapters([]player.Chapter{
		{Title: "Intro", Time: 0},
		{Title: "Chorus", Time: 75},
	})
	st := store.NewFakeStore()
	s := NewState(Dependencies{Engine: eng, Store: st})
	defer s.Close()
	s.Width = 120
	s.Height = 36
	v := model.Video{ID: "parityVid01", Title: "Prófugos", Channel: "Soda Stereo", ChannelID: "UCsoda123456"}
	s.Feeds[model.TabHome] = []model.Video{v}
	s.CurrentPlaying = v
	s.PlayerStatus = player.Status{IsRunning: true, VideoID: v.ID, Title: v.Title, TimePos: 50, Duration: 300, Speed: 1.0}
	s.ShowLyrics = true
	s.LyricsFullscreen = true

	// left / h (-5s) and right (+5s)
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if s.PlayerStatus.TimePos != 45 {
		t.Fatalf("after left expected 45s, got %v", s.PlayerStatus.TimePos)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if s.PlayerStatus.TimePos != 40 {
		t.Fatalf("after h expected 40s, got %v", s.PlayerStatus.TimePos)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	if s.PlayerStatus.TimePos != 45 {
		t.Fatalf("after right expected 45s, got %v", s.PlayerStatus.TimePos)
	}

	// w (Save), W (Like), s (Subscribe)
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.SavedIDs[v.ID] {
		t.Fatal("expected w in Ctrl+L to save active track")
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'W'}})
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.LikedIDs[v.ID] {
		t.Fatal("expected W in Ctrl+L to like active track")
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.IsActiveSubscribed() {
		t.Fatal("expected s in Ctrl+L to subscribe to active channel")
	}

	// A (Autoplay), b (SponsorBlock), { / } (Speed), K (ABLoop), e (SleepTimer)
	prevAuto := s.Autoplay
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	if s.Autoplay == prevAuto {
		t.Fatal("expected A in Ctrl+L to toggle Autoplay")
	}
	prevSB := s.SponsorBlock
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	if s.SponsorBlock == prevSB {
		t.Fatal("expected b in Ctrl+L to toggle SponsorBlock")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'}'}})
	if math.Abs(s.PlayerStatus.Speed-1.25) > 0.01 {
		t.Fatalf("expected } in Ctrl+L to step speed to 1.25, got %v", s.PlayerStatus.Speed)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'{'}})
	if math.Abs(s.PlayerStatus.Speed-1.0) > 0.01 {
		t.Fatalf("expected { in Ctrl+L to step speed back to 1.0, got %v", s.PlayerStatus.Speed)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'K'}})
	if !s.ABLoopASet {
		t.Fatal("expected K in Ctrl+L to set A-B loop point A")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if s.SleepTimerMode == "" {
		t.Fatal("expected e in Ctrl+L to cycle sleep timer")
	}

	// o opens Chapters modal OVER Ctrl+L, and j/Esc operate Chapters without closing Ctrl+L!
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.ShowChapters || !s.LyricsFullscreen {
		t.Fatalf("expected Chapters modal open over Ctrl+L, got chapters=%v fs=%v", s.ShowChapters, s.LyricsFullscreen)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if s.ChapterIdx != 1 {
		t.Fatalf("expected j to navigate Chapters modal while over Ctrl+L, ChapterIdx=%d", s.ChapterIdx)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.ShowChapters || !s.ShowLyrics || !s.LyricsFullscreen {
		t.Fatalf("expected Esc to close Chapters modal while keeping Ctrl+L active, got ch=%v show=%v fs=%v", s.ShowChapters, s.ShowLyrics, s.LyricsFullscreen)
	}

	// u exits fullscreen and opens Queue immediately
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
	if s.LyricsFullscreen || !s.ShowQueue {
		t.Fatalf("expected u in Ctrl+L to exit fullscreen and open Queue, got fs=%v queue=%v", s.LyricsFullscreen, s.ShowQueue)
	}
	_ = context.Background()
}

func TestLyricsFullscreenProgramFilterHoverAfterAsyncLoadAndTimeAdvance(t *testing.T) {
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()
	s.Width = 120
	s.Height = 36
	v := model.Video{ID: "filterVid01", Title: "De Música Ligera", Channel: "Soda Stereo", Duration: "3:32"}
	s.CurrentPlaying = v
	s.PlayerStatus = player.Status{IsRunning: true, VideoID: v.ID, Title: v.Title, TimePos: 2.0, Duration: 212.0}

	filter := NewBubbleTeaProgramFilter(s)

	// Open Ctrl+L while LyricsLoading is true (before async LyricsLoadedMsg arrives).
	s.ShowLyrics = true
	s.LyricsFullscreen = true
	s.LyricsLoading = true
	s.LyricsTrack = v.Title
	s.LyricsVideoID = v.ID
	s.lyricsSeq = 7
	s.syncMouseSnapshot()

	synced := make([]lyrics.Line, 20)
	for i := range synced {
		synced[i] = lyrics.Line{
			Time: float64(i * 10),
			Text: "Verso interactivo número",
		}
	}
	s, _ = s.Update(LyricsLoadedMsg{
		Seq:   7,
		Track: v.Title,
		Lyrics: lyrics.TrackLyrics{
			TrackName:  v.Title,
			ArtistName: v.Channel,
			Synced:     synced,
		},
	})

	geom := s.LyricsFullscreenLayout()
	hoverX := geom.StageX0 + geom.StageW/2
	targetY := -1
	wantVerse := -1
	for row, vIdx := range geom.RowVerse {
		if vIdx >= 1 {
			targetY = geom.StageY0 + row
			wantVerse = vIdx
			break
		}
	}
	if targetY < 0 {
		t.Fatalf("expected visible synced verse rows after LyricsLoadedMsg, geom=%+v", geom)
	}

	motion1 := tea.MouseMsg{X: hoverX, Y: targetY, Action: tea.MouseActionMotion}
	if filtered := filter(nil, motion1); filtered == nil {
		t.Fatal("NewBubbleTeaProgramFilter dropped valid MouseActionMotion after async LyricsLoadedMsg")
	}
	s, _ = s.Update(motion1)
	if s.LyricsHoverIdx != wantVerse {
		t.Fatalf("LyricsHoverIdx = %d, want %d", s.LyricsHoverIdx, wantVerse)
	}

	// Advance playback position via async PlayerStatusMsg so active stage auto-scrolls new verses into view.
	s, _ = s.Update(PlayerStatusMsg{
		Status: player.Status{IsRunning: true, VideoID: v.ID, Title: v.Title, TimePos: 145.0, Duration: 212.0},
	})
	geom2 := s.LyricsFullscreenLayout()
	targetY2 := -1
	wantVerse2 := -1
	for row, vIdx := range geom2.RowVerse {
		if vIdx >= 12 && vIdx != s.LyricsHoverIdx {
			targetY2 = geom2.StageY0 + row
			wantVerse2 = vIdx
			break
		}
	}
	if targetY2 < 0 {
		t.Fatalf("expected scrolled synced verse rows after PlayerStatusMsg advance, geom2=%+v", geom2)
	}
	motion2 := tea.MouseMsg{X: hoverX, Y: targetY2, Action: tea.MouseActionMotion}
	if filtered := filter(nil, motion2); filtered == nil {
		t.Fatal("NewBubbleTeaProgramFilter dropped valid MouseActionMotion after PlayerStatusMsg auto-scroll")
	}
	s, _ = s.Update(motion2)
	if s.LyricsHoverIdx != wantVerse2 {
		t.Fatalf("LyricsHoverIdx after auto-scroll = %d, want %d", s.LyricsHoverIdx, wantVerse2)
	}
}
