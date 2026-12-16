package app

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
)

const (
	detailsTimeout  = 10 * time.Second
	commentsTimeout = 10 * time.Second
)

// DetailsProvider fetches rich video details, timestamps, comments, and related videos.
type DetailsProvider interface {
	FetchDetails(ctx context.Context, videoID, lang string) (catalog.VideoDetails, error)
	FetchComments(ctx context.Context, continuation, lang string) (catalog.CommentsPage, error)
}

// DetailsLoadedMsg delivers fetched video details and related videos.
type DetailsLoadedMsg struct {
	Seq     uint64
	VideoID string
	Details catalog.VideoDetails
	Err     error
}

// CommentsLoadedMsg delivers an initial or paginated page of YouTube comments.
type CommentsLoadedMsg struct {
	Seq    uint64
	Append bool
	Page   catalog.CommentsPage
	Err    error
}

// DetailsSideWidth returns the width reserved for the docked right-side Video Details panel.
func (s *State) DetailsSideWidth() int {
	if !s.ShowDetails || s.Width < miniGuideMinW {
		return 0
	}
	remW := s.Width - s.sidebarWidth()
	w := min(52, max(34, remW*38/100))
	if remW-w < 36 {
		return 0
	}
	return w
}

// DetailsSideWindow returns the screen rectangle (panelX, topY, panelW, panelH) for the docked Details panel.
func (s *State) DetailsSideWindow() (panelX, topY, panelW, panelH int) {
	panelW = s.DetailsSideWidth()
	if panelW <= 0 {
		return 0, 0, 0, 0
	}
	panelX = s.Width - panelW
	topY = 3
	panelH = s.Height - topY
	if s.HasPlayerBar() {
		panelH -= 5
	}
	if panelH < 6 {
		panelH = 6
	}
	return panelX, topY, panelW, panelH
}

// DetailsModalBounds returns the screen rectangle for the Details modal fallback on narrow terminals.
func (s *State) DetailsModalBounds() (leftX, topY, boxW, boxH int) {
	boxW = min(76, max(38, s.Width-6))
	boxH = min(30, max(12, s.Height-6))
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	return leftX, topY, boxW, boxH
}

func (s *State) detailsPanelBounds() (leftX, topY, boxW, boxH int, docked bool) {
	if px, ty, pw, ph := s.DetailsSideWindow(); pw > 0 {
		return px, ty, pw, ph, true
	}
	lx, ty, bw, bh := s.DetailsModalBounds()
	return lx, ty, bw, bh, false
}

// OpenDetails opens or toggles the Video Details side panel (or modal on narrow screens).
func (s *State) OpenDetails(preferCurrent bool) (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if s.ShowDetails && !preferCurrent {
		s.ShowDetails = false
		return s, nil
	}

	var target model.Video
	if preferCurrent {
		if strings.TrimSpace(s.CurrentPlaying.ID) != "" {
			target = s.CurrentPlaying
		} else if v, ok := s.SelectedVideo(); ok {
			target = v
		}
	} else {
		if v, ok := s.SelectedVideo(); ok {
			target = v
		} else if strings.TrimSpace(s.CurrentPlaying.ID) != "" {
			target = s.CurrentPlaying
		}
	}

	vid := strings.TrimSpace(target.ID)
	if seed := model.MixSeedVideoID(vid); seed != "" {
		vid = seed
	}
	if len(vid) != 11 || model.IsPlaylistID(vid) {
		return s, s.toastCmd(s.Catalog().App.ToastDetailsUnavail)
	}
	if s.Deps.Details == nil {
		return s, s.toastCmd(s.Catalog().App.ToastDetailsUnavail)
	}

	s.ShowLyrics = false
	s.LyricsFullscreen = false
	s.ShowQueue = false
	s.CloseAllModals()
	s.ShowDetails = true

	if s.DetailsVideo.ID == vid && s.Details.VideoID == vid && !s.DetailsLoading && s.DetailsErr == "" {
		return s, nil
	}

	target.ID = vid
	return s, s.startDetailsFetch(target)
}

