package app

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/mattn/go-runewidth"
)

const (
	fullSidebarMinW = 140
	miniGuideMinW   = 100
	fullSidebarW    = 26
	miniGuideW      = 10
	cardW           = 30
	cardGap         = 2
	searchRowH      = 9
)

func (s *State) handleMouse(msg tea.MouseMsg) (*State, tea.Cmd) {
	switch {
	case msg.Action == tea.MouseActionRelease:
		if s.SeekDragging {
			s.SeekDragging = false
		}
		return s, nil

	case msg.Button == tea.MouseButtonWheelDown:
		s.SeekDragging = false
		if s.ShowHelp || s.ShowStillWatching {
			return s, nil
		}
		if s.ShowPalette {
			if cmds := s.FilteredPaletteCommands(); len(cmds) > 0 {
				s.PaletteIdx = (s.PaletteIdx + 1) % len(cmds)
			}
			return s, nil
		}
		if s.ShowSearchFilters {
			s.SearchFilterRow = (s.SearchFilterRow + 1) % 6
			return s, nil
		}
		if s.ShowPlaylistModal {
			if !s.PlaylistCreating {
				total := len(s.PlaylistModalItems) + 1
				s.PlaylistModalIdx = (s.PlaylistModalIdx + 1) % total
			}
			return s, nil
		}
		if s.Focus == FocusSearch {
			if len(s.SearchSuggestions) > 0 {
				s.SuggestIdx = (s.SuggestIdx + 1) % len(s.SearchSuggestions)
				return s, nil
			}
			if s.SearchDraft != "" {
				return s, nil
			}
			s.Focus = FocusMain
			s.SuggestIdx = -1
		}
		if s.ShowQualityModal {
			if s.QualityIdx < len(QualityOptions)-1 {
				s.QualityIdx++
			}
			return s, nil
		}
		if s.ShowQueue {
			qW := s.QueueSideWidth()
			if qW == 0 || (msg.X >= s.Width-qW && msg.Y >= 3) {
				s.scrollQueueBy(1, msg.X, msg.Y)
				return s, nil
			}
		}
		if s.ShowSettings {
			s.SettingsIdx = (s.SettingsIdx + 1) % SettingsRowCount
			return s, nil
		}
		if s.ShowChapters {
			if len(s.Chapters) > 0 && s.ChapterIdx < len(s.Chapters)-1 {
				s.ChapterIdx++
			}
			return s, nil
		}
		if s.ShowLyrics && (s.LyricsFullscreen || s.LyricsSideWidth() == 0 || msg.X >= s.Width-s.LyricsSideWidth()) {
			s.ScrollLyrics(2)
			return s, nil
		}
		if s.ShowDetails {
			dW := s.DetailsSideWidth()
			if dW == 0 || (msg.X >= s.Width-dW && msg.Y >= 3) {
				switch s.DetailsTab {
				case 0:
					s.DetailsScroll += 2
				case 1:
					s.CommentsScroll += 2
					return s, s.maybeAutoLoadMoreComments()
				case 2:
					if len(s.Details.Related) > 0 && s.DetailsRelatedIdx < len(s.Details.Related)-1 {
						s.DetailsRelatedIdx++
					}
				}
				return s, nil
			}
		}
		s.scrollMainBy(1)
		var moreCmd tea.Cmd
		switch s.View {
		case ViewHome:
			moreCmd = s.maybeAutoLoadMoreHome()
		case ViewSearch:
			moreCmd = s.maybeAutoLoadMoreSearch()
		case ViewChannel:
			moreCmd = s.maybeAutoLoadMoreChannel()
		case ViewPlaylist:
			moreCmd = s.maybeAutoLoadMorePlaylist()
		}
		return s, tea.Batch(s.enrichVisibleMetadataCmd(s.VisibleItems(), s.activeIdx()), moreCmd)

	case msg.Button == tea.MouseButtonWheelUp:
		s.SeekDragging = false
		if s.ShowHelp || s.ShowStillWatching {
			return s, nil
		}
		if s.ShowPalette {
			if cmds := s.FilteredPaletteCommands(); len(cmds) > 0 {
				s.PaletteIdx = (s.PaletteIdx + len(cmds) - 1) % len(cmds)
			}
			return s, nil
		}
		if s.ShowSearchFilters {
			s.SearchFilterRow = (s.SearchFilterRow + 6 - 1) % 6
			return s, nil
		}
		if s.ShowPlaylistModal {
			if !s.PlaylistCreating {
				total := len(s.PlaylistModalItems) + 1
				s.PlaylistModalIdx = (s.PlaylistModalIdx + total - 1) % total
			}
			return s, nil
		}
		if s.Focus == FocusSearch {
			if len(s.SearchSuggestions) > 0 {
				if s.SuggestIdx <= 0 {
					s.SuggestIdx = len(s.SearchSuggestions) - 1
				} else {
					s.SuggestIdx--
				}
				return s, nil
			}
			if s.SearchDraft != "" {
				return s, nil
			}
			s.Focus = FocusMain
			s.SuggestIdx = -1
		}
		if s.ShowQualityModal {
			if s.QualityIdx > 0 {
				s.QualityIdx--
			}
			return s, nil
		}
		if s.ShowQueue {
			qW := s.QueueSideWidth()
			if qW == 0 || (msg.X >= s.Width-qW && msg.Y >= 3) {
				s.scrollQueueBy(-1, msg.X, msg.Y)
				return s, nil
			}
		}
		if s.ShowSettings {
			s.SettingsIdx = (s.SettingsIdx + SettingsRowCount - 1) % SettingsRowCount
			return s, nil
		}
		if s.ShowChapters {
			if s.ChapterIdx > 0 {
				s.ChapterIdx--
			}
			return s, nil
		}
		if s.ShowLyrics && (s.LyricsFullscreen || s.LyricsSideWidth() == 0 || msg.X >= s.Width-s.LyricsSideWidth()) {
			s.ScrollLyrics(-2)
			return s, nil
		}
		if s.ShowDetails {
			dW := s.DetailsSideWidth()
			if dW == 0 || (msg.X >= s.Width-dW && msg.Y >= 3) {
				switch s.DetailsTab {
				case 0:
					s.DetailsScroll = max(0, s.DetailsScroll-2)
				case 1:
					s.CommentsScroll = max(0, s.CommentsScroll-2)
				case 2:
					if s.DetailsRelatedIdx > 0 {
						s.DetailsRelatedIdx--
					}
				}
				return s, nil
			}
		}
		s.scrollMainBy(-1)
		return s, s.enrichVisibleMetadataCmd(s.VisibleItems(), s.activeIdx())

	case msg.Action == tea.MouseActionMotion:
		return s.handleMouseMotion(msg.X, msg.Y)

	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
		return s.handleLeftClick(msg.X, msg.Y)
	}
	return s, nil
}

type mouseHitSnapshot struct {
	width             int
	height            int
	view              ViewMode
	focus             FocusArea
	hasPlayerBar      bool
	showHelp          bool
	showStillWatching bool
	stillWatchingIdx  int
	stillWatchLeftX   int
	stillWatchTopY    int
	stillWatchBoxW    int
	stillWatchBoxH    int
	stillWatchBtnY    int
	stillWatchContX0  int
	stillWatchContX1  int
	stillWatchPauseX0 int
	stillWatchPauseX1 int
	showPalette       bool
	showSearchFilters bool
	showPlaylistModal bool
	showSettings      bool
	settingsIdx       int
	settingsLeftX     int
	settingsTopY      int
	settingsBoxW      int
	settingsBoxH      int
	settingsScroll    int
	settingsVisBodyH  int
	settingsLines     []SettingsDisplayLine
	showQualityModal  bool
	qualityIdx        int
	qualityOptsCount  int
	showQueue         bool
	queueIdx          int
	queueScroll       int
	playlistLen       int
	showChapters      bool
	chapterIdx        int
	chaptersLen       int
	showLyrics        bool
	lyricsFullscreen  bool
	lyricsHoverIdx    int
	lyricsGeom        LyricsFullscreenGeom
	seekDragging      bool
	showDetails       bool
	detailsTab        int
	detailsRelatedIdx int
	detailsRelatedLen int
	suggestIdx        int
	suggestionsLen    int
	visibleLen        int
	activeListIdx     int
	activeListScroll  int
	scrollOffset      int
}

