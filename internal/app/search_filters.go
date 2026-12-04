package app

import (
	"context"
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/model"
)

type filteredSearcher interface {
	SearchFiltered(ctx context.Context, query string, filter catalog.SearchFilter, lang string) (catalog.SearchPage, error)
}

type searchContinuer interface {
	SearchContinue(ctx context.Context, continuation, lang string) (catalog.SearchPage, error)
}

type feedContinuer interface {
	FeedMore(ctx context.Context, tab model.Tab, excludeIDs []string) ([]model.Video, error)
}

// SearchMoreDoneMsg delivers the next page of search results.
type SearchMoreDoneMsg struct {
	Seq   uint64
	Query string
	Page  catalog.SearchPage
	Err   error
}

// FeedMoreDoneMsg delivers an additional rotated batch of recommendations for TabHome or TabMusic.
type FeedMoreDoneMsg struct {
	Seq    uint64
	Tab    model.Tab
	Videos []model.Video
	Quiet  bool
	Err    error
}

var (
	filterSortOrder = []string{"", "date", "views"}
	filterDateOrder = []string{"", "today", "week", "month", "year"}
	filterDurOrder  = []string{"", "short", "medium", "long"}
	filterTypeOrder = []string{"", "video", "channel", "playlist", "live"}
)

func cycleFilterOpt(opts []string, cur string, delta int) string {
	idx := 0
	for i, v := range opts {
		if v == cur {
			idx = i
			break
		}
	}
	next := (idx + delta + len(opts)) % len(opts)
	return opts[next]
}

// SearchFilterSummary returns a compact localized description of active filters.
func (s *State) SearchFilterSummary() string {
	f := s.SearchFilter
	if f.IsDefault() {
		return ""
	}
	as := s.Catalog().App
	var parts []string
	switch f.Sort {
	case "date":
		parts = append(parts, as.FilterSortDate)
	case "views":
		parts = append(parts, as.FilterSortViews)
	}
	switch f.UploadDate {
	case "today":
		parts = append(parts, as.FilterDateToday)
	case "week":
		parts = append(parts, as.FilterDateWeek)
	case "month":
		parts = append(parts, as.FilterDateMonth)
	case "year":
		parts = append(parts, as.FilterDateYear)
	}
	switch f.Duration {
	case "short":
		parts = append(parts, as.FilterDurShort)
	case "medium":
		parts = append(parts, as.FilterDurMedium)
	case "long":
		parts = append(parts, as.FilterDurLong)
	}
	switch f.Type {
	case "video":
		parts = append(parts, as.FilterTypeVideo)
	case "channel":
		parts = append(parts, as.FilterTypeChannel)
	case "playlist":
		parts = append(parts, as.FilterTypePlaylist)
	case "live":
		parts = append(parts, as.FilterTypeLive)
	}
	return strings.Join(parts, " · ")
}

// SearchFilterOptionLabels returns localized (label, value) pairs for the 4 filter rows.
func (s *State) SearchFilterOptionLabels() [4][2]string {
	as := s.Catalog().App
	f := s.SearchFilter

	sortVal := as.FilterSortRelevance
	switch f.Sort {
	case "date":
		sortVal = as.FilterSortDate
	case "views":
		sortVal = as.FilterSortViews
	}

	dateVal := as.FilterDateAny
	switch f.UploadDate {
	case "today":
		dateVal = as.FilterDateToday
	case "week":
		dateVal = as.FilterDateWeek
	case "month":
		dateVal = as.FilterDateMonth
	case "year":
		dateVal = as.FilterDateYear
	}

	durVal := as.FilterDurAny
	switch f.Duration {
	case "short":
		durVal = as.FilterDurShort
	case "medium":
		durVal = as.FilterDurMedium
	case "long":
		durVal = as.FilterDurLong
	}

	typeVal := as.FilterTypeAny
	switch f.Type {
	case "video":
		typeVal = as.FilterTypeVideo
	case "channel":
		typeVal = as.FilterTypeChannel
	case "playlist":
		typeVal = as.FilterTypePlaylist
	case "live":
		typeVal = as.FilterTypeLive
	}

	return [4][2]string{
		{as.FilterSortLabel, sortVal},
		{as.FilterDateLabel, dateVal},
		{as.FilterDurLabel, durVal},
		{as.FilterTypeLabel, typeVal},
	}
}