func (s *State) startDetailsFetch(v model.Video) tea.Cmd {
	if s.Deps.Details == nil || strings.TrimSpace(v.ID) == "" {
		return nil
	}
	if s.detailsCancel != nil {
		s.detailsCancel()
	}
	if s.commentsCancel != nil {
		s.commentsCancel()
	}
	s.detailsSeq++
	seq := s.detailsSeq
	s.DetailsVideo = v
	s.Details = catalog.VideoDetails{VideoID: v.ID, Title: v.Title, Channel: v.Channel, ChannelID: v.ChannelID, Views: v.Views, Published: v.Published}
	s.DetailsLoading = true
	s.DetailsErr = ""
	s.DetailsScroll = 0
	s.DetailsTimestampIdx = 0
	s.DetailsRelatedIdx = 0
	s.Comments = nil
	s.CommentsLoading = false
	s.CommentsMoreLoading = false
	s.CommentsErr = ""
	s.CommentsNextToken = ""
	s.CommentsSort = "top"
	s.CommentsScroll = 0
	s.CommentsTotal = ""
	s.CommentsSortTokens = nil

	ctx, cancel := context.WithTimeout(s.appCtx, detailsTimeout)
	s.detailsCancel = cancel
	prov := s.Deps.Details
	lang := s.Lang
	vid := v.ID

	cmd := func() tea.Msg {
		defer cancel()
		d, err := prov.FetchDetails(ctx, vid, lang)
		return DetailsLoadedMsg{Seq: seq, VideoID: vid, Details: d, Err: err}
	}
	return tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) startCommentsFetch(token string, appendPage bool) tea.Cmd {
	if s.Deps.Details == nil || strings.TrimSpace(token) == "" {
		return nil
	}
	if s.commentsCancel != nil {
		s.commentsCancel()
	}
	s.commentsSeq++
	seq := s.commentsSeq
	if appendPage {
		s.CommentsMoreLoading = true
	} else {
		s.CommentsLoading = true
		s.Comments = nil
		s.CommentsScroll = 0
	}
	s.CommentsErr = ""

	ctx, cancel := context.WithTimeout(s.appCtx, commentsTimeout)
	s.commentsCancel = cancel
	prov := s.Deps.Details
	lang := s.Lang

	cmd := func() tea.Msg {
		defer cancel()
		page, err := prov.FetchComments(ctx, token, lang)
		return CommentsLoadedMsg{Seq: seq, Append: appendPage, Page: page, Err: err}
	}
	return tea.Batch(cmd, s.ensureAnimTick())
}

// SetDetailsTab switches the active tab inside Video Details (0=Info, 1=Comments, 2=Related).
func (s *State) SetDetailsTab(tab int) (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if tab < 0 {
		tab = 2
	} else if tab > 2 {
		tab = 0
	}
	s.DetailsTab = tab
	if tab == 1 && len(s.Comments) == 0 && !s.CommentsLoading && s.Details.CommentsToken != "" {
		return s, s.startCommentsFetch(s.Details.CommentsToken, false)
	}
	return s, nil
}

// ToggleCommentsSort switches comment ordering between Top and Newest.
func (s *State) ToggleCommentsSort() (*State, tea.Cmd) {
	if s.DetailsTab != 1 {
		return s, nil
	}
	nextSort := "newest"
	toast := s.Catalog().App.ToastCommentsSortNew
	if s.CommentsSort == "newest" {
		nextSort = "top"
		toast = s.Catalog().App.ToastCommentsSortTop
	}
	tok := strings.TrimSpace(s.CommentsSortTokens[nextSort])
	if tok == "" {
		if nextSort == "top" {
			tok = strings.TrimSpace(s.Details.CommentsToken)
		}
	}
	if tok == "" {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreComments)
	}
	s.CommentsSort = nextSort
	return s, tea.Batch(s.toastCmd(toast), s.startCommentsFetch(tok, false))
}

// LoadMoreComments fetches the next page of comments when available.
func (s *State) LoadMoreComments() (*State, tea.Cmd) {
	if s.CommentsLoading || s.CommentsMoreLoading {
		return s, nil
	}
	if strings.TrimSpace(s.CommentsNextToken) == "" {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreComments)
	}
	return s, s.startCommentsFetch(s.CommentsNextToken, true)
}

// ActivateDetailsTimestamp seeks or plays the active details video at the selected timestamp.
func (s *State) ActivateDetailsTimestamp() (*State, tea.Cmd) {
	if len(s.Details.Timestamps) == 0 || s.DetailsTimestampIdx < 0 || s.DetailsTimestampIdx >= len(s.Details.Timestamps) {
		return s, s.toastCmd(s.Catalog().App.ToastNoTimestamps)
	}
	ts := s.Details.Timestamps[s.DetailsTimestampIdx]
	toast := i18n.Format(s.Catalog().App.ToastTimestampSeek, map[string]string{
		"time":  ts.Label,
		"title": ts.Title,
	})
	if s.Deps.Engine == nil {
		return s, s.toastCmd(toast)
	}
	if s.PlayerStatus.IsRunning && s.CurrentPlaying.ID == s.DetailsVideo.ID {
		return s.SeekAbsolutePos(ts.Seconds, toast)
	}
	if pf, ok := s.Deps.Engine.(playFromStarter); ok {
		v := s.DetailsVideo
		if v.Title == "" {
			v.Title = s.Details.Title
		}
		if v.Channel == "" {
			v.Channel = s.Details.Channel
		}
		if v.ChannelID == "" {
			v.ChannelID = s.Details.ChannelID
		}
		mode := "auto"
		if s.AudioOnly {
			mode = "audio"
		}
		ctx := s.appCtx
		return s, tea.Batch(s.toastCmd(toast), func() tea.Msg {
			if err := pf.PlayFrom(ctx, v, mode, ts.Seconds); err != nil {
				return ActionResultMsg{Err: err}
			}
			return PlayStartedMsg{}
		})
	}
	return s.playVideo(s.DetailsVideo, "auto")
}

