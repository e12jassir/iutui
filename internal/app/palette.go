package app

import (
	"path/filepath"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
)

type playlistExporter interface {
	ExportM3U(playlistID, destPath string) error
}

// PaletteCommand represents a searchable action exposed in the Command Palette (Ctrl+P / :).
type PaletteCommand struct {
	ID       string
	Label    string
	Shortcut string
	Keywords string
}

// OpenPalette opens the Command Palette modal cleanly via the central modal coordinator.
func (s *State) OpenPalette() (*State, tea.Cmd) {
	s.PaletteQuery = ""
	s.PaletteIdx = 0
	s.OpenExclusiveModal(ModalPalette)
	return s, nil
}

// AllPaletteCommands returns the localized catalog of command palette actions.
func (s *State) AllPaletteCommands() []PaletteCommand {
	as := s.Catalog().App
	return []PaletteCommand{
		{ID: "details_selected", Label: as.PalDetails, Shortcut: "i", Keywords: "info description comments related"},
		{ID: "details_active", Label: as.PalDetailsActive, Shortcut: "I", Keywords: "now playing info comments"},
		{ID: "search_filters", Label: as.PalSearchFilters, Shortcut: "\\", Keywords: "filter sort duration date live"},
		{ID: "playlists", Label: as.PalPlaylists, Shortcut: "E", Keywords: "playlist save create list"},
		{ID: "export_playlist_m3u", Label: as.PalExportM3U, Shortcut: "M3U", Keywords: "export m3u playlist vlc mpv"},
		{ID: "mute", Label: as.PalMute, Shortcut: "M", Keywords: "mute volume audio sound"},
		{ID: "ab_loop", Label: as.PalABLoop, Shortcut: "K", Keywords: "loop repeat segment ab"},
		{ID: "sleep_timer", Label: as.PalSleepTimer, Shortcut: "e", Keywords: "sleep timer auto pause"},
		{ID: "lyrics", Label: as.PalLyrics, Shortcut: "L", Keywords: "lyrics captions subtitles cc"},
		{ID: "lyrics_fullscreen", Label: as.PalLyricsFullscreen, Shortcut: "Ctrl+L", Keywords: "lyrics fullscreen zen focus karaoke"},
		{ID: "chapters", Label: as.PalChapters, Shortcut: "o", Keywords: "chapters jump timestamp"},
		{ID: "queue", Label: as.PalQueue, Shortcut: "u", Keywords: "queue up next mpv"},
		{ID: "enqueue_next", Label: "Play next", Shortcut: "U", Keywords: "play next enqueue queue up next dj"},
		{ID: "save_queue_playlist", Label: "Save queue as playlist", Shortcut: "E", Keywords: "save queue mix playlist local dj"},
		{ID: "quality", Label: as.PalQuality, Shortcut: "f", Keywords: "resolution 1080p 720p quality audio"},
		{ID: "cast", Label: "Cast to TV / Device", Shortcut: "D", Keywords: "cast tv dlna samsung chromecast stream device"},
		{ID: "audio_profile", Label: as.PalAudioProfile, Shortcut: "H", Keywords: "audio hifi eq equalizer dsp studio bass vocal acoustic opus"},
		{ID: "toggle_video", Label: as.PalToggleVideo, Shortcut: "V", Keywords: "video audio mode toggle"},
		{ID: "subtitles", Label: as.PalSubtitles, Shortcut: "C", Keywords: "cc captions subtitles"},
		{ID: "pip", Label: as.PalPiP, Shortcut: "P", Keywords: "picture in picture float pip"},
		{ID: "sponsorblock", Label: as.PalSponsorBlock, Shortcut: "B", Keywords: "sponsorblock skip sponsor"},
		{ID: "autoplay", Label: as.PalAutoplay, Shortcut: "A", Keywords: "autoplay mix radio"},
		{ID: "theme", Label: as.PalTheme, Shortcut: "t", Keywords: "theme palette colors"},
		{ID: "settings", Label: as.PalSettings, Shortcut: "S", Keywords: "settings config preferences"},
		{ID: "copy_url", Label: as.PalCopyURL, Shortcut: "y", Keywords: "copy clipboard url link"},
		{ID: "open_browser", Label: as.PalOpenBrowser, Shortcut: "O", Keywords: "browser open youtube web"},
		{ID: "refresh", Label: as.PalRefresh, Shortcut: "r", Keywords: "refresh reload feed search"},
		{ID: "help", Label: as.PalHelp, Shortcut: "?", Keywords: "help keybindings shortcuts"},
	}
}