func (s *State) buildMouseSnapshot() *mouseHitSnapshot {
	snap := &mouseHitSnapshot{
		width:             s.Width,
		height:            s.Height,
		view:              s.View,
		focus:             s.Focus,
		hasPlayerBar:      s.HasPlayerBar(),
		showHelp:          s.ShowHelp,
		showStillWatching: s.ShowStillWatching,
		stillWatchingIdx:  s.StillWatchingIdx,
		showPalette:       s.ShowPalette,
		showSearchFilters: s.ShowSearchFilters,
		showPlaylistModal: s.ShowPlaylistModal,
		showSettings:      s.ShowSettings,
		settingsIdx:       s.SettingsIdx,
		showQualityModal:  s.ShowQualityModal,
		qualityIdx:        s.QualityIdx,
		qualityOptsCount:  len(QualityOptions),
		showQueue:         s.ShowQueue,
		queueIdx:          s.QueueIdx,
		queueScroll:       s.QueueScroll,
		playlistLen:       len(s.MPVPlaylist),
		showChapters:      s.ShowChapters,
		chapterIdx:        s.ChapterIdx,
		chaptersLen:       len(s.Chapters),
		showLyrics:        s.ShowLyrics,
		lyricsFullscreen:  s.LyricsFullscreen,
		lyricsHoverIdx:    s.LyricsHoverIdx,
		seekDragging:      s.SeekDragging,
		showDetails:       s.ShowDetails,
		detailsTab:        s.DetailsTab,
		detailsRelatedIdx: s.DetailsRelatedIdx,
		detailsRelatedLen: len(s.Details.Related),
		suggestIdx:        s.SuggestIdx,
		suggestionsLen:    len(s.SearchSuggestions),
		visibleLen:        len(s.VisibleItems()),
		activeListIdx:     s.ActiveListIndex(),
		activeListScroll:  s.ActiveListScroll(),
		scrollOffset:      s.ScrollOffset,
	}
	if s.ShowStillWatching {
		snap.stillWatchLeftX, snap.stillWatchTopY, snap.stillWatchBoxW, snap.stillWatchBoxH,
			snap.stillWatchBtnY, snap.stillWatchContX0, snap.stillWatchContX1,
			snap.stillWatchPauseX0, snap.stillWatchPauseX1 = s.StillWatchingModalBounds()
	}
	if s.ShowSettings {
		snap.settingsLeftX, snap.settingsTopY, snap.settingsBoxW, snap.settingsBoxH,
			snap.settingsScroll, snap.settingsVisBodyH, snap.settingsLines = s.SettingsModalWindow()
	}
	if s.ShowLyrics && s.LyricsFullscreen {
		snap.lyricsGeom = s.LyricsFullscreenLayout()
	}
	return snap
}

func (s *State) syncMouseSnapshot() {
	if s == nil {
		return
	}
	s.mouseSnap.Store(s.buildMouseSnapshot())
}

func (s *State) wouldMouseMotionChangeAtomic(x, y int) bool {
	if s == nil {
		return false
	}
	snap := s.mouseSnap.Load()
	if snap == nil {
		return true
	}
	return snap.wouldMotionChange(x, y)
}

func (snap *mouseHitSnapshot) sidebarWidth() int {
	if snap.width >= fullSidebarMinW {
		return fullSidebarW
	}
	if snap.width >= miniGuideMinW {
		return miniGuideW
	}
	return 0
}

func (snap *mouseHitSnapshot) lyricsSideWidth() int {
	if !snap.showLyrics || snap.lyricsFullscreen || snap.width < miniGuideMinW {
		return 0
	}
	remW := snap.width - snap.sidebarWidth()
	lyricsSideW := min(44, max(28, remW/3))
	if remW-lyricsSideW < 36 {
		return 0
	}
	return lyricsSideW
}

func (snap *mouseHitSnapshot) queueSideWidth() int {
	if !snap.showQueue || snap.width < miniGuideMinW {
		return 0
	}
	remW := snap.width - snap.sidebarWidth()
	queueSideW := min(52, max(38, remW*38/100))
	if remW-queueSideW < 36 {
		return 0
	}
	return queueSideW
}

func (snap *mouseHitSnapshot) detailsSideWidth() int {
	if !snap.showDetails || snap.width < miniGuideMinW {
		return 0
	}
	remW := snap.width - snap.sidebarWidth()
	w := min(52, max(34, remW*38/100))
	if remW-w < 36 {
		return 0
	}
	return w
}

func (snap *mouseHitSnapshot) mainInnerWidth() int {
	remW := snap.width - snap.sidebarWidth() - snap.lyricsSideWidth() - snap.queueSideWidth() - snap.detailsSideWidth()
	return max(10, remW-2)
}

func (snap *mouseHitSnapshot) mainOriginX() int {
	return snap.sidebarWidth() + 1
}

func (snap *mouseHitSnapshot) gridCols() int {
	cols := (snap.mainInnerWidth() + 2) / 32
	if cols < 1 {
		return 1
	}
	return cols
}

func (snap *mouseHitSnapshot) gridCardWidth() int {
	innerMainW := snap.mainInnerWidth()
	cols := snap.gridCols()
	if innerMainW <= 0 || cols <= 0 {
		return cardW
	}
	w := (innerMainW - (cols-1)*cardGap) / cols
	if w < cardW {
		if innerMainW < cardW {
			return innerMainW
		}
		return cardW
	}
	return w
}

func (snap *mouseHitSnapshot) gridCardHeight() int {
	innerW := max(4, snap.gridCardWidth()-4)
	thumbH := max(7, min(11, innerW*9/32))
	return thumbH + 7
}

func (snap *mouseHitSnapshot) bodyHeight() int {
	if snap.height <= 0 {
		return 0
	}
	chrome := 5
	if snap.view == ViewSearch {
		chrome = 4
	}
	if snap.hasPlayerBar {
		chrome += 5
	}
	return max(1, snap.height-chrome)
}

func (snap *mouseHitSnapshot) settingsModalRowAt(x, y int) (int, bool) {
	if x < snap.settingsLeftX || x >= snap.settingsLeftX+snap.settingsBoxW || y < snap.settingsTopY || y >= snap.settingsTopY+snap.settingsBoxH {
		return -1, false
	}
	bodyStartY := snap.settingsTopY + 1 + 2
	rel := y - bodyStartY
	if rel >= 0 && rel < snap.settingsVisBodyH {
		linePos := snap.settingsScroll + rel
		if linePos >= 0 && linePos < len(snap.settingsLines) && snap.settingsLines[linePos].SettingIdx >= 0 {
			return snap.settingsLines[linePos].SettingIdx, true
		}
	}
	return -1, true
}

