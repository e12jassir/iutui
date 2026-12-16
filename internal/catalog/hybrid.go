package catalog

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

// HybridCatalog prioritizes native Go YTDLPCatalog for remote feeds and search
// (with stale-while-revalidate JSON caching) and falls back to BashCatalog for
// local-only tabs (History, Downloads), legacy TSV caches, or yt-dlp errors.
// When SubscriptionsProvider is set, TabSubscriptions falls back to (or runs in
// guest mode via) concurrent YouTube Atom RSS feeds without requiring cookies.
type HybridCatalog struct {
	Feeds                 *BashCatalog
	Direct                *YTDLPCatalog
	SubscriptionsProvider func(context.Context) ([]string, error)
	LocalMusicProvider    func(context.Context) (LocalMusicData, error)
	HomeSignalsProvider   func(context.Context) (HomeSignals, error)
	LocalMusicBaseURL     string
	HomeNextURL           string
	HomeSearchURL         string
	InnerTubeClient       *http.Client
	RSSClient             *http.Client
	DisableCookieAuthSubs bool

	homeRotation  atomic.Uint64
	musicRotation atomic.Uint64
	cfgMu         sync.RWMutex
}

// SetDisableCookieAuthSubs updates whether cookie-authenticated subscriptions
// fetching is bypassed in favor of guest Atom RSS feeds.
func (h *HybridCatalog) SetDisableCookieAuthSubs(disable bool) {
	if h == nil {
		return
	}
	h.cfgMu.Lock()
	h.DisableCookieAuthSubs = disable
	h.cfgMu.Unlock()
}

func (h *HybridCatalog) disableCookieAuthSubs() bool {
	if h == nil {
		return false
	}
	h.cfgMu.RLock()
	d := h.DisableCookieAuthSubs
	h.cfgMu.RUnlock()
	return d
}

// NewHybridCatalog creates a HybridCatalog pairing native Go yt-dlp catalog access
// with BashCatalog fallback for local tabs and legacy TSV caches.
func NewHybridCatalog(feeds *BashCatalog, direct *YTDLPCatalog) *HybridCatalog {
	return &HybridCatalog{
		Feeds:  feeds,
		Direct: direct,
	}
}

// Feed loads remote tabs (Home, Music, Subscriptions) via native Go YTDLPCatalog
// first and falls back to guest RSS subscriptions (when SubscriptionsProvider is
// configured) or BashCatalog on error, empty result, or local-only tabs.
func (h *HybridCatalog) Feed(ctx context.Context, tab model.Tab) ([]model.Video, error) {
	return h.loadFeed(ctx, tab, false)
}

// RefreshFeed bypasses caches and fetches fresh results via YTDLPCatalog first,
// falling back to guest RSS subscriptions (when SubscriptionsProvider is configured)
// or BashCatalog on error, empty result, or local-only tabs.
func (h *HybridCatalog) RefreshFeed(ctx context.Context, tab model.Tab) ([]model.Video, error) {
	return h.loadFeed(ctx, tab, true)
}

