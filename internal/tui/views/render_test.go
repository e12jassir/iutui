package views

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/download"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
)

var update = flag.Bool("update", false, "update golden files")

func fixedVideos() []model.Video {
	return []model.Video{
		{
			ID:        "vid001",
			Title:     "Soda Stereo - De Música Ligera (En Vivo Estadio River)",
			Channel:   "Soda Stereo Oficial",
			Duration:  "05:18",
			Views:     "142M vistas",
			Published: "hace 5 años",
		},
		{
			ID:      "vid002",
			Title:   "Lofi Hip Hop Radio - Beats to Relax/Study to",
			Channel: "Lofi Girl",
			Views:   "38K viendo",
			IsLive:  true,
		},
		{
			ID:        "vid003",
			Title:     "Go Concurrency Patterns & Context Internals",
			Channel:   "GopherCon",
			Duration:  "42:10",
			Views:     "410K vistas",
			Published: "hace 1 año",
		},
		{
			ID:        "vid004",
			Title:     "Pink Floyd - Time (Pulse Live 1994 Remastered)",
			Channel:   "Pink Floyd",
			Duration:  "07:05",
			Views:     "89M vistas",
			Published: "hace 3 años",
		},
		{
			ID:        "vid005",
			Title:     "Linux Kernel Context Switching Deep Dive",
			Channel:   "Systems Lab",
			Duration:  "28:44",
			Views:     "125K vistas",
			Published: "hace 6 meses",
		},
		{
			ID:        "vid006",
			Title:     "Diomedes Díaz - Tú Eres La Reina (Clásico Vallenato)",
			Channel:   "Codiscos",
			Duration:  "04:52",
			Views:     "64M vistas",
			Published: "hace 8 años",
		},
	}
}

func newTestState(view app.ViewMode, w, h int) *app.State {
	s := app.NewState(app.Dependencies{AppVersion: "1.0.0"})
	s.SetLangPref("es")
	videos := fixedVideos()
	s.View = view
	s.ActiveTab = model.TabHome
	s.Focus = app.FocusMain
	s.Width = w
	s.Height = h
	s.Ready = true
	s.Feeds[model.TabHome] = videos
	s.SearchQuery = "soda stereo"
	s.SearchResults = videos[:4]
	s.SavedIDs["vid001"] = true
	s.SavedIDs["vid004"] = true
	s.HistoryIDs["vid003"] = true
	s.Subscriptions = []string{"Soda Stereo", "GopherCon", "Pink Floyd"}
	s.Queue = []model.Video{videos[3]}
	s.PlayerStatus = player.Status{
		Title:         videos[0].Title,
		TimePos:       125,
		Duration:      318,
		Paused:        false,
		Volume:        85,
		PlaylistCount: 1,
		IsRunning:     true,
	}
	s.Toast = "★ Guardado: Soda Stereo"
	return s
}

func assertBounds(t *testing.T, out string, maxW, maxH int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) > maxH {
		t.Fatalf("line count %d exceeds height %d", len(lines), maxH)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w > maxW {
			t.Errorf("line %d width %d exceeds max width %d: %q", i+1, w, maxW, line)
		}
	}
}

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	goldenPath := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(goldenPath, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", goldenPath, err)
		}
		return
	}
	wantBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s (run with -update to generate): %v", goldenPath, err)
	}
	want := string(wantBytes)
	if got != want {
		t.Errorf("golden mismatch for %s:\n--- GOT ---\n%s\n--- WANT ---\n%s", name, got, want)
	}
}

func TestRenderGoldenAndBounds(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	cases := []struct {
		name string
		view app.ViewMode
		w    int
		h    int
	}{
		{name: "home_80x24", view: app.ViewHome, w: 80, h: 24},
		{name: "search_80x24", view: app.ViewSearch, w: 80, h: 24},
		{name: "home_120x36", view: app.ViewHome, w: 120, h: 36},
		{name: "search_120x36", view: app.ViewSearch, w: 120, h: 36},
		{name: "home_156x45", view: app.ViewHome, w: 156, h: 45},
		{name: "search_156x45", view: app.ViewSearch, w: 156, h: 45},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestState(tc.view, tc.w, tc.h)
			defer s.Close()

			out := Render(s, th, tr)
			if out == "" {
				t.Fatal("rendered output is empty")
			}
			assertBounds(t, out, tc.w, tc.h)
			assertGolden(t, tc.name, out)
		})
	}
}

func TestRenderResponsiveSidebarRules(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("full_sidebar_at_140_home", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 36)
		defer s.Close()
		out := Render(s, th, tr)
		assertBounds(t, out, 140, 36)
		for _, want := range []string{"PRINCIPAL", "BIBLIOTECA", "SUSCRIPCIONES"} {
			if !strings.Contains(out, want) {
				t.Errorf("expected full sidebar section %q in output", want)
			}
		}
	})

	t.Run("full_sidebar_kept_in_search_at_156", func(t *testing.T) {
		s := newTestState(app.ViewSearch, 156, 45)
		defer s.Close()
		out := Render(s, th, tr)
		assertBounds(t, out, 156, 45)
		if !strings.Contains(out, "SUSCRIPCIONES") {
			t.Error("expected unified full sidebar to remain visible in ViewSearch at 156")
		}
		if !strings.Contains(out, "│") {
			t.Error("expected vertical divider between sidebar and main")
		}
	})

	t.Run("no_sidebar_under_100", func(t *testing.T) {
		s := newTestState(app.ViewHome, 80, 24)
		defer s.Close()
		out := Render(s, th, tr)
		assertBounds(t, out, 80, 24)
		if strings.Contains(out, "SUSCRIPCIONES") {
			t.Error("did not expect full sidebar under width 100")
		}
	})

	t.Run("mini_guide_uses_rounded_frame_without_colon_chip_hint", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "╰──────╯") || !strings.Contains(out, "╭─") {
			t.Fatalf("expected rounded border frame around active mini-guide tab at width 120, got:\n%s", out)
		}
		if strings.Contains(out, "[:]") {
			t.Fatalf("did not expect '[:]' hint clutter on chip bar, got:\n%s", out)
		}
	})
}

func TestRenderMinimumSizeGuard(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	cases := []struct {
		name string
		w, h int
	}{
		{name: "zero", w: 0, h: 0},
		{name: "narrow_79x24", w: 79, h: 24},
		{name: "short_80x23", w: 80, h: 23},
		{name: "tiny_40x12", w: 40, h: 12},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestState(app.ViewHome, tc.w, tc.h)
			defer s.Close()

			out := Render(s, th, tr)
			if tc.w > 0 && tc.h > 0 {
				assertBounds(t, out, tc.w, tc.h)
				if !strings.Contains(out, "80x24") {
					t.Errorf("expected minimum size message mentioning 80x24, got:\n%s", out)
				}
			}
		})
	}
}

func TestRenderHelpModalAndNilSafety(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("help_overlay", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowHelp = true

		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "Atajos de teclado") {
			t.Error("expected help modal title in output")
		}
	})

	t.Run("nil_state", func(t *testing.T) {
		if got := Render(nil, th, tr); got != "" {
			t.Errorf("expected empty string for nil state, got %q", got)
		}
	})

	t.Run("nil_renderer_fallback", func(t *testing.T) {
		s := newTestState(app.ViewHome, 80, 24)
		defer s.Close()
		out := Render(s, th, nil)
		assertBounds(t, out, 80, 24)
		if !strings.Contains(out, "vid001") {
			t.Error("expected fallback TextRenderer to render video ID")
		}
	})
}

func TestRenderCollapsiblePlayerBarAndToastFallback(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.PlayerStatus = player.Status{IsRunning: false}
	s.PlayLoading = false
	s.Toast = "★ Guardado: Soda Stereo"

	out := Render(s, th, tr)
	assertBounds(t, out, 120, 36)
	if strings.Contains(out, "Reproductor (mpv IPC") {
		t.Fatalf("expected collapsed bottom player panel to be omitted when idle, got:\n%s", out)
	}
	if !strings.Contains(out, "Guardado: Soda Stereo") {
		t.Fatalf("expected toast to be visible on chip bar when player bar collapsed, got:\n%s", out)
	}
}