func (snap *mouseHitSnapshot) qualityModalRowAt(x, y int) (int, bool) {
	boxW := min(68, max(38, snap.width-8))
	boxH := snap.qualityOptsCount + 6
	leftX := (snap.width - boxW) / 2
	topY := (snap.height - boxH) / 2
	optStartY := topY + 3
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	optIdx := y - optStartY
	if optIdx >= 0 && optIdx < snap.qualityOptsCount {
		return optIdx, true
	}
	return -1, true
}

func (snap *mouseHitSnapshot) queueSideRowAt(x, y int) (int, bool, bool) {
	panelW := snap.queueSideWidth()
	if panelW <= 0 {
		return -1, false, false
	}
	panelX := snap.width - panelW
	topY := 3
	panelH := snap.height - topY
	if snap.hasPlayerBar {
		panelH -= 5
	}
	if panelH < 4 {
		panelH = 4
	}
	visItems := queueSideVisibleCount(panelH)
	maxStart := max(0, snap.playlistLen-visItems)
	start := snap.queueScroll
	if start < 0 {
		start = 0
	} else if start > maxStart {
		start = maxStart
	}
	end := min(snap.playlistLen, start+visItems)
	if x < panelX || x >= panelX+panelW || y < topY || y >= topY+panelH {
		return -1, false, false
	}
	if y == topY+1 && x >= panelX+panelW-6 && x <= panelX+panelW-2 {
		return -1, true, true
	}
	itemAreaTop := topY + 3
	if y >= itemAreaTop && y < topY+panelH-2 {
		itemIdx := start + (y-itemAreaTop)/4
		if itemIdx >= start && itemIdx < end {
			return itemIdx, true, false
		}
	}
	return -1, true, false
}

func (snap *mouseHitSnapshot) queueModalRowAt(x, y int) (int, bool) {
	n := snap.playlistLen
	maxVisible := max(4, min(n, snap.height-10))
	if n == 0 {
		maxVisible = 1
	}
	maxStart := max(0, n-maxVisible)
	start := snap.queueScroll
	if start < 0 {
		start = 0
	} else if start > maxStart {
		start = maxStart
	}
	end := min(n, start+maxVisible)
	visRows := max(1, end-start)
	boxW := min(72, max(38, snap.width-8))
	boxH := visRows + 6
	leftX := (snap.width - boxW) / 2
	topY := (snap.height - boxH) / 2
	optStartY := topY + 3
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	rel := y - optStartY
	if rel >= 0 && start+rel < end {
		return start + rel, true
	}
	return -1, true
}

func (snap *mouseHitSnapshot) chaptersModalRowAt(x, y int) (int, bool) {
	maxVisible := max(4, min(snap.chaptersLen, snap.height-10))
	start := 0
	if snap.chapterIdx >= maxVisible {
		start = snap.chapterIdx - maxVisible + 1
	}
	end := min(snap.chaptersLen, start+maxVisible)
	boxW := min(66, max(34, snap.width-8))
	boxH := (end - start) + 6
	leftX := (snap.width - boxW) / 2
	topY := (snap.height - boxH) / 2
	optStartY := topY + 3
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	rel := y - optStartY
	if rel >= 0 && start+rel < end {
		return start + rel, true
	}
	return -1, true
}

func (snap *mouseHitSnapshot) suggestionRowAt(x, y int) (int, bool) {
	if snap.focus != FocusSearch || snap.suggestionsLen == 0 {
		return -1, false
	}
	sideW := snap.sidebarWidth()
	panelW := snap.mainInnerWidth() + 2
	sugCount := min(6, snap.suggestionsLen)
	sugH := sugCount + 2
	maxBody := snap.height - 3
	if snap.hasPlayerBar {
		maxBody -= 5
	}
	if maxBody-sugH < 4 {
		sugH = max(0, maxBody-4)
	}
	if sugH < 3 {
		return -1, false
	}
	if x < sideW || x >= sideW+panelW || y < 3 || y >= 3+sugH {
		return -1, false
	}
	rel := y - 4
	maxItems := min(snap.suggestionsLen, sugH-2)
	if rel >= 0 && rel < maxItems {
		return rel, true
	}
	return -1, true
}

func (snap *mouseHitSnapshot) videoIndexAt(x, y int) (int, bool) {
	topY := 5
	if snap.view == ViewSearch {
		topY = 4
	}
	if y < topY || snap.visibleLen == 0 {
		return 0, false
	}
	mainX := snap.mainOriginX()
	innerW := snap.mainInnerWidth()
	if x < mainX || x >= mainX+innerW {
		return 0, false
	}
	relY := y - topY
	bodyH := snap.bodyHeight()
	if bodyH <= 0 || relY >= bodyH {
		return 0, false
	}
	if snap.view == ViewSearch || snap.view == ViewChannel || snap.view == ViewPlaylist {
		visibleCount := max(1, bodyH/searchRowH)
		if bodyH-visibleCount*searchRowH >= searchRowH/3 {
			visibleCount++
		}
		rowOffset := relY / searchRowH
		if rowOffset < 0 || rowOffset >= visibleCount {
			return 0, false
		}
		startIdx := max(0, snap.activeListScroll)
		idx := startIdx + rowOffset
		if idx >= 0 && idx < snap.visibleLen {
			return idx, true
		}
		return 0, false
	}
	cols := snap.gridCols()
	cW := snap.gridCardWidth()
	stepW := cW + cardGap
	relX := x - mainX
	col := relX / stepW
	if col < 0 || col >= cols || relX%stepW >= cW {
		return 0, false
	}
	cH := snap.gridCardHeight()
	visibleRows := max(1, bodyH/cH)
	if bodyH-visibleRows*cH >= cH/3 {
		visibleRows++
	}
	rowOffset := relY / cH
	if rowOffset < 0 || rowOffset >= visibleRows {
		return 0, false
	}
	startRow := max(0, snap.scrollOffset)
	row := startRow + rowOffset
	idx := row*cols + col
	if idx >= 0 && idx < snap.visibleLen {
		return idx, true
	}
	return 0, false
}

func (snap *mouseHitSnapshot) wouldMotionChange(x, y int) bool {
	if snap.seekDragging {
		return true
	}
	if snap.showStillWatching {
		if y == snap.stillWatchBtnY {
			if x >= snap.stillWatchContX0 && x <= snap.stillWatchContX1 {
				return snap.stillWatchingIdx != 0
			}
			if x >= snap.stillWatchPauseX0 && x <= snap.stillWatchPauseX1 {
				return snap.stillWatchingIdx != 1
			}
		}
		return false
	}
	if snap.showHelp || snap.showPalette || snap.showSearchFilters || snap.showPlaylistModal {
		return false
	}
	if snap.showSettings {
		idx, inside := snap.settingsModalRowAt(x, y)
		return inside && idx >= 0 && idx != snap.settingsIdx
	}
	if snap.showQualityModal {
		idx, inside := snap.qualityModalRowAt(x, y)
		return inside && idx >= 0 && idx != snap.qualityIdx
	}
	if snap.showQueue && snap.queueSideWidth() == 0 {
		idx, inside := snap.queueModalRowAt(x, y)
		return inside && idx >= 0 && idx != snap.queueIdx
	}
	if snap.showChapters {
		idx, inside := snap.chaptersModalRowAt(x, y)
		return inside && idx >= 0 && idx != snap.chapterIdx
	}
	if snap.showLyrics && snap.lyricsFullscreen {
		return snap.lyricsGeom.VerseAt(x, y) != snap.lyricsHoverIdx
	}
	if snap.showLyrics && !snap.lyricsFullscreen && snap.lyricsSideWidth() == 0 {
		return false
	}
	if snap.showDetails {
		if dW := snap.detailsSideWidth(); dW == 0 || x >= snap.width-dW {
			return false
		}
	}
	if snap.showQueue {
		if qW := snap.queueSideWidth(); qW > 0 {
			if idx, inside, _ := snap.queueSideRowAt(x, y); inside {
				return idx >= 0 && idx != snap.queueIdx
			}
		}
	}
	if snap.focus == FocusSearch {
		idx, inside := snap.suggestionRowAt(x, y)
		return inside && idx >= 0 && idx != snap.suggestIdx
	}
	idx, ok := snap.videoIndexAt(x, y)
	if !ok {
		return false
	}
	return snap.focus != FocusMain || idx != snap.activeListIdx
}

