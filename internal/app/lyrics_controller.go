package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/mattn/go-runewidth"
)

// ToggleLyrics toggles the synced lyrics panel and fetches lyrics for the active or selected track.
func (s *State) ToggleLyrics() (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if s.ShowLyrics {
		s.ShowLyrics = false
		s.LyricsFullscreen = false
		s.LyricsCursor = -1
		s.LyricsHoverIdx = -1
		return s, nil
	}
	return s.openLyrics(false)
}

// ToggleLyricsFullscreen toggles distraction-free fullscreen lyrics mode.
// When lyrics are closed, it opens them directly in fullscreen; when open,
// it switches between side panel and fullscreen.
func (s *State) ToggleLyricsFullscreen() (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if !s.ShowLyrics {
		return s.openLyrics(true)
	}
	s.LyricsFullscreen = !s.LyricsFullscreen
	s.LyricsScroll = 0
	s.LyricsCursor = -1
	s.LyricsHoverIdx = -1
	return s, nil
}

// ToggleLyricsZenLayout switches fullscreen lyrics between Split (cover art + lyrics)
// and Pure Centered Zen layout.
func (s *State) ToggleLyricsZenLayout() (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if !s.ShowLyrics || !s.LyricsFullscreen {
		return s, nil
	}
	s.LyricsZenCentered = !s.LyricsZenCentered
	s.LyricsScroll = 0
	s.LyricsHoverIdx = -1
	return s, nil
}

// NextUpTrackTitle returns the title of the next track in mpv's active playlist
// or local queue for the subtle "Up next" preview in Fullscreen Zen lyrics.
func (s *State) NextUpTrackTitle() string {
	for i, item := range s.MPVPlaylist {
		if item.Current && i+1 < len(s.MPVPlaylist) {
			next := strings.TrimSpace(s.MPVPlaylist[i+1].Title)
			if next != "" && !isTransientStreamTitle(next) {
				return next
			}
		}
	}
	if s.PlayerStatus.PlaylistPos >= 0 && s.PlayerStatus.PlaylistPos+1 < len(s.MPVPlaylist) {
		next := strings.TrimSpace(s.MPVPlaylist[s.PlayerStatus.PlaylistPos+1].Title)
		if next != "" && !isTransientStreamTitle(next) {
			return next
		}
	}
	if len(s.Queue) > 0 {
		next := strings.TrimSpace(s.Queue[0].Title)
		if next != "" {
			return next
		}
	}
	return ""
}

// ScrollLyrics adjusts the manual lyrics scroll offset within safe bounds.
func (s *State) ScrollLyrics(delta int) {
	const maxScroll = 240
	next := s.LyricsScroll + delta
	if next < -maxScroll {
		next = -maxScroll
	} else if next > maxScroll {
		next = maxScroll
	}
	s.LyricsScroll = next
}

// RecenterLyrics resets manual scroll and verse selection so synced lyrics
// auto-follow the active playback position.
func (s *State) RecenterLyrics() {
	s.LyricsScroll = 0
	s.LyricsCursor = -1
}

// MoveLyricsCursor steps the interactive verse selector in fullscreen Zen mode
// (falling back to plain scrolling when synced timestamps are unavailable).
func (s *State) MoveLyricsCursor(delta int) {
	n := len(s.Lyrics.Synced)
	if n == 0 {
		s.ScrollLyrics(delta)
		return
	}
	if s.LyricsCursor < 0 {
		effectivePos := s.PlayerStatus.TimePos + s.LyricsOffset
		cur := lyrics.ActiveLineIndex(s.Lyrics.Synced, effectivePos)
		if cur < 0 {
			cur = 0
		}
		s.LyricsCursor = cur
	}
	next := s.LyricsCursor + delta
	if next < 0 {
		next = 0
	} else if next >= n {
		next = n - 1
	}
	s.LyricsCursor = next
	s.LyricsScroll = 0
}

// SeekSelectedLyric jumps playback to the currently highlighted synced verse's
// timestamp (accounting for the active sync offset) and returns to live auto-follow.
func (s *State) SeekSelectedLyric() (*State, tea.Cmd) {
	return s.SeekLyricIndex(s.LyricsCursor)
}

