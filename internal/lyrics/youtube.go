package lyrics

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	defaultYouTubePlayerURL = "https://www.youtube.com/youtubei/v1/player?prettyPrint=false"
	youtubeAndroidUserAgent = "com.google.android.youtube/20.10.38 (Linux; U; Android 14) gzip"
)

type ytCaptionTrack struct {
	BaseURL      string `json:"baseUrl"`
	VssID        string `json:"vssId"`
	LanguageCode string `json:"languageCode"`
	Kind         string `json:"kind"`
	Name         struct {
		SimpleText string `json:"simpleText"`
		Runs       []struct {
			Text string `json:"text"`
		} `json:"runs"`
	} `json:"name"`
}

type ytPlayerRequest struct {
	Context ytPlayerContext `json:"context"`
	VideoID string          `json:"videoId"`
}

type ytPlayerContext struct {
	Client ytPlayerClient `json:"client"`
}

type ytPlayerClient struct {
	ClientName    string `json:"clientName"`
	ClientVersion string `json:"clientVersion"`
	HL            string `json:"hl"`
	GL            string `json:"gl"`
}

type ytPlayerResponse struct {
	VideoDetails struct {
		Title         string `json:"title"`
		Author        string `json:"author"`
		LengthSeconds string `json:"lengthSeconds"`
	} `json:"videoDetails"`
	Captions struct {
		PlayerCaptionsTracklistRenderer struct {
			CaptionTracks []ytCaptionTrack `json:"captionTracks"`
		} `json:"playerCaptionsTracklistRenderer"`
	} `json:"captions"`
}

type ytJSON3Response struct {
	Events []struct {
		TStartMs    int64 `json:"tStartMs"`
		DDurationMs int64 `json:"dDurationMs"`
		Segs        []struct {
			UTF8      string `json:"utf8"`
			TOffsetMs int64  `json:"tOffsetMs"`
		} `json:"segs"`
	} `json:"events"`
}

