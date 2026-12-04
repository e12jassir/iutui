package catalog

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
)

const defaultInnerTubeBrowseURL = "https://www.youtube.com/youtubei/v1/browse?prettyPrint=false"

const (
	ChannelTabVideos    = "videos"
	ChannelTabPopular   = "popular"
	ChannelTabLive      = "live"
	ChannelTabPlaylists = "playlists"
)

// ChannelPage holds enriched YouTube channel metadata and a page of videos/playlists.
type ChannelPage struct {
	ChannelID    string
	Title        string
	Handle       string
	Subscribers  string
	Description  string
	Tab          string
	Videos       []model.Video
	Continuation string
}

func channelTabParams(tab string) string {
	switch tab {
	case ChannelTabLive:
		return "EgdzdHJlYW1z8gYECgJ6AA%3D%3D"
	case ChannelTabPlaylists:
		return "EglwbGF5bGlzdHPyBgoKCEIGCgIQaCIA"
	default:
		return "EgZ2aWRlb3PyBgQKAjoA"
	}
}

// FetchChannelTab fetches a channel tab ("videos", "popular", "live", "playlists")
// plus channel subscriber count and description from InnerTube /browse.
func FetchChannelTab(ctx context.Context, client *http.Client, endpointURL, channelID, tab, lang string) (ChannelPage, error) {
	cid := strings.TrimSpace(channelID)
	if cid == "" {
		return ChannelPage{}, fmt.Errorf("empty channel id")
	}
	if client == nil {
		client = innertube.DefaultClient()
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultInnerTubeBrowseURL
	}
	normTab := strings.ToLower(strings.TrimSpace(tab))
	if normTab == "" {
		normTab = ChannelTabVideos
	}

	doc, err := postInnerTubeJSON(ctx, client, endpoint, map[string]any{
		"context":  innerTubeWebContext(lang),
		"browseId": cid,
		"params":   channelTabParams(normTab),
	})
	if err != nil {
		return ChannelPage{}, err
	}

	page, popularToken := parseChannelBrowseResponse(cid, normTab, doc)
	if normTab == ChannelTabPopular {
		if popularToken != "" {
			if popPage, popErr := FetchChannelContinue(ctx, client, endpoint, popularToken, lang); popErr == nil && len(popPage.Videos) > 0 {
				page.Videos = popPage.Videos
				page.Continuation = popPage.Continuation
				return page, nil
			}
		}
		sortVideosByViewsDesc(page.Videos)
	}
	return page, nil
}

// FetchChannelContinue fetches the next page of channel items from an InnerTube continuation token.
func FetchChannelContinue(ctx context.Context, client *http.Client, endpointURL, continuation, lang string) (ChannelPage, error) {
	tok := strings.TrimSpace(continuation)
	if tok == "" {
		return ChannelPage{}, fmt.Errorf("empty channel continuation token")
	}
	if client == nil {
		client = innertube.DefaultClient()
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultInnerTubeBrowseURL
	}
	doc, err := postInnerTubeJSON(ctx, client, endpoint, map[string]any{
		"context":      innerTubeWebContext(lang),
		"continuation": tok,
	})
	if err != nil {
		return ChannelPage{}, err
	}
	page, _ := parseChannelBrowseResponse("", "", doc)
	return page, nil
}

