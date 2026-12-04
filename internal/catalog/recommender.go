package catalog

import (
	"context"
	"math"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/store"
)

const (
	smartHomeCacheFile    = "feed_home_smart.json"
	homeSeedCount         = 6
	homeSearchIntentCount = 2
	homeMaxSubsRSS        = 12
	homeRecentEchoLimit   = 30
)

// HomeSignals aggregates all local user engagement signals used by the 2-stage
// YouTube-style Home recommendation engine.
type HomeSignals struct {
	Liked          []model.Video
	Saved          []model.Video
	History        []model.Video
	PlaylistVideos []model.Video
	Subscriptions  []string
	SearchQueries  []string
	Stats          map[string]store.TrackStat
	Lang           string
	SeedOffset     int
	ExcludeIDs     map[string]bool
}

// HasSignals reports whether the user has enough local history, likes, saved items,
// playlists, subscriptions, or searches to power personalized recommendations.
func (s HomeSignals) HasSignals() bool {
	seen := make(map[string]bool, 32)
	add := func(list []model.Video) {
		for _, v := range list {
			id := strings.TrimSpace(v.ID)
			if isSingleYouTubeID(id) {
				seen[id] = true
			}
			if len(seen) >= 2 {
				return
			}
		}
	}
	add(s.Liked)
	add(s.PlaylistVideos)
	add(s.Saved)
	add(s.History)
	if len(seen) >= 2 {
		return true
	}
	subs := 0
	for _, sub := range s.Subscriptions {
		if strings.TrimSpace(sub) != "" {
			subs++
		}
	}
	cleanQ := selectCleanSearchIntents(s.SearchQueries, 0, 3)
	return len(seen)+subs+len(cleanQ) >= 2
}

type homeSourceKind int

const (
	homeSourceAuth homeSourceKind = iota
	homeSourceSearchIntent
	homeSourceCoWatch
	homeSourceSubsRSS
)

type homeCandidate struct {
	video      model.Video
	source     homeSourceKind
	rank       int
	seedHits   int
	channelKey string
	dedupKey   string
	score      float64
	isKnownCh  bool
	viewCount  int64
}