func isValidYouTubeVideoID(id string) bool {
	if len(id) != 11 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// FetchYouTubeCaptions fetches timed captions from YouTube's InnerTube player API
// and downloads the highest-ranked caption track in json3 (with XML fallback).
func FetchYouTubeCaptions(ctx context.Context, httpClient *http.Client, endpointURL, videoID, prefLang string) (TrackLyrics, error) {
	tl, _, err := fetchYouTubeCaptionsWithMeta(ctx, httpClient, endpointURL, videoID, prefLang, false)
	return tl, err
}

func fetchYouTubeCaptionsWithMeta(
	ctx context.Context,
	httpClient *http.Client,
	endpointURL, videoID, prefLang string,
	preferOriginalAudioLang bool,
) (TrackLyrics, float64, error) {
	if !isValidYouTubeVideoID(videoID) {
		return TrackLyrics{}, 0, ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TrackLyrics{}, 0, err
	}
	if httpClient == nil {
		httpClient = defaultHTTPClient
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		endpoint = defaultYouTubePlayerURL
	}

	normLang := normalizeCaptionLang(prefLang)

	reqBody, err := json.Marshal(ytPlayerRequest{
		Context: ytPlayerContext{
			Client: ytPlayerClient{
				ClientName:    "ANDROID",
				ClientVersion: "20.10.38",
				HL:            normLang,
				GL:            "CO",
			},
		},
		VideoID: videoID,
	})
	if err != nil {
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: marshal youtube request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: build youtube request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", youtubeAndroidUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, 0, ctxErr
		}
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: youtube player request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return TrackLyrics{}, 0, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: youtube player unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, 0, ctxErr
		}
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: read youtube player response: %w", err)
	}

	var playerResp ytPlayerResponse
	if err := json.Unmarshal(body, &playerResp); err != nil {
		return TrackLyrics{}, 0, fmt.Errorf("lyrics: decode youtube player response: %w", err)
	}

	var videoDuration float64
	if sec, parseErr := strconv.ParseFloat(strings.TrimSpace(playerResp.VideoDetails.LengthSeconds), 64); parseErr == nil && sec > 0 && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
		videoDuration = sec
	}

	tracks := playerResp.Captions.PlayerCaptionsTracklistRenderer.CaptionTracks
	if len(tracks) == 0 {
		return TrackLyrics{}, videoDuration, ErrNotFound
	}

	var (
		track ytCaptionTrack
		ok    bool
	)
	if preferOriginalAudioLang {
		track, ok = selectCaptionTrackOriginalFirst(tracks, prefLang)
	} else {
		track, ok = selectCaptionTrack(tracks, prefLang)
	}
	if !ok || strings.TrimSpace(track.BaseURL) == "" {
		return TrackLyrics{}, videoDuration, ErrNotFound
	}

	captionURL, err := url.Parse(strings.TrimSpace(track.BaseURL))
	if err != nil {
		return TrackLyrics{}, videoDuration, fmt.Errorf("lyrics: invalid caption url: %w", err)
	}
	q := captionURL.Query()
	q.Set("fmt", "json3")
	captionURL.RawQuery = q.Encode()

	capReq, err := http.NewRequestWithContext(ctx, http.MethodGet, captionURL.String(), nil)
	if err != nil {
		return TrackLyrics{}, videoDuration, fmt.Errorf("lyrics: build caption request: %w", err)
	}
	capReq.Header.Set("User-Agent", youtubeAndroidUserAgent)

	capResp, err := httpClient.Do(capReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, videoDuration, ctxErr
		}
		return TrackLyrics{}, videoDuration, fmt.Errorf("lyrics: youtube caption request failed: %w", err)
	}
	defer func() { _ = capResp.Body.Close() }()

	if capResp.StatusCode == http.StatusNotFound {
		return TrackLyrics{}, videoDuration, ErrNotFound
	}
	if capResp.StatusCode != http.StatusOK {
		return TrackLyrics{}, videoDuration, fmt.Errorf("lyrics: youtube caption unexpected status %d", capResp.StatusCode)
	}

	capBody, err := io.ReadAll(io.LimitReader(capResp.Body, maxResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TrackLyrics{}, videoDuration, ctxErr
		}
		return TrackLyrics{}, videoDuration, fmt.Errorf("lyrics: read youtube caption response: %w", err)
	}

	lines := ParseYouTubeJSON3(capBody)
	if len(lines) == 0 && bytes.Contains(bytes.TrimSpace(capBody), []byte("<")) {
		lines = ParseYouTubeTimedTextXML(capBody)
	}
	if len(lines) == 0 {
		return TrackLyrics{}, videoDuration, ErrNotFound
	}

	source := SourceYouTubeCC
	if isASRCaptionTrack(track) {
		source = SourceYouTubeASR
		lines = coalesceASRLines(lines)
	}
	if len(lines) == 0 {
		return TrackLyrics{}, videoDuration, ErrNotFound
	}

	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = l.Text
	}

	return TrackLyrics{
		Synced:     lines,
		Plain:      plain,
		TrackName:  strings.TrimSpace(playerResp.VideoDetails.Title),
		ArtistName: strings.TrimSpace(playerResp.VideoDetails.Author),
		Source:     source,
		Duration:   videoDuration,
		Language:   strings.TrimSpace(track.LanguageCode),
	}, videoDuration, nil
}

func isASRCaptionTrack(t ytCaptionTrack) bool {
	return strings.EqualFold(strings.TrimSpace(t.Kind), "asr") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(t.VssID)), "a.")
}

func detectOriginalAudioLang(tracks []ytCaptionTrack) string {
	for _, t := range tracks {
		if isASRCaptionTrack(t) {
			if lang := strings.TrimSpace(t.LanguageCode); lang != "" {
				return normalizeCaptionLang(lang)
			}
		}
	}
	return ""
}

func normalizeCaptionLang(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "auto" {
		return "es"
	}
	if idx := strings.IndexAny(s, "-_."); idx > 0 {
		s = s[:idx]
	}
	switch s {
	case "en":
		return "en"
	case "es":
		return "es"
	default:
		if len(s) >= 2 && len(s) <= 3 {
			return s
		}
		return "es"
	}
}

func selectCaptionTrack(tracks []ytCaptionTrack, prefLang string) (ytCaptionTrack, bool) {
	return selectCaptionTrackWithOrig(tracks, prefLang, "")
}

// selectCaptionTrackOriginalFirst prefers a manual caption track matching the
// video's original audio language (detected from the ASR track) over translated
// subtitles in the UI language (e.g. English manual CC for an English song even
// when UI language is Spanish).
func selectCaptionTrackOriginalFirst(tracks []ytCaptionTrack, prefLang string) (ytCaptionTrack, bool) {
	origLang := detectOriginalAudioLang(tracks)
	return selectCaptionTrackWithOrig(tracks, prefLang, origLang)
}