// SeekLyricIndex jumps playback to the idx-th synced verse's timestamp
// (accounting for the active sync offset, clamped >= 0) and returns to live auto-follow.
func (s *State) SeekLyricIndex(idx int) (*State, tea.Cmd) {
	if idx < 0 || idx >= len(s.Lyrics.Synced) {
		return s, nil
	}
	line := s.Lyrics.Synced[idx]
	target := line.Time - s.LyricsOffset
	if target < 0 {
		target = 0
	}
	s.LyricsCursor = -1
	s.LyricsScroll = 0
	return s.SeekAbsolutePos(target, "⏩ "+formatClockApp(target))
}

func (s *State) openLyrics(fullscreen bool) (*State, tea.Cmd) {
	var videoID, title, channel, durStr string
	if s.PlayLoading && strings.TrimSpace(s.PlayLoadingTitle) != "" {
		title = strings.TrimSpace(s.PlayLoadingTitle)
		if s.CurrentPlaying.ID != "" && strings.TrimSpace(s.CurrentPlaying.Title) == title {
			videoID = s.CurrentPlaying.ID
			channel = strings.TrimSpace(s.CurrentPlaying.Channel)
			durStr = s.CurrentPlaying.Duration
		} else if matched := s.findVideoForTitle(title); matched.Title != "" {
			videoID = matched.ID
			channel = strings.TrimSpace(matched.Channel)
			durStr = matched.Duration
		}
	} else if s.PlayerStatus.IsRunning && strings.TrimSpace(s.PlayerStatus.Title) != "" {
		title = strings.TrimSpace(s.PlayerStatus.Title)
		if s.CurrentPlaying.ID != "" && (strings.TrimSpace(s.CurrentPlaying.Title) == title || (s.PlayerStatus.VideoID != "" && s.CurrentPlaying.ID == s.PlayerStatus.VideoID)) {
			videoID = s.CurrentPlaying.ID
			channel = strings.TrimSpace(s.CurrentPlaying.Channel)
			durStr = s.CurrentPlaying.Duration
		} else if matched := s.findVideoForTitle(title); matched.Title != "" {
			videoID = matched.ID
			channel = strings.TrimSpace(matched.Channel)
			durStr = matched.Duration
		}
		if videoID == "" && s.PlayerStatus.VideoID != "" {
			videoID = s.PlayerStatus.VideoID
		}
	} else if strings.TrimSpace(s.CurrentPlaying.Title) != "" {
		videoID = s.CurrentPlaying.ID
		title = strings.TrimSpace(s.CurrentPlaying.Title)
		channel = strings.TrimSpace(s.CurrentPlaying.Channel)
		durStr = s.CurrentPlaying.Duration
	} else if v, ok := s.SelectedVideo(); ok {
		videoID = v.ID
		title = strings.TrimSpace(v.Title)
		channel = strings.TrimSpace(v.Channel)
		durStr = v.Duration
	}
	if title == "" {
		return s, s.toastCmd(s.Catalog().App.ToastSelectTrackFirst)
	}
	s.CloseAllModals()
	s.ShowQueue = false
	s.ShowDetails = false
	s.ShowLyrics = true
	s.LyricsFullscreen = fullscreen
	s.LyricsCursor = -1
	s.LyricsHoverIdx = -1

	var dur float64
	if s.PlayerStatus.IsRunning && (strings.TrimSpace(s.PlayerStatus.Title) == title || (videoID != "" && s.PlayerStatus.VideoID == videoID)) {
		dur = s.PlayerStatus.Duration
	}
	if dur <= 0 {
		dur = float64(parseDurationSeconds(durStr))
	}
	sameTrack := title == s.LyricsTrack && (videoID == "" || s.LyricsVideoID == "" || videoID == s.LyricsVideoID)
	hasLyrics := len(s.Lyrics.Synced) > 0 || len(s.Lyrics.Plain) > 0
	needsDurUpgrade := s.lyricsFetchedDur <= 0 && dur > 0 && s.Lyrics.Duration > 0 && math.Abs(s.Lyrics.Duration-dur) > 6.0
	if sameTrack && !s.LyricsLoading && hasLyrics && !needsDurUpgrade {
		return s, nil
	}
	if s.LyricsErr != "" && sameTrack {
		s.LyricsPreferSource = ""
	}
	cmd := s.startLyricsFetch(videoID, title, channel, dur)
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) startLyricsFetch(videoID, title, channel string, durationSec float64) tea.Cmd {
	if strings.TrimSpace(title) == "" {
		return nil
	}
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	s.lyricsSeq++
	seq := s.lyricsSeq
	s.LyricsLoading = true
	s.LyricsTrack = title
	s.LyricsErr = ""
	s.LyricsScroll = 0
	s.LyricsCursor = -1
	s.LyricsHoverIdx = -1
	s.Lyrics = lyrics.TrackLyrics{}
	s.lyricsFetchedDur = durationSec
	if videoID != s.LyricsVideoID {
		s.LyricsPreferSource = ""
	}
	s.LyricsVideoID = videoID

	client := s.Deps.LyricsClient
	if client == nil {
		client = lyrics.NewClient()
		s.Deps.LyricsClient = client
	}
	if videoID != "" {
		s.LyricsOffset = client.GetOffset(videoID)
	} else {
		s.LyricsOffset = 0
	}
	prefer := s.LyricsPreferSource
	lyricsLang := s.Lang
	if lyricsLang == "" {
		lyricsLang = "es"
	}

	ctx, cancel := context.WithTimeout(s.appCtx, lyricsTimeout)
	s.lyricsCancel = cancel

	return func() tea.Msg {
		tl, err := client.FetchWithOptions(ctx, videoID, title, channel, lyrics.FetchOptions{
			Duration:     durationSec,
			PreferSource: prefer,
			Lang:         lyricsLang,
		})
		return LyricsLoadedMsg{Seq: seq, Track: title, Lyrics: tl, Err: err}
	}
}

