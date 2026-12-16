package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/download"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/store"
)

func init() {
	toastTTL = 15 * time.Millisecond
	suggestDebounce = 15 * time.Millisecond
}

func newTestState() (*State, *catalog.FakeCatalog, *player.FakeEngine, *store.FakeStore) {
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{
			model.TabHome: {
				{ID: "vid01", Title: "Go Concurrency", Channel: "GoDev", Duration: "12:00"},
				{ID: "live1", Title: "News Live", Channel: "World", IsLive: true},
				{ID: "vid02", Title: "Bubble Tea", Channel: "Charm", Duration: "08:30"},
			},
		},
		Results: map[string][]model.Video{
			"golang": {
				{ID: "srch1", Title: "Search Match 1", Channel: "ChanA", Duration: "05:00"},
				{ID: "srch2", Title: "Search Live", Channel: "ChanB", IsLive: true},
			},
		},
	}
	eng := player.NewFakeEngine()
	st := store.NewFakeStore()
	s := NewState(Dependencies{Catalog: cat, Engine: eng, Store: st})
	return s, cat, eng, st
}

func TestStateFeedAndChipFiltering(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()

	s, _ = s.Update(FeedLoadedMsg{
		Tab: model.TabHome,
		Videos: []model.Video{
			{ID: "vid01", Title: "Regular", IsLive: false},
			{ID: "live1", Title: "Stream", IsLive: true},
		},
	})

	if got := len(s.VisibleItems()); got != 2 {
		t.Fatalf("all chip items = %d, want 2", got)
	}

	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	if s.HomeChip != 1 {
		t.Fatalf("HomeChip = %d, want 1 (En vivo)", s.HomeChip)
	}
	items := s.VisibleItems()
	if len(items) != 1 || items[0].ID != "live1" {
		t.Fatalf("filtered items = %+v, want only live1", items)
	}
}

func TestStateSearchFlowAndEscReturn(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()

	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch {
		t.Fatalf("Focus = %v, want FocusSearch", s.Focus)
	}

	for _, r := range "golang" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.View != ViewSearch || s.SearchQuery != "golang" {
		t.Fatalf("View=%v Query=%q, want ViewSearch & golang", s.View, s.SearchQuery)
	}
	if cmd == nil {
		t.Fatal("expected search command")
	}
	msg := runBatchForSearch(cmd)
	s, _ = s.Update(msg)
	if len(s.VisibleItems()) != 2 {
		t.Fatalf("search results = %d, want 2", len(s.VisibleItems()))
	}

	// Chip cycling is Home-only and must not filter Search results.
	s.CycleChip(2)
	if items := s.VisibleItems(); len(items) != 2 {
		t.Fatalf("search results after CycleChip = %d, want 2 (unfiltered)", len(items))
	}

	// Esc returns to ViewHome
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.View != ViewHome {
		t.Fatalf("View = %v, want ViewHome after Esc", s.View)
	}
}

func TestStatePlayEnqueueAndSave(t *testing.T) {
	s, cat, eng, _ := newTestState()
	defer s.Close()

	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// Save with 'w'
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	if cmd == nil {
		t.Fatal("expected save cmd")
	}
	s, _ = s.Update(cmd())
	if !s.SavedIDs["vid01"] {
		t.Fatal("expected vid01 in SavedIDs")
	}

	// Enqueue with 'q'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if len(s.Queue) != 1 || s.Queue[0].ID != "vid01" {
		t.Fatalf("Queue = %+v, want [vid01]", s.Queue)
	}
	if cmd != nil {
		// Execute batch commands
		_ = cmd()
	}

	// Play with Enter
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !s.HistoryIDs["vid01"] {
		t.Fatal("expected vid01 in HistoryIDs")
	}
	if s.Toast == "" {
		t.Fatal("expected non-empty toast on play")
	}
	if len(eng.Calls()) == 0 {
		// Run batch sub-commands synchronously to trigger PlayVideo
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil {
					c()
				}
			}
		}
	}
	if len(eng.Calls()) == 0 {
		t.Fatal("expected FakeEngine to record Play/Enqueue calls")
	}
}

func TestStateToastExpirationRespectsID(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()

	s.toastCmd("first")
	firstID := s.ToastID
	s.toastCmd("second")

	s, _ = s.Update(ToastExpiredMsg{ID: firstID})
	if s.Toast != "second" {
		t.Fatalf("stale toast expiration overwrote newer toast: got %q", s.Toast)
	}

	s, _ = s.Update(ToastExpiredMsg{ID: s.ToastID})
	if s.Toast != "" {
		t.Fatalf("expected toast cleared, got %q", s.Toast)
	}
}

func TestMouseInteractions(t *testing.T) {
	t.Run("click search bar focuses search", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		_, _, barStart := s.headerSearchBounds()
		s, _ = s.Update(tea.MouseMsg{
			X:      barStart + 2,
			Y:      1,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.Focus != FocusSearch {
			t.Fatalf("expected FocusSearch, got %v", s.Focus)
		}
	})

	t.Run("click reload [r] button triggers sync", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		s.Focus = FocusSearch
		btnStart, _, _ := s.headerSearchBounds()
		var cmd tea.Cmd
		_, cmd = s.Update(tea.MouseMsg{
			X:      btnStart + 1,
			Y:      1,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if !s.Syncing {
			t.Fatal("expected Syncing=true after clicking [r]")
		}
		if cmd == nil {
			t.Fatal("expected non-nil loadFeed cmd")
		}
	})

	t.Run("click chip switches active chip filter", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		// mainX = 11 (miniGuideW=10 + 1 border); first chip "Todo" width=6, second chip starts at 11+1+6+1=19
		s, _ = s.Update(tea.MouseMsg{
			X:      20,
			Y:      4,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.HomeChip != 1 {
			t.Fatalf("expected HomeChip 1, got %d", s.HomeChip)
		}
	})

	t.Run("click card selects then second click plays", func(t *testing.T) {
		s, cat, eng, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})
		// mainX = 11; col 1 starts after col 0 width + gap, y >= 5
		col1X := s.mainOriginX() + s.gridCardWidth() + 4
		s, _ = s.Update(tea.MouseMsg{
			X:      col1X,
			Y:      7,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.SelectedIdx != 1 {
			t.Fatalf("expected SelectedIdx 1, got %d", s.SelectedIdx)
		}
		if len(eng.Calls()) != 0 {
			t.Fatalf("expected no play on first click, got %v", eng.Calls())
		}

		var cmd tea.Cmd
		_, cmd = s.Update(tea.MouseMsg{
			X:      col1X,
			Y:      7,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if cmd == nil {
			t.Fatal("expected play cmd on second click")
		}
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil {
					c()
				}
			}
		}
		if len(eng.Calls()) == 0 {
			t.Fatal("expected engine Play call on second click")
		}
	})

	t.Run("click help button toggles and next click dismisses", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		// [?] inside right actions panel [Width-15, Width-10]
		s, _ = s.Update(tea.MouseMsg{
			X:      s.Width - 12,
			Y:      1,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if !s.ShowHelp {
			t.Fatal("expected ShowHelp true")
		}
		s, _ = s.Update(tea.MouseMsg{
			X:      10,
			Y:      10,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.ShowHelp {
			t.Fatal("expected ShowHelp false after dismiss click")
		}
	})

	t.Run("click sidebar or mini-guide switches tab", func(t *testing.T) {
		cases := []struct {
			name   string
			width  int
			height int
			x      int
			y      int
			want   model.Tab
		}{
			{name: "mini-guide music", width: 120, height: 36, x: 4, y: 7, want: model.TabMusic},
			{name: "full sidebar subscriptions", width: 156, height: 45, x: 5, y: 7, want: model.TabSubscriptions},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s, _, _, _ := newTestState()
				s.Width, s.Height = tc.width, tc.height
				s, _ = s.Update(tea.MouseMsg{
					X:      tc.x,
					Y:      tc.y,
					Button: tea.MouseButtonLeft,
					Action: tea.MouseActionPress,
				})
				if s.ActiveTab != tc.want {
					t.Fatalf("expected ActiveTab %v, got %v", tc.want, s.ActiveTab)
				}
			})
		}
	})

	t.Run("space key works inside search input", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Focus = FocusSearch
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pink")})
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeySpace})
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("floyd")})
		if s.SearchDraft != "pink floyd" {
			t.Fatalf("expected SearchDraft %q, got %q", "pink floyd", s.SearchDraft)
		}
	})

	t.Run("keys 4 and 5 match sidebar order History and Downloads", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
		if s.ActiveTab != model.TabHistory {
			t.Fatalf("key 4 ActiveTab = %v, want TabHistory", s.ActiveTab)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
		if s.ActiveTab != model.TabDownloads {
			t.Fatalf("key 5 ActiveTab = %v, want TabDownloads", s.ActiveTab)
		}
	})

	t.Run("Tab focuses sidebar and j/enter navigates tabs", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 140, 36
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyTab})
		if s.Focus != FocusSidebar {
			t.Fatalf("expected FocusSidebar, got %v", s.Focus)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
		if s.ActiveTab != model.TabMusic {
			t.Fatalf("expected TabMusic after j in sidebar, got %v", s.ActiveTab)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if s.Focus != FocusMain {
			t.Fatalf("expected FocusMain after enter in sidebar, got %v", s.Focus)
		}
	})

	t.Run("ActionResultMsg surfaces engine errors in toast", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s, _ = s.Update(ActionResultMsg{Err: context.DeadlineExceeded})
		if s.Toast == "" {
			t.Fatal("expected error toast")
		}
	})

	t.Run("c key cycles quality presets and invokes OnQualityChange", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		var got []int
		s.Deps.OnQualityChange = func(q int) error {
			got = append(got, q)
			return nil
		}
		var cmd tea.Cmd
		s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
		if s.Quality != 1080 {
			t.Fatalf("expected Quality 1080 after cycling from 0, got %d", s.Quality)
		}
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil {
					c()
				}
			}
		}
		if len(got) != 1 || got[0] != 1080 {
			t.Fatalf("expected OnQualityChange [1080], got %v", got)
		}
	})
}

func runBatchForSearch(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return msg
	}
	resCh := make(chan tea.Msg, len(batch))
	count := 0
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		count++
		go func(c tea.Cmd) {
			resCh <- c()
		}(sub)
	}
	var fallback tea.Msg
	for i := 0; i < count; i++ {
		m := <-resCh
		if sd, ok := m.(SearchDoneMsg); ok {
			return sd
		}
		switch m.(type) {
		case AnimTickMsg, ToastExpiredMsg, TickMsg, nil:
		default:
			if fallback == nil {
				fallback = m
			}
		}
	}
	return fallback
}

func runBatchSync(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				c()
			}
		}
	}
}

type controlledSearchCatalog struct {
	mu      sync.Mutex
	calls   int
	started chan int
	release []chan []model.Video
}

func newControlledSearchCatalog(gates ...chan []model.Video) *controlledSearchCatalog {
	return &controlledSearchCatalog{
		started: make(chan int, len(gates)+4),
		release: gates,
	}
}

func (c *controlledSearchCatalog) Feed(context.Context, model.Tab) ([]model.Video, error) {
	return nil, nil
}

func (c *controlledSearchCatalog) Search(ctx context.Context, _ string) ([]model.Video, error) {
	c.mu.Lock()
	idx := c.calls
	c.calls++
	c.mu.Unlock()

	c.started <- idx
	if idx < len(c.release) {
		select {
		case res := <-c.release[idx]:
			return res, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, ctx.Err()
}

func TestMultiRoundSearchClearsPreviousAndPreventsConcat(t *testing.T) {
	s, cat, _, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 120, 38
	cat.Results["pink floyd"] = []model.Video{
		{ID: "pf1", Title: "Pink Floyd - Time", Channel: "Pink Floyd", Duration: "07:05"},
	}

	// Round 1 via '/'
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch || s.SearchDraft != "" {
		t.Fatalf("round 1 focus/draft = (%v, %q), want (FocusSearch, \"\")", s.Focus, s.SearchDraft)
	}
	for _, r := range "golang" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected round 1 search cmd")
	}
	s, _ = s.Update(runBatchForSearch(cmd))
	if len(s.SearchResults) != 2 {
		t.Fatalf("round 1 results = %d, want 2", len(s.SearchResults))
	}
	s.SetSelection(1)
	s.ResultScroll = 1

	// Round 2 via '/': on ViewSearch, '/' prefills active SearchQuery for editing (no leftover draft).
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch {
		t.Fatalf("round 2 Focus = %v, want FocusSearch", s.Focus)
	}
	if s.SearchDraft != "golang" || s.SearchCursorPos() != len([]rune("golang")) {
		t.Fatalf("round 2 SearchDraft/cursor = (%q, %d), want (\"golang\", 6)", s.SearchDraft, s.SearchCursorPos())
	}
	if s.SearchQuery != "golang" || len(s.SearchResults) != 2 {
		t.Fatalf("expected prior SearchQuery/SearchResults intact while typing, got query=%q len=%d", s.SearchQuery, len(s.SearchResults))
	}
	// Clear prefilled draft with ctrl+u before typing new query
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if s.SearchDraft != "" {
		t.Fatalf("after ctrl+u SearchDraft = %q, want empty", s.SearchDraft)
	}

	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("pink floyd")})
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.SearchQuery != "pink floyd" {
		t.Fatalf("round 2 SearchQuery = %q, want %q", s.SearchQuery, "pink floyd")
	}
	if s.SearchDraft != "" {
		t.Fatalf("SearchDraft after submit = %q, want empty", s.SearchDraft)
	}
	if len(s.SearchResults) != 0 {
		t.Fatalf("expected previous SearchResults cleared immediately on submit, got %d", len(s.SearchResults))
	}
	if !s.SearchPending || s.ResultIdx != 0 || s.ResultScroll != 0 {
		t.Fatalf("expected pending=true and reset indices, got pending=%v idx=%d scroll=%d",
			s.SearchPending, s.ResultIdx, s.ResultScroll)
	}
	s, _ = s.Update(runBatchForSearch(cmd))
	if len(s.SearchResults) != 1 || s.SearchResults[0].ID != "pf1" {
		t.Fatalf("round 2 results = %+v, want [pf1]", s.SearchResults)
	}

	// Round 3 via mouse click on search bar when unfocused discards stale draft and opens active SearchQuery for editing.
	s.SearchDraft = "leftover"
	_, _, barStart := s.headerSearchBounds()
	s, _ = s.Update(tea.MouseMsg{
		X:      barStart + 2,
		Y:      1,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.Focus != FocusSearch || s.SearchDraft != "pink floyd" {
		t.Fatalf("mouse focus search = (%v, %q), want (FocusSearch, \"pink floyd\")", s.Focus, s.SearchDraft)
	}

	// Clicking inside search bar while already focused preserves current draft and positions cursor.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("abc")})
	s, _ = s.Update(tea.MouseMsg{
		X:      barStart + 2,
		Y:      1,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.SearchDraft != "abc" || s.SearchCursorPos() != 1 {
		t.Fatalf("re-clicking focused search bar gave draft=%q cursor=%d, want (\"abc\", 1)", s.SearchDraft, s.SearchCursorPos())
	}
}

func TestStaleAndCanceledSearchIgnoredBySeq(t *testing.T) {
	gate1 := make(chan []model.Video)
	gate2 := make(chan []model.Video, 1)
	cat := newControlledSearchCatalog(gate1, gate2)
	s := NewState(Dependencies{Catalog: cat})
	defer s.Close()

	// Start search 1 ("golang")
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("golang")})
	var cmd1 tea.Cmd
	s, cmd1 = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd1 == nil {
		t.Fatal("expected cmd1")
	}
	done1 := make(chan tea.Msg, 1)
	go func() { done1 <- runBatchForSearch(cmd1) }()
	<-cat.started

	// Restart search 2 with the exact same query "golang" while search 1 is in flight
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("golang")})
	var cmd2 tea.Cmd
	s, cmd2 = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd2 == nil {
		t.Fatal("expected cmd2")
	}

	// Search 1 was canceled by SubmitSearch; its SearchDoneMsg must be ignored without clearing SearchPending or setting Toast
	msg1 := <-done1
	s, _ = s.Update(msg1)
	if !s.SearchPending {
		t.Fatal("expected SearchPending to remain true after stale canceled search 1 returned")
	}
	if s.Toast != "" {
		t.Fatalf("expected no error toast on canceled search, got %q", s.Toast)
	}

	// Even if a stale seq=1 message arrives with non-empty results for the same query, it must be ignored
	s, _ = s.Update(SearchDoneMsg{
		Query:  "golang",
		Seq:    1,
		Videos: []model.Video{{ID: "stale", Title: "Stale"}},
	})
	if len(s.SearchResults) != 0 || !s.SearchPending {
		t.Fatalf("stale seq=1 payload leaked into state: results=%+v pending=%v", s.SearchResults, s.SearchPending)
	}

	// Now search 2 completes
	fresh := []model.Video{{ID: "fresh", Title: "Fresh Result"}}
	gate2 <- fresh
	msg2 := runBatchForSearch(cmd2)
	<-cat.started
	s, _ = s.Update(msg2)
	if s.SearchPending {
		t.Fatal("expected SearchPending=false after current search 2 finished")
	}
	if len(s.SearchResults) != 1 || s.SearchResults[0].ID != "fresh" {
		t.Fatalf("expected fresh results, got %+v", s.SearchResults)
	}

	// A context.Canceled error matching current seq (or wrapped) clears SearchPending with no toast
	s.SearchPending = true
	s.Toast = ""
	s, _ = s.Update(SearchDoneMsg{
		Query: "golang",
		Seq:   s.searchSeq,
		Err:   fmt.Errorf("search aborted: %w", context.Canceled),
	})
	if s.SearchPending {
		t.Fatal("expected SearchPending=false on canceled current search")
	}
	if s.Toast != "" {
		t.Fatalf("expected no toast for context.Canceled, got %q", s.Toast)
	}

	// Non-cancellation errors still show toast
	s.SearchPending = true
	s, _ = s.Update(SearchDoneMsg{
		Query: "golang",
		Seq:   s.searchSeq,
		Err:   errors.New("network failure"),
	})
	if s.Toast == "" || !strings.Contains(s.Toast, "network failure") {
		t.Fatalf("expected error toast for non-cancel error, got %q", s.Toast)
	}
}

func TestSearchInputEditingShortcutsAndPaste(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()
	s.SearchQuery = "previous query"
	s.SearchResults = []model.Video{{ID: "keep1", Title: "Keep"}}
	s.Focus = FocusSearch

	// Pasted runes sanitize \r, \n, \t -> ' ' and drop control chars < 32
	s, _ = s.Update(tea.KeyMsg{
		Type:  tea.KeyRunes,
		Runes: []rune("soda\nstereo\t\r\x07live"),
		Paste: true,
	})
	if s.SearchDraft != "soda stereo  live" {
		t.Fatalf("after sanitized paste got %q, want %q", s.SearchDraft, "soda stereo  live")
	}

	// delete, ctrl+h, backspace delete last rune cleanly (including multibyte UTF-8)
	s.SearchDraft = "café"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDelete})
	if s.SearchDraft != "caf" {
		t.Fatalf("after delete got %q, want %q", s.SearchDraft, "caf")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlH})
	if s.SearchDraft != "ca" {
		t.Fatalf("after ctrl+h got %q, want %q", s.SearchDraft, "ca")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if s.SearchDraft != "c" {
		t.Fatalf("after backspace got %q, want %q", s.SearchDraft, "c")
	}

	// ctrl+w and alt+backspace delete last word (trim trailing spaces first, then up to previous space)
	s.SearchDraft = "pink floyd   "
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if s.SearchDraft != "pink " {
		t.Fatalf("after ctrl+w got %q, want %q", s.SearchDraft, "pink ")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyBackspace, Alt: true})
	if s.SearchDraft != "" {
		t.Fatalf("after alt+backspace got %q, want %q", s.SearchDraft, "")
	}

	// ctrl+u clears entire draft
	s.SearchDraft = "clear everything"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if s.SearchDraft != "" {
		t.Fatalf("after ctrl+u got %q, want %q", s.SearchDraft, "")
	}

	// esc blurs search and clears draft while keeping previous SearchQuery & SearchResults
	s.SearchDraft = "aborted"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.Focus != FocusMain || s.SearchDraft != "" {
		t.Fatalf("after esc got focus=%v draft=%q, want FocusMain & empty", s.Focus, s.SearchDraft)
	}
	if s.SearchQuery != "previous query" || len(s.SearchResults) != 1 {
		t.Fatalf("esc clobbered prior search state: query=%q len=%d", s.SearchQuery, len(s.SearchResults))
	}
}

func TestMixKeyTriggersMixPlayback(t *testing.T) {
	t.Run("m key invokes Engine.Play with mix mode and mix toast", func(t *testing.T) {
		t.Parallel()
		s, cat, eng, _ := newTestState()
		defer s.Close()
		s.SetLangPref("es")
		s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

		var cmd tea.Cmd
		s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
		wantToast := "📻 Abriendo Mix: Go Concurrency"
		if s.Toast != wantToast {
			t.Fatalf("Toast = %q, want %q", s.Toast, wantToast)
		}
		runBatchSync(cmd)

		calls := eng.Calls()
		if len(calls) != 1 || calls[0].Method != "Play" || calls[0].Mode != "mix" || calls[0].Video.ID != "vid01" {
			t.Fatalf("unexpected Engine calls: %+v", calls)
		}
	})

	t.Run("mix and playlist prefixes use Mix toast on Enter", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			id        string
			wantToast string
		}{
			{id: "RDOgeR2oqZGTs", wantToast: "📻 Abriendo Mix: Track"},
			{id: "PLabc123", wantToast: "📻 Abriendo Mix: Track"},
			{id: "OLAK5uy_xyz", wantToast: "📻 Abriendo Mix: Track"},
			{id: "dQw4w9WgXcQ", wantToast: "▶ Abriendo en mpv: Track"},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.id, func(t *testing.T) {
				t.Parallel()
				s, _, _, _ := newTestState()
				defer s.Close()
				s.SetLangPref("es")
				s, _ = s.Update(FeedLoadedMsg{
					Tab:    model.TabHome,
					Videos: []model.Video{{ID: tc.id, Title: "Track"}},
				})
				var cmd tea.Cmd
				s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
				if s.Toast != tc.wantToast {
					t.Fatalf("Toast = %q, want %q", s.Toast, tc.wantToast)
				}
				runBatchSync(cmd)
			})
		}
	})
}

type spyPlayerEngine struct {
	*player.FakeEngine
	mu               sync.Mutex
	prefetched       []string
	autoplayStates   []bool
	autoplayFallback []string
	pauseCalls       int
}

func newSpyPlayerEngine() *spyPlayerEngine {
	return &spyPlayerEngine{FakeEngine: player.NewFakeEngine()}
}

func (e *spyPlayerEngine) Prefetch(v model.Video) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prefetched = append(e.prefetched, v.ID)
}

func (e *spyPlayerEngine) SetAutoplay(enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.autoplayStates = append(e.autoplayStates, enabled)
}

func (e *spyPlayerEngine) SetAutoplayFallback(ids []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.autoplayFallback = append([]string(nil), ids...)
}

func (e *spyPlayerEngine) Pause(_ context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pauseCalls++
	return nil
}

func (e *spyPlayerEngine) snapshot() (prefetched []string, autoplayStates []bool, fallback []string, pauseCalls int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.prefetched...),
		append([]bool(nil), e.autoplayStates...),
		append([]string(nil), e.autoplayFallback...),
		e.pauseCalls
}

