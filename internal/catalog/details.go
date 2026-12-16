package catalog

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
)

const (
	defaultInnerTubeNextURL = "https://www.youtube.com/youtubei/v1/next?prettyPrint=false"
	defaultDetailsTTL       = 15 * time.Minute
	defaultDetailsCacheMax  = 32
)

// VideoTimestamp represents a parsed chapter/timestamp marker inside a video description.
type VideoTimestamp struct {
	Seconds float64 `json:"seconds"`
	Label   string  `json:"label"`
	Title   string  `json:"title"`
}

// Comment represents a single YouTube comment extracted from InnerTube.
type Comment struct {
	ID              string `json:"id"`
	Author          string `json:"author"`
	AuthorChannelID string `json:"author_channel_id,omitempty"`
	Text            string `json:"text"`
	Published       string `json:"published"`
	Likes           string `json:"likes,omitempty"`
	ReplyCount      string `json:"reply_count,omitempty"`
	IsPinned        bool   `json:"is_pinned,omitempty"`
	IsHearted       bool   `json:"is_hearted,omitempty"`
	IsCreator       bool   `json:"is_creator,omitempty"`
}

// CommentsPage holds a page of comments, sort tokens, and next continuation token.
type CommentsPage struct {
	Comments   []Comment         `json:"comments"`
	TotalCount string            `json:"total_count,omitempty"`
	NextToken  string            `json:"next_token,omitempty"`
	SortTokens map[string]string `json:"sort_tokens,omitempty"`
}

// VideoDetails holds full watch metadata, description, timestamps, comments token, and related videos.
type VideoDetails struct {
	VideoID            string            `json:"video_id"`
	Title              string            `json:"title"`
	Channel            string            `json:"channel"`
	ChannelID          string            `json:"channel_id,omitempty"`
	Subscribers        string            `json:"subscribers,omitempty"`
	Views              string            `json:"views,omitempty"`
	Likes              string            `json:"likes,omitempty"`
	Published          string            `json:"published,omitempty"`
	Description        string            `json:"description,omitempty"`
	Timestamps         []VideoTimestamp  `json:"timestamps,omitempty"`
	CommentCount       string            `json:"comment_count,omitempty"`
	CommentsToken      string            `json:"comments_token,omitempty"`
	CommentsSortTokens map[string]string `json:"comments_sort_tokens,omitempty"`
	Related            []model.Video     `json:"related,omitempty"`
}

type cachedDetailsEntry struct {
	details   VideoDetails
	fetchedAt time.Time
}

// DetailsClient fetches video descriptions, timestamps, comments, and related videos
// directly from YouTube's public InnerTube /next endpoint in pure Go.
type DetailsClient struct {
	EndpointURL string
	HTTPClient  *http.Client
	TTL         time.Duration
	MaxEntries  int

	mu    sync.Mutex
	cache map[string]cachedDetailsEntry
	nowFn func() time.Time
}

// NewDetailsClient constructs a DetailsClient with bounded TTL caching.
func NewDetailsClient() *DetailsClient {
	return &DetailsClient{
		EndpointURL: defaultInnerTubeNextURL,
		HTTPClient:  innertube.DefaultClient(),
		TTL:         defaultDetailsTTL,
		MaxEntries:  defaultDetailsCacheMax,
		cache:       make(map[string]cachedDetailsEntry),
		nowFn:       time.Now,
	}
}

func (c *DetailsClient) endpoint() string {
	if c != nil && strings.TrimSpace(c.EndpointURL) != "" {
		return strings.TrimSpace(c.EndpointURL)
	}
	return defaultInnerTubeNextURL
}

func (c *DetailsClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return innertube.DefaultClient()
}

func (c *DetailsClient) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *DetailsClient) ttl() time.Duration {
	if c != nil && c.TTL > 0 {
		return c.TTL
	}
	return defaultDetailsTTL
}