func (s *State) handleLyricsLoaded(msg LyricsLoadedMsg) (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if msg.Seq != 0 && msg.Seq != s.lyricsSeq {
		return s, nil
	}
	s.LyricsLoading = false
	s.LyricsTrack = msg.Track
	if msg.Err != nil {
		if errors.Is(msg.Err, context.Canceled) {
			return s, nil
		}
		s.Lyrics = lyrics.TrackLyrics{}
		if errors.Is(msg.Err, lyrics.ErrNotFound) {
			s.LyricsErr = s.Catalog().App.ErrLyricsNotFound
		} else {
			s.LyricsErr = i18n.Format(s.Catalog().App.ErrLyricsFmt, map[string]string{"err": msg.Err.Error()})
		}
		return s, nil
	}
	s.Lyrics = msg.Lyrics
	s.LyricsErr = ""
	return s, nil
}

func (s *State) syncLyricsWithPlayerStatus(status player.Status, isStaleTitle bool) tea.Cmd {
	if !s.ShowLyrics || !status.IsRunning || isStaleTitle || s.playInFlight {
		return nil
	}
	statusTitle := strings.TrimSpace(status.Title)
	if statusTitle == "" || isTransientStreamTitle(statusTitle) {
		return nil
	}

	vid := strings.TrimSpace(status.VideoID)
	ch := ""
	dur := status.Duration
	if s.CurrentPlaying.ID != "" && (vid == "" || s.CurrentPlaying.ID == vid) &&
		(strings.EqualFold(strings.TrimSpace(s.CurrentPlaying.Title), statusTitle) || vid == s.CurrentPlaying.ID) {
		vid = s.CurrentPlaying.ID
		ch = strings.TrimSpace(s.CurrentPlaying.Channel)
		if dur <= 0 {
			dur = float64(parseDurationSeconds(s.CurrentPlaying.Duration))
		}
	} else {
		v := s.findVideoForTitle(statusTitle)
		if vid == "" {
			vid = v.ID
		}
		ch = strings.TrimSpace(v.Channel)
		if dur <= 0 {
			dur = float64(parseDurationSeconds(v.Duration))
		}
	}

	trackChanged := (vid != "" && s.LyricsVideoID != "" && vid != s.LyricsVideoID) || statusTitle != s.LyricsTrack
	durArrivedUpgrade := !trackChanged && !s.LyricsLoading && s.lyricsFetchedDur <= 0 && dur > 0 &&
		(s.LyricsErr != "" || len(s.Lyrics.Synced) == 0 || (s.Lyrics.Duration > 0 && math.Abs(s.Lyrics.Duration-dur) > 6.0))
	if !trackChanged && !durArrivedUpgrade {
		return nil
	}
	if cmd := s.startLyricsFetch(vid, statusTitle, ch, dur); cmd != nil {
		return tea.Batch(cmd, s.ensureAnimTick())
	}
	return nil
}

