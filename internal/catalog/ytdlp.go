package catalog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
)

// BuildFormat returns a yt-dlp format selector string for the requested
// maximum vertical resolution. Non-positive values select the best available
// video and audio streams.
func BuildFormat(quality int) string {
	if quality <= 0 {
		return "bestvideo+bestaudio/best"
	}
	return fmt.Sprintf("bestvideo[height<=%d]+bestaudio/best[height<=%d]/best", quality, quality)
}

// ErrKind categorizes common yt-dlp failure modes from stderr output.
type ErrKind int

const (
	ErrUnknown ErrKind = iota
	ErrAuth
	ErrForbidden
	ErrNetwork
	ErrRateLimit
)

// String returns a human-readable label for the error kind.
func (k ErrKind) String() string {
	switch k {
	case ErrAuth:
		return "auth"
	case ErrForbidden:
		return "forbidden"
	case ErrNetwork:
		return "network"
	case ErrRateLimit:
		return "rate_limit"
	default:
		return "unknown"
	}
}

// ClassifyErr inspects yt-dlp stderr output and maps it to an ErrKind.
func ClassifyErr(stderr string) ErrKind {
	s := strings.ToLower(stderr)
	if s == "" {
		return ErrUnknown
	}

	switch {
	case containsAny(s, "429", "too many requests", "rate limit", "ratelimit"):
		return ErrRateLimit
	case containsAny(s, "403", "forbidden"):
		return ErrForbidden
	case containsAny(s, "401", "sign in", "login", "cookies", "private video", "members-only", "confirm you're not a bot", "confirm you\u2019re not a bot", "authentication"):
		return ErrAuth
	case containsAny(s, "timed out", "timeout", "connection refused", "connection reset", "no such host", "network is unreachable", "temporary failure in name resolution", "unable to download webpage", "urlopen error", "dial tcp", "ssl"):
		return ErrNetwork
	default:
		return ErrUnknown
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// YTDLPError wraps a failed yt-dlp invocation with its classified ErrKind.
type YTDLPError struct {
	Kind   ErrKind
	Stderr string
	Err    error
}

func (e *YTDLPError) Error() string {
	if e.Stderr != "" {
		return fmt.Sprintf("yt-dlp (%s): %v: %s", e.Kind, e.Err, e.Stderr)
	}
	return fmt.Sprintf("yt-dlp (%s): %v", e.Kind, e.Err)
}

func (e *YTDLPError) Unwrap() error {
	return e.Err
}

type searchCacheEntry struct {
	videos       []model.Video
	continuation string
	fetchedAt    time.Time
}

// YTDLPCatalog implements Catalog by invoking yt-dlp with exec.CommandContext
// and maintaining a stale-while-revalidate file cache in CacheDir.
type YTDLPCatalog struct {
	BinPath          string
	CacheDir         string
	CacheTTL         time.Duration
	Quality          int
	FeedSize         int
	SearchSize       int
	CookieJarPath    string
	ExtraArgs        []string
	OnCookiesStale   func()
	Meta             *MetadataEnricher
	InnerTubeEnabled bool
	SearchEndpoint   string
	BrowseEndpoint   string
	HTTPClient       *http.Client

	searchMu         sync.RWMutex
	searchCache      map[string]searchCacheEntry
	feedMu           sync.Mutex
	feedGeneration   map[model.Tab]uint64
	cfgMu            sync.RWMutex
	cacheDisabled    bool
	musicEndpoint    string
	musicHTTPClient  *http.Client
	homeEndpoint     string
	subsEndpoint     string
	homeHTTPClient   *http.Client
	homeSessionMu    sync.Mutex
	homeSession      homeAuthSession
	accountSession   youtubeAccountSession
	homeChips        []HomeChip
	homeChipsAuthKey string

	wg sync.WaitGroup
}

// SetFeedSize updates the playlist item limit used for HTTP feed fetches.
func (c *YTDLPCatalog) SetFeedSize(n int) {
	if c == nil || n <= 0 {
		return
	}
	c.cfgMu.Lock()
	c.FeedSize = n
	c.cfgMu.Unlock()
}

// FeedSizeLimit returns the configured playlist item limit for feed fetches (default 30).
func (c *YTDLPCatalog) FeedSizeLimit() int {
	return c.feedSize()
}

func (c *YTDLPCatalog) feedSize() int {
	if c == nil {
		return 30
	}
	c.cfgMu.RLock()
	n := c.FeedSize
	c.cfgMu.RUnlock()
	if n <= 0 {
		return 30
	}
	return n
}

// SetSearchSize updates the result limit for ytsearch queries and clears cached search results.
func (c *YTDLPCatalog) SetSearchSize(n int) {
	if c == nil || n <= 0 {
		return
	}
	c.cfgMu.Lock()
	c.SearchSize = n
	c.cfgMu.Unlock()

	c.searchMu.Lock()
	c.searchCache = nil
	c.searchMu.Unlock()
}

func (c *YTDLPCatalog) searchSize() int {
	if c == nil {
		return 20
	}
	c.cfgMu.RLock()
	n := c.SearchSize
	c.cfgMu.RUnlock()
	if n <= 0 {
		return 20
	}
	return n
}

// SetCacheTTL updates feed and search cache lifetime. Passing d <= 0 disables caching live.
func (c *YTDLPCatalog) SetCacheTTL(d time.Duration) {
	if c == nil {
		return
	}
	c.cfgMu.Lock()
	if d <= 0 {
		c.CacheTTL = 0
		c.cacheDisabled = true
	} else {
		c.CacheTTL = d
		c.cacheDisabled = false
	}
	c.cfgMu.Unlock()

	if d <= 0 {
		c.searchMu.Lock()
		c.searchCache = nil
		c.searchMu.Unlock()
	}
}

// CacheTTLDuration returns the configured cache TTL and whether caching was explicitly disabled.
func (c *YTDLPCatalog) CacheTTLDuration() (time.Duration, bool) {
	return c.cacheTTLConfig()
}

func (c *YTDLPCatalog) cacheTTLConfig() (time.Duration, bool) {
	if c == nil {
		return 0, true
	}
	c.cfgMu.RLock()
	ttl := c.CacheTTL
	disabled := c.cacheDisabled
	c.cfgMu.RUnlock()
	return ttl, disabled
}

// SetCookieJar updates the cookie jar path used for authenticated feed and channel requests,
// clearing cached account/home sessions and filter chips and bumping feed generations.
func (c *YTDLPCatalog) SetCookieJar(path string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(path)

	c.cfgMu.Lock()
	c.CookieJarPath = trimmed
	c.cfgMu.Unlock()

	c.homeSessionMu.Lock()
	c.accountSession = youtubeAccountSession{}
	c.homeSession = homeAuthSession{}
	c.homeChips = nil
	c.homeChipsAuthKey = ""
	c.homeSessionMu.Unlock()

	if chipsPath := c.cacheFilePath(homeChipsCacheFile); chipsPath != "" {
		_ = os.Remove(chipsPath)
	}

	c.feedMu.Lock()
	if c.feedGeneration == nil {
		c.feedGeneration = make(map[model.Tab]uint64)
	}
	c.feedGeneration[model.TabHome]++
	c.feedGeneration[model.TabMusic]++
	c.feedGeneration[model.TabSubscriptions]++
	c.feedMu.Unlock()
}

// CookieJar returns the configured cookie jar path in a thread-safe manner.
func (c *YTDLPCatalog) CookieJar() string {
	return c.cookieJarPath()
}

func (c *YTDLPCatalog) cookieJarPath() string {
	if c == nil {
		return ""
	}
	c.cfgMu.RLock()
	p := c.CookieJarPath
	c.cfgMu.RUnlock()
	return p
}

// SetExtraArgs updates additional yt-dlp CLI flags appended to feed, search, and channel requests.
func (c *YTDLPCatalog) SetExtraArgs(args []string) {
	if c == nil {
		return
	}
	var copied []string
	for _, a := range args {
		if s := strings.TrimSpace(a); s != "" {
			copied = append(copied, s)
		}
	}
	c.cfgMu.Lock()
	c.ExtraArgs = copied
	c.cfgMu.Unlock()
}

func (c *YTDLPCatalog) extraArgs() []string {
	if c == nil {
		return nil
	}
	c.cfgMu.RLock()
	var copied []string
	if len(c.ExtraArgs) > 0 {
		copied = make([]string, len(c.ExtraArgs))
		copy(copied, c.ExtraArgs)
	}
	c.cfgMu.RUnlock()
	return copied
}

func (c *YTDLPCatalog) notifyCookiesStale() {
	if c == nil {
		return
	}
	c.cfgMu.RLock()
	cb := c.OnCookiesStale
	c.cfgMu.RUnlock()
	if cb == nil {
		return
	}
	jar := c.cookieJarPath()
	if jar == "" {
		return
	}
	if info, statErr := os.Stat(jar); statErr == nil && !info.IsDir() && info.Size() > 0 {
		cb()
	}
}

// SetQuality updates the preferred max video height for yt-dlp format selection.
func (c *YTDLPCatalog) SetQuality(q int) {
	if c == nil || q < 0 {
		return
	}
	c.cfgMu.Lock()
	c.Quality = q
	c.cfgMu.Unlock()
}

func (c *YTDLPCatalog) quality() int {
	if c == nil {
		return 0
	}
	c.cfgMu.RLock()
	q := c.Quality
	c.cfgMu.RUnlock()
	return q
}

// NewYTDLPCatalog constructs a YTDLPCatalog with the given cache directory,
// cache TTL, and yt-dlp binary path. Empty values use sensible defaults.
func NewYTDLPCatalog(cacheDir string, cacheTTL time.Duration, binPath string) *YTDLPCatalog {
	if binPath == "" {
		binPath = "yt-dlp"
	}
	if cacheTTL <= 0 {
		cacheTTL = 5 * time.Minute
	}
	return &YTDLPCatalog{
		BinPath:  binPath,
		CacheDir: cacheDir,
		CacheTTL: cacheTTL,
		Meta:     NewMetadataEnricher(cacheDir),
	}
}

// EnableInnerTube activates pure-Go InnerTube endpoints for fast search,
// search filters, enriched channel tabs, and YouTube playlist inspection.
func (c *YTDLPCatalog) EnableInnerTube() {
	if c == nil {
		return
	}
	c.cfgMu.Lock()
	c.InnerTubeEnabled = true
	if c.HTTPClient == nil {
		c.HTTPClient = innertube.DefaultClient()
	}
	c.cfgMu.Unlock()
}

func (c *YTDLPCatalog) innerTubeConfig() (enabled bool, searchEP, browseEP string, client *http.Client) {
	if c == nil {
		return false, "", "", nil
	}
	c.cfgMu.RLock()
	enabled = c.InnerTubeEnabled || strings.TrimSpace(c.SearchEndpoint) != "" || strings.TrimSpace(c.BrowseEndpoint) != ""
	searchEP = c.SearchEndpoint
	browseEP = c.BrowseEndpoint
	client = c.HTTPClient
	c.cfgMu.RUnlock()
	return enabled, searchEP, browseEP, client
}

// Wait blocks until any background stale-while-revalidate refresh completes.
func (c *YTDLPCatalog) Wait() {
	c.wg.Wait()
}

// Feed returns videos for tab, serving from the file cache when available and
// triggering background revalidation when cached entries are older than CacheTTL.
func (c *YTDLPCatalog) Feed(ctx context.Context, tab model.Tab) ([]model.Video, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.feedMu.Lock()
	generation := c.feedGeneration[tab]
	c.feedMu.Unlock()

	cacheFile, target, ok := ytdlpTabTarget(tab)
	if !ok {
		return nil, nil
	}

	cachePath := c.cacheFilePath(cacheFile)
	ttl, cacheDisabled := c.cacheTTLConfig()
	wantAuthKey := guestHomeAuthKey
	if tab == model.TabHome {
		wantAuthKey = c.currentHomeAuthKey()
	}
	if cachePath != "" && !cacheDisabled {
		var (
			videos   []model.Video
			modTime  time.Time
			cacheHit bool
		)
		if tab == model.TabHome {
			if env, mtime, err := readHomeCacheFile(cachePath); err == nil && len(env.Videos) > 0 && (env.isLegacy || env.AuthKey == wantAuthKey) {
				c.restoreWarmHomeCache(env, mtime)
				videos = env.Videos
				modTime = mtime
				cacheHit = true
			}
		} else if cached, mtime, err := readCacheFile(cachePath); err == nil && len(cached) > 0 {
			videos = cached
			modTime = mtime
			cacheHit = true
		}

		if cacheHit {
			c.applyCachedMeta(videos)
			if ttl > 0 && time.Since(modTime) <= ttl {
				return videos, nil
			}
			// Stale-while-revalidate: serve cached data immediately and refresh asynchronously.
			c.wg.Add(1)
			go func() {
				defer c.wg.Done()
				bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if fresh, err := c.fetchTabVideos(bgCtx, tab, target); err == nil && len(fresh) > 0 {
					if _, bgDisabled := c.cacheTTLConfig(); !bgDisabled {
						if tab == model.TabHome && c.currentHomeAuthKey() != wantAuthKey {
							return
						}
						env := homeCacheEnvelope{}
						if tab == model.TabHome {
							env = c.buildHomeCacheEnvelope(fresh)
						}
						c.feedMu.Lock()
						if c.feedGeneration[tab] == generation {
							if tab == model.TabHome {
								_ = writeHomeCacheFile(cachePath, env)
							} else {
								_ = writeCacheFile(cachePath, fresh)
							}
						}
						c.feedMu.Unlock()
					}
				}
			}()
			return videos, nil
		}
	}

	videos, err := c.fetchTabVideos(ctx, tab, target)
	if err != nil {
		return nil, err
	}
	c.applyCachedMeta(videos)
	if cachePath != "" && !cacheDisabled && len(videos) > 0 {
		var env homeCacheEnvelope
		if tab == model.TabHome {
			env = c.buildHomeCacheEnvelope(videos)
		}
		c.feedMu.Lock()
		if c.feedGeneration[tab] == generation {
			if tab == model.TabHome {
				_ = writeHomeCacheFile(cachePath, env)
			} else {
				_ = writeCacheFile(cachePath, videos)
			}
		}
		c.feedMu.Unlock()
	}
	return videos, nil
}

// RefreshFeed bypasses cached JSON files, fetches fresh results for tab via
// yt-dlp, writes the updated cache file when non-empty, and returns the videos.
func (c *YTDLPCatalog) RefreshFeed(ctx context.Context, tab model.Tab) ([]model.Video, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cacheFile, target, ok := ytdlpTabTarget(tab)
	if !ok {
		return nil, nil
	}
	c.feedMu.Lock()
	if c.feedGeneration == nil {
		c.feedGeneration = make(map[model.Tab]uint64)
	}
	c.feedGeneration[tab]++
	generation := c.feedGeneration[tab]
	c.feedMu.Unlock()

	videos, err := c.fetchTabVideos(ctx, tab, target)
	if err != nil {
		return nil, err
	}
	c.applyCachedMeta(videos)

	cachePath := c.cacheFilePath(cacheFile)
	_, cacheDisabled := c.cacheTTLConfig()
	if cachePath != "" && !cacheDisabled && len(videos) > 0 {
		var env homeCacheEnvelope
		if tab == model.TabHome {
			env = c.buildHomeCacheEnvelope(videos)
		}
		c.feedMu.Lock()
		if c.feedGeneration[tab] == generation {
			if tab == model.TabHome {
				_ = writeHomeCacheFile(cachePath, env)
			} else {
				_ = writeCacheFile(cachePath, videos)
			}
		}
		c.feedMu.Unlock()
	}
	return videos, nil
}

// Search queries YouTube via pure-Go InnerTube (when enabled) or yt-dlp's ytsearch extractor.
func (c *YTDLPCatalog) Search(ctx context.Context, query string) ([]model.Video, error) {
	if enabled, _, _, _ := c.innerTubeConfig(); enabled {
		page, err := c.SearchFiltered(ctx, query, SearchFilter{}, "es")
		if err != nil {
			return nil, err
		}
		return page.Videos, nil
	}
	return c.searchYTDLP(ctx, query)
}

// SearchFiltered queries YouTube with optional SearchFilter and returns paginated results.
func (c *YTDLPCatalog) SearchFiltered(ctx context.Context, query string, filter SearchFilter, lang string) (SearchPage, error) {
	if err := ctx.Err(); err != nil {
		return SearchPage{}, err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchPage{}, nil
	}

	enabled, searchEP, _, httpClient := c.innerTubeConfig()
	if !enabled {
		if !filter.IsDefault() {
			return SearchPage{}, fmt.Errorf("search filters require InnerTube")
		}
		videos, err := c.searchYTDLP(ctx, query)
		return SearchPage{Videos: videos}, err
	}

	sp := EncodeSearchParams(filter)
	cacheKey := query + "|" + sp + "|" + normalizeInnerTubeLang(lang)
	ttl, cacheDisabled := c.cacheTTLConfig()
	if !cacheDisabled {
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		c.searchMu.RLock()
		if entry, ok := c.searchCache[cacheKey]; ok && time.Since(entry.fetchedAt) <= ttl {
			videos := make([]model.Video, len(entry.videos))
			copy(videos, entry.videos)
			cont := entry.continuation
			c.searchMu.RUnlock()
			c.applyCachedMeta(videos)
			return SearchPage{Videos: videos, Continuation: cont}, nil
		}
		c.searchMu.RUnlock()
	}

	page, err := InnerTubeSearch(ctx, httpClient, searchEP, query, filter, lang)
	if err != nil {
		if ctx.Err() != nil {
			return SearchPage{}, ctx.Err()
		}
		if filter.IsDefault() {
			videos, yErr := c.searchYTDLP(ctx, query)
			if yErr == nil {
				return SearchPage{Videos: videos}, nil
			}
		}
		return SearchPage{}, err
	}
	c.applyCachedMeta(page.Videos)

	if !cacheDisabled && len(page.Videos) > 0 {
		now := time.Now()
		c.searchMu.Lock()
		if c.searchCache == nil {
			c.searchCache = make(map[string]searchCacheEntry)
		}
		for k, entry := range c.searchCache {
			if now.Sub(entry.fetchedAt) > ttl {
				delete(c.searchCache, k)
			}
		}
		copied := make([]model.Video, len(page.Videos))
		copy(copied, page.Videos)
		c.searchCache[cacheKey] = searchCacheEntry{videos: copied, continuation: page.Continuation, fetchedAt: now}
		c.searchMu.Unlock()
	}
	return page, nil
}

// SearchContinue fetches the next page of filtered or standard InnerTube search results.
func (c *YTDLPCatalog) SearchContinue(ctx context.Context, continuation, lang string) (SearchPage, error) {
	_, searchEP, _, httpClient := c.innerTubeConfig()
	page, err := InnerTubeSearchContinue(ctx, httpClient, searchEP, continuation, lang)
	if err != nil {
		return SearchPage{}, err
	}
	c.applyCachedMeta(page.Videos)
	return page, nil
}

// ChannelTab fetches a specific channel tab ("videos", "popular", "live", "playlists")
// plus subscriber count and bio, falling back to yt-dlp when unavailable.
func (c *YTDLPCatalog) ChannelTab(ctx context.Context, v model.Video, tab, lang string) (ChannelPage, error) {
	channelID := strings.TrimSpace(v.ChannelID)
	channelName := strings.TrimSpace(v.Channel)
	if channelID == "" {
		channelID, channelName = inferChannelRef(channelName)
	}
	enabled, _, browseEP, httpClient := c.innerTubeConfig()
	if enabled && isCanonicalYouTubeChannelID(channelID) {
		page, err := FetchChannelTab(ctx, httpClient, browseEP, channelID, tab, lang)
		if err == nil && (len(page.Videos) > 0 || tab != "" && tab != ChannelTabVideos) {
			c.applyCachedMeta(page.Videos)
			return page, nil
		}
		if ctx.Err() != nil {
			return ChannelPage{}, ctx.Err()
		}
		if tab != "" && tab != ChannelTabVideos && err != nil {
			return ChannelPage{}, err
		}
	}
	videos, err := c.ChannelVideos(ctx, model.Video{ChannelID: channelID, Channel: channelName}, 24)
	if err != nil {
		return ChannelPage{}, err
	}
	return ChannelPage{
		ChannelID: channelID,
		Title:     channelName,
		Tab:       ChannelTabVideos,
		Videos:    videos,
	}, nil
}

// ChannelContinue fetches the next page of items for an active channel tab.
func (c *YTDLPCatalog) ChannelContinue(ctx context.Context, continuation, lang string) (ChannelPage, error) {
	_, _, browseEP, httpClient := c.innerTubeConfig()
	page, err := FetchChannelContinue(ctx, httpClient, browseEP, continuation, lang)
	if err != nil {
		return ChannelPage{}, err
	}
	c.applyCachedMeta(page.Videos)
	return page, nil
}

// PlaylistVideos loads tracks for a YouTube playlist ID via InnerTube with yt-dlp fallback.
func (c *YTDLPCatalog) PlaylistVideos(ctx context.Context, playlistID, lang string) (PlaylistPage, error) {
	pid := strings.TrimSpace(playlistID)
	if pid == "" {
		return PlaylistPage{}, fmt.Errorf("empty playlist id")
	}
	enabled, _, browseEP, httpClient := c.innerTubeConfig()
	if enabled {
		page, err := FetchYouTubePlaylist(ctx, httpClient, browseEP, pid, lang)
		if err == nil && len(page.Videos) > 0 {
			c.applyCachedMeta(page.Videos)
			return page, nil
		}
		if ctx.Err() != nil {
			return PlaylistPage{}, ctx.Err()
		}
	}
	videos, err := c.fetchTarget(ctx, "https://www.youtube.com/playlist?list="+pid)
	if err != nil {
		return PlaylistPage{}, err
	}
	c.applyCachedMeta(videos)
	return PlaylistPage{ID: pid, Videos: videos}, nil
}

// PlaylistContinue fetches the next page of tracks for a YouTube playlist.
func (c *YTDLPCatalog) PlaylistContinue(ctx context.Context, continuation, lang string) (PlaylistPage, error) {
	_, _, browseEP, httpClient := c.innerTubeConfig()
	page, err := FetchYouTubePlaylistContinue(ctx, httpClient, browseEP, continuation, lang)
	if err != nil {
		return PlaylistPage{}, err
	}
	c.applyCachedMeta(page.Videos)
	return page, nil
}

func (c *YTDLPCatalog) searchYTDLP(ctx context.Context, query string) ([]model.Video, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	ttl, cacheDisabled := c.cacheTTLConfig()
	if !cacheDisabled {
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		c.searchMu.RLock()
		if entry, ok := c.searchCache[query]; ok && time.Since(entry.fetchedAt) <= ttl {
			videos := make([]model.Video, len(entry.videos))
			copy(videos, entry.videos)
			c.searchMu.RUnlock()
			c.applyCachedMeta(videos)
			return videos, nil
		}
		c.searchMu.RUnlock()
	}

	searchLimit := c.searchSize()
	videos, err := c.fetchTarget(ctx, fmt.Sprintf("ytsearch%d:%s", searchLimit, query))
	if err != nil {
		return nil, err
	}
	c.applyCachedMeta(videos)

	if !cacheDisabled && len(videos) > 0 {
		now := time.Now()
		c.searchMu.Lock()
		if c.searchCache == nil {
			c.searchCache = make(map[string]searchCacheEntry)
		}
		for k, entry := range c.searchCache {
			if now.Sub(entry.fetchedAt) > ttl {
				delete(c.searchCache, k)
			}
		}
		if len(c.searchCache) >= 64 {
			var oldestKey string
			var oldestTime time.Time
			for k, entry := range c.searchCache {
				if oldestKey == "" || entry.fetchedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = entry.fetchedAt
				}
			}
			if oldestKey != "" {
				delete(c.searchCache, oldestKey)
			}
		}
		copied := make([]model.Video, len(videos))
		copy(copied, videos)
		c.searchCache[query] = searchCacheEntry{videos: copied, fetchedAt: now}
		c.searchMu.Unlock()
	}

	return videos, nil
}

// RefreshSearch invalidates any cached results for query and executes a fresh lookup.
func (c *YTDLPCatalog) RefreshSearch(ctx context.Context, query string) ([]model.Video, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	c.searchMu.Lock()
	delete(c.searchCache, q)
	for k := range c.searchCache {
		if strings.HasPrefix(k, q+"|") {
			delete(c.searchCache, k)
		}
	}
	c.searchMu.Unlock()
	return c.Search(ctx, q)
}

func (c *YTDLPCatalog) fetchTarget(ctx context.Context, target string) ([]model.Video, error) {
	args := []string{
		"--flat-playlist",
		"--dump-json",
		"--no-warnings",
		"--ignore-errors",
		"--socket-timeout", "8",
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		args = append(args, "--playlist-end", strconv.Itoa(c.feedSize()))
	}
	if jar := c.cookieJarPath(); jar != "" && !strings.HasPrefix(target, "ytsearch") {
		if info, err := os.Stat(jar); err == nil && !info.IsDir() && info.Size() > 0 {
			args = append(args, "--cookies", jar)
		}
	}
	if qual := c.quality(); qual > 0 {
		args = append(args, "-f", BuildFormat(qual))
	}
	if extra := c.extraArgs(); len(extra) > 0 {
		args = append(args, extra...)
	}
	args = append(args, "--", target)

	out, err := c.runYTDLP(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseYTDLPOutput(out)
}

func (c *YTDLPCatalog) runYTDLP(ctx context.Context, args ...string) ([]byte, error) {
	bin := c.BinPath
	if bin == "" {
		bin = "yt-dlp"
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	platform.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return platform.KillProcessGroup(cmd.Process.Pid)
	}
	cmd.WaitDelay = 100 * time.Millisecond

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		errMsg := strings.TrimSpace(stderr.String())
		return nil, &YTDLPError{
			Kind:   ClassifyErr(errMsg),
			Stderr: errMsg,
			Err:    err,
		}
	}

	return stdout.Bytes(), nil
}

func (c *YTDLPCatalog) cacheFilePath(name string) string {
	dir := c.CacheDir
	if dir == "" {
		xdgCache := os.Getenv("XDG_CACHE_HOME")
		if xdgCache == "" {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return ""
			}
			xdgCache = filepath.Join(home, ".cache")
		}
		dir = filepath.Join(xdgCache, "yt_terminal", "ytdlp")
	}
	return filepath.Join(dir, name)
}

