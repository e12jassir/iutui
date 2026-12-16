package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/store"
)

func TestSearchTypingNotHijackedByDockedDetailsOrQueue(t *testing.T) {
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()
	s.Width = 156
	s.Height = 45

	// Open docked Queue with queued tracks, then focus search.
	s.ShowQueue = true
	s.MPVPlaylist = []player.PlaylistItem{
		{Index: 0, VideoID: "a1", Title: "Track 1", Current: true},
		{Index: 1, VideoID: "b2", Title: "Track 2"},
	}
	if s.QueueSideWidth() == 0 {
		t.Fatal("expected docked queue panel at width 156")
	}

	// Pressing '/' inside docked Queue must focus search.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if s.Focus != FocusSearch {
		t.Fatalf("expected '/' inside docked Queue to set FocusSearch, got %v", s.Focus)
	}

	// Typing "c1d" must fill SearchDraft instead of clearing Queue ('c') or removing track ('d').
	for _, r := range "c1d" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if s.SearchDraft != "c1d" {
		t.Fatalf("SearchDraft = %q, want \"c1d\" with docked Queue open", s.SearchDraft)
	}
	if len(s.MPVPlaylist) != 2 {
		t.Fatalf("Queue was modified while typing in search: len=%d", len(s.MPVPlaylist))
	}

	// Switch to docked Details and press '/' inside Details.
	s.ShowQueue = false
	s.ShowDetails = true
	s.Focus = FocusMain
	if s.DetailsSideWidth() == 0 {
		t.Fatal("expected docked Details panel at width 156")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if s.Focus != FocusSearch {
		t.Fatalf("expected '/' inside docked Details to set FocusSearch, got %v", s.Focus)
	}
	for _, r := range "i2" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if s.SearchDraft != "i2" || !s.ShowDetails || s.DetailsTab != 0 {
		t.Fatalf("expected SearchDraft=\"i2\" without closing/switching Details, draft=%q open=%v tab=%d",
			s.SearchDraft, s.ShowDetails, s.DetailsTab)
	}
}