func normalizeInnerTubeLang(lang string) string {
	return innertube.NormalizeLang(lang)
}

func innerTubeWebContext(lang string) map[string]any {
	return innertube.WebContext(lang)
}

func postInnerTubeJSON(ctx context.Context, client *http.Client, endpoint string, body map[string]any) (map[string]any, error) {
	return innertube.PostJSON(ctx, client, endpoint, body)
}

// FetchDetails retrieves full watch metadata, description, timestamps, comments continuation,
// and related videos for videoID.
func (c *DetailsClient) FetchDetails(ctx context.Context, videoID, lang string) (VideoDetails, error) {
	if c == nil {
		return VideoDetails{}, fmt.Errorf("details client is nil")
	}
	id := strings.TrimSpace(videoID)
	if !isSingleYouTubeID(id) {
		return VideoDetails{}, fmt.Errorf("invalid youtube video id %q", videoID)
	}

	normLang := normalizeInnerTubeLang(lang)
	cacheKey := id + "|" + normLang
	now := c.now()
	ttl := c.ttl()

	c.mu.Lock()
	if c.cache != nil {
		if entry, ok := c.cache[cacheKey]; ok && now.Sub(entry.fetchedAt) <= ttl {
			cached := cloneVideoDetails(entry.details)
			c.mu.Unlock()
			return cached, nil
		}
	}
	c.mu.Unlock()

	doc, err := postInnerTubeJSON(ctx, c.httpClient(), c.endpoint(), map[string]any{
		"context": innerTubeWebContext(normLang),
		"videoId": id,
	})
	if err != nil {
		return VideoDetails{}, err
	}

	details := parseWatchNextDetails(id, doc)

	c.mu.Lock()
	if c.cache == nil {
		c.cache = make(map[string]cachedDetailsEntry)
	}
	maxEntries := c.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultDetailsCacheMax
	}
	if len(c.cache) >= maxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.cache {
			if oldestKey == "" || v.fetchedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.fetchedAt
			}
		}
		if oldestKey != "" {
			delete(c.cache, oldestKey)
		}
	}
	c.cache[cacheKey] = cachedDetailsEntry{details: cloneVideoDetails(details), fetchedAt: c.now()}
	c.mu.Unlock()

	return details, nil
}

func cloneVideoDetails(d VideoDetails) VideoDetails {
	if len(d.Timestamps) > 0 {
		d.Timestamps = append([]VideoTimestamp(nil), d.Timestamps...)
	}
	if len(d.Related) > 0 {
		d.Related = append([]model.Video(nil), d.Related...)
	}
	if len(d.CommentsSortTokens) > 0 {
		cp := make(map[string]string, len(d.CommentsSortTokens))
		for k, v := range d.CommentsSortTokens {
			cp[k] = v
		}
		d.CommentsSortTokens = cp
	}
	return d
}

// FetchComments retrieves a page of comments using a continuation token from InnerTube /next.
func (c *DetailsClient) FetchComments(ctx context.Context, continuation, lang string) (CommentsPage, error) {
	if c == nil {
		return CommentsPage{}, fmt.Errorf("details client is nil")
	}
	tok := strings.TrimSpace(continuation)
	if tok == "" {
		return CommentsPage{}, fmt.Errorf("empty comments continuation token")
	}

	doc, err := postInnerTubeJSON(ctx, c.httpClient(), c.endpoint(), map[string]any{
		"context":      innerTubeWebContext(lang),
		"continuation": tok,
	})
	if err != nil {
		return CommentsPage{}, err
	}
	return parseCommentsResponse(doc), nil
}

