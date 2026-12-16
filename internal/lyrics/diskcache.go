package lyrics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	lyricsDiskCacheSubdir = "lyrics"
	maxLyricsDiskFiles    = 400
	lyricsDiskTTL         = 30 * 24 * time.Hour
	pruneEveryNWrites     = 32
)

type diskCachePayload struct {
	Version  int         `json:"version"`
	SavedAt  int64       `json:"savedAt"`
	VideoDur float64     `json:"videoDur,omitempty"`
	Lyrics   TrackLyrics `json:"lyrics"`
}

type diskCache struct {
	mu     sync.Mutex
	dir    string
	writes uint32
}

func (c *Client) diskCachePath(key string) string {
	if c == nil {
		return ""
	}
	dir := strings.TrimSpace(c.CacheDir)
	if dir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:12]) + ".json"
	return filepath.Join(dir, lyricsDiskCacheSubdir, name)
}

func (c *Client) loadDiskCache(key string) (TrackLyrics, float64, bool) {
	path := c.diskCachePath(key)
	if path == "" {
		return TrackLyrics{}, 0, false
	}
	return c.disk.get(path)
}

func (c *Client) saveDiskCache(key string, tl TrackLyrics, videoDur float64) {
	if len(tl.Synced) == 0 && len(tl.Plain) == 0 {
		return
	}
	path := c.diskCachePath(key)
	if path == "" {
		return
	}
	c.disk.set(path, tl, videoDur)
}

func (d *diskCache) get(path string) (TrackLyrics, float64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	info, err := os.Stat(path)
	if err != nil {
		return TrackLyrics{}, 0, false
	}
	if time.Since(info.ModTime()) > lyricsDiskTTL {
		_ = os.Remove(path)
		return TrackLyrics{}, 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return TrackLyrics{}, 0, false
	}
	var payload diskCachePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		_ = os.Remove(path)
		return TrackLyrics{}, 0, false
	}
	if payload.Version != 1 || (len(payload.Lyrics.Synced) == 0 && len(payload.Lyrics.Plain) == 0) {
		return TrackLyrics{}, 0, false
	}
	// Touch mtime for LRU freshness under lock.
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	return cloneTrackLyrics(payload.Lyrics), payload.VideoDur, true
}

func (d *diskCache) set(path string, tl TrackLyrics, videoDur float64) {
	data, err := json.Marshal(diskCachePayload{
		Version:  1,
		SavedAt:  time.Now().Unix(),
		VideoDur: videoDur,
		Lyrics:   cloneTrackLyrics(tl),
	})
	if err != nil {
		return
	}

	dir := filepath.Dir(path)
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.dir != dir {
		d.dir = dir
		d.writes = 0
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".lrc-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return
	}

	d.writes++
	if d.writes == 1 || (d.writes-1)%pruneEveryNWrites == 0 {
		d.pruneLocked(dir, maxLyricsDiskFiles)
	}
}

func (d *diskCache) pruneLocked(dir string, maxFiles int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxFiles {
		return
	}
	type fileStamp struct {
		path  string
		mtime time.Time
	}
	files := make([]fileStamp, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		files = append(files, fileStamp{
			path:  filepath.Join(dir, ent.Name()),
			mtime: info.ModTime(),
		})
	}
	if len(files) <= maxFiles {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].mtime.Equal(files[j].mtime) {
			return files[i].path < files[j].path
		}
		return files[i].mtime.Before(files[j].mtime)
	})
	toRemove := len(files) - maxFiles
	for i := 0; i < toRemove; i++ {
		_ = os.Remove(files[i].path)
	}
}