func TestRenderLoadingAnimations(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("home_sync_animation", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.PlayerStatus = player.Status{IsRunning: false}
		s.Feeds[model.TabHome] = nil
		s.Syncing = true
		s.AnimFrame = 0
		out0 := Render(s, th, tr)
		assertBounds(t, out0, 120, 36)
		if !strings.Contains(out0, "Cargando videos...") {
			t.Fatalf("expected loading spinner title in home sync, got:\n%s", out0)
		}
		if strings.Contains(out0, "━━●━━") {
			t.Fatalf("expected no bouncing wave bar in home sync, got:\n%s", out0)
		}
		if !strings.Contains(out0, "⠋") {
			t.Fatalf("expected animated top spinner ⠋, got:\n%s", out0)
		}

		s.AnimFrame = 3
		out3 := Render(s, th, tr)
		assertBounds(t, out3, 120, 36)
		if out0 == out3 {
			t.Fatal("expected Syncing output to change across AnimFrame 0 vs 3")
		}
	})

	t.Run("search_pending_animation", func(t *testing.T) {
		s := newTestState(app.ViewSearch, 120, 36)
		defer s.Close()
		s.PlayerStatus = player.Status{IsRunning: false}
		s.SearchResults = nil
		s.SearchPending = true
		s.AnimFrame = 0
		out0 := Render(s, th, tr)
		assertBounds(t, out0, 120, 36)
		if !strings.Contains(out0, "Buscando") {
			t.Fatalf("expected loading spinner title in search pending, got:\n%s", out0)
		}
		if strings.Contains(out0, "━━●━━") {
			t.Fatalf("expected no bouncing wave bar in search pending, got:\n%s", out0)
		}

		s.AnimFrame = 3
		out3 := Render(s, th, tr)
		if out0 == out3 {
			t.Fatal("expected SearchPending output to change across AnimFrame 0 vs 3")
		}
	})

	t.Run("play_loading_player_bar", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.PlayerStatus = player.Status{IsRunning: false}
		s.PlayLoading = true
		s.PlayLoadingTitle = "Soda Stereo - De Música Ligera"
		s.AnimFrame = 0
		out0 := Render(s, th, tr)
		assertBounds(t, out0, 120, 36)
		if !strings.Contains(out0, "Abriendo en mpv: Soda Stereo") || !strings.Contains(out0, "Abriendo...") {
			t.Fatalf("expected instant PlayLoading player bar text, got:\n%s", out0)
		}

		s.AnimFrame = 3
		out3 := Render(s, th, tr)
		if out0 == out3 {
			t.Fatal("expected PlayLoading player bar output to change across AnimFrame 0 vs 3")
		}
	})
}

func TestRenderStillWatchingAndSettingsAutoplay(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("still_watching_overlay", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowStillWatching = true
		s.AutoplayTracksSinceInput = 8
		s.PlayerStatus = player.Status{
			IsRunning: true,
			Paused:    true,
			VideoID:   "abcDEF12345",
			Title:     "Soda Stereo - Signos",
			TimePos:   84,
			Duration:  255,
		}
		s.CurrentPlaying = model.Video{ID: "abcDEF12345", Title: "Soda Stereo - Signos", Channel: "Soda Stereo"}
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		for _, want := range []string{"¿Todavía estás viendo?", "8 pistas", "Signos", "Soda Stereo", "01:24", "04:15", "▶ Continuar", "⏸ Mantener en pausa"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in Still Watching overlay, got:\n%s", want, out)
			}
		}
		// Compact fallback on zoomed fullscreen terminal
		s.Width, s.Height = 44, 14
		s.ShowLyrics = true
		s.LyricsFullscreen = true
		outCompact := Render(s, th, tr)
		assertBounds(t, outCompact, 44, 14)
		if !strings.Contains(outCompact, "▶ Continuar") {
			t.Fatalf("expected compact Still Watching button in output, got:\n%s", outCompact)
		}
	})

	t.Run("settings_and_help_autoplay", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowSettings = true
		s.Autoplay = true
		outOn := Render(s, th, tr)
		assertBounds(t, outOn, 120, 36)
		if !strings.Contains(outOn, "Autoplay [A]") || !strings.Contains(outOn, "ACTIVADO") {
			t.Fatalf("expected Autoplay [A] ACTIVADO in settings overlay, got:\n%s", outOn)
		}
		s.Autoplay = false
		outOff := Render(s, th, tr)
		if !strings.Contains(outOff, "DESACTIVADO") {
			t.Fatalf("expected DESACTIVADO in settings overlay, got:\n%s", outOff)
		}

		s.ShowSettings = false
		s.ShowHelp = true
		outHelp := Render(s, th, tr)
		assertBounds(t, outHelp, 120, 36)
		if !strings.Contains(outHelp, "Activar/desactivar Autoplay") {
			t.Fatalf("expected Autoplay shortcut in help overlay, got:\n%s", outHelp)
		}
	})
}

func TestRenderChannelChaptersLyricsAndThemes(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("channel_view_and_loading", func(t *testing.T) {
		s := newTestState(app.ViewChannel, 120, 36)
		defer s.Close()
		s.ChannelTitle = "Soda Stereo"
		s.ChannelVideos = fixedVideos()[:2]
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "Canal: Soda Stereo") || !strings.Contains(out, "De Música Ligera") {
			t.Fatalf("expected channel title and videos in output, got:\n%s", out)
		}

		s.ChannelVideos = nil
		s.ChannelPending = true
		outLoad := Render(s, th, tr)
		assertBounds(t, outLoad, 120, 36)
		if !strings.Contains(outLoad, "Cargando canal...") {
			t.Fatalf("expected channel loading box, got:\n%s", outLoad)
		}
	})

	t.Run("chapters_overlay", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowChapters = true
		s.Chapters = []player.Chapter{
			{Title: "Intro acústica", Time: 0},
			{Title: "Solo de guitarra", Time: 135},
		}
		s.ChapterIdx = 1
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "Capítulos del video") || !strings.Contains(out, "▶ 02:15  Solo de guitarra") {
			t.Fatalf("expected active chapter highlight, got:\n%s", out)
		}
	})

	t.Run("lyrics_panel_and_overlay_synced_line", func(t *testing.T) {
		for _, w := range []int{120, 88} {
			s := newTestState(app.ViewHome, w, 36)
			s.ShowLyrics = true
			s.LyricsTrack = "De Música Ligera"
			s.PlayerStatus.TimePos = 15
			s.Lyrics = lyrics.TrackLyrics{
				TrackName:  "De Música Ligera",
				ArtistName: "Soda Stereo",
				Synced: []lyrics.Line{
					{Time: 5, Text: "Ella durmió"},
					{Time: 12, Text: "Al calor de las masas"},
					{Time: 22, Text: "Y yo desperté"},
				},
			}
			out := Render(s, th, tr)
			s.Close()
			assertBounds(t, out, w, 36)
			if !strings.Contains(out, "Letras") || !strings.Contains(out, "▶ Al calor de las masas") {
				t.Fatalf("width=%d expected active synced lyric line, got:\n%s", w, out)
			}
		}
	})

	t.Run("catppuccin_and_no_color_bounds", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ThemeName = "catppuccin"
		outCat := Render(s, th, tr)
		assertBounds(t, outCat, 120, 36)

		s.ThemeName = "terminal"
		outTerminal := Render(s, th, tr)
		assertBounds(t, outTerminal, 120, 36)

		s.ShowSettings = true
		outSettings := Render(s, th, tr)
		assertBounds(t, outSettings, 120, 36)
		for _, want := range []string{"APARIENCIA & TERMINAL", "Tema interfaz", "terminal (Nativo)", "REPRODUCCIÓN & CONSUMO"} {
			if !strings.Contains(outSettings, want) {
				t.Fatalf("expected %q in upgraded settings overlay, got:\n%s", want, outSettings)
			}
		}
		s.ShowSettings = false

		t.Setenv("NO_COLOR", "1")
		outNoColor := Render(s, th, tr)
		assertBounds(t, outNoColor, 120, 36)
	})

	t.Run("lyrics_word_wrap_and_plain_scroll", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowLyrics = true
		s.LyricsTrack = "Wrap Test"
		s.PlayerStatus.TimePos = 10
		s.PlayerStatus.Duration = 100
		longVerse := "Esta noche vamos a cantar toda la cancion completa sin cortarse"
		s.Lyrics = lyrics.TrackLyrics{
			TrackName:  "Track",
			ArtistName: "Artist",
			Synced: []lyrics.Line{
				{Time: 5, Text: longVerse},
				{Time: 25, Text: "Siguiente estrofa"},
			},
		}
		outSynced := Render(s, th, tr)
		assertBounds(t, outSynced, 120, 36)
		for _, part := range []string{
			"▶ Esta noche vamos a cantar toda",
			"la cancion completa sin",
			"  cortarse",
			"Siguiente estrofa",
		} {
			if !strings.Contains(outSynced, part) {
				t.Fatalf("expected long synced lyric to word-wrap cleanly (missing %q), got:\n%s", part, outSynced)
			}
		}

		var plain []string
		for i := 1; i <= 35; i++ {
			plain = append(plain, fmt.Sprintf("Verso plain numero %02d con palabras completas", i))
		}
		s.Lyrics = lyrics.TrackLyrics{TrackName: "Track", ArtistName: "Artist", Plain: plain}
		s.PlayerStatus.TimePos = 98
		outPlain := Render(s, th, tr)
		assertBounds(t, outPlain, 120, 36)
		if !strings.Contains(outPlain, "Verso plain numero 35") {
			t.Fatalf("expected plain lyrics near end of track to auto-scroll to line 35, got:\n%s", outPlain)
		}
	})

	t.Run("lyrics_offset_shifts_active_line_cleanly", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowLyrics = true
		s.LyricsTrack = "De Música Ligera"
		s.PlayerStatus.TimePos = 15
		s.LyricsOffset = 8.0
		s.Lyrics = lyrics.TrackLyrics{
			TrackName:  "De Música Ligera",
			ArtistName: "Soda Stereo",
			Source:     lyrics.SourceLRCLib,
			Synced: []lyrics.Line{
				{Time: 5, Text: "Ella durmió"},
				{Time: 12, Text: "Al calor de las masas"},
				{Time: 22, Text: "Y yo desperté"},
			},
		}
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "▶ Y yo desperté") {
			t.Fatalf("expected active lyric shifted to '▶ Y yo desperté' with +8.0s offset, got:\n%s", out)
		}
		if strings.Contains(out, "LRCLib") || strings.Contains(out, "[z/Z] Sync") {
			t.Fatalf("expected clean lyrics panel without source badge or bottom hint, got:\n%s", out)
		}
	})

	t.Run("lyrics_fullscreen_zen_mode_and_instrumental_break", func(t *testing.T) {
		for _, dim := range [][2]int{{180, 42}, {140, 40}, {80, 24}, {48, 14}} {
			s := newTestState(app.ViewHome, dim[0], dim[1])
			s.ShowLyrics = true
			s.LyricsFullscreen = true
			s.LyricsVideoID = "dQw4w9WgXcQ"
			s.LyricsTrack = "De Música Ligera"
			s.AudioProfile = "punch"
			s.Queue = []model.Video{{ID: "next1234567", Title: "Persiana Americana"}}
			s.PlayerStatus.IsRunning = true
			s.PlayerStatus.Volume = 85
			s.PlayerStatus.TimePos = 18
			s.PlayerStatus.Duration = 212
			s.Lyrics = lyrics.TrackLyrics{
				TrackName:  "De Música Ligera",
				ArtistName: "Soda Stereo",
				Source:     lyrics.SourceLRCLib,
				Synced: []lyrics.Line{
					{Time: 5, EndTime: 15, Text: "Ella durmió"},
					{Time: 35, Text: "Al calor de las masas"},
				},
			}
			out := Render(s, th, tr)
			assertBounds(t, out, dim[0], dim[1])
			if !strings.Contains(out, "De Música Ligera") {
				t.Fatalf("%dx%d missing header in fullscreen lyrics (or hit too-small screen):\n%s", dim[0], dim[1], out)
			}
			// At t=18s after EndTime=15s with next verse at 35s, countdown "♪  ·  ·  ·  0:17" must render.
			if !strings.Contains(out, "♪  ·  ·  ·  0:17") {
				t.Fatalf("%dx%d expected instrumental break countdown '♪  ·  ·  ·  0:17' during gap:\n%s", dim[0], dim[1], out)
			}
			// Keep Zen canvas strictly clean: no noisy key-hint footer or audio-profile badge.
			if strings.Contains(out, "punch") || strings.Contains(out, "Espacio pausa") {
				t.Fatalf("%dx%d fullscreen zen leaked clutter badge/footer:\n%s", dim[0], dim[1], out)
			}
			// Must NOT render sidebar chrome ("Suscripciones") in fullscreen zen mode.
			if strings.Contains(out, "Suscripciones") {
				t.Fatalf("%dx%d fullscreen lyrics leaked sidebar chrome:\n%s", dim[0], dim[1], out)
			}
			// Interactive verse cursor must highlight target timestamp cleanly.
			s.LyricsCursor = 1
			outCursor := Render(s, th, tr)
			s.Close()
			assertBounds(t, outCursor, dim[0], dim[1])
			if !strings.Contains(outCursor, "▸ [00:35]") {
				t.Fatalf("%dx%d expected interactive verse cursor timestamp:\n%s", dim[0], dim[1], outCursor)
			}
		}
	})
}