func collectNonTickMsgs(cmd tea.Cmd, timeout time.Duration) []tea.Msg {
	if cmd == nil {
		return nil
	}
	ch := make(chan tea.Msg, 32)
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		m := c()
		if batch, ok := m.(tea.BatchMsg); ok {
			var wg sync.WaitGroup
			for _, sub := range batch {
				if sub == nil {
					continue
				}
				wg.Add(1)
				go func(sc tea.Cmd) {
					defer wg.Done()
					run(sc)
				}(sub)
			}
			wg.Wait()
			return
		}
		if m != nil {
			ch <- m
		}
	}
	done := make(chan struct{})
	go func() {
		run(cmd)
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var msgs []tea.Msg
	for {
		select {
		case m := <-ch:
			switch m.(type) {
			case AnimTickMsg, ToastExpiredMsg, TickMsg:
				continue
			}
			msgs = append(msgs, m)
		case <-done:
			for len(ch) > 0 {
				m := <-ch
				switch m.(type) {
				case AnimTickMsg, ToastExpiredMsg, TickMsg:
					continue
				}
				msgs = append(msgs, m)
			}
			return msgs
		case <-timer.C:
			return msgs
		}
	}
}

func TestCollapsiblePlayerBarAndMouseCoords(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 120, 38

	if s.HasPlayerBar() {
		t.Fatal("expected HasPlayerBar() to be false initially")
	}
	if !s.Autoplay {
		t.Fatal("expected Autoplay to default to true")
	}

	var videos []model.Video
	for i := 0; i < 9; i++ {
		videos = append(videos, model.Video{
			ID:       fmt.Sprintf("v%02d", i),
			Title:    fmt.Sprintf("Video %02d", i),
			Channel:  "Chan",
			Duration: "04:00",
		})
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	// Click near the bottom (y = s.Height - 3): with collapsed player bar this must hit row 2 card 6, not player controls.
	s, _ = s.Update(tea.MouseMsg{
		X:      s.mainOriginX() + 2,
		Y:      s.Height - 3,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.SelectedIdx != 6 {
		t.Fatalf("expected click at y=%d with collapsed player bar to select idx 6, got %d", s.Height-3, s.SelectedIdx)
	}
	if len(eng.Calls()) != 0 {
		t.Fatalf("expected no engine calls from main grid selection click, got %+v", eng.Calls())
	}

	// PlaySelected enters PlayLoading immediately, expanding the player bar.
	var cmd tea.Cmd
	s, cmd = s.PlaySelected("auto")
	if !s.PlayLoading || s.PlayLoadingTitle != "Video 06" {
		t.Fatalf("expected PlayLoading=true title=%q, got loading=%v title=%q", "Video 06", s.PlayLoading, s.PlayLoadingTitle)
	}
	if !s.HasPlayerBar() {
		t.Fatal("expected HasPlayerBar() == true while PlayLoading")
	}

	// While player bar is visible, clicking bottom transport Play/Pause must hit player controls.
	lay := s.PlayerBarLayout()
	_, pauseCmd := s.Update(tea.MouseMsg{
		X:      (lay.PlayPauseX0 + lay.PlayPauseX1) / 2,
		Y:      s.Height - 2,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	_ = collectNonTickMsgs(pauseCmd, 150*time.Millisecond)
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)

	foundTogglePause := false
	for _, c := range eng.Calls() {
		if c.Method == "TogglePause" {
			foundTogglePause = true
			break
		}
	}
	if !foundTogglePause {
		t.Fatalf("expected bottom player click while HasPlayerBar()=true to trigger TogglePause, calls=%+v", eng.Calls())
	}

	// Receiving PlayerStatusMsg{IsRunning: true} clears PlayLoading while keeping player bar visible.
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, Title: "Video 06"}})
	if s.PlayLoading {
		t.Fatal("expected PlayerStatusMsg{IsRunning: true} to clear PlayLoading")
	}
	if !s.HasPlayerBar() {
		t.Fatal("expected HasPlayerBar() == true when IsRunning == true")
	}

	// Stopping playback collapses player bar again.
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: false}})
	if s.HasPlayerBar() {
		t.Fatal("expected HasPlayerBar() == false when IsRunning == false and PlayLoading == false")
	}
}

func TestPrefetchLookaheadAndAutoplayFallback(t *testing.T) {
	spy := newSpyPlayerEngine()
	cat := &catalog.FakeCatalog{}
	s := NewState(Dependencies{Catalog: cat, Engine: spy, Store: store.NewFakeStore(), InitialLang: "en"})
	defer s.Close()

	var videos []model.Video
	for i := 0; i < 20; i++ {
		v := model.Video{ID: fmt.Sprintf("id%02d", i), Title: fmt.Sprintf("Track %02d", i)}
		if i == 2 {
			v.IsLive = true
		}
		videos = append(videos, v)
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
	prefetched, _, _, _ := spy.snapshot()
	// FeedLoadedMsg prefetches selection (id00,id01,id02) + prefetchTop(4) (id00..id03), so id03 must be prefetched.
	foundTop4 := false
	for _, id := range prefetched {
		if id == "id03" {
			foundTop4 = true
		}
	}
	if !foundTop4 {
		t.Fatalf("expected FeedLoadedMsg prefetchTop(4) to include id03, prefetched=%v", prefetched)
	}

	spy.mu.Lock()
	spy.prefetched = nil
	spy.mu.Unlock()
	s.SetSelection(5)
	prefetched, _, _, _ = spy.snapshot()
	if len(prefetched) != 3 || prefetched[0] != "id05" || prefetched[1] != "id06" || prefetched[2] != "id07" {
		t.Fatalf("expected SetSelection(5) to prefetch [id05 id06 id07], got %v", prefetched)
	}

	s.SetSelection(0)
	var cmd tea.Cmd
	_, cmd = s.PlaySelected("auto")
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	_, autoplayStates, fallback, _ := spy.snapshot()
	if len(autoplayStates) == 0 || !autoplayStates[len(autoplayStates)-1] {
		t.Fatalf("expected SetAutoplay(true) on PlaySelected, got %v", autoplayStates)
	}
	if len(fallback) != 15 {
		t.Fatalf("expected 15 upcoming non-live fallback IDs, got %d (%v)", len(fallback), fallback)
	}
	for _, id := range fallback {
		if id == "id00" || id == "id02" {
			t.Fatalf("fallback unexpectedly included current or live ID %q: %v", id, fallback)
		}
	}
}

func TestAnimTickLifecycle(t *testing.T) {
	s, cat, _, _ := newTestState()
	defer s.Close()

	// 1. Init() with catalog starts Syncing and AnimTick lifecycle
	initCmd := s.Init()
	if !s.Syncing || !s.animActive || initCmd == nil {
		t.Fatalf("expected Init() with catalog to set Syncing=true, animActive=true, non-nil cmd; got syncing=%v active=%v cmd=%v",
			s.Syncing, s.animActive, initCmd != nil)
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})
	s, cmd := s.Update(AnimTickMsg(time.Now()))
	if cmd != nil || s.animActive {
		t.Fatalf("expected AnimTickMsg to stop after initial FeedLoadedMsg, got cmd=%v active=%v", cmd != nil, s.animActive)
	}

	// 2. Syncing lifecycle via 'r'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if !s.Syncing || cmd == nil {
		t.Fatalf("expected Syncing=true and non-nil cmd on 'r'")
	}
	s, cmd = s.Update(AnimTickMsg(time.Now()))
	if s.AnimFrame != 1 || cmd == nil {
		t.Fatalf("expected AnimFrame=1 and continuing tick cmd while Syncing, got frame=%d cmd=%v", s.AnimFrame, cmd != nil)
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})
	s, cmd = s.Update(AnimTickMsg(time.Now()))
	if cmd != nil {
		t.Fatal("expected AnimTickMsg to stop ticking (cmd == nil) after Syncing finishes")
	}

	// 2. SearchPending lifecycle
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("golang")})
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !s.SearchPending || cmd == nil {
		t.Fatal("expected SearchPending=true and non-nil cmd on SubmitSearch")
	}
	beforeFrame := s.AnimFrame
	s, cmd = s.Update(AnimTickMsg(time.Now()))
	if s.AnimFrame != beforeFrame+1 || cmd == nil {
		t.Fatalf("expected AnimFrame to advance during SearchPending")
	}
	s, _ = s.Update(SearchDoneMsg{Query: "golang", Seq: s.searchSeq, Videos: cat.Results["golang"]})
	s, cmd = s.Update(AnimTickMsg(time.Now()))
	if cmd != nil {
		t.Fatal("expected AnimTickMsg to stop ticking after SearchDoneMsg")
	}

	// 3. PlayLoading lifecycle
	s.View = ViewHome
	s.SetSelection(0)
	s, cmd = s.PlaySelected("auto")
	if !s.PlayLoading || cmd == nil {
		t.Fatal("expected PlayLoading=true and non-nil cmd on PlaySelected")
	}
	beforeFrame = s.AnimFrame
	s, cmd = s.Update(AnimTickMsg(time.Now()))
	if s.AnimFrame != beforeFrame+1 || cmd == nil {
		t.Fatalf("expected AnimFrame to advance during PlayLoading")
	}
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, Title: "Go Concurrency"}})
	_, cmd = s.Update(AnimTickMsg(time.Now()))
	if cmd != nil {
		t.Fatal("expected AnimTickMsg to stop ticking after PlayerStatusMsg{IsRunning: true}")
	}
}

func TestStillWatchingTriggersAfterAutoplayLimitAndResumes(t *testing.T) {
	spy := newSpyPlayerEngine()
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{
			model.TabHome: {{ID: "v0", Title: "Seed Track", Duration: "03:00"}},
		},
	}
	s := NewState(Dependencies{Catalog: cat, Engine: spy, Store: store.NewFakeStore(), InitialLang: "en"})
	defer s.Close()
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// Toggle Autoplay via 'A'
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	if s.Autoplay || s.Toast != "⏹ Autoplay: OFF" {
		t.Fatalf("expected Autoplay=false toast=%q, got %v %q", "⏹ Autoplay: OFF", s.Autoplay, s.Toast)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	if !s.Autoplay || s.Toast != "🔁 Autoplay: ON" {
		t.Fatalf("expected Autoplay=true toast=%q, got %v %q", "🔁 Autoplay: ON", s.Autoplay, s.Toast)
	}

	// Start playing Seed Track, then simulate user inactivity > 12s
	var cmd tea.Cmd
	s, cmd = s.PlaySelected("auto")
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, Title: "Seed Track"}})
	s.LastInteractionAt = time.Now().Add(-20 * time.Second)

	for i := 1; i <= 7; i++ {
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
			IsRunning: true,
			Paused:    false,
			Title:     fmt.Sprintf("Auto Track %d", i),
		}})
		if s.ShowStillWatching {
			t.Fatalf("ShowStillWatching triggered early on track %d", i)
		}
		if s.AutoplayTracksSinceInput != i {
			t.Fatalf("AutoplayTracksSinceInput = %d, want %d", s.AutoplayTracksSinceInput, i)
		}
	}

	// 8th automatic track transition triggers Still Watching and deterministic Pause
	s, cmd = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		Paused:    false,
		Title:     "Auto Track 8",
	}})
	if !s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching=true on 8th automatic track transition")
	}
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	_, _, _, pauseCalls := spy.snapshot()
	if pauseCalls != 1 {
		t.Fatalf("expected pauser.Pause called once, got %d", pauseCalls)
	}

	// Pressing Enter dismisses modal, resets counter, resumes playback, and sets toast
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching=false after Enter")
	}
	if s.AutoplayTracksSinceInput != 0 {
		t.Fatalf("expected AutoplayTracksSinceInput=0 after resume, got %d", s.AutoplayTracksSinceInput)
	}
	if s.Toast != s.Catalog().App.ToastResumePlayback {
		t.Fatalf("Toast = %q, want %q", s.Toast, s.Catalog().App.ToastResumePlayback)
	}
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	resumed := false
	for _, c := range spy.Calls() {
		if c.Method == "TogglePause" {
			resumed = true
		}
	}
	if !resumed {
		t.Fatalf("expected TogglePause call to resume playback, calls=%+v", spy.Calls())
	}

	// Idle >= 60 minutes with >= 1 autoplay track also triggers Still Watching; Esc keeps paused.
	s.LastInteractionAt = time.Now().Add(-65 * time.Minute)
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		Paused:    false,
		Title:     "Auto Track 9",
	}})
	if !s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching=true after >=60m idle autoplay transition")
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.ShowStillWatching || s.Toast != s.Catalog().App.ToastPausePlayback || s.AutoplayTracksSinceInput != 0 {
		t.Fatalf("unexpected state after Esc on StillWatching: show=%v toast=%q count=%d",
			s.ShowStillWatching, s.Toast, s.AutoplayTracksSinceInput)
	}

	// Title update within 12s grace period after user activity does NOT increment AutoplayTracksSinceInput
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		Paused:    false,
		Title:     "Normalized Title Within Grace",
	}})
	if s.AutoplayTracksSinceInput != 0 {
		t.Fatalf("expected title change within 12s grace not to increment counter, got %d", s.AutoplayTracksSinceInput)
	}

	// Left mouse click outside modal dismisses StillWatching and resumes
	s.LastInteractionAt = time.Now().Add(-65 * time.Minute)
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		Paused:    false,
		Title:     "Auto Track 10",
	}})
	if !s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching=true before mouse dismiss")
	}
	// Tab switches focus to "Keep paused" button (idx=1) and Enter keeps paused
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyTab})
	if s.StillWatchingIdx != 1 {
		t.Fatalf("expected StillWatchingIdx=1 after Tab, got %d", s.StillWatchingIdx)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowStillWatching || s.Toast != s.Catalog().App.ToastPausePlayback {
		t.Fatalf("expected Keep Paused after Tab+Enter, show=%v toast=%q", s.ShowStillWatching, s.Toast)
	}

	// Clicking specifically on the "Keep paused" button keeps paused; clicking outside resumes
	s.Width, s.Height = 120, 36
	s.ShowStillWatching = true
	s.StillWatchingIdx = 0
	_, _, _, _, btnY, _, _, pauseX0, _ := s.StillWatchingModalBounds()
	s, _ = s.Update(tea.MouseMsg{X: pauseX0 + 1, Y: btnY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.ShowStillWatching || s.Toast != s.Catalog().App.ToastPausePlayback {
		t.Fatalf("expected Keep Paused when clicking pause button, show=%v toast=%q", s.ShowStillWatching, s.Toast)
	}

	s.LastInteractionAt = time.Now().Add(-65 * time.Minute)
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning: true,
		Paused:    false,
		Title:     "Auto Track 10b",
	}})
	if !s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching=true before outside click")
	}
	s, cmd = s.Update(tea.MouseMsg{X: 10, Y: 10, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.ShowStillWatching || s.Toast != s.Catalog().App.ToastResumePlayback || s.AutoplayTracksSinceInput != 0 {
		t.Fatalf("unexpected state after mouse dismiss: show=%v toast=%q count=%d",
			s.ShowStillWatching, s.Toast, s.AutoplayTracksSinceInput)
	}
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)

	// Toggling 'A' inside ShowSettings flips Autoplay, and with Autoplay=false StillWatching never triggers
	s.ShowSettings = true
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	if s.Autoplay || !s.ShowSettings || s.Toast != "⏹ Autoplay: OFF" {
		t.Fatalf("expected Autoplay=false inside settings modal, got autoplay=%v show=%v toast=%q",
			s.Autoplay, s.ShowSettings, s.Toast)
	}
	s.ShowSettings = false
	s.LastInteractionAt = time.Now().Add(-65 * time.Minute)
	for i := 11; i <= 20; i++ {
		s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
			IsRunning: true,
			Paused:    false,
			Title:     fmt.Sprintf("Manual Track %d", i),
		}})
	}
	if s.ShowStillWatching {
		t.Fatal("expected ShowStillWatching to remain false when Autoplay is disabled")
	}
}

type channelSpyCatalog struct {
	*catalog.FakeCatalog
	channelVideos []model.Video
	lastChannel   string
}

func (c *channelSpyCatalog) ChannelVideos(_ context.Context, v model.Video, _ int) ([]model.Video, error) {
	c.lastChannel = v.Channel
	return c.channelVideos, nil
}

func TestV040ShortcutsVideoSponsorThemeChannelSubsChaptersLyrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{
				"trackName":    "De Música Ligera",
				"artistName":   "Soda Stereo",
				"syncedLyrics": "[00:05.00] Ella durmió\n[00:12.00] Al calor de las masas",
			},
		})
	}))
	defer srv.Close()

	lrc := lyrics.NewClient()
	lrc.BaseURL = srv.URL

	cat := &channelSpyCatalog{
		FakeCatalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{
				model.TabHome: {
					{ID: "vid11111111", Title: "De Música Ligera (Official Video)", Channel: "Soda Stereo", Duration: "04:50"},
					{ID: "vid22222222", Title: "Persiana Americana", Channel: "Soda Stereo", Duration: "05:00"},
				},
			},
		},
		channelVideos: []model.Video{
			{ID: "chan001", Title: "En la Ciudad de la Furia", Channel: "Soda Stereo", Duration: "05:40"},
			{ID: "chan002", Title: "Prófugos", Channel: "Soda Stereo", Duration: "05:20"},
		},
	}
	eng := player.NewFakeEngine()
	eng.SetChapters([]player.Chapter{
		{Title: "Intro", Time: 0},
		{Title: "Estribillo", Time: 62},
	})
	st := store.NewFakeStore()

	var cbMu sync.Mutex
	var savedThemes []string
	var savedSB []bool
	sbInit := true
	s := NewState(Dependencies{
		Catalog:             cat,
		Engine:              eng,
		Store:               st,
		LyricsClient:        lrc,
		InitialLang:         "en",
		InitialSponsorBlock: &sbInit,
		OnThemeChange: func(name string) error {
			cbMu.Lock()
			savedThemes = append(savedThemes, name)
			cbMu.Unlock()
			return nil
		},
		OnSponsorBlockChange: func(enabled bool) error {
			cbMu.Lock()
			savedSB = append(savedSB, enabled)
			cbMu.Unlock()
			return nil
		},
	})
	defer s.Close()
	s.Width = 120
	s.Height = 36
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// 1. Hot Audio/Video toggle via 'V'
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'V'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.Toast != s.Catalog().App.ToastAudioOnly {
		t.Fatalf("expected %q toast after V, got %q", s.Catalog().App.ToastAudioOnly, s.Toast)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'V'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.Toast != s.Catalog().App.ToastVideoEnabled {
		t.Fatalf("expected %q toast after second V, got %q", s.Catalog().App.ToastVideoEnabled, s.Toast)
	}

	// 1b. Live subtitles toggle via 'C'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if !eng.SubtitlesOn || s.Toast != s.Catalog().App.ToastSubtitlesOn {
		t.Fatalf("expected SubtitlesOn=true and %q toast after C, got SubtitlesOn=%v toast=%q", s.Catalog().App.ToastSubtitlesOn, eng.SubtitlesOn, s.Toast)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if eng.SubtitlesOn || s.Toast != s.Catalog().App.ToastSubtitlesOff {
		t.Fatalf("expected SubtitlesOn=false and %q toast after second C, got SubtitlesOn=%v toast=%q", s.Catalog().App.ToastSubtitlesOff, eng.SubtitlesOn, s.Toast)
	}

	// 1c. Picture-in-Picture toggle via 'P'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if !eng.PiPOn || s.Toast != s.Catalog().App.ToastPiPOn {
		t.Fatalf("expected PiPOn=true and %q toast after P, got PiPOn=%v toast=%q", s.Catalog().App.ToastPiPOn, eng.PiPOn, s.Toast)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if eng.PiPOn || s.Toast != s.Catalog().App.ToastPiPOff {
		t.Fatalf("expected PiPOn=false and %q toast after second P, got PiPOn=%v toast=%q", s.Catalog().App.ToastPiPOff, eng.PiPOn, s.Toast)
	}

	// 2. SponsorBlock toggle via 'B'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'B'}})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	if s.SponsorBlock || eng.SponsorBlockEnabled() || s.Toast != "🛡 SponsorBlock: OFF" {
		t.Fatalf("expected SponsorBlock OFF, state=%v engine=%v toast=%q", s.SponsorBlock, eng.SponsorBlockEnabled(), s.Toast)
	}
	cbMu.Lock()
	gotSB := slices.Clone(savedSB)
	cbMu.Unlock()
	if !slices.Equal(gotSB, []bool{false}) {
		t.Fatalf("OnSponsorBlockChange = %v, want [false]", gotSB)
	}

	// 3. Theme cycling via 't'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	cbMu.Lock()
	gotThemes := slices.Clone(savedThemes)
	cbMu.Unlock()
	if s.ThemeName != "catppuccin" || !slices.Equal(gotThemes, []string{"catppuccin"}) {
		t.Fatalf("ThemeName=%q savedThemes=%v, want catppuccin", s.ThemeName, gotThemes)
	}

	// 4. Subscribe toggle via 's'
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if !slices.Equal(s.Subscriptions, []string{"Soda Stereo"}) {
		t.Fatalf("Subscriptions = %v, want [Soda Stereo]", s.Subscriptions)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if len(s.Subscriptions) != 0 {
		t.Fatalf("expected empty subscriptions after toggle off, got %v", s.Subscriptions)
	}

	// 5. Channel drill-down via 'g' and Esc back to ViewHome
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	if s.View != ViewChannel || !s.ChannelPending {
		t.Fatalf("expected ViewChannel & ChannelPending after g, got view=%v pending=%v", s.View, s.ChannelPending)
	}
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.ChannelPending || len(s.VisibleItems()) != 2 || s.VisibleItems()[0].ID != "chan001" {
		t.Fatalf("unexpected channel view items=%+v pending=%v", s.VisibleItems(), s.ChannelPending)
	}
	if cat.lastChannel != "Soda Stereo" {
		t.Fatalf("expected channel fetch for Soda Stereo, got %q", cat.lastChannel)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.View != ViewHome {
		t.Fatalf("expected Esc from ViewChannel to return to ViewHome, got %v", s.View)
	}

	// 6. Chapters modal via 'o', navigate with 'j', seek with Enter
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	for _, msg := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if !s.ShowChapters || len(s.Chapters) != 2 {
		t.Fatalf("expected ShowChapters=true with 2 chapters, got show=%v len=%d", s.ShowChapters, len(s.Chapters))
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	if s.ShowChapters || !strings.Contains(s.Toast, "Estribillo") {
		t.Fatalf("expected chapter seek & close, show=%v toast=%q", s.ShowChapters, s.Toast)
	}
	foundSeekAbs := false
	for _, c := range eng.Calls() {
		if c.Method == "SeekAbsolute" && c.Delta == 62 {
			foundSeekAbs = true
		}
	}
	if !foundSeekAbs {
		t.Fatalf("expected FakeEngine SeekAbsolute(62), calls=%+v", eng.Calls())
	}

	// 7. Synced lyrics via 'L'
	s.PlayerStatus = player.Status{IsRunning: true, Title: "De Música Ligera (Official Video)", TimePos: 14}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'L'}})
	if !s.ShowLyrics || !s.LyricsLoading {
		t.Fatalf("expected ShowLyrics=true LyricsLoading=true after L, got show=%v loading=%v", s.ShowLyrics, s.LyricsLoading)
	}
	for _, msg := range collectNonTickMsgs(cmd, 250*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.LyricsLoading || len(s.Lyrics.Synced) != 2 || s.LyricsErr != "" {
		t.Fatalf("unexpected lyrics result: loading=%v synced=%v err=%q", s.LyricsLoading, s.Lyrics.Synced, s.LyricsErr)
	}
	if idx := lyrics.ActiveLineIndex(s.Lyrics.Synced, s.PlayerStatus.TimePos); idx != 1 {
		t.Fatalf("ActiveLineIndex at 14s = %d, want 1", idx)
	}
}

