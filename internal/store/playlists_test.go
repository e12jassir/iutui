package store

import (
	"testing"

	"github.com/e12jassir/iutui/internal/model"
)

func TestPlaylistStoreCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	ps := NewPlaylistStore(dir)

	pl, err := ps.Create("Rock Clásico")
	if err != nil {
		t.Fatalf("Create err: %v", err)
	}
	if pl.Name != "Rock Clásico" || pl.ID == "" {
		t.Fatalf("unexpected created playlist: %+v", pl)
	}

	v1 := model.Video{ID: "vid00000001", Title: "De Música Ligera", Channel: "Soda Stereo"}
	added, err := ps.ToggleVideo(pl.ID, v1)
	if err != nil || !added {
		t.Fatalf("ToggleVideo add = (%v, %v), want (true, nil)", added, err)
	}

	// Reload from disk with fresh instance
	reloaded := NewPlaylistStore(dir)
	got, ok, err := reloaded.Get(pl.ID)
	if err != nil || !ok || len(got.Videos) != 1 || got.Videos[0].ID != v1.ID {
		t.Fatalf("reloaded Get = (%+v, %v, %v)", got, ok, err)
	}

	// Toggle same video removes it
	added, err = reloaded.ToggleVideo(pl.ID, v1)
	if err != nil || added {
		t.Fatalf("ToggleVideo remove = (%v, %v), want (false, nil)", added, err)
	}

	if err := reloaded.Delete(pl.ID); err != nil {
		t.Fatalf("Delete err: %v", err)
	}
	list, err := reloaded.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("List after delete = (%+v, %v), want empty", list, err)
	}
}