func (s *State) handleDetailsKey(key string) (*State, tea.Cmd) {
	switch key {
	case "esc", "i", "I":
		s.ShowDetails = false
		return s, nil
	case "/":
		s.openSearchFocus(s.View == ViewSearch)
		return s, nil
	case "ctrl+p":
		return s.OpenPalette()
	case "1":
		return s.SetDetailsTab(0)
	case "2":
		return s.SetDetailsTab(1)
	case "3":
		return s.SetDetailsTab(2)
	case "h", "left", "[":
		return s.SetDetailsTab(s.DetailsTab - 1)
	case "l", "right", "]", "tab":
		return s.SetDetailsTab(s.DetailsTab + 1)
	case " ":
		if s.Deps.Engine != nil {
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.TogglePause(ctx) }, "")
		}
		return s, nil
	case ".", ">":
		return s.SeekRelative(10)
	case ",", "<":
		return s.SeekRelative(-10)
	case "+", "=":
		if s.Deps.Engine != nil {
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, 5) }, i18n.Format(s.Catalog().App.ToastVolumeUp, map[string]string{"delta": "5%"}))
		}
		return s, nil
	case "-":
		if s.Deps.Engine != nil {
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, -5) }, i18n.Format(s.Catalog().App.ToastVolumeDown, map[string]string{"delta": "5%"}))
		}
		return s, nil
	}

	switch s.DetailsTab {
	case 0: // Info
		switch key {
		case "j", "down":
			if len(s.Details.Timestamps) > 0 && s.DetailsScroll == 0 && s.DetailsTimestampIdx < len(s.Details.Timestamps)-1 {
				s.DetailsTimestampIdx++
			} else {
				s.DetailsScroll++
			}
			return s, nil
		case "k", "up":
			if s.DetailsScroll > 0 {
				s.DetailsScroll--
			} else if s.DetailsTimestampIdx > 0 {
				s.DetailsTimestampIdx--
			}
			return s, nil
		case "pgdown", "ctrl+d":
			s.DetailsScroll += 8
			return s, nil
		case "pgup", "ctrl+u":
			s.DetailsScroll = max(0, s.DetailsScroll-8)
			return s, nil
		case "home", "g":
			s.DetailsScroll = 0
			s.DetailsTimestampIdx = 0
			return s, nil
		case "enter":
			if len(s.Details.Timestamps) > 0 {
				return s.ActivateDetailsTimestamp()
			}
			return s.playVideo(s.DetailsVideo, "auto")
		}
	case 1: // Comments
		switch key {
		case "j", "down":
			s.CommentsScroll += 2
			return s, s.maybeAutoLoadMoreComments()
		case "k", "up":
			s.CommentsScroll = max(0, s.CommentsScroll-2)
			return s, nil
		case "pgdown", "ctrl+d":
			s.CommentsScroll += 10
			return s, s.maybeAutoLoadMoreComments()
		case "pgup", "ctrl+u":
			s.CommentsScroll = max(0, s.CommentsScroll-10)
			return s, nil
		case "home", "g":
			s.CommentsScroll = 0
			return s, nil
		case "s":
			return s.ToggleCommentsSort()
		case "N":
			return s.LoadMoreComments()
		}
	case 2: // Related
		switch key {
		case "j", "down":
			if len(s.Details.Related) > 0 && s.DetailsRelatedIdx < len(s.Details.Related)-1 {
				s.DetailsRelatedIdx++
			}
			return s, nil
		case "k", "up":
			if s.DetailsRelatedIdx > 0 {
				s.DetailsRelatedIdx--
			}
			return s, nil
		case "enter":
			if s.DetailsRelatedIdx >= 0 && s.DetailsRelatedIdx < len(s.Details.Related) {
				rel := s.Details.Related[s.DetailsRelatedIdx]
				_, playCmd := s.playVideo(rel, "auto")
				detCmd := s.startDetailsFetch(rel)
				return s, tea.Batch(playCmd, detCmd)
			}
			return s, nil
		case "q":
			if s.DetailsRelatedIdx >= 0 && s.DetailsRelatedIdx < len(s.Details.Related) {
				return s.enqueueVideo(s.Details.Related[s.DetailsRelatedIdx])
			}
			return s, nil
		case "w":
			if s.DetailsRelatedIdx >= 0 && s.DetailsRelatedIdx < len(s.Details.Related) {
				return s.ToggleSaveVideo(s.Details.Related[s.DetailsRelatedIdx])
			}
			return s, nil
		case "g":
			if s.DetailsRelatedIdx >= 0 && s.DetailsRelatedIdx < len(s.Details.Related) {
				rel := s.Details.Related[s.DetailsRelatedIdx]
				s.ShowDetails = false
				return s.openChannelVideo(rel)
			}
			return s, nil
		}
	}
	return s, nil
}