func TestMouseMotionAndWheelDoNotLeakThroughModals(t *testing.T) {
	s := NewState(Dependencies{Playlists: store.NewPlaylistStore(t.TempDir())})
	defer s.Close()
	s.Width = 140
	s.Height = 42
	s.Ready = true
	s.Feeds[model.TabHome] = []model.Video{
		{ID: "v1", Title: "One", Duration: "03:00"},
		{ID: "v2", Title: "Two", Duration: "03:00"},
		{ID: "v3", Title: "Three", Duration: "03:00"},
	}

	// 1. Palette blocks motion hover over grid & consumes wheel events.
	s, _ = s.OpenPalette()
	s.syncMouseSnapshot()
	if s.WouldMouseMotionChange(35, 10) {
		t.Fatal("WouldMouseMotionChange leaked true while Palette modal is open")
	}
	s, _ = s.Update(tea.MouseMsg{X: 35, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if s.PaletteIdx != 1 || s.ScrollOffset != 0 {
		t.Fatalf("expected Palette wheel to move PaletteIdx=1 without grid scroll, idx=%d scroll=%d", s.PaletteIdx, s.ScrollOffset)
	}

	// 2. SearchFilters blocks motion hover & consumes wheel.
	s, _ = s.OpenSearchFilters()
	s.syncMouseSnapshot()
	if s.WouldMouseMotionChange(35, 10) {
		t.Fatal("WouldMouseMotionChange leaked true while SearchFilters modal is open")
	}
	s, _ = s.Update(tea.MouseMsg{X: 35, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if s.SearchFilterRow != 1 || s.ScrollOffset != 0 {
		t.Fatalf("expected SearchFilters wheel to move row=1 without grid scroll, row=%d scroll=%d", s.SearchFilterRow, s.ScrollOffset)
	}

	// 3. Narrow Details modal blocks motion hover completely; docked Details blocks motion over side panel.
	s.CloseAllModals()
	s.ShowDetails = true
	s.syncMouseSnapshot()
	if s.WouldMouseMotionChange(s.Width-5, 10) {
		t.Fatal("WouldMouseMotionChange leaked true over docked Details panel")
	}
	s.Width = 80
	s.Height = 24
	s.syncMouseSnapshot()
	if s.WouldMouseMotionChange(10, 10) {
		t.Fatal("WouldMouseMotionChange leaked true behind narrow Details modal")
	}

	// 4. Snapshot hit-testing covers ViewPlaylist.
	s.ShowDetails = false
	s.Width = 140
	s.Height = 42
	s.View = ViewPlaylist
	s.PlaylistVideos = []model.Video{
		{ID: "p1", Title: "First Track"},
		{ID: "p2", Title: "Second Track"},
	}
	s.syncMouseSnapshot()
	snap := s.mouseSnap.Load()
	if idx, ok := snap.videoIndexAt(s.mainOriginX()+4, 5+searchRowH); !ok || idx != 1 {
		t.Fatalf("expected ViewPlaylist snapshot videoIndexAt row 1 = (1, true), got (%d, %v)", idx, ok)
	}
}

func TestVisibleItemsInvalidatesOnSameLengthSavedSwap(t *testing.T) {
	s := NewState(Dependencies{})
	defer s.Close()

	v1 := model.Video{ID: "id1", Title: "Uno"}
	v2 := model.Video{ID: "id2", Title: "Dos"}
	s.ActiveTab = model.TabMusic
	s.Feeds[model.TabMusic] = []model.Video{v1, v2}
	s.HomeChip = 2 // Guardados
	s.SavedIDs = map[string]bool{"id1": true}

	vis := s.VisibleItems()
	if len(vis) != 1 || vis[0].ID != "id1" {
		t.Fatalf("initial saved chip = %+v, want [id1]", vis)
	}

	// Swap saved ID while keeping len(SavedIDs) == 1 via real Update(ToggledSaveMsg) transitions.
	s, _ = s.Update(ToggledSaveMsg{Video: v1, Saved: false})
	s, _ = s.Update(ToggledSaveMsg{Video: v2, Saved: true})

	visAfter := s.VisibleItems()
	if len(visAfter) != 1 || visAfter[0].ID != "id2" {
		t.Fatalf("swapped saved chip = %+v, want [id2]", visAfter)
	}
}

type spySystem struct {
	mu      sync.Mutex
	notices []string
}

func (s *spySystem) OpenURL(string) error  { return nil }
func (s *spySystem) CopyText(string) error { return nil }
func (s *spySystem) Notify(_, body string) error {
	s.mu.Lock()
	s.notices = append(s.notices, body)
	s.mu.Unlock()
	return nil
}

func (s *spySystem) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.notices)
}

func TestPlayVideoSingleNotificationAcrossMPVStartupStatusTicks(t *testing.T) {
	sys := &spySystem{}
	notifyOn := true
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{
		Engine:        eng,
		System:        sys,
		InitialNotify: &notifyOn,
	})
	defer s.Close()

	v := model.Video{
		ID:      "9sz2AwRD6P0",
		Title:   "Diomedes Díaz - Tu Cumpleaños",
		Channel: "Diomedes Díaz Oficial",
	}
	s.Feeds[model.TabHome] = []model.Video{v}

	// 1. Start playback -> fires notification #1.
	s, _ = s.PlaySelected("auto")
	s, _ = s.Update(PlayStartedMsg{})

	// 2. Simulate mpv emitting transient VideoID="" with raw URL, then em-dash formatted title, then resolved VideoID.
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: "", Title: "videoplayback?expire=123"}})
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: "", Title: "Diomedes Díaz — Tu Cumpleaños"}})
	_, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: "9sz2AwRD6P0", Title: "Diomedes Díaz — Tu Cumpleaños", Duration: 247}})

	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) && sys.count() < 1 {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(25 * time.Millisecond)
	if got := sys.count(); got != 1 {
		t.Fatalf("expected exactly 1 desktop notification, got %d (%v)", got, sys.notices)
	}
}