var (
	compactNumberRe = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(millones|mill[oó]n|mil|[kmb])?\b`)
	homeStopwords   = map[string]bool{
		"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
		"from": true, "your": true, "you": true, "how": true, "why": true, "what": true,
		"official": true, "video": true, "audio": true, "live": true, "full": true,
		"new": true, "best": true, "top": true, "part": true, "episode": true,
		"del": true, "las": true, "los": true, "una": true, "uno": true, "unos": true,
		"unas": true, "por": true, "para": true, "con": true, "sin": true, "como": true,
		"cómo": true, "mas": true, "más": true, "pero": true, "sus": true, "este": true,
		"esta": true, "estos": true, "estas": true, "todo": true, "toda": true, "todos": true,
		"oficial": true, "en": true, "vivo": true, "letra": true, "lyrics": true,
		"hd": true, "4k": true, "hq": true, "remastered": true, "remaster": true,
		"youtube": true, "mix": true, "feat": true, "ft": true, "version": true,
	}
	slopTitleTokens = []string{
		"karaoke", "pista sin voz", "sin voz", "backing track", "pista musical",
		"ringtone", "tono de llamada", "estado para whatsapp", "estados para whatsapp",
		"1 hour", "2 hours", "3 hours", "10 hours", "10 horas", "1 hora",
		"sped up", "slowed + reverb", "slowed & reverb", "slowed and reverb",
		"nightcore", "8d audio", "chipmunk", "bass boosted",
		"ai cover", "ia cover", "cover ia", "yo me llamo", "imitador",
		"youtube trending", "mega mix", "megamix",
	}
)

// HomeRecommenderOptions configures endpoints, caching, and HTTP clients for BuildPersonalizedHomeFeed.
type HomeRecommenderOptions struct {
	CacheDir        string
	CacheTTL        time.Duration
	Refresh         bool
	FeedSize        int
	HTTPClient      *http.Client
	RSSClient       *http.Client
	NextEndpointURL string
	SearchURL       string
	ExtraCandidates []model.Video
}

// BuildPersonalizedHomeFeed executes a 2-stage YouTube-style recommendation pipeline:
//  1. Parallel multi-source candidate retrieval (co-visitation /next graph from top diverse
//     library seeds, recent clean search intents via /search, subscribed creators Atom RSS,
//     and optional clean direct-feed candidates).
//  2. Anti-slop filtering, multi-signal taste & social-proof scoring, and Maximal Marginal
//     Relevance (MMR) creator diversification with 20% serendipity discovery.
func BuildPersonalizedHomeFeed(
	ctx context.Context,
	signals HomeSignals,
	opts HomeRecommenderOptions,
) ([]model.Video, bool, error) {
	if !signals.HasSignals() {
		return nil, false, nil
	}
	feedSize := opts.FeedSize
	if feedSize <= 0 {
		feedSize = 36
	}

	var cachePath string
	if strings.TrimSpace(opts.CacheDir) != "" {
		cachePath = filepath.Join(opts.CacheDir, smartHomeCacheFile)
	}
	canUseCache := !opts.Refresh && signals.SeedOffset == 0 && len(signals.ExcludeIDs) == 0 && cachePath != "" && opts.CacheTTL > 0
	if canUseCache {
		if cached, modAt, err := readCacheFile(cachePath); err == nil && len(cached) > 0 && time.Since(modAt) < opts.CacheTTL {
			return cached, true, nil
		}
	}

	hc := opts.HTTPClient
	if hc == nil {
		hc = innertube.DefaultClient()
	}
	rssClient := opts.RSSClient
	if rssClient == nil {
		rssClient = hc
	}
	nextURL := strings.TrimSpace(opts.NextEndpointURL)
	if nextURL == "" {
		nextURL = defaultInnerTubeNextURL
	}
	searchURL := strings.TrimSpace(opts.SearchURL)
	if searchURL == "" {
		searchURL = defaultInnerTubeSearchURL
	}
	lang := normalizeInnerTubeLang(signals.Lang)

	seeds := selectHomeSeeds(signals, homeSeedCount)
	intents := selectCleanSearchIntents(signals.SearchQueries, signals.SeedOffset, homeSearchIntentCount)
	subRefs := collectSubChannelRefs(signals)

	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	type fetchedBatch struct {
		source homeSourceKind
		seedID string
		videos []model.Video
	}

	totalJobs := len(seeds) + len(intents)
	if len(subRefs) > 0 {
		totalJobs++
	}
	batchCh := make(chan fetchedBatch, max(1, totalJobs))
	var wg sync.WaitGroup

	for _, seed := range seeds {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			doc, err := postInnerTubeJSON(fetchCtx, hc, nextURL, map[string]any{
				"context": innerTubeWebContext(lang),
				"videoId": sid,
			})
			if err != nil {
				return
			}
			details := parseWatchNextDetails(sid, doc)
			if len(details.Related) > 0 {
				batchCh <- fetchedBatch{
					source: homeSourceCoWatch,
					seedID: sid,
					videos: details.Related,
				}
			}
		}(seed.ID)
	}

	for _, query := range intents {
		wg.Add(1)
		go func(q string) {
			defer wg.Done()
			page, err := InnerTubeSearch(fetchCtx, hc, searchURL, q, SearchFilter{Type: "video"}, lang)
			if err == nil && len(page.Videos) > 0 {
				limit := min(16, len(page.Videos))
				batchCh <- fetchedBatch{
					source: homeSourceSearchIntent,
					videos: page.Videos[:limit],
				}
			}
		}(query)
	}

	if len(subRefs) > 0 {
		wg.Add(1)
		go func(refs []string) {
			defer wg.Done()
			rssVideos, err := FetchSubscriptionsRSS(fetchCtx, rssClient, refs)
			if err == nil && len(rssVideos) > 0 {
				limit := min(18, len(rssVideos))
				batchCh <- fetchedBatch{
					source: homeSourceSubsRSS,
					videos: rssVideos[:limit],
				}
			}
		}(subRefs)
	}

	wg.Wait()
	close(batchCh)

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	excluded := buildHomeExclusionSet(signals, seeds)
	profile := buildHomeTasteProfile(signals)

	byID := make(map[string]*homeCandidate, 160)
	seedHitSets := make(map[string]map[string]bool, 128)
	var idOrder []string

	ingest := func(v model.Video, src homeSourceKind, rank int, seedID string) {
		id := strings.TrimSpace(v.ID)
		if !isSingleYouTubeID(id) || excluded[id] {
			return
		}
		if IsSlopOrLowQualityVideo(v) {
			return
		}
		if st, ok := signals.Stats[id]; ok && st.Skips > st.Completes && st.Skips >= 1 {
			return
		}

		if seedID != "" {
			if seedHitSets[id] == nil {
				seedHitSets[id] = make(map[string]bool, 4)
			}
			seedHitSets[id][seedID] = true
		}

		if existing, ok := byID[id]; ok {
			if src > existing.source {
				existing.source = src
			}
			if rank < existing.rank {
				existing.rank = rank
			}
			existing.video = mergeRicherVideo(existing.video, v)
			existing.seedHits = len(seedHitSets[id])
			return
		}

		chKey := normalizeCreatorKey(v.ChannelID, v.Channel, v.Title)
		dk := lmCanonicalSongKey(v.Title, v.Channel)
		if dk == "" {
			dk = lmNormalizeAlphaNum(v.Title)
		}
		c := &homeCandidate{
			video:      v,
			source:     src,
			rank:       rank,
			seedHits:   len(seedHitSets[id]),
			channelKey: chKey,
			dedupKey:   dk,
			viewCount:  parseCompactViewCount(v.Views),
		}
		byID[id] = c
		idOrder = append(idOrder, id)
	}

	for b := range batchCh {
		for idx, v := range b.videos {
			ingest(v, b.source, idx, b.seedID)
		}
	}
	for idx, v := range opts.ExtraCandidates {
		ingest(v, homeSourceAuth, idx, "")
	}

	if len(idOrder) == 0 {
		return nil, false, nil
	}

	// Deduplicate near-identical uploads/remasters by canonical key, keeping highest-quality candidate.
	byDedup := make(map[string]*homeCandidate, len(idOrder))
	var unique []*homeCandidate
	for _, id := range idOrder {
		c := byID[id]
		c.score, c.isKnownCh = scoreHomeCandidate(c, profile, signals.Stats)
		if c.dedupKey == "" {
			unique = append(unique, c)
			continue
		}
		if prev, exists := byDedup[c.dedupKey]; exists {
			if c.score > prev.score {
				*prev = *c
			}
			continue
		}
		byDedup[c.dedupKey] = c
		unique = append(unique, c)
	}

	sort.SliceStable(unique, func(i, j int) bool {
		return unique[i].score > unique[j].score
	})

	out := diversifyHomeCandidates(unique, feedSize)
	if canUseCache && len(out) > 0 {
		_ = writeCacheFile(cachePath, out)
	}
	return out, len(out) > 0, nil
}

// IsSlopOrLowQualityVideo filters out broken Mix placeholders, Shorts, karaoke/backing tracks,
// 10-hour loops, AI cover spam, and empty metadata cards from personalized Home feeds.
func IsSlopOrLowQualityVideo(v model.Video) bool {
	id := strings.TrimSpace(v.ID)
	title := strings.TrimSpace(v.Title)
	if !isSingleYouTubeID(id) || title == "" {
		return true
	}
	if model.IsMixID(id) || model.IsPlaylistID(id) {
		return true
	}
	lower := strings.ToLower(title)
	if strings.HasPrefix(lower, "mix - ") || strings.HasPrefix(lower, "youtube mix") {
		return true
	}
	if strings.Contains(lower, "#shorts") || strings.Contains(lower, "#short") {
		return true
	}
	dur := lmParseDurationSeconds(v.Duration)
	if !v.IsLive && dur > 0 && dur <= 62 {
		return true
	}
	for _, tok := range slopTitleTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

type homeTasteProfile struct {
	subChannels   map[string]bool
	likedChannels map[string]float64
	histChannels  map[string]float64
	skipChannels  map[string]int
	compChannels  map[string]int
	tokenWeights  map[string]float64
}

func buildHomeTasteProfile(s HomeSignals) homeTasteProfile {
	p := homeTasteProfile{
		subChannels:   make(map[string]bool, len(s.Subscriptions)*2),
		likedChannels: make(map[string]float64, 32),
		histChannels:  make(map[string]float64, 64),
		skipChannels:  make(map[string]int, 32),
		compChannels:  make(map[string]int, 32),
		tokenWeights:  make(map[string]float64, 128),
	}

	for _, sub := range s.Subscriptions {
		trimmed := strings.TrimSpace(sub)
		if trimmed == "" {
			continue
		}
		p.subChannels[strings.ToLower(trimmed)] = true
		if norm := lmNormalizeAlphaNum(strings.TrimPrefix(trimmed, "@")); norm != "" {
			p.subChannels[norm] = true
		}
	}

	addTokens := func(text string, weight float64) {
		for _, tok := range extractTopicTokens(text) {
			if p.tokenWeights[tok] < 14.0 {
				p.tokenWeights[tok] += weight
			}
		}
	}

	for _, v := range s.Liked {
		if ck := normalizeCreatorKey(v.ChannelID, v.Channel, v.Title); ck != "" {
			p.likedChannels[ck] += 1.5
		}
		if v.ChannelID != "" {
			p.likedChannels[strings.ToLower(v.ChannelID)] += 1.5
		}
		addTokens(v.Title+" "+cleanCreatorLabel(v.Channel), 2.8)
	}
	for _, v := range s.PlaylistVideos {
		if ck := normalizeCreatorKey(v.ChannelID, v.Channel, v.Title); ck != "" {
			p.likedChannels[ck] += 1.2
		}
		addTokens(v.Title+" "+cleanCreatorLabel(v.Channel), 2.2)
	}
	for _, v := range s.Saved {
		if ck := normalizeCreatorKey(v.ChannelID, v.Channel, v.Title); ck != "" {
			p.likedChannels[ck] += 1.0
		}
		addTokens(v.Title+" "+cleanCreatorLabel(v.Channel), 2.0)
	}

	for i, q := range s.SearchQueries {
		if i >= 12 {
			break
		}
		if isCleanSearchIntent(q) {
			w := 3.0 - float64(i)*0.15
			if w > 0.8 {
				addTokens(q, w)
			}
		}
	}

	for i, v := range s.History {
		if i >= 150 {
			break
		}
		ck := normalizeCreatorKey(v.ChannelID, v.Channel, v.Title)
		st := s.Stats[v.ID]
		if ck != "" {
			p.skipChannels[ck] += st.Skips
			p.compChannels[ck] += st.Completes
		}
		if st.Skips > st.Completes && st.Skips >= 1 {
			continue
		}
		recencyW := 1.0
		if i >= 25 {
			recencyW = 0.55
		}
		if st.Completes > 0 {
			recencyW += minFloatCat(1.8, float64(st.Completes)*0.6)
		}
		if ck != "" {
			p.histChannels[ck] += recencyW
		}
		if v.ChannelID != "" {
			p.histChannels[strings.ToLower(v.ChannelID)] += recencyW
		}
		if i < 60 || st.Completes > 0 {
			addTokens(v.Title, 1.1*recencyW)
		}
	}

	return p
}

func scoreHomeCandidate(c *homeCandidate, p homeTasteProfile, stats map[string]store.TrackStat) (score float64, knownCreator bool) {
	v := c.video
	score = 100.0 - float64(c.rank)*1.3

	switch c.source {
	case homeSourceSubsRSS:
		score += 28
	case homeSourceCoWatch:
		score += 20
	case homeSourceSearchIntent:
		score += 15
	case homeSourceAuth:
		score += 8
	}

	if c.seedHits > 1 {
		score += float64(min(4, c.seedHits-1)) * 32.0
	}

	cidKey := strings.ToLower(strings.TrimSpace(v.ChannelID))
	chNorm := lmNormalizeAlphaNum(cleanCreatorLabel(v.Channel))
	isSub := (cidKey != "" && p.subChannels[cidKey]) || (c.channelKey != "" && p.subChannels[c.channelKey]) || (chNorm != "" && p.subChannels[chNorm])
	if isSub {
		score += 36
		knownCreator = true
	}

	likeW := p.likedChannels[c.channelKey]
	if cidKey != "" && p.likedChannels[cidKey] > likeW {
		likeW = p.likedChannels[cidKey]
	}
	if likeW > 0 {
		score += minFloatCat(30, 14+math.Log1p(likeW)*10)
		knownCreator = true
	}

	histW := p.histChannels[c.channelKey]
	if cidKey != "" && p.histChannels[cidKey] > histW {
		histW = p.histChannels[cidKey]
	}
	if histW > 0 {
		score += minFloatCat(22, 7+math.Log1p(histW)*7)
		knownCreator = true
	}

	if c.channelKey != "" {
		skips := p.skipChannels[c.channelKey]
		comps := p.compChannels[c.channelKey]
		if skips > comps+1 {
			score -= minFloatCat(48, float64(skips-comps)*16)
		} else if comps >= 2 && skips == 0 {
			score += minFloatCat(14, float64(comps)*3.5)
		}
	}

	if st, ok := stats[v.ID]; ok {
		score += float64(st.Completes) * 6.0
		score -= float64(st.Skips) * 40.0
	}

	// Topic token overlap
	var topicScore float64
	seenTok := make(map[string]bool, 12)
	for _, tok := range extractTopicTokens(v.Title + " " + cleanCreatorLabel(v.Channel)) {
		if seenTok[tok] {
			continue
		}
		seenTok[tok] = true
		if w := p.tokenWeights[tok]; w > 0 {
			topicScore += minFloatCat(7.5, 2.2+w*0.85)
		}
	}
	score += minFloatCat(26, topicScore)

	// Social proof quality signal (views) + anti-zero-view-spam guard
	switch {
	case c.viewCount >= 1_000_000:
		score += 16
	case c.viewCount >= 100_000:
		score += 12
	case c.viewCount >= 10_000:
		score += 8
	case c.viewCount >= 1_000:
		score += 3
	case c.viewCount > 0 && c.viewCount < 350 && !isSub:
		score -= 24
	}

	// Recency bonus
	score += publishedFreshnessBonus(v.Published)

	// Engagement-friendly duration sweet spot (2m15s .. 45m)
	dur := lmParseDurationSeconds(v.Duration)
	if dur >= 135 && dur <= 2700 {
		score += 6
	} else if dur > 10800 && !knownCreator {
		score -= 12
	}

	// Clickbait shouting penalty for unknown channels
	if !knownCreator && looksLikeShoutyClickbait(v.Title) {
		score -= 22
	}

	return score, knownCreator
}

func diversifyHomeCandidates(candidates []*homeCandidate, limit int) []model.Video {
	if len(candidates) == 0 || limit <= 0 {
		return nil
	}
	picked := make([]bool, len(candidates))
	chCounts := make(map[string]int, limit)
	recentCh := make([]string, 0, limit)
	out := make([]model.Video, 0, min(limit, len(candidates)))

	maxPerChannel := 2
	if limit > 40 {
		maxPerChannel = 3
	}

	for pass := 0; pass < 2 && len(out) < limit; pass++ {
		for len(out) < limit {
			exploreSlot := len(out)%5 == 4
			bestIdx := -1
			bestAdj := -1e9

			for i, c := range candidates {
				if picked[i] {
					continue
				}
				if pass == 0 && c.channelKey != "" && chCounts[c.channelKey] >= maxPerChannel {
					continue
				}
				adj := c.score
				if c.channelKey != "" {
					for back := 1; back <= 4 && back <= len(recentCh); back++ {
						if recentCh[len(recentCh)-back] == c.channelKey {
							adj -= float64(72 - (back-1)*15)
							break
						}
					}
					adj -= float64(chCounts[c.channelKey]) * 10.0
				}
				if exploreSlot && !c.isKnownCh && (c.seedHits >= 2 || c.viewCount >= 25_000) {
					adj += 18.0
				}
				if adj > bestAdj {
					bestAdj = adj
					bestIdx = i
				}
			}

			if bestIdx < 0 {
				break
			}
			chosen := candidates[bestIdx]
			picked[bestIdx] = true
			if chosen.channelKey != "" {
				chCounts[chosen.channelKey]++
				recentCh = append(recentCh, chosen.channelKey)
			}
			out = append(out, chosen.video)
		}
	}

	return out
}

func selectHomeSeeds(s HomeSignals, maxSeeds int) []model.Video {
	if maxSeeds <= 0 {
		maxSeeds = homeSeedCount
	}
	type scoredSeed struct {
		video      model.Video
		channelKey string
		score      float64
	}

	byID := make(map[string]*scoredSeed, 64)
	var order []string

	addSeed := func(v model.Video, base float64) {
		id := strings.TrimSpace(v.ID)
		if !isSingleYouTubeID(id) || IsSlopOrLowQualityVideo(v) {
			return
		}
		st := s.Stats[id]
		if st.Skips > st.Completes && st.Skips >= 1 {
			return
		}
		engagement := float64(st.Completes)*22.0 + float64(st.Plays)*4.0 - float64(st.Skips)*45.0
		total := base + engagement
		if prev, ok := byID[id]; ok {
			if total > prev.score {
				prev.score = total
			}
			prev.video = mergeRicherVideo(prev.video, v)
			return
		}
		sd := &scoredSeed{
			video:      v,
			channelKey: normalizeCreatorKey(v.ChannelID, v.Channel, v.Title),
			score:      total,
		}
		byID[id] = sd
		order = append(order, id)
	}

	for i, v := range s.Liked {
		if i >= 40 {
			break
		}
		addSeed(v, 58.0-float64(i)*0.4)
	}
	for i, v := range s.PlaylistVideos {
		if i >= 40 {
			break
		}
		addSeed(v, 46.0-float64(i)*0.3)
	}
	for i, v := range s.Saved {
		if i >= 40 {
			break
		}
		addSeed(v, 42.0-float64(i)*0.3)
	}
	for i, v := range s.History {
		if i >= 120 {
			break
		}
		addSeed(v, max(10.0, 36.0-float64(i)*0.3))
	}

	all := make([]*scoredSeed, 0, len(order))
	for _, id := range order {
		all = append(all, byID[id])
	}
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].score > all[j].score
	})

	// Build a channel-diverse seed pool up to 24 items, then rotate via SeedOffset.
	pool := make([]*scoredSeed, 0, min(24, len(all)))
	seenCh := make(map[string]int, 24)
	for _, sd := range all {
		if sd.channelKey != "" && seenCh[sd.channelKey] >= 1 {
			continue
		}
		if sd.channelKey != "" {
			seenCh[sd.channelKey]++
		}
		pool = append(pool, sd)
		if len(pool) >= 24 {
			break
		}
	}
	if len(pool) < maxSeeds {
		for _, sd := range all {
			dup := false
			for _, p := range pool {
				if p.video.ID == sd.video.ID {
					dup = true
					break
				}
			}
			if !dup {
				pool = append(pool, sd)
				if len(pool) >= maxSeeds {
					break
				}
			}
		}
	}
	if len(pool) == 0 {
		return nil
	}

	offset := s.SeedOffset
	if offset < 0 {
		offset = -offset
	}
	start := (offset * 3) % len(pool)
	out := make([]model.Video, 0, min(maxSeeds, len(pool)))
	usedCh := make(map[string]bool, maxSeeds)
	for step := 0; step < len(pool) && len(out) < maxSeeds; step++ {
		cand := pool[(start+step)%len(pool)]
		if cand.channelKey != "" && usedCh[cand.channelKey] && len(pool) > maxSeeds {
			continue
		}
		if cand.channelKey != "" {
			usedCh[cand.channelKey] = true
		}
		out = append(out, cand.video)
	}
	return out
}

func selectCleanSearchIntents(queries []string, offset, limit int) []string {
	if len(queries) == 0 || limit <= 0 {
		return nil
	}
	seen := make(map[string]bool, len(queries))
	var clean []string
	for _, raw := range queries {
		q := strings.TrimSpace(raw)
		if !isCleanSearchIntent(q) {
			continue
		}
		norm := lmNormalizeAlphaNum(q)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		clean = append(clean, q)
		if len(clean) >= 12 {
			break
		}
	}
	if len(clean) == 0 {
		return nil
	}
	if offset < 0 {
		offset = -offset
	}
	start := (offset * 2) % len(clean)
	out := make([]string, 0, min(limit, len(clean)))
	for i := 0; i < len(clean) && len(out) < limit; i++ {
		out = append(out, clean[(start+i)%len(clean)])
	}
	return out
}

func isCleanSearchIntent(q string) bool {
	q = strings.TrimSpace(q)
	if len([]rune(q)) < 3 || len([]rune(q)) > 80 {
		return false
	}
	lower := strings.ToLower(q)
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") ||
		strings.Contains(lower, "youtube.com") || strings.Contains(lower, "youtu.be") {
		return false
	}
	if isSingleYouTubeID(q) && !strings.Contains(q, " ") {
		return false
	}
	for _, tok := range slopTitleTokens {
		if strings.Contains(lower, tok) {
			return false
		}
	}
	return true
}

func collectSubChannelRefs(s HomeSignals) []string {
	if len(s.Subscriptions) == 0 {
		return nil
	}
	// Map normalized channel names to known UC... channel IDs from local library when subscriptions stored display names.
	nameToUC := make(map[string]string, 32)
	learn := func(list []model.Video) {
		for _, v := range list {
			cid := strings.TrimSpace(v.ChannelID)
			if strings.HasPrefix(cid, "UC") && len(cid) >= 20 {
				if norm := lmNormalizeAlphaNum(cleanCreatorLabel(v.Channel)); norm != "" {
					nameToUC[norm] = cid
				}
			}
		}
	}
	learn(s.Liked)
	learn(s.Saved)
	learn(s.History)

	seen := make(map[string]bool, homeMaxSubsRSS)
	var out []string
	for i, raw := range s.Subscriptions {
		ref := strings.TrimSpace(raw)
		if ref == "" {
			continue
		}
		idx := (i + max(0, s.SeedOffset)*3) % len(s.Subscriptions)
		ref = strings.TrimSpace(s.Subscriptions[idx])
		if !strings.HasPrefix(ref, "UC") {
			if resolved := nameToUC[lmNormalizeAlphaNum(strings.TrimPrefix(ref, "@"))]; resolved != "" {
				ref = resolved
			}
		}
		if strings.HasPrefix(ref, "UC") && !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
			if len(out) >= homeMaxSubsRSS {
				break
			}
		}
	}
	return out
}

func buildHomeExclusionSet(s HomeSignals, seeds []model.Video) map[string]bool {
	ex := make(map[string]bool, len(s.ExcludeIDs)+len(seeds)+homeRecentEchoLimit)
	for id, v := range s.ExcludeIDs {
		if v {
			ex[id] = true
		}
	}
	for _, sd := range seeds {
		ex[sd.ID] = true
	}
	for i, h := range s.History {
		if i >= homeRecentEchoLimit {
			break
		}
		if h.ID != "" {
			ex[h.ID] = true
		}
	}
	return ex
}

func normalizeCreatorKey(channelID, channel, title string) string {
	ch := cleanCreatorLabel(channel)
	if ch != "" {
		if k := lmPrimaryArtistKey(ch, title); k != "" {
			return k
		}
	}
	cid := strings.TrimSpace(channelID)
	if cid != "" {
		return strings.ToLower(cid)
	}
	return lmPrimaryArtistKey("", title)
}

func cleanCreatorLabel(ch string) string {
	ch = strings.TrimSpace(ch)
	if ch == "" || ch == "-" || strings.EqualFold(ch, "YouTube") {
		return ""
	}
	ch = strings.TrimSuffix(ch, " - Topic")
	return strings.TrimSpace(ch)
}

func extractTopicTokens(text string) []string {
	norm := lmNormalizeAlphaNum(text)
	if norm == "" {
		return nil
	}
	fields := strings.Fields(norm)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) < 3 || homeStopwords[f] {
			continue
		}
		if _, err := strconv.Atoi(f); err == nil && len(f) <= 3 {
			continue
		}
		out = append(out, f)
	}
	return out
}

func parseCompactViewCount(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "no view") || strings.Contains(lower, "sin vista") || strings.Contains(lower, "sin visualiz") {
		return 0
	}
	m := compactNumberRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	numStr := m[1]
	unit := strings.ToLower(strings.TrimSpace(m[2]))
	if unit == "" {
		// Plain thousands-separated integer like "142,350 vistas" or "142.350 vistas"
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, s)
		if n, err := strconv.ParseInt(digits, 10, 64); err == nil {
			return n
		}
		return 0
	}
	numStr = strings.ReplaceAll(numStr, ",", ".")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 {
		return 0
	}
	mult := 1.0
	switch {
	case unit == "k" || unit == "mil":
		mult = 1_000
	case unit == "m" || strings.HasPrefix(unit, "mill"):
		mult = 1_000_000
	case unit == "b":
		mult = 1_000_000_000
	}
	return int64(val * mult)
}

func publishedFreshnessBonus(raw string) float64 {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	layouts := []string{time.RFC3339, "2006-01-02", "20060102"}
	for _, l := range layouts {
		if t, err := time.Parse(l, strings.TrimSpace(raw)); err == nil {
			days := time.Since(t).Hours() / 24
			switch {
			case days <= 1:
				return 12
			case days <= 7:
				return 9
			case days <= 30:
				return 5
			case days <= 180:
				return 2
			default:
				return 0
			}
		}
	}
	switch {
	case strings.Contains(s, "minuto") || strings.Contains(s, "minute") ||
		strings.Contains(s, "hora") || strings.Contains(s, "hour") ||
		strings.Contains(s, "hoy") || strings.Contains(s, "today"):
		return 12
	case strings.Contains(s, "ayer") || strings.Contains(s, "yesterday") ||
		strings.Contains(s, "día") || strings.Contains(s, "dia") || strings.Contains(s, "day"):
		return 9
	case strings.Contains(s, "semana") || strings.Contains(s, "week"):
		return 5
	case strings.Contains(s, "mes") || strings.Contains(s, "month"):
		return 2
	default:
		return 0
	}
}

func looksLikeShoutyClickbait(title string) bool {
	letters := 0
	uppers := 0
	bangs := strings.Count(title, "!") + strings.Count(title, "¡") + strings.Count(title, "😱")
	for _, r := range title {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				uppers++
			}
		}
	}
	if letters >= 16 && float64(uppers)/float64(letters) >= 0.72 {
		return true
	}
	return bangs >= 4
}

func mergeRicherVideo(a, b model.Video) model.Video {
	if a.Channel == "" || strings.EqualFold(a.Channel, "YouTube") {
		if cleanCreatorLabel(b.Channel) != "" {
			a.Channel = b.Channel
		}
	}
	if a.ChannelID == "" && b.ChannelID != "" {
		a.ChannelID = b.ChannelID
	}
	if a.Duration == "" && b.Duration != "" {
		a.Duration = b.Duration
	}
	if a.Views == "" && b.Views != "" {
		a.Views = b.Views
	}
	if a.Published == "" && b.Published != "" {
		a.Published = b.Published
	}
	if a.Thumbnail == "" && b.Thumbnail != "" {
		a.Thumbnail = b.Thumbnail
	}
	return a
}
