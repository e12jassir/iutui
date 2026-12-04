package app

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/store"
)

type fakeExtendedCatalog struct {
	*catalog.FakeCatalog
	lastFilter    catalog.SearchFilter
	searchPages   map[string]catalog.SearchPage
	channelTabs   map[string]catalog.ChannelPage
	channelConts  map[string]catalog.ChannelPage
	playlistPages map[string]catalog.PlaylistPage
	playlistConts map[string]catalog.PlaylistPage
}

func (f *fakeExtendedCatalog) SearchFiltered(_ context.Context, query string, filter catalog.SearchFilter, _ string) (catalog.SearchPage, error) {
	f.lastFilter = filter
	if p, ok := f.searchPages[query]; ok {
		return p, nil
	}
	res, err := f.FakeCatalog.Search(context.Background(), query)
	return catalog.SearchPage{Videos: res, Continuation: "SRCH_CONT_2"}, err
}

func (f *fakeExtendedCatalog) SearchContinue(_ context.Context, cont, _ string) (catalog.SearchPage, error) {
	if p, ok := f.searchPages[cont]; ok {
		return p, nil
	}
	return catalog.SearchPage{}, nil
}

func (f *fakeExtendedCatalog) ChannelTab(_ context.Context, _ model.Video, tab, _ string) (catalog.ChannelPage, error) {
	if p, ok := f.channelTabs[tab]; ok {
		return p, nil
	}
	return catalog.ChannelPage{}, nil
}

func (f *fakeExtendedCatalog) ChannelContinue(_ context.Context, cont, _ string) (catalog.ChannelPage, error) {
	if p, ok := f.channelConts[cont]; ok {
		return p, nil
	}
	return catalog.ChannelPage{}, nil
}

func (f *fakeExtendedCatalog) PlaylistVideos(_ context.Context, pid, _ string) (catalog.PlaylistPage, error) {
	if p, ok := f.playlistPages[pid]; ok {
		return p, nil
	}
	return catalog.PlaylistPage{}, nil
}

func (f *fakeExtendedCatalog) PlaylistContinue(_ context.Context, cont, _ string) (catalog.PlaylistPage, error) {
	if p, ok := f.playlistConts[cont]; ok {
		return p, nil
	}
	return catalog.PlaylistPage{}, nil
}