func selectCaptionTrackWithOrig(tracks []ytCaptionTrack, prefLang, origLang string) (ytCaptionTrack, bool) {
	pref := normalizeCaptionLang(prefLang)

	bestScore := -1
	var best ytCaptionTrack
	found := false

	for _, t := range tracks {
		if strings.TrimSpace(t.BaseURL) == "" {
			continue
		}
		score := scoreCaptionTrack(t, pref)
		if origLang != "" && !isASRCaptionTrack(t) && captionLangMatches(t.LanguageCode, origLang) {
			score = 110
		}
		if !found || score > bestScore {
			best = t
			bestScore = score
			found = true
		}
	}
	return best, found
}

func scoreCaptionTrack(t ytCaptionTrack, prefLang string) int {
	isASR := isASRCaptionTrack(t)
	matchesPref := captionLangMatches(t.LanguageCode, prefLang)
	matchesEn := captionLangMatches(t.LanguageCode, "en")

	if !isASR {
		if matchesPref {
			return 100
		}
		if matchesEn {
			return 90
		}
		return 80
	}

	if matchesPref {
		return 60
	}
	if matchesEn {
		return 50
	}
	return 40
}

func captionLangMatches(trackLang, targetLang string) bool {
	tl := strings.ToLower(strings.TrimSpace(trackLang))
	pl := strings.ToLower(strings.TrimSpace(targetLang))
	if tl == "" || pl == "" {
		return false
	}
	return tl == pl || strings.HasPrefix(tl, pl+"-")
}

// ParseYouTubeJSON3 parses YouTube's json3 caption payload into sanitized,
// chronologically sorted timestamped lines.
func ParseYouTubeJSON3(raw []byte) []Line {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	var doc ytJSON3Response
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	lines := make([]Line, 0, len(doc.Events))
	var sb strings.Builder
	for _, ev := range doc.Events {
		if len(ev.Segs) == 0 {
			continue
		}
		sb.Reset()
		hasWordOffsets := false
		for _, seg := range ev.Segs {
			sb.WriteString(seg.UTF8)
			if seg.TOffsetMs > 0 {
				hasWordOffsets = true
			}
		}
		text := sanitizeLyricLine(html.UnescapeString(sb.String()))
		if text == "" {
			continue
		}
		startSec := float64(ev.TStartMs) / 1000.0
		var endSec float64
		if ev.DDurationMs > 0 {
			endSec = float64(ev.TStartMs+ev.DDurationMs) / 1000.0
		}
		var words []WordCue
		if hasWordOffsets {
			words = make([]WordCue, 0, len(ev.Segs))
			for _, seg := range ev.Segs {
				cleaned := sanitizeWordCueText(html.UnescapeString(seg.UTF8))
				if cleaned == "" {
					continue
				}
				if len(words) == 0 {
					cleaned = strings.TrimLeft(cleaned, " ")
				} else if strings.HasSuffix(words[len(words)-1].Text, " ") && strings.HasPrefix(cleaned, " ") {
					cleaned = strings.TrimLeft(cleaned, " ")
				}
				if cleaned == "" {
					continue
				}
				cueTime := float64(ev.TStartMs+seg.TOffsetMs) / 1000.0
				if len(words) > 0 && cueTime < words[len(words)-1].Time {
					cueTime = words[len(words)-1].Time
				}
				words = append(words, WordCue{
					Time: cueTime,
					Text: cleaned,
				})
			}
			if len(words) > 0 {
				words[len(words)-1].Text = strings.TrimRight(words[len(words)-1].Text, " ")
			}
			if len(words) < 2 {
				words = nil
			}
		}
		lines = append(lines, Line{
			Time:    startSec,
			EndTime: endSec,
			Text:    text,
			Words:   words,
		})
	}

	return normalizeCaptionLines(lines)
}

// ParseYouTubeTimedTextXML parses both <timedtext format="3"><body><p t="ms">
// and legacy <transcript><text start="sec"> YouTube caption XML documents.
func ParseYouTubeTimedTextXML(raw []byte) []Line {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	dec := xml.NewDecoder(bytes.NewReader(raw))
	var lines []Line
	var buf strings.Builder
	inCue := false
	cueDepth := 0
	cueTime := 0.0
	cueEnd := 0.0

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}

		switch t := tok.(type) {
		case xml.StartElement:
			if !inCue {
				if ts, end, ok := parseXMLCueBounds(t); ok {
					inCue = true
					cueDepth = 1
					cueTime = ts
					cueEnd = end
					buf.Reset()
				}
				continue
			}
			cueDepth++
			if strings.EqualFold(t.Name.Local, "br") {
				buf.WriteByte(' ')
			}

		case xml.CharData:
			if inCue {
				buf.Write(t)
			}

		case xml.EndElement:
			if !inCue {
				continue
			}
			cueDepth--
			if cueDepth == 0 {
				inCue = false
				text := sanitizeLyricLine(html.UnescapeString(buf.String()))
				if text != "" {
					lines = append(lines, Line{
						Time:    cueTime,
						EndTime: cueEnd,
						Text:    text,
					})
				}
			}
		}
	}

	return normalizeCaptionLines(lines)
}

