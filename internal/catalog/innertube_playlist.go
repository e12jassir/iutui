package catalog

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/model"
)

// PlaylistPage holds metadata and tracks for a YouTube playlist fetched via InnerTube /browse.
type PlaylistPage struct {
	ID           string
	Title        string
	Author       string
	CountText    string
	Videos       []model.Video
	Continuation string
}

// FetchYouTubePlaylist retrieves tracks inside a YouTube playlist (PL..., OLAK5uy_..., etc.).
func FetchYouTubePlaylist(ctx context.Context, client *http.Client, endpointURL, playlistID, lang string) (PlaylistPage, error) {
	pid := strings.TrimSpace(playlistID)
	if pid == "" {
		return PlaylistPage{}, fmt.Errorf("empty playlist id")
	}
	if client == nil {
		client = innertube.DefaultClient()
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultInnerTubeBrowseURL
	}
	browseID := pid
	if !strings.HasPrefix(browseID, "VL") {
		browseID = "VL" + browseID
	}

	doc, err := postInnerTubeJSON(ctx, client, endpoint, map[string]any{
		"context":  innerTubeWebContext(lang),
		"browseId": browseID,
	})
	if err != nil {
		return PlaylistPage{}, err
	}
	return parsePlaylistBrowseResponse(pid, doc), nil
}

// FetchYouTubePlaylistContinue fetches the next page of tracks for a YouTube playlist.
func FetchYouTubePlaylistContinue(ctx context.Context, client *http.Client, endpointURL, continuation, lang string) (PlaylistPage, error) {
	tok := strings.TrimSpace(continuation)
	if tok == "" {
		return PlaylistPage{}, fmt.Errorf("empty playlist continuation token")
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
		return PlaylistPage{}, err
	}
	return parsePlaylistBrowseResponse("", doc), nil
}

func parsePlaylistBrowseResponse(playlistID string, doc map[string]any) PlaylistPage {
	page := PlaylistPage{ID: playlistID}

	if hdr := mapAt(doc, "header", "playlistHeaderRenderer"); hdr != nil {
		page.Title = strings.TrimSpace(extractText(hdr["title"]))
		page.Author = strings.TrimSpace(extractText(hdr["ownerText"]))
		page.CountText = strings.TrimSpace(extractText(hdr["numVideosText"]))
	} else if ph := mapAt(doc, "header", "pageHeaderRenderer", "content", "pageHeaderViewModel"); ph != nil {
		page.Title = strings.TrimSpace(strAt(ph, "title", "dynamicTextViewModel", "text", "content"))
	}

	seen := make(map[string]bool)
	parseEntries := func(items []any) {
		for _, raw := range items {
			im, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if pvr := mapAt(im, "playlistVideoRenderer"); pvr != nil {
				id := strings.TrimSpace(strAt(pvr, "videoId"))
				title := strings.TrimSpace(extractText(pvr["title"]))
				if id == "" || title == "" || seen[id] {
					continue
				}
				seen[id] = true
				ch := strings.TrimSpace(extractText(pvr["shortBylineText"]))
				chID := extractBrowseID(pvr["shortBylineText"])
				dur := strings.TrimSpace(extractText(pvr["lengthText"]))
				views := strings.TrimSpace(extractText(pvr["videoInfo"]))
				page.Videos = append(page.Videos, normalizeVideo(model.Video{
					ID:        id,
					Title:     title,
					Channel:   ch,
					ChannelID: chID,
					Duration:  dur,
					Views:     views,
				}))
				continue
			}
			if tok := extractContinuationToken(im); tok != "" {
				page.Continuation = tok
			}
		}
	}

	for _, rawTab := range sliceAt(doc, "contents", "twoColumnBrowseResultsRenderer", "tabs") {
		tm, ok := rawTab.(map[string]any)
		if !ok {
			continue
		}
		for _, rawSec := range sliceAt(tm, "tabRenderer", "content", "sectionListRenderer", "contents") {
			sm, ok := rawSec.(map[string]any)
			if !ok {
				continue
			}
			for _, rawIs := range sliceAt(sm, "itemSectionRenderer", "contents") {
				ism, ok := rawIs.(map[string]any)
				if !ok {
					continue
				}
				if pvl := mapAt(ism, "playlistVideoListRenderer"); pvl != nil {
					parseEntries(sliceAt(pvl, "contents"))
				}
			}
		}
	}

	for _, rawEP := range sliceAt(doc, "onResponseReceivedActions") {
		ep, ok := rawEP.(map[string]any)
		if !ok {
			continue
		}
		if items := sliceAt(ep, "appendContinuationItemsAction", "continuationItems"); len(items) > 0 {
			parseEntries(items)
		}
	}

	return page
}