func TestTrackSwitchAndQueueJumpFireExactlyOneNotification(t *testing.T) {
	t.Run("playVideo ignores stale outgoing VideoID broadcast before loadfile", func(t *testing.T) {
		sys := &spySystem{}
		notifyOn := true
		eng := player.NewFakeEngine()
		s := NewState(Dependencies{
			Engine:        eng,
			System:        sys,
			InitialNotify: &notifyOn,
		})
		defer s.Close()

		vA := model.Video{ID: "trackAAA111", Title: "Canción A", Channel: "Artista A"}
		vB := model.Video{ID: "trackBBB222", Title: "Canción B", Channel: "Artista B"}
		s.Feeds[model.TabHome] = []model.Video{vA, vB}

		// Start track A and settle status.
		s, _ = s.playVideo(vA, "auto")
		s, _ = s.Update(PlayStartedMsg{})
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vA.ID, Title: vA.Title, Duration: 200, TimePos: 15}})

		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) && sys.count() < 1 {
			time.Sleep(5 * time.Millisecond)
		}
		if got := sys.count(); got != 1 {
			t.Fatalf("setup: expected 1 notification for track A, got %d (%v)", got, sys.notices)
		}

		// Switch to track B, then receive stale pre-loadfile broadcast with old VideoID + new Title,
		// then outgoing time-pos tick, then final track B status.
		s, _ = s.playVideo(vB, "auto")
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vA.ID, Title: vB.Title}})
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vA.ID, Title: vA.Title, TimePos: 15.5}})
		s, _ = s.Update(PlayStartedMsg{})
		_, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vB.ID, Title: vB.Title, Duration: 210, TimePos: 0.2}})

		deadline = time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) && sys.count() < 2 {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(30 * time.Millisecond)
		if got := sys.count(); got != 2 {
			t.Fatalf("expected exactly 2 total notifications (1 for A, 1 for B), got %d (%v)", got, sys.notices)
		}
	})

	t.Run("playQueueAt ignores outgoing track status ticks before mpv switches index", func(t *testing.T) {
		sys := &spySystem{}
		notifyOn := true
		eng := player.NewFakeEngine()
		s := NewState(Dependencies{
			Engine:        eng,
			System:        sys,
			InitialNotify: &notifyOn,
		})
		defer s.Close()

		vA := model.Video{ID: "trackAAA111", Title: "Canción A", Channel: "Artista A"}
		vB := model.Video{ID: "trackBBB222", Title: "Canción B", Channel: "Artista B"}
		s.Feeds[model.TabHome] = []model.Video{vA, vB}
		s.PlayerStatus = player.Status{IsRunning: true, VideoID: vA.ID, Title: vA.Title, PlaylistPos: 0, PlaylistCount: 2}
		s.CurrentPlaying = vA
		s.lastPlaylistPos = 0
		s.lastNotifiedID = vA.ID
		s.lastNotifiedTitle = vA.Title
		s.MPVPlaylist = []player.PlaylistItem{
			{Index: 0, VideoID: vA.ID, Title: vA.Title, Current: true},
			{Index: 1, VideoID: vB.ID, Title: vB.Title},
		}

		// Jump to index 1 in Queue, then receive outgoing tick from index 0, then intermediate pos=1 with old VideoID, then final track B.
		s, _ = s.playQueueAt(1, false)
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vA.ID, Title: vA.Title, PlaylistPos: 0, PlaylistCount: 2, TimePos: 12.1}})
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vA.ID, Title: vA.Title, PlaylistPos: 1, PlaylistCount: 2}})
		_, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, VideoID: vB.ID, Title: vB.Title, PlaylistPos: 1, PlaylistCount: 2, TimePos: 0.1}})

		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) && sys.count() < 1 {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(30 * time.Millisecond)
		if got := sys.count(); got != 1 {
			t.Fatalf("expected exactly 1 notification for queue jump to B, got %d (%v)", got, sys.notices)
		}
	})
}