// AdjustLyricsOffset shifts the active lyric sync offset by delta seconds, persists it, and shows a toast.
func (s *State) AdjustLyricsOffset(delta float64) (*State, tea.Cmd) {
	if !s.ShowLyrics {
		return s, nil
	}
	next := math.Round((s.LyricsOffset+delta)*10) / 10
	if next < -60.0 {
		next = -60.0
	} else if next > 60.0 {
		next = 60.0
	}
	if math.Abs(next) < 0.05 {
		next = 0
	}
	s.LyricsOffset = next
	if s.Deps.LyricsClient != nil && s.LyricsVideoID != "" {
		_ = s.Deps.LyricsClient.SetOffset(s.LyricsVideoID, next)
	}
	as := s.Catalog().App
	msg := as.ToastLyricsSyncReset
	if next != 0 {
		msg = i18n.Format(as.ToastLyricsSyncFmt, map[string]string{"offset": fmt.Sprintf("%+.1f", next)})
	}
	return s, s.toastCmd(msg)
}

// ResetLyricsOffset resets the active lyric sync offset to 0.0s and clears any persisted offset.
func (s *State) ResetLyricsOffset() (*State, tea.Cmd) {
	if !s.ShowLyrics {
		return s, nil
	}
	s.LyricsOffset = 0
	if s.Deps.LyricsClient != nil && s.LyricsVideoID != "" {
		_ = s.Deps.LyricsClient.SetOffset(s.LyricsVideoID, 0)
	}
	return s, s.toastCmd(s.Catalog().App.ToastLyricsSyncReset)
}

// CycleLyricsSource toggles preferred lyrics source between YouTube captions and LRCLib and refetches.
func (s *State) CycleLyricsSource() (*State, tea.Cmd) {
	if !s.ShowLyrics || strings.TrimSpace(s.LyricsTrack) == "" {
		return s, nil
	}
	as := s.Catalog().App
	var nextSrc, label string
	if strings.HasPrefix(s.Lyrics.Source, "youtube") || s.LyricsPreferSource == lyrics.SourceYouTube {
		nextSrc = lyrics.SourceLRCLib
		label = as.ToastLyricsSourceLRCLib
	} else {
		nextSrc = lyrics.SourceYouTube
		label = as.ToastLyricsSourceYT
	}

	videoID := s.LyricsVideoID
	title := s.LyricsTrack
	channel := ""
	dur := s.PlayerStatus.Duration
	if s.CurrentPlaying.Title == title || (videoID != "" && s.CurrentPlaying.ID == videoID) {
		channel = strings.TrimSpace(s.CurrentPlaying.Channel)
		if dur <= 0 {
			dur = float64(parseDurationSeconds(s.CurrentPlaying.Duration))
		}
	} else {
		v := s.findVideoForTitle(title)
		channel = strings.TrimSpace(v.Channel)
		if dur <= 0 {
			dur = float64(parseDurationSeconds(v.Duration))
		}
		if videoID == "" && v.ID != "" {
			videoID = v.ID
			s.LyricsVideoID = videoID
		}
	}
	s.LyricsPreferSource = nextSrc

	cmd := s.startLyricsFetch(videoID, title, channel, dur)
	return s, tea.Batch(s.toastCmd(label), cmd, s.ensureAnimTick())
}