func TestRenderBrandVersionAndNoItemCounter(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	s := newTestState(app.ViewHome, 156, 45)
	defer s.Close()
	s.AppVersion = "0.4.6"

	outHome := Render(s, th, tr)
	assertBounds(t, outHome, 156, 45)
	if !strings.Contains(outHome, "iutui · v0.4.6") {
		t.Fatalf("expected version badge 'iutui · v0.4.6' in wide top bar, got:\n%s", outHome)
	}
	if strings.Contains(outHome, "· tui") {
		t.Fatalf("unexpected legacy '· tui' label in top bar, got:\n%s", outHome)
	}
	if strings.Contains(outHome, "(1/6)") || strings.Contains(outHome, "(1/") {
		t.Fatalf("expected Home panel title without item counter, got:\n%s", outHome)
	}

	s.View = app.ViewSearch
	outSearch := Render(s, th, tr)
	assertBounds(t, outSearch, 156, 45)
	if !strings.Contains(outSearch, "Búsqueda: soda stereo") {
		t.Fatalf("expected clean search panel title, got:\n%s", outSearch)
	}
	if strings.Contains(outSearch, "(1/4)") {
		t.Fatalf("expected Search panel title without item counter, got:\n%s", outSearch)
	}
}

func TestRenderPhase2Features(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("search_suggestions_strip_only_when_focused", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 42)
		defer s.Close()
		s.SearchSuggestions = []string{"pink floyd live", "pink floyd pulse"}
		s.SearchDraft = "pink"
		s.SuggestIdx = 0

		s.Focus = app.FocusMain
		outUnfocused := Render(s, th, tr)
		assertBounds(t, outUnfocused, 140, 42)
		if strings.Contains(outUnfocused, "pink floyd live") {
			t.Fatalf("did not expect suggestions strip when FocusMain, got:\n%s", outUnfocused)
		}

		s.Focus = app.FocusSearch
		outFocused := Render(s, th, tr)
		assertBounds(t, outFocused, 140, 42)
		if !strings.Contains(outFocused, "Sugerencias") || !strings.Contains(outFocused, "pink floyd live") {
			t.Fatalf("expected suggestions strip when FocusSearch, got:\n%s", outFocused)
		}

		s.SearchDraft = ""
		outEmpty := Render(s, th, tr)
		assertBounds(t, outEmpty, 140, 42)
		if !strings.Contains(outEmpty, "Sugerencias") || !strings.Contains(outEmpty, "pink floyd live") {
			t.Fatalf("expected search history/suggestions dropdown visible when FocusSearch and SearchDraft empty, got:\n%s", outEmpty)
		}
	})

	t.Run("queue_overlay_empty_and_populated", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowQueue = true

		outEmpty := Render(s, th, tr)
		assertBounds(t, outEmpty, 120, 36)
		if !strings.Contains(outEmpty, "Cola · Mix (0)") || !strings.Contains(outEmpty, "Cola vacía") {
			t.Fatalf("expected empty docked queue drawer message, got:\n%s", outEmpty)
		}

		s.MPVPlaylist = []player.PlaylistItem{
			{Index: 0, Title: "First Track", Current: true},
			{Index: 1, Title: "Second Track"},
		}
		s.QueueIdx = 1
		outPop := Render(s, th, tr)
		assertBounds(t, outPop, 120, 36)
		if !strings.Contains(outPop, "Cola · Mix (2)") || !strings.Contains(outPop, "First Track") || !strings.Contains(outPop, "Second Track") {
			t.Fatalf("expected populated docked queue drawer items, got:\n%s", outPop)
		}

		// Narrow terminal falls back to centered overlay modal.
		s.Width, s.Height = 80, 24
		outModal := Render(s, th, tr)
		assertBounds(t, outModal, 80, 24)
		if !strings.Contains(outModal, "Cola de reproducción (2)") || !strings.Contains(outModal, "First Track") {
			t.Fatalf("expected narrow modal fallback, got:\n%s", outModal)
		}
	})

	t.Run("player_speed_and_loop_badges", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.PlayerStatus = player.Status{
			IsRunning: true,
			Title:     "Soda Stereo - De Música Ligera",
			Volume:    75,
			Speed:     1.25,
			LoopFile:  true,
		}
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "1.25x") || !strings.Contains(out, "󰑖") {
			t.Fatalf("expected speed '1.25x' and loop '󰑖' in player bar title, got:\n%s", out)
		}
	})

	t.Run("download_progress_badge_on_card", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 42)
		defer s.Close()
		s.DownloadProgress["vid003"] = download.Item{
			Video:    model.Video{ID: "vid003"},
			Status:   download.StatusDownloading,
			Progress: 62,
			Speed:    "3.1MiB/s",
		}
		out := Render(s, th, tr)
		assertBounds(t, out, 140, 42)
		if !strings.Contains(out, "62%") || !strings.Contains(out, "3.1MiB/s") {
			t.Fatalf("expected live download progress badge '62%% · 3.1MiB/s' on card, got:\n%s", out)
		}
	})

	t.Run("help_overlay_phase2_shortcuts", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowHelp = true
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		for _, want := range []string{"Ver Cola", "Velocidad", "Repetir pista", "Me gusta"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in help overlay, got:\n%s", want, out)
			}
		}
	})
}