func TestQueuePanelSpaceTogglesPauseWithoutClosingOrJumping(t *testing.T) {
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()
	s.Width, s.Height = 140, 40
	s.ShowQueue = true
	s.PlayerStatus = player.Status{IsRunning: true, VideoID: "a1", Title: "Track 1", PlaylistPos: 0, PlaylistCount: 2}
	s.MPVPlaylist = []player.PlaylistItem{
		{Index: 0, VideoID: "a1", Title: "Track 1", Current: true},
		{Index: 1, VideoID: "b2", Title: "Track 2"},
	}
	s.QueueIdx = 1

	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !s.ShowQueue {
		t.Fatal("expected Space in Queue panel to keep Queue open")
	}
	if s.QueueIdx != 1 {
		t.Fatalf("expected QueueIdx=1 preserved after Space, got %d", s.QueueIdx)
	}
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	toggledPause := false
	for _, c := range eng.Calls() {
		if c.Method == "TogglePause" {
			toggledPause = true
		}
		if c.Method == "PlayPlaylistIndex" {
			t.Fatalf("did not expect Space in Queue panel to jump tracks via PlayPlaylistIndex: %+v", eng.Calls())
		}
	}
	if !toggledPause {
		t.Fatalf("expected Space in Queue panel to call TogglePause, got calls=%+v", eng.Calls())
	}
}

func TestMouseMotionUpdatesAtomicSnapshotInQueue(t *testing.T) {
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()
	s.Width, s.Height = 140, 40
	s.ShowQueue = true
	s.MPVPlaylist = []player.PlaylistItem{
		{Index: 0, VideoID: "v0000000001", Title: "Song 1", Current: true},
		{Index: 1, VideoID: "v0000000002", Title: "Song 2"},
	}
	s.programFilterAttached.Store(true)
	s.syncMouseSnapshot()

	_, _, panelX, topY, _, _ := s.QueueSideWindow()
	// Hover slot 1 (Song 2)
	if !s.WouldMouseMotionChange(panelX+4, topY+3+4) {
		t.Fatal("expected motion to slot 1 to report change")
	}
	s, _ = s.Update(tea.MouseMsg{X: panelX + 4, Y: topY + 3 + 4, Action: tea.MouseActionMotion})
	if s.QueueIdx != 1 {
		t.Fatalf("QueueIdx = %d, want 1", s.QueueIdx)
	}
	// Hovering back to slot 0 MUST report change because MouseActionMotion synced mouseSnap!
	if !s.WouldMouseMotionChange(panelX+4, topY+3) {
		t.Fatal("expected motion back to slot 0 to report change (mouseSnap was not updated on motion)")
	}
}