func (s *State) handleLyricsFullscreenKey(key string) (*State, tea.Cmd) {
	switch key {
	case "esc", "q", "l", "L":
		s.ShowLyrics = false
		s.LyricsFullscreen = false
		s.LyricsCursor = -1
		s.LyricsHoverIdx = -1
		s.syncMouseSnapshot()
		return s, nil
	case "f", "F", "ctrl+l":
		return s.ToggleLyricsFullscreen()
	case "v", "V":
		return s.ToggleLyricsZenLayout()
	case "H":
		return s.CycleAudioProfile(1)
	case "R":
		return s.ToggleLoop()
	case "ctrl+p", ":":
		return s.OpenPalette()
	case "?":
		return s.OpenExclusiveModal(ModalHelp), nil
	case "S":
		return s.OpenExclusiveModal(ModalSettings), nil
	case "u":
		s.LyricsFullscreen = false
		return s.OpenQueue()
	case "o":
		return s.OpenChapters()
	case "w":
		return s.ToggleSaveActive()
	case "W":
		return s.ToggleLikeActive()
	case "s":
		return s.ToggleSubscribeActive()
	case "A":
		return s.ToggleAutoplay()
	case "b", "B":
		return s.ToggleSponsorBlock()
	case "{":
		return s.AdjustSpeed(-0.25)
	case "}":
		return s.AdjustSpeed(0.25)
	case "K":
		return s.CycleABLoop()
	case "e":
		return s.CycleSleepTimer()
	case "j", "down":
		s.MoveLyricsCursor(1)
		return s, nil
	case "k", "up":
		s.MoveLyricsCursor(-1)
		return s, nil
	case "pgdown", "ctrl+d":
		s.MoveLyricsCursor(5)
		return s, nil
	case "pgup", "ctrl+u":
		s.MoveLyricsCursor(-5)
		return s, nil
	case "enter":
		return s.SeekSelectedLyric()
	case "0", "c", "g":
		s.RecenterLyrics()
		return s, nil
	case "z":
		return s.AdjustLyricsOffset(-0.5)
	case "Z":
		return s.AdjustLyricsOffset(0.5)
	case "y":
		return s.CycleLyricsSource()
	case "Y":
		return s.ResetLyricsOffset()
	case " ":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.TogglePause(ctx) }, "")
	case "n":
		return s.NextTrack()
	case "p":
		return s.PrevTrack()
	case "left", "h":
		return s.SeekRelative(-5)
	case "right":
		return s.SeekRelative(5)
	case ".", ">":
		return s.SeekRelative(10)
	case ",", "<":
		return s.SeekRelative(-10)
	case "+", "=":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, 5) }, i18n.Format(s.Catalog().App.ToastVolumeUp, map[string]string{"delta": "5%"}))
	case "-":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, -5) }, i18n.Format(s.Catalog().App.ToastVolumeDown, map[string]string{"delta": "5%"}))
	case "M":
		return s.ToggleMute()
	case "t", "T":
		return s.CycleTheme()
	}
	return s, nil
}

func (s *State) isLyricsModalOpen() bool {
	return s.ShowLyrics && !s.LyricsFullscreen && s.LyricsSideWidth() == 0
}

func (s *State) handleLyricsOverlayKey(key string) (*State, tea.Cmd) {
	switch key {
	case "Q":
		s.Close()
		return s, tea.Quit
	case "esc", "q", "l", "L":
		s.ShowLyrics = false
		s.LyricsFullscreen = false
		s.LyricsCursor = -1
		s.LyricsHoverIdx = -1
		return s, nil
	case "ctrl+l", "f", "F":
		return s.ToggleLyricsFullscreen()
	case "j", "down":
		s.ScrollLyrics(2)
		return s, nil
	case "k", "up":
		s.ScrollLyrics(-2)
		return s, nil
	case "pgdown", "ctrl+d":
		s.ScrollLyrics(6)
		return s, nil
	case "pgup", "ctrl+u":
		s.ScrollLyrics(-6)
		return s, nil
	case "0", "c", "g":
		s.RecenterLyrics()
		return s, nil
	case "z":
		return s.AdjustLyricsOffset(-0.5)
	case "Z":
		return s.AdjustLyricsOffset(0.5)
	case "y":
		return s.CycleLyricsSource()
	case "Y":
		return s.ResetLyricsOffset()
	case " ":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.TogglePause(ctx) }, "")
	case "n":
		return s.NextTrack()
	case "p":
		return s.PrevTrack()
	case "left", "h":
		return s.SeekRelative(-5)
	case "right":
		return s.SeekRelative(5)
	case ".", ">":
		return s.SeekRelative(10)
	case ",", "<":
		return s.SeekRelative(-10)
	case "+", "=":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, 5) }, i18n.Format(s.Catalog().App.ToastVolumeUp, map[string]string{"delta": "5%"}))
	case "-":
		if s.Deps.Engine == nil {
			return s, nil
		}
		return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, -5) }, i18n.Format(s.Catalog().App.ToastVolumeDown, map[string]string{"delta": "5%"}))
	case "M":
		return s.ToggleMute()
	case "R":
		return s.ToggleLoop()
	case "{":
		return s.AdjustSpeed(-0.25)
	case "}":
		return s.AdjustSpeed(0.25)
	case "u":
		return s.OpenQueue()
	case "?":
		return s.OpenExclusiveModal(ModalHelp), nil
	case "S":
		return s.OpenExclusiveModal(ModalSettings), nil
	case "ctrl+p", ":":
		return s.OpenPalette()
	}
	return s, nil
}