func TestRenderSearchCursorAndWindowing(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()
	pal := resolveRenderPalette("youtube-dark")

	t.Run("empty_draft_placeholder_and_query_hint", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.Focus = app.FocusSearch
		s.SearchQuery = ""
		s.SearchDraft = ""

		outPlaceholder := Render(s, th, tr)
		assertBounds(t, outPlaceholder, 120, 36)
		if !strings.Contains(outPlaceholder, "Buscar en YouTube...") || !strings.Contains(outPlaceholder, "█") {
			t.Fatalf("expected empty search placeholder and cursor, got:\n%s", outPlaceholder)
		}

		s.SearchQuery = "soda stereo"
		outHint := Render(s, th, tr)
		assertBounds(t, outHint, 120, 36)
		if !strings.Contains(outHint, "█") || !strings.Contains(outHint, "soda stereo") {
			t.Fatalf("expected cursor + dimmed query hint, got:\n%s", outHint)
		}
	})

	t.Run("cursor_end_start_and_middle_highlight", func(t *testing.T) {
		prevProfile := lipgloss.ColorProfile()
		lipgloss.SetColorProfile(0)
		defer lipgloss.SetColorProfile(prevProfile)

		lineEnd := renderSearchInputLine("pink floyd", 10, 40, pal, i18n.For("es").Views)
		if !strings.Contains(lineEnd, "pink floyd█") {
			t.Fatalf("expected block cursor at end, got %q", lineEnd)
		}

		lineStart := renderSearchInputLine("pink floyd", 0, 40, pal, i18n.For("es").Views)
		if strings.Contains(lineStart, "█") {
			t.Fatalf("did not expect trailing block cursor when cursor=0, got %q", lineStart)
		}
		if (!strings.Contains(lineStart, ";7;") && !strings.Contains(lineStart, "[7;")) || !strings.Contains(lineStart, "mp\x1b[0m") {
			t.Fatalf("expected reverse-video highlight on first rune 'p' when cursor=0, got %q", lineStart)
		}

		lineMid := renderSearchInputLine("pink floyd", 4, 40, pal, i18n.For("es").Views)
		if strings.Contains(lineMid, "█") {
			t.Fatalf("did not expect trailing block cursor when cursor=4, got %q", lineMid)
		}
		if (!strings.Contains(lineMid, ";7;") && !strings.Contains(lineMid, "[7;")) || !strings.Contains(lineMid, "m \x1b[0m") {
			t.Fatalf("expected reverse-video highlight on space at index 4, got %q", lineMid)
		}
	})

	t.Run("long_draft_horizontal_windowing", func(t *testing.T) {
		longDraft := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
		avail := 24

		lineStart := renderSearchInputLine(longDraft, 2, avail, pal, i18n.For("es").Views)
		if w := lipgloss.Width(lineStart); w > avail {
			t.Fatalf("start window width %d > %d", w, avail)
		}
		if !strings.Contains(lineStart, "012") || !strings.Contains(lineStart, "…") {
			t.Fatalf("expected prefix window with trailing ellipsis, got %q", lineStart)
		}

		lineMid := renderSearchInputLine(longDraft, 30, avail, pal, i18n.For("es").Views)
		if w := lipgloss.Width(lineMid); w > avail {
			t.Fatalf("mid window width %d > %d", w, avail)
		}
		if !strings.Contains(lineMid, string(longDraft[30])) || strings.Count(lineMid, "…") != 2 {
			t.Fatalf("expected mid window around rune %q with both ellipses, got %q", string(longDraft[30]), lineMid)
		}

		lineEnd := renderSearchInputLine(longDraft, len([]rune(longDraft)), avail, pal, i18n.For("es").Views)
		if w := lipgloss.Width(lineEnd); w > avail {
			t.Fatalf("end window width %d > %d", w, avail)
		}
		if !strings.Contains(lineEnd, "…") || !strings.Contains(lineEnd, "XYZ█") {
			t.Fatalf("expected tail window with leading ellipsis and block cursor, got %q", lineEnd)
		}

		s := newTestState(app.ViewHome, 80, 24)
		defer s.Close()
		s.Focus = app.FocusSearch
		s.SearchDraft = "pink floyd"
		s.SearchCursor = 4
		out := Render(s, th, tr)
		assertBounds(t, out, 80, 24)
	})
}

func TestRenderSettingsStudioOverlay(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	for _, sz := range [][2]int{{80, 24}, {120, 36}, {156, 45}} {
		s := newTestState(app.ViewHome, sz[0], sz[1])
		s.ShowSettings = true
		out := Render(s, th, tr)
		s.Close()
		assertBounds(t, out, sz[0], sz[1])
		for _, want := range []string{"Configuración", "◆", "1/18", "ⓘ", "[?] Atajos"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%dx%d: expected %q in settings studio overlay, got:\n%s", sz[0], sz[1], want, out)
			}
		}
	}

	t.Run("scrolled_to_cookies_shows_desc_and_indicator", func(t *testing.T) {
		for _, sz := range [][2]int{{80, 24}, {120, 36}} {
			s := newTestState(app.ViewHome, sz[0], sz[1])
			s.ShowSettings = true
			s.SettingsIdx = app.SettingIdxCookies
			out := Render(s, th, tr)
			s.Close()
			assertBounds(t, out, sz[0], sz[1])
			for _, want := range []string{"Cookies navegador", "18/18", "Usa cookies de Zen/Firefox"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%dx%d: expected %q in scrolled settings overlay, got:\n%s", sz[0], sz[1], want, out)
				}
			}
			if sz[1] == 24 && !strings.Contains(out, "↑") {
				t.Fatalf("80x24: expected scroll-up indicator ↑ when scrolled to bottom, got:\n%s", out)
			}
		}
	})
}

func TestRenderHelpStudioOverlay(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("wide_two_column_mode", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.AppVersion = "0.4.6"
		s.ShowHelp = true
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		for _, want := range []string{
			"Atajos de teclado",
			"v0.4.6",
			"│",
			"[S] Configuración",
			"NAVEGACIÓN & VISTAS",
			"BIBLIOTECA & COLA",
			"REPRODUCCIÓN (MPV)",
			"SISTEMA & AJUSTES",
			"Activar/desactivar Autoplay",
			"SponsorBlock · Cambiar tema",
			"Ver Cola",
			"Velocidad",
			"Repetir pista",
			"Me gusta",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in 2-column help overlay, got:\n%s", want, out)
			}
		}
		helpOnly := renderHelpOverlay(s, 120, 36, th, resolveRenderPalette(s.ThemeName))
		if strings.Contains(helpOnly, "…") {
			t.Fatalf("expected zero ellipsis truncation in wide 120x36 help overlay, got:\n%s", helpOnly)
		}
	})

	t.Run("compact_single_column_80x24", func(t *testing.T) {
		s := newTestState(app.ViewHome, 80, 24)
		defer s.Close()
		s.ShowHelp = true
		out := Render(s, th, tr)
		assertBounds(t, out, 80, 24)
		for _, want := range []string{"Atajos de teclado", "[S] Configuración", "NAVEGACIÓN & VISTAS"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in compact help overlay, got:\n%s", want, out)
			}
		}
	})
}

func TestRenderPlayerBarLikeAndSaveButtons(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()
	pal := resolveRenderPalette("youtube-dark")

	prevProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0)
	defer lipgloss.SetColorProfile(prevProfile)

	accentLike := lipgloss.NewStyle().Foreground(lipgloss.Color("#1DB954")).Bold(true).Render("󰋑")
	plainLike := lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render("󰋕")
	accentSave := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("󰥔")
	plainSave := lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render("󰥔")

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.CurrentPlaying = fixedVideos()[1] // vid002 (neither liked nor saved in newTestState)

	outUnliked := Render(s, th, tr)
	assertBounds(t, outUnliked, 120, 36)
	if !strings.Contains(outUnliked, plainLike+"  "+plainSave) {
		t.Fatalf("expected unliked player bar to render Nerd Font 󰋕  󰥔 with ctrlBtn style, got:\n%s", outUnliked)
	}
	if strings.Contains(outUnliked, accentLike) {
		t.Fatalf("did not expect accent like styling when CurrentPlaying is not in LikedIDs")
	}

	s.LikedIDs[s.CurrentPlaying.ID] = true
	outLiked := Render(s, th, tr)
	assertBounds(t, outLiked, 120, 36)
	if !strings.Contains(outLiked, accentLike) {
		t.Fatalf("expected 󰋑 to use spotify green style when CurrentPlaying.ID is in LikedIDs, got:\n%s", outLiked)
	}
	if !strings.Contains(outLiked, plainSave) {
		t.Fatalf("expected 󰥔 to remain ctrlBtn style when CurrentPlaying.ID is not in SavedIDs")
	}

	s.SavedIDs[s.CurrentPlaying.ID] = true
	outBoth := Render(s, th, tr)
	assertBounds(t, outBoth, 120, 36)
	if !strings.Contains(outBoth, accentLike) || !strings.Contains(outBoth, accentSave) {
		t.Fatalf("expected both 󰋑 and 󰥔 to use active styles when liked & saved")
	}
}