// OpenSearchFilters opens the YouTube search filter modal.
func (s *State) OpenSearchFilters() (*State, tea.Cmd) {
	s.OpenExclusiveModal(ModalSearchFilters)
	s.SearchFilterRow = 0
	return s, nil
}

func (s *State) adjustSearchFilterRow(row, delta int) {
	switch row {
	case 0:
		s.SearchFilter.Sort = cycleFilterOpt(filterSortOrder, s.SearchFilter.Sort, delta)
	case 1:
		s.SearchFilter.UploadDate = cycleFilterOpt(filterDateOrder, s.SearchFilter.UploadDate, delta)
	case 2:
		s.SearchFilter.Duration = cycleFilterOpt(filterDurOrder, s.SearchFilter.Duration, delta)
	case 3:
		s.SearchFilter.Type = cycleFilterOpt(filterTypeOrder, s.SearchFilter.Type, delta)
	}
}

func (s *State) applySearchFilters() (*State, tea.Cmd) {
	s.ShowSearchFilters = false
	q := strings.TrimSpace(s.SearchQuery)
	if q == "" {
		return s, s.toastCmd(s.Catalog().App.ToastFiltersApplied)
	}
	s.setSearchDraft(q, len([]rune(q)))
	return s.SubmitSearch()
}

func (s *State) handleSearchFiltersKey(key string) (*State, tea.Cmd) {
	const totalRows = 6 // 4 filter rows + Apply + Reset
	switch key {
	case "esc", "\\":
		s.ShowSearchFilters = false
		return s, nil
	case "j", "down":
		s.SearchFilterRow = (s.SearchFilterRow + 1) % totalRows
		return s, nil
	case "k", "up":
		s.SearchFilterRow = (s.SearchFilterRow + totalRows - 1) % totalRows
		return s, nil
	case "h", "left":
		if s.SearchFilterRow >= 0 && s.SearchFilterRow < 4 {
			s.adjustSearchFilterRow(s.SearchFilterRow, -1)
		}
		return s, nil
	case "l", "right":
		if s.SearchFilterRow >= 0 && s.SearchFilterRow < 4 {
			s.adjustSearchFilterRow(s.SearchFilterRow, 1)
		}
		return s, nil
	case "r":
		s.SearchFilter = catalog.SearchFilter{}
		return s, s.toastCmd(s.Catalog().App.ToastFiltersReset)
	case "enter", " ":
		if s.SearchFilterRow >= 0 && s.SearchFilterRow < 4 {
			s.adjustSearchFilterRow(s.SearchFilterRow, 1)
			return s, nil
		}
		if s.SearchFilterRow == 4 {
			return s.applySearchFilters()
		}
		s.SearchFilter = catalog.SearchFilter{}
		return s, s.toastCmd(s.Catalog().App.ToastFiltersReset)
	}
	return s, nil
}

// SearchFiltersModalBounds returns screen coordinates for the search filters modal.
func (s *State) SearchFiltersModalBounds() (leftX, topY, boxW, boxH int) {
	boxW = min(64, max(38, s.Width-8))
	boxH = 13
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	return leftX, topY, boxW, boxH
}

