package player

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultAudioCacheMaxMB   = 250
	defaultAudioMaxFileBytes = 25 * 1024 * 1024 // 25 MiB per track prevents long podcasts from evicting music
	minAudioCacheFileBytes   = 1024
	playlistCacheTTL         = 6 * time.Hour
	maxPlaylistCacheEntries  = 100
)

var audioCacheExtensions = []string{".m4a", ".webm", ".opus", ".mp4", ".ogg", ".mp3"}

// AudioDiskCache stores recently played audio streams on disk under a strict LRU byte cap
// so repeated tracks and playlists open instantaneously without growing unbounded.
type AudioDiskCache struct {
	dir          string
	maxBytes     int64
	maxFileBytes int64
	httpClient   *http.Client

	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{}
	wg     sync.WaitGroup

	mu       sync.Mutex
	inFlight map[string]bool
	closed   bool
}

// NewAudioDiskCache creates a bounded LRU audio cache inside dir.
// When dir is empty or maxMB <= 0, nil is returned (caching disabled).
func NewAudioDiskCache(dir string, maxMB int) *AudioDiskCache {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || maxMB <= 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &AudioDiskCache{
		dir:          trimmed,
		maxBytes:     int64(maxMB) * 1024 * 1024,
		maxFileBytes: defaultAudioMaxFileBytes,
		httpClient: &http.Client{
			Timeout: 45 * time.Second,
		},
		ctx:      ctx,
		cancel:   cancel,
		sem:      make(chan struct{}, 1),
		inFlight: make(map[string]bool),
	}
}

func isHLSPlaylistURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "/hls_playlist/") || strings.Contains(lower, "/hls_variant/") {
		return true
	}
	if u, err := url.Parse(lower); err == nil {
		if strings.HasSuffix(u.Path, ".m3u8") || strings.HasSuffix(u.Path, ".m3u") {
			return true
		}
		mime := u.Query().Get("mime")
		if strings.Contains(mime, "mpegurl") {
			return true
		}
	}
	return strings.HasSuffix(lower, ".m3u8") || strings.HasSuffix(lower, ".m3u")
}

func isHLSContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	return strings.Contains(ct, "mpegurl") || strings.Contains(ct, "x-mpegurl")
}

func hasHLSHeader(prefix []byte) bool {
	trimmed := bytes.TrimSpace(prefix)
	return bytes.HasPrefix(trimmed, []byte("#EXTM3U"))
}

// Lookup returns the cached local audio file path for videoID if present and valid,
// updating its modification time to keep frequently played tracks fresh in the LRU.
func (c *AudioDiskCache) Lookup(videoID string) (string, bool) {
	if c == nil || c.maxBytes <= 0 {
		return "", false
	}
	vid := sanitizeCacheVideoID(videoID)
	if vid == "" {
		return "", false
	}
	for _, ext := range audioCacheExtensions {
		p := filepath.Join(c.dir, vid+ext)
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() < minAudioCacheFileBytes {
			continue
		}
		if f, ferr := os.Open(p); ferr == nil {
			var hdr [16]byte
			n, _ := f.Read(hdr[:])
			_ = f.Close()
			if hasHLSHeader(hdr[:n]) {
				_ = os.Remove(p)
				continue
			}
		}
		now := time.Now()
		_ = os.Chtimes(p, now, now)
		return p, true
	}
	return "", false
}

// CacheAsync downloads streamURL for videoID in the background (1 concurrent worker)
// and enforces the LRU byte cap after saving.
func (c *AudioDiskCache) CacheAsync(parentCtx context.Context, videoID, streamURL string) {
	if c == nil || c.maxBytes <= 0 {
		return
	}
	vid := sanitizeCacheVideoID(videoID)
	rawURL := strings.TrimSpace(streamURL)
	if vid == "" || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://")) || isHLSPlaylistURL(rawURL) {
		return
	}
	if _, ok := c.Lookup(vid); ok {
		return
	}

	c.mu.Lock()
	if c.closed || c.inFlight[vid] {
		c.mu.Unlock()
		return
	}
	c.inFlight[vid] = true
	c.wg.Add(1)
	c.mu.Unlock()

	go func() {
		defer c.wg.Done()
		defer func() {
			c.mu.Lock()
			delete(c.inFlight, vid)
			c.mu.Unlock()
		}()

		ctx := c.ctx
		var cancel context.CancelFunc
		if parentCtx != nil && parentCtx != context.Background() && parentCtx != context.TODO() {
			ctx, cancel = context.WithCancel(c.ctx)
			stop := context.AfterFunc(parentCtx, cancel)
			defer stop()
			defer cancel()
		}

		select {
		case c.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-c.sem }()

		if _, ok := c.Lookup(vid); ok {
			return
		}
		_ = c.downloadAndStore(ctx, vid, rawURL)
	}()
}

// Close cancels pending background downloads and waits for them to exit.
func (c *AudioDiskCache) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.wg.Wait()
}

