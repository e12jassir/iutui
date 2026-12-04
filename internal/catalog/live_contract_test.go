//go:build live

package catalog

import (
	"context"
	"testing"
	"time"
)

// Live contract tests verify real YouTube InnerTube responses before releases.
// Run manually via: go test -tags live -v ./internal/catalog -run TestLiveInnerTube
func TestLiveInnerTubeContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sp, err := InnerTubeSearch(ctx, nil, "", "soda stereo de musica ligera", SearchFilter{Type: "video"}, "es")
	if err != nil {
		t.Fatalf("InnerTubeSearch failed: %v", err)
	}
	if len(sp.Videos) == 0 {
		t.Fatal("expected at least 1 live search result")
	}

	vid := sp.Videos[0].ID
	dc := NewDetailsClient()
	det, err := dc.FetchDetails(ctx, vid, "es")
	if err != nil {
		t.Fatalf("FetchDetails(%s) failed: %v", vid, err)
	}
	if det.Title == "" {
		t.Fatalf("expected non-empty title for %s", vid)
	}
	if len(det.Related) == 0 {
		t.Fatalf("expected related videos for %s", vid)
	}
	if det.CommentsToken != "" {
		cp, err := dc.FetchComments(ctx, det.CommentsToken, "es")
		if err != nil {
			t.Fatalf("FetchComments(%s) failed: %v", vid, err)
		}
		if len(cp.Comments) == 0 {
			t.Logf("warning: 0 comments returned for %s (comments might be disabled)", vid)
		}
	}
}