func TestRenderPlayerBarNoBlinkingYouTubeAndNerdFontControls(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.Feeds[model.TabHome] = []model.Video{
		{ID: "vidYT000001", Title: "Signos", Channel: "YouTube"},
	}
	s.Feeds[model.TabMusic] = []model.Video{
		{ID: "vidYT000001", Title: "Signos", Channel: ""},
	}
	s.CurrentPlaying = model.Video{ID: "vidYT000001", Title: "Signos", Channel: "YouTube"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Signos", TimePos: 40, Duration: 317, Volume: 80}

	out := Render(s, th, tr)
	assertBounds(t, out, 120, 36)
	if strings.Contains(out, "· YouTube") {
		t.Fatalf("expected generic '· YouTube' suppressed on player bar, got:\n%s", out)
	}
	if !strings.Contains(out, "󰂚 Sub") || !strings.Contains(out, "󰒮  󰑟  󰏤  󰈑  󰒭") {
		t.Fatalf("expected Nerd Font Studio player controls, got:\n%s", out)
	}
}

func TestRenderDockedQueueSidePanelWithCoverArt(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	for _, dims := range [][2]int{{120, 36}, {156, 45}} {
		s := newTestState(app.ViewHome, dims[0], dims[1])
		s.ShowQueue = true
		s.QueueIdx = 1
		s.MPVPlaylist = []player.PlaylistItem{
			{Index: 0, VideoID: "abcDEF12345", Title: "Signos", Artist: "Soda Stereo", Duration: "05:17", Current: true},
			{Index: 1, VideoID: "xyzUVW67890", Title: "Adiós", Artist: "Gustavo Cerati", Duration: "03:56"},
		}
		out := Render(s, th, tr)
		s.Close()
		assertBounds(t, out, dims[0], dims[1])
		if !strings.Contains(out, "󰲸 Cola · Mix (2)") || !strings.Contains(out, "Gustavo Cerati") || !strings.Contains(out, "03:56") {
			t.Fatalf("expected docked Queue/Mix panel with cover metadata at %dx%d, got:\n%s", dims[0], dims[1], out)
		}
		if strings.Contains(out, "╭Cola") {
			t.Fatalf("did not expect duplicate '╭Cola' border title above 'Cola · Mix', got:\n%s", out)
		}
	}

	// Verify played / playing / up-next hierarchy, Up Next divider, no "--:--" spam, and scrollbar.
	sLong := newTestState(app.ViewHome, 140, 32)
	defer sLong.Close()
	sLong.ShowQueue = true
	sLong.ThemeName = "terminal"
	sLong.QueueIdx = 2
	for i := 0; i < 12; i++ {
		dur := "04:20"
		if i == 2 {
			dur = ""
		}
		sLong.MPVPlaylist = append(sLong.MPVPlaylist, player.PlaylistItem{
			Index:    i,
			VideoID:  fmt.Sprintf("vallenato%02d", i),
			Title:    fmt.Sprintf("Diomedes Díaz - Canción %02d", i+1),
			Artist:   "Diomedes Díaz Oficial",
			Duration: dur,
			Current:  i == 1,
		})
	}
	outLong := Render(sLong, th, tr)
	assertBounds(t, outLong, 140, 32)
	for _, want := range []string{"Canción 01", "Escuchada", "Sonando", "A continuación", "Siguiente", "┃"} {
		if !strings.Contains(outLong, want) {
			t.Fatalf("expected %q in redesigned Queue panel, got:\n%s", want, outLong)
		}
	}
	if strings.Contains(outLong, "--:--") {
		t.Fatalf("did not expect '--:--' placeholder in redesigned Queue panel, got:\n%s", outLong)
	}

	// Narrow modal also renders polished panel with status badges and scrollbar.
	sLong.Width, sLong.Height = 80, 24
	outNarrow := Render(sLong, th, tr)
	assertBounds(t, outNarrow, 80, 24)
	for _, want := range []string{"Cola de reproducción (12)", "Sonando", "Siguiente", "Canción 02"} {
		if !strings.Contains(outNarrow, want) {
			t.Fatalf("expected %q in narrow Queue modal, got:\n%s", want, outNarrow)
		}
	}
}

func TestRenderRespectsScrollOffsetWhenBottomRowSelectedInPlace(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("home_grid_keeps_top_row_when_bottom_row_selected_with_scroll_zero", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		// 120x36 with player bar shows 1 full row + 1 partial bottom row.
		cols := s.GridCols()
		videos := make([]model.Video, 3*cols)
		for i := range videos {
			videos[i] = model.Video{
				ID:       fmt.Sprintf("gridv%02d", i),
				Title:    fmt.Sprintf("Grid Card %02d", i),
				Channel:  "Chan",
				Duration: "04:00",
			}
		}
		s.Feeds[model.TabHome] = videos
		s.SelectVisible(cols) // selects row 1 while keeping ScrollOffset == 0

		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "gridv00") {
			t.Fatalf("expected top row card gridv00 to remain at top when ScrollOffset=0, got:\n%s", out)
		}
		if !strings.Contains(out, fmt.Sprintf("gridv%02d", cols)) {
			t.Fatalf("expected bottom row card to remain visible, got:\n%s", out)
		}
	})

	t.Run("search_list_keeps_top_row_when_bottom_row_selected_with_scroll_zero", func(t *testing.T) {
		s := newTestState(app.ViewSearch, 120, 36)
		defer s.Close()
		videos := make([]model.Video, 6)
		for i := range videos {
			videos[i] = model.Video{
				ID:       fmt.Sprintf("srchv%02d", i),
				Title:    fmt.Sprintf("Search Row %02d", i),
				Channel:  "Chan",
				Duration: "04:00",
			}
		}
		s.SearchResults = videos
		s.SelectVisible(2) // selects partially visible 3rd row while ResultScroll == 0

		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "srchv00") {
			t.Fatalf("expected top search row srchv00 preserved, got:\n%s", out)
		}
		if !strings.Contains(out, "srchv02") {
			t.Fatalf("expected srchv02 visible on screen, got:\n%s", out)
		}
	})
}

func TestRenderStudioQuietChromeLayout(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	for _, dims := range [][2]int{{80, 24}, {100, 32}, {120, 36}, {156, 45}} {
		s := newTestState(app.ViewHome, dims[0], dims[1])
		s.ActiveTab = model.TabMusic
		s.Feeds[model.TabMusic] = []model.Video{
			{ID: "music000001", Title: "Signos", Channel: "Soda Stereo", Duration: "05:17"},
			{ID: "music000002", Title: "De Música Ligera", Channel: "YouTube", Duration: "04:49"},
		}
		s.LikedIDs["music000001"] = true

		out := Render(s, th, tr)
		s.Close()
		assertBounds(t, out, dims[0], dims[1])

		for _, legacy := range []string{"[?]", "[S]", "[Q]", "╭YouTube"} {
			if strings.Contains(out, legacy) {
				t.Fatalf("%dx%d: did not expect legacy chrome %q in Studio Quiet Chrome, got:\n%s", dims[0], dims[1], legacy, out)
			}
		}
		for _, want := range []string{"󰍉", "󰋗", "󰒓", "󰐥", "󰋑", "Soda Stereo"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%dx%d: expected Nerd Font chrome/badge %q, got:\n%s", dims[0], dims[1], want, out)
			}
		}
		if dims[0] >= 140 {
			if !strings.Contains(out, "▎") || !strings.Contains(out, "󰝚  Música") {
				t.Fatalf("%dx%d: expected active rail ▎ and Nerd Font sidebar tab, got:\n%s", dims[0], dims[1], out)
			}
		}
	}
}