func TestSearchFiltersModalAndPagination(t *testing.T) {
	ext := &fakeExtendedCatalog{
		FakeCatalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{
				model.TabHome: {{ID: "h1", Title: "Home One", Duration: "03:00"}},
			},
		},
		searchPages: map[string]catalog.SearchPage{
			"linux": {
				Videos:       []model.Video{{ID: "s1", Title: "Linux Page 1", Duration: "05:00"}},
				Continuation: "SRCH_PAGE_2",
			},
			"SRCH_PAGE_2": {
				Videos: []model.Video{{ID: "s2", Title: "Linux Page 2", Duration: "06:00"}},
			},
		},
	}

	s := NewState(Dependencies{Catalog: ext, Engine: player.NewFakeEngine()})
	defer s.Close()
	s.SetLangPref("es")
	s.SearchQuery = "linux"
	s.View = ViewSearch

	// Open filter modal with '\'
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(`\`)})
	if !s.ShowSearchFilters {
		t.Fatal("expected ShowSearchFilters to be true")
	}

	// Row 0: cycle Sort twice ("relevance" -> "date" -> "views")
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	if s.SearchFilter.Sort != "views" {
		t.Fatalf("SearchFilter.Sort = %q, want \"views\"", s.SearchFilter.Sort)
	}

	// Row 1: UploadDate -> "today"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	if s.SearchFilter.UploadDate != "today" {
		t.Fatalf("SearchFilter.UploadDate = %q, want \"today\"", s.SearchFilter.UploadDate)
	}

	// Move to Apply (row 4) and apply filters
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	runBatchCmds(t, s, cmd)

	if s.ShowSearchFilters {
		t.Fatal("expected filter modal to close after Apply")
	}
	if ext.lastFilter.Sort != "views" || ext.lastFilter.UploadDate != "today" {
		t.Fatalf("unexpected filter sent to catalog: %+v", ext.lastFilter)
	}
	if len(s.SearchResults) != 1 || s.SearchResults[0].ID != "s1" || s.SearchContinuation != "SRCH_PAGE_2" {
		t.Fatalf("unexpected page 1 search results: %+v cont=%q", s.SearchResults, s.SearchContinuation)
	}

	// Load page 2 via 'N'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("N")})
	runBatchCmds(t, s, cmd)
	if len(s.SearchResults) != 2 || s.SearchResults[1].ID != "s2" {
		t.Fatalf("expected paginated search results [s1, s2], got %+v", s.SearchResults)
	}

	// Re-open filter modal and press 'r' to reset
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(`\`)})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if !s.SearchFilter.IsDefault() {
		t.Fatalf("expected reset SearchFilter, got %+v", s.SearchFilter)
	}
}

func TestChannelTabsAndPagination(t *testing.T) {
	ext := &fakeExtendedCatalog{
		FakeCatalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{
				model.TabHome: {{ID: "hv1", Title: "Video", Channel: "Canal Uno", ChannelID: "UC_UNO", Duration: "04:00"}},
			},
		},
		channelTabs: map[string]catalog.ChannelPage{
			catalog.ChannelTabVideos: {
				ChannelID:    "UC_UNO",
				Title:        "Canal Uno",
				Subscribers:  "500K suscriptores",
				Description:  "Bio del canal",
				Videos:       []model.Video{{ID: "cv1", Title: "Reciente 1", Duration: "04:00"}},
				Continuation: "CH_CONT_2",
			},
			catalog.ChannelTabPopular: {
				ChannelID:   "UC_UNO",
				Title:       "Canal Uno",
				Subscribers: "500K suscriptores",
				Videos:      []model.Video{{ID: "cp1", Title: "Popular 1", Duration: "12:00"}},
			},
		},
		channelConts: map[string]catalog.ChannelPage{
			"CH_CONT_2": {
				Videos: []model.Video{{ID: "cv2", Title: "Reciente 2", Duration: "08:00"}},
			},
		},
	}

	s := NewState(Dependencies{Catalog: ext, Engine: player.NewFakeEngine()})
	defer s.Close()
	s.Feeds[model.TabHome] = ext.FakeCatalog.Feeds[model.TabHome]

	// Press 'g' to open highlighted channel
	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")})
	runBatchCmds(t, s, cmd)
	if s.View != ViewChannel || s.ChannelSubscribers != "500K suscriptores" {
		t.Fatalf("unexpected channel view state: view=%v subs=%q", s.View, s.ChannelSubscribers)
	}
	if len(s.ChannelVideos) != 1 || s.ChannelVideos[0].ID != "cv1" {
		t.Fatalf("expected channel videos [cv1], got %+v", s.ChannelVideos)
	}

	// Paginate channel with 'N'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("N")})
	runBatchCmds(t, s, cmd)
	if len(s.ChannelVideos) != 2 || s.ChannelVideos[1].ID != "cv2" {
		t.Fatalf("expected channel videos [cv1, cv2], got %+v", s.ChannelVideos)
	}

	// Switch to Popular tab with ']'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	runBatchCmds(t, s, cmd)
	if s.ChannelTab != 1 || len(s.ChannelVideos) != 1 || s.ChannelVideos[0].ID != "cp1" {
		t.Fatalf("expected Popular tab videos [cp1], tab=%d videos=%+v", s.ChannelTab, s.ChannelVideos)
	}
}

func TestLocalAndYouTubePlaylistsFlow(t *testing.T) {
	ps := store.NewPlaylistStore(t.TempDir())
	ext := &fakeExtendedCatalog{
		FakeCatalog: &catalog.FakeCatalog{},
		playlistPages: map[string]catalog.PlaylistPage{
			"PLtest123": {
				ID:           "PLtest123",
				Title:        "Remote YT List",
				Videos:       []model.Video{{ID: "yt1", Title: "Remote One", Duration: "03:30"}},
				Continuation: "PL_CONT_2",
			},
		},
		playlistConts: map[string]catalog.PlaylistPage{
			"PL_CONT_2": {
				Videos: []model.Video{{ID: "yt2", Title: "Remote Two", Duration: "04:30"}},
			},
		},
	}

	s := NewState(Dependencies{Catalog: ext, Playlists: ps, Engine: player.NewFakeEngine()})
	defer s.Close()
	s.SetLangPref("es")
	v1 := model.Video{ID: "v1", Title: "Track Uno", Channel: "Artista", Duration: "03:00"}
	s.Feeds[model.TabHome] = []model.Video{v1}

	// Press 'E' to open Playlist modal
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	if !s.ShowPlaylistModal {
		t.Fatal("expected ShowPlaylistModal to open")
	}

	// Currently 0 local playlists -> index 0 is "+ Create new"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !s.PlaylistCreating {
		t.Fatal("expected PlaylistCreating mode")
	}
	for _, r := range "Favoritas" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowPlaylistModal || s.PlaylistCreating {
		t.Fatal("expected modal to close after creating playlist")
	}

	// Switch to Playlists tab and verify local playlist card appears
	s, _ = s.SwitchTab(model.TabPlaylists)
	items := s.VisibleItems()
	if len(items) != 1 || !IsLocalPlaylistID(items[0].ID) || items[0].Title != "Favoritas" {
		t.Fatalf("expected local playlist card in TabPlaylists, got %+v", items)
	}

	// Open local playlist into ViewPlaylist and remove track with 'x'
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.View != ViewPlaylist || !s.PlaylistIsLocal || len(s.PlaylistVideos) != 1 {
		t.Fatalf("expected ViewPlaylist with 1 video, view=%v local=%v videos=%+v", s.View, s.PlaylistIsLocal, s.PlaylistVideos)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if len(s.PlaylistVideos) != 0 {
		t.Fatalf("expected track removed from local playlist, got %+v", s.PlaylistVideos)
	}

	// Open a YouTube playlist card via OpenPlaylist + paginate with 'N'
	s, cmd := s.OpenPlaylist(model.Video{ID: "PLtest123", Title: "Remote YT List"})
	runBatchCmds(t, s, cmd)
	if s.PlaylistIsLocal || len(s.PlaylistVideos) != 1 || s.PlaylistVideos[0].ID != "yt1" {
		t.Fatalf("expected remote YT playlist [yt1], got %+v", s.PlaylistVideos)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("N")})
	runBatchCmds(t, s, cmd)
	if len(s.PlaylistVideos) != 2 || s.PlaylistVideos[1].ID != "yt2" {
		t.Fatalf("expected paginated YT playlist [yt1, yt2], got %+v", s.PlaylistVideos)
	}

	// Delete local playlist from TabPlaylists with 'X'
	s, _ = s.SwitchTab(model.TabPlaylists)
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("X")})
	if got := s.VisibleItems(); len(got) != 0 {
		t.Fatalf("expected local playlist deleted, got %+v", got)
	}
}

func TestProPlaybackMuteABLoopAndSleepTimer(t *testing.T) {
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng})
	defer s.Close()
	s.SetLangPref("es")
	eng.SetStatus(player.Status{
		IsRunning: true,
		Title:     "Song A",
		VideoID:   "songA",
		TimePos:   10,
		Duration:  120,
	})
	s.CurrentPlaying = model.Video{ID: "songA", Title: "Song A"}
	s.PlayerStatus = eng.Status()

	// 1. Toggle Mute with 'M'
	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("M")})
	runBatchCmds(t, s, cmd)
	if !s.PlayerStatus.Muted {
		t.Fatal("expected PlayerStatus.Muted=true after pressing M")
	}

	// 2. A-B Loop with 'K'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("K")})
	runBatchCmds(t, s, cmd)
	if !s.ABLoopASet || s.ABLoopA != 10 || s.ABLoopBSet {
		t.Fatalf("expected A=10 set without B, got ASet=%v A=%v BSet=%v", s.ABLoopASet, s.ABLoopA, s.ABLoopBSet)
	}
	// Reject B <= A+0.5
	s.PlayerStatus.TimePos = 10.2
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("K")})
	if s.ABLoopBSet || !strings.Contains(s.Toast, "B") {
		t.Fatalf("expected invalid B rejection toast, BSet=%v toast=%q", s.ABLoopBSet, s.Toast)
	}
	// Accept B > A+0.5
	s.PlayerStatus.TimePos = 35
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("K")})
	runBatchCmds(t, s, cmd)
	if !s.ABLoopBSet || s.ABLoopB != 35 {
		t.Fatalf("expected B=35 set, got BSet=%v B=%v", s.ABLoopBSet, s.ABLoopB)
	}
	// 3rd press clears A-B
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("K")})
	runBatchCmds(t, s, cmd)
	if s.ABLoopASet || s.ABLoopBSet {
		t.Fatalf("expected A-B loop cleared, got ASet=%v BSet=%v", s.ABLoopASet, s.ABLoopBSet)
	}

	// 3. Sleep Timer cycling with 'e' + expiration
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if s.SleepTimerMode != "15m" || s.SleepTimerRemainingLabel() == "" {
		t.Fatalf("expected 15m sleep timer, mode=%q label=%q", s.SleepTimerMode, s.SleepTimerRemainingLabel())
	}
	// Simulate immediate expiration on active seq
	s.SleepTimerEndsAt = time.Now().Add(-time.Second)
	s, cmd = s.Update(SleepTimerTickMsg{Seq: s.sleepTimerSeq})
	runBatchCmds(t, s, cmd)
	if s.SleepTimerMode != "" || !eng.Status().Paused {
		t.Fatalf("expected timed sleep timer to clear and pause engine, mode=%q paused=%v", s.SleepTimerMode, eng.Status().Paused)
	}

	// 4. End-of-track sleep timer mode triggers on track change
	eng.SetStatus(player.Status{IsRunning: true, Paused: false, Title: "Song A", VideoID: "songA", PlaylistPos: 0})
	s.PlayerStatus = eng.Status()
	s.lastPlaylistPos = 0
	s.CurrentPlaying = model.Video{ID: "songA", Title: "Song A"}
	for _, want := range []string{"15m", "30m", "60m", "track"} {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
		if s.SleepTimerMode != want {
			t.Fatalf("SleepTimerMode = %q, want %q", s.SleepTimerMode, want)
		}
	}
	s, cmd = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning:   true,
		Paused:      false,
		Title:       "Song B",
		VideoID:     "songB",
		PlaylistPos: 1,
	}})
	if batch, ok := cmd().(tea.BatchMsg); ok && len(batch) > 1 {
		for _, sub := range batch[1:] {
			if sub != nil {
				_ = sub()
			}
		}
	}
	if s.SleepTimerMode != "" || !eng.Status().Paused {
		t.Fatalf("expected end-of-track sleep timer to trigger pause on track change, mode=%q paused=%v", s.SleepTimerMode, eng.Status().Paused)
	}
}