// WouldMouseMotionChange reports whether a MouseActionMotion event at (x, y)
// would change hover selection or modal cursor state, allowing the program
// event filter to skip redundant no-op motion redraws while preserving behavior.
func (s *State) WouldMouseMotionChange(x, y int) bool {
	if s == nil {
		return false
	}
	if s.programFilterAttached.Load() {
		return s.wouldMouseMotionChangeAtomic(x, y)
	}
	return s.buildMouseSnapshot().wouldMotionChange(x, y)
}

func (s *State) handleMouseMotion(x, y int) (*State, tea.Cmd) {
	if s.SeekDragging {
		if target, ok := s.seekTargetFromX(x); ok {
			s.RegisterUserActivity()
			return s.SeekAbsolutePos(target, "")
		}
		s.SeekDragging = false
		return s, nil
	}
	if s.ShowHelp || s.ShowStillWatching || s.ShowPalette || s.ShowSearchFilters || s.ShowPlaylistModal {
		return s, nil
	}
	if s.ShowSettings {
		if idx, inside := s.settingsModalRowAt(x, y); inside && idx >= 0 {
			s.SettingsIdx = idx
		}
		return s, nil
	}
	if s.ShowQualityModal {
		if idx, inside := s.qualityModalRowAt(x, y); inside && idx >= 0 {
			s.QualityIdx = idx
		}
		return s, nil
	}
	if s.ShowQueue && s.QueueSideWidth() == 0 {
		if idx, inside := s.queueModalRowAt(x, y); inside && idx >= 0 {
			s.QueueIdx = idx
		}
		return s, nil
	}
	if s.ShowChapters {
		if idx, inside := s.chaptersModalRowAt(x, y); inside && idx >= 0 {
			s.ChapterIdx = idx
		}
		return s, nil
	}
	if s.ShowLyrics && s.LyricsFullscreen {
		geom := s.LyricsFullscreenLayout()
		s.LyricsHoverIdx = geom.VerseAt(x, y)
		return s, nil
	}
	if s.isLyricsModalOpen() {
		return s, nil
	}
	if s.ShowDetails {
		if dW := s.DetailsSideWidth(); dW == 0 || x >= s.Width-dW {
			return s, nil
		}
	}
	if s.ShowQueue {
		if qW := s.QueueSideWidth(); qW > 0 {
			if idx, inside, _ := s.queueSideRowAt(x, y); inside {
				if idx >= 0 {
					s.QueueIdx = idx
				}
				return s, nil
			}
		}
	}

	if s.Focus == FocusSearch {
		if idx, inside := s.suggestionRowAt(x, y); inside && idx >= 0 {
			s.SuggestIdx = idx
		}
		return s, nil
	}

	if idx, ok := s.videoIndexAt(x, y, false); ok {
		s.Focus = FocusMain
		s.HoverSelection(idx)
	}
	return s, nil
}

func (s *State) playerSeekBarBounds() (barStart, barW int, ok bool) {
	if s == nil || s.PlayerStatus.Duration <= 0 || (!s.HasPlayerBar() && !s.LyricsFullscreenHasPlayerBar()) {
		return 0, 0, false
	}
	posLen := len(formatClockApp(s.PlayerStatus.TimePos))
	durLen := len(formatClockApp(s.PlayerStatus.Duration))
	innerW := max(10, s.Width-2)
	barW = max(8, innerW-posLen-durLen-6)
	barStart = 4 + posLen
	return barStart, barW, true
}

func (s *State) seekTargetFromX(x int) (float64, bool) {
	barStart, barW, ok := s.playerSeekBarBounds()
	if !ok {
		return 0, false
	}
	ratio := float64(x-barStart) / float64(max(1, barW-1))
	if ratio < 0 {
		ratio = 0
	} else if ratio > 1 {
		ratio = 1
	}
	return ratio * s.PlayerStatus.Duration, true
}

func (s *State) handlePlayerBarClick(x, y int) (*State, tea.Cmd) {
	layout := s.PlayerBarLayout()
	if y == s.Height-4 && layout.HasQueue && x >= layout.QueueX0 && x <= layout.QueueX1 {
		return s.ToggleQueue()
	}
	if y == s.Height-3 {
		if barStart, barW, ok := s.playerSeekBarBounds(); ok && x >= barStart && x < barStart+barW {
			s.SeekDragging = true
			target, _ := s.seekTargetFromX(x)
			return s.SeekAbsolutePos(target, "⏩ "+formatClockApp(target))
		}
	}
	if y == s.Height-2 {
		switch {
		case x >= layout.LikeX0 && x <= layout.LikeX1:
			return s.ToggleLikeActive()
		case x >= layout.SaveX0 && x <= layout.SaveX1:
			return s.ToggleSaveActive()
		case x >= layout.SubX0 && x <= layout.SubX1:
			return s.ToggleSubscribeActive()
		case x >= layout.PrevX0 && x <= layout.PrevX1:
			return s.PrevTrack()
		case x >= layout.Back10X0 && x <= layout.Back10X1:
			return s.SeekRelative(-10)
		case x >= layout.PlayPauseX0 && x <= layout.PlayPauseX1:
			if s.Deps.Engine == nil {
				return s, nil
			}
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.TogglePause(ctx) }, "")
		case x >= layout.Fwd10X0 && x <= layout.Fwd10X1:
			return s.SeekRelative(10)
		case x >= layout.NextX0 && x <= layout.NextX1:
			return s.NextTrack()
		case layout.ShowExtras && x >= layout.LyricsX0 && x <= layout.LyricsX1:
			if s.ShowLyrics && s.LyricsFullscreen {
				s.LyricsFullscreen = false
				s.LyricsScroll = 0
				s.LyricsCursor = -1
				s.LyricsHoverIdx = -1
				return s, nil
			}
			return s.ToggleLyrics()
		case layout.ShowExtras && x >= layout.LyricsFSX0 && x <= layout.LyricsFSX1:
			return s.ToggleLyricsFullscreen()
		case layout.ShowExtras && x >= layout.LoopX0 && x <= layout.LoopX1:
			return s.ToggleLoop()
		case layout.ShowVol && x >= layout.VolDownX0 && x <= layout.VolDownX1:
			if s.Deps.Engine == nil {
				return s, nil
			}
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, -5) }, i18n.Format(s.Catalog().App.ToastVolumeDown, map[string]string{"delta": "5%"}))
		case layout.ShowVol && x >= layout.VolUpX0 && x <= layout.VolUpX1:
			if s.Deps.Engine == nil {
				return s, nil
			}
			return s, s.engineCmd(func(ctx context.Context) error { return s.Deps.Engine.AddVolume(ctx, 5) }, i18n.Format(s.Catalog().App.ToastVolumeUp, map[string]string{"delta": "5%"}))
		}
	}
	return s, nil
}