// LyricsPillAction identifies an interactive action pill on the Fullscreen Zen lyrics canvas.
type LyricsPillAction int

const (
	LyricsPillNone LyricsPillAction = iota
	LyricsPillToggleLayout
	LyricsPillCycleSource
	LyricsPillOffsetMinus
	LyricsPillOffsetPlus
	LyricsPillClose
)

// LyricsPillRect describes one rendered & clickable pill on the Fullscreen Zen header.
type LyricsPillRect struct {
	Action LyricsPillAction
	Label  string
	Y      int
	X0     int
	X1     int
}

// LyricsFullscreenGeom holds shared layout & hit-test geometry for Ctrl+L mode.
type LyricsFullscreenGeom struct {
	DockedPlayer bool
	UseSplit     bool
	CanvasH      int

	PillsRowY int
	Pills     []LyricsPillRect

	ContainerW   int
	OuterLeftPad int
	LeftColW     int

	StageX0 int
	StageW  int
	StageY0 int
	StageH  int

	RowVerse []int
}

// PillAt returns the interactive header pill action at screen (x, y), or LyricsPillNone.
func (g LyricsFullscreenGeom) PillAt(x, y int) LyricsPillAction {
	for _, p := range g.Pills {
		if y == p.Y && x >= p.X0 && x <= p.X1 {
			return p.Action
		}
	}
	return LyricsPillNone
}

// VerseAt returns the synced lyric verse index (0..N-1) at screen (x, y), or -1.
func (g LyricsFullscreenGeom) VerseAt(x, y int) int {
	if len(g.RowVerse) == 0 || y < g.StageY0 || y >= g.StageY0+len(g.RowVerse) {
		return -1
	}
	if g.UseSplit {
		if x < g.StageX0 || x >= g.StageX0+g.StageW {
			return -1
		}
	} else {
		hitW := min(96, g.StageW)
		hitX0 := max(0, (g.StageW-hitW)/2)
		if x < hitX0 || x >= hitX0+hitW {
			return -1
		}
	}
	return g.RowVerse[y-g.StageY0]
}

// LyricsFullscreenHasPlayerBar reports whether Ctrl+L mode renders the docked 5-row player panel.
func (s *State) LyricsFullscreenHasPlayerBar() bool {
	return s != nil && s.ShowLyrics && s.LyricsFullscreen && s.Width >= 48 && s.Height >= 14
}

// LyricsHeaderAndSubtitle resolves the display track title, cleaned artist, and status subtitle for lyrics views.
func (s *State) LyricsHeaderAndSubtitle() (title, artist, subText string) {
	title = strings.TrimSpace(s.Lyrics.TrackName)
	if title == "" {
		title = strings.TrimSpace(s.LyricsTrack)
	}
	artist = strings.TrimSpace(s.Lyrics.ArtistName)
	if artist == "" && s.CurrentPlaying.Title == s.LyricsTrack {
		ch := strings.TrimSpace(s.CurrentPlaying.Channel)
		if ch != "" && ch != "-" && !strings.EqualFold(ch, "YouTube") {
			artist = ch
		}
	}
	if artist != "" && strings.Contains(strings.ToLower(title), strings.ToLower(artist)) {
		artist = ""
	}
	vs := s.Catalog().Views
	parts := make([]string, 0, 4)
	if artist != "" {
		parts = append(parts, artist)
	}
	switch s.Lyrics.Source {
	case lyrics.SourceYouTubeCC:
		parts = append(parts, "CC")
	case lyrics.SourceYouTubeASR:
		parts = append(parts, "CC Auto")
	}
	if math.Abs(s.LyricsOffset) >= 0.05 {
		parts = append(parts, fmt.Sprintf("⏱ %+.1fs", s.LyricsOffset))
	}
	if s.LyricsScroll != 0 || s.LyricsCursor >= 0 {
		parts = append(parts, vs.LyricsManualScrollTag)
	}
	subText = strings.Join(parts, " · ")
	return title, artist, subText
}