func TestAudioProfileHotkeyAndNoShortsInSettingsUI(t *testing.T) {
	eng := player.NewFakeEngine()
	var savedKey, savedVal string
	s := NewState(Dependencies{
		Engine: eng,
		OnConfigChange: func(key, val string) error {
			savedKey, savedVal = key, val
			return nil
		},
	})
	defer s.Close()

	for _, lang := range []string{"es", "en"} {
		s.SetLangPref(lang)
		for _, row := range s.SettingsRows() {
			if strings.Contains(strings.ToLower(row.Label), "short") || strings.Contains(strings.ToLower(row.Desc), "short") {
				t.Fatalf("lang=%s: unexpected Shorts mention in Settings row %d: %q / %q", lang, row.Index, row.Label, row.Desc)
			}
		}
	}

	if s.AudioProfile != player.AudioProfileStudio {
		t.Fatalf("default AudioProfile = %q, want %q", s.AudioProfile, player.AudioProfileStudio)
	}

	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'H'}})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)

	if s.AudioProfile != player.AudioProfileDirect {
		t.Fatalf("AudioProfile after pressing H = %q, want %q", s.AudioProfile, player.AudioProfileDirect)
	}
	if savedKey != "YT_AUDIO_PROFILE" || savedVal != player.AudioProfileDirect {
		t.Fatalf("persisted config = (%q, %q), want (YT_AUDIO_PROFILE, direct)", savedKey, savedVal)
	}
	foundCall := false
	for _, c := range eng.Calls() {
		if c.Method == "SetAudioProfile" && c.Mode == player.AudioProfileDirect {
			foundCall = true
			break
		}
	}
	if !foundCall {
		t.Fatalf("expected FakeEngine.SetAudioProfile(direct), calls=%+v", eng.Calls())
	}
}

type orderedPlayEnqueueEngine struct {
	*player.FakeEngine
	mu     sync.Mutex
	events []string
}

func (e *orderedPlayEnqueueEngine) Play(ctx context.Context, v model.Video, mode string) error {
	time.Sleep(40 * time.Millisecond)
	e.mu.Lock()
	e.events = append(e.events, "Play:"+v.ID)
	e.mu.Unlock()
	return e.FakeEngine.Play(ctx, v, mode)
}

func (e *orderedPlayEnqueueEngine) Enqueue(ctx context.Context, v model.Video) error {
	e.mu.Lock()
	e.events = append(e.events, "Enqueue:"+v.ID)
	e.mu.Unlock()
	return e.FakeEngine.Enqueue(ctx, v)
}

func runTeaCmdRecursive(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	switch m := msg.(type) {
	case tea.BatchMsg:
		var wg sync.WaitGroup
		for _, sub := range m {
			if sub == nil {
				continue
			}
			wg.Add(1)
			go func(c tea.Cmd) {
				defer wg.Done()
				runTeaCmdRecursive(t, c)
			}(sub)
		}
		wg.Wait()
	}
}

func TestPlayPlaylistTrackSerializesPlayBeforeEnqueue(t *testing.T) {
	eng := &orderedPlayEnqueueEngine{FakeEngine: player.NewFakeEngine()}
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()

	s.View = ViewPlaylist
	s.PlaylistVideos = []model.Video{
		{ID: "pl1", Title: "Track 1"},
		{ID: "pl2", Title: "Track 2"},
		{ID: "pl3", Title: "Track 3"},
	}
	s.PlaylistIdx = 0

	var cmd tea.Cmd
	_, cmd = s.PlayPlaylistTrack("auto")
	runTeaCmdRecursive(t, cmd)

	eng.mu.Lock()
	got := append([]string(nil), eng.events...)
	eng.mu.Unlock()
	want := []string{"Play:pl1", "Enqueue:pl2", "Enqueue:pl3"}
	if len(got) != len(want) {
		t.Fatalf("call order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("call order[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestHoverSelectionUpdatesPlaylistIdxInViewPlaylist(t *testing.T) {
	s := NewState(Dependencies{})
	defer s.Close()

	s.View = ViewPlaylist
	s.PlaylistVideos = []model.Video{
		{ID: "p1", Title: "Track 1"},
		{ID: "p2", Title: "Track 2"},
		{ID: "p3", Title: "Track 3"},
	}
	s.PlaylistIdx = 0
	s.SelectedIdx = 0

	if changed := s.HoverSelection(2); !changed {
		t.Fatal("expected HoverSelection(2) to return true")
	}
	if s.PlaylistIdx != 2 {
		t.Fatalf("PlaylistIdx = %d, want 2", s.PlaylistIdx)
	}
	if s.SelectedIdx != 0 {
		t.Fatalf("SelectedIdx = %d, want 0 (unchanged)", s.SelectedIdx)
	}
}