func TestRenderSidebarIconSymmetryAndRoundedTopPanels(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()
	pal := resolveRenderPalette("youtube-dark")

	t.Run("sidebar_icons_align_at_same_column_for_all_tabs", func(t *testing.T) {
		s := newTestState(app.ViewHome, 156, 45)
		defer s.Close()
		s.ActiveTab = model.TabHome
		s.Subscriptions = []string{"UCiscmdXDtypp2zTzEE1234"}
		s.SubscriptionLabels = map[string]string{
			"UCiscmdXDtypp2zTzEE1234": "Soda Stereo",
		}

		sideOut := renderSidebarFull(s, th, 26, 32, pal)
		if !strings.Contains(sideOut, "╭") || !strings.Contains(sideOut, "╰") {
			t.Fatalf("expected rounded panel borders around full sidebar, got:\n%s", sideOut)
		}
		if strings.Contains(sideOut, "UCiscmd") {
			t.Fatalf("expected raw UC channel ID resolved to human name, got:\n%s", sideOut)
		}
		if !strings.Contains(sideOut, "Soda Stereo") {
			t.Fatalf("expected resolved subscription name Soda Stereo in sidebar, got:\n%s", sideOut)
		}
		icons := []string{"󰋜", "󰝚", "󰗃", "󰋚", "󰥔", "󰲸", "󰋑", "󰇚", "󰀄"}
		for _, ic := range icons {
			found := false
			for _, line := range strings.Split(sideOut, "\n") {
				idx := strings.Index(line, ic)
				if idx < 0 {
					continue
				}
				found = true
				prefix := line[:idx]
				if w := lipgloss.Width(prefix); w != 3 {
					t.Fatalf("icon %s landed at display col %d, want 3 in line %q", ic, w, line)
				}
			}
			if !found {
				t.Fatalf("missing sidebar icon %s in:\n%s", ic, sideOut)
			}
		}
	})

	t.Run("top_panels_have_rounded_borders_and_clean_focused_search", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.Focus = app.FocusSearch
		s.SearchDraft = "andres calamaro"

		top := renderTopPanels(s, th, tr, 120, pal)
		lines := strings.Split(top, "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 rows for rounded top mini-panels, got %d:\n%s", len(lines), top)
		}
		for _, want := range []string{"╭", "╰", "andres calamaro█", "󰑐", "󰋗", "󰒓", "󰐥"} {
			if !strings.Contains(top, want) {
				t.Fatalf("expected %q in rounded top panels, got:\n%s", want, top)
			}
		}
	})

	t.Run("clean_player_title_no_sidebar_counts_and_no_home_header", func(t *testing.T) {
		s := newTestState(app.ViewHome, 156, 45)
		defer s.Close()
		s.ActiveTab = model.TabMusic
		for i := 0; i < 6; i++ {
			s.HistoryIDs[fmt.Sprintf("hist%d", i)] = true
		}
		out := Render(s, th, tr)
		assertBounds(t, out, 156, 45)

		if !strings.Contains(out, "╭Reproductor─") {
			t.Fatalf("expected clean player bar title ╭Reproductor─, got:\n%s", out)
		}
		for _, unwanted := range []string{"Reproduciendo", "Mix local", "basado en tu escucha", "Local", "Historial       6", "󰋜 Inicio", "󰝚 Música"} {
			if strings.Contains(out, unwanted) && unwanted != "󰝚 Música" {
				t.Fatalf("did not expect %q in clean chrome output, got:\n%s", unwanted, out)
			}
		}
		// Sidebar keeps 󰝚  Música, whereas main top header row must not print "󰝚 Música" above chips.
		if strings.Contains(out, " 󰝚 Música ") {
			t.Fatalf("did not expect main top header title above chips, got:\n%s", out)
		}
	})

	t.Run("suggestions_overlay_does_not_shift_sidebar_or_lower_main_rows", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 42)
		defer s.Close()
		s.Focus = app.FocusSearch
		s.SearchDraft = ""
		baseOut := Render(s, th, tr)
		baseLines := strings.Split(baseOut, "\n")

		s.SearchDraft = "soda"
		s.SearchSuggestions = []string{"soda stereo", "soda stereo signos"}
		sugOut := Render(s, th, tr)
		sugLines := strings.Split(sugOut, "\n")

		if !strings.Contains(sugOut, "Sugerencias") || !strings.Contains(sugOut, "soda stereo signos") {
			t.Fatalf("expected Sugerencias overlay in output, got:\n%s", sugOut)
		}
		// Rows below the suggestion overlay (e.g., bottom grid rows and player bar) must stay at identical Y indices.
		for _, y := range []int{15, 25, 36, 40} {
			if baseLines[y] != sugLines[y] {
				t.Fatalf("line %d shifted when suggestions opened:\nBASE: %q\nSUG : %q", y, baseLines[y], sugLines[y])
			}
		}

		// Suggestion panel spans the full main pane width flush to the right edge (col 139 of 140, no sliced thumbnail bleed).
		if got := dropLeftColumns(sugLines[3], 139); !strings.Contains(got, "╮") {
			t.Fatalf("expected Sugerencias top border to end with ╮ at rightmost column, got %q", got)
		}
		for _, rowY := range []int{4, 5} {
			if got := dropLeftColumns(sugLines[rowY], 139); !strings.Contains(got, "│") {
				t.Fatalf("row %d: expected Sugerencias body to end with │ at rightmost column, got %q", rowY, got)
			}
		}
		if got := dropLeftColumns(sugLines[6], 139); !strings.Contains(got, "╯") {
			t.Fatalf("expected Sugerencias bottom border to end with ╯ at rightmost column, got %q", got)
		}
	})

	t.Run("search_hides_chips_and_keeps_loading_spinner_only_in_search_bar", func(t *testing.T) {
		s := newTestState(app.ViewSearch, 140, 36)
		defer s.Close()
		s.SearchQuery = "midudev"
		s.SearchPending = true
		s.AnimFrame = 0
		s.SearchResults = []model.Video{
			{ID: "midu0000001", Title: "Crea una Landing", Channel: "midudev", Duration: "25:48"},
		}
		out := Render(s, th, tr)
		assertBounds(t, out, 140, 36)
		if strings.Contains(out, "No vistos") {
			t.Fatalf("did not expect Search filter chips ('No vistos') in ViewSearch, got:\n%s", out)
		}
		lines := strings.Split(out, "\n")
		if !strings.Contains(lines[1], "⠋") {
			t.Fatalf("expected loading spinner at the end of top search bar (line 1), got:\n%s", lines[1])
		}
		if strings.Contains(lines[3], "⠋") {
			t.Fatalf("did not expect duplicate loading spinner in main header row (line 3), got:\n%s", lines[3])
		}
	})
}

func TestRenderEnglishLocale(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("home_view_english", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 36)
		defer s.Close()
		s.SetLangPref("en")

		out := Render(s, th, tr)
		assertBounds(t, out, 140, 36)
		for _, want := range []string{"MAIN", "LIBRARY", "SUBSCRIPTIONS", "● LIVE", "Player"} {
			if !strings.Contains(out, want) {
				t.Errorf("expected English label %q in Home view output", want)
			}
		}
	})

	t.Run("settings_overlay_english", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.SetLangPref("en")
		s.ShowSettings = true

		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "Settings") {
			t.Errorf("expected English 'Settings' in Settings overlay")
		}
	})

	t.Run("player_bar_queue_and_loading_tab_english", func(t *testing.T) {
		s := newTestState(app.ViewHome, 140, 36)
		defer s.Close()
		s.SetLangPref("en")
		s.Toast = ""
		s.PlayerStatus.PlaylistCount = 3

		out := Render(s, th, tr)
		assertBounds(t, out, 140, 36)
		if !strings.Contains(out, "󰲸 Queue (3)") {
			t.Errorf("expected English '󰲸 Queue (3)' badge in player bar, got:\n%s", out)
		}

		// Syncing TabMusic in English must show "Music", not Spanish "Música".
		s.ActiveTab = model.TabMusic
		s.Feeds[model.TabMusic] = nil
		s.Syncing = true
		outLoad := Render(s, th, tr)
		assertBounds(t, outLoad, 140, 36)
		if !strings.Contains(outLoad, "Loading videos...") || !strings.Contains(outLoad, "\n") {
			t.Errorf("expected English loading box, got:\n%s", outLoad)
		}
		// Main pane loading subtitle should use localized "Music" rather than hardcoded "Música"
		mainOnly := renderHomeGrid(s, th, tr, 80, 20, resolveRenderPalette(s.ThemeName))
		if !strings.Contains(mainOnly, "Music") || strings.Contains(mainOnly, "Música") {
			t.Errorf("expected localized tab subtitle 'Music' instead of 'Música', got:\n%s", mainOnly)
		}
	})

	t.Run("hot_switch_back_to_youtube_dark_restores_default_theme", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ThemeName = "youtube-dark"

		catTheme := theme.ThemeFromPalette(theme.ByName("catppuccin"))
		gotFromCustom := Render(s, catTheme, tr)
		wantDefault := Render(s, theme.DefaultTheme(), tr)
		if gotFromCustom != wantDefault {
			t.Errorf("switching ThemeName back to youtube-dark with custom initial theme did not restore DefaultTheme styles")
		}
	})
}