// IsLyricsInstrumentalGap reports whether pos sits in a vocal break before or between synced lines.
func IsLyricsInstrumentalGap(lines []lyrics.Line, active int, pos float64) bool {
	if len(lines) == 0 {
		return false
	}
	if active < 0 {
		return lines[0].Time > 2.0
	}
	cur := lines[active]
	if cur.EndTime > 0 && pos >= cur.EndTime {
		return true
	}
	if active+1 < len(lines) {
		gap := lines[active+1].Time - cur.Time
		if gap >= 16.0 && (pos-cur.Time) >= 8.0 {
			return true
		}
	}
	return false
}

// WrapLyricLine word-wraps text to maxW display columns so view rendering and mouse hit-testing match identically.
func WrapLyricLine(text string, maxW int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if maxW <= 0 || runewidth.StringWidth(text) <= maxW {
		return []string{text}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var out []string
	var cur strings.Builder
	curW := 0
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
	}
	for _, w := range words {
		ww := runewidth.StringWidth(w)
		if cur.Len() > 0 && curW+1+ww <= maxW {
			cur.WriteByte(' ')
			cur.WriteString(w)
			curW += 1 + ww
			continue
		}
		flush()
		rem := w
		for runewidth.StringWidth(rem) > maxW {
			part := runewidth.Truncate(rem, maxW, "")
			if part == "" {
				break
			}
			out = append(out, part)
			rem = strings.TrimPrefix(rem, part)
		}
		if rem != "" {
			cur.WriteString(rem)
			curW = runewidth.StringWidth(rem)
		}
	}
	flush()
	return out
}

