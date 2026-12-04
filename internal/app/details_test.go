package app

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

type fakeDetailsProvider struct {
	details catalog.VideoDetails
	page1   catalog.CommentsPage
	page2   catalog.CommentsPage
}

func (f *fakeDetailsProvider) FetchDetails(_ context.Context, videoID, _ string) (catalog.VideoDetails, error) {
	d := f.details
	d.VideoID = videoID
	return d, nil
}

func (f *fakeDetailsProvider) FetchComments(_ context.Context, cont, _ string) (catalog.CommentsPage, error) {
	if cont == "TOK2" {
		return f.page2, nil
	}
	return f.page1, nil
}

func TestOpenDetailsCommentsTabsAndTimestampSeek(t *testing.T) {
	prov := &fakeDetailsProvider{
		details: catalog.VideoDetails{
			Title:         "Demo Video",
			Channel:       "Demo Channel",
			Subscribers:   "100K",
			Views:         "50K",
			Likes:         "2K",
			Description:   "00:00 Intro\n01:30 Main Topic",
			CommentsToken: "TOK1",
			Timestamps: []catalog.VideoTimestamp{
				{Seconds: 0, Label: "00:00", Title: "Intro"},
				{Seconds: 90, Label: "01:30", Title: "Main Topic"},
			},
			Related: []model.Video{
				{ID: "rel12345678", Title: "Related Track", Channel: "RelCh", Duration: "03:45"},
			},
		},
		page1: catalog.CommentsPage{
			TotalCount: "2 comentarios",
			NextToken:  "TOK2",
			SortTokens: map[string]string{"top": "TOK1", "newest": "TOK_NEW"},
			Comments: []catalog.Comment{
				{ID: "c1", Author: "@uno", Text: "Primer comentario", IsPinned: true},
			},
		},
		page2: catalog.CommentsPage{
			Comments: []catalog.Comment{
				{ID: "c2", Author: "@dos", Text: "Segundo comentario"},
			},
		},
	}

	eng := player.NewFakeEngine()
	s := NewState(Dependencies{Engine: eng, Details: prov})
	defer s.Close()
	s.SetLangPref("es")
	s.Width = 156
	s.Height = 45
	s.Feeds[model.TabHome] = []model.Video{
		{ID: "vid12345678", Title: "Demo Video", Channel: "Demo Channel", Duration: "05:00"},
	}

	next, cmd := s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if !next.ShowDetails || next.DetailsSideWidth() == 0 {
		t.Fatalf("expected docked details panel to open on wide terminal")
	}
	if cmd == nil {
		t.Fatal("expected details fetch cmd")
	}
	// Run batch/fetch command synchronously
	runBatchCmds(t, next, cmd)
	if next.Details.Likes != "2K" || len(next.Details.Timestamps) != 2 {
		t.Fatalf("details not populated: %+v", next.Details)
	}
	if len(next.Comments) != 1 || next.Comments[0].Author != "@uno" {
		t.Fatalf("expected auto-prefetched comment 1, got %+v", next.Comments)
	}

	// Switch to Comments tab and load page 2 via 'N'
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if next.DetailsTab != 1 {
		t.Fatalf("DetailsTab = %d, want 1", next.DetailsTab)
	}
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("N")})
	runBatchCmds(t, next, cmd)
	if len(next.Comments) != 2 || next.Comments[1].ID != "c2" {
		t.Fatalf("expected paginated comments [c1, c2], got %+v", next.Comments)
	}

	// Switch back to Info tab, select 2nd timestamp, press Enter to PlayFrom 90s
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if next.DetailsTimestampIdx != 1 {
		t.Fatalf("DetailsTimestampIdx = %d, want 1", next.DetailsTimestampIdx)
	}
	next, cmd = next.Update(tea.KeyMsg{Type: tea.KeyEnter})
	runBatchCmds(t, next, cmd)
	foundPlayFrom := false
	for _, c := range eng.Calls() {
		if c.Method == "PlayFrom" && c.Delta == 90 {
			foundPlayFrom = true
			break
		}
	}
	if !foundPlayFrom {
		t.Fatalf("expected PlayFrom at 90s in calls: %+v", eng.Calls())
	}
}

func runBatchCmds(t *testing.T, s *State, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			runBatchCmds(t, s, sub)
		}
		return
	}
	if _, isAnim := msg.(AnimTickMsg); isAnim {
		return
	}
	_, nextCmd := s.Update(msg)
	if nextCmd != nil {
		runBatchCmds(t, s, nextCmd)
	}
}