func parseXMLCueBounds(el xml.StartElement) (startSec, endSec float64, ok bool) {
	switch strings.ToLower(el.Name.Local) {
	case "p":
		var durMs float64
		for _, attr := range el.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "t":
				if ms, err := strconv.ParseFloat(strings.TrimSpace(attr.Value), 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
					startSec = ms / 1000.0
					ok = true
				}
			case "d":
				if d, err := strconv.ParseFloat(strings.TrimSpace(attr.Value), 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
					durMs = d
				}
			}
		}
		if ok && durMs > 0 {
			endSec = startSec + durMs/1000.0
		}
		return startSec, endSec, ok
	case "text":
		var durSec float64
		for _, attr := range el.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "start":
				if sec, err := strconv.ParseFloat(strings.TrimSpace(attr.Value), 64); err == nil && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
					startSec = sec
					ok = true
				}
			case "dur":
				if d, err := strconv.ParseFloat(strings.TrimSpace(attr.Value), 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
					durSec = d
				}
			}
		}
		if ok && durSec > 0 {
			endSec = startSec + durSec
		}
		return startSec, endSec, ok
	}
	return 0, 0, false
}

func normalizeCaptionLines(lines []Line) []Line {
	if len(lines) == 0 {
		return nil
	}

	sort.SliceStable(lines, func(i, j int) bool {
		return lines[i].Time < lines[j].Time
	})

	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		if len(out) > 0 {
			prev := &out[len(out)-1]
			// Deduplicate overlapping/adjacent identical cues (within 1.5s),
			// while preserving legitimate repeated chorus lines further apart.
			if strings.EqualFold(prev.Text, l.Text) && (l.Time-prev.Time) <= 1.5 {
				if l.EndTime > prev.EndTime {
					prev.EndTime = l.EndTime
				}
				continue
			}
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// coalesceASRLines merges choppy 1-2 word YouTube ASR fragments separated by
// short gaps into natural readable lyric phrases.
func coalesceASRLines(lines []Line) []Line {
	if len(lines) <= 1 {
		return lines
	}
	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		if len(out) == 0 {
			out = append(out, l)
			continue
		}
		prev := &out[len(out)-1]
		prevWords := len(strings.Fields(prev.Text))
		curWords := len(strings.Fields(l.Text))
		gap := l.Time - prev.Time
		combinedLen := len([]rune(prev.Text)) + 1 + len([]rune(l.Text))

		// Merge when either side is a tiny 1-2 word fragment and timing is tight.
		if (prevWords <= 2 || curWords <= 2) && gap >= 0 && gap <= 1.6 && combinedLen <= 54 && !endsWithSentencePunct(prev.Text) {
			if len(prev.Words) > 0 || len(l.Words) > 0 {
				if len(prev.Words) == 0 {
					prev.Words = []WordCue{{Time: prev.Time, Text: prev.Text}}
				}
				if len(l.Words) > 0 {
					merged := make([]WordCue, len(l.Words))
					copy(merged, l.Words)
					if !strings.HasSuffix(prev.Words[len(prev.Words)-1].Text, " ") && !strings.HasPrefix(merged[0].Text, " ") {
						merged[0].Text = " " + merged[0].Text
					}
					prev.Words = append(prev.Words, merged...)
				} else {
					sep := " "
					if strings.HasSuffix(prev.Words[len(prev.Words)-1].Text, " ") {
						sep = ""
					}
					prev.Words = append(prev.Words, WordCue{Time: l.Time, Text: sep + l.Text})
				}
			}
			prev.Text = prev.Text + " " + l.Text
			if l.EndTime > prev.EndTime {
				prev.EndTime = l.EndTime
			}
			continue
		}
		out = append(out, l)
	}
	return out
}

func endsWithSentencePunct(s string) bool {
	if s == "" {
		return false
	}
	last := s[len(s)-1]
	return last == '.' || last == '!' || last == '?'
}
