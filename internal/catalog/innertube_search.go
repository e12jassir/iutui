package catalog

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
)

const defaultInnerTubeSearchURL = "https://www.youtube.com/youtubei/v1/search?prettyPrint=false"

// SearchFilter represents YouTube search filter options encoded into InnerTube params (`sp`).
type SearchFilter struct {
	Sort       string // "" (relevance) | "date" | "views"
	UploadDate string // "" | "today" | "week" | "month" | "year"
	Duration   string // "" | "short" | "medium" | "long"
	Type       string // "" | "video" | "channel" | "playlist" | "live"
}

// IsDefault reports whether no search filter or custom sort is active.
func (f SearchFilter) IsDefault() bool {
	return f.Sort == "" && f.UploadDate == "" && f.Duration == "" && f.Type == ""
}

// SearchPage holds a page of search results plus an optional continuation token.
type SearchPage struct {
	Videos       []model.Video
	Continuation string
}

// EncodeSearchParams encodes SearchFilter into YouTube's base64 protobuf `sp` parameter.
func EncodeSearchParams(f SearchFilter) string {
	if f.IsDefault() {
		return ""
	}
	var outer bytes.Buffer
	// Field 1 (varint): Sort
	switch f.Sort {
	case "date":
		writeProtoVarintField(&outer, 1, 2)
	case "views":
		writeProtoVarintField(&outer, 1, 3)
	}

	var inner bytes.Buffer
	// Inner field 1 (varint): Upload date
	switch f.UploadDate {
	case "today":
		writeProtoVarintField(&inner, 1, 2)
	case "week":
		writeProtoVarintField(&inner, 1, 3)
	case "month":
		writeProtoVarintField(&inner, 1, 4)
	case "year":
		writeProtoVarintField(&inner, 1, 5)
	}
	// Inner field 2 (varint): Result type
	switch f.Type {
	case "video":
		writeProtoVarintField(&inner, 2, 1)
	case "channel":
		writeProtoVarintField(&inner, 2, 2)
	case "playlist":
		writeProtoVarintField(&inner, 2, 3)
	}
	// Inner field 3 (varint): Duration
	switch f.Duration {
	case "long":
		writeProtoVarintField(&inner, 3, 2)
	case "short":
		writeProtoVarintField(&inner, 3, 4)
	case "medium":
		writeProtoVarintField(&inner, 3, 5)
	}
	// Inner field 8 (varint): Live
	if f.Type == "live" {
		writeProtoVarintField(&inner, 8, 1)
	}

	if inner.Len() > 0 {
		// Field 2 (length-delimited bytes)
		outer.WriteByte((2 << 3) | 2)
		writeVarint(&outer, uint64(inner.Len()))
		outer.Write(inner.Bytes())
	}

	if outer.Len() == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(outer.Bytes())
}

func writeProtoVarintField(buf *bytes.Buffer, fieldNum uint64, val uint64) {
	buf.WriteByte(byte(fieldNum << 3))
	writeVarint(buf, val)
}

func writeVarint(buf *bytes.Buffer, v uint64) {
	for v >= 0x80 {
		buf.WriteByte(byte(v) | 0x80)
		v >>= 7
	}
	buf.WriteByte(byte(v))
}

// InnerTubeSearch queries YouTube's public InnerTube /search endpoint in pure Go.
func InnerTubeSearch(ctx context.Context, client *http.Client, endpointURL, query string, filter SearchFilter, lang string) (SearchPage, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return SearchPage{}, nil
	}
	if client == nil {
		client = innertube.DefaultClient()
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultInnerTubeSearchURL
	}

	body := map[string]any{
		"context": innerTubeWebContext(lang),
		"query":   q,
	}
	if sp := EncodeSearchParams(filter); sp != "" {
		body["params"] = sp
	}

	doc, err := postInnerTubeJSON(ctx, client, endpoint, body)
	if err != nil {
		return SearchPage{}, err
	}
	return parseSearchResponse(doc), nil
}

