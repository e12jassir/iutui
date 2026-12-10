package player

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestAudioDiskCache_DownloadLookupAndLRUEviction(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/webm")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := NewAudioDiskCache(dir, 1)
	cache.maxBytes = 9000 // fits at most 2 files of 4096 bytes
	cache.maxFileBytes = 6000
	defer cache.Close()

	// 1. Download track 1 and verify Lookup returns .webm path.
	cache.CacheAsync(context.Background(), "track000001", srv.URL+"/1")
	var p1 string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := cache.Lookup("track000001"); ok {
			p1 = p
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if p1 == "" || filepath.Ext(p1) != ".webm" {
		t.Fatalf("expected cached .webm file for track000001, got %q", p1)
	}

	// Make track 1 older than track 2, then download track 2 and track 3 -> track 1 must be evicted.
	oldTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(p1, oldTime, oldTime)

	cache.CacheAsync(context.Background(), "track000002", srv.URL+"/2")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := cache.Lookup("track000002"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cache.CacheAsync(context.Background(), "track000003", srv.URL+"/3")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := cache.Lookup("track000003"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if _, ok := cache.Lookup("track000001"); ok {
		t.Fatal("expected oldest track000001 to be evicted under LRU cap")
	}
	if _, ok := cache.Lookup("track000002"); !ok {
		t.Fatal("expected track000002 to remain cached")
	}
	if _, ok := cache.Lookup("track000003"); !ok {
		t.Fatal("expected track000003 to remain cached")
	}
}

func TestAudioDiskCache_SkipsOversizedFileAndRejectsTraversal(t *testing.T) {
	bigPayload := bytes.Repeat([]byte("B"), 8192)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mp4")
		_, _ = w.Write(bigPayload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := NewAudioDiskCache(dir, 1)
	cache.maxFileBytes = 4096 // smaller than 8192 payload
	defer cache.Close()

	cache.CacheAsync(context.Background(), "oversized01", srv.URL+"/big")
	cache.Close()

	if _, ok := cache.Lookup("oversized01"); ok {
		t.Fatal("expected oversized track (> maxFileBytes) not to be cached")
	}
	if _, ok := cache.Lookup("../escape"); ok {
		t.Fatal("expected path traversal ID to be rejected")
	}
}

func TestPlaylistDiskCache_PersistAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "playlists.json")
	c1 := NewPlaylistDiskCache(path)
	c1.Put("https://www.youtube.com/playlist?list=PL123", []string{"vid00000001", "vid00000002"})

	c2 := NewPlaylistDiskCache(path)
	got, ok := c2.Get("https://www.youtube.com/playlist?list=PL123")
	if !ok || !slices.Equal(got, []string{"vid00000001", "vid00000002"}) {
		t.Fatalf("reloaded playlist cache = (%v, %v), want [vid00000001 vid00000002]", got, ok)
	}
}

func TestStreamResolver_DiskCachePersistsAndReloadsUnexpired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "streams.json")

	r1 := NewStreamResolver("yt-dlp", 480)
	r1.SetDiskCachePath(path)
	r1.mu.Lock()
	r1.audioCache["song0000001"] = ResolvedStream{
		AudioURL:  "https://cdn.example.com/song1.m4a",
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}
	r1.audioCache["expired0001"] = ResolvedStream{
		AudioURL:  "https://cdn.example.com/old.m4a",
		ExpiresAt: time.Now().Add(-5 * time.Minute),
	}
	r1.cache["vid00000001"] = ResolvedStream{
		VideoURL:  "https://cdn.example.com/vid1.mp4",
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}
	r1.mu.Unlock()
	r1.persistDiskCache()

	r2 := NewStreamResolver("yt-dlp", 480)
	r2.SetDiskCachePath(path)

	if st, ok := r2.GetCachedForMode("song0000001", true); !ok || st.AudioURL != "https://cdn.example.com/song1.m4a" {
		t.Fatalf("expected persisted audio URL reloaded, got (%+v, %v)", st, ok)
	}
	if _, ok := r2.GetCachedForMode("expired0001", true); ok {
		t.Fatal("expected expired entry not to be reloaded")
	}
	if st, ok := r2.GetCachedForMode("vid00000001", false); !ok || st.VideoURL != "https://cdn.example.com/vid1.mp4" {
		t.Fatalf("expected persisted video URL reloaded for matching quality, got (%+v, %v)", st, ok)
	}
}

func TestAudioDiskCache_RejectsHLSPlaylists(t *testing.T) {
	m3u8Body := append([]byte("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:VOD\n"), bytes.Repeat([]byte("#EXTINF:5.0,\nhttps://cdn.example.com/seg.ts\n"), 60)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/octet" {
			w.Header().Set("Content-Type", "application/octet-stream")
		} else {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		}
		_, _ = w.Write(m3u8Body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := NewAudioDiskCache(dir, 10)
	defer cache.Close()
	_ = cache.downloadAndStore(context.Background(), "hlsTrack001", srv.URL+"/index.m3u8")
	_ = cache.downloadAndStore(context.Background(), "hlsTrack002", srv.URL+"/octet")

	if p, ok := cache.Lookup("hlsTrack001"); ok {
		t.Fatalf("AudioDiskCache must never persist HLS .m3u8 playlist as permanent audio file, got %q", p)
	}
	if p, ok := cache.Lookup("hlsTrack002"); ok {
		t.Fatalf("AudioDiskCache must reject #EXTM3U payloads even with generic Content-Type, got %q", p)
	}
}