func (h *HybridCatalog) loadFeed(ctx context.Context, tab model.Tab, refresh bool) ([]model.Video, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h == nil {
		return nil, nil
	}

	if tab == model.TabSubscriptions && h.SubscriptionsProvider != nil {
		return h.subscriptionsFeed(ctx, refresh)
	}
	if tab == model.TabMusic {
		return h.musicFeed(ctx, refresh)
	}
	if tab == model.TabHome && h.HomeSignalsProvider != nil {
		return h.homeFeed(ctx, refresh)
	}

	var directErr error
	_, _, directSupported := ytdlpTabTarget(tab)
	if directSupported && h.Direct != nil {
		videos, err := h.directFeed(ctx, tab, refresh)
		if err == nil && len(videos) > 0 {
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		directErr = err
	}

	return h.fallbackBashFeed(ctx, tab, refresh, directErr)
}

// HasValidAuthCookies reports whether cookie-authenticated YouTube requests are
// enabled and backed by a cookie jar with valid SAPISID authentication cookies.
func (h *HybridCatalog) HasValidAuthCookies() bool {
	return h != nil && !h.disableCookieAuthSubs() && h.Direct != nil && h.Direct.HasValidAuthCookies()
}

func (h *HybridCatalog) homeFeed(ctx context.Context, refresh bool) ([]model.Video, error) {
	// Priority 1: When authenticated YouTube cookies are active (and not disabled in Settings),
	// sync the user's real YouTube Home feed (tech, gaming, subscriptions, true YT algorithm)
	// instead of overriding Home with local iutui music history.
	if h.HasValidAuthCookies() {
		rawVideos, err := h.directFeed(ctx, model.TabHome, refresh)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && len(rawVideos) > 0 {
			return rawVideos, nil
		}
	}

	offset := 0
	if refresh {
		offset = int(h.homeRotation.Add(1))
	}

	videos, handled, recErr := h.buildSmartHome(ctx, refresh, offset, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if handled && recErr == nil && len(videos) > 0 {
		if h.Direct != nil {
			h.Direct.applyCachedMeta(videos)
		}
		return videos, nil
	}

	var directErr error
	if h.Direct != nil {
		rawVideos, err := h.directFeed(ctx, model.TabHome, refresh)
		if err == nil && len(rawVideos) > 0 {
			clean := filterCleanHomeVideos(rawVideos)
			if len(clean) > 0 {
				return clean, nil
			}
			return rawVideos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		directErr = err
	}
	if directErr == nil {
		directErr = recErr
	}
	return h.fallbackBashFeed(ctx, model.TabHome, refresh, directErr)
}

func (h *HybridCatalog) buildSmartHome(ctx context.Context, refresh bool, seedOffset int, excludeIDs map[string]bool) ([]model.Video, bool, error) {
	if h.HomeSignalsProvider == nil {
		return nil, false, nil
	}
	signals, err := h.HomeSignalsProvider(ctx)
	if err != nil {
		return nil, false, err
	}
	signals.SeedOffset = seedOffset
	signals.ExcludeIDs = excludeIDs

	var cacheDir string
	var cacheTTL time.Duration
	feedSize := 36
	var extra []model.Video
	if h.Direct != nil {
		cacheDir = h.Direct.CacheDir
		if ttl, disabled := h.Direct.CacheTTLDuration(); !disabled {
			cacheTTL = ttl
		}
		feedSize = h.Direct.FeedSizeLimit()
		if cacheDir != "" {
			if env, _, readErr := readHomeCacheFile(filepath.Join(cacheDir, "feed_home.json")); readErr == nil && len(env.Videos) > 0 && (env.isLegacy || env.AuthKey == "" || env.AuthKey == guestHomeAuthKey) {
				extra = filterCleanHomeVideos(env.Videos)
			}
		}
	}

	return BuildPersonalizedHomeFeed(ctx, signals, HomeRecommenderOptions{
		CacheDir:        cacheDir,
		CacheTTL:        cacheTTL,
		Refresh:         refresh,
		FeedSize:        feedSize,
		HTTPClient:      h.InnerTubeClient,
		RSSClient:       h.RSSClient,
		NextEndpointURL: h.HomeNextURL,
		SearchURL:       h.HomeSearchURL,
		ExtraCandidates: extra,
	})
}

func filterCleanHomeVideos(videos []model.Video) []model.Video {
	out := make([]model.Video, 0, len(videos))
	seen := make(map[string]bool, len(videos))
	for _, v := range videos {
		if seen[v.ID] || IsSlopOrLowQualityVideo(v) {
			continue
		}
		seen[v.ID] = true
		out = append(out, v)
	}
	return out
}

// FeedMore fetches an additional rotated page of personalized recommendations
// for TabHome or TabMusic, excluding any video IDs already visible in the grid.
func (h *HybridCatalog) FeedMore(ctx context.Context, tab model.Tab, excludeIDs []string) ([]model.Video, error) {
	if h == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ex := make(map[string]bool, len(excludeIDs))
	for _, id := range excludeIDs {
		if id != "" {
			ex[id] = true
		}
	}
	switch tab {
	case model.TabHome:
		if h.HasValidAuthCookies() {
			more, authHandled, err := h.Direct.feedMoreAuthHome(ctx, ex)
			if err != nil {
				return nil, err
			}
			if authHandled {
				if len(more) > 0 {
					h.Direct.applyCachedMeta(more)
				}
				return more, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		offset := int(h.homeRotation.Add(1))
		videos, handled, err := h.buildSmartHome(ctx, true, offset, ex)
		if err != nil {
			return nil, err
		}
		if handled && len(videos) > 0 && h.Direct != nil {
			h.Direct.applyCachedMeta(videos)
		}
		return videos, nil
	case model.TabMusic:
		offset := int(h.musicRotation.Add(1))
		videos, handled, err := h.buildLocalMusicPage(ctx, true, offset, ex)
		if err != nil {
			return nil, err
		}
		if handled && len(videos) > 0 && h.Direct != nil {
			h.Direct.applyCachedMeta(videos)
		}
		return videos, nil
	default:
		return nil, nil
	}
}

func (h *HybridCatalog) musicFeed(ctx context.Context, refresh bool) ([]model.Video, error) {
	if h.Direct != nil && hasValidCookieFile(h.Direct.CookieJar()) {
		directVideos, directErr := h.directFeed(ctx, model.TabMusic, refresh)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if h.LocalMusicProvider != nil {
			localVideos, handled, localErr := h.buildLocalMusic(ctx, refresh)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if directErr == nil && len(directVideos) > 0 {
				if handled && localErr == nil && len(localVideos) > 0 {
					h.Direct.applyCachedMeta(localVideos)
					return interleaveMusicFeeds(directVideos, localVideos, h.Direct.FeedSizeLimit()), nil
				}
				return directVideos, nil
			}
			if handled && localErr == nil && len(localVideos) > 0 {
				h.Direct.applyCachedMeta(localVideos)
				return localVideos, nil
			}
		} else if directErr == nil && len(directVideos) > 0 {
			return directVideos, nil
		}

		return h.fallbackBashFeed(ctx, model.TabMusic, refresh, directErr)
	}

	if h.LocalMusicProvider != nil {
		if localVideos, handled, localErr := h.buildLocalMusic(ctx, refresh); handled && localErr == nil && len(localVideos) > 0 {
			if h.Direct != nil {
				h.Direct.applyCachedMeta(localVideos)
			}
			return localVideos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}

	var directErr error
	if h.Direct != nil {
		videos, err := h.directFeed(ctx, model.TabMusic, refresh)
		if err == nil && len(videos) > 0 {
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		directErr = err
	}

	return h.fallbackBashFeed(ctx, model.TabMusic, refresh, directErr)
}

func (h *HybridCatalog) buildLocalMusic(ctx context.Context, refresh bool) ([]model.Video, bool, error) {
	offset := 0
	if refresh {
		offset = int(h.musicRotation.Add(1))
	}
	return h.buildLocalMusicPage(ctx, refresh, offset, nil)
}

func (h *HybridCatalog) buildLocalMusicPage(ctx context.Context, refresh bool, seedOffset int, excludeIDs map[string]bool) ([]model.Video, bool, error) {
	if h.LocalMusicProvider == nil {
		return nil, false, nil
	}
	data, err := h.LocalMusicProvider(ctx)
	if err != nil {
		return nil, false, err
	}
	var cacheDir string
	var cacheTTL time.Duration
	feedSize := 30
	if h.Direct != nil {
		cacheDir = h.Direct.CacheDir
		if ttl, disabled := h.Direct.CacheTTLDuration(); !disabled {
			cacheTTL = ttl
		}
		feedSize = h.Direct.FeedSizeLimit()
	}
	return BuildLocalMusicFeedPage(ctx, data, cacheDir, cacheTTL, refresh, feedSize, h.RSSClient, h.LocalMusicBaseURL, seedOffset, excludeIDs)
}

func interleaveMusicFeeds(primary, local []model.Video, limit int) []model.Video {
	if limit <= 0 {
		limit = len(primary) + len(local)
	}
	seen := make(map[string]struct{}, len(primary)+len(local))
	out := make([]model.Video, 0, min(limit, len(primary)+len(local)))

	nextUnique := func(list []model.Video, idx *int) (model.Video, bool) {
		for *idx < len(list) {
			v := list[*idx]
			*idx++
			if v.ID == "" {
				continue
			}
			if _, dup := seen[v.ID]; dup {
				continue
			}
			seen[v.ID] = struct{}{}
			return v, true
		}
		return model.Video{}, false
	}

	pi, li := 0, 0
	for len(out) < limit {
		takeLocal := len(out)%3 == 2
		if takeLocal {
			if v, ok := nextUnique(local, &li); ok {
				out = append(out, v)
				continue
			}
			if v, ok := nextUnique(primary, &pi); ok {
				out = append(out, v)
				continue
			}
			break
		}
		if v, ok := nextUnique(primary, &pi); ok {
			out = append(out, v)
			continue
		}
		if v, ok := nextUnique(local, &li); ok {
			out = append(out, v)
			continue
		}
		break
	}
	return out
}

func (h *HybridCatalog) subscriptionsFeed(ctx context.Context, refresh bool) ([]model.Video, error) {
	var directErr error
	if !h.disableCookieAuthSubs() && h.Direct != nil && hasValidCookieFile(h.Direct.CookieJar()) {
		videos, err := h.directFeed(ctx, model.TabSubscriptions, refresh)
		if err == nil && len(videos) > 0 {
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		directErr = err
	}

	refs, subErr := h.SubscriptionsProvider(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if subErr == nil {
		videos, rssErr := FetchSubscriptionsRSS(ctx, h.RSSClient, refs)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if rssErr == nil && len(videos) > 0 {
			if h.Direct != nil {
				h.Direct.applyCachedMeta(videos)
			}
			return videos, nil
		}
		if rssErr != nil {
			subErr = rssErr
		}
	}

	primaryErr := subErr
	if primaryErr == nil {
		primaryErr = directErr
	}
	videos, err := h.fallbackBashFeed(ctx, model.TabSubscriptions, refresh, primaryErr)
	if err != nil && primaryErr == nil && ctx.Err() == nil {
		// SubscriptionsProvider + RSS succeeded with zero items; avoid surfacing missing legacy bash binary errors.
		return []model.Video{}, nil
	}
	return videos, err
}

func (h *HybridCatalog) directFeed(ctx context.Context, tab model.Tab, refresh bool) ([]model.Video, error) {
	if refresh {
		return h.Direct.RefreshFeed(ctx, tab)
	}
	return h.Direct.Feed(ctx, tab)
}

func (h *HybridCatalog) fallbackBashFeed(ctx context.Context, tab model.Tab, refresh bool, primaryErr error) ([]model.Video, error) {
	if h.Feeds != nil {
		var (
			videos []model.Video
			err    error
		)
		if refresh {
			videos, err = h.Feeds.RefreshFeed(ctx, tab)
		} else {
			videos, err = h.Feeds.Feed(ctx, tab)
		}
		if err == nil {
			if h.Direct != nil {
				h.Direct.applyCachedMeta(videos)
			}
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if primaryErr != nil {
			return nil, primaryErr
		}
		return nil, err
	}

	if primaryErr != nil {
		return nil, primaryErr
	}
	return nil, nil
}

func hasValidCookieFile(path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// HomeChips returns dynamic YouTube Home filter chips when authenticated Home is active.
func (h *HybridCatalog) HomeChips() []HomeChip {
	if !h.HasValidAuthCookies() {
		return nil
	}
	return h.Direct.HomeChips()
}

// FeedByChip fetches a filtered YouTube Home page for a dynamic chip continuation token.
func (h *HybridCatalog) FeedByChip(ctx context.Context, token string) ([]model.Video, error) {
	if h == nil || h.Direct == nil || h.disableCookieAuthSubs() {
		return nil, nil
	}
	return h.Direct.FeedByChip(ctx, token)
}

// Search queries YouTube directly via yt-dlp (~2s) and falls back to BashCatalog only if it yields results.
func (h *HybridCatalog) Search(ctx context.Context, query string) ([]model.Video, error) {
	var directErr error
	if h.Direct != nil {
		videos, err := h.Direct.Search(ctx, query)
		if err == nil {
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		directErr = err
	}
	if h.Feeds != nil {
		videos, err := h.Feeds.Search(ctx, query)
		if err == nil && len(videos) > 0 {
			if h.Direct != nil {
				h.Direct.applyCachedMeta(videos)
			}
			return videos, nil
		}
		if directErr != nil {
			return nil, directErr
		}
		return videos, err
	}
	return nil, directErr
}

// RefreshSearch bypasses Direct's search cache and performs a fresh lookup.
func (h *HybridCatalog) RefreshSearch(ctx context.Context, query string) ([]model.Video, error) {
	if h.Direct != nil {
		videos, err := h.Direct.RefreshSearch(ctx, query)
		if err == nil {
			return videos, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return h.Search(ctx, query)
}

// EnrichMetadata delegates per-video view/date enrichment to the underlying Direct catalog.
func (h *HybridCatalog) EnrichMetadata(ctx context.Context, ids []string) (map[string]VideoMeta, error) {
	if h == nil || h.Direct == nil {
		return nil, nil
	}
	return h.Direct.EnrichMetadata(ctx, ids)
}

// SearchFiltered delegates filtered paginated search to Direct when available.
func (h *HybridCatalog) SearchFiltered(ctx context.Context, query string, filter SearchFilter, lang string) (SearchPage, error) {
	if h != nil && h.Direct != nil {
		return h.Direct.SearchFiltered(ctx, query, filter, lang)
	}
	videos, err := h.Search(ctx, query)
	return SearchPage{Videos: videos}, err
}

// SearchContinue delegates search pagination to Direct.
func (h *HybridCatalog) SearchContinue(ctx context.Context, continuation, lang string) (SearchPage, error) {
	if h == nil || h.Direct == nil {
		return SearchPage{}, nil
	}
	return h.Direct.SearchContinue(ctx, continuation, lang)
}

// ChannelTab delegates enriched channel tab loading to Direct.
func (h *HybridCatalog) ChannelTab(ctx context.Context, v model.Video, tab, lang string) (ChannelPage, error) {
	if h != nil && h.Direct != nil {
		return h.Direct.ChannelTab(ctx, v, tab, lang)
	}
	videos, err := h.ChannelVideos(ctx, v, 24)
	return ChannelPage{Title: v.Channel, ChannelID: v.ChannelID, Tab: ChannelTabVideos, Videos: videos}, err
}

// ChannelContinue delegates channel pagination to Direct.
func (h *HybridCatalog) ChannelContinue(ctx context.Context, continuation, lang string) (ChannelPage, error) {
	if h == nil || h.Direct == nil {
		return ChannelPage{}, nil
	}
	return h.Direct.ChannelContinue(ctx, continuation, lang)
}

// PlaylistVideos delegates YouTube playlist inspection to Direct.
func (h *HybridCatalog) PlaylistVideos(ctx context.Context, playlistID, lang string) (PlaylistPage, error) {
	if h == nil || h.Direct == nil {
		return PlaylistPage{}, nil
	}
	return h.Direct.PlaylistVideos(ctx, playlistID, lang)
}

// PlaylistContinue delegates YouTube playlist pagination to Direct.
func (h *HybridCatalog) PlaylistContinue(ctx context.Context, continuation, lang string) (PlaylistPage, error) {
	if h == nil || h.Direct == nil {
		return PlaylistPage{}, nil
	}
	return h.Direct.PlaylistContinue(ctx, continuation, lang)
}