func (s *State) handleLeftClick(x, y int) (*State, tea.Cmd) {
	s.SeekDragging = false
	if s.ShowPalette {
		leftX, topY, boxW, boxH, listStartY := s.PaletteModalBounds()
		if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
			s.CloseAllModals()
			return s, nil
		}
		cmds := s.FilteredPaletteCommands()
		maxVis := min(10, len(cmds))
		start := 0
		if s.PaletteIdx >= maxVis {
			start = s.PaletteIdx - maxVis + 1
		}
		row := y - listStartY
		if row >= 0 && start+row < len(cmds) {
			id := cmds[start+row].ID
			s.CloseAllModals()
			return s.ExecutePaletteCommand(id)
		}
		return s, nil
	}
	if s.ShowHelp {
		s.ShowHelp = false
		return s, nil
	}
	if s.ShowQualityModal {
		idx, inside := s.qualityModalRowAt(x, y)
		if !inside {
			s.ShowQualityModal = false
			return s, nil
		}
		if idx >= 0 && idx < len(QualityOptions) {
			return s.ApplyQualityOption(idx)
		}
		return s, nil
	}
	if s.ShowQueue {
		if qW := s.QueueSideWidth(); qW > 0 {
			if idx, inside, closeHit := s.queueSideRowAt(x, y); inside {
				if closeHit {
					s.ShowQueue = false
					return s, nil
				}
				if idx >= 0 && idx < len(s.MPVPlaylist) {
					return s.playQueueAt(idx, false)
				}
				return s, nil
			}
		} else {
			idx, inside := s.queueModalRowAt(x, y)
			if !inside {
				s.ShowQueue = false
				return s, nil
			}
			_, _, boxW, leftX, topY, _, _ := s.QueueModalWindow()
			if y == topY+1 && x >= leftX+boxW-6 && x <= leftX+boxW-2 {
				s.ShowQueue = false
				return s, nil
			}
			if idx >= 0 && idx < len(s.MPVPlaylist) {
				return s.playQueueAt(idx, true)
			}
			return s, nil
		}
	}
	if s.ShowChapters {
		idx, inside := s.chaptersModalRowAt(x, y)
		if !inside {
			s.ShowChapters = false
			return s, nil
		}
		if idx >= 0 && idx < len(s.Chapters) && s.Deps.Engine != nil {
			ch := s.Chapters[idx]
			s.ChapterIdx = idx
			s.ShowChapters = false
			if cp, ok := s.Deps.Engine.(chaptersProvider); ok {
				return s, s.engineCmd(func(ctx context.Context) error {
					return cp.SeekAbsolute(ctx, ch.Time)
				}, i18n.Format(s.Catalog().App.ToastChapterFmt, map[string]string{"title": ch.Title}))
			}
		}
		return s, nil
	}
	if s.ShowSettings {
		idx, inside := s.settingsModalRowAt(x, y)
		if !inside {
			s.ShowSettings = false
			return s, nil
		}
		if idx >= 0 && idx < SettingsRowCount {
			s.SettingsIdx = idx
			return s.AdjustSetting(idx, 1)
		}
		return s, nil
	}
	if s.ShowSearchFilters {
		leftX, topY, boxW, boxH := s.SearchFiltersModalBounds()
		if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
			s.ShowSearchFilters = false
			return s, nil
		}
		rel := y - (topY + 3)
		if rel >= 0 && rel < 4 {
			s.SearchFilterRow = rel
			s.adjustSearchFilterRow(rel, 1)
		} else if rel == 5 {
			return s.applySearchFilters()
		} else if rel == 6 {
			s.SearchFilter = catalog.SearchFilter{}
			return s, s.toastCmd(s.Catalog().App.ToastFiltersReset)
		}
		return s, nil
	}
	if s.ShowPlaylistModal {
		leftX, topY, boxW, boxH, listStartY := s.PlaylistModalBounds()
		if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
			s.ShowPlaylistModal = false
			s.PlaylistCreating = false
			return s, nil
		}
		if !s.PlaylistCreating {
			rel := y - listStartY
			if rel >= 0 && rel <= len(s.PlaylistModalItems) {
				s.PlaylistModalIdx = rel
				return s.handlePlaylistModalKey(tea.KeyMsg{Type: tea.KeyEnter})
			}
		}
		return s, nil
	}
	if s.ShowLyrics && s.LyricsFullscreen {
		if s.LyricsFullscreenHasPlayerBar() && y >= s.Height-5 {
			return s.handlePlayerBarClick(x, y)
		}
		geom := s.LyricsFullscreenLayout()
		if act := geom.PillAt(x, y); act != LyricsPillNone {
			switch act {
			case LyricsPillToggleLayout:
				return s.ToggleLyricsZenLayout()
			case LyricsPillCycleSource:
				return s.CycleLyricsSource()
			case LyricsPillOffsetMinus:
				return s.AdjustLyricsOffset(-0.5)
			case LyricsPillOffsetPlus:
				return s.AdjustLyricsOffset(0.5)
			case LyricsPillClose:
				s.ShowLyrics = false
				s.LyricsFullscreen = false
				s.LyricsCursor = -1
				s.LyricsHoverIdx = -1
				return s, nil
			}
		}
		if vIdx := geom.VerseAt(x, y); vIdx >= 0 {
			return s.SeekLyricIndex(vIdx)
		}
		return s, nil
	}
	if s.isLyricsModalOpen() {
		leftX, topY, boxW, boxH := s.LyricsOverlayBounds()
		if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
			s.ShowLyrics = false
			s.LyricsCursor = -1
			s.LyricsHoverIdx = -1
		}
		return s, nil
	}
	if s.ShowDetails {
		inside, closeHit, tabHit, sortHit, tsIdx, relIdx := s.detailsPanelHit(x, y)
		if !inside && s.DetailsSideWidth() == 0 {
			s.ShowDetails = false
			return s, nil
		}
		if inside {
			if closeHit {
				s.ShowDetails = false
				return s, nil
			}
			if tabHit >= 0 {
				return s.SetDetailsTab(tabHit)
			}
			if sortHit {
				return s.ToggleCommentsSort()
			}
			if tsIdx >= 0 {
				s.DetailsTimestampIdx = tsIdx
				return s.ActivateDetailsTimestamp()
			}
			if relIdx >= 0 && relIdx < len(s.Details.Related) {
				if relIdx == s.DetailsRelatedIdx {
					rel := s.Details.Related[relIdx]
					_, playCmd := s.playVideo(rel, "auto")
					detCmd := s.startDetailsFetch(rel)
					return s, tea.Batch(playCmd, detCmd)
				}
				s.DetailsRelatedIdx = relIdx
				return s, nil
			}
			return s, nil
		}
	}

	// 1. Top Spotatui panels (y == 0..2)
	if y >= 0 && y <= 2 {
		sideW := s.topBrandWidth()
		if x < sideW {
			s.Focus = FocusMain
			s.View = ViewHome
			return s.SwitchTab(model.TabHome)
		}

		actionsW := 15
		searchPanelW := max(24, (s.Width-sideW)-actionsW)
		if x < sideW+searchPanelW {
			btnStart, btnEnd, barStart := s.headerSearchBounds()
			// [r] reload button on far right inside search panel
			if x >= btnStart && x <= btnEnd {
				s.Focus = FocusMain
				s.SearchSuggestions = nil
				s.SuggestIdx = -1
				if s.View == ViewSearch && strings.TrimSpace(s.SearchQuery) != "" {
					return s.RefreshCurrentSearch()
				}
				s.Syncing = true
				return s, tea.Batch(s.loadFeedCmd(s.ActiveTab, true), s.ensureAnimTick())
			}
			if s.Focus != FocusSearch {
				s.openSearchFocus(strings.TrimSpace(s.SearchQuery) != "")
				return s, nil
			}
			s.setSearchCursorFromX(x, barStart, btnStart)
			return s, nil
		}

		// Right actions panel: " [?] [S] [Q] "
		relX := x - (sideW + searchPanelW)
		switch {
		case relX <= 5:
			if s.ShowHelp {
				s.CloseAllModals()
			} else {
				s.OpenExclusiveModal(ModalHelp)
			}
			return s, nil
		case relX <= 9:
			if s.ShowSettings {
				s.CloseAllModals()
			} else {
				s.OpenExclusiveModal(ModalSettings)
			}
			return s, nil
		default:
			s.Close()
			return s, tea.Quit
		}
	}

	if s.Focus == FocusSearch && len(s.SearchSuggestions) > 0 {
		if idx, inside := s.suggestionRowAt(x, y); inside {
			if idx >= 0 && idx < len(s.SearchSuggestions) {
				sug := s.SearchSuggestions[idx]
				s.setSearchDraft(sug, len([]rune(sug)))
				return s.SubmitSearch()
			}
			return s, nil
		}
	}

	// Clicking outside top search panel and suggestion dropdown blurs search focus
	if s.Focus == FocusSearch {
		hadSuggestions := len(s.SearchSuggestions) > 0
		if s.suggestCancel != nil {
			s.suggestCancel()
		}
		s.Focus = FocusMain
		s.SearchSuggestions = nil
		s.SuggestIdx = -1
		if hadSuggestions {
			return s, nil
		}
	}

	// 2. Bottom Player panel (y == s.Height-5 .. s.Height-1) when visible
	if s.HasPlayerBar() && y >= s.Height-5 {
		return s.handlePlayerBarClick(x, y)
	}

	// Ignore panel top border (y == 3)
	if y < 4 {
		return s, nil
	}

	// 3. Sidebar / Mini-guide panel
	sideW := s.sidebarWidth()
	if sideW > 0 && x < sideW {
		if s.Width >= fullSidebarMinW {
			switch y {
			case 5:
				return s.SwitchTab(model.TabHome)
			case 6:
				return s.SwitchTab(model.TabMusic)
			case 7:
				return s.SwitchTab(model.TabSubscriptions)
			case 10:
				return s.SwitchTab(model.TabHistory)
			case 11:
				return s.SwitchTab(model.TabWatchLater)
			case 12:
				return s.SwitchTab(model.TabPlaylists)
			case 13:
				return s.SwitchTab(model.TabLiked)
			case 14:
				return s.SwitchTab(model.TabDownloads)
			}
			subIdx := y - 17
			if subIdx >= 0 && subIdx < len(s.Subscriptions) && subIdx < 4 {
				sub := s.Subscriptions[subIdx]
				label := s.SubscriptionDisplayName(sub)
				if _, ok := s.Deps.Catalog.(channelCatalog); ok {
					return s.openChannelVideo(model.Video{ChannelID: sub, Channel: label})
				}
				s.setSearchDraft(label, len([]rune(label)))
				return s.SubmitSearch()
			}
			s.Focus = FocusSidebar
			return s, nil
		}
		tabs := []model.Tab{model.TabHome, model.TabMusic, model.TabSubscriptions, model.TabHistory, model.TabDownloads}
		slot := (y - 4) / 3
		if slot >= 0 && slot < len(tabs) {
			return s.SwitchTab(tabs[slot])
		}
		s.Focus = FocusSidebar
		return s, nil
	}

	s.Focus = FocusMain
	mainX := s.mainOriginX()
	mainW := s.MainInnerWidth()
	if x < mainX || x >= mainX+mainW {
		return s, nil
	}

	// 4. Chips row inside Main panel (y == 4) — Home filter chips or Channel tab chips.
	if y == 4 && s.View == ViewHome {
		chips := s.ActiveHomeChips()
		cx := mainX + 1
		for i, c := range chips {
			cw := runewidth.StringWidth(s.ChipLabel(c.Label)) + 2 // Padding(0, 1)
			if x >= cx && x < cx+cw {
				s.HomeChip = i
				s.SelectedIdx = 0
				s.ScrollOffset = 0
				return s, s.maybeFetchLiveChip()
			}
			cx += cw + 1
		}
		return s, nil
	}
	if y == 4 && s.View == ViewChannel {
		cx := mainX + 1
		for i := range ChannelTabKeys {
			cw := runewidth.StringWidth(s.ChannelTabLabel(i)) + 2
			if x >= cx && x < cx+cw {
				return s.SwitchChannelTab(i)
			}
			cx += cw + 1
		}
		return s, nil
	}

	// 5. Main content inside panel (y >= 4 in Search, y >= 5 in Home/Channel)
	if idx, ok := s.videoIndexAt(x, y, true); ok {
		if idx == s.ActiveListIndex() {
			return s.PlaySelected("auto")
		}
		s.SelectVisible(idx)
	}
	return s, nil
}