// InnerTubeSearchContinue fetches the next page of InnerTube search results.
func InnerTubeSearchContinue(ctx context.Context, client *http.Client, endpointURL, continuation, lang string) (SearchPage, error) {
	tok := strings.TrimSpace(continuation)
	if tok == "" {
		return SearchPage{}, fmt.Errorf("empty search continuation token")
	}
	if client == nil {
		client = innertube.DefaultClient()
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultInnerTubeSearchURL
	}

	doc, err := postInnerTubeJSON(ctx, client, endpoint, map[string]any{
		"context":      innerTubeWebContext(lang),
		"continuation": tok,
	})
	if err != nil {
		return SearchPage{}, err
	}
	return parseSearchResponse(doc), nil
}

func parseSearchResponse(doc map[string]any) SearchPage {
	var page SearchPage
	seen := make(map[string]bool)

	appendUnique := func(v model.Video) {
		if v.ID == "" || v.Title == "" || seen[v.ID] {
			return
		}
		seen[v.ID] = true
		page.Videos = append(page.Videos, normalizeVideo(v))
	}

	parseItems := func(items []any) {
		for _, raw := range items {
			im, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if vr := mapAt(im, "videoRenderer"); vr != nil {
				if v, ok := parseSearchVideoRenderer(vr); ok {
					appendUnique(v)
				}
				continue
			}
			if pr := mapAt(im, "playlistRenderer"); pr != nil {
				if v, ok := parseSearchPlaylistRenderer(pr); ok {
					appendUnique(v)
				}
				continue
			}
			if lv := mapAt(im, "lockupViewModel"); lv != nil {
				if v, ok := parseLockupItem(lv); ok {
					appendUnique(v)
				}
				continue
			}
			if cr := mapAt(im, "channelRenderer"); cr != nil {
				if v, ok := parseSearchChannelRenderer(cr); ok {
					appendUnique(v)
				}
				continue
			}
			if tok := extractContinuationToken(im); tok != "" {
				page.Continuation = tok
			}
		}
	}

	sections := sliceAt(doc, "contents", "twoColumnSearchResultsRenderer", "primaryContents", "sectionListRenderer", "contents")
	for _, rawSec := range sections {
		sm, ok := rawSec.(map[string]any)
		if !ok {
			continue
		}
		if isec := mapAt(sm, "itemSectionRenderer"); isec != nil {
			parseItems(sliceAt(isec, "contents"))
			continue
		}
		if tok := extractContinuationToken(sm); tok != "" {
			page.Continuation = tok
		}
	}

	for _, rawCmd := range sliceAt(doc, "onResponseReceivedCommands") {
		cm, ok := rawCmd.(map[string]any)
		if !ok {
			continue
		}
		if items := sliceAt(cm, "appendContinuationItemsAction", "continuationItems"); len(items) > 0 {
			for _, raw := range items {
				im, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if isec := mapAt(im, "itemSectionRenderer"); isec != nil {
					parseItems(sliceAt(isec, "contents"))
					continue
				}
				if tok := extractContinuationToken(im); tok != "" {
					page.Continuation = tok
				}
			}
		}
	}

	return page
}