func TestApp_MouseHoverQualityModalAndLowercaseKeys(t *testing.T) {
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{
			model.TabHome: {
				{ID: "v0", Title: "Track Zero", Channel: "Ch0", Duration: "03:00"},
				{ID: "v1", Title: "Track One", Channel: "Ch1", Duration: "04:00"},
				{ID: "v2", Title: "Track Two", Channel: "Ch2", Duration: "05:00"},
			},
		},
	}
	eng := player.NewFakeEngine()
	var savedQ []int
	var savedAudio []bool
	var mu sync.Mutex

	s := NewState(Dependencies{
		Catalog:     cat,
		Engine:      eng,
		Store:       store.NewFakeStore(),
		InitialLang: "es",
		OnQualityChange: func(q int) error {
			mu.Lock()
			savedQ = append(savedQ, q)
			mu.Unlock()
			return nil
		},
		OnAudioOnlyChange: func(a bool) error {
			mu.Lock()
			savedAudio = append(savedAudio, a)
			mu.Unlock()
			return nil
		},
	})
	defer s.Close()
	s.Width, s.Height = 120, 38
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// 1. Mouse hover selects card 1 without starting playback, then single click plays it immediately.
	col1X := s.mainOriginX() + s.gridCardWidth() + 4
	s, cmd := s.Update(tea.MouseMsg{
		X:      col1X,
		Y:      7,
		Action: tea.MouseActionMotion,
	})
	if cmd != nil {
		t.Fatalf("expected nil cmd on hover motion, got non-nil")
	}
	if s.SelectedIdx != 1 || len(eng.Calls()) != 0 {
		t.Fatalf("expected hover to select idx 1 without playing, got idx=%d calls=%v", s.SelectedIdx, eng.Calls())
	}
	s, cmd = s.Update(tea.MouseMsg{
		X:      col1X,
		Y:      7,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if len(eng.Calls()) == 0 || eng.Calls()[0].Video.ID != "v1" {
		t.Fatalf("expected immediate Play(v1) on single click after hover, got calls=%+v", eng.Calls())
	}

	// 2. 'f' opens ShowQualityModal; selecting Solo Audio sets AudioOnly and SetPlaybackProfile; '360p Ahorro' sets 360.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if !s.ShowQualityModal {
		t.Fatal("expected ShowQualityModal=true after f key")
	}
	// Press '5' for Solo Audio (index 4).
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	if s.ShowQualityModal || !s.AudioOnly || s.QualityLabel() != "Solo Audio" {
		t.Fatalf("expected Solo Audio applied, modal=%v audio=%v label=%q", s.ShowQualityModal, s.AudioOnly, s.QualityLabel())
	}
	if !eng.AudioOnly() {
		t.Fatal("expected FakeEngine AudioOnly=true via SetPlaybackProfile")
	}
	// Click [Calidad: Solo Audio ▾] or open modal via 'f' and click option 3 ("360p Ahorro").
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	leftX, _, _, _, optStartY := s.QualityModalBounds()
	s, cmd = s.Update(tea.MouseMsg{
		X:      leftX + 4,
		Y:      optStartY + 3,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	if s.Quality != 360 || s.AudioOnly || s.QualityLabel() != "360p Ahorro" {
		t.Fatalf("expected 360p Ahorro applied by click, q=%d audio=%v label=%q", s.Quality, s.AudioOnly, s.QualityLabel())
	}

	mu.Lock()
	if !slices.Equal(savedQ, []int{720, 360}) || !slices.Equal(savedAudio, []bool{true, false}) {
		mu.Unlock()
		t.Fatalf("saved callbacks mismatch: q=%v audio=%v", savedQ, savedAudio)
	}
	mu.Unlock()

	// 3. Lowercase 'b' toggles SponsorBlock, lowercase 'l' toggles Lyrics, and SwitchTab resets FocusMain.
	s.Focus = FocusSidebar
	s, _ = s.SwitchTab(model.TabMusic)
	if s.Focus != FocusMain {
		t.Fatalf("expected SwitchTab to reset Focus=FocusMain, got %v", s.Focus)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	if s.SponsorBlock {
		t.Fatal("expected lowercase b to toggle SponsorBlock OFF")
	}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Track One"}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if !s.ShowLyrics {
		t.Fatal("expected lowercase l to toggle ShowLyrics ON")
	}
}

func TestApp_SettingsStudioLiveChipAndStaleTitleGuard(t *testing.T) {
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{
			model.TabHome: {
				{ID: "v1", Title: "Song A", Channel: "Ch1", Duration: "03:00"},
				{ID: "v2", Title: "Song B", Channel: "Ch2", Duration: "04:00"},
			},
		},
		Results: map[string][]model.Video{
			"en vivo live": {
				{ID: "live99", Title: "24/7 Radio Live", Channel: "Radio", IsLive: true},
			},
		},
	}
	eng := player.NewFakeEngine()
	var themes []string
	var mu sync.Mutex

	s := NewState(Dependencies{
		Catalog: cat,
		Engine:  eng,
		Store:   store.NewFakeStore(),
		OnThemeChange: func(name string) error {
			mu.Lock()
			themes = append(themes, name)
			mu.Unlock()
			return nil
		},
	})
	defer s.Close()
	s.Width, s.Height = 120, 38
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// 1. Switching track keeps new title locked while old track status ticks are still in flight.
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Song A"}
	s.SetSelection(1)
	s, _ = s.PlaySelected("auto")
	if s.PlayerStatus.Title != "Song B" {
		t.Fatalf("expected immediate PlayerStatus.Title=Song B, got %q", s.PlayerStatus.Title)
	}
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, Title: "Song A", TimePos: 42}})
	if s.PlayerStatus.Title != "Song B" || !s.PlayLoading {
		t.Fatalf("stale Song A status overwrote UI during switch: title=%q loading=%v", s.PlayerStatus.Title, s.PlayLoading)
	}
	s, _ = s.Update(PlayStartedMsg{})
	if s.PlayLoading {
		t.Fatal("expected PlayLoading=false after PlayStartedMsg when mpv already running")
	}

	// 2. Clicking "En vivo" chip fetches live streams automatically when feed has no live items.
	s.HomeChip = 0
	// Second chip at y=4: " Todo " (width=6) at x=12..17, " En vivo " (width=9) at x=19..27
	var cmd tea.Cmd
	s, cmd = s.Update(tea.MouseMsg{X: 21, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.HomeChip != 1 || cmd == nil {
		t.Fatalf("expected HomeChip=1 and live search cmd, got chip=%d cmd=%v", s.HomeChip, cmd)
	}
	for _, msg := range collectNonTickMsgs(cmd, 200*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if items := s.VisibleItems(); len(items) != 1 || items[0].ID != "live99" {
		t.Fatalf("expected En vivo chip to load live99, got %+v", items)
	}

	// 3. Settings Studio supports keyboard nav + hover + click + cycling to "terminal" theme.
	s.ShowSettings = true
	s.SettingsIdx = 0
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}}) // backward from youtube-dark -> terminal
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.ThemeName != "terminal" {
		t.Fatalf("expected ThemeName=terminal after backward step from youtube-dark, got %q", s.ThemeName)
	}
	leftX, _, _, _ := s.SettingsModalBounds()
	// Hover Autoplay row and click it to toggle false.
	rowY, vis := s.SettingsRowScreenY(SettingIdxAutoplay)
	if !vis {
		t.Fatal("expected Autoplay row to be visible in settings modal")
	}
	s, _ = s.Update(tea.MouseMsg{X: leftX + 6, Y: rowY, Action: tea.MouseActionMotion})
	if s.SettingsIdx != SettingIdxAutoplay {
		t.Fatalf("expected mouse hover to highlight SettingsIdx=%d, got %d", SettingIdxAutoplay, s.SettingsIdx)
	}
	s, cmd = s.Update(tea.MouseMsg{X: leftX + 6, Y: rowY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.Autoplay {
		t.Fatal("expected click on Autoplay row to toggle Autoplay OFF")
	}
}

type profileOrderSpy struct {
	*player.FakeEngine
	mu     sync.Mutex
	events []string
}

func (e *profileOrderSpy) SetPlaybackProfile(ctx context.Context, quality int, audioOnly bool) error {
	e.mu.Lock()
	e.events = append(e.events, fmt.Sprintf("SetPlaybackProfile:%d:%v", quality, audioOnly))
	e.mu.Unlock()
	return e.FakeEngine.SetPlaybackProfile(ctx, quality, audioOnly)
}

func (e *profileOrderSpy) Prefetch(v model.Video) {
	e.mu.Lock()
	e.events = append(e.events, "Prefetch:"+v.ID)
	e.mu.Unlock()
}

func (e *profileOrderSpy) snapshotEvents() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}

func TestApp_MouseHoverDoesNotScrollAndSettingsQualityClearsAudioOnly(t *testing.T) {
	videos := make([]model.Video, 12)
	for i := range videos {
		videos[i] = model.Video{
			ID:       fmt.Sprintf("vid%02d", i),
			Title:    fmt.Sprintf("Track %02d", i),
			Channel:  "Channel",
			Duration: "03:30",
		}
	}
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{model.TabHome: videos},
	}
	spy := &profileOrderSpy{FakeEngine: player.NewFakeEngine()}
	s := NewState(Dependencies{
		Catalog:            cat,
		Engine:             spy,
		Store:              store.NewFakeStore(),
		InitialQuality:     1080,
		InitialDefaultMode: "audio",
		InitialAudioOnly:   true,
	})
	defer s.Close()

	// Size 120x38 with no player bar -> bodyH=32, gridCardHeight=15 => 2 full visible rows
	// (y=5..19 and y=20..34), with row 2 partially visible at y=35..36.
	s, _ = s.Update(tea.WindowSizeMsg{Width: 120, Height: 38})
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	if vis := s.VisibleGridRows(); vis != 2 {
		t.Fatalf("VisibleGridRows = %d, want 2 at 120x38", vis)
	}

	// Hovering over the full visible rows and moving down into the partial bottom row must NEVER scroll.
	col0X := s.mainOriginX() + 2
	col1X := s.mainOriginX() + s.gridCardWidth() + 4
	s, _ = s.Update(tea.MouseMsg{X: col1X, Y: 7, Action: tea.MouseActionMotion})
	if s.SelectedIdx != 1 || s.ScrollOffset != 0 {
		t.Fatalf("after hover row 0 col 1: idx=%d scroll=%d, want (1, 0)", s.SelectedIdx, s.ScrollOffset)
	}
	s, _ = s.Update(tea.MouseMsg{X: col0X, Y: 22, Action: tea.MouseActionMotion})
	if s.SelectedIdx != s.GridCols() || s.ScrollOffset != 0 {
		t.Fatalf("after hover row 1 col 0: idx=%d scroll=%d, want (%d, 0)", s.SelectedIdx, s.ScrollOffset, s.GridCols())
	}
	for y := 34; y <= 37; y++ {
		s, _ = s.Update(tea.MouseMsg{X: col0X, Y: y, Action: tea.MouseActionMotion})
		if s.ScrollOffset != 0 {
			t.Fatalf("mouse motion at y=%d mutated ScrollOffset to %d, want 0", y, s.ScrollOffset)
		}
		if s.SelectedIdx >= 2*s.GridCols() {
			t.Fatalf("mouse motion into partial row y=%d leaked SelectedIdx=%d across viewport boundary", y, s.SelectedIdx)
		}
	}

	// Explicit WheelDown scrolls forward by one grid row, and subsequent hovers do not change ScrollOffset.
	s, _ = s.Update(tea.MouseMsg{X: col0X, Y: 22, Button: tea.MouseButtonWheelDown})
	if s.ScrollOffset != 1 {
		t.Fatalf("ScrollOffset after WheelDown = %d, want 1", s.ScrollOffset)
	}
	s, _ = s.Update(tea.MouseMsg{X: col1X, Y: 7, Action: tea.MouseActionMotion})
	if s.ScrollOffset != 1 || s.SelectedIdx != s.GridCols()+1 {
		t.Fatalf("hover after WheelDown = (idx=%d, scroll=%d), want (idx=%d, scroll=1)",
			s.SelectedIdx, s.ScrollOffset, s.GridCols()+1)
	}

	// Adjusting "Resolución máxima" (SettingIdxQuality) in Settings clears AudioOnly, switches DefaultMode to window,
	// and executes SetPlaybackProfile before Prefetch.
	spy.mu.Lock()
	spy.events = nil
	spy.mu.Unlock()
	s.ShowSettings = true
	s, cmd := s.AdjustSetting(SettingIdxQuality, 1) // 1080 -> 720
	_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	if s.AudioOnly || s.DefaultMode != "window" || s.Quality != 720 {
		t.Fatalf("expected AudioOnly=false DefaultMode=window Quality=720, got audio=%v mode=%q q=%d",
			s.AudioOnly, s.DefaultMode, s.Quality)
	}
	events := spy.snapshotEvents()
	wantSet := "SetPlaybackProfile:720:false"
	wantPrefetchPrefix := "Prefetch:"
	setIdx, prefIdx := -1, -1
	for i, ev := range events {
		if ev == wantSet && setIdx < 0 {
			setIdx = i
		}
		if strings.HasPrefix(ev, wantPrefetchPrefix) && prefIdx < 0 {
			prefIdx = i
		}
	}
	if setIdx < 0 || prefIdx <= setIdx {
		t.Fatalf("expected %s before %s*, events=%v", wantSet, wantPrefetchPrefix, events)
	}
}