const (
	youtubeMusicDiscoveryURL   = "https://www.youtube.com/channel/UC-9-kyTW8ZkZNDHQJ6FgpwQ"
	youtubeMusicSearchFallback = "ytsearch30:music official video"
	youtubeHomeSearchFallback  = "ytsearch30:youtube trending"
)

// fetchTabVideos fetches target for tab and falls back to public discovery
// when logged-out TabHome or TabMusic returns zero videos without error.
func (c *YTDLPCatalog) fetchTabVideos(ctx context.Context, tab model.Tab, target string) ([]model.Video, error) {
	if tab == model.TabHome && c.cookieJarPath() != "" {
		videos, loggedOut, homeErr := c.fetchYouTubeAuthHome(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if homeErr == nil && len(videos) > 0 {
			return videos, nil
		}
		if loggedOut {
			c.notifyCookiesStale()
		}
	}
	if tab == model.TabSubscriptions && c.cookieJarPath() != "" {
		videos, loggedOut, subsErr := c.fetchYouTubeAuthSubscriptions(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if subsErr == nil && len(videos) > 0 {
			return videos, nil
		}
		if loggedOut {
			c.notifyCookiesStale()
		}
	}
	if tab == model.TabMusic && c.cookieJarPath() != "" {
		videos, loggedOut, musicErr := c.fetchYTMusicHome(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if musicErr == nil && len(videos) > 0 {
			return videos, nil
		}
		if loggedOut {
			c.notifyCookiesStale()
		}
	}

	videos, err := c.fetchTarget(ctx, target)
	if err == nil && len(videos) == 0 && ctx.Err() == nil {
		if tab == model.TabHome || tab == model.TabSubscriptions {
			c.notifyCookiesStale()
		}
		switch tab {
		case model.TabHome:
			videos, err = c.fetchTarget(ctx, youtubeMusicDiscoveryURL)
			if err == nil && len(videos) == 0 && ctx.Err() == nil {
				return c.fetchTarget(ctx, youtubeHomeSearchFallback)
			}
			return videos, err
		case model.TabMusic:
			return c.fetchTarget(ctx, youtubeMusicSearchFallback)
		}
	}
	return videos, err
}

func ytdlpTabTarget(tab model.Tab) (cacheFile, target string, ok bool) {
	switch tab {
	case model.TabHome:
		return "feed_home.json", "https://www.youtube.com", true
	case model.TabMusic:
		return "feed_music.json", youtubeMusicDiscoveryURL, true
	case model.TabSubscriptions:
		return "feed_subs.json", "https://www.youtube.com/feed/subscriptions", true
	default:
		return "", "", false
	}
}

func readHomeCacheFile(path string) (homeCacheEnvelope, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return homeCacheEnvelope{}, time.Time{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return homeCacheEnvelope{}, time.Time{}, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return homeCacheEnvelope{}, time.Time{}, errors.New("empty cache file")
	}
	if trimmed[0] == '[' {
		var videos []model.Video
		if err := json.Unmarshal(trimmed, &videos); err != nil {
			return homeCacheEnvelope{}, time.Time{}, err
		}
		return homeCacheEnvelope{Videos: videos, isLegacy: true}, info.ModTime(), nil
	}
	var env homeCacheEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return homeCacheEnvelope{}, time.Time{}, err
	}
	return env, info.ModTime(), nil
}

func readCacheFile(path string) ([]model.Video, time.Time, error) {
	env, modTime, err := readHomeCacheFile(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	return env.Videos, modTime, nil
}

func (c *YTDLPCatalog) writeTabCacheFile(tab model.Tab, path string, videos []model.Video) error {
	if tab == model.TabHome {
		return writeHomeCacheFile(path, c.buildHomeCacheEnvelope(videos))
	}
	return writeCacheFile(path, videos)
}

func writeHomeCacheFile(path string, env homeCacheEnvelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return writeAtomicCacheBytes(path, data)
}

func writeCacheFile(path string, videos []model.Video) error {
	data, err := json.Marshal(videos)
	if err != nil {
		return err
	}
	return writeAtomicCacheBytes(path, data)
}

func writeAtomicCacheBytes(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ytdlp-cache-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

type ytdlpJSONEntry struct {
	ID               string  `json:"id"`
	Title            string  `json:"title"`
	Channel          string  `json:"channel"`
	ChannelID        string  `json:"channel_id"`
	Uploader         string  `json:"uploader"`
	DurationString   string  `json:"duration_string"`
	Duration         float64 `json:"duration"`
	ViewCount        int64   `json:"view_count"`
	UploadDate       string  `json:"upload_date"`
	Timestamp        int64   `json:"timestamp"`
	ReleaseTimestamp int64   `json:"release_timestamp"`
	LiveStatus       string  `json:"live_status"`
	IsLive           bool    `json:"is_live"`
	Thumbnail        string  `json:"thumbnail"`
}

type ytdlpPlaylist struct {
	Entries []ytdlpJSONEntry `json:"entries"`
}

func parseYTDLPOutput(data []byte) ([]model.Video, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}

	if trimmed[0] == '{' {
		var pl ytdlpPlaylist
		if err := json.Unmarshal(trimmed, &pl); err == nil && len(pl.Entries) > 0 {
			videos := make([]model.Video, 0, len(pl.Entries))
			for _, e := range pl.Entries {
				if v, ok := entryToVideo(e); ok {
					videos = append(videos, v)
				}
			}
			return videos, nil
		}

		var videos []model.Video
		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 || line[0] != '{' {
				continue
			}
			var e ytdlpJSONEntry
			if err := json.Unmarshal(line, &e); err == nil {
				if v, ok := entryToVideo(e); ok {
					videos = append(videos, v)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		if len(videos) > 0 {
			return videos, nil
		}
	}

	videos, err := ParseTSV(bytes.NewReader(trimmed))
	if err != nil {
		return nil, err
	}
	return videos, nil
}

func entryToVideo(e ytdlpJSONEntry) (model.Video, bool) {
	id := strings.TrimSpace(e.ID)
	if isInvalidID(id) {
		return model.Video{}, false
	}

	channel := strings.TrimSpace(e.Channel)
	if channel == "" {
		channel = strings.TrimSpace(e.Uploader)
	}
	if channel == "" {
		channel = "YouTube"
	}

	dur := strings.TrimSpace(e.DurationString)
	if dur == "" && e.Duration > 0 {
		dur = formatDurationSeconds(int(e.Duration))
	}

	var views string
	if e.ViewCount > 0 {
		views = strconv.FormatInt(e.ViewCount, 10)
	}

	published := formatEntryDate(e.UploadDate, e.Timestamp, e.ReleaseTimestamp)

	return normalizeVideo(model.Video{
		ID:        id,
		Title:     strings.TrimSpace(e.Title),
		Channel:   channel,
		ChannelID: strings.TrimSpace(e.ChannelID),
		Duration:  dur,
		Views:     views,
		Published: published,
		IsLive:    e.IsLive || e.LiveStatus == "is_live",
		Thumbnail: strings.TrimSpace(e.Thumbnail),
	}), true
}

func formatEntryDate(uploadDate string, ts, releaseTS int64) string {
	d := strings.TrimSpace(uploadDate)
	if len(d) == 8 {
		if _, err := time.Parse("20060102", d); err == nil {
			return d[0:4] + "-" + d[4:6] + "-" + d[6:8]
		}
	}
	unixTS := ts
	if unixTS <= 0 {
		unixTS = releaseTS
	}
	if unixTS > 0 {
		return time.Unix(unixTS, 0).UTC().Format("2006-01-02")
	}
	return ""
}

func formatDurationSeconds(total int) string {
	if total <= 0 {
		return ""
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// applyCachedMeta populates missing Views/Published fields from c.Meta without network I/O.
func (c *YTDLPCatalog) applyCachedMeta(videos []model.Video) {
	if c == nil || c.Meta == nil {
		return
	}
	c.Meta.ApplyCached(videos)
}

// EnrichMetadata fetches missing view counts and publish dates for video IDs.
func (c *YTDLPCatalog) EnrichMetadata(ctx context.Context, ids []string) (map[string]VideoMeta, error) {
	if c == nil || c.Meta == nil {
		return nil, nil
	}
	return c.Meta.Enrich(ctx, ids)
}

// IsErrKind reports whether err is or wraps a YTDLPError of kind k.
func IsErrKind(err error, k ErrKind) bool {
	var ye *YTDLPError
	if errors.As(err, &ye) {
		return ye.Kind == k
	}
	return false
}