// FilteredPaletteCommands filters and ranks commands against PaletteQuery.
func (s *State) FilteredPaletteCommands() []PaletteCommand {
	all := s.AllPaletteCommands()
	q := strings.ToLower(strings.TrimSpace(s.PaletteQuery))
	if q == "" {
		return all
	}
	var out []PaletteCommand
	for _, cmd := range all {
		hay := strings.ToLower(cmd.Label + " " + cmd.Shortcut + " " + cmd.Keywords)
		if strings.Contains(hay, q) || subsequenceMatch(q, hay) {
			out = append(out, cmd)
		}
	}
	return out
}

func subsequenceMatch(needle, hay string) bool {
	if needle == "" {
		return true
	}
	nr := []rune(needle)
	ni := 0
	for _, r := range hay {
		if r == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

// PaletteModalBounds returns screen geometry for the Command Palette overlay.
func (s *State) PaletteModalBounds() (leftX, topY, boxW, boxH, listStartY int) {
	boxW = min(74, max(44, s.Width-8))
	vis := min(10, max(4, len(s.FilteredPaletteCommands())))
	boxH = vis + 6
	leftX = (s.Width - boxW) / 2
	topY = max(2, (s.Height-boxH)/2)
	listStartY = topY + 4
	return leftX, topY, boxW, boxH, listStartY
}

func (s *State) handlePaletteKey(msg tea.KeyMsg) (*State, tea.Cmd) {
	key := msg.String()
	cmds := s.FilteredPaletteCommands()
	switch key {
	case "esc", "ctrl+p":
		s.CloseAllModals()
		s.syncMouseSnapshot()
		return s, nil
	case "down", "ctrl+n", "tab":
		if len(cmds) > 0 {
			s.PaletteIdx = (s.PaletteIdx + 1) % len(cmds)
		}
		return s, nil
	case "up", "shift+tab":
		if len(cmds) > 0 {
			s.PaletteIdx = (s.PaletteIdx + len(cmds) - 1) % len(cmds)
		}
		return s, nil
	case "enter":
		if len(cmds) == 0 {
			return s, nil
		}
		idx := s.PaletteIdx
		if idx < 0 || idx >= len(cmds) {
			idx = 0
		}
		id := cmds[idx].ID
		s.CloseAllModals()
		return s.ExecutePaletteCommand(id)
	case "backspace", "ctrl+h":
		r := []rune(s.PaletteQuery)
		if len(r) > 0 {
			s.PaletteQuery = string(r[:len(r)-1])
			s.PaletteIdx = 0
		}
		return s, nil
	case " ":
		s.PaletteQuery += " "
		s.PaletteIdx = 0
		return s, nil
	default:
		if msg.Type == tea.KeyRunes && !msg.Alt {
			for _, r := range msg.Runes {
				if !unicode.IsControl(r) {
					s.PaletteQuery += string(r)
				}
			}
			s.PaletteIdx = 0
		}
		return s, nil
	}
}

// ExecutePaletteCommand dispatches a Command Palette item by ID.
func (s *State) ExecutePaletteCommand(id string) (*State, tea.Cmd) {
	switch id {
	case "details_selected":
		return s.OpenDetails(false)
	case "details_active":
		return s.OpenDetails(true)
	case "search_filters":
		return s.OpenSearchFilters()
	case "playlists":
		return s.OpenPlaylistModal()
	case "export_playlist_m3u":
		return s.exportCurrentPlaylistM3U()
	case "mute":
		return s.ToggleMute()
	case "ab_loop":
		return s.CycleABLoop()
	case "sleep_timer":
		return s.CycleSleepTimer()
	case "lyrics":
		return s.ToggleLyrics()
	case "lyrics_fullscreen":
		return s.ToggleLyricsFullscreen()
	case "chapters":
		return s.OpenChapters()
	case "queue":
		return s.OpenQueue()
	case "enqueue_next":
		return s.EnqueueNextSelected()
	case "save_queue_playlist":
		return s.SaveQueueAsLocalPlaylist()
	case "quality":
		return s.OpenQualityModal(), nil
	case "cast":
		return s.OpenCastModal()
	case "audio_profile":
		return s.CycleAudioProfile(1)
	case "toggle_video":
		return s.ToggleVideoMode()
	case "subtitles":
		return s, s.toggleSubtitlesCmd()
	case "pip":
		return s, s.togglePiPCmd()
	case "sponsorblock":
		return s.ToggleSponsorBlock()
	case "autoplay":
		return s.ToggleAutoplay()
	case "theme":
		return s.CycleTheme()
	case "settings":
		return s.OpenExclusiveModal(ModalSettings), nil
	case "copy_url":
		return s.CopySelectedURL()
	case "open_browser":
		return s.OpenSelectedBrowser()
	case "refresh":
		if s.View == ViewSearch && strings.TrimSpace(s.SearchQuery) != "" {
			return s.RefreshCurrentSearch()
		}
		s.Syncing = true
		return s, tea.Batch(s.loadFeedCmd(s.ActiveTab, true), s.ensureAnimTick())
	case "help":
		return s.OpenExclusiveModal(ModalHelp), nil
	default:
		return s, nil
	}
}

func (s *State) exportCurrentPlaylistM3U() (*State, tea.Cmd) {
	as := s.Catalog().App
	exp, ok := s.Deps.Playlists.(playlistExporter)
	if !ok || s.Deps.Playlists == nil {
		return s, s.toastCmd(as.ToastPlaylistUnavail)
	}
	var targetID, targetName string
	if s.View == ViewPlaylist && s.PlaylistIsLocal {
		targetID = stripLocalPlaylistID(s.PlaylistID)
		targetName = s.PlaylistTitle
	} else if v, okSel := s.SelectedVideo(); okSel && IsLocalPlaylistID(v.ID) {
		targetID = stripLocalPlaylistID(v.ID)
		targetName = v.Title
	} else if lists, err := s.Deps.Playlists.List(); err == nil && len(lists) > 0 {
		targetID = lists[0].ID
		targetName = lists[0].Name
	}
	if targetID == "" {
		return s, s.toastCmd(as.ToastExportNoPlaylist)
	}
	safeName := sanitizeM3UFilename(targetName)
	baseDir := platform.ResolvePaths().StateDir
	if strings.TrimSpace(baseDir) == "" {
		baseDir = "."
	}
	dest := filepath.Join(baseDir, safeName+".m3u")
	if err := exp.ExportM3U(targetID, dest); err != nil {
		return s, s.toastCmd(s.friendlyError(err))
	}
	return s, s.toastCmd(i18n.Format(as.ToastPlaylistExported, map[string]string{"path": dest}))
}

func sanitizeM3UFilename(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "playlist"
	}
	return out
}

func (s *State) openDirectYouTubeURL(kind, id string, startSec int) (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	as := s.Catalog().App
	s.setSearchDraft("", 0)
	s.Focus = FocusMain
	switch kind {
	case "video":
		v := model.Video{ID: id, Title: id}
		if startSec > 0 && s.Deps.Engine != nil {
			if pf, ok := s.Deps.Engine.(playFromStarter); ok {
				s.playInFlight = true
				s.PlayLoading = true
				s.PlayLoadingTitle = v.Title
				s.CurrentPlaying = v
				s.PlayerStatus.Title = v.Title
				s.PlayerStatus.VideoID = v.ID
				s.PlayerStatus.TimePos = float64(startSec)
				ctx := s.appCtx
				sec := float64(startSec)
				playCmd := func() tea.Msg {
					if err := pf.PlayFrom(ctx, v, "auto", sec); err != nil {
						return ActionResultMsg{Err: err}
					}
					return PlayStartedMsg{}
				}
				return s, tea.Batch(playCmd, s.toastCmd(i18n.Format(as.ToastOpeningURL, map[string]string{"target": id})), s.ensureAnimTick())
			}
		}
		next, cmd := s.playVideo(v, "auto")
		return next, tea.Batch(cmd, s.toastCmd(i18n.Format(as.ToastOpeningURL, map[string]string{"target": id})))
	case "playlist":
		next, cmd := s.OpenPlaylist(model.Video{ID: id, Title: id})
		return next, tea.Batch(cmd, s.toastCmd(i18n.Format(as.ToastOpeningURL, map[string]string{"target": id})))
	case "channel":
		next, cmd := s.openChannelVideo(model.Video{ChannelID: id, Channel: id})
		return next, tea.Batch(cmd, s.toastCmd(i18n.Format(as.ToastOpeningURL, map[string]string{"target": id})))
	default:
		return s, nil
	}
}