func TestApp_NextPrevSeekBarOptimisticSeekAndLyricsWheel(t *testing.T) {
	videos := []model.Video{
		{ID: "t0", Title: "Song Zero", Channel: "Art0", Duration: "04:00"},
		{ID: "t1", Title: "Song One", Channel: "Art1", Duration: "04:00"},
		{ID: "t2", Title: "Song Two", Channel: "Art2", Duration: "04:00"},
		{ID: "t3", Title: "Song Three", Channel: "Art3", Duration: "04:00"},
	}
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{model.TabHome: videos},
	}
	eng := player.NewFakeEngine()
	s := NewState(Dependencies{
		Catalog: cat,
		Engine:  eng,
		Store:   store.NewFakeStore(),
	})
	defer s.Close()
	s, _ = s.Update(tea.WindowSizeMsg{Width: 120, Height: 38})
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	// Play t0, enqueue t3, then click [>|] (x=14, y=Height-2) to pop Queue and push t0 to PlayStack.
	s, cmd := s.PlaySelected("auto")
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	s.SetSelection(3)
	s, cmd = s.EnqueueSelected()
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if len(s.Queue) != 1 || s.Queue[0].ID != "t3" {
		t.Fatalf("Queue = %+v, want [t3]", s.Queue)
	}

	s.PlayerStatus = player.Status{IsRunning: true, Title: "Song Zero", TimePos: 60, Duration: 240}
	lay := s.PlayerBarLayout()
	s, cmd = s.Update(tea.MouseMsg{X: (lay.NextX0 + lay.NextX1) / 2, Y: s.Height - 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.CurrentPlaying.ID != "t3" || len(s.Queue) != 0 {
		t.Fatalf("expected Next button to pop queued t3, current=%q queueLen=%d", s.CurrentPlaying.ID, len(s.Queue))
	}
	if len(s.PlayStack) != 1 || s.PlayStack[0].ID != "t0" {
		t.Fatalf("expected PlayStack=[t0], got %+v", s.PlayStack)
	}

	// Next via 'n' advances to next visible track when queue is empty.
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.CurrentPlaying.ID != "t0" {
		t.Fatalf("expected wrap-around next from last t3 to t0, got %q", s.CurrentPlaying.ID)
	}

	// Prev button pops PlayStack back to t3 cleanly without re-pushing t0 on top.
	s, cmd = s.Update(tea.MouseMsg{X: (lay.PrevX0 + lay.PrevX1) / 2, Y: s.Height - 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if s.CurrentPlaying.ID != "t3" {
		t.Fatalf("expected Prev button to pop PlayStack back to t3, got %q", s.CurrentPlaying.ID)
	}

	// Relative buttons -10s and +10s update TimePos optimistically.
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Song Three", TimePos: 60, Duration: 240}
	s, cmd = s.Update(tea.MouseMsg{X: (lay.Back10X0 + lay.Back10X1) / 2, Y: s.Height - 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.PlayerStatus.TimePos != 50 {
		t.Fatalf("after -10s click expected TimePos=50, got %v", s.PlayerStatus.TimePos)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)

	s, cmd = s.Update(tea.MouseMsg{X: (lay.Fwd10X0 + lay.Fwd10X1) / 2, Y: s.Height - 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.PlayerStatus.TimePos != 60 {
		t.Fatalf("after [+10s] click expected TimePos=60, got %v", s.PlayerStatus.TimePos)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)

	// Clicking progress bar (y=Height-3, midpoint x=60 on width 120) seeks via SeekAbsolute.
	s, cmd = s.Update(tea.MouseMsg{X: 60, Y: s.Height - 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.PlayerStatus.TimePos <= 100 || s.PlayerStatus.TimePos >= 140 {
		t.Fatalf("expected midpoint progress click TimePos near 120s, got %v", s.PlayerStatus.TimePos)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	foundAbs := false
	for _, c := range eng.Calls() {
		if c.Method == "SeekAbsolute" && c.Delta > 100 && c.Delta < 140 {
			foundAbs = true
		}
	}
	if !foundAbs {
		t.Fatalf("expected Engine.SeekAbsolute call near 120s, calls=%+v", eng.Calls())
	}

	// Mouse wheel over right-hand lyrics side panel scrolls LyricsScroll without changing SelectedIdx.
	s.ShowLyrics = true
	selBefore := s.SelectedIdx
	lyricsX := s.Width - s.LyricsSideWidth() + 4
	s, _ = s.Update(tea.MouseMsg{X: lyricsX, Y: 10, Button: tea.MouseButtonWheelDown})
	if s.LyricsScroll != 2 || s.SelectedIdx != selBefore {
		t.Fatalf("wheel down over lyrics panel got scroll=%d idx=%d, want scroll=2 idx=%d", s.LyricsScroll, s.SelectedIdx, selBefore)
	}
	s, _ = s.Update(tea.MouseMsg{X: lyricsX, Y: 10, Button: tea.MouseButtonWheelUp})
	if s.LyricsScroll != 0 || s.SelectedIdx != selBefore {
		t.Fatalf("wheel up over lyrics panel got scroll=%d idx=%d, want scroll=0 idx=%d", s.LyricsScroll, s.SelectedIdx, selBefore)
	}
}

func TestPlayVideoResetsTimePosAndDuration(t *testing.T) {
	s, _, _, _ := newTestState()
	s.PlayerStatus = player.Status{
		IsRunning: true,
		Title:     "Old Song",
		TimePos:   25.0,
		Duration:  210.0,
	}

	var cmd tea.Cmd
	s, cmd = s.playVideo(model.Video{ID: "new01", Title: "New Song", Channel: "Chan"}, "auto")
	if s.PlayerStatus.Title != "New Song" || s.PlayerStatus.TimePos != 0 || s.PlayerStatus.Duration != 0 {
		t.Fatalf("expected reset Title/TimePos/Duration for new track, got %+v", s.PlayerStatus)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
}

type fakeMetaCatalog struct {
	*catalog.FakeCatalog
	calls [][]string
	reply map[string]catalog.VideoMeta
}

func (f *fakeMetaCatalog) EnrichMetadata(_ context.Context, ids []string) (map[string]catalog.VideoMeta, error) {
	cp := append([]string(nil), ids...)
	f.calls = append(f.calls, cp)
	out := make(map[string]catalog.VideoMeta, len(ids))
	for _, id := range ids {
		if m, ok := f.reply[id]; ok {
			out[id] = m
		}
	}
	return out, nil
}

func TestMetadataEnrichmentAndDeduplication(t *testing.T) {
	cat := &fakeMetaCatalog{
		FakeCatalog: &catalog.FakeCatalog{},
		reply: map[string]catalog.VideoMeta{
			"vidAAAAAAA1": {Views: "2.6M vistas", Published: "2026-11-17"},
			"vidBBBBBBB2": {Views: "90K vistas", Published: "2026-11-10"},
		},
	}
	s := NewState(Dependencies{Catalog: cat})
	defer s.Close()

	videos := []model.Video{
		{ID: "RDmix00000001", Title: "Mix"},
		{ID: "vidAAAAAAA1", Title: "Song A"},
		{ID: "vidBBBBBBB2", Title: "Song B", Views: "100 vistas"},
		{ID: "vidCCCCCCC3", Title: "Song C", Views: "5K vistas", Published: "2026-10-01", Duration: "04:00"},
	}

	var cmd tea.Cmd
	s, cmd = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
	if cmd == nil {
		t.Fatal("expected metadata enrichment cmd after FeedLoadedMsg")
	}
	msg := cmd()
	enriched, ok := msg.(MetadataEnrichedMsg)
	if !ok {
		t.Fatalf("expected MetadataEnrichedMsg, got %T", msg)
	}
	if len(cat.calls) != 1 || !slices.Equal(cat.calls[0], []string{"vidAAAAAAA1", "vidBBBBBBB2"}) {
		t.Fatalf("expected enrichment only for unpopulated 11-char single IDs, got calls=%v", cat.calls)
	}

	s.SearchResults = []model.Video{{ID: "vidAAAAAAA1", Title: "Song A"}}
	s.ChannelVideos = []model.Video{{ID: "vidAAAAAAA1", Title: "Song A"}}
	s.CurrentPlaying = model.Video{ID: "vidAAAAAAA1", Title: "Song A"}

	s, _ = s.Update(enriched)

	home := s.Feeds[model.TabHome]
	if home[1].Views != "2.6M vistas" || home[1].Published != "2026-11-17" {
		t.Fatalf("expected Song A Views & Published merged, got %+v", home[1])
	}
	if home[2].Views != "100 vistas" || home[2].Published != "2026-11-10" {
		t.Fatalf("expected Song B existing Views preserved and Published merged, got %+v", home[2])
	}
	if s.SearchResults[0].Views != "2.6M vistas" || s.ChannelVideos[0].Views != "2.6M vistas" || s.CurrentPlaying.Published != "2026-11-17" {
		t.Fatalf("expected Views/Published merged across search, channel, and CurrentPlaying: search=%+v chan=%+v cur=%+v", s.SearchResults[0], s.ChannelVideos[0], s.CurrentPlaying)
	}

	// Second trigger on the same items must deduplicate cleanly without re-fetching.
	if dupCmd := s.enrichVisibleMetadataCmd(s.Feeds[model.TabHome], 0); dupCmd != nil {
		t.Fatal("expected nil cmd on repeated enrichment request for already requested IDs")
	}
}

func TestMetadataEnrichmentFillsTabMusicDuration(t *testing.T) {
	cat := &fakeMetaCatalog{
		FakeCatalog: &catalog.FakeCatalog{},
		reply: map[string]catalog.VideoMeta{
			"musAAAAAAA1": {Duration: "03:34"},
			"musBBBBBBB2": {Duration: "1:01:05", Views: "12K vistas"},
		},
	}
	s := NewState(Dependencies{Catalog: cat})
	defer s.Close()

	musicVideos := []model.Video{
		{ID: "musAAAAAAA1", Title: "Track 1", Views: "400 vistas", Published: "2026-11-01"},
		{ID: "musBBBBBBB2", Title: "Track 2"},
		{ID: "musCCCCCCC3", Title: "Track 3", Views: "1K vistas", Published: "2026-11-02", Duration: "02:15"},
	}
	if got := musicVideos[0].Badge(); got != "--:--" {
		t.Fatalf("expected initial missing duration badge '--:--', got %q", got)
	}

	var cmd tea.Cmd
	s, cmd = s.Update(FeedLoadedMsg{Tab: model.TabMusic, Videos: musicVideos})
	if cmd == nil {
		t.Fatal("expected metadata enrichment cmd after TabMusic FeedLoadedMsg")
	}
	msg := cmd()
	enriched, ok := msg.(MetadataEnrichedMsg)
	if !ok {
		t.Fatalf("expected MetadataEnrichedMsg, got %T", msg)
	}
	if len(cat.calls) != 1 || !slices.Equal(cat.calls[0], []string{"musAAAAAAA1", "musBBBBBBB2"}) {
		t.Fatalf("expected enrichment for items missing Duration, got calls=%v", cat.calls)
	}

	s.CurrentPlaying = model.Video{ID: "musAAAAAAA1", Title: "Track 1"}
	s, _ = s.Update(enriched)

	music := s.Feeds[model.TabMusic]
	if music[0].Duration != "03:34" || music[0].Badge() != "03:34" {
		t.Fatalf("expected Track 1 Duration='03:34' (replacing '--:--'), got %+v (badge=%q)", music[0], music[0].Badge())
	}
	if music[1].Duration != "1:01:05" || music[1].Badge() != "1:01:05" || music[1].Views != "12K vistas" {
		t.Fatalf("expected Track 2 Duration='1:01:05' & Views='12K vistas', got %+v", music[1])
	}
	if music[2].Duration != "02:15" {
		t.Fatalf("expected Track 3 existing Duration preserved, got %+v", music[2])
	}
	if s.CurrentPlaying.Duration != "03:34" {
		t.Fatalf("expected CurrentPlaying.Duration='03:34', got %+v", s.CurrentPlaying)
	}
}

func TestMetadataEnrichmentFillsTabMusicIsLive(t *testing.T) {
	cat := &fakeMetaCatalog{
		FakeCatalog: &catalog.FakeCatalog{},
		reply: map[string]catalog.VideoMeta{
			"liveMus1111": {IsLive: true},
		},
	}
	s := NewState(Dependencies{Catalog: cat})
	defer s.Close()

	musicVideos := []model.Video{
		{ID: "liveMus1111", Title: "24/7 Lofi Station", Views: "1K vistas", Published: "2026-11-01"},
		{ID: "liveMus2222", Title: "Already Live", Views: "500 vistas", Published: "2026-11-01", IsLive: true},
	}
	if got := musicVideos[0].Badge(); got != "--:--" {
		t.Fatalf("expected initial missing duration badge '--:--', got %q", got)
	}

	var cmd tea.Cmd
	s, cmd = s.Update(FeedLoadedMsg{Tab: model.TabMusic, Videos: musicVideos})
	if cmd == nil {
		t.Fatal("expected metadata enrichment cmd after TabMusic FeedLoadedMsg")
	}
	msg := cmd()
	enriched, ok := msg.(MetadataEnrichedMsg)
	if !ok {
		t.Fatalf("expected MetadataEnrichedMsg, got %T", msg)
	}
	if len(cat.calls) != 1 || !slices.Equal(cat.calls[0], []string{"liveMus1111"}) {
		t.Fatalf("expected enrichment only for non-live item missing Duration, got calls=%v", cat.calls)
	}

	s.CurrentPlaying = model.Video{ID: "liveMus1111", Title: "24/7 Lofi Station"}
	s, _ = s.Update(enriched)

	music := s.Feeds[model.TabMusic]
	if !music[0].IsLive || music[0].Badge() != "🔴 EN VIVO" {
		t.Fatalf("expected TabMusic item to become IsLive with badge '🔴 EN VIVO', got %+v (badge=%q)", music[0], music[0].Badge())
	}
	if !s.CurrentPlaying.IsLive || s.CurrentPlaying.Badge() != "🔴 EN VIVO" {
		t.Fatalf("expected CurrentPlaying.IsLive=true, got %+v", s.CurrentPlaying)
	}
}

func TestPhase1LikedSeparateThumbReadyAndChannelIDSubscribe(t *testing.T) {
	s, _, _, st := newTestState()
	defer s.Close()

	videos := []model.Video{
		{ID: "vidOne11111", Title: "Liked Video", Channel: "Soda Stereo", ChannelID: "UC_MAancGcA0YeACrpSwokhQ"},
		{ID: "vidTwo22222", Title: "Saved Later", Channel: "Other"},
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	// 'w' saves to TabWatchLater only (not TabLiked).
	var cmd tea.Cmd
	s.SelectedIdx = 1
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.SavedIDs["vidTwo22222"] || s.LikedIDs["vidTwo22222"] {
		t.Fatalf("expected vidTwo22222 only in SavedIDs, got saved=%v liked=%v", s.SavedIDs, s.LikedIDs)
	}
	if len(s.Feeds[model.TabWatchLater]) != 1 || len(s.Feeds[model.TabLiked]) != 0 {
		t.Fatalf("expected TabWatchLater=[vidTwo22222] and empty TabLiked, got wl=%+v liked=%+v", s.Feeds[model.TabWatchLater], s.Feeds[model.TabLiked])
	}

	// 'W' likes to TabLiked only (not TabWatchLater).
	s.SelectedIdx = 0
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'W'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.LikedIDs["vidOne11111"] || s.SavedIDs["vidOne11111"] {
		t.Fatalf("expected vidOne11111 only in LikedIDs, got saved=%v liked=%v", s.SavedIDs, s.LikedIDs)
	}
	if len(s.Feeds[model.TabLiked]) != 1 || s.Feeds[model.TabLiked][0].ID != "vidOne11111" {
		t.Fatalf("expected TabLiked=[vidOne11111], got %+v", s.Feeds[model.TabLiked])
	}

	// 's' prefers ChannelID (UC...) when present.
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(st.Subs) != 1 || st.Subs[0] != "UC_MAancGcA0YeACrpSwokhQ" {
		t.Fatalf("expected ChannelID persisted in store.Subs, got %v", st.Subs)
	}

	// ThumbReadyMsg is handled cleanly as a no-op re-render signal.
	nextState, readyCmd := s.Update(ThumbReadyMsg{ID: "vidOne11111"})
	if nextState != s || readyCmd != nil {
		t.Fatalf("expected ThumbReadyMsg to return (s, nil), got (%v, %v)", nextState, readyCmd)
	}
}

type fakeSuggestProvider struct {
	mu      sync.Mutex
	queries []string
	items   []string
}

func (f *fakeSuggestProvider) Suggest(_ context.Context, query string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	return append([]string(nil), f.items...), nil
}

type fakeOfflineDownloader struct {
	local map[string]string
}

func (d *fakeOfflineDownloader) Enqueue(context.Context, model.Video, bool) error { return nil }
func (d *fakeOfflineDownloader) LocalFile(id string) string                       { return d.local[id] }

func TestPhase2_LiveQueueOverlay(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()

	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, Title: "Track Zero", Filename: "id0", Current: true},
		{Index: 1, Title: "Track One", Filename: "id1"},
		{Index: 2, Title: "Track Two", Filename: "id2"},
	})
	s.PlayerStatus = player.Status{IsRunning: true, Speed: 1.0}

	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if !s.ShowQueue {
		t.Fatal("expected 'u' to open queue overlay")
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.MPVPlaylist) != 3 {
		t.Fatalf("expected 3 playlist items loaded, got %d", len(s.MPVPlaylist))
	}

	// Move down and press Enter -> plays index 1 and closes overlay.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if s.QueueIdx != 1 {
		t.Fatalf("expected QueueIdx=1, got %d", s.QueueIdx)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.ShowQueue {
		t.Fatal("expected Enter on queue item to close overlay")
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	foundPlayIdx := false
	for _, c := range eng.Calls() {
		if c.Method == "PlayPlaylistIndex" && c.Seconds == 1 {
			foundPlayIdx = true
		}
	}
	if !foundPlayIdx {
		t.Fatalf("expected PlayPlaylistIndex(1) call, got %+v", eng.Calls())
	}

	// Re-open, remove current item ('x'), then clear ('c'), then close ('esc').
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	foundRemove := false
	for _, c := range eng.Calls() {
		if c.Method == "RemovePlaylistIndex" {
			foundRemove = true
		}
	}
	if !foundRemove {
		t.Fatalf("expected RemovePlaylistIndex call, got %+v", eng.Calls())
	}

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.MPVPlaylist) != 0 {
		t.Fatalf("expected empty playlist after clear, got %d", len(s.MPVPlaylist))
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.ShowQueue {
		t.Fatal("expected Esc to close queue overlay")
	}
}

func TestPhase2_SearchAutocompleteAndHistory(t *testing.T) {
	sh := store.NewSearchHistory(t.TempDir())
	if err := sh.Record("soda stereo"); err != nil {
		t.Fatal(err)
	}
	sp := &fakeSuggestProvider{items: []string{"pink floyd live", "pink floyd pulse"}}
	s := NewState(Dependencies{
		Catalog: &catalog.FakeCatalog{
			Results: map[string][]model.Video{
				"pink floyd live": {{ID: "pf1", Title: "Pink Floyd Live"}},
			},
		},
		Engine:          player.NewFakeEngine(),
		SuggestProvider: sp,
		SearchHistory:   sh,
	})
	defer s.Close()

	// '/' opens search with NO recent history dropdown (SearchSuggestions stays empty).
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch || len(s.SearchSuggestions) != 0 {
		t.Fatalf("expected FocusSearch with empty suggestions (no recent history dropdown), got focus=%v sug=%v", s.Focus, s.SearchSuggestions)
	}

	// Typing 'p', 'i' triggers debounced autocomplete SuggestTickMsg -> SuggestionsLoadedMsg.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		var nextCmd tea.Cmd
		s, nextCmd = s.Update(m)
		for _, m2 := range collectNonTickMsgs(nextCmd, 150*time.Millisecond) {
			s, _ = s.Update(m2)
		}
	}
	if len(s.SearchSuggestions) != 2 || s.SearchSuggestions[0] != "pink floyd live" {
		t.Fatalf("expected autocomplete suggestions loaded, got %v", s.SearchSuggestions)
	}

	// Down highlights item 0; Tab fills draft; Enter submits and records query.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDown})
	if s.SuggestIdx != 0 {
		t.Fatalf("expected SuggestIdx=0 after KeyDown, got %d", s.SuggestIdx)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyTab})
	if s.SearchDraft != "pink floyd live" {
		t.Fatalf("expected Tab to populate draft, got %q", s.SearchDraft)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.SearchQuery != "pink floyd live" || len(s.SearchSuggestions) != 0 {
		t.Fatalf("expected submitted search query and cleared suggestions, got query=%q sug=%v", s.SearchQuery, s.SearchSuggestions)
	}
	hist, err := sh.List()
	if err != nil || len(hist) == 0 || hist[0] != "pink floyd live" {
		t.Fatalf("expected 'pink floyd live' recorded at top of search history, got %v (err=%v)", hist, err)
	}
}

func TestPhase2_SpeedAndLoopControls(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()

	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'{'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.PlayerStatus.Speed != 0.75 {
		t.Fatalf("expected Speed=0.75 after '{', got %v", s.PlayerStatus.Speed)
	}

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'}'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'}'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.PlayerStatus.Speed != 1.25 {
		t.Fatalf("expected Speed=1.25 after twice '}', got %v", s.PlayerStatus.Speed)
	}

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'0'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.PlayerStatus.Speed != 1.0 {
		t.Fatalf("expected Speed=1.0 after '0', got %v", s.PlayerStatus.Speed)
	}

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.PlayerStatus.LoopFile {
		t.Fatal("expected LoopFile=true after 'R'")
	}
	if !eng.Status().LoopFile {
		t.Fatal("expected FakeEngine LoopFile=true after 'R'")
	}
}

func TestPhase2_SmartResumeLongVsShort(t *testing.T) {
	res := store.NewResumeStore(t.TempDir())
	eng1 := player.NewFakeEngine()
	longVid := model.Video{ID: "long0001", Title: "Podcast Largo", Channel: "Pod", Duration: "25:00"}
	shortVid := model.Video{ID: "short001", Title: "Clip Corto", Channel: "Clip", Duration: "05:00"}
	s1 := NewState(Dependencies{
		Catalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{model.TabHome: {longVid, shortVid}},
		},
		Engine:      eng1,
		ResumeStore: res,
	})
	s1, _ = s1.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: []model.Video{longVid, shortVid}})

	// Play long video, advance status to 420s/1500s, then switch to short video.
	s1, _ = s1.Update(tea.KeyMsg{Type: tea.KeyEnter})
	s1.PlayerStatus = player.Status{IsRunning: true, Title: longVid.Title, TimePos: 420, Duration: 1500, Speed: 1.0}
	s1.SetSelection(1)
	s1, _ = s1.Update(tea.KeyMsg{Type: tea.KeyEnter})

	// Simulate playing short video (300s) then Close() -> short video MUST also be saved.
	s1.PlayerStatus = player.Status{IsRunning: true, Title: shortVid.Title, TimePos: 150, Duration: 300, Speed: 1.0}
	s1.Close()

	if pos, ok := res.GetPosition("long0001"); !ok || pos != 420 {
		t.Fatalf("expected saved resume 420s for long0001, got ok=%v pos=%v", ok, pos)
	}
	if pos, ok := res.GetPosition("short001"); !ok || pos != 150 {
		t.Fatalf("expected saved resume 150s for short001, got ok=%v pos=%v", ok, pos)
	}

	// Fresh session opening long0001 should invoke PlayFrom at 420s with toast.
	eng2 := player.NewFakeEngine()
	s2 := NewState(Dependencies{
		Catalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{model.TabHome: {longVid}},
		},
		Engine:      eng2,
		ResumeStore: res,
		InitialLang: "es",
	})
	defer s2.Close()
	s2, _ = s2.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: []model.Video{longVid}})
	s2, cmd := s2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(s2.Toast, "Reanudando en 07:00") {
		t.Fatalf("expected resume toast 'Reanudando en 07:00', got %q", s2.Toast)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s2, _ = s2.Update(m)
	}
	calls := eng2.Calls()
	if len(calls) == 0 || calls[len(calls)-1].Method != "PlayFrom" || calls[len(calls)-1].Delta != 420 {
		t.Fatalf("expected PlayFrom(..., 420) call on resume, got %+v", calls)
	}
}

func TestPhase2_DownloadProgressAndOfflinePlayback(t *testing.T) {
	eng := player.NewFakeEngine()
	tmpDir := t.TempDir()
	localFile := filepath.Join(tmpDir, "vidDL01.mp4")
	if err := os.WriteFile(localFile, []byte("mp4data"), 0o644); err != nil {
		t.Fatal(err)
	}
	vid := model.Video{ID: "vidDL01", Title: "Offline Mix"}
	s := NewState(Dependencies{
		Catalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{model.TabHome: {vid}},
		},
		Engine:      eng,
		Downloader:  &fakeOfflineDownloader{local: map[string]string{"vidDL01": localFile}},
		InitialLang: "es",
	})
	defer s.Close()
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: []model.Video{vid}})

	s, _ = s.Update(DownloadProgressMsg{
		Item: download.Item{
			Video:    vid,
			Status:   download.StatusDownloading,
			Progress: 62,
			Speed:    "3.1MiB/s",
		},
	})
	if got := s.DownloadProgress["vidDL01"]; got.Progress != 62 || got.Speed != "3.1MiB/s" {
		t.Fatalf("expected tracked DownloadProgress, got %+v", got)
	}

	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(s.Toast, "Sin conexión") {
		t.Fatalf("expected offline playback toast, got %q", s.Toast)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	calls := eng.Calls()
	if len(calls) == 0 || calls[len(calls)-1].Video.LocalPath != localFile {
		t.Fatalf("expected FakeEngine Play with LocalPath=%q, got %+v", localFile, calls)
	}
}

func TestSearchFocusImmuneToMouseMotionAndSuggestionClick(t *testing.T) {
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{
			model.TabHome: {
				{ID: "h0", Title: "Home 0", Duration: "04:00"},
				{ID: "h1", Title: "Home 1", Duration: "05:00"},
			},
		},
		Results: map[string][]model.Video{
			"pink floyd live": {{ID: "pf1", Title: "Pink Floyd Live"}},
			"golang":          {{ID: "go1", Title: "Go 1"}, {ID: "go2", Title: "Go 2"}},
		},
	}
	s := NewState(Dependencies{
		Catalog: cat,
		Engine:  player.NewFakeEngine(),
		SuggestProvider: &fakeSuggestProvider{
			items: []string{"pink floyd live", "pink floyd pulse"},
		},
	})
	defer s.Close()
	s.Width, s.Height = 140, 42
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})

	// Open search with '/' and verify mouse motion over grid never steals FocusSearch or alters SelectedIdx.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	s.SearchSuggestions = []string{"pink floyd live", "pink floyd pulse"}
	col1X := s.mainOriginX() + s.gridCardWidth() + 4
	s, _ = s.Update(tea.MouseMsg{X: col1X, Y: 12, Action: tea.MouseActionMotion})
	if s.Focus != FocusSearch || s.SelectedIdx != 0 {
		t.Fatalf("expected FocusSearch and SelectedIdx=0 preserved after passive mouse motion, got focus=%v idx=%d", s.Focus, s.SelectedIdx)
	}

	// Hovering over suggestion row 1 (even near the right edge of the full-width panel) highlights it; left click submits it directly.
	sideW := s.sidebarWidth()
	s, _ = s.Update(tea.MouseMsg{X: s.Width - 3, Y: 5, Action: tea.MouseActionMotion})
	if s.SuggestIdx != 1 {
		t.Fatalf("expected SuggestIdx=1 on suggestion hover near right edge, got %d", s.SuggestIdx)
	}
	s, cmd := s.Update(tea.MouseMsg{
		X:      sideW + 4,
		Y:      4,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.Focus != FocusMain || s.SearchQuery != "pink floyd live" {
		t.Fatalf("expected click on suggestion 0 to submit 'pink floyd live', got focus=%v query=%q", s.Focus, s.SearchQuery)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.SearchResults) != 1 || s.SearchResults[0].ID != "pf1" {
		t.Fatalf("expected search result pf1, got %+v", s.SearchResults)
	}

	// Pressing 'r' while on ViewSearch re-runs the active search cleanly.
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if !s.SearchPending {
		t.Fatal("expected SearchPending=true after pressing 'r' in ViewSearch")
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.SearchPending || len(s.SearchResults) != 1 || s.SearchResults[0].ID != "pf1" {
		t.Fatalf("expected refreshed search results on 'r', got pending=%v res=%+v", s.SearchPending, s.SearchResults)
	}
}

func TestSearchCursorEditingAndMousePositioning(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 120, 38

	// '/' from Home starts empty with cursor at 0 even if SearchQuery was set.
	s.SearchQuery = "previous"
	s.View = ViewHome
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch || s.SearchDraft != "" || s.SearchCursorPos() != 0 {
		t.Fatalf("home '/' = (focus=%v, draft=%q, cur=%d), want (FocusSearch, \"\", 0)", s.Focus, s.SearchDraft, s.SearchCursorPos())
	}

	// Type UTF-8 accented text, move cursor left/right/home/end/ctrl+a/ctrl+e/ctrl+b/ctrl+f and insert in middle.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("café")})
	if s.SearchDraft != "café" || s.SearchCursorPos() != 4 {
		t.Fatalf("after typing café: draft=%q cur=%d", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyLeft})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	if s.SearchCursorPos() != 2 {
		t.Fatalf("expected cursor=2 after left+ctrl+b, got %d", s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ZZ")})
	if s.SearchDraft != "caZZfé" || s.SearchCursorPos() != 4 {
		t.Fatalf("insert in middle = (%q, %d), want (\"caZZfé\", 4)", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	if s.SearchCursorPos() != 6 {
		t.Fatalf("expected cursor=6 after right+ctrl+f, got %d", s.SearchCursorPos())
	}

	// Home / Ctrl+A -> 0; Delete forward deletes 'c' leaving cursor at 0.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if s.SearchCursorPos() != 0 {
		t.Fatalf("expected cursor=0 after ctrl+a, got %d", s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyDelete})
	if s.SearchDraft != "aZZfé" || s.SearchCursorPos() != 0 {
		t.Fatalf("forward delete at 0 = (%q, %d), want (\"aZZfé\", 0)", s.SearchDraft, s.SearchCursorPos())
	}
	// Backspace at 0 is a no-op; Ctrl+D at end deletes previous rune; Ctrl+E moves to end.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if s.SearchDraft != "aZZfé" || s.SearchCursorPos() != 0 {
		t.Fatalf("backspace at 0 altered draft: (%q, %d)", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnd})
	if s.SearchCursorPos() != 5 {
		t.Fatalf("expected cursor=5 after End, got %d", s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if s.SearchDraft != "aZZf" || s.SearchCursorPos() != 4 {
		t.Fatalf("ctrl+d at end = (%q, %d), want (\"aZZf\", 4)", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyHome})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if s.SearchDraft != "aZf" || s.SearchCursorPos() != 1 {
		t.Fatalf("ctrl+d at middle = (%q, %d), want (\"aZf\", 1)", s.SearchDraft, s.SearchCursorPos())
	}

	// Ctrl+W deletes word before cursor while preserving suffix; Ctrl+K deletes cur..end; Ctrl+U deletes 0..cur.
	s.SearchDraft = "soda stereo live"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	for i := 0; i < 4; i++ { // move before "live"
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyLeft})
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if s.SearchDraft != "soda live" || s.SearchCursorPos() != 5 {
		t.Fatalf("ctrl+w in middle = (%q, %d), want (\"soda live\", 5)", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if s.SearchDraft != "soda " || s.SearchCursorPos() != 5 {
		t.Fatalf("ctrl+k = (%q, %d), want (\"soda \", 5)", s.SearchDraft, s.SearchCursorPos())
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2025")})
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	for i := 0; i < 5; i++ {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRight})
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if s.SearchDraft != "2025" || s.SearchCursorPos() != 0 {
		t.Fatalf("ctrl+u in middle = (%q, %d), want (\"2025\", 0)", s.SearchDraft, s.SearchCursorPos())
	}

	// Mouse click inside focused search bar positions cursor at clicked rune offset.
	_, _, barStart := s.headerSearchBounds()
	s, _ = s.Update(tea.MouseMsg{X: barStart + 1 + 2, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.SearchCursorPos() != 2 {
		t.Fatalf("mouse click at relX=2 gave cursor=%d, want 2", s.SearchCursorPos())
	}
	s, _ = s.Update(tea.MouseMsg{X: barStart, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.SearchCursorPos() != 0 {
		t.Fatalf("mouse click at left edge gave cursor=%d, want 0", s.SearchCursorPos())
	}
	s, _ = s.Update(tea.MouseMsg{X: barStart + 20, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.SearchCursorPos() != 4 {
		t.Fatalf("mouse click past end gave cursor=%d, want 4", s.SearchCursorPos())
	}

	// Pressing '/' while on ViewSearch prefills SearchQuery for editing.
	s.View = ViewSearch
	s.Focus = FocusMain
	s.SearchQuery = "pink floyd"
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if s.Focus != FocusSearch || s.SearchDraft != "pink floyd" || s.SearchCursorPos() != 10 {
		t.Fatalf("ViewSearch '/' = (focus=%v, draft=%q, cur=%d), want (FocusSearch, \"pink floyd\", 10)",
			s.Focus, s.SearchDraft, s.SearchCursorPos())
	}
}

func TestSearchClearsSuggestionsOnDraftChangeAndEmptyError(t *testing.T) {
	sh := store.NewSearchHistory(t.TempDir())
	if err := sh.Record("old search"); err != nil {
		t.Fatal(err)
	}
	sp := &fakeSuggestProvider{items: []string{"pink floyd live", "pink floyd pulse"}}
	s := NewState(Dependencies{
		Catalog:         &catalog.FakeCatalog{},
		Engine:          player.NewFakeEngine(),
		SuggestProvider: sp,
		SearchHistory:   sh,
	})
	defer s.Close()

	// Opening '/' never populates recent history dropdown.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if len(s.SearchSuggestions) != 0 {
		t.Fatalf("expected 0 suggestions on open, got %v", s.SearchSuggestions)
	}

	// Simulate loaded suggestions, then edit draft -> suggestions & SuggestIdx clear immediately.
	s.SearchDraft = "pink"
	s.suggestSeq = 1
	s, _ = s.Update(SuggestionsLoadedMsg{Seq: 1, Query: "pink", Items: []string{"pink floyd live"}})
	s.SuggestIdx = 0
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if len(s.SearchSuggestions) != 0 || s.SuggestIdx != -1 {
		t.Fatalf("expected stale suggestions cleared immediately on draft edit, got sug=%v idx=%d",
			s.SearchSuggestions, s.SuggestIdx)
	}

	// SuggestionsLoadedMsg with Err != nil or empty Items clears suggestions cleanly.
	s.SearchSuggestions = []string{"stale"}
	s.SuggestIdx = 0
	s, _ = s.Update(SuggestionsLoadedMsg{Seq: s.suggestSeq, Query: s.SearchDraft, Err: errors.New("boom")})
	if len(s.SearchSuggestions) != 0 || s.SuggestIdx != -1 {
		t.Fatalf("expected error SuggestionsLoadedMsg to clear suggestions, got %v idx=%d", s.SearchSuggestions, s.SuggestIdx)
	}
	s.SearchSuggestions = []string{"stale"}
	s.SuggestIdx = 0
	s, _ = s.Update(SuggestionsLoadedMsg{Seq: s.suggestSeq, Query: s.SearchDraft, Items: nil})
	if len(s.SearchSuggestions) != 0 || s.SuggestIdx != -1 {
		t.Fatalf("expected empty SuggestionsLoadedMsg to clear suggestions, got %v idx=%d", s.SearchSuggestions, s.SuggestIdx)
	}
}

func TestEscapeGuardAndUpdateIntegration(t *testing.T) {
	t.Run("drops SGR and CSI fragments while preserving embedded and normal text", func(t *testing.T) {
		s, _, eng, _ := newTestState()
		defer s.Close()
		s.Focus = FocusSearch

		leaked := [][]tea.KeyMsg{
			{{Type: tea.KeyRunes, Runes: []rune("[<35;117;7M")}},
			{{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true}, {Type: tea.KeyRunes, Runes: []rune("<35;117;7M")}},
			{{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true}, {Type: tea.KeyRunes, Runes: []rune("<35;11")}, {Type: tea.KeyRunes, Runes: []rune("7;7M")}},
			{{Type: tea.KeyRunes, Runes: []rune("<35;117;7m")}},
			{{Type: tea.KeyRunes, Runes: []rune("[<0;42;10M")}},
			{{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true}, {Type: tea.KeyRunes, Runes: []rune("I")}},
			{{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true}, {Type: tea.KeyRunes, Runes: []rune("O")}},
			{{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true}, {Type: tea.KeyRunes, Runes: []rune("?62;1c")}},
		}
		for i, seq := range leaked {
			for _, km := range seq {
				s, _ = s.Update(km)
			}
			if s.SearchDraft != "" {
				t.Fatalf("leaked sequence #%d contaminated SearchDraft with %q", i, s.SearchDraft)
			}
		}

		// Embedded SGR packet stripped while keeping "el"
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("el[<35;117;7M")})
		if s.SearchDraft != "el" {
			t.Fatalf("expected \"el\" after stripping embedded SGR, got %q", s.SearchDraft)
		}

		// Zero false positives on legitimate user strings
		for _, okStr := range []string{"[official] 2025", "100%", "a < b", "<3"} {
			s.setSearchDraft("", 0)
			s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(okStr)})
			if s.SearchDraft != okStr {
				t.Fatalf("false positive on %q: got %q", okStr, s.SearchDraft)
			}
		}

		// FocusMain protection: leaked SGR/CSI events must not toggle help/pause/seek/quit.
		s.Focus = FocusMain
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'['}, Alt: true})
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?62;1c")})
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("[<35;117;7M")})
		if s.ShowHelp || len(eng.Calls()) != 0 {
			t.Fatalf("FocusMain reacted to leaked escape: ShowHelp=%v calls=%v", s.ShowHelp, eng.Calls())
		}
	})
}

type spyAudioDownloader struct {
	mu    sync.Mutex
	calls []bool
}

func (d *spyAudioDownloader) Enqueue(_ context.Context, _ model.Video, audioOnly bool) error {
	d.mu.Lock()
	d.calls = append(d.calls, audioOnly)
	d.mu.Unlock()
	return nil
}

type spySettingsEngine struct {
	*player.FakeEngine
	mu          sync.Mutex
	volumes     []int
	launchModes []string
}

func (e *spySettingsEngine) SetVolume(_ context.Context, vol int) error {
	e.mu.Lock()
	e.volumes = append(e.volumes, vol)
	e.mu.Unlock()
	return nil
}

func (e *spySettingsEngine) SetLaunchMode(_ context.Context, mode string) error {
	e.mu.Lock()
	e.launchModes = append(e.launchModes, mode)
	e.mu.Unlock()
	return nil
}

func TestLiveFiltersDownloadAudioCrossNavAndAll16Settings(t *testing.T) {
	t.Run("HideShorts and Interleave apply live on Home Music Subscriptions", func(t *testing.T) {
		f := false
		tr := true
		s := NewState(Dependencies{
			InitialHideShorts: &tr,
			InitialInterleave: &f,
		})
		defer s.Close()

		videos := []model.Video{
			{ID: "shortDur", Title: "Quick clip", Channel: "ChanA", Duration: "0:45"},
			{ID: "short60", Title: "Exact minute", Channel: "ChanA", Duration: "01:00"},
			{ID: "shortTag", Title: "Cool #Shorts clip", Channel: "ChanB", Duration: "02:00"},
			{ID: "liveShort", Title: "Live #shorts", Channel: "ChanA", IsLive: true, Duration: "0:30"},
			{ID: "RDmix1", Title: "Mix #short", Channel: "ChanA", Duration: "0:40"},
			{ID: "keep61", Title: "Not a short", Channel: "ChanA", Duration: "01:01"},
			{ID: "keepEmpty", Title: "Unknown dur #shortlist", Channel: "ChanA", Duration: ""},
			{ID: "keepDash", Title: "Dash dur", Channel: "ChanB", Duration: "--:--"},
		}
		s.Feeds[model.TabHome] = videos
		vis := s.VisibleItems()
		wantIDs := []string{"liveShort", "RDmix1", "keep61", "keepEmpty", "keepDash"}
		gotIDs := make([]string, len(vis))
		for i, v := range vis {
			gotIDs[i] = v.ID
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("HideShorts visible IDs = %v, want %v", gotIDs, wantIDs)
		}

		// Enable Interleave live: round-robin by channel mixes ChanA and ChanB.
		s.SelectedIdx = 4
		s, _ = s.AdjustSetting(SettingIdxInterleave, 1)
		vis = s.VisibleItems()
		// ChanA: liveShort, RDmix1, keep61, keepEmpty; ChanB: keepDash -> round 0: liveShort, keepDash, then RDmix1, keep61, keepEmpty
		wantMixed := []string{"liveShort", "keepDash", "RDmix1", "keep61", "keepEmpty"}
		gotMixed := make([]string, len(vis))
		for i, v := range vis {
			gotMixed[i] = v.ID
		}
		if !slices.Equal(gotMixed, wantMixed) {
			t.Fatalf("Interleave visible IDs = %v, want %v", gotMixed, wantMixed)
		}

		// Disabling HideShorts internally brings back short videos immediately.
		s.HideShorts = false
		if len(s.VisibleItems()) != len(videos) {
			t.Fatalf("expected all %d videos after HideShorts=false, got %d", len(videos), len(s.VisibleItems()))
		}
	})

	t.Run("DownloadAudio on d, ? <-> S cross-nav, and all 16 live settings + scroll", func(t *testing.T) {
		dl := &spyAudioDownloader{}
		eng := &spySettingsEngine{FakeEngine: player.NewFakeEngine()}
		var cfgMu sync.Mutex
		cfgWrites := make(map[string]string)
		s := NewState(Dependencies{
			Catalog:    &catalog.FakeCatalog{},
			Engine:     eng,
			Downloader: dl,
			OnConfigChange: func(key, val string) error {
				cfgMu.Lock()
				cfgWrites[key] = val
				cfgMu.Unlock()
				return nil
			},
		})
		defer s.Close()
		s.Width, s.Height = 100, 20 // compact terminal so Settings modal scrolls
		s.Feeds[model.TabHome] = []model.Video{
			{ID: "v1", Title: "Song One", Channel: "Ch1", Duration: "04:00"},
		}

		// 'd' respects DownloadAudio
		s, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
		_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
		s, cmd = s.AdjustSetting(SettingIdxDownloadAudio, 1)
		_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
		s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
		_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
		dl.mu.Lock()
		dlCalls := append([]bool(nil), dl.calls...)
		dl.mu.Unlock()
		if !slices.Equal(dlCalls, []bool{false, true}) {
			t.Fatalf("downloader audioOnly calls = %v, want [false true]", dlCalls)
		}

		// ? <-> S overlay cross-navigation
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
		if !s.ShowHelp || s.ShowSettings {
			t.Fatalf("expected ShowHelp=true, got help=%v settings=%v", s.ShowHelp, s.ShowSettings)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
		if s.ShowHelp || !s.ShowSettings {
			t.Fatalf("expected '?' -> 'S' cross-nav to Settings, got help=%v settings=%v", s.ShowHelp, s.ShowSettings)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
		if !s.ShowHelp || s.ShowSettings {
			t.Fatalf("expected 'S' -> '?' cross-nav to Help, got help=%v settings=%v", s.ShowHelp, s.ShowSettings)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})

		// Adjust all 18 settings and verify state & persistence
		if rows := s.SettingsRows(); len(rows) != SettingsRowCount || SettingsRowCount != 18 {
			t.Fatalf("SettingsRows len = %d, SettingsRowCount = %d, want 18", len(rows), SettingsRowCount)
		}
		for idx := 0; idx < SettingsRowCount; idx++ {
			s, cmd = s.AdjustSetting(idx, 1)
			_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
		}
		if s.ThumbQuality != "hq" || s.PreviewMode != "kitty" || s.DefaultMode != "audio" ||
			s.AudioVolume != 80 || s.PlayerStatus.Speed != 1.25 || s.FeedSize != 150 ||
			s.SearchSize != 60 || s.CacheTTL != 1800 || s.CookiesMode != "off" {
			t.Fatalf("unexpected settings values after stepping all 16: thumbQ=%q preview=%q mode=%q vol=%d speed=%v feed=%d search=%d ttl=%d cookies=%q",
				s.ThumbQuality, s.PreviewMode, s.DefaultMode, s.AudioVolume, s.PlayerStatus.Speed,
				s.FeedSize, s.SearchSize, s.CacheTTL, s.CookiesMode)
		}

		eng.mu.Lock()
		vols := append([]int(nil), eng.volumes...)
		modes := append([]string(nil), eng.launchModes...)
		eng.mu.Unlock()
		if !slices.Equal(vols, []int{80}) || !slices.Equal(modes, []string{"audio"}) {
			t.Fatalf("expected volumeSetter=[80] and launchModeSetter=[audio], got vols=%v modes=%v", vols, modes)
		}

		cfgMu.Lock()
		gotKeys := map[string]string{
			"YT_PREVIEW":        cfgWrites["YT_PREVIEW"],
			"YT_THUMB_QUALITY":  cfgWrites["YT_THUMB_QUALITY"],
			"YT_DEFAULT_MODE":   cfgWrites["YT_DEFAULT_MODE"],
			"YT_AUDIO_VOLUME":   cfgWrites["YT_AUDIO_VOLUME"],
			"YT_SPEED":          cfgWrites["YT_SPEED"],
			"YT_AUTOPLAY":       cfgWrites["YT_AUTOPLAY"],
			"YT_AUDIO_PROFILE":  cfgWrites["YT_AUDIO_PROFILE"],
			"YT_INTERLEAVE":     cfgWrites["YT_INTERLEAVE"],
			"YT_FEED_SIZE":      cfgWrites["YT_FEED_SIZE"],
			"YT_SEARCH_SIZE":    cfgWrites["YT_SEARCH_SIZE"],
			"YT_CACHE_TTL":      cfgWrites["YT_CACHE_TTL"],
			"YT_DOWNLOAD_AUDIO": cfgWrites["YT_DOWNLOAD_AUDIO"],
			"YT_COOKIES":        cfgWrites["YT_COOKIES"],
		}
		cfgMu.Unlock()
		wantKeys := map[string]string{
			"YT_PREVIEW":        "kitty",
			"YT_THUMB_QUALITY":  "hq",
			"YT_DEFAULT_MODE":   "audio",
			"YT_AUDIO_VOLUME":   "80",
			"YT_SPEED":          "1.25",
			"YT_AUTOPLAY":       "0",
			"YT_AUDIO_PROFILE":  "direct",
			"YT_INTERLEAVE":     "0",
			"YT_FEED_SIZE":      "150",
			"YT_SEARCH_SIZE":    "60",
			"YT_CACHE_TTL":      "1800",
			"YT_DOWNLOAD_AUDIO": "0",
			"YT_COOKIES":        "off",
		}
		for k, want := range wantKeys {
			if gotKeys[k] != want {
				t.Fatalf("config %s = %q, want %q", k, gotKeys[k], want)
			}
		}

		// Scroll down with 'j' to last row (Cookies = 16) in compact Height=20, verify screen Y & mouse click hit.
		s.SettingsIdx = 0
		for i := 0; i < SettingIdxCookies; i++ {
			s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
		}
		if s.SettingsIdx != SettingIdxCookies {
			t.Fatalf("expected SettingsIdx=%d after %d 'j' presses, got %d", SettingIdxCookies, SettingIdxCookies, s.SettingsIdx)
		}
		leftX, _, _, _, _, _, _ := s.SettingsModalWindow()
		rowY, vis := s.SettingsRowScreenY(SettingIdxCookies)
		if !vis {
			t.Fatal("expected SettingIdxCookies to be visible in scrolled window")
		}
		s, cmd = s.Update(tea.MouseMsg{X: leftX + 6, Y: rowY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
		if s.CookiesMode != "auto" {
			t.Fatalf("expected mouse click on scrolled Cookies row to toggle back to auto, got %q", s.CookiesMode)
		}
	})
}

type refreshSpyCatalog struct {
	*catalog.FakeCatalog
	mu           sync.Mutex
	refreshCalls []model.Tab
}

func (c *refreshSpyCatalog) RefreshFeed(ctx context.Context, tab model.Tab) ([]model.Video, error) {
	c.mu.Lock()
	c.refreshCalls = append(c.refreshCalls, tab)
	c.mu.Unlock()
	return c.Feed(ctx, tab)
}

func (c *refreshSpyCatalog) RefreshCalls() []model.Tab {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.Tab(nil), c.refreshCalls...)
}

func TestCookiesReadyMsgReloadsFeeds(t *testing.T) {
	newCat := func() *refreshSpyCatalog {
		return &refreshSpyCatalog{
			FakeCatalog: &catalog.FakeCatalog{
				Feeds: map[model.Tab][]model.Video{
					model.TabHome:          {{ID: "home1", Title: "Home Fresh", Channel: "Ch1"}},
					model.TabMusic:         {{ID: "music1", Title: "Music Fresh", Channel: "Artist1"}},
					model.TabSubscriptions: {{ID: "sub1", Title: "Sub Fresh", Channel: "Ch2"}},
					model.TabDownloads:     {{ID: "dl1", Title: "Local Download", Channel: "Ch3"}},
				},
			},
		}
	}

	t.Run("reloads active TabHome, TabMusic, and TabSubscriptions on ReloadFeed=true", func(t *testing.T) {
		for _, activeTab := range []model.Tab{model.TabHome, model.TabMusic, model.TabSubscriptions} {
			cat := newCat()
			s := NewState(Dependencies{
				Catalog:        cat,
				Engine:         player.NewFakeEngine(),
				Store:          store.NewFakeStore(),
				InitialCookies: "auto",
			})
			defer s.Close()
			s.View = ViewHome
			s.ActiveTab = activeTab
			s.Feeds[model.TabHome] = []model.Video{{ID: "staleHome", Title: "Stale Home"}}
			s.Feeds[model.TabMusic] = []model.Video{{ID: "staleMusic", Title: "Stale Music"}}
			s.Feeds[model.TabSubscriptions] = []model.Video{{ID: "staleSub", Title: "Stale Sub"}}
			s.Feeds[model.TabDownloads] = []model.Video{{ID: "dl1", Title: "Local Download"}}

			s, cmd := s.Update(CookiesReadyMsg{JarPath: "/tmp/cookies.txt", ReloadFeed: true})
			if !s.Syncing {
				t.Fatalf("tab=%v: expected Syncing=true after CookiesReadyMsg", activeTab)
			}
			if _, ok := s.Feeds[model.TabHome]; ok {
				t.Fatalf("tab=%v: expected TabHome cache to be invalidated", activeTab)
			}
			if _, ok := s.Feeds[model.TabMusic]; ok {
				t.Fatalf("tab=%v: expected TabMusic cache to be invalidated", activeTab)
			}
			if _, ok := s.Feeds[model.TabSubscriptions]; ok {
				t.Fatalf("tab=%v: expected TabSubscriptions cache to be invalidated", activeTab)
			}
			if _, ok := s.Feeds[model.TabDownloads]; !ok {
				t.Fatalf("tab=%v: expected TabDownloads cache to remain untouched", activeTab)
			}
			if s.Toast != s.Catalog().App.ToastSessionFeed {
				t.Fatalf("tab=%v: unexpected toast %q", activeTab, s.Toast)
			}

			msgs := collectNonTickMsgs(cmd, 150*time.Millisecond)
			if calls := cat.RefreshCalls(); !slices.Equal(calls, []model.Tab{activeTab}) {
				t.Fatalf("tab=%v: RefreshFeed calls = %v, want [%v]", activeTab, calls, activeTab)
			}
			var gotFeedLoaded bool
			for _, m := range msgs {
				if fl, ok := m.(FeedLoadedMsg); ok && fl.Tab == activeTab && fl.Err == nil {
					gotFeedLoaded = true
				}
			}
			if !gotFeedLoaded {
				t.Fatalf("tab=%v: expected FeedLoadedMsg for active tab, got %#v", activeTab, msgs)
			}
		}
	})

	t.Run("ignores ReloadFeed=false, empty JarPath, or CookiesMode=off", func(t *testing.T) {
		cases := []struct {
			name        string
			cookiesMode string
			msg         CookiesReadyMsg
		}{
			{
				name:        "ReloadFeed=false",
				cookiesMode: "auto",
				msg:         CookiesReadyMsg{JarPath: "/tmp/cookies.txt", ReloadFeed: false},
			},
			{
				name:        "empty JarPath",
				cookiesMode: "auto",
				msg:         CookiesReadyMsg{JarPath: "   ", ReloadFeed: true},
			},
			{
				name:        "CookiesMode=off",
				cookiesMode: "off",
				msg:         CookiesReadyMsg{JarPath: "/tmp/cookies.txt", ReloadFeed: true},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cat := newCat()
				s := NewState(Dependencies{
					Catalog:        cat,
					Engine:         player.NewFakeEngine(),
					Store:          store.NewFakeStore(),
					InitialCookies: tc.cookiesMode,
				})
				defer s.Close()
				s.View = ViewHome
				s.ActiveTab = model.TabHome
				s.Feeds[model.TabHome] = []model.Video{{ID: "keepHome"}}
				s.Feeds[model.TabMusic] = []model.Video{{ID: "keepMusic"}}
				s.Feeds[model.TabSubscriptions] = []model.Video{{ID: "keepSub"}}

				s, cmd := s.Update(tc.msg)
				if s.Syncing {
					t.Fatal("expected Syncing=false")
				}
				if cmd != nil {
					t.Fatalf("expected nil cmd, got non-nil")
				}
				if _, ok := s.Feeds[model.TabHome]; !ok {
					t.Fatal("expected TabHome feed to remain cached")
				}
				if _, ok := s.Feeds[model.TabMusic]; !ok {
					t.Fatal("expected TabMusic feed to remain cached")
				}
				if _, ok := s.Feeds[model.TabSubscriptions]; !ok {
					t.Fatal("expected TabSubscriptions feed to remain cached")
				}
				if calls := cat.RefreshCalls(); len(calls) != 0 {
					t.Fatalf("expected no RefreshFeed calls, got %v", calls)
				}
			})
		}
	})

	t.Run("invalidates home/subs without disrupting TabDownloads or ViewSearch", func(t *testing.T) {
		for _, setup := range []struct {
			name string
			view ViewMode
			tab  model.Tab
		}{
			{name: "TabDownloads", view: ViewHome, tab: model.TabDownloads},
			{name: "ViewSearch", view: ViewSearch, tab: model.TabHome},
		} {
			t.Run(setup.name, func(t *testing.T) {
				cat := newCat()
				s := NewState(Dependencies{
					Catalog:        cat,
					Engine:         player.NewFakeEngine(),
					Store:          store.NewFakeStore(),
					InitialCookies: "auto",
				})
				defer s.Close()
				s.View = setup.view
				s.ActiveTab = setup.tab
				s.Feeds[model.TabHome] = []model.Video{{ID: "staleHome"}}
				s.Feeds[model.TabMusic] = []model.Video{{ID: "staleMusic"}}
				s.Feeds[model.TabSubscriptions] = []model.Video{{ID: "staleSub"}}
				s.Feeds[model.TabDownloads] = []model.Video{{ID: "dl1"}}

				s, cmd := s.Update(CookiesReadyMsg{JarPath: "/tmp/cookies.txt", ReloadFeed: true})
				if s.Syncing {
					t.Fatal("expected Syncing=false when not viewing Home/Music/Subscriptions")
				}
				if _, ok := s.Feeds[model.TabHome]; ok {
					t.Fatal("expected TabHome cache to be invalidated")
				}
				if _, ok := s.Feeds[model.TabMusic]; ok {
					t.Fatal("expected TabMusic cache to be invalidated")
				}
				if _, ok := s.Feeds[model.TabSubscriptions]; ok {
					t.Fatal("expected TabSubscriptions cache to be invalidated")
				}
				if _, ok := s.Feeds[model.TabDownloads]; !ok {
					t.Fatal("expected TabDownloads cache to stay intact")
				}
				if s.Toast != s.Catalog().App.ToastSessionFound {
					t.Fatalf("unexpected toast: %q", s.Toast)
				}
				_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
				if calls := cat.RefreshCalls(); len(calls) != 0 {
					t.Fatalf("expected no RefreshFeed calls, got %v", calls)
				}
			})
		}
	})
}

func TestLyricsSyncOffsetAndSourceToggle(t *testing.T) {
	lrcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"trackName":    "Radio Track",
				"artistName":   "Band",
				"duration":     210,
				"syncedLyrics": "[00:05.00] LRCLib line",
			},
		})
	}))
	defer lrcSrv.Close()

	var ytSrv *httptest.Server
	ytSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/player" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"videoDetails": map[string]any{"title": "Radio Track", "author": "Band"},
				"captions": map[string]any{
					"playerCaptionsTracklistRenderer": map[string]any{
						"captionTracks": []map[string]any{
							{"baseUrl": ytSrv.URL + "/tt", "languageCode": "es", "kind": ""},
						},
					},
				},
			})
			return
		}
		_, _ = w.Write([]byte(`{"events":[{"tStartMs":1000,"segs":[{"utf8":"YT caption line"}]}]}`))
	}))
	defer ytSrv.Close()

	cacheDir := t.TempDir()
	lrc := lyrics.NewClient()
	lrc.BaseURL = lrcSrv.URL
	lrc.EnableYouTubeCaptions(cacheDir)
	lrc.YouTubeEndpointURL = ytSrv.URL + "/player"

	videoID := "shortvid123"
	vid := model.Video{ID: videoID, Title: "Radio Track", Channel: "Band", Duration: "03:32"}
	s := NewState(Dependencies{
		Catalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{model.TabHome: {vid}},
		},
		Engine:       player.NewFakeEngine(),
		LyricsClient: lrc,
	})
	defer s.Close()
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: []model.Video{vid}})

	// 1. z/Z/Y/y must do nothing when ShowLyrics == false.
	for _, r := range []rune{'z', 'Z', 'Y', 'y'} {
		var cmd tea.Cmd
		s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd != nil || s.LyricsOffset != 0 || s.LyricsPreferSource != "" {
			t.Fatalf("key %q with ShowLyrics=false changed state: cmd=%v offset=%v prefer=%q", string(r), cmd != nil, s.LyricsOffset, s.LyricsPreferSource)
		}
	}

	// 2. Open lyrics via 'L' -> auto selects LRCLib (duration 212s within 6s of 210s).
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Radio Track", Duration: 212, TimePos: 10}
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'L'}})
	for _, msg := range collectNonTickMsgs(cmd, 250*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if !s.ShowLyrics || s.Lyrics.Source != lyrics.SourceLRCLib {
		t.Fatalf("expected ShowLyrics=true with LRCLib source, got show=%v source=%q err=%q", s.ShowLyrics, s.Lyrics.Source, s.LyricsErr)
	}

	// 3. Z (+0.5s), Z (+1.0s), z (-0.5s -> +0.5s), verify persistence on fresh client, then Y resets to 0.
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
	if s.LyricsOffset != 0.5 || !strings.Contains(s.Toast, "+0.5s") {
		t.Fatalf("after first Z: offset=%v toast=%q", s.LyricsOffset, s.Toast)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
	if s.LyricsOffset != 1.0 || !strings.Contains(s.Toast, "+1.0s") {
		t.Fatalf("after second Z: offset=%v toast=%q", s.LyricsOffset, s.Toast)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	if s.LyricsOffset != 0.5 || !strings.Contains(s.Toast, "+0.5s") {
		t.Fatalf("after z: offset=%v toast=%q", s.LyricsOffset, s.Toast)
	}

	fresh := lyrics.NewClient()
	fresh.EnableYouTubeCaptions(cacheDir)
	if got := fresh.GetOffset(videoID); got != 0.5 {
		t.Fatalf("persisted GetOffset(%q) = %v, want 0.5", videoID, got)
	}

	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Y'}})
	if s.LyricsOffset != 0 || !strings.Contains(s.Toast, "0.0s") {
		t.Fatalf("after Y reset: offset=%v toast=%q", s.LyricsOffset, s.Toast)
	}
	freshAfterReset := lyrics.NewClient()
	freshAfterReset.EnableYouTubeCaptions(cacheDir)
	if got := freshAfterReset.GetOffset(videoID); got != 0 {
		t.Fatalf("persisted GetOffset after reset = %v, want 0", got)
	}

	// 4. 'y' cycles source from LRCLib -> YouTube CC -> LRCLib.
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if s.LyricsPreferSource != lyrics.SourceYouTube || !strings.Contains(s.Toast, "YouTube CC") {
		t.Fatalf("expected YouTube CC source preference after first y, got prefer=%q toast=%q", s.LyricsPreferSource, s.Toast)
	}
	for _, msg := range collectNonTickMsgs(cmd, 250*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.Lyrics.Source != lyrics.SourceYouTubeCC || len(s.Lyrics.Synced) == 0 || s.Lyrics.Synced[0].Text != "YT caption line" {
		t.Fatalf("expected YouTube CC lyrics after first y, got %+v err=%q", s.Lyrics, s.LyricsErr)
	}

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if s.LyricsPreferSource != lyrics.SourceLRCLib || !strings.Contains(s.Toast, "LRCLib") {
		t.Fatalf("expected LRCLib source preference after second y, got prefer=%q toast=%q", s.LyricsPreferSource, s.Toast)
	}
	for _, msg := range collectNonTickMsgs(cmd, 250*time.Millisecond) {
		s, _ = s.Update(msg)
	}
	if s.Lyrics.Source != lyrics.SourceLRCLib || len(s.Lyrics.Synced) == 0 || s.Lyrics.Synced[0].Text != "LRCLib line" {
		t.Fatalf("expected LRCLib lyrics after second y, got %+v err=%q", s.Lyrics, s.LyricsErr)
	}
}

func TestPlayerBarClickLikeAndSaveButtons(t *testing.T) {
	s, _, _, st := newTestState()
	defer s.Close()
	s.Width, s.Height = 120, 36

	videos := []model.Video{
		{ID: "vidOne11111", Title: "Selected Video", Channel: "ChanA"},
		{ID: "vidPlay2222", Title: "Playing Video", Channel: "ChanB"},
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
	s.SelectedIdx = 0
	s.PlayerStatus = player.Status{IsRunning: true, Title: videos[1].Title}
	s.CurrentPlaying = videos[1]

	// Click Like button -> likes CurrentPlaying (vidPlay2222) into TabLiked.
	lay := s.PlayerBarLayout()
	var cmd tea.Cmd
	s, cmd = s.Update(tea.MouseMsg{
		X:      (lay.LikeX0 + lay.LikeX1) / 2,
		Y:      s.Height - 2,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.LikedIDs["vidPlay2222"] || s.SavedIDs["vidPlay2222"] {
		t.Fatalf("expected vidPlay2222 only in LikedIDs, got liked=%v saved=%v", s.LikedIDs, s.SavedIDs)
	}
	if len(s.Feeds[model.TabLiked]) != 1 || s.Feeds[model.TabLiked][0].ID != "vidPlay2222" {
		t.Fatalf("expected TabLiked=[vidPlay2222], got %+v", s.Feeds[model.TabLiked])
	}
	likedInStore, err := st.Liked(context.Background())
	if err != nil || len(likedInStore) != 1 || likedInStore[0].ID != "vidPlay2222" {
		t.Fatalf("expected ToggleLiked persisted vidPlay2222, got %+v err=%v", likedInStore, err)
	}

	// Click Save button -> saves CurrentPlaying (vidPlay2222) into TabWatchLater.
	s, cmd = s.Update(tea.MouseMsg{
		X:      (lay.SaveX0 + lay.SaveX1) / 2,
		Y:      s.Height - 2,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.SavedIDs["vidPlay2222"] {
		t.Fatalf("expected vidPlay2222 in SavedIDs, got %v", s.SavedIDs)
	}
	if len(s.Feeds[model.TabWatchLater]) != 1 || s.Feeds[model.TabWatchLater][0].ID != "vidPlay2222" {
		t.Fatalf("expected TabWatchLater=[vidPlay2222], got %+v", s.Feeds[model.TabWatchLater])
	}
	savedInStore, err := st.Saved(context.Background())
	if err != nil || len(savedInStore) != 1 || savedInStore[0].ID != "vidPlay2222" {
		t.Fatalf("expected ToggleSaved persisted vidPlay2222, got %+v err=%v", savedInStore, err)
	}

	// Fallback: when CurrentPlaying.ID is empty, clicking Like button targets SelectedVideo (vidOne11111).
	s.CurrentPlaying = model.Video{}
	lay = s.PlayerBarLayout()
	s, cmd = s.Update(tea.MouseMsg{
		X:      (lay.LikeX0 + lay.LikeX1) / 2,
		Y:      s.Height - 2,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.LikedIDs["vidOne11111"] {
		t.Fatalf("expected fallback like on SelectedVideo vidOne11111, got %v", s.LikedIDs)
	}
}

func TestClickPartiallyVisibleBottomCardDoesNotScrollAndPlaysOnSecondClick(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()

	// Size 120x38 with no player bar -> bodyH=32, gridCardHeight=15 => 2 full visible rows
	// (y=5..19 and y=20..34), with row 2 partially visible at y=35..36.
	s, _ = s.Update(tea.WindowSizeMsg{Width: 120, Height: 38})

	cols := s.GridCols()
	total := 3 * cols
	videos := make([]model.Video, 0, total)
	for i := 0; i < total; i++ {
		videos = append(videos, model.Video{
			ID:       fmt.Sprintf("vid%02d", i),
			Title:    fmt.Sprintf("Video %02d", i),
			Channel:  "Chan",
			Duration: "04:00",
		})
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	if vis := s.VisibleGridRows(); vis != 2 {
		t.Fatalf("VisibleGridRows = %d, want 2 at 120x38", vis)
	}

	row2Idx := 2 * cols
	clickX := s.mainOriginX() + 2
	clickY := 5 + 2*s.gridCardHeight() // relY == 2*gridCardHeight(), inside BodyHeight (32)
	if relY := clickY - 5; relY < 2*s.gridCardHeight() || relY >= s.BodyHeight() {
		t.Fatalf("test geometry invalid: relY=%d cardH=%d bodyH=%d", relY, s.gridCardHeight(), s.BodyHeight())
	}

	// First click selects row 2's partially visible card in place without scrolling.
	s, _ = s.Update(tea.MouseMsg{
		X:      clickX,
		Y:      clickY,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.ScrollOffset != 0 {
		t.Fatalf("ScrollOffset after first click on partial bottom card = %d, want 0", s.ScrollOffset)
	}
	if s.SelectedIdx != row2Idx {
		t.Fatalf("SelectedIdx after first click = %d, want %d", s.SelectedIdx, row2Idx)
	}
	if s.PlayLoading || len(eng.Calls()) != 0 {
		t.Fatalf("expected first click only to select without playing, loading=%v calls=%+v", s.PlayLoading, eng.Calls())
	}

	// Second click at the exact same (x, y) triggers PlaySelected("auto") for row 2's card.
	var cmd tea.Cmd
	s, cmd = s.Update(tea.MouseMsg{
		X:      clickX,
		Y:      clickY,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if !s.PlayLoading || s.PlayLoadingTitle != videos[row2Idx].Title {
		t.Fatalf("expected second click at (%d,%d) to trigger PlaySelected for %q, got loading=%v title=%q",
			clickX, clickY, videos[row2Idx].Title, s.PlayLoading, s.PlayLoadingTitle)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	playedTarget := false
	for _, c := range eng.Calls() {
		if c.Method == "Play" && c.Video.ID == videos[row2Idx].ID {
			playedTarget = true
			break
		}
	}
	if !playedTarget {
		t.Fatalf("expected Play call for %s on second click, got calls=%+v", videos[row2Idx].ID, eng.Calls())
	}
}

func TestTabMusicHidesLiveStationsOnDefaultChip(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()

	s.ActiveTab = model.TabMusic
	s.HomeChip = 0
	s.Feeds[model.TabMusic] = []model.Video{
		{ID: "song1111111", Title: "De Música Ligera", Channel: "Soda Stereo", Duration: "03:32"},
		{ID: "live2222222", Title: "Oasis - The Station", Channel: "Oasis", IsLive: true},
	}

	vis := s.VisibleItems()
	if len(vis) != 1 || vis[0].ID != "song1111111" {
		t.Fatalf("TabMusic Todo chip visible = %+v, want only non-live song1111111", vis)
	}

	// Explicit En vivo chip (HomeChip == 1) still surfaces live streams if requested.
	s.HomeChip = 1
	visLive := s.VisibleItems()
	if len(visLive) != 1 || visLive[0].ID != "live2222222" {
		t.Fatalf("TabMusic En vivo chip visible = %+v, want live2222222", visLive)
	}
}

func TestHoverAndSingleClickBottomRowWithTwoVisibleRowsDoesNotScrollAndPlays(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()

	// 120x36 with active player bar -> bodyH=25, cardH=15:
	// row 0 (top) occupies 15 rows, row 1 (bottom) occupies 10 rows (>= cardH/2).
	s, _ = s.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Playing"}

	cols := s.GridCols()
	videos := make([]model.Video, 3*cols)
	for i := range videos {
		videos[i] = model.Video{
			ID:       fmt.Sprintf("rowvid%02d", i),
			Title:    fmt.Sprintf("Row Video %02d", i),
			Channel:  "Chan",
			Duration: "04:00",
		}
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	if vis := s.VisibleGridRows(); vis != 1 {
		t.Fatalf("VisibleGridRows = %d, want 1 at 120x36 with player bar", vis)
	}

	bottomX := s.mainOriginX() + 2
	bottomY := 5 + s.gridCardHeight() + 2 // inside row 1 ("la de abajo")
	wantIdx := cols

	// Hovering row 1 selects it without scrolling.
	s, _ = s.Update(tea.MouseMsg{X: bottomX, Y: bottomY, Action: tea.MouseActionMotion})
	if s.SelectedIdx != wantIdx {
		t.Fatalf("hover on bottom row SelectedIdx = %d, want %d", s.SelectedIdx, wantIdx)
	}
	if s.ScrollOffset != 0 {
		t.Fatalf("hover on bottom row mutated ScrollOffset = %d, want 0", s.ScrollOffset)
	}

	// Single click on row 1 plays it immediately without scrolling.
	var cmd tea.Cmd
	s, cmd = s.Update(tea.MouseMsg{
		X:      bottomX,
		Y:      bottomY,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.ScrollOffset != 0 {
		t.Fatalf("click on bottom row mutated ScrollOffset = %d, want 0", s.ScrollOffset)
	}
	if !s.PlayLoading || s.PlayLoadingTitle != videos[wantIdx].Title {
		t.Fatalf("expected single click on hovered bottom row to play %q, got loading=%v title=%q",
			videos[wantIdx].Title, s.PlayLoading, s.PlayLoadingTitle)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	playedTarget := false
	for _, c := range eng.Calls() {
		if c.Method == "Play" && c.Video.ID == videos[wantIdx].ID {
			playedTarget = true
			break
		}
	}
	if !playedTarget {
		t.Fatalf("expected Play(%s), got calls=%+v", videos[wantIdx].ID, eng.Calls())
	}
}

func TestApp_AutoplayTrack3PrevGoesToTrack2ThenTrack1NeverSearchResults(t *testing.T) {
	searchVideos := []model.Video{
		{ID: "search00001", Title: "Signos", Channel: "Soda Stereo"},
		{ID: "search00002", Title: "Segundo del Buscador", Channel: "Otro Artista"},
		{ID: "search00003", Title: "Tercero del Buscador", Channel: "Otro Artista"},
	}
	eng := player.NewFakeEngine()
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, Title: "Soda Stereo - Signos", Filename: "https://www.youtube.com/watch?v=search00001", Current: true},
		{Index: 1, Title: "Gustavo Cerati - Adiós", Filename: "https://www.youtube.com/watch?v=adios000002"},
		{Index: 2, Title: "Soda Stereo - De Música Ligera", Filename: "https://www.youtube.com/watch?v=ligera00003"},
	})
	cat := &catalog.FakeCatalog{
		Feeds: map[model.Tab][]model.Video{model.TabHome: searchVideos},
	}
	st := store.NewFakeStore()
	s := NewState(Dependencies{Catalog: cat, Engine: eng, Store: st})
	defer s.Close()

	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: searchVideos})
	// Select 2nd search result or 1st and play Signos -> in bug, Prev used search index!
	s.SetSelection(0)
	var cmd tea.Cmd
	_, cmd = s.PlaySelected("auto")
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}

	// Simulate mpv auto-advancing naturally: Track 0 -> Track 1 ("Adiós") -> Track 2 ("De Música Ligera").
	_ = eng.Next(context.Background())
	s, _ = s.Update(PlayerStatusMsg{Status: eng.Status()})
	if s.CurrentPlaying.ID != "adios000002" {
		t.Fatalf("expected CurrentPlaying updated to adios000002 on autoplay, got %q", s.CurrentPlaying.ID)
	}
	_ = eng.Next(context.Background())
	s, _ = s.Update(PlayerStatusMsg{Status: eng.Status()})
	if s.CurrentPlaying.ID != "ligera00003" {
		t.Fatalf("expected CurrentPlaying updated to ligera00003, got %q", s.CurrentPlaying.ID)
	}

	// User presses Prev from Track 3 -> MUST delegate to mpv Prev and land on Track 2 ("Adiós"), NOT Track 1 or search[1].
	s, cmd = s.PrevTrack()
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	s, _ = s.Update(PlayerStatusMsg{Status: eng.Status()})
	if eng.Status().PlaylistPos != 1 || s.CurrentPlaying.ID != "adios000002" {
		t.Fatalf("after 1st Prev from Track 3: pos=%d current=%q, want pos=1 current=adios000002",
			eng.Status().PlaylistPos, s.CurrentPlaying.ID)
	}

	// User presses Prev again from Track 2 -> MUST land on Track 1 ("Signos").
	s, cmd = s.PrevTrack()
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	s, _ = s.Update(PlayerStatusMsg{Status: eng.Status()})
	if eng.Status().PlaylistPos != 0 || s.CurrentPlaying.ID != "search00001" {
		t.Fatalf("after 2nd Prev from Track 2: pos=%d current=%q, want pos=0 current=search00001",
			eng.Status().PlaylistPos, s.CurrentPlaying.ID)
	}

	// Pressing Prev at Track 1 (PlaylistPos == 0, empty PlayStack) must seek to 0, NEVER play search00002.
	s.SetSelection(2)
	s, cmd = s.PrevTrack()
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	calls := eng.Calls()
	last := calls[len(calls)-1]
	if last.Method != "SeekAbsolute" || last.Delta != 0 {
		t.Fatalf("expected Prev at PlaylistPos=0 to SeekAbsolute(0), got %+v", calls)
	}
}

func TestApp_ManualPlayAfterAutoplayPreservesRealPreviousTrackInPlayStack(t *testing.T) {
	videos := []model.Video{
		{ID: "signos11111", Title: "Signos", Channel: "Soda Stereo"},
		{ID: "persiana222", Title: "Persiana Americana", Channel: "Soda Stereo"},
	}
	eng := player.NewFakeEngine()
	st := store.NewFakeStore()
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: st})
	defer s.Close()

	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
	s.SetSelection(0)
	s, cmd := s.PlaySelected("auto")
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}

	// Autoplay moves naturally to "Adiós" while PlaylistCount=3, PlaylistPos=1.
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning:     true,
		Title:         "Gustavo Cerati - Adiós",
		VideoID:       "adios000002",
		PlaylistCount: 3,
		PlaylistPos:   1,
	}})

	// Now user manually plays "Persiana Americana".
	s.SetSelection(1)
	s, cmd = s.PlaySelected("auto")
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.PlayStack) == 0 || s.PlayStack[len(s.PlayStack)-1].ID != "adios000002" {
		t.Fatalf("expected manual Play after autoplay to push real previous track adios000002 to PlayStack, got %+v", s.PlayStack)
	}
}

func TestApp_NextTrackUsesLiveMPVPlaylistBeforeGridFallback(t *testing.T) {
	grid := []model.Video{
		{ID: "grid1111111", Title: "Grid One"},
		{ID: "grid2222222", Title: "Grid Two"},
	}
	eng := player.NewFakeEngine()
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, Title: "Grid One", Filename: "https://www.youtube.com/watch?v=grid1111111", Current: true},
		{Index: 1, Title: "Queued Priority Track", Filename: "https://www.youtube.com/watch?v=queued99999"},
	})
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: store.NewFakeStore()})
	defer s.Close()

	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: grid})
	s.PlayerStatus = player.Status{
		IsRunning:     true,
		Title:         "Grid One",
		VideoID:       "grid1111111",
		PlaylistCount: 2,
		PlaylistPos:   0,
	}
	s, cmd := s.NextTrack()
	for _, m := range collectNonTickMsgs(cmd, 100*time.Millisecond) {
		s, _ = s.Update(m)
	}
	calls := eng.Calls()
	if len(calls) != 1 || calls[0].Method != "Next" {
		t.Fatalf("expected NextTrack with live multi-track playlist to delegate to Engine.Next, got calls=%+v", calls)
	}
	if eng.Status().Title != "Queued Priority Track" {
		t.Fatalf("expected fake playlist Next to advance to Queued Priority Track, got %q", eng.Status().Title)
	}
}