func (s *State) maybeAutoLoadMoreComments() tea.Cmd {
	if s.CommentsLoading || s.CommentsMoreLoading || strings.TrimSpace(s.CommentsNextToken) == "" {
		return nil
	}
	// Trigger proactively as user scrolls near bottom.
	approxLines := len(s.Comments) * 4
	if approxLines > 0 && s.CommentsScroll >= max(0, approxLines-12) {
		return s.startCommentsFetch(s.CommentsNextToken, true)
	}
	return nil
}

func (s *State) enqueueVideo(v model.Video) (*State, tea.Cmd) {
	if s.Deps.Engine == nil || strings.TrimSpace(v.ID) == "" {
		return s, nil
	}
	for _, q := range s.Queue {
		if q.ID == v.ID {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastQueued, map[string]string{"count": strconvItoa(len(s.Queue)), "title": v.Title}))
		}
	}
	s.Queue = append(s.Queue, v)
	eng := s.Deps.Engine
	ctx := s.appCtx
	toast := s.toastCmd(i18n.Format(s.Catalog().App.ToastQueued, map[string]string{"count": strconvItoa(len(s.Queue)), "title": v.Title}))
	enqCmd := func() tea.Msg {
		if err := eng.Enqueue(ctx, v); err != nil {
			return ActionResultMsg{Err: err}
		}
		return nil
	}
	return s, tea.Batch(toast, enqCmd)
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (s *State) detailsPanelHit(x, y int) (inside bool, closeHit bool, tabHit int, sortHit bool, tsIdx int, relIdx int) {
	tabHit = -1
	tsIdx = -1
	relIdx = -1
	leftX, topY, boxW, boxH, _ := s.detailsPanelBounds()
	if boxW <= 0 || x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return false, false, -1, false, -1, -1
	}
	inside = true
	// Row 1 inside panel (y == topY+1): tab bar + [✕] on right
	if y == topY+1 {
		if x >= leftX+boxW-6 && x <= leftX+boxW-2 {
			return true, true, -1, false, -1, -1
		}
		relX := x - (leftX + 1)
		switch {
		case relX >= 1 && relX <= 8:
			return true, false, 0, false, -1, -1
		case relX >= 9 && relX <= 24:
			return true, false, 1, false, -1, -1
		case relX >= 25 && relX <= 42:
			return true, false, 2, false, -1, -1
		}
		return true, false, -1, false, -1, -1
	}
	if s.DetailsTab == 1 && y == topY+3 {
		// Sort toggle row at top of comments body
		if x >= leftX+boxW-18 {
			return true, false, -1, true, -1, -1
		}
	}
	if s.DetailsTab == 0 && len(s.Details.Timestamps) > 0 && s.DetailsScroll == 0 {
		// Info body starts at y == topY+3; title+meta+divider take ~4 rows, timestamps start at topY+7
		tsStartY := topY + 8
		rel := y - tsStartY
		maxShow := min(len(s.Details.Timestamps), 8)
		if rel >= 0 && rel < maxShow {
			tsIdx = rel
		}
	}
	if s.DetailsTab == 2 && len(s.Details.Related) > 0 {
		// Match buildDetailsContent & buildDetailsRelatedBody scroll window.
		bodyH := max(1, boxH-2)
		areaH := max(1, bodyH-3)
		visItems := max(1, areaH/3)
		start := 0
		if s.DetailsRelatedIdx >= visItems {
			start = s.DetailsRelatedIdx - visItems + 1
		}
		end := min(len(s.Details.Related), start+visItems)
		itemStartY := topY + 3
		if y >= itemStartY && y < itemStartY+areaH {
			relRow := (y - itemStartY) / 3
			idx := start + relRow
			if relRow >= 0 && idx >= start && idx < end {
				relIdx = idx
			}
		}
	}
	return inside, closeHit, tabHit, sortHit, tsIdx, relIdx
}