func (s *State) videoIndexAt(x, y int, allowPartialBottom bool) (int, bool) {
	topY := 5
	if s.View == ViewSearch {
		topY = 4
	}
	if y < topY {
		return 0, false
	}
	mainX := s.mainOriginX()
	innerW := s.MainInnerWidth()
	if x < mainX || x >= mainX+innerW {
		return 0, false
	}
	items := s.VisibleItems()
	if len(items) == 0 {
		return 0, false
	}

	relY := y - topY
	bodyH := s.BodyHeight()
	if bodyH <= 0 || relY >= bodyH {
		return 0, false
	}

	if s.View == ViewSearch || s.View == ViewChannel || s.View == ViewPlaylist {
		visibleCount := max(1, bodyH/searchRowH)
		if !allowPartialBottom && bodyH-visibleCount*searchRowH >= searchRowH/3 {
			visibleCount++
		}
		rowOffset := relY / searchRowH
		if rowOffset < 0 || (!allowPartialBottom && rowOffset >= visibleCount) {
			return 0, false
		}
		startIdx := max(0, s.ActiveListScroll())
		idx := startIdx + rowOffset
		if idx >= 0 && idx < len(items) {
			return idx, true
		}
		return 0, false
	}

	cols := s.GridCols()
	cardW := s.gridCardWidth()
	stepW := cardW + cardGap
	relX := x - mainX
	col := relX / stepW
	if col < 0 || col >= cols || relX%stepW >= cardW {
		return 0, false
	}
	cH := s.gridCardHeight()
	visibleRows := max(1, bodyH/cH)
	if !allowPartialBottom && bodyH-visibleRows*cH >= cH/3 {
		visibleRows++
	}
	rowOffset := relY / cH
	if rowOffset < 0 || (!allowPartialBottom && rowOffset >= visibleRows) {
		return 0, false
	}
	startRow := max(0, s.ScrollOffset)
	row := startRow + rowOffset
	idx := row*cols + col
	if idx >= 0 && idx < len(items) {
		return idx, true
	}
	return 0, false
}

// StillWatchingModalBounds returns the exact screen rectangle and horizontal
// button hitboxes for the Still Watching prompt overlay so rendering and mouse
// hit-testing stay pixel-locked.
func (s *State) StillWatchingModalBounds() (leftX, topY, boxW, boxH, btnRowY, contX0, contX1, pauseX0, pauseX1 int) {
	boxW = min(64, max(38, s.Width-8))
	if s.Width < 46 {
		boxW = max(24, s.Width-2)
	}
	innerW := max(20, boxW-2)
	boxH = 15
	btnLineOffset := 10 // border(1) + hdr(1) + div(1) + sp(1) + card(3) + sp(1) + msg(1) + sp(1)
	if s.Height < 17 {
		boxH = 9
		btnLineOffset = 5 // border(1) + hdr(1) + div(1) + title(1) + status(1)
	}
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	btnRowY = topY + btnLineOffset

	vs := s.Catalog().Views
	contLabel := "  " + vs.StillWatchingBtnContinue + "  "
	pauseLabel := "  " + vs.StillWatchingBtnPause + "  "
	contW := runewidth.StringWidth(contLabel)
	pauseW := runewidth.StringWidth(pauseLabel)
	const gap = 3
	totalW := contW + gap + pauseW
	startOffset := max(1, (innerW-totalW)/2)
	contX0 = leftX + 1 + startOffset
	contX1 = contX0 + contW - 1
	pauseX0 = contX1 + 1 + gap
	pauseX1 = pauseX0 + pauseW - 1
	return leftX, topY, boxW, boxH, btnRowY, contX0, contX1, pauseX0, pauseX1
}