func TestApp_PlayerBarNerdFontSubscribeAndQueueDrawerClick(t *testing.T) {
	eng := player.NewFakeEngine()
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, VideoID: "playVid0001", Title: "Soda Stereo - Signos", Artist: "Soda Stereo", Duration: "05:17", Filename: "https://www.youtube.com/watch?v=playVid0001", Current: true},
		{Index: 1, VideoID: "playVid0002", Title: "Gustavo Cerati - Adiós", Artist: "Gustavo Cerati", Duration: "03:56", Filename: "https://www.youtube.com/watch?v=playVid0002"},
	})
	st := store.NewFakeStore()
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: st})
	defer s.Close()
	s.Width, s.Height = 140, 40

	s.CurrentPlaying = model.Video{ID: "playVid0001", Title: "Signos", Channel: "Soda Stereo"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Signos", VideoID: "playVid0001", PlaylistCount: 2, PlaylistPos: 0}

	lay := s.PlayerBarLayout()
	var cmd tea.Cmd
	// Click Subscribe button in Nerd Font player bar -> subscribes active track channel.
	s, cmd = s.Update(tea.MouseMsg{
		X:      (lay.SubX0 + lay.SubX1) / 2,
		Y:      s.Height - 2,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.IsActiveSubscribed() {
		t.Fatalf("expected active track channel Soda Stereo to be subscribed, subs=%v", s.Subscriptions)
	}

	// Clear toast so Row 1 Queue badge is visible, then click Queue badge to open docked drawer.
	s.Toast = ""
	lay = s.PlayerBarLayout()
	if !lay.HasQueue {
		t.Fatal("expected Row 1 Queue badge to be clickable when Toast is empty")
	}
	s, cmd = s.Update(tea.MouseMsg{
		X:      (lay.QueueX0 + lay.QueueX1) / 2,
		Y:      s.Height - 4,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.ShowQueue || s.QueueSideWidth() == 0 {
		t.Fatalf("expected docked Queue drawer open at width 140, show=%v sideW=%d", s.ShowQueue, s.QueueSideWidth())
	}

	// Click item #1 in the docked Queue panel -> plays index 1 while keeping drawer open.
	_, _, panelX, topY, panelW, _ := s.QueueSideWindow()
	s, cmd = s.Update(tea.MouseMsg{
		X:      panelX + 4,
		Y:      topY + 3 + 4, // 2nd item (index 1)
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !s.ShowQueue {
		t.Fatal("expected docked Queue drawer to stay open after clicking a track inside it")
	}
	foundIdx1 := false
	for _, c := range eng.Calls() {
		if c.Method == "PlayPlaylistIndex" && c.Seconds == 1 {
			foundIdx1 = true
		}
	}
	if !foundIdx1 {
		t.Fatalf("expected PlayPlaylistIndex(1), got calls=%+v", eng.Calls())
	}

	// Click [✕] in docked Queue header closes drawer.
	s, _ = s.Update(tea.MouseMsg{
		X:      panelX + panelW - 3,
		Y:      topY + 1,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if s.ShowQueue {
		t.Fatal("expected clicking [✕] in Queue drawer header to close ShowQueue")
	}
}

type feedbackSpyEngine struct {
	*player.FakeEngine
	mu        sync.Mutex
	skips     []model.Video
	completes []model.Video
}

func (e *feedbackSpyEngine) RecordFastSkip(v model.Video) {
	e.mu.Lock()
	e.skips = append(e.skips, v)
	e.mu.Unlock()
}

func (e *feedbackSpyEngine) RecordCompletedTrack(v model.Video) {
	e.mu.Lock()
	e.completes = append(e.completes, v)
	e.mu.Unlock()
}

func TestApp_FastSkipTriggersSessionFeedbackAndNotDoubleTap(t *testing.T) {
	eng := &feedbackSpyEngine{FakeEngine: player.NewFakeEngine()}
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, VideoID: "fast0000001", Title: "Skip Me", Filename: "fast0000001", Current: true},
		{Index: 1, VideoID: "fast0000002", Title: "Accidental Double Tap", Filename: "fast0000002"},
		{Index: 2, VideoID: "fast0000003", Title: "Full Listen", Filename: "fast0000003"},
		{Index: 3, VideoID: "fast0000004", Title: "Next", Filename: "fast0000004"},
	})
	stats := store.NewListeningStats(t.TempDir())
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: store.NewFakeStore(), ListeningStats: stats})
	defer s.Close()

	// Track 0 played 10s (in [3s, 25s]) -> NextTrack MUST trigger RecordFastSkip.
	s.CurrentPlaying = model.Video{ID: "fast0000001", Title: "Skip Me", Channel: "Bad Artist"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Skip Me", TimePos: 10, Duration: 240, PlaylistCount: 4, PlaylistPos: 0}
	s, _ = s.NextTrack()
	if len(eng.skips) != 1 || eng.skips[0].ID != "fast0000001" {
		t.Fatalf("expected RecordFastSkip for 10s listen, got skips=%+v", eng.skips)
	}

	// Track 1 played only 1.2s (accidental double tap < 3s) -> MUST NOT trigger RecordFastSkip or RecordCompletedTrack.
	s.CurrentPlaying = model.Video{ID: "fast0000002", Title: "Accidental Double Tap", Channel: "Neutral"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Accidental Double Tap", TimePos: 1.2, Duration: 240, PlaylistCount: 4, PlaylistPos: 1}
	s, _ = s.NextTrack()
	if len(eng.skips) != 1 || len(eng.completes) != 0 {
		t.Fatalf("expected <3s double-tap ignored, got skips=%+v completes=%+v", eng.skips, eng.completes)
	}

	// Track 2 played 180s (>= 60s) -> NextTrack MUST trigger RecordCompletedTrack.
	s.CurrentPlaying = model.Video{ID: "fast0000003", Title: "Full Listen", Channel: "Good Artist"}
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Full Listen", TimePos: 180, Duration: 240, PlaylistCount: 4, PlaylistPos: 2}
	_, _ = s.NextTrack()
	if len(eng.completes) != 1 || eng.completes[0].ID != "fast0000003" {
		t.Fatalf("expected RecordCompletedTrack for 180s listen, got completes=%+v", eng.completes)
	}
}

func TestApp_QueueScrollMouseHoverKeysSyncAndGridGapHover(t *testing.T) {
	t.Run("queue_scroll_mouse_hover_keys_and_click_sync", func(t *testing.T) {
		eng := player.NewFakeEngine()
		playlist := make([]player.PlaylistItem, 20)
		for i := range playlist {
			playlist[i] = player.PlaylistItem{
				Index:   i,
				VideoID: fmt.Sprintf("qvid%07d", i),
				Title:   fmt.Sprintf("Track %02d", i),
				Artist:  "Artist",
				Current: i == 0,
			}
		}
		eng.SetPlaylist(playlist)
		s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: store.NewFakeStore()})
		defer s.Close()
		s.Width, s.Height = 156, 45
		s.PlayerStatus = player.Status{IsRunning: true, Title: "Track 00", PlaylistCount: 20, PlaylistPos: 0}

		s, cmd := s.OpenQueue()
		for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
			s, _ = s.Update(m)
		}
		if !s.ShowQueue || s.QueueSideWidth() == 0 {
			t.Fatalf("expected docked Queue drawer open, show=%v sideW=%d", s.ShowQueue, s.QueueSideWidth())
		}

		// Scroll down with wheel inside drawer -> QueueScroll advances independently from 0.
		_, _, panelX, topY, _, _ := s.QueueSideWindow()
		for i := 0; i < 4; i++ {
			s, _ = s.Update(tea.MouseMsg{X: panelX + 4, Y: topY + 4, Button: tea.MouseButtonWheelDown})
		}
		if s.QueueScroll != 4 {
			t.Fatalf("expected QueueScroll=4 after 4 wheel downs, got %d", s.QueueScroll)
		}
		startBeforeHover, _, _, _, _, _ := s.QueueSideWindow()
		if startBeforeHover != 4 {
			t.Fatalf("expected QueueSideWindow start=4, got %d", startBeforeHover)
		}

		// Hover upper visible slot (slot 0 -> item 4): QueueScroll MUST NOT jump, QueueIdx == QueueScroll + 0.
		s, _ = s.Update(tea.MouseMsg{X: panelX + 4, Y: topY + 3, Action: tea.MouseActionMotion})
		if s.QueueScroll != 4 || s.QueueIdx != 4 {
			t.Fatalf("after hover slot 0: scroll=%d idx=%d, want (4, 4)", s.QueueScroll, s.QueueIdx)
		}

		// Hover slot 1 (item 5), then press 'k': QueueIdx moves to 4 while QueueScroll remains 4.
		s, _ = s.Update(tea.MouseMsg{X: panelX + 4, Y: topY + 3 + 4, Action: tea.MouseActionMotion})
		if s.QueueIdx != 5 || s.QueueScroll != 4 {
			t.Fatalf("after hover slot 1: scroll=%d idx=%d, want (4, 5)", s.QueueScroll, s.QueueIdx)
		}
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
		if s.QueueIdx != 4 || s.QueueScroll != 4 {
			t.Fatalf("after 'k': scroll=%d idx=%d, want (4, 4)", s.QueueScroll, s.QueueIdx)
		}
		// Another 'k' crosses top edge -> QueueScroll decrements cleanly to 3.
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
		if s.QueueIdx != 3 || s.QueueScroll != 3 {
			t.Fatalf("after crossing top edge with 'k': scroll=%d idx=%d, want (3, 3)", s.QueueScroll, s.QueueIdx)
		}

		// Clicking slot 2 (item 5) optimistically marks item 5 Current and preserves QueueScroll.
		s, cmd = s.Update(tea.MouseMsg{
			X:      panelX + 4,
			Y:      topY + 3 + 2*4,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.QueueScroll != 3 || s.QueueIdx != 5 || !s.MPVPlaylist[5].Current || s.MPVPlaylist[0].Current {
			t.Fatalf("after click slot 2: scroll=%d idx=%d cur5=%v cur0=%v", s.QueueScroll, s.QueueIdx, s.MPVPlaylist[5].Current, s.MPVPlaylist[0].Current)
		}
		_ = collectNonTickMsgs(cmd, 150*time.Millisecond)
	})

	t.Run("grid_gap_hover_and_suggestion_dismiss_click", func(t *testing.T) {
		s, _, _, _ := newTestState()
		defer s.Close()
		s.Width, s.Height = 120, 38
		videos := make([]model.Video, 8)
		for i := range videos {
			videos[i] = model.Video{ID: fmt.Sprintf("g%02d", i), Title: fmt.Sprintf("Grid %02d", i), Duration: "03:00"}
		}
		s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

		// Hovering inside the 2-col gap between col 0 and col 1 must NOT snap selection to col 1.
		gapX := s.mainOriginX() + s.gridCardWidth()
		s, _ = s.Update(tea.MouseMsg{X: gapX, Y: 7, Action: tea.MouseActionMotion})
		if s.SelectedIdx != 0 {
			t.Fatalf("expected hovering in card gap to keep SelectedIdx=0, got %d", s.SelectedIdx)
		}

		// Clicking outside an open suggestion dropdown dismisses search focus cleanly without misclicking a card.
		s.Focus = FocusSearch
		s.SearchDraft = "pink"
		s.SearchSuggestions = []string{"pink floyd live", "pink floyd pulse"}
		s, _ = s.Update(tea.MouseMsg{
			X:      s.mainOriginX() + s.gridCardWidth() + 4,
			Y:      15,
			Button: tea.MouseButtonLeft,
			Action: tea.MouseActionPress,
		})
		if s.Focus != FocusMain || len(s.SearchSuggestions) != 0 || s.SelectedIdx != 0 {
			t.Fatalf("expected outside click to dismiss suggestions cleanly without changing SelectedIdx, focus=%v sugs=%d idx=%d",
				s.Focus, len(s.SearchSuggestions), s.SelectedIdx)
		}
	})
}

func TestApp_MouseMotionFilterSkipsRedundantEvents(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 140, 40
	videos := make([]model.Video, 8)
	for i := range videos {
		videos[i] = model.Video{ID: fmt.Sprintf("f%02d", i), Title: fmt.Sprintf("Video %02d", i), Duration: "03:00"}
	}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})

	filter := NewBubbleTeaProgramFilter(s)

	// Motion within already-selected card 0 must be dropped (nil) -> zero redundant redraws.
	inCard0 := tea.MouseMsg{X: s.mainOriginX() + 3, Y: 7, Action: tea.MouseActionMotion}
	if got := filter(nil, inCard0); got != nil {
		t.Fatalf("expected redundant motion inside card 0 dropped, got %#v", got)
	}

	// Motion over empty top bar or gap between cards must also be dropped.
	inGap := tea.MouseMsg{X: s.mainOriginX() + s.gridCardWidth(), Y: 7, Action: tea.MouseActionMotion}
	if got := filter(nil, inGap); got != nil {
		t.Fatalf("expected motion over card gap dropped, got %#v", got)
	}

	// Motion moving into card 1 must pass through so hover selection updates immediately.
	inCard1 := tea.MouseMsg{X: s.mainOriginX() + s.gridCardWidth() + 4, Y: 7, Action: tea.MouseActionMotion}
	if got := filter(nil, inCard1); got == nil {
		t.Fatal("expected motion crossing into card 1 to pass filter")
	}

	// Left click must always pass filter.
	click := tea.MouseMsg{X: s.mainOriginX() + 3, Y: 7, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	if got := filter(nil, click); got == nil {
		t.Fatal("expected left click to pass filter")
	}
}

func TestApp_SubscriptionLabelsHydrationAndChannelClick(t *testing.T) {
	cat := &channelSpyCatalog{
		FakeCatalog: &catalog.FakeCatalog{
			Feeds: map[model.Tab][]model.Video{
				model.TabHome: {
					{ID: "subv0000001", Title: "De Música Ligera", Channel: "Soda Stereo", ChannelID: "UC1234567890123456789012", Duration: "05:00"},
				},
			},
		},
		channelVideos: []model.Video{
			{ID: "chv1", Title: "Signos", Channel: "Soda Stereo", ChannelID: "UC1234567890123456789012"},
		},
	}
	st := store.NewFakeStore()
	st.Subs = []string{"UC1234567890123456789012"} // existing raw UC... entry without label

	s := NewState(Dependencies{Catalog: cat, Engine: player.NewFakeEngine(), Store: st})
	defer s.Close()
	s.Width, s.Height = 156, 45

	s, _ = s.Update(SavedLoadedMsg{Subs: st.Subs})
	s, cmd := s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: cat.Feeds[model.TabHome]})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}

	if got := s.SubscriptionDisplayName("UC1234567890123456789012"); got != "Soda Stereo" {
		t.Fatalf("SubscriptionDisplayName = %q, want Soda Stereo", got)
	}
	labels, _ := st.SubscriptionLabels(context.Background())
	if labels["UC1234567890123456789012"] != "Soda Stereo" {
		t.Fatalf("expected fake store hydrated with label, got %+v", labels)
	}

	// IsActiveSubscribed matches even when CurrentPlaying only carries the channel name.
	s.CurrentPlaying = model.Video{ID: "subv0000001", Title: "De Música Ligera", Channel: "Soda Stereo"}
	if !s.IsActiveSubscribed() {
		t.Fatal("expected IsActiveSubscribed to match UC... entry via SubscriptionLabels")
	}

	// Clicking row y=17 in full sidebar opens the channel view directly with human ChannelTitle.
	s, cmd = s.Update(tea.MouseMsg{X: 5, Y: 17, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if s.View != ViewChannel || s.ChannelTitle != "Soda Stereo" || cat.lastChannel != "Soda Stereo" {
		t.Fatalf("expected channel view opened for Soda Stereo, got view=%v title=%q last=%q", s.View, s.ChannelTitle, cat.lastChannel)
	}
}

func TestApp_LiveQueueDrawerRefreshOnPlaylistGrowth(t *testing.T) {
	eng := player.NewFakeEngine()
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, VideoID: "q0", Title: "Track 0", Current: true},
	})
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: store.NewFakeStore()})
	defer s.Close()
	s.Width, s.Height = 140, 40
	s.PlayerStatus = player.Status{IsRunning: true, Title: "Track 0", PlaylistCount: 1, PlaylistPos: 0}

	s, cmd := s.OpenQueue()
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.MPVPlaylist) != 1 {
		t.Fatalf("initial MPVPlaylist len = %d, want 1", len(s.MPVPlaylist))
	}

	// Background radio expands playlist to 3 items and emits PlayerStatusMsg -> open Queue drawer refreshes!
	eng.SetPlaylist([]player.PlaylistItem{
		{Index: 0, VideoID: "q0", Title: "Track 0", Current: true},
		{Index: 1, VideoID: "q1", Title: "Track 1"},
		{Index: 2, VideoID: "q2", Title: "Track 2"},
	})
	s, cmd = s.Update(PlayerStatusMsg{Status: player.Status{IsRunning: true, Title: "Track 0", PlaylistCount: 3, PlaylistPos: 0}})
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if len(s.MPVPlaylist) != 3 {
		t.Fatalf("expected open Queue drawer to auto-refresh to 3 items, got %d", len(s.MPVPlaylist))
	}
}