func parseChannelBrowseResponse(channelID, tab string, doc map[string]any) (ChannelPage, string) {
	page := ChannelPage{ChannelID: channelID, Tab: tab}
	var popularToken string

	if meta := mapAt(doc, "metadata", "channelMetadataRenderer"); meta != nil {
		page.Title = strings.TrimSpace(strAt(meta, "title"))
		page.Description = strings.TrimSpace(strAt(meta, "description"))
		if id := strings.TrimSpace(strAt(meta, "externalId")); id != "" {
			page.ChannelID = id
		}
	}

	if ph := mapAt(doc, "header", "pageHeaderRenderer", "content", "pageHeaderViewModel"); ph != nil {
		if t := strings.TrimSpace(strAt(ph, "title", "dynamicTextViewModel", "text", "content")); t != "" && page.Title == "" {
			page.Title = t
		}
		for _, rawRow := range sliceAt(ph, "metadata", "contentMetadataViewModel", "metadataRows") {
			rm, ok := rawRow.(map[string]any)
			if !ok {
				continue
			}
			for _, rp := range sliceAt(rm, "metadataParts") {
				pm, ok := rp.(map[string]any)
				if !ok {
					continue
				}
				txt := strings.TrimSpace(strAt(pm, "text", "content"))
				if txt == "" {
					continue
				}
				lower := strings.ToLower(txt)
				if strings.HasPrefix(txt, "@") && page.Handle == "" {
					page.Handle = txt
				} else if (strings.Contains(lower, "suscriptor") || strings.Contains(lower, "subscriber")) && page.Subscribers == "" {
					page.Subscribers = txt
				}
			}
		}
		if page.Description == "" {
			page.Description = strings.TrimSpace(strAt(ph, "description", "descriptionPreviewViewModel", "description", "content"))
		}
	}

	seen := make(map[string]bool)
	appendUnique := func(v model.Video) {
		if v.ID == "" || v.Title == "" || seen[v.ID] {
			return
		}
		if v.Channel == "" {
			v.Channel = page.Title
		}
		if v.ChannelID == "" {
			v.ChannelID = page.ChannelID
		}
		seen[v.ID] = true
		page.Videos = append(page.Videos, normalizeVideo(v))
	}

	parseGridItem := func(im map[string]any) {
		if ri := mapAt(im, "richItemRenderer", "content"); ri != nil {
			if vr := mapAt(ri, "videoRenderer"); vr != nil {
				if v, ok := parseSearchVideoRenderer(vr); ok {
					appendUnique(v)
				}
				return
			}
			if lv := mapAt(ri, "lockupViewModel"); lv != nil {
				if v, ok := parseLockupItem(lv); ok {
					appendUnique(v)
				}
				return
			}
			if gpl := mapAt(ri, "gridPlaylistRenderer"); gpl != nil {
				if v, ok := parseSearchPlaylistRenderer(gpl); ok {
					appendUnique(v)
				}
				return
			}
			if pr := mapAt(ri, "playlistRenderer"); pr != nil {
				if v, ok := parseSearchPlaylistRenderer(pr); ok {
					appendUnique(v)
				}
				return
			}
		}
		if lv := mapAt(im, "lockupViewModel"); lv != nil {
			if v, ok := parseLockupItem(lv); ok {
				appendUnique(v)
			}
			return
		}
		if gpl := mapAt(im, "gridPlaylistRenderer"); gpl != nil {
			if v, ok := parseSearchPlaylistRenderer(gpl); ok {
				appendUnique(v)
			}
			return
		}
		if gvr := mapAt(im, "gridVideoRenderer"); gvr != nil {
			if v, ok := parseSearchVideoRenderer(gvr); ok {
				appendUnique(v)
			}
			return
		}
		if tok := extractContinuationToken(im); tok != "" {
			page.Continuation = tok
		}
	}

	tabs := sliceAt(doc, "contents", "twoColumnBrowseResultsRenderer", "tabs")
	for _, rawTab := range tabs {
		tm, ok := rawTab.(map[string]any)
		if !ok {
			continue
		}
		tr := mapAt(tm, "tabRenderer")
		if tr == nil || !boolAt(tr, "selected") {
			continue
		}
		if rg := mapAt(tr, "content", "richGridRenderer"); rg != nil {
			chips := sliceAt(rg, "header", "feedFilterChipBarRenderer", "contents")
			if len(chips) > 1 {
				if cm, ok := chips[1].(map[string]any); ok {
					popularToken = strings.TrimSpace(strAt(cm, "chipCloudChipRenderer", "navigationEndpoint", "continuationCommand", "token"))
				}
			}
			for _, rawItem := range sliceAt(rg, "contents") {
				if im, ok := rawItem.(map[string]any); ok {
					parseGridItem(im)
				}
			}
		}
		for _, rawSec := range sliceAt(tr, "content", "sectionListRenderer", "contents") {
			sm, ok := rawSec.(map[string]any)
			if !ok {
				continue
			}
			for _, rawIs := range sliceAt(sm, "itemSectionRenderer", "contents") {
				ism, ok := rawIs.(map[string]any)
				if !ok {
					continue
				}
				for _, rawGrid := range sliceAt(ism, "gridRenderer", "items") {
					if gi, ok := rawGrid.(map[string]any); ok {
						parseGridItem(gi)
					}
				}
				if tok := extractContinuationToken(ism); tok != "" {
					page.Continuation = tok
				}
			}
			if tok := extractContinuationToken(sm); tok != "" {
				page.Continuation = tok
			}
		}
	}

	for _, rawEP := range sliceAt(doc, "onResponseReceivedActions") {
		ep, ok := rawEP.(map[string]any)
		if !ok {
			continue
		}
		for _, raw := range sliceAt(ep, "appendContinuationItemsAction", "continuationItems") {
			if im, ok := raw.(map[string]any); ok {
				parseGridItem(im)
			}
		}
		for _, raw := range sliceAt(ep, "reloadContinuationItemsCommand", "continuationItems") {
			if im, ok := raw.(map[string]any); ok {
				parseGridItem(im)
			}
		}
	}

	return page, popularToken
}

func sortVideosByViewsDesc(videos []model.Video) {
	if len(videos) <= 1 {
		return
	}
	sort.SliceStable(videos, func(i, j int) bool {
		return parseApproxViews(videos[i].Views) > parseApproxViews(videos[j].Views)
	})
}

func parseApproxViews(raw string) float64 {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	mult := 1.0
	switch {
	case strings.Contains(s, " m") || strings.Contains(s, "m "):
		mult = 1e6
	case strings.Contains(s, " k") || strings.Contains(s, "k "):
		mult = 1e3
	}
	var numBuf strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			numBuf.WriteRune(r)
		} else if (r == '.' || r == ',') && numBuf.Len() > 0 {
			if mult > 1 {
				numBuf.WriteRune('.')
			}
		} else if numBuf.Len() > 0 && r != ' ' {
			break
		}
	}
	if numBuf.Len() == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(numBuf.String(), 64)
	if err != nil {
		return 0
	}
	return v * mult
}