func (s *State) stillWatchingButtonAt(x, y int) (btn int, inside bool) {
	leftX, topY, boxW, boxH, btnRowY, contX0, contX1, pauseX0, pauseX1 := s.StillWatchingModalBounds()
	inside = x >= leftX && x < leftX+boxW && y >= topY && y < topY+boxH
	if y == btnRowY {
		if x >= contX0 && x <= contX1 {
			return 0, inside
		}
		if x >= pauseX0 && x <= pauseX1 {
			return 1, inside
		}
	}
	return -1, inside
}

// QualityModalBounds returns the screen bounding rectangle (topX, topY, boxW, boxH)
// and visible option range for the Quality/Audio-Only picker modal.
func (s *State) QualityModalBounds() (leftX, topY, boxW, boxH, optionStartY int) {
	boxW = min(68, max(38, s.Width-8))
	// 1 title + 1 spacer + N options + 1 spacer + 1 footer = len(QualityOptions) + 4 lines;
	// th.Toast RoundedBorder adds +2 rows.
	boxH = len(QualityOptions) + 6
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	optionStartY = topY + 3 // border(1) + title(1) + blank(1)
	return leftX, topY, boxW, boxH, optionStartY
}

func (s *State) qualityModalRowAt(x, y int) (idx int, inside bool) {
	leftX, topY, boxW, boxH, optStartY := s.QualityModalBounds()
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	optIdx := y - optStartY
	if optIdx >= 0 && optIdx < len(QualityOptions) {
		return optIdx, true
	}
	return -1, true
}

// ChaptersModalWindow computes the visible slice and exact screen placement of Chapters modal.
func (s *State) ChaptersModalWindow() (start, end, boxW, leftX, topY, boxH, optStartY int) {
	maxVisible := max(4, min(len(s.Chapters), s.Height-10))
	start = 0
	if s.ChapterIdx >= maxVisible {
		start = s.ChapterIdx - maxVisible + 1
	}
	end = min(len(s.Chapters), start+maxVisible)
	boxW = min(66, max(34, s.Width-8))
	// title(1) + blank(1) + visible(end-start) + blank(1) + footer(1) + border(2)
	boxH = (end - start) + 6
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	optStartY = topY + 3
	return start, end, boxW, leftX, topY, boxH, optStartY
}

func (s *State) chaptersModalRowAt(x, y int) (idx int, inside bool) {
	start, end, boxW, leftX, topY, boxH, optStartY := s.ChaptersModalWindow()
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	rel := y - optStartY
	if rel >= 0 && start+rel < end {
		return start + rel, true
	}
	return -1, true
}

// QueueModalWindow computes the visible slice and exact screen placement of the Live Queue modal.
func (s *State) QueueModalWindow() (start, end, boxW, leftX, topY, boxH, optStartY int) {
	n := len(s.MPVPlaylist)
	maxVisible := max(4, min(n, s.Height-10))
	if n == 0 {
		maxVisible = 1
	}
	maxStart := max(0, n-maxVisible)
	start = s.QueueScroll
	if start < 0 {
		start = 0
	} else if start > maxStart {
		start = maxStart
	}
	end = min(n, start+maxVisible)
	visRows := max(1, end-start)
	boxW = min(72, max(38, s.Width-8))
	// title(1) + blank(1) + visible(visRows) + blank(1) + footer(1) + border(2)
	boxH = visRows + 6
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	optStartY = topY + 3
	return start, end, boxW, leftX, topY, boxH, optStartY
}

func (s *State) queueModalRowAt(x, y int) (idx int, inside bool) {
	start, end, boxW, leftX, topY, boxH, optStartY := s.QueueModalWindow()
	if x < leftX || x >= leftX+boxW || y < topY || y >= topY+boxH {
		return -1, false
	}
	rel := y - optStartY
	if rel >= 0 && start+rel < end {
		return start + rel, true
	}
	return -1, true
}

func (s *State) sidebarWidth() int {
	if s.Width >= fullSidebarMinW {
		return fullSidebarW
	}
	if s.Width >= miniGuideMinW {
		return miniGuideW
	}
	return 0
}

// LyricsSideWidth returns the width reserved for the side lyrics panel when active.
func (s *State) LyricsSideWidth() int {
	if !s.ShowLyrics || s.LyricsFullscreen || s.Width < miniGuideMinW {
		return 0
	}
	remW := s.Width - s.sidebarWidth()
	lyricsSideW := min(44, max(28, remW/3))
	if remW-lyricsSideW < 36 {
		return 0
	}
	return lyricsSideW
}

// QueueSideWidth returns the width reserved for the docked right-side Queue/Mix panel.
func (s *State) QueueSideWidth() int {
	if !s.ShowQueue || s.Width < miniGuideMinW {
		return 0
	}
	remW := s.Width - s.sidebarWidth()
	queueSideW := min(52, max(38, remW*38/100))
	if remW-queueSideW < 36 {
		return 0
	}
	return queueSideW
}

// QueueSideWindow computes the visible item slice and screen bounds for the
// docked right-side Queue/Mix drawer. Each track entry occupies 4 rows.
func (s *State) QueueSideWindow() (start, end, panelX, topY, panelW, panelH int) {
	panelW = s.QueueSideWidth()
	if panelW <= 0 {
		return 0, 0, 0, 0, 0, 0
	}
	panelX = s.Width - panelW
	topY = 3
	panelH = s.Height - topY
	if s.HasPlayerBar() {
		panelH -= 5
	}
	if panelH < 4 {
		panelH = 4
	}
	visItems := queueSideVisibleCount(panelH)
	n := len(s.MPVPlaylist)
	maxStart := max(0, n-visItems)
	start = s.QueueScroll
	if start < 0 {
		start = 0
	} else if start > maxStart {
		start = maxStart
	}
	end = min(n, start+visItems)
	return start, end, panelX, topY, panelW, panelH
}

func queueSideVisibleCount(panelH int) int {
	return max(1, (panelH-4)/4)
}

func (s *State) queueVisibleCount() int {
	if s.QueueSideWidth() > 0 {
		topY := 3
		panelH := s.Height - topY
		if s.HasPlayerBar() {
			panelH -= 5
		}
		if panelH < 4 {
			panelH = 4
		}
		return queueSideVisibleCount(panelH)
	}
	n := len(s.MPVPlaylist)
	if n == 0 {
		return 1
	}
	return max(4, min(n, s.Height-10))
}

func (s *State) clampQueueScroll() {
	vis := s.queueVisibleCount()
	maxScroll := max(0, len(s.MPVPlaylist)-vis)
	if s.QueueScroll < 0 {
		s.QueueScroll = 0
	} else if s.QueueScroll > maxScroll {
		s.QueueScroll = maxScroll
	}
}