func TestApp_SubscribeActiveUsesLiveTrackNotStalePrevious(t *testing.T) {
	eng := player.NewFakeEngine()
	st := store.NewFakeStore()
	s := NewState(Dependencies{Catalog: &catalog.FakeCatalog{}, Engine: eng, Store: st})
	defer s.Close()

	// Start with track A (Ramones) active.
	s.CurrentPlaying = model.Video{ID: "ramones0001", Title: "Ramones - Blitzkrieg Bop", Channel: "Ramones"}
	s.PlayerStatus = player.Status{
		IsRunning:   true,
		VideoID:     "ramones0001",
		Title:       "Ramones - Blitzkrieg Bop",
		PlaylistPos: 0,
	}

	// Simulate mpv advancing VideoID/PlaylistPos to Soda Stereo BEFORE media-title updates
	// (media-title still carries outgoing "Ramones - Blitzkrieg Bop" on first IPC tick).
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning:   true,
		VideoID:     "sodast00002",
		Title:       "Ramones - Blitzkrieg Bop",
		PlaylistPos: 1,
	}})
	if s.CurrentPlaying.Channel == "Ramones" {
		t.Fatalf("expected stale Ramones channel not copied onto sodast00002, got %+v", s.CurrentPlaying)
	}

	// Next IPC tick delivers Soda Stereo's real media-title while VideoID stays sodast00002.
	s, _ = s.Update(PlayerStatusMsg{Status: player.Status{
		IsRunning:   true,
		VideoID:     "sodast00002",
		Title:       "Soda Stereo - Persiana Americana",
		PlaylistPos: 1,
	}})
	if s.CurrentPlaying.ID != "sodast00002" || !strings.Contains(s.CurrentPlaying.Title, "Soda Stereo") {
		t.Fatalf("expected CurrentPlaying synced to Soda Stereo, got %+v", s.CurrentPlaying)
	}

	// Clicking Subscribe must subscribe Soda Stereo and NEVER Ramones.
	s, cmd := s.ToggleSubscribeActive()
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if !slices.Equal(s.Subscriptions, []string{"Soda Stereo"}) {
		t.Fatalf("Subscriptions = %v, want [Soda Stereo]", s.Subscriptions)
	}
}

