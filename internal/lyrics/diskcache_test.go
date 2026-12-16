package lyrics

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func countJSONCacheFiles(t *testing.T, cacheRoot string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(cacheRoot, lyricsDiskCacheSubdir))
	if err != nil {
		t.Fatalf("ReadDir error: %v", err)
	}
	n := 0
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".json") {
			n++
		}
	}
	return n
}

func TestDiskCache_ThrottledPruningAndLRUEviction(t *testing.T) {
	dir := t.TempDir()
	lyricsDir := filepath.Join(dir, lyricsDiskCacheSubdir)
	if err := os.MkdirAll(lyricsDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	c := NewClient()
	c.CacheDir = dir
	sample := TrackLyrics{
		TrackName:  "Track",
		ArtistName: "Artist",
		Source:     SourceLRCLib,
		Synced:     []Line{{Time: 1.0, Text: "Hello"}},
	}

	// Seed 405 files with staggered mtimes so LRU order is deterministic.
	baseTime := time.Now().Add(-2 * time.Hour)
	hotKey := "seed-key-010"
	victimKey := "seed-key-011"

	for i := 0; i < maxLyricsDiskFiles+5; i++ {
		k := fmt.Sprintf("seed-key-%03d", i)
		p := c.diskCachePath(k)
		raw := []byte(`{"version":1,"savedAt":1700000000,"lyrics":{"Synced":[{"Time":1,"EndTime":0,"Text":"Line"}],"Plain":null,"TrackName":"T","ArtistName":"A","Source":"lrclib"}}`)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
		ts := baseTime.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s): %v", p, err)
		}
	}

	// Write #1 MUST run pruneLocked() immediately, trimming 406 -> 400 (evicting seed 000..005).
	c.saveDiskCache("fresh-write-01", sample, 200)
	if got := countJSONCacheFiles(t, dir); got != maxLyricsDiskFiles {
		t.Fatalf("after 1st write: file count = %d, want %d", got, maxLyricsDiskFiles)
	}

	// Touch hotKey (seed-key-010, otherwise among the next oldest) via loadDiskCache so its mtime becomes fresh.
	if _, _, ok := c.loadDiskCache(hotKey); !ok {
		t.Fatalf("expected %s to exist after 1st prune", hotKey)
	}

	// Writes #2..#32 MUST be throttled (no prune syscall storm on every write).
	c.saveDiskCache("fresh-write-02", sample, 200)
	if got := countJSONCacheFiles(t, dir); got != maxLyricsDiskFiles+1 {
		t.Fatalf("after 2nd write (throttled): file count = %d, want %d (pruning ran unthrottled!)", got, maxLyricsDiskFiles+1)
	}
	for w := 3; w <= 32; w++ {
		c.saveDiskCache(fmt.Sprintf("fresh-write-%02d", w), sample, 200)
	}
	if got := countJSONCacheFiles(t, dir); got != maxLyricsDiskFiles+31 {
		t.Fatalf("after 32nd write (still throttled): file count = %d, want %d", got, maxLyricsDiskFiles+31)
	}

	// Write #33 (32nd write after the 1st write) MUST trigger pruneLocked() back down to maxLyricsDiskFiles.
	c.saveDiskCache("fresh-write-33", sample, 200)
	if got := countJSONCacheFiles(t, dir); got != maxLyricsDiskFiles {
		t.Fatalf("after 33rd write (scheduled prune): file count = %d, want %d", got, maxLyricsDiskFiles)
	}

	// Recently read hotKey must survive LRU eviction, while older untouched victimKey must be evicted.
	if _, _, ok := c.loadDiskCache(hotKey); !ok {
		t.Fatalf("expected recently read %q to survive LRU eviction", hotKey)
	}
	if _, err := os.Stat(c.diskCachePath(victimKey)); !os.IsNotExist(err) {
		t.Fatalf("expected untouched old %q to be evicted, stat err=%v", victimKey, err)
	}
}

func TestDiskCache_ConcurrentGetSetAndExpiryRace(t *testing.T) {
	dir := t.TempDir()
	c := NewClient()
	c.CacheDir = dir

	sample := TrackLyrics{
		TrackName:  "Concurrent Song",
		ArtistName: "Concurrent Band",
		Source:     SourceLRCLib,
		Synced:     []Line{{Time: 2.5, Text: "Concurrent verse"}},
	}

	// Pre-seed an expired file and a corrupt file to exercise concurrent os.Remove paths under -race.
	expiredKey := "shared-key-0"
	corruptKey := "shared-key-1"
	if err := os.MkdirAll(filepath.Join(dir, lyricsDiskCacheSubdir), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	expiredPath := c.diskCachePath(expiredKey)
	if err := os.WriteFile(expiredPath, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatalf("WriteFile expired: %v", err)
	}
	old := time.Now().Add(-(lyricsDiskTTL + time.Hour))
	_ = os.Chtimes(expiredPath, old, old)

	if err := os.WriteFile(c.diskCachePath(corruptKey), []byte(`{corrupt-json`), 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}

	const workers = 24
	const opsPerWorker = 20
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < opsPerWorker; j++ {
				key := fmt.Sprintf("shared-key-%d", (id+j)%8)
				if (id+j)%2 == 0 {
					c.saveDiskCache(key, sample, 215.0)
				} else {
					if got, dur, ok := c.loadDiskCache(key); ok {
						if len(got.Synced) != 1 || got.Synced[0].Text != "Concurrent verse" || dur != 215.0 {
							t.Errorf("corrupted concurrent read for %s: %+v dur=%v", key, got, dur)
						}
					}
				}
			}
		}(w)
	}
	wg.Wait()

	// Verify no orphaned .tmp files remain after concurrent atomic renames.
	entries, err := os.ReadDir(filepath.Join(dir, lyricsDiskCacheSubdir))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".tmp") {
			t.Fatalf("leftover temp file after concurrent writes: %s", ent.Name())
		}
	}
}