func TestRenderDetailsPanelAndModalBounds(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	for _, tc := range []struct {
		name string
		w, h int
		tab  int
	}{
		{"docked_info_156x45", 156, 45, 0},
		{"docked_comments_156x45", 156, 45, 1},
		{"docked_related_156x45", 156, 45, 2},
		{"modal_info_80x24", 80, 24, 0},
		{"modal_comments_80x24", 80, 24, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestState(app.ViewHome, tc.w, tc.h)
			defer s.Close()
			s.ShowDetails = true
			s.DetailsTab = tc.tab
			s.DetailsVideo = fixedVideos()[0]
			s.Details = catalog.VideoDetails{
				VideoID:     "vid001",
				Title:       "Soda Stereo - De Música Ligera",
				Channel:     "Soda Stereo Oficial",
				Subscribers: "2M",
				Views:       "142M vistas",
				Likes:       "1.2M",
				Published:   "2020-01-01",
				Description: "00:00 Intro\n01:15 Riff principal\nDescripción completa del video.",
				Timestamps: []catalog.VideoTimestamp{
					{Seconds: 0, Label: "00:00", Title: "Intro"},
					{Seconds: 75, Label: "01:15", Title: "Riff principal"},
				},
				Related: fixedVideos()[1:4],
			}
			s.CommentsTotal = "100 comentarios"
			s.Comments = []catalog.Comment{
				{ID: "c1", Author: "@fan", Text: "Clásico eterno", Published: "hace 1 día", Likes: "50", IsPinned: true, IsHearted: true},
			}

			out := Render(s, th, tr)
			assertBounds(t, out, tc.w, tc.h)
		})
	}
}

func TestRenderSearchFiltersPlaylistChannelAndProPlaybackBounds(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	t.Run("search_filters_modal", func(t *testing.T) {
		s := newTestState(app.ViewSearch, 120, 36)
		defer s.Close()
		s.ShowSearchFilters = true
		s.SearchFilter.Sort = "views"
		s.SearchFilter.Duration = "medium"
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "Más vistas") {
			t.Fatalf("expected active sort filter label in modal, got:\n%s", out)
		}
	})

	t.Run("playlist_modal_and_view_playlist", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowPlaylistModal = true
		s.PlaylistModalTarget = fixedVideos()[0]
		outModal := Render(s, th, tr)
		assertBounds(t, outModal, 120, 36)

		s.ShowPlaylistModal = false
		s.View = app.ViewPlaylist
		s.PlaylistIsLocal = true
		s.PlaylistTitle = "Mis Favoritas"
		s.PlaylistVideos = fixedVideos()[:3]
		outView := Render(s, th, tr)
		assertBounds(t, outView, 120, 36)
		if !strings.Contains(outView, "Mis Favoritas") {
			t.Fatalf("expected playlist title in ViewPlaylist, got:\n%s", outView)
		}
	})

	t.Run("channel_tabs_and_subscribers", func(t *testing.T) {
		s := newTestState(app.ViewChannel, 120, 36)
		defer s.Close()
		s.ChannelTitle = "Channel Demo"
		s.ChannelSubscribers = "1.5M"
		s.ChannelTab = 1
		s.ChannelVideos = fixedVideos()[:2]
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "1.5M") || !strings.Contains(out, "Populares") {
			t.Fatalf("expected subscribers and Popular tab chip in ViewChannel, got:\n%s", out)
		}
	})

	t.Run("player_bar_mute_ab_loop_and_sleep_badges", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.PlayerStatus.IsRunning = true
		s.PlayerStatus.Title = "Active Track"
		s.PlayerStatus.Muted = true
		s.ABLoopASet = true
		s.ABLoopBSet = true
		s.SleepTimerMode = "track"
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		for _, want := range []string{"󰖁", "A↔B", "󰒲 track"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected player bar badge %q, got:\n%s", want, out)
			}
		}
	})

	t.Run("command_palette_modal_bounds", func(t *testing.T) {
		s := newTestState(app.ViewHome, 120, 36)
		defer s.Close()
		s.ShowPalette = true
		s.PaletteQuery = "m3u"
		out := Render(s, th, tr)
		assertBounds(t, out, 120, 36)
		if !strings.Contains(out, "M3U") {
			t.Fatalf("expected matching M3U palette command in modal, got:\n%s", out)
		}
	})
}

func TestRenderLyricsFullscreenDockedPlayerAndModals(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	for _, dim := range [][2]int{{120, 36}, {80, 24}, {48, 14}} {
		s := newTestState(app.ViewHome, dim[0], dim[1])
		s.ShowLyrics = true
		s.LyricsFullscreen = true
		s.LyricsVideoID = "vid001"
		s.LyricsTrack = "De Música Ligera"
		s.Lyrics = lyrics.TrackLyrics{
			TrackName:  "De Música Ligera",
			ArtistName: "Soda Stereo",
			Synced: []lyrics.Line{
				{Time: 5, Text: "Ella durmió"},
				{Time: 15, Text: "Al calor de las masas"},
			},
		}
		out := Render(s, th, tr)
		s.Close()
		assertBounds(t, out, dim[0], dim[1])
		lines := strings.Split(out, "\n")
		if len(lines) != dim[1] {
			t.Fatalf("%dx%d expected exact %d lines with docked player, got %d", dim[0], dim[1], dim[1], len(lines))
		}
		if !strings.Contains(lines[dim[1]-5], "╭Reproductor") {
			t.Fatalf("%dx%d expected docked player top border at y=Height-5, got %q", dim[0], dim[1], lines[dim[1]-5])
		}
		if !strings.Contains(lines[dim[1]-2], "󰒮") || !strings.Contains(lines[dim[1]-2], "󰒭") {
			t.Fatalf("%dx%d expected transport buttons at y=Height-2, got %q", dim[0], dim[1], lines[dim[1]-2])
		}
	}

	// Verify exact visual-to-hitbox alignment for BOTH Centered and Split layouts + hover highlight
	for _, centered := range []bool{true, false} {
		sAlign := newTestState(app.ViewHome, 120, 36)
		sAlign.ShowLyrics = true
		sAlign.LyricsFullscreen = true
		sAlign.LyricsZenCentered = centered
		sAlign.LyricsVideoID = "vid001"
		sAlign.LyricsTrack = "De Música Ligera"
		sAlign.PlayerStatus.TimePos = 6
		sAlign.Lyrics = lyrics.TrackLyrics{
			TrackName:  "De Música Ligera",
			ArtistName: "Soda Stereo",
			Synced: []lyrics.Line{
				{Time: 5, Text: "Ella durmió"},
				{Time: 18, Text: "Al calor de las masas"},
			},
		}
		geom := sAlign.LyricsFullscreenLayout()
		outBase := Render(sAlign, th, tr)
		baseLines := strings.Split(outBase, "\n")

		// Every pill's Y row in rendered output must contain its label text
		for _, p := range geom.Pills {
			if !strings.Contains(baseLines[p.Y], strings.TrimSpace(p.Label)) {
				t.Fatalf("centered=%v pill %q expected on rendered line %d, got %q", centered, p.Label, p.Y, baseLines[p.Y])
			}
		}
		// Verse 1's mapped Y row in rendered output must contain "Al calor de las masas"
		v1Y := -1
		for ry, idx := range geom.RowVerse {
			if idx == 1 {
				v1Y = geom.StageY0 + ry
				break
			}
		}
		if v1Y < 0 || !strings.Contains(baseLines[v1Y], "Al calor de las masas") {
			t.Fatalf("centered=%v expected verse 1 at rendered row %d, line=%q", centered, v1Y, baseLines[max(0, v1Y)])
		}

		// Hovering verse 1 adds timestamp preview on that exact row without shifting row count or row Y
		sAlign.LyricsHoverIdx = 1
		outHover := Render(sAlign, th, tr)
		hoverLines := strings.Split(outHover, "\n")
		sAlign.Close()
		assertBounds(t, outHover, 120, 36)
		if !strings.Contains(hoverLines[v1Y], "▸ [00:18] Al calor de las masas") {
			t.Fatalf("centered=%v expected hover highlight on exact row %d, got %q", centered, v1Y, hoverLines[v1Y])
		}
	}

	// Ultra-small zoomed fallback (36x10) still renders cleanly without overflowing bounds
	sSmall := newTestState(app.ViewHome, 36, 10)
	defer sSmall.Close()
	sSmall.ShowLyrics = true
	sSmall.LyricsFullscreen = true
	sSmall.LyricsTrack = "De Música Ligera"
	outSmall := Render(sSmall, th, tr)
	assertBounds(t, outSmall, 36, 10)

	// Modal opened over zoomed Ctrl+L (60x20) renders modal instead of TooSmall screen
	sZoomModal := newTestState(app.ViewHome, 60, 20)
	defer sZoomModal.Close()
	sZoomModal.ShowLyrics = true
	sZoomModal.LyricsFullscreen = true
	sZoomModal.ShowChapters = true
	sZoomModal.Chapters = []player.Chapter{{Title: "Intro Guitar", Time: 0}}
	outZoomModal := Render(sZoomModal, th, tr)
	assertBounds(t, outZoomModal, 60, 20)
	if !strings.Contains(outZoomModal, "Intro Guitar") {
		t.Fatalf("expected Chapters modal rendered over zoomed Ctrl+L (60x20), got:\n%s", outZoomModal)
	}
}