func TestApp_AdjustSettingLangLiveToggle(t *testing.T) {
	var savedKey, savedVal string
	s := NewState(Dependencies{
		InitialLang: "auto",
		OnConfigChange: func(key, val string) error {
			savedKey = key
			savedVal = val
			return nil
		},
	})

	// Cycle 1: auto -> es
	s, cmd := s.AdjustSetting(SettingIdxLang, 1)
	if s.LangPref != "es" || s.Lang != "es" || s.Catalog().Lang != "es" {
		t.Fatalf("after 1st toggle: LangPref=%q Lang=%q Cat.Lang=%q, want es/es/es", s.LangPref, s.Lang, s.Catalog().Lang)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if savedKey != "YT_LANG" || savedVal != "es" {
		t.Fatalf("saved config = (%q, %q), want (YT_LANG, es)", savedKey, savedVal)
	}

	// Cycle 2: es -> en
	s, cmd = s.AdjustSetting(SettingIdxLang, 1)
	if s.LangPref != "en" || s.Lang != "en" || s.Catalog().Lang != "en" {
		t.Fatalf("after 2nd toggle: LangPref=%q Lang=%q Cat.Lang=%q, want en/en/en", s.LangPref, s.Lang, s.Catalog().Lang)
	}
	for _, m := range collectNonTickMsgs(cmd, 150*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if savedKey != "YT_LANG" || savedVal != "en" {
		t.Fatalf("saved config = (%q, %q), want (YT_LANG, en)", savedKey, savedVal)
	}
}

func TestSetLangPrefEnglishSettingsAndToast(t *testing.T) {
	s := NewState(Dependencies{})
	s.SetLangPref("en")

	rows := s.SettingsRows()
	if len(rows) == 0 {
		t.Fatal("expected non-empty SettingsRows()")
	}
	if rows[SettingIdxTheme].Section != "APPEARANCE & TERMINAL" {
		t.Fatalf("Section = %q, want %q", rows[SettingIdxTheme].Section, "APPEARANCE & TERMINAL")
	}
	if rows[SettingIdxTheme].Label != "Interface theme" {
		t.Fatalf("Label = %q, want %q", rows[SettingIdxTheme].Label, "Interface theme")
	}
	if rows[SettingIdxAudioProfile].Value == "" {
		t.Fatalf("AudioProfile Value is empty")
	}

	s, _ = s.AdjustSetting(SettingIdxAudioProfile, 1)
	if !strings.Contains(s.Toast, "Audio: Direct") {
		t.Fatalf("Toast = %q, want substring %q", s.Toast, "Audio: Direct")
	}
}

func TestBubbleTeaProgramFilterConcurrentRaceStress(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 140, 40

	filter := NewBubbleTeaProgramFilter(s)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = filter(nil, tea.MouseMsg{X: 40, Y: 10, Action: tea.MouseActionMotion})
				_ = filter(nil, tea.MouseMsg{X: 80, Y: 18, Action: tea.MouseActionMotion})
				_ = filter(nil, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
			}
		}
	}()

	videos := []model.Video{
		{ID: "raceVid0001", Title: "Track 1", Channel: "ChanA", Duration: "03:30"},
		{ID: "raceVid0002", Title: "Track 2", Channel: "ChanB", Duration: "04:10"},
		{ID: "raceVid0003", Title: "Track 3", Channel: "ChanC", IsLive: true},
	}

	for i := 0; i < 80; i++ {
		s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
		s, _ = s.Update(ToggledSaveMsg{Video: videos[0], Saved: i%2 == 0})
		s, _ = s.Update(CookiesReadyMsg{JarPath: "/tmp/cookies.txt", ReloadFeed: true})
		s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: videos})
		s.HomeChip = i % len(HomeChips)
		s.SetSelection(i % len(videos))
		subCmd := s.toggleSubtitlesCmd()
		pipCmd := s.togglePiPCmd()
		go func(c1, c2 tea.Cmd) {
			if c1 != nil {
				_ = c1()
			}
			if c2 != nil {
				_ = c2()
			}
		}(subCmd, pipCmd)
		if i%2 == 0 {
			s.SetLangPref("en")
		} else {
			s.SetLangPref("es")
		}
		_ = eng
	}

	close(stop)
	wg.Wait()
}