func (c *AudioDiskCache) downloadAndStore(ctx context.Context, vid, rawURL string) error {
	if isHLSPlaylistURL(rawURL) {
		return nil
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if ua := streamClientUserAgent(rawURL); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return io.ErrUnexpectedEOF
	}
	if isHLSContentType(resp.Header.Get("Content-Type")) {
		return nil
	}
	if c.maxFileBytes > 0 && resp.ContentLength > c.maxFileBytes {
		return nil
	}

	br := bufio.NewReaderSize(resp.Body, 32*1024)
	if peek, _ := br.Peek(16); hasHLSHeader(peek) {
		return nil
	}

	ext := detectAudioCacheExt(resp.Header.Get("Content-Type"), rawURL)
	tmpFile, err := os.CreateTemp(c.dir, ".tmp-"+vid+"-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	var r io.Reader = br
	if c.maxFileBytes > 0 {
		r = io.LimitReader(br, c.maxFileBytes+1)
	}
	n, copyErr := io.Copy(tmpFile, r)
	if copyErr != nil || n < minAudioCacheFileBytes || (c.maxFileBytes > 0 && n > c.maxFileBytes) {
		_ = tmpFile.Close()
		return copyErr
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)

	finalPath := filepath.Join(c.dir, vid+ext)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	keepTmp = true
	c.evictLRU()
	return nil
}

func (c *AudioDiskCache) evictLRU() {
	if c == nil || c.maxBytes <= 0 {
		return
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type cachedFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cachedFile
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".tmp-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		files = append(files, cachedFile{
			path:    filepath.Join(c.dir, entry.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	if total <= c.maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= c.maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}

func detectAudioCacheExt(contentType, rawURL string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" {
		if u, err := url.Parse(rawURL); err == nil {
			ct = strings.ToLower(u.Query().Get("mime"))
		}
	}
	switch {
	case strings.Contains(ct, "webm"):
		return ".webm"
	case strings.Contains(ct, "opus"):
		return ".opus"
	case strings.Contains(ct, "ogg"):
		return ".ogg"
	case strings.Contains(ct, "audio/mpeg"), strings.Contains(ct, "mp3"):
		return ".mp3"
	case strings.Contains(ct, "video/mp4"):
		return ".mp4"
	default:
		return ".m4a"
	}
}

func sanitizeCacheVideoID(raw string) string {
	id := strings.TrimSpace(raw)
	if extracted := ExtractYouTubeID(id); extracted != "" {
		id = extracted
	}
	if len(id) < 3 || len(id) > 64 {
		return ""
	}
	for _, r := range id {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !valid {
			return ""
		}
	}
	return id
}

type playlistCacheEntry struct {
	IDs       []string  `json:"ids"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PlaylistDiskCache persists resolved playlist track IDs on disk with bounded size and TTL
// so reopening playlists skips repeated yt-dlp --flat-playlist lookups.
type PlaylistDiskCache struct {
	path string
	ttl  time.Duration

	mu      sync.RWMutex
	entries map[string]playlistCacheEntry
}

// NewPlaylistDiskCache loads or initializes a bounded playlist cache file at path.
func NewPlaylistDiskCache(path string) *PlaylistDiskCache {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil
	}
	c := &PlaylistDiskCache{
		path:    trimmed,
		ttl:     playlistCacheTTL,
		entries: make(map[string]playlistCacheEntry),
	}
	c.load()
	return c
}

func (c *PlaylistDiskCache) load() {
	raw, err := os.ReadFile(c.path)
	if err != nil || len(raw) == 0 {
		return
	}
	var parsed map[string]playlistCacheEntry
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	now := time.Now()
	for k, v := range parsed {
		if len(v.IDs) > 0 && now.Before(v.ExpiresAt) {
			c.entries[k] = v
		}
	}
}

// Get returns cached playlist IDs for key if present and unexpired.
func (c *PlaylistDiskCache) Get(key string) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	k := strings.TrimSpace(key)
	if k == "" {
		return nil, false
	}
	c.mu.RLock()
	entry, ok := c.entries[k]
	c.mu.RUnlock()
	if !ok || len(entry.IDs) == 0 || time.Now().After(entry.ExpiresAt) {
		return nil, false
	}
	return append([]string(nil), entry.IDs...), true
}

// Put stores playlist IDs for key, evicting expired/oldest entries beyond maxPlaylistCacheEntries.
func (c *PlaylistDiskCache) Put(key string, ids []string) {
	if c == nil || len(ids) == 0 {
		return
	}
	k := strings.TrimSpace(key)
	if k == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	c.entries[k] = playlistCacheEntry{
		IDs:       append([]string(nil), ids...),
		ExpiresAt: now.Add(c.ttl),
	}
	for ek, ev := range c.entries {
		if now.After(ev.ExpiresAt) {
			delete(c.entries, ek)
		}
	}
	if len(c.entries) > maxPlaylistCacheEntries {
		type kv struct {
			k   string
			exp time.Time
		}
		all := make([]kv, 0, len(c.entries))
		for ek, ev := range c.entries {
			all = append(all, kv{k: ek, exp: ev.ExpiresAt})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].exp.Before(all[j].exp) })
		for _, item := range all[:len(all)-maxPlaylistCacheEntries] {
			delete(c.entries, item.k)
		}
	}
	snapshot := make(map[string]playlistCacheEntry, len(c.entries))
	for ek, ev := range c.entries {
		snapshot[ek] = ev
	}
	c.mu.Unlock()

	_ = writeJSONAtomic(c.path, snapshot)
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-cache-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	keep = true
	return nil
}