// LyricsFullscreenLayout computes deterministic layout & hit-test geometry for Ctrl+L mode.
func (s *State) LyricsFullscreenLayout() LyricsFullscreenGeom {
	if s == nil {
		return LyricsFullscreenGeom{}
	}
	w := max(1, s.Width)
	h := max(1, s.Height)
	docked := w >= 48 && h >= 14
	canvasH := h
	if docked {
		canvasH = max(3, h-5)
	}
	useSplit := !s.LyricsZenCentered && w >= 104 && h >= 20 && strings.TrimSpace(s.LyricsVideoID) != ""

	g := LyricsFullscreenGeom{
		DockedPlayer: docked,
		UseSplit:     useSplit,
		CanvasH:      canvasH,
		PillsRowY:    -1,
	}

	if w >= 36 && canvasH >= 9 {
		type pillSpec struct {
			action LyricsPillAction
			label  string
		}
		viewLbl := " ⇄ Vista "
		srcLbl := " 󰑐 Fuente "
		if s.Lang == i18n.LangEN {
			viewLbl = " ⇄ View "
			srcLbl = " 󰑐 Source "
		}
		if w < 76 {
			viewLbl = " ⇄ "
			srcLbl = " 󰑐 "
		}
		specs := []pillSpec{
			{LyricsPillToggleLayout, viewLbl},
			{LyricsPillCycleSource, srcLbl},
			{LyricsPillOffsetMinus, " -0.5s "},
			{LyricsPillOffsetPlus, " +0.5s "},
			{LyricsPillClose, " ✕ "},
		}
		totalW := 0
		for i, sp := range specs {
			if i > 0 {
				totalW++
			}
			totalW += runewidth.StringWidth(sp.label)
		}
		pillsY := 0
		startX := max(1, w-totalW-1)
		if !useSplit && canvasH < 11 {
			pillsY = 1
			startX = max(0, (w-totalW)/2)
		}
		g.PillsRowY = pillsY
		curX := startX
		for i, sp := range specs {
			if i > 0 {
				curX++
			}
			pw := runewidth.StringWidth(sp.label)
			g.Pills = append(g.Pills, LyricsPillRect{
				Action: sp.action,
				Label:  sp.label,
				Y:      pillsY,
				X0:     curX,
				X1:     curX + pw - 1,
			})
			curX += pw
		}
	}

	_, _, subText := s.LyricsHeaderAndSubtitle()

	if useSplit {
		g.ContainerW = min(108, w-6)
		g.OuterLeftPad = max(0, (w-g.ContainerW)/2)
		g.LeftColW = min(40, max(32, g.ContainerW*38/100))
		rightColW := max(42, g.ContainerW-g.LeftColW-4)
		g.StageX0 = g.OuterLeftPad + g.LeftColW + 4
		g.StageW = rightColW
		topRows := 0
		if len(g.Pills) > 0 {
			topRows = 1
		}
		g.StageY0 = topRows
		g.StageH = max(3, canvasH-topRows)
	} else {
		headerRows := 0
		if canvasH >= 11 {
			if len(g.Pills) > 0 || canvasH >= 14 {
				headerRows++
			}
			headerRows++ // titleRow
			if subText != "" && canvasH >= 12 {
				headerRows++
			}
			if canvasH >= 14 {
				headerRows += 2 // rule + blank
			}
		} else {
			headerRows++ // titleRow at y=0
			if len(g.Pills) > 0 {
				headerRows++ // compact pills at y=1
			} else if subText != "" && canvasH >= 10 {
				headerRows++
			}
		}
		footerRows := 0
		if !docked {
			if canvasH >= 11 {
				footerRows += 2
			}
			if canvasH >= 18 {
				footerRows++
			}
		}
		g.StageX0 = 0
		g.StageW = w
		g.StageY0 = headerRows
		g.StageH = max(1, canvasH-headerRows-footerRows)
	}

	g.RowVerse = make([]int, g.StageH)
	for i := range g.RowVerse {
		g.RowVerse[i] = -1
	}

	if !s.LyricsLoading && s.LyricsErr == "" && len(s.Lyrics.Synced) > 0 {
		effectivePos := s.PlayerStatus.TimePos + s.LyricsOffset
		active := lyrics.ActiveLineIndex(s.Lyrics.Synced, effectivePos)
		inBreak := IsLyricsInstrumentalGap(s.Lyrics.Synced, active, effectivePos)
		cursor := s.LyricsCursor
		if cursor >= len(s.Lyrics.Synced) {
			cursor = -1
		}
		wrapW := max(16, g.StageW-8)
		airy := g.StageH >= 18

		var allIdx []int
		lastNonBlank := false
		appendBlank := func() {
			allIdx = append(allIdx, -1)
			lastNonBlank = false
		}
		appendSpecial := func() {
			allIdx = append(allIdx, -1)
			lastNonBlank = true
		}

		focusRow := 0
		if active < 0 && inBreak {
			if cursor < 0 {
				focusRow = len(allIdx)
			}
			appendSpecial()
			appendBlank()
		}

		for i, l := range s.Lyrics.Synced {
			if i > 0 {
				if (l.Time - s.Lyrics.Synced[i-1].Time) >= 10.0 {
					if len(allIdx) > 0 && lastNonBlank {
						appendBlank()
					}
					appendBlank()
				} else if airy && len(allIdx) > 0 && lastNonBlank {
					appendBlank()
				}
			}

			isCurrent := i == active && !inBreak
			isSelected := i == cursor
			if (isCurrent || isSelected) && len(allIdx) > 0 && lastNonBlank {
				appendBlank()
			}
			if cursor >= 0 && isSelected {
				focusRow = len(allIdx)
			} else if cursor < 0 && i == active {
				focusRow = len(allIdx)
			}

			wrapped := WrapLyricLine(l.Text, wrapW)
			for range wrapped {
				allIdx = append(allIdx, i)
				lastNonBlank = true
			}

			if isCurrent || isSelected {
				appendBlank()
			}
			if i == active && inBreak {
				if len(allIdx) > 0 && lastNonBlank {
					appendBlank()
				}
				if cursor < 0 {
					focusRow = len(allIdx)
				}
				appendSpecial()
				appendBlank()
			}
		}

		maxStart := max(0, len(allIdx)-g.StageH)
		targetOffset := (g.StageH * 2) / 5
		start := focusRow - targetOffset + s.LyricsScroll
		if start < 0 {
			start = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end := min(len(allIdx), start+g.StageH)
		slice := allIdx[start:end]
		topPad := 0
		if len(slice) < g.StageH {
			topPad = max(0, (g.StageH-len(slice))/2)
		}
		for i, vIdx := range slice {
			if topPad+i < len(g.RowVerse) {
				g.RowVerse[topPad+i] = vIdx
			}
		}
	}

	return g
}

// LyricsOverlayBounds returns the centered modal box (leftX, topY, boxW, boxH) for <100-col lyrics overlay.
func (s *State) LyricsOverlayBounds() (leftX, topY, boxW, boxH int) {
	boxW = min(72, max(36, s.Width-6))
	boxH = max(10, s.Height-4)
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	return leftX, topY, boxW, boxH
}