func TestNarrowLyricsModalInputIsolation(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 80, 24 // < 100 cols -> centered lyrics modal (LyricsSideWidth == 0)
	s.View = ViewSearch
	s.SearchQuery = "soda"
	s.SearchResults = []model.Video{
		{ID: "nar01", Title: "Song 1", Channel: "Ch1", Duration: "03:00"},
		{ID: "nar02", Title: "Song 2", Channel: "Ch2", Duration: "03:00"},
	}
	s.ResultIdx = 0
	s.CurrentPlaying = s.SearchResults[0]
	s.PlayerStatus = player.Status{IsRunning: true, VideoID: "nar01", Title: "Song 1", TimePos: 30, Duration: 180}
	s.ShowLyrics = true
	s.LyricsFullscreen = false
	s.syncMouseSnapshot()

	if s.LyricsSideWidth() != 0 {
		t.Fatalf("expected LyricsSideWidth() == 0 at width 80, got %d", s.LyricsSideWidth())
	}

	// j/k scroll lyrics (+2 / -2) instead of moving ResultIdx in ViewSearch underneath
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if s.LyricsScroll != 2 || s.ResultIdx != 0 {
		t.Fatalf("after j in narrow lyrics modal got scroll=%d resultIdx=%d, want scroll=2 resultIdx=0", s.LyricsScroll, s.ResultIdx)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if s.LyricsScroll != 0 || s.ResultIdx != 0 {
		t.Fatalf("after k in narrow lyrics modal got scroll=%d resultIdx=%d, want scroll=0 resultIdx=0", s.LyricsScroll, s.ResultIdx)
	}

	// Transport keys still operate playback
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'.'}})
	if s.PlayerStatus.TimePos != 40 {
		t.Fatalf("expected '.' in narrow lyrics modal to seek +10s to 40, got %v", s.PlayerStatus.TimePos)
	}
	callsBefore := len(eng.Calls())
	s, cmd := s.Update(tea.KeyMsg{Type: tea.KeySpace})
	_ = collectNonTickMsgs(cmd, 80*time.Millisecond)
	if len(eng.Calls()) == callsBefore {
		t.Fatal("expected Space in narrow lyrics modal to toggle pause")
	}

	// Mouse motion must not change ResultIdx while narrow lyrics modal is open
	if s.WouldMouseMotionChange(20, 14) {
		t.Fatal("expected WouldMouseMotionChange=false while <100-col lyrics overlay is open")
	}
	s, _ = s.Update(tea.MouseMsg{X: 20, Y: 14, Action: tea.MouseActionMotion})
	if s.ResultIdx != 0 {
		t.Fatalf("expected mouse motion blocked by narrow lyrics modal, ResultIdx=%d", s.ResultIdx)
	}

	// Esc closes narrow lyrics modal WITHOUT exiting ViewSearch
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.ShowLyrics || s.View != ViewSearch {
		t.Fatalf("expected Esc to close narrow lyrics modal and stay in ViewSearch, got show=%v view=%v", s.ShowLyrics, s.View)
	}

	// Re-open narrow lyrics modal and verify click inside vs outside box
	s.ShowLyrics = true
	s.syncMouseSnapshot()
	lx, ty, bw, bh := s.LyricsOverlayBounds()
	if bw <= 0 || bh <= 0 {
		t.Fatalf("expected valid LyricsOverlayBounds, got (%d,%d,%d,%d)", lx, ty, bw, bh)
	}
	// Click inside modal keeps it open and does not play/select search results underneath
	playCallsBefore := len(eng.Calls())
	s, _ = s.Update(tea.MouseMsg{X: lx + bw/2, Y: ty + bh/2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !s.ShowLyrics || len(eng.Calls()) != playCallsBefore {
		t.Fatalf("expected click inside narrow lyrics modal to keep it open without playing underlying cards, show=%v", s.ShowLyrics)
	}
	// Click outside modal closes it without clicking hidden cards underneath
	s, _ = s.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if s.ShowLyrics || s.View != ViewSearch || len(eng.Calls()) != playCallsBefore {
		t.Fatalf("expected click outside narrow lyrics modal to close it cleanly, show=%v view=%v", s.ShowLyrics, s.View)
	}
}

func TestFeedLoadedMsgSeqDropsStaleAndAcceptsZeroSeq(t *testing.T) {
	s, cat, _, _ := newTestState()
	defer s.Close()

	guestVideos := []model.Video{{ID: "guest000001", Title: "Guest Video"}}
	authVideos := []model.Video{{ID: "auth0000001", Title: "Authenticated Video"}}

	cat.Feeds[model.TabHome] = guestVideos
	cmd1 := s.loadFeedCmd(model.TabHome, false)

	cat.Feeds[model.TabHome] = authVideos
	s.Syncing = true
	cmd2 := s.loadFeedCmd(model.TabHome, true)

	msg2, ok := cmd2().(FeedLoadedMsg)
	if !ok || msg2.Seq == 0 {
		t.Fatalf("expected non-zero Seq on FeedLoadedMsg from loadFeedCmd, got %+v", msg2)
	}
	msg1, ok := cmd1().(FeedLoadedMsg)
	if !ok || msg1.Seq >= msg2.Seq {
		t.Fatalf("expected msg1.Seq < msg2.Seq, got %d vs %d", msg1.Seq, msg2.Seq)
	}

	// Stale msg1 arrives while Seq 2 is in flight -> must be dropped and keep Syncing=true!
	s, _ = s.Update(msg1)
	if len(s.Feeds[model.TabHome]) > 0 && s.Feeds[model.TabHome][0].ID == "guest000001" {
		t.Fatal("stale FeedLoadedMsg overwrote feed with guest videos")
	}
	if !s.Syncing {
		t.Fatal("stale FeedLoadedMsg prematurely cleared Syncing")
	}

	// Current msg2 arrives -> accepted
	s, _ = s.Update(msg2)
	if len(s.Feeds[model.TabHome]) != 1 || s.Feeds[model.TabHome][0].ID != "auth0000001" {
		t.Fatalf("expected auth0000001 loaded, got %+v", s.Feeds[model.TabHome])
	}

	// Synthetic Seq==0 message in unit tests must still be accepted unconditionally
	synth := []model.Video{{ID: "synth000001", Title: "Synthetic Test Feed"}}
	s, _ = s.Update(FeedLoadedMsg{Tab: model.TabHome, Videos: synth})
	if len(s.Feeds[model.TabHome]) != 1 || s.Feeds[model.TabHome][0].ID != "synth000001" {
		t.Fatalf("expected synthetic Seq==0 FeedLoadedMsg accepted unconditionally, got %+v", s.Feeds[model.TabHome])
	}
}

type batchEnqueueSpyEngine struct {
	*player.FakeEngine
	mu      sync.Mutex
	batches [][]model.Video
}

func (b *batchEnqueueSpyEngine) EnqueueBatch(ctx context.Context, videos []model.Video) error {
	b.mu.Lock()
	cp := append([]model.Video(nil), videos...)
	b.batches = append(b.batches, cp)
	b.mu.Unlock()
	for _, v := range videos {
		_ = b.Enqueue(ctx, v)
	}
	return nil
}

func TestPlayPlaylistTrackBatchEnqueuerEliminatesDuplicateQueue(t *testing.T) {
	spy := &batchEnqueueSpyEngine{FakeEngine: player.NewFakeEngine()}
	s := NewState(Dependencies{Engine: spy})
	defer s.Close()

	s.View = ViewPlaylist
	s.Queue = []model.Video{{ID: "staleQueue1", Title: "Old Stale Queued Song"}}
	s.PlaylistVideos = []model.Video{
		{ID: "plTrack0001", Title: "Track 1"},
		{ID: "plTrack0002", Title: "Track 2"},
		{ID: "plTrack0003", Title: "Track 3"},
	}
	s.PlaylistIdx = 0

	var cmd tea.Cmd
	s, cmd = s.PlayPlaylistTrack("auto")
	if len(s.Queue) != 0 {
		t.Fatalf("expected s.Queue cleared and NOT duplicated when Engine implements batchEnqueuer, got %+v", s.Queue)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)

	spy.mu.Lock()
	batches := len(spy.batches)
	var batchLen int
	if batches > 0 {
		batchLen = len(spy.batches[0])
	}
	spy.mu.Unlock()
	if batches != 1 || batchLen != 2 {
		t.Fatalf("expected 1 EnqueueBatch call with 2 follow-up tracks, got batches=%d len=%d", batches, batchLen)
	}
}

func TestDetailsPanelHitRelatedScrollOffset(t *testing.T) {
	s, _, eng, _ := newTestState()
	defer s.Close()
	s.Width, s.Height = 120, 24 // docked details panel with small areaH -> visItems <= 4
	s.ShowDetails = true
	s.DetailsTab = 2
	related := make([]model.Video, 8)
	for i := range related {
		related[i] = model.Video{
			ID:       fmt.Sprintf("relVid0000%d", i),
			Title:    fmt.Sprintf("Related %d", i),
			Channel:  "Chan",
			Duration: "03:00",
		}
	}
	s.Details.Related = related
	s.DetailsRelatedIdx = 6 // scrolled down so start > 0

	px, ty, pw, ph := s.DetailsSideWindow()
	if pw <= 0 {
		t.Fatal("expected docked DetailsSideWindow at 120x24")
	}
	areaH := max(1, max(1, ph-2)-3)
	visItems := max(1, areaH/3)
	start := s.DetailsRelatedIdx - visItems + 1
	// Last visible slot (row index visItems-1) corresponds to s.DetailsRelatedIdx == 6!
	lastSlotY := (ty + 3) + (visItems-1)*3
	inside, _, _, _, _, relIdx := s.detailsPanelHit(px+4, lastSlotY)
	if !inside || relIdx != 6 {
		t.Fatalf("detailsPanelHit at scrolled last visible row (start=%d vis=%d) got inside=%v relIdx=%d, want 6", start, visItems, inside, relIdx)
	}
	_ = eng
}

type djQueueSpyEngine struct {
	*player.FakeEngine
	mu           sync.Mutex
	moves        [][2]int
	shuffles     int
	enqueuedNext []model.Video
	playlist     []player.PlaylistItem
}

func (d *djQueueSpyEngine) Playlist(_ context.Context) ([]player.PlaylistItem, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]player.PlaylistItem(nil), d.playlist...), nil
}

func (d *djQueueSpyEngine) PlayPlaylistIndex(_ context.Context, _ int) error   { return nil }
func (d *djQueueSpyEngine) RemovePlaylistIndex(_ context.Context, _ int) error { return nil }
func (d *djQueueSpyEngine) ClearPlaylist(_ context.Context) error              { return nil }

func (d *djQueueSpyEngine) MovePlaylistIndex(_ context.Context, fromIdx, toIdx int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.moves = append(d.moves, [2]int{fromIdx, toIdx})
	return nil
}

func (d *djQueueSpyEngine) ShufflePlaylist(_ context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.shuffles++
	return nil
}

func (d *djQueueSpyEngine) EnqueueNext(_ context.Context, v model.Video) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enqueuedNext = append(d.enqueuedNext, v)
	return nil
}

type stubPlaylistStore struct {
	mu    sync.Mutex
	lists []store.UserPlaylist
}

func (p *stubPlaylistStore) List() ([]store.UserPlaylist, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]store.UserPlaylist(nil), p.lists...), nil
}

func (p *stubPlaylistStore) Get(id string) (store.UserPlaylist, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pl := range p.lists {
		if pl.ID == id {
			return pl, true, nil
		}
	}
	return store.UserPlaylist{}, false, nil
}

func (p *stubPlaylistStore) Create(name string) (store.UserPlaylist, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pl := store.UserPlaylist{
		ID:   fmt.Sprintf("pl-%d", len(p.lists)+1),
		Name: name,
	}
	p.lists = append(p.lists, pl)
	return pl, nil
}

func (p *stubPlaylistStore) Delete(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, pl := range p.lists {
		if pl.ID == id {
			p.lists = append(p.lists[:i], p.lists[i+1:]...)
			return nil
		}
	}
	return nil
}

func (p *stubPlaylistStore) ToggleVideo(playlistID string, v model.Video) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.lists {
		if p.lists[i].ID == playlistID {
			for j, existing := range p.lists[i].Videos {
				if existing.ID == v.ID {
					p.lists[i].Videos = append(p.lists[i].Videos[:j], p.lists[i].Videos[j+1:]...)
					return false, nil
				}
			}
			p.lists[i].Videos = append(p.lists[i].Videos, v)
			return true, nil
		}
	}
	return false, errors.New("playlist not found")
}

func (p *stubPlaylistStore) RemoveVideo(playlistID, videoID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.lists {
		if p.lists[i].ID == playlistID {
			for j, existing := range p.lists[i].Videos {
				if existing.ID == videoID {
					p.lists[i].Videos = append(p.lists[i].Videos[:j], p.lists[i].Videos[j+1:]...)
					return nil
				}
			}
		}
	}
	return nil
}

func TestDJQueueControls(t *testing.T) {
	spy := &djQueueSpyEngine{
		FakeEngine: player.NewFakeEngine(),
		playlist: []player.PlaylistItem{
			{Index: 0, VideoID: "vid01", Title: "Track B", Artist: "Artist B"},
			{Index: 1, VideoID: "vid02", Title: "Track A", Artist: "Artist A"},
		},
	}
	plStore := &stubPlaylistStore{}
	s := NewState(Dependencies{Engine: spy, Playlists: plStore})
	defer s.Close()
	s.Width, s.Height = 120, 36
	s.PlayerStatus.IsRunning = true
	s.Feeds[model.TabHome] = []model.Video{
		{ID: "vid01", Title: "Go Concurrency", Channel: "GoDev", Duration: "12:00"},
		{ID: "vid02", Title: "Bubble Tea", Channel: "Charm", Duration: "08:30"},
	}

	// Shift+U enqueues selected video next via nextEnqueuer and prepends to s.Queue
	s.Queue = []model.Video{{ID: "existing1", Title: "Already Queued"}}
	s.SelectedIdx = 1
	var cmd tea.Cmd
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	if len(s.Queue) != 2 || s.Queue[0].ID != "vid02" {
		t.Fatalf("expected vid02 prepended to s.Queue, got %+v", s.Queue)
	}
	if s.Toast == "" {
		t.Fatal("expected toast after EnqueueNextSelected")
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	spy.mu.Lock()
	gotNext := append([]model.Video(nil), spy.enqueuedNext...)
	spy.mu.Unlock()
	if len(gotNext) != 1 || gotNext[0].ID != "vid02" {
		t.Fatalf("expected EnqueueNext called with vid02, got %+v", gotNext)
	}

	// Queue drawer open: J moves down, K moves up, S shuffles, E saves local playlist
	s.ShowQueue = true
	s.MPVPlaylist = []player.PlaylistItem{
		{Index: 0, VideoID: "dQw4w9WgXcQ", Title: "First Track", Artist: "Artist 1", Current: true},
		{Index: 1, VideoID: "9bZkp7q19f0", Title: "Second Track", Artist: "Artist 2"},
		{Index: 2, VideoID: "dQw4w9WgXcQ", Title: "Duplicate Track", Artist: "Artist 1"},
	}
	s.QueueIdx = 0

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'J'}})
	if s.QueueIdx != 1 || s.MPVPlaylist[1].Title != "First Track" || s.MPVPlaylist[0].Title != "Second Track" {
		t.Fatalf("expected J to swap 0<->1 and set QueueIdx=1, got idx=%d list=%+v", s.QueueIdx, s.MPVPlaylist)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)

	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'K'}})
	if s.QueueIdx != 0 || s.MPVPlaylist[0].Title != "First Track" {
		t.Fatalf("expected K to swap 1<->0 and set QueueIdx=0, got idx=%d list=%+v", s.QueueIdx, s.MPVPlaylist)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)

	spy.mu.Lock()
	moves := append([][2]int(nil), spy.moves...)
	spy.mu.Unlock()
	if len(moves) != 2 || moves[0] != [2]int{0, 1} || moves[1] != [2]int{1, 0} {
		t.Fatalf("expected MovePlaylistIndex calls [0,1] then [1,0], got %+v", moves)
	}

	// S shuffles queue and reloads playlist
	s, cmd = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	if s.Toast == "" {
		t.Fatal("expected toast after ShuffleQueue")
	}
	msgs := collectNonTickMsgs(cmd, 100*time.Millisecond)
	spy.mu.Lock()
	shuffles := spy.shuffles
	spy.mu.Unlock()
	if shuffles != 1 {
		t.Fatalf("expected 1 ShufflePlaylist call, got %d", shuffles)
	}
	foundReload := false
	for _, m := range msgs {
		if _, ok := m.(QueueLoadedMsg); ok {
			foundReload = true
		}
	}
	if !foundReload {
		t.Fatalf("expected QueueLoadedMsg reload after ShuffleQueue, got %+v", msgs)
	}

	// E saves queue as local playlist
	s.Toast = ""
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'E'}})
	lists, _ := plStore.List()
	if len(lists) != 1 {
		t.Fatalf("expected 1 saved local playlist, got %d", len(lists))
	}
	if !strings.HasPrefix(lists[0].Name, "Mix ") {
		t.Fatalf("expected playlist name starting with 'Mix ', got %q", lists[0].Name)
	}
	if len(lists[0].Videos) != 2 {
		t.Fatalf("expected 2 deduplicated videos saved from queue, got %+v", lists[0].Videos)
	}
	if s.Toast == "" {
		t.Fatal("expected toast after SaveQueueAsLocalPlaylist")
	}

	// Command palette exposes enqueue_next and save_queue_playlist
	allCmds := s.AllPaletteCommands()
	var hasPlayNext, hasSaveQueue bool
	for _, pc := range allCmds {
		if pc.ID == "enqueue_next" && pc.Label == "Play next" {
			hasPlayNext = true
		}
		if pc.ID == "save_queue_playlist" && pc.Label == "Save queue as playlist" {
			hasSaveQueue = true
		}
	}
	if !hasPlayNext || !hasSaveQueue {
		t.Fatalf("missing palette commands: hasPlayNext=%v hasSaveQueue=%v", hasPlayNext, hasSaveQueue)
	}

	// Fallback EnqueueNext when engine does not implement nextEnqueuer
	basicEng := player.NewFakeEngine()
	s2 := NewState(Dependencies{Engine: basicEng})
	defer s2.Close()
	s2.Feeds[model.TabHome] = []model.Video{{ID: "vid99", Title: "Fallback Track"}}
	s2.Queue = []model.Video{{ID: "vid00", Title: "Older Track"}}
	s2, cmd = s2.EnqueueNextSelected()
	if len(s2.Queue) != 2 || s2.Queue[0].ID != "vid99" {
		t.Fatalf("expected vid99 prepended on fallback, got %+v", s2.Queue)
	}
	_ = collectNonTickMsgs(cmd, 100*time.Millisecond)
	if len(basicEng.Calls()) == 0 {
		t.Fatal("expected fallback Enqueue call on basic engine")
	}
}

func TestInstantLocalFuzzyFilter(t *testing.T) {
	s, _, _, _ := newTestState()
	defer s.Close()
	s.Feeds[model.TabHome] = []model.Video{
		{ID: "vid01", Title: "Soda Stereo - De Musica Ligera", Channel: "Soda Oficial", Duration: "05:18"},
		{ID: "vid02", Title: "Go Concurrency Patterns", Channel: "GopherCon", Duration: "42:10"},
		{ID: "vid03", Title: "Pink Floyd - Time Live", Channel: "Pink Floyd", Duration: "07:05"},
	}
	s.SelectedIdx = 2
	s.Focus = FocusSidebar

	// Ctrl+F activates filter and focuses main
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	if !s.LibraryFilterActive || s.Focus != FocusMain {
		t.Fatalf("expected LibraryFilterActive=true Focus=FocusMain, got active=%v focus=%v", s.LibraryFilterActive, s.Focus)
	}

	// Type multi-token filter matching Title + Channel case-insensitively
	for _, r := range "soda oficial" {
		if r == ' ' {
			s, _ = s.Update(tea.KeyMsg{Type: tea.KeySpace})
		} else {
			s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
	if s.LibraryFilter != "soda oficial" {
		t.Fatalf("LibraryFilter = %q, want %q", s.LibraryFilter, "soda oficial")
	}
	if s.SelectedIdx != 0 {
		t.Fatalf("expected SelectedIdx reset to 0, got %d", s.SelectedIdx)
	}
	vis := s.VisibleItems()
	if len(vis) != 1 || vis[0].ID != "vid01" {
		t.Fatalf("expected filtered VisibleItems=[vid01], got %+v", vis)
	}

	// Enter commits filter while keeping it applied
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if s.LibraryFilterActive {
		t.Fatal("expected LibraryFilterActive=false after Enter")
	}
	if len(s.VisibleItems()) != 1 {
		t.Fatalf("expected filter to remain applied after Enter, got %d items", len(s.VisibleItems()))
	}

	// Esc while filter is applied clears it and restores all items
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.LibraryFilter != "" || len(s.VisibleItems()) != 3 {
		t.Fatalf("expected Esc to clear LibraryFilter and restore 3 items, got filter=%q len=%d", s.LibraryFilter, len(s.VisibleItems()))
	}

	// Re-open with Ctrl+F, type, backspace, ctrl+u, then Esc clears & closes
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	for _, r := range "pink" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if s.LibraryFilter != "pin" {
		t.Fatalf("expected 'pin' after backspace, got %q", s.LibraryFilter)
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if s.LibraryFilter != "" || !s.LibraryFilterActive {
		t.Fatalf("expected ctrl+u to clear text while staying active, got filter=%q active=%v", s.LibraryFilter, s.LibraryFilterActive)
	}
	for _, r := range "go" {
		s, _ = s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	s, _ = s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if s.LibraryFilterActive || s.LibraryFilter != "" || len(s.VisibleItems()) != 3 {
		t.Fatalf("expected Esc while active to clear & deactivate, got active=%v filter=%q len=%d", s.LibraryFilterActive, s.LibraryFilter, len(s.VisibleItems()))
	}
}

type fakeHomeChipsCatalog struct {
	*catalog.FakeCatalog
	chips         []catalog.HomeChip
	chipFeeds     map[string][]model.Video
	searchResults []model.Video
	searchCalled  []string
}

func (f *fakeHomeChipsCatalog) HomeChips() []catalog.HomeChip { return f.chips }
func (f *fakeHomeChipsCatalog) FeedByChip(_ context.Context, token string) ([]model.Video, error) {
	return f.chipFeeds[token], nil
}
func (f *fakeHomeChipsCatalog) Search(_ context.Context, query string) ([]model.Video, error) {
	f.searchCalled = append(f.searchCalled, query)
	return f.searchResults, nil
}

func TestCuratedHomeChipsRemoteMatchFallbackAndConfig(t *testing.T) {
	baseCat := catalog.NewFakeCatalog()
	hc := &fakeHomeChipsCatalog{
		FakeCatalog:   baseCat,
		searchResults: []model.Video{{ID: "linuxVid01", Title: "Arch Linux Neovim", Channel: "Dev"}},
		chips: []catalog.HomeChip{
			{Label: "Noticias", Token: "tok-news-garbage"},
			{Label: "Software Development", Token: "tok-software"},
			{Label: "Podcasts", Token: "tok-podcasts-garbage"},
			{Label: "Gaming", Token: "tok-gaming"},
		},
		chipFeeds: map[string][]model.Video{
			"tok-software": {{ID: "swVid01", Title: "Clean Go Architecture", Channel: "Senior"}},
		},
	}

	s := NewState(Dependencies{Catalog: hc})
	defer s.Close()
	s.RemoteHomeChips = hc.chips

	chips := s.ActiveHomeChips()
	if len(chips) != 3+len(DefaultCuratedHomeTopics) {
		t.Fatalf("len(ActiveHomeChips) = %d, want %d", len(chips), 3+len(DefaultCuratedHomeTopics))
	}
	for _, c := range chips {
		if c.Label == "Noticias" || c.Label == "Podcasts" {
			t.Fatalf("noisy remote chip %q leaked into curated Home chips", c.Label)
		}
	}
	// Software (index 3) binds to real YouTube token; Linux (index 5) falls back to curated Search query.
	if chips[3].Label != "Software" || chips[3].Token != "tok-software" {
		t.Fatalf("chip[3] = %+v, want Software bound to tok-software", chips[3])
	}
	if chips[5].Label != "Linux" || chips[5].Token != "" || chips[5].Query == "" {
		t.Fatalf("chip[5] = %+v, want Linux with curated fallback Query", chips[5])
	}

	// Clicking Software uses real YouTube FeedByChip token.
	s.HomeChip = 3
	cmd := s.maybeFetchLiveChip()
	if cmd == nil {
		t.Fatal("expected cmd for Software chip")
	}
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if vis := s.VisibleItems(); len(vis) != 1 || vis[0].ID != "swVid01" {
		t.Fatalf("Software chip VisibleItems = %+v, want [swVid01]", vis)
	}

	// Clicking Linux falls back to curated Search query when YT didn't supply a native chip.
	s.HomeChip = 5
	cmd = s.maybeFetchLiveChip()
	if cmd == nil {
		t.Fatal("expected fallback search cmd for Linux chip")
	}
	for _, m := range collectNonTickMsgs(cmd, 80*time.Millisecond) {
		s, _ = s.Update(m)
	}
	if vis := s.VisibleItems(); len(vis) != 1 || vis[0].ID != "linuxVid01" {
		t.Fatalf("Linux chip VisibleItems = %+v, want [linuxVid01]", vis)
	}
	if len(hc.searchCalled) != 1 || !strings.Contains(hc.searchCalled[0], "linux") {
		t.Fatalf("expected curated linux query, got %v", hc.searchCalled)
	}

	// Custom InitialHomeChips (YT_HOME_CHIPS) overrides default curated list cleanly.
	sCustom := NewState(Dependencies{InitialHomeChips: []string{"Rust", "Linux"}})
	defer sCustom.Close()
	customChips := sCustom.ActiveHomeChips()
	if len(customChips) != 5 || customChips[3].Label != "Rust" || customChips[4].Label != "Linux" {
		t.Fatalf("custom ActiveHomeChips = %+v, want [Todo En vivo No vistos Rust Linux]", customChips)
	}
}