func parseSearchVideoRenderer(vr map[string]any) (model.Video, bool) {
	id := strings.TrimSpace(strAt(vr, "videoId"))
	title := strings.TrimSpace(extractText(vr["title"]))
	if id == "" || title == "" {
		return model.Video{}, false
	}
	channel := strings.TrimSpace(extractText(vr["ownerText"]))
	if channel == "" {
		channel = strings.TrimSpace(extractText(vr["longBylineText"]))
	}
	if channel == "" {
		channel = strings.TrimSpace(extractText(vr["shortBylineText"]))
	}
	channelID := extractBrowseID(vr["ownerText"])
	if channelID == "" {
		channelID = extractBrowseID(vr["longBylineText"])
	}
	duration := strings.TrimSpace(extractText(vr["lengthText"]))
	views := strings.TrimSpace(extractText(vr["shortViewCountText"]))
	if views == "" {
		views = strings.TrimSpace(extractText(vr["viewCountText"]))
	}
	published := strings.TrimSpace(extractText(vr["publishedTimeText"]))
	isLive := false
	for _, b := range sliceAt(vr, "badges") {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		style := strings.ToUpper(strAt(bm, "metadataBadgeRenderer", "style"))
		lbl := strings.ToUpper(strAt(bm, "metadataBadgeRenderer", "label"))
		if strings.Contains(style, "LIVE") || strings.Contains(lbl, "EN VIVO") || lbl == "LIVE" {
			isLive = true
		}
	}
	if !isLive && duration == "" && (strings.Contains(strings.ToLower(views), "viendo") || strings.Contains(strings.ToLower(views), "watching")) {
		isLive = true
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

func parseSearchPlaylistRenderer(pr map[string]any) (model.Video, bool) {
	id := strings.TrimSpace(strAt(pr, "playlistId"))
	title := strings.TrimSpace(extractText(pr["title"]))
	if id == "" || title == "" {
		return model.Video{}, false
	}
	channel := strings.TrimSpace(extractText(pr["longBylineText"]))
	if channel == "" {
		channel = strings.TrimSpace(extractText(pr["shortBylineText"]))
	}
	channelID := extractBrowseID(pr["longBylineText"])
	count := strings.TrimSpace(extractText(pr["videoCountText"]))
	if count == "" {
		if vc := strings.TrimSpace(strAt(pr, "videoCount")); vc != "" {
			count = vc + " videos"
		}
	}
	return model.Video{
		ID:        id,
		Title:     title,
		Channel:   channel,
		ChannelID: channelID,
		Duration:  count,
		Views:     "Playlist",
	}, true
}

func parseLockupItem(lv map[string]any) (model.Video, bool) {
	contentType := strings.ToUpper(strings.TrimSpace(strAt(lv, "contentType")))
	id := strings.TrimSpace(strAt(lv, "contentId"))
	if contentType == "LOCKUP_CONTENT_TYPE_PLAYLIST" || model.IsPlaylistID(id) {
		meta := mapAt(lv, "metadata", "lockupMetadataViewModel")
		title := strings.TrimSpace(strAt(meta, "title", "content"))
		if id == "" || title == "" {
			return model.Video{}, false
		}
		var channel string
		for _, rawRow := range sliceAt(meta, "metadata", "contentMetadataViewModel", "metadataRows") {
			if rm, ok := rawRow.(map[string]any); ok {
				for _, rp := range sliceAt(rm, "metadataParts") {
					if pm, ok := rp.(map[string]any); ok {
						if t := strings.TrimSpace(strAt(pm, "text", "content")); t != "" && !strings.Contains(strings.ToLower(t), "playlist") {
							channel = t
							break
						}
					}
				}
			}
			if channel != "" {
				break
			}
		}
		var badge string
		for _, ov := range sliceAt(lv, "contentImage", "collectionThumbnailViewModel", "primaryThumbnail", "thumbnailViewModel", "overlays") {
			if om, ok := ov.(map[string]any); ok {
				for _, b := range sliceAt(om, "thumbnailBottomOverlayViewModel", "badges") {
					if bm, ok := b.(map[string]any); ok {
						if t := strings.TrimSpace(strAt(bm, "thumbnailBadgeViewModel", "text")); t != "" {
							badge = t
							break
						}
					}
				}
			}
		}
		return model.Video{
			ID:       id,
			Title:    title,
			Channel:  channel,
			Duration: badge,
			Views:    "Playlist",
		}, true
	}
	return parseLockupVideo(lv)
}

func parseSearchChannelRenderer(cr map[string]any) (model.Video, bool) {
	chID := strings.TrimSpace(strAt(cr, "channelId"))
	title := strings.TrimSpace(extractText(cr["title"]))
	if chID == "" || title == "" {
		return model.Video{}, false
	}
	subs := strings.TrimSpace(extractText(cr["subscriberCountText"]))
	vidCount := strings.TrimSpace(extractText(cr["videoCountText"]))
	if subs == "" {
		subs = vidCount
	}
	return model.Video{
		ID:        chID,
		Title:     title,
		Channel:   title,
		ChannelID: chID,
		Duration:  "Canal",
		Views:     subs,
	}, true
}