func TestRenderKaraokeWrappedPreservesGraphemeClusters(t *testing.T) {
	prevProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0)
	defer lipgloss.SetColorProfile(prevProfile)

	sung := lipgloss.NewStyle().Foreground(lipgloss.Color("#FF4D6D")).Bold(true)
	unsung := lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFFFF")).Bold(true)

	// Decomposed NFD accents + variation selector heart + ZWJ singer emoji
	line := "Cancio\u0301n \u2764\ufe0f \U0001f469\u200d\U0001f3a4 viva"
	for step := 1; step < 20; step++ {
		prog := float64(step) / 20.0
		rows := renderKaraokeWrapped([]string{line}, prog, "▶ ", "  ", sung, unsung)
		if len(rows) != 1 {
			t.Fatalf("expected 1 rendered row, got %d", len(rows))
		}
		got := rows[0]
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 at progress %.2f: %q", prog, got)
		}
		if !strings.Contains(got, "o\u0301") {
			t.Fatalf("combining acute accent split from base 'o' at progress %.2f: %q", prog, got)
		}
		if !strings.Contains(got, "\u2764\ufe0f") {
			t.Fatalf("variation selector split from heart at progress %.2f: %q", prog, got)
		}
		if !strings.Contains(got, "\U0001f469\u200d\U0001f3a4") {
			t.Fatalf("ZWJ emoji sequence split across styles at progress %.2f: %q", prog, got)
		}
	}
}

func TestRenderQualityOverlayLocalizedAndCleanQueueUTF8(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.SetLangPref("en")
	s.ShowQualityModal = true
	out := Render(s, th, tr)
	assertBounds(t, out, 120, 36)
	if strings.Contains(out, "Máxima") || strings.Contains(out, "Solo Audio") {
		t.Fatalf("expected English quality options in renderQualityOverlay, got Spanish:\n%s", out)
	}

	// Multi-byte case-folding characters ('İ' 2B -> 'i' 1B, 'Ⱥ' 2B -> 'ⱥ' 3B) must never corrupt UTF-8 or panic
	cases := []struct {
		rawTitle  string
		rawArtist string
		wantSong  string
	}{
		{rawTitle: "İbrahim Tatlıses - Aramam", rawArtist: "İbrahim Tatlıses", wantSong: "Aramam"},
		{rawTitle: "Ⱥlpha - Song", rawArtist: "Ⱥlpha", wantSong: "Song"},
		{rawTitle: "Ⱥ - X", rawArtist: "Ⱥ", wantSong: "X"},
	}
	for _, tc := range cases {
		song, artist := cleanQueueSongAndArtist(tc.rawTitle, tc.rawArtist, "Mix")
		if !utf8.ValidString(song) || !utf8.ValidString(artist) {
			t.Fatalf("invalid UTF-8 from cleanQueueSongAndArtist(%q, %q): song=%q artist=%q", tc.rawTitle, tc.rawArtist, song, artist)
		}
		if song != tc.wantSong {
			t.Fatalf("cleanQueueSongAndArtist(%q, %q) song = %q, want %q", tc.rawTitle, tc.rawArtist, song, tc.wantSong)
		}
	}
}

func TestResolveRenderPaletteCacheAndPrecompiledStyles(t *testing.T) {
	cases := []struct {
		name      string
		themeName string
		noColor   string
	}{
		{name: "default_youtube_dark", themeName: "youtube-dark", noColor: ""},
		{name: "custom_catppuccin", themeName: "catppuccin", noColor: ""},
		{name: "no_color_enabled", themeName: "youtube-dark", noColor: "1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			pal := resolveRenderPalette(tc.themeName)
			pal2 := resolveRenderPalette(tc.themeName)

			checks := []struct {
				label string
				got   string
				want  string
			}{
				{"stBorder", pal.stBorder.Render("│"), lipgloss.NewStyle().Foreground(pal.spotBorder).Render("│")},
				{"stBorderFocus", pal.stBorderFocus.Render("│"), lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("│")},
				{"stTitle", pal.stTitle.Render("Title"), lipgloss.NewStyle().Foreground(pal.spotTitle).Render("Title")},
				{"stTitleFocus", pal.stTitleFocus.Render("Title"), lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("Title")},
				{"stWhite", pal.stWhite.Render("W"), lipgloss.NewStyle().Foreground(pal.white).Render("W")},
				{"stWhiteBold", pal.stWhiteBold.Render("W"), lipgloss.NewStyle().Foreground(pal.white).Bold(true).Render("W")},
				{"stText", pal.stText.Render("T"), lipgloss.NewStyle().Foreground(pal.text).Render("T")},
				{"stMuted", pal.stMuted.Render("M"), lipgloss.NewStyle().Foreground(pal.muted).Render("M")},
				{"stDim", pal.stDim.Render("D"), lipgloss.NewStyle().Foreground(pal.dim).Render("D")},
				{"stAccent", pal.stAccent.Render("A"), lipgloss.NewStyle().Foreground(pal.spotAccent).Render("A")},
				{"stAccentBold", pal.stAccentBold.Render("A"), lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("A")},
				{"stRedBold", pal.stRedBold.Render("R"), lipgloss.NewStyle().Foreground(pal.red).Bold(true).Render("R")},
				{"stYellowBold", pal.stYellowBold.Render("Y"), lipgloss.NewStyle().Foreground(pal.yellow).Bold(true).Render("Y")},
				{"stCtrlBtn", pal.stCtrlBtn.Render("C"), lipgloss.NewStyle().Foreground(pal.ctrlBtn).Render("C")},
				{"cached_repeat", pal2.stAccentBold.Render("A"), pal.stAccentBold.Render("A")},
			}
			for _, ck := range checks {
				if ck.got != ck.want {
					t.Errorf("%s: got %q, want %q", ck.label, ck.got, ck.want)
				}
			}
		})
	}

	t.Run("concurrent_access", func(t *testing.T) {
		themes := []string{"", "youtube-dark", "catppuccin", "gruvbox", "terminal"}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					p := resolveRenderPalette(themes[(id+j)%len(themes)])
					_ = p.stAccentBold.Render("ok")
				}
			}(i)
		}
		wg.Wait()
	})
}

func TestRenderPlayerPanelChapterMarkers(t *testing.T) {
	th := theme.DefaultTheme()
	pal := resolveRenderPalette("")

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.PlayerStatus = player.Status{
		IsRunning: true,
		Title:     "Long Technical Talk",
		TimePos:   150,
		Duration:  300,
		Volume:    80,
	}
	s.Chapters = []player.Chapter{
		{Title: "Intro", Time: 0},
		{Title: "Part 1", Time: 60},
		{Title: "Midpoint", Time: 150},
		{Title: "Part 2", Time: 240},
	}

	out := renderPlayerPanel(s, th, 120, pal)
	assertBounds(t, out, 120, 5)
	if !strings.Contains(out, "┃") {
		t.Fatalf("expected chapter boundary tick '┃' on seek bar, got:\n%s", out)
	}
	if !strings.Contains(out, "●") {
		t.Fatalf("expected active playhead thumb '●' preserved on seek bar, got:\n%s", out)
	}

	// Without chapters, no chapter ticks should be rendered.
	s.Chapters = nil
	outNoCh := renderPlayerPanel(s, th, 120, pal)
	if strings.Contains(outNoCh, "┃") {
		t.Fatalf("expected no chapter ticks when Chapters is empty, got:\n%s", outNoCh)
	}
}

func TestRenderLibraryFilterPill(t *testing.T) {
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	s.LibraryFilter = "soda"
	s.LibraryFilterActive = true

	out := Render(s, th, tr)
	assertBounds(t, out, 120, 36)
	if !strings.Contains(out, "󰈲 soda█") {
		t.Fatalf("expected active filter pill '󰈲 soda█' in Home view, got:\n%s", out)
	}

	s.LibraryFilterActive = false
	outApplied := Render(s, th, tr)
	assertBounds(t, outApplied, 120, 36)
	if !strings.Contains(outApplied, "󰈲 soda") || strings.Contains(outApplied, "󰈲 soda█") {
		t.Fatalf("expected applied filter pill without cursor block, got:\n%s", outApplied)
	}

	// Search view header also shows filter pill when active.
	s.View = app.ViewSearch
	s.LibraryFilterActive = true
	outSearch := Render(s, th, tr)
	assertBounds(t, outSearch, 120, 36)
	if !strings.Contains(outSearch, "󰈲 soda█") {
		t.Fatalf("expected active filter pill in Search view header, got:\n%s", outSearch)
	}
}