func parseWatchNextDetails(videoID string, doc map[string]any) VideoDetails {
	d := VideoDetails{VideoID: videoID}
	cols := mapAt(doc, "contents", "twoColumnWatchNextResults")
	if cols == nil {
		return d
	}

	primaryContents := sliceAt(cols, "results", "results", "contents")
	for _, raw := range primaryContents {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if prim := mapAt(item, "videoPrimaryInfoRenderer"); prim != nil {
			if t := extractText(prim["title"]); t != "" {
				d.Title = t
			}
			if vc := mapAt(prim, "viewCount", "videoViewCountRenderer"); vc != nil {
				if v := extractText(vc["viewCount"]); v != "" {
					d.Views = v
				} else if v := extractText(vc["extraShortViewCount"]); v != "" {
					d.Views = v
				}
			}
			if pub := extractText(prim["dateText"]); pub != "" {
				d.Published = pub
			} else if pub := extractText(prim["relativeDateText"]); pub != "" {
				d.Published = pub
			}
			if likes := extractLikeCount(prim); likes != "" {
				d.Likes = likes
			}
		}
		if sec := mapAt(item, "videoSecondaryInfoRenderer"); sec != nil {
			desc := strAt(sec, "attributedDescription", "content")
			if desc == "" {
				desc = extractText(sec["description"])
			}
			d.Description = strings.TrimSpace(desc)
			if owner := mapAt(sec, "owner", "videoOwnerRenderer"); owner != nil {
				if ch := extractText(owner["title"]); ch != "" {
					d.Channel = ch
				}
				if cid := strAt(owner, "navigationEndpoint", "browseEndpoint", "browseId"); cid != "" {
					d.ChannelID = cid
				}
				if subs := extractText(owner["subscriberCountText"]); subs != "" {
					d.Subscribers = subs
				}
			}
		}
		if secRend := mapAt(item, "itemSectionRenderer"); secRend != nil {
			if strAt(secRend, "sectionIdentifier") == "comment-item-section" || d.CommentsToken == "" {
				for _, cr := range sliceAt(secRend, "contents") {
					cm, ok := cr.(map[string]any)
					if !ok {
						continue
					}
					if tok := extractContinuationToken(cm); tok != "" && (strAt(secRend, "sectionIdentifier") == "comment-item-section" || strings.HasPrefix(tok, "Eg0")) {
						d.CommentsToken = tok
						break
					}
				}
			}
		}
	}

	if d.Description != "" {
		d.Timestamps = ParseTimestamps(d.Description)
	}

	secResults := sliceAt(cols, "secondaryResults", "secondaryResults", "results")
	seenRel := make(map[string]bool, len(secResults))
	for _, raw := range secResults {
		rm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var v model.Video
		var parsed bool
		if lv := mapAt(rm, "lockupViewModel"); lv != nil {
			v, parsed = parseLockupVideo(lv)
		} else if cv := mapAt(rm, "compactVideoRenderer"); cv != nil {
			v, parsed = parseCompactVideo(cv)
		}
		if !parsed || v.ID == "" || v.ID == videoID || seenRel[v.ID] {
			continue
		}
		if !isSingleYouTubeID(v.ID) {
			continue
		}
		seenRel[v.ID] = true
		d.Related = append(d.Related, v)
	}

	return d
}