// LoadMoreSearch fetches the next page of search results using SearchContinuation.
func (s *State) LoadMoreSearch() (*State, tea.Cmd) {
	if s.SearchPending || s.SearchMoreLoading {
		return s, nil
	}
	tok := strings.TrimSpace(s.SearchContinuation)
	if tok == "" {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	sc, ok := s.Deps.Catalog.(searchContinuer)
	if !ok {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	s.searchMoreSeq++
	seq := s.searchMoreSeq
	s.SearchMoreLoading = true
	q := s.SearchQuery
	lang := s.Lang
	ctx, cancel := context.WithTimeout(s.appCtx, searchTimeout)

	cmd := func() tea.Msg {
		defer cancel()
		page, err := sc.SearchContinue(ctx, tok, lang)
		return SearchMoreDoneMsg{Seq: seq, Query: q, Page: page, Err: err}
	}
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) maybeAutoLoadMoreSearch() tea.Cmd {
	if s.View != ViewSearch || s.SearchPending || s.SearchMoreLoading || strings.TrimSpace(s.SearchContinuation) == "" {
		return nil
	}
	if len(s.SearchResults) > 0 && s.ResultIdx >= len(s.SearchResults)-3 {
		_, cmd := s.LoadMoreSearch()
		return cmd
	}
	return nil
}

// LoadMoreHome fetches an additional rotated batch of personalized recommendations for TabHome or TabMusic.
func (s *State) LoadMoreHome() (*State, tea.Cmd) {
	return s.loadMoreHome(false)
}

func (s *State) loadMoreHome(quiet bool) (*State, tea.Cmd) {
	tab := s.ActiveTab
	if tab != model.TabHome && tab != model.TabMusic {
		if !quiet {
			return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
		}
		return s, nil
	}
	if s.Syncing || s.FeedMoreLoading[tab] {
		return s, nil
	}
	fc, ok := s.Deps.Catalog.(feedContinuer)
	if !ok {
		if !quiet {
			return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
		}
		return s, nil
	}
	if s.FeedMoreLoading == nil {
		s.FeedMoreLoading = make(map[model.Tab]bool)
	}
	s.feedMoreSeq++
	seq := s.feedMoreSeq
	s.FeedMoreLoading[tab] = true

	cur := s.Feeds[tab]
	excludeIDs := make([]string, 0, len(cur))
	for _, v := range cur {
		if v.ID != "" {
			excludeIDs = append(excludeIDs, v.ID)
		}
	}
	ctx, cancel := context.WithTimeout(s.appCtx, feedTimeout)
	cmd := func() tea.Msg {
		defer cancel()
		videos, err := fc.FeedMore(ctx, tab, excludeIDs)
		return FeedMoreDoneMsg{Seq: seq, Tab: tab, Videos: videos, Quiet: quiet, Err: err}
	}
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) maybeAutoLoadMoreHome() tea.Cmd {
	if s.View != ViewHome || s.HomeChip != 0 {
		return nil
	}
	if s.ActiveTab != model.TabHome && s.ActiveTab != model.TabMusic {
		return nil
	}
	if s.Syncing || s.FeedMoreLoading[s.ActiveTab] {
		return nil
	}
	items := s.VisibleItems()
	if len(items) >= 6 && len(items) < 240 && s.SelectedIdx >= len(items)-max(3, s.GridCols()) {
		_, cmd := s.loadMoreHome(true)
		return cmd
	}
	return nil
}

func appendUniqueVideos(dst, src []model.Video) []model.Video {
	seen := make(map[string]bool, len(dst))
	for _, v := range dst {
		if v.ID != "" {
			seen[v.ID] = true
		}
	}
	out := append([]model.Video(nil), dst...)
	for _, v := range src {
		if v.ID != "" && seen[v.ID] {
			continue
		}
		if v.ID != "" {
			seen[v.ID] = true
		}
		out = append(out, v)
	}
	return out
}

func executeCatalogSearch(ctx context.Context, cat catalog.Catalog, query string, filter catalog.SearchFilter, lang string) ([]model.Video, string, error) {
	if cat == nil {
		return nil, "", errors.New("catalog not configured")
	}
	if fs, ok := cat.(filteredSearcher); ok {
		page, err := fs.SearchFiltered(ctx, query, filter, lang)
		return page.Videos, page.Continuation, err
	}
	videos, err := cat.Search(ctx, query)
	return videos, "", err
}