func (s *State) syncQueueScroll() {
	vis := s.queueVisibleCount()
	if s.QueueIdx < s.QueueScroll {
		s.QueueScroll = s.QueueIdx
	} else if s.QueueIdx >= s.QueueScroll+vis {
		s.QueueScroll = s.QueueIdx - vis + 1
	}
	s.clampQueueScroll()
}

func (s *State) scrollQueueBy(delta, mouseX, mouseY int) {
	n := len(s.MPVPlaylist)
	if n == 0 {
		s.QueueScroll = 0
		s.QueueIdx = 0
		return
	}
	vis := s.queueVisibleCount()
	maxScroll := max(0, n-vis)
	nextScroll := max(0, min(maxScroll, s.QueueScroll+delta))
	scrolled := nextScroll != s.QueueScroll
	s.QueueScroll = nextScroll
	if s.QueueSideWidth() > 0 {
		if idx, inside, _ := s.queueSideRowAt(mouseX, mouseY); inside && idx >= 0 {
			s.QueueIdx = idx
			return
		}
	}
	if !scrolled {
		s.QueueIdx = max(0, min(n-1, s.QueueIdx+delta))
		return
	}
	lastVis := min(n-1, s.QueueScroll+vis-1)
	if s.QueueIdx < s.QueueScroll {
		s.QueueIdx = s.QueueScroll
	} else if s.QueueIdx > lastVis {
		s.QueueIdx = lastVis
	}
}

func (s *State) scrollMainBy(delta int) {
	items := s.VisibleItems()
	if len(items) == 0 {
		return
	}
	if s.View == ViewSearch {
		vis := max(1, s.VisibleListRows())
		maxScroll := max(0, len(items)-vis)
		s.ResultScroll = max(0, min(maxScroll, s.ResultScroll+delta))
		nextIdx := max(0, min(len(items)-1, s.ResultIdx+delta))
		s.SelectVisible(nextIdx)
		return
	}
	if s.View == ViewChannel {
		vis := max(1, s.VisibleListRows())
		maxScroll := max(0, len(items)-vis)
		s.ChannelScroll = max(0, min(maxScroll, s.ChannelScroll+delta))
		nextIdx := max(0, min(len(items)-1, s.ChannelIdx+delta))
		s.SelectVisible(nextIdx)
		return
	}
	if s.View == ViewPlaylist {
		vis := max(1, s.VisibleListRows())
		maxScroll := max(0, len(items)-vis)
		s.PlaylistScroll = max(0, min(maxScroll, s.PlaylistScroll+delta))
		nextIdx := max(0, min(len(items)-1, s.PlaylistIdx+delta))
		s.SelectVisible(nextIdx)
		return
	}
	cols := max(1, s.GridCols())
	vis := max(1, s.VisibleGridRows())
	totalRows := (len(items) + cols - 1) / cols
	maxScroll := max(0, totalRows-vis)
	s.ScrollOffset = max(0, min(maxScroll, s.ScrollOffset+delta))
	nextIdx := max(0, min(len(items)-1, s.SelectedIdx+delta*cols))
	s.SelectVisible(nextIdx)
}

func (s *State) queueSideRowAt(x, y int) (idx int, inside, closeHit bool) {
	start, end, panelX, topY, panelW, panelH := s.QueueSideWindow()
	if panelW <= 0 || x < panelX || x >= panelX+panelW || y < topY || y >= topY+panelH {
		return -1, false, false
	}
	// Header row (y == topY + 1): "[✕]" sits at right inside border.
	if y == topY+1 && x >= panelX+panelW-6 && x <= panelX+panelW-2 {
		return -1, true, true
	}
	itemAreaTop := topY + 3
	if y >= itemAreaTop && y < topY+panelH-2 {
		itemIdx := start + (y-itemAreaTop)/4
		if itemIdx >= start && itemIdx < end {
			return itemIdx, true, false
		}
	}
	return -1, true, false
}

// MainInnerWidth returns the inner content width of the main center panel.
func (s *State) MainInnerWidth() int {
	remW := s.Width - s.sidebarWidth() - s.LyricsSideWidth() - s.QueueSideWidth() - s.DetailsSideWidth()
	return max(10, remW-2)
}

func (s *State) mainOriginX() int {
	return s.sidebarWidth() + 1 // +1 for left border of Main panel
}

func (s *State) gridCardWidth() int {
	innerMainW := s.MainInnerWidth()
	cols := s.GridCols()
	if innerMainW <= 0 || cols <= 0 {
		return cardW
	}
	w := (innerMainW - (cols-1)*cardGap) / cols
	if w < cardW {
		if innerMainW < cardW {
			return innerMainW
		}
		return cardW
	}
	return w
}

func (s *State) gridCardHeight() int {
	innerW := max(4, s.gridCardWidth()-4)
	thumbH := max(7, min(11, innerW*9/32))
	return thumbH + 7
}

func (s *State) topBrandWidth() int {
	switch {
	case s.Width >= 140:
		return 26
	case s.Width >= 100:
		return 10
	default:
		return 0
	}
}

func (s *State) setSearchCursorFromX(x, barStart, btnStart int) {
	runes := []rune(s.SearchDraft)
	if len(runes) == 0 {
		s.setSearchDraft(s.SearchDraft, 0)
		return
	}
	relX := x - (barStart + 1)
	if relX <= 0 {
		s.setSearchDraft(s.SearchDraft, 0)
		return
	}
	textAvail := max(4, btnStart-barStart-2)
	totalW := runewidth.StringWidth(s.SearchDraft)
	targetCol := relX
	if totalW <= textAvail {
		if relX >= totalW {
			s.setSearchDraft(s.SearchDraft, len(runes))
			return
		}
	} else {
		targetCol = max(0, totalW-textAvail) + relX
		if targetCol >= totalW {
			s.setSearchDraft(s.SearchDraft, len(runes))
			return
		}
	}
	col := 0
	cur := len(runes)
	for i, r := range runes {
		w := runewidth.RuneWidth(r)
		if w <= 0 {
			w = 1
		}
		if targetCol <= col || targetCol < col+w {
			cur = i
			break
		}
		col += w
	}
	s.setSearchDraft(s.SearchDraft, cur)
}

func (s *State) headerSearchBounds() (btnStart, btnEnd, barStart int) {
	sideW := s.topBrandWidth()
	searchPanelW := max(24, (s.Width-sideW)-15)
	// Inside top search panel: "... [r] │" -> [r] is 3 cols at [sideW+searchPanelW-5, sideW+searchPanelW-2]
	barStart = sideW + 1
	btnStart = sideW + searchPanelW - 5
	btnEnd = sideW + searchPanelW - 2
	return btnStart, btnEnd, barStart
}

func (s *State) suggestionRowAt(x, y int) (idx int, inside bool) {
	if s.Focus != FocusSearch || len(s.SearchSuggestions) == 0 {
		return -1, false
	}
	sideW := s.sidebarWidth()
	panelW := s.MainInnerWidth() + 2
	sugCount := min(6, len(s.SearchSuggestions))
	sugH := sugCount + 2
	maxBody := s.Height - 3
	if s.HasPlayerBar() {
		maxBody -= 5
	}
	if maxBody-sugH < 4 {
		sugH = max(0, maxBody-4)
	}
	if sugH < 3 {
		return -1, false
	}
	if x < sideW || x >= sideW+panelW || y < 3 || y >= 3+sugH {
		return -1, false
	}
	rel := y - 4
	maxItems := min(len(s.SearchSuggestions), sugH-2)
	if rel >= 0 && rel < maxItems {
		return rel, true
	}
	return -1, true
}

func formatClockApp(seconds float64) string {
	if seconds <= 0 {
		return "00:00"
	}
	total := int(seconds)
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}
