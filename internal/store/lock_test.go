package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/e12jassir/iutui/internal/model"
)

func TestMultiInstancePlaylistAndResumeLocking(t *testing.T) {
	dir := t.TempDir()

	// Two independent PlaylistStore instances (simulating two iutui terminals).
	psA := NewPlaylistStore(dir)
	psB := NewPlaylistStore(dir)

	const perWorker = 8
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < perWorker; i++ {
			if _, err := psA.Create(fmt.Sprintf("Alpha-%d", i)); err != nil {
				t.Errorf("psA.Create(%d): %v", i, err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < perWorker; i++ {
			if _, err := psB.Create(fmt.Sprintf("Beta-%d", i)); err != nil {
				t.Errorf("psB.Create(%d): %v", i, err)
			}
		}
	}()
	wg.Wait()

	// A fresh reader must observe all 16 playlists without any clobbering.
	psReader := NewPlaylistStore(dir)
	lists, err := psReader.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(lists) != perWorker*2 {
		t.Fatalf("got %d playlists, want %d (lost concurrent writes)", len(lists), perWorker*2)
	}

	// Two independent ResumeStore instances writing distinct video IDs concurrently.
	rsA := NewResumeStore(dir)
	rsB := NewResumeStore(dir)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < perWorker; i++ {
			_ = rsA.SavePosition(fmt.Sprintf("vidA_%d", i), float64(15+i), 300)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < perWorker; i++ {
			_ = rsB.SavePosition(fmt.Sprintf("vidB_%d", i), float64(25+i), 300)
		}
	}()
	wg.Wait()

	rsReader := NewResumeStore(dir)
	for i := 0; i < perWorker; i++ {
		if pos, ok := rsReader.GetPosition(fmt.Sprintf("vidA_%d", i)); !ok || pos < 15 {
			t.Fatalf("missing vidA_%d resume entry: ok=%v pos=%v", i, ok, pos)
		}
		if pos, ok := rsReader.GetPosition(fmt.Sprintf("vidB_%d", i)); !ok || pos < 25 {
			t.Fatalf("missing vidB_%d resume entry: ok=%v pos=%v", i, ok, pos)
		}
	}
}

func TestPlaylistExportM3U(t *testing.T) {
	dir := t.TempDir()
	ps := NewPlaylistStore(dir)
	pl, err := ps.Create("Cerati Vivo")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := ps.ToggleVideo(pl.ID, model.Video{ID: "abc12345678", Title: "Crimen", Channel: "Gustavo Cerati"}); err != nil {
		t.Fatalf("ToggleVideo: %v", err)
	}
	if _, err := ps.ToggleVideo(pl.ID, model.Video{ID: "xyz98765432", Title: "Puente", Channel: "Gustavo Cerati"}); err != nil {
		t.Fatalf("ToggleVideo 2: %v", err)
	}

	outPath := filepath.Join(dir, "cerati.m3u")
	if err := ps.ExportM3U(pl.ID, outPath); err != nil {
		t.Fatalf("ExportM3U: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(raw)
	for _, want := range []string{
		"#EXTM3U",
		"#PLAYLIST:Cerati Vivo",
		"#EXTINF:-1,Gustavo Cerati - Crimen",
		"https://www.youtube.com/watch?v=abc12345678",
		"#EXTINF:-1,Gustavo Cerati - Puente",
		"https://www.youtube.com/watch?v=xyz98765432",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q in M3U:\n%s", want, content)
		}
	}
}
