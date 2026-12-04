package app

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/store"
)

func TestModalCoordinatorExclusiveModals(t *testing.T) {
	s := NewState(Dependencies{Engine: player.NewFakeEngine()})
	defer s.Close()

	s.OpenExclusiveModal(ModalHelp)
	if !s.ShowHelp || s.ActiveModal() != ModalHelp {
		t.Fatalf("expected ModalHelp active, got %v", s.ActiveModal())
	}

	s.OpenExclusiveModal(ModalSettings)
	if s.ShowHelp || !s.ShowSettings || s.ActiveModal() != ModalSettings {
		t.Fatalf("expected only ModalSettings active, help=%v settings=%v active=%v", s.ShowHelp, s.ShowSettings, s.ActiveModal())
	}

	s.OpenExclusiveModal(ModalPalette)
	if s.ShowSettings || !s.ShowPalette || s.ActiveModal() != ModalPalette {
		t.Fatalf("expected only ModalPalette active, settings=%v palette=%v active=%v", s.ShowSettings, s.ShowPalette, s.ActiveModal())
	}

	s.CloseAllModals()
	if s.ActiveModal() != ModalNone {
		t.Fatalf("expected ModalNone after CloseAllModals, got %v", s.ActiveModal())
	}
}

func TestFriendlyErrorClassification(t *testing.T) {
	s := NewState(Dependencies{})
	defer s.Close()
	s.SetLangPref("en")

	cases := []struct {
		err  error
		want string
	}{
		{&innertube.StatusError{StatusCode: http.StatusTooManyRequests}, s.Catalog().App.ErrRateLimited},
		{&innertube.StatusError{StatusCode: http.StatusNotFound}, s.Catalog().App.ErrUnavailable},
		{innertube.ErrNetwork, s.Catalog().App.ErrNetworkTimeout},
		{context.DeadlineExceeded, s.Catalog().App.ErrNetworkTimeout},
		{player.ErrNotConnected, s.Catalog().App.ErrMPVDisconnected},
	}
	for _, tc := range cases {
		if got := s.friendlyError(tc.err); got != tc.want {
			t.Fatalf("friendlyError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestCommandPaletteFilterExecuteAndM3UExport(t *testing.T) {
	tmpState := t.TempDir()
	t.Setenv("XDG_STATE_HOME", tmpState)
	ps := store.NewPlaylistStore(tmpState)
	pl, err := ps.Create("Rock Nacional")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_, _ = ps.ToggleVideo(pl.ID, model.Video{ID: "dQw4w9WgXcQ", Title: "Demo", Channel: "Ch"})

	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng, Playlists: ps})
	defer s.Close()
	s.SetLangPref("en")

	// Open Palette with ':'
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":")})
	if !s.ShowPalette {
		t.Fatal("expected ShowPalette=true after ':'")
	}

	// Filter to Export M3U command and execute with Enter
	for _, r := range "m3u" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	cmds := s.FilteredPaletteCommands()
	if len(cmds) == 0 || cmds[0].ID != "export_playlist_m3u" {
		t.Fatalf("expected export_playlist_m3u filtered first, got %+v", cmds)
	}

	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowPalette {
		t.Fatal("expected ShowPalette=false after Enter execution")
	}
	if !strings.Contains(s.Toast, ".m3u") {
		t.Fatalf("expected M3U export path toast, got %q", s.Toast)
	}
	expectedPath := tmpState + "/iutui/rock-nacional.m3u"
	if _, statErr := os.Stat(expectedPath); statErr != nil {
		// platform.ResolvePaths uses XDG_STATE_HOME/iutui on Linux; check toast path instead if OS differs.
		idx := strings.Index(s.Toast, "/")
		if idx < 0 {
			t.Fatalf("unexpected M3U toast path %q (%v)", s.Toast, statErr)
		}
		if _, err2 := os.Stat(s.Toast[idx:]); err2 != nil {
			t.Fatalf("expected exported M3U on disk: %v", err2)
		}
	}

	// Also verify executing mute from palette toggles engine mute.
	s, _ = s.OpenPalette()
	s, cmd := s.ExecutePaletteCommand("mute")
	runBatchCmds(t, s, cmd)
	if !s.PlayerStatus.Muted {
		t.Fatal("expected Mute command from palette to toggle PlayerStatus.Muted=true")
	}
}

func TestDirectYouTubeURLJumpFromSearch(t *testing.T) {
	ext := &fakeExtendedCatalog{
		FakeCatalog: &catalog.FakeCatalog{},
		playlistPages: map[string]catalog.PlaylistPage{
			"PLabc123456": {
				ID:     "PLabc123456",
				Title:  "Direct Playlist",
				Videos: []model.Video{{ID: "plv12345678", Title: "PL Track"}},
			},
		},
		channelTabs: map[string]catalog.ChannelPage{
			catalog.ChannelTabVideos: {
				ChannelID: "UC_CHAN",
				Title:     "@midudev",
				Videos:    []model.Video{{ID: "chv12345678", Title: "Channel Track"}},
			},
		},
	}

	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Catalog: ext, Engine: eng})
	defer s.Close()

	// 1. Video URL with ?t=1m30s -> PlayFrom 90s
	s.openSearchFocus(false)
	s.setSearchDraft("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1m30s", 51)
	s, cmd := s.SubmitSearch()
	runBatchCmds(t, s, cmd)
	foundPlayFrom := false
	for _, c := range eng.Calls() {
		if c.Method == "PlayFrom" && c.Video.ID == "dQw4w9WgXcQ" && c.Delta == 90 {
			foundPlayFrom = true
		}
	}
	if !foundPlayFrom {
		t.Fatalf("expected PlayFrom(dQw4w9WgXcQ, 90), calls=%+v", eng.Calls())
	}

	// 2. Playlist URL -> opens ViewPlaylist
	s.openSearchFocus(false)
	s.setSearchDraft("https://youtube.com/playlist?list=PLabc123456", 44)
	s, cmd = s.SubmitSearch()
	runBatchCmds(t, s, cmd)
	if s.View != ViewPlaylist || s.PlaylistID != "PLabc123456" {
		t.Fatalf("expected ViewPlaylist PLabc123456, got view=%v id=%q", s.View, s.PlaylistID)
	}

	// 3. Handle URL -> opens ViewChannel
	s.openSearchFocus(false)
	s.setSearchDraft("https://www.youtube.com/@midudev", 32)
	s, cmd = s.SubmitSearch()
	runBatchCmds(t, s, cmd)
	if s.View != ViewChannel {
		t.Fatalf("expected ViewChannel for @handle URL, got view=%v", s.View)
	}
}