func extractLikeCount(prim map[string]any) string {
	buttons := sliceAt(prim, "videoActions", "menuRenderer", "topLevelButtons")
	for _, b := range buttons {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		// 2024-2026 segmentedLikeDislikeButtonViewModel
		if seg := mapAt(bm, "segmentedLikeDislikeButtonViewModel"); seg != nil {
			if title := strAt(seg, "likeButtonViewModel", "likeButtonViewModel", "toggleButtonViewModel", "toggleButtonViewModel", "defaultButtonViewModel", "buttonViewModel", "title"); title != "" {
				return title
			}
			if title := findFirstButtonTitle(seg); title != "" {
				return title
			}
		}
		if tb := mapAt(bm, "toggleButtonRenderer"); tb != nil {
			if icon := strAt(tb, "defaultIcon", "iconType"); icon == "LIKE" {
				if t := extractText(tb["defaultText"]); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

func findFirstButtonTitle(node any) string {
	switch v := node.(type) {
	case map[string]any:
		if icon, _ := v["iconName"].(string); icon == "LIKE" {
			if title, _ := v["title"].(string); strings.TrimSpace(title) != "" {
				return strings.TrimSpace(title)
			}
		}
		for _, child := range v {
			if got := findFirstButtonTitle(child); got != "" {
				return got
			}
		}
	case []any:
		for _, child := range v {
			if got := findFirstButtonTitle(child); got != "" {
				return got
			}
		}
	}
	return ""
}

func parseLockupVideo(lv map[string]any) (model.Video, bool) {
	id := strings.TrimSpace(strAt(lv, "contentId"))
	if id == "" {
		return model.Video{}, false
	}
	meta := mapAt(lv, "metadata", "lockupMetadataViewModel")
	if meta == nil {
		return model.Video{}, false
	}
	title := strings.TrimSpace(strAt(meta, "title", "content"))
	if title == "" {
		return model.Video{}, false
	}

	var channel, channelID, views, published string
	if img := mapAt(meta, "image", "decoratedAvatarViewModel", "rendererContext", "commandContext", "onTap", "innertubeCommand", "browseEndpoint"); img != nil {
		channelID = strings.TrimSpace(strAt(img, "browseId"))
	}

	rows := sliceAt(meta, "metadata", "contentMetadataViewModel", "metadataRows")
	for ri, rawRow := range rows {
		rowMap, ok := rawRow.(map[string]any)
		if !ok {
			continue
		}
		parts := sliceAt(rowMap, "metadataParts")
		if ri == 0 && len(parts) > 0 && channel == "" {
			if pm, ok := parts[0].(map[string]any); ok {
				channel = strings.TrimSpace(strAt(pm, "text", "content"))
			}
			continue
		}
		for _, rawPart := range parts {
			pm, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			txt := strings.TrimSpace(strAt(pm, "text", "content"))
			if txt == "" {
				continue
			}
			lower := strings.ToLower(txt)
			switch {
			case strings.Contains(lower, "vista") || strings.Contains(lower, "visualiz") || strings.Contains(lower, "view") || strings.Contains(lower, "viendo") || strings.Contains(lower, "watching"):
				if views == "" {
					views = txt
				}
			case strings.Contains(lower, "hace ") || strings.Contains(lower, "ago") || strings.Contains(lower, "emitido") || strings.Contains(lower, "streamed"):
				if published == "" {
					published = txt
				}
			case views == "":
				views = txt
			case published == "":
				published = txt
			}
		}
	}

	duration := ""
	isLive := false
	overlays := sliceAt(lv, "contentImage", "thumbnailViewModel", "overlays")
	for _, ov := range overlays {
		om, ok := ov.(map[string]any)
		if !ok {
			continue
		}
		badges := sliceAt(om, "thumbnailBottomOverlayViewModel", "badges")
		for _, b := range badges {
			bm, ok := b.(map[string]any)
			if !ok {
				continue
			}
			t := strings.TrimSpace(strAt(bm, "thumbnailBadgeViewModel", "text"))
			style := strings.ToUpper(strAt(bm, "thumbnailBadgeViewModel", "badgeStyle"))
			if strings.Contains(style, "LIVE") || strings.EqualFold(t, "EN VIVO") || strings.EqualFold(t, "LIVE") {
				isLive = true
			} else if t != "" && duration == "" {
				duration = t
			}
		}
	}

	return model.Video{
		ID:        id,
		Title:     title,
		Channel:   channel,
		ChannelID: channelID,
		Duration:  duration,
		Views:     views,
		Published: published,
		IsLive:    isLive,
	}, true
}

func parseCompactVideo(cv map[string]any) (model.Video, bool) {
	id := strings.TrimSpace(strAt(cv, "videoId"))
	title := strings.TrimSpace(extractText(cv["title"]))
	if id == "" || title == "" {
		return model.Video{}, false
	}
	channel := strings.TrimSpace(extractText(cv["longBylineText"]))
	if channel == "" {
		channel = strings.TrimSpace(extractText(cv["shortBylineText"]))
	}
	channelID := extractBrowseID(cv["longBylineText"])
	if channelID == "" {
		channelID = extractBrowseID(cv["shortBylineText"])
	}
	duration := strings.TrimSpace(extractText(cv["lengthText"]))
	views := strings.TrimSpace(extractText(cv["shortViewCountText"]))
	if views == "" {
		views = strings.TrimSpace(extractText(cv["viewCountText"]))
	}
	published := strings.TrimSpace(extractText(cv["publishedTimeText"]))
	isLive := duration == "" && (strings.Contains(strings.ToLower(views), "watching") || strings.Contains(strings.ToLower(views), "viendo"))

	return model.Video{
		ID:        id,
		Title:     title,
		Channel:   channel,
		ChannelID: channelID,
		Duration:  duration,
		Views:     views,
		Published: published,
		IsLive:    isLive,
	}, true
}

func parseCommentsResponse(doc map[string]any) CommentsPage {
	var page CommentsPage

	// 1. Collect comment entity payloads keyed by entityKey from frameworkUpdates.
	entityMap := make(map[string]Comment)
	var entityOrder []string
	for _, rawMut := range sliceAt(doc, "frameworkUpdates", "entityBatchUpdate", "mutations") {
		mut, ok := rawMut.(map[string]any)
		if !ok {
			continue
		}
		cp := mapAt(mut, "payload", "commentEntityPayload")
		if cp == nil {
			continue
		}
		key := strings.TrimSpace(strAt(cp, "key"))
		if key == "" {
			key = strings.TrimSpace(strAt(mut, "entityKey"))
		}
		c := Comment{
			ID:              strings.TrimSpace(strAt(cp, "properties", "commentId")),
			Author:          strings.TrimSpace(strAt(cp, "author", "displayName")),
			AuthorChannelID: strings.TrimSpace(strAt(cp, "author", "channelId")),
			Text:            strings.TrimSpace(strAt(cp, "properties", "content", "content")),
			Published:       strings.TrimSpace(strAt(cp, "properties", "publishedTime")),
			Likes:           strings.TrimSpace(strAt(cp, "toolbar", "likeCountNotliked")),
			ReplyCount:      strings.TrimSpace(strAt(cp, "toolbar", "replyCount")),
			IsCreator:       boolAt(cp, "author", "isCreator"),
			IsHearted:       strings.TrimSpace(strAt(cp, "toolbar", "heartActiveTooltip")) != "",
		}
		if c.Likes == "0" {
			c.Likes = ""
		}
		if c.ReplyCount == "0" {
			c.ReplyCount = ""
		}
		if key != "" && c.Text != "" {
			entityMap[key] = c
			entityOrder = append(entityOrder, key)
		}
	}

	// 2. Parse header, comment thread order, pinned state, and next continuation token.
	seenCommentID := make(map[string]bool)
	processItems := func(items []any) {
		for _, raw := range items {
			im, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if hdr := mapAt(im, "commentsHeaderRenderer"); hdr != nil {
				if cnt := extractText(hdr["countText"]); cnt != "" {
					page.TotalCount = cnt
				}
				subItems := sliceAt(hdr, "sortMenu", "sortFilterSubMenuRenderer", "subMenuItems")
				if len(subItems) > 0 {
					if page.SortTokens == nil {
						page.SortTokens = make(map[string]string, 2)
					}
					for i, rawSub := range subItems {
						sm, ok := rawSub.(map[string]any)
						if !ok {
							continue
						}
						tok := strings.TrimSpace(strAt(sm, "serviceEndpoint", "continuationCommand", "token"))
						if tok == "" {
							continue
						}
						switch i {
						case 0:
							page.SortTokens["top"] = tok
						case 1:
							page.SortTokens["newest"] = tok
						}
					}
				}
			}
			if thr := mapAt(im, "commentThreadRenderer"); thr != nil {
				cKey := strings.TrimSpace(strAt(thr, "commentViewModel", "commentViewModel", "commentKey"))
				if cKey != "" {
					if c, ok := entityMap[cKey]; ok {
						if pinned := extractText(mapAt(thr, "commentViewModel", "commentViewModel")["pinnedText"]); pinned != "" {
							c.IsPinned = true
						} else if strAt(thr, "renderingPriority") == "RENDERING_PRIORITY_PINNED_COMMENT" {
							c.IsPinned = true
						}
						if c.ReplyCount == "" {
							if rc := extractText(mapAt(thr, "replies", "commentRepliesRenderer")["moreText"]); rc != "" {
								c.ReplyCount = rc
							}
						}
						dedupKey := c.ID
						if dedupKey == "" {
							dedupKey = cKey
						}
						if !seenCommentID[dedupKey] {
							seenCommentID[dedupKey] = true
							page.Comments = append(page.Comments, c)
						}
						continue
					}
				}
				// Legacy commentRenderer fallback
				if cr := mapAt(thr, "comment", "commentRenderer"); cr != nil {
					c := Comment{
						ID:        strings.TrimSpace(strAt(cr, "commentId")),
						Author:    strings.TrimSpace(extractText(cr["authorText"])),
						Text:      strings.TrimSpace(extractText(cr["contentText"])),
						Published: strings.TrimSpace(extractText(cr["publishedTimeText"])),
						Likes:     strings.TrimSpace(extractText(cr["voteCount"])),
						IsPinned:  cr["pinnedCommentBadge"] != nil,
						IsCreator: boolAt(cr, "authorIsChannelOwner"),
					}
					if c.Text != "" && !seenCommentID[c.ID] {
						seenCommentID[c.ID] = true
						page.Comments = append(page.Comments, c)
					}
				}
			}
			if tok := extractContinuationToken(im); tok != "" {
				page.NextToken = tok
			}
		}
	}

	for _, rawEP := range sliceAt(doc, "onResponseReceivedEndpoints") {
		ep, ok := rawEP.(map[string]any)
		if !ok {
			continue
		}
		if items := sliceAt(ep, "reloadContinuationItemsCommand", "continuationItems"); len(items) > 0 {
			processItems(items)
		}
		if items := sliceAt(ep, "appendContinuationItemsAction", "continuationItems"); len(items) > 0 {
			processItems(items)
		}
	}

	// Fallback if threads didn't reference keys in order
	if len(page.Comments) == 0 && len(entityOrder) > 0 {
		for _, k := range entityOrder {
			page.Comments = append(page.Comments, entityMap[k])
		}
	}

	return page
}

var (
	tsLeadingRe  = regexp.MustCompile(`^\s*[\[\(]?((?:\d{1,2}:)?\d{1,2}:\d{2})[\]\)]?\s*(?:[-–—|•:]+\s*)?(.*)$`)
	tsTrailingRe = regexp.MustCompile(`^(.*?)\s*[-–—|•:]?\s*[\[\(]?((?:\d{1,2}:)?\d{1,2}:\d{2})[\]\)]?\s*$`)
	tsInlineRe   = regexp.MustCompile(`(?:^|\s)[\[\(]?((?:\d{1,2}:)?\d{1,2}:\d{2})[\]\)]?(?:\s|$)`)
)

// ParseTimestamps extracts chapter/timestamp markers (e.g. "01:23 Intro", "Intro - 1:02:03")
// from a video description, deduplicated by timestamp seconds and sorted ascending.
func ParseTimestamps(desc string) []VideoTimestamp {
	if strings.TrimSpace(desc) == "" {
		return nil
	}
	seen := make(map[int]bool)
	var out []VideoTimestamp
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rawTS, title string
		if m := tsLeadingRe.FindStringSubmatch(line); len(m) == 3 {
			rawTS = m[1]
			title = strings.TrimSpace(m[2])
		} else if m := tsTrailingRe.FindStringSubmatch(line); len(m) == 3 {
			title = strings.TrimSpace(m[1])
			rawTS = m[2]
		} else if loc := tsInlineRe.FindStringSubmatchIndex(line); len(loc) == 4 {
			rawTS = line[loc[2]:loc[3]]
			before := strings.TrimSpace(line[:loc[0]])
			after := strings.TrimSpace(line[loc[1]:])
			title = strings.TrimSpace(strings.Trim(before+" "+after, "-–—|•: "))
		} else {
			continue
		}
		secs, ok := parseClockToSeconds(rawTS)
		if !ok {
			continue
		}
		secKey := int(secs)
		if seen[secKey] {
			continue
		}
		seen[secKey] = true
		if title == "" {
			title = rawTS
		}
		out = append(out, VideoTimestamp{
			Seconds: secs,
			Label:   rawTS,
			Title:   title,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Seconds < out[j].Seconds
	})
	return out
}

func parseClockToSeconds(raw string) (float64, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	switch len(parts) {
	case 2:
		m, err1 := strconv.Atoi(parts[0])
		s, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || m < 0 || s < 0 || s >= 60 {
			return 0, false
		}
		return float64(m*60 + s), true
	case 3:
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		s, err3 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || m >= 60 || s < 0 || s >= 60 {
			return 0, false
		}
		return float64(h*3600 + m*60 + s), true
	default:
		return 0, false
	}
}

// Generic JSON navigation helpers shared across InnerTube parsers.

func mapAt(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func sliceAt(m map[string]any, keys ...string) []any {
	if len(keys) == 0 || m == nil {
		return nil
	}
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	arr, _ := cur[keys[len(keys)-1]].([]any)
	return arr
}

func strAt(m map[string]any, keys ...string) string {
	if len(keys) == 0 || m == nil {
		return ""
	}
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return ""
		}
		cur = next
	}
	s, _ := cur[keys[len(keys)-1]].(string)
	return s
}

func boolAt(m map[string]any, keys ...string) bool {
	if len(keys) == 0 || m == nil {
		return false
	}
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return false
		}
		cur = next
	}
	b, _ := cur[keys[len(keys)-1]].(bool)
	return b
}

func extractText(node any) string {
	switch v := node.(type) {
	case string:
		return v
	case map[string]any:
		if s, ok := v["simpleText"].(string); ok {
			return s
		}
		if s, ok := v["content"].(string); ok {
			return s
		}
		if runs, ok := v["runs"].([]any); ok {
			var b strings.Builder
			for _, r := range runs {
				if rm, ok := r.(map[string]any); ok {
					if txt, ok := rm["text"].(string); ok {
						b.WriteString(txt)
					}
				}
			}
			return b.String()
		}
	}
	return ""
}

func extractBrowseID(node any) string {
	m, ok := node.(map[string]any)
	if !ok {
		return ""
	}
	if id := strAt(m, "navigationEndpoint", "browseEndpoint", "browseId"); id != "" {
		return id
	}
	for _, r := range sliceAt(m, "runs") {
		if rm, ok := r.(map[string]any); ok {
			if id := strAt(rm, "navigationEndpoint", "browseEndpoint", "browseId"); id != "" {
				return id
			}
		}
	}
	return ""
}

func extractContinuationToken(m map[string]any) string {
	if m == nil {
		return ""
	}
	if tok := strAt(m, "continuationItemRenderer", "continuationEndpoint", "continuationCommand", "token"); tok != "" {
		return tok
	}
	return strAt(m, "continuationEndpoint", "continuationCommand", "token")
}
