package model

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Tab represents the active view category in the sidebar.
type Tab int

const (
	TabHome Tab = iota
	TabMusic
	TabSubscriptions
	TabDownloads
	TabHistory
	TabWatchLater
	TabLiked
	TabPlaylists
)

func (t Tab) String() string {
	switch t {
	case TabHome:
		return "Inicio"
	case TabMusic:
		return "Música"
	case TabSubscriptions:
		return "Suscripciones"
	case TabDownloads:
		return "Descargas"
	case TabHistory:
		return "Historial"
	case TabWatchLater:
		return "Ver más tarde"
	case TabLiked:
		return "Me gusta"
	case TabPlaylists:
		return "Playlists"
	default:
		return "Desconocido"
	}
}

// Icon returns the glyph representing the tab.
func (t Tab) Icon() string {
	switch t {
	case TabHome:
		return "🏠"
	case TabMusic:
		return "🎵"
	case TabSubscriptions:
		return "🔔"
	case TabDownloads:
		return "📥"
	case TabHistory:
		return "🕒"
	default:
		return "•"
	}
}

// Video represents a single YouTube video item in the feed.
type Video struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Channel   string `json:"channel"`
	ChannelID string `json:"channel_id,omitempty"`
	Duration  string `json:"duration"`
	Views     string `json:"views"`
	Published string `json:"published"`
	IsLive    bool   `json:"is_live"`
	Thumbnail string `json:"thumbnail,omitempty"`
	LocalPath string `json:"local_path,omitempty"`
}

// Badge returns the visual badge text (e.g. "[🔴 EN VIVO]" or "[05:18]").
func (v Video) Badge() string {
	if v.IsLive {
		return "🔴 EN VIVO"
	}
	if v.Duration != "" {
		return v.Duration
	}
	return "--:--"
}

func (v Video) String() string {
	return fmt.Sprintf("[%s] %s (%s)", v.ID, v.Title, v.Channel)
}

var playlistPrefixes = []string{"PL", "OLAK5uy_", "UU", "FL", "LP"}

// IsMixID reports whether id looks like a YouTube Mix identifier (e.g. RD...).
func IsMixID(id string) bool {
	trimmed := strings.TrimSpace(id)
	return strings.HasPrefix(trimmed, "RD") && len(trimmed) > 2
}

// IsPlaylistID reports whether id represents a YouTube playlist or Mix ID.
func IsPlaylistID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if IsMixID(trimmed) {
		return true
	}
	for _, prefix := range playlistPrefixes {
		if strings.HasPrefix(trimmed, prefix) && len(trimmed) > len(prefix) {
			return true
		}
	}
	return false
}

// MixSeedVideoID extracts the 11-character seed video ID from a YouTube Mix ID
// (such as RD<videoID>, RDAMVM<videoID>, RDMM<videoID>, RDVM<videoID>, RDAO<videoID>, or RDQM<videoID>).
func MixSeedVideoID(id string) string {
	trimmed := strings.TrimSpace(id)
	for _, prefix := range []string{"RDAMVM", "RDMM", "RDVM", "RDAO", "RDQM", "RD"} {
		if strings.HasPrefix(trimmed, prefix) && len(trimmed) == len(prefix)+11 {
			seed := trimmed[len(prefix):]
			if isValidVideoID(seed) {
				return seed
			}
		}
	}
	return ""
}

// BuildTargetURL builds the YouTube playback target URL, whether playlists are
// allowed, and the seed video ID (empty for non-seeded playlists).
func BuildTargetURL(id string, asMix bool) (url string, allowPlaylist bool, seedID string) {
	trimmed := strings.TrimSpace(id)
	if seed := MixSeedVideoID(trimmed); seed != "" {
		return "https://www.youtube.com/watch?v=" + seed + "&list=" + trimmed, true, seed
	}
	if IsPlaylistID(trimmed) {
		return "https://www.youtube.com/playlist?list=" + trimmed, true, ""
	}
	if asMix && trimmed != "" {
		return "https://www.youtube.com/watch?v=" + trimmed + "&list=RD" + trimmed, true, trimmed
	}
	return "https://www.youtube.com/watch?v=" + trimmed, false, trimmed
}

// ParseYouTubeURL recognizes YouTube video, short, live, playlist, or channel URLs
// pasted directly into search and returns (kind, id, startSeconds).
// kind is one of "video", "playlist", "channel", or "" if input is not a YouTube URL.
func ParseYouTubeURL(raw string) (kind string, id string, startSec int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\n\r") {
		return "", "", 0
	}
	candidate := trimmed
	lower := strings.ToLower(candidate)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
	case strings.HasPrefix(lower, "youtube.com/"),
		strings.HasPrefix(lower, "www.youtube.com/"),
		strings.HasPrefix(lower, "m.youtube.com/"),
		strings.HasPrefix(lower, "music.youtube.com/"),
		strings.HasPrefix(lower, "youtu.be/"):
		candidate = "https://" + candidate
	default:
		return "", "", 0
	}

	u, err := url.Parse(candidate)
	if err != nil {
		return "", "", 0
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	host = strings.TrimPrefix(host, "m.")
	q := u.Query()
	startSec = parseYouTubeTimeParam(q.Get("t"))
	if startSec == 0 {
		startSec = parseYouTubeTimeParam(q.Get("start"))
	}

	pathParts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if host == "youtu.be" {
		if len(pathParts) >= 1 && isValidVideoID(pathParts[0]) {
			return "video", pathParts[0], startSec
		}
		return "", "", 0
	}

	if host != "youtube.com" && host != "music.youtube.com" {
		return "", "", 0
	}

	if v := strings.TrimSpace(q.Get("v")); isValidVideoID(v) {
		return "video", v, startSec
	}
	if len(pathParts) >= 2 {
		switch pathParts[0] {
		case "shorts", "live", "embed":
			if isValidVideoID(pathParts[1]) {
				return "video", pathParts[1], startSec
			}
		case "channel":
			if strings.HasPrefix(pathParts[1], "UC") && len(pathParts[1]) >= 12 {
				return "channel", pathParts[1], 0
			}
		}
	}
	if len(pathParts) >= 1 && strings.HasPrefix(pathParts[0], "@") && len(pathParts[0]) > 1 {
		return "channel", pathParts[0], 0
	}
	if (len(pathParts) == 0 || pathParts[0] == "" || pathParts[0] == "playlist" || pathParts[0] == "watch") && strings.TrimSpace(q.Get("list")) != "" {
		return "playlist", strings.TrimSpace(q.Get("list")), 0
	}
	return "", "", 0
}

func isValidVideoID(id string) bool {
	if len(id) != 11 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func parseYouTubeTimeParam(raw string) int {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	total := 0
	cur := 0
	hasDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			cur = cur*10 + int(c-'0')
			hasDigit = true
			continue
		}
		if !hasDigit {
			return 0
		}
		switch c {
		case 'h':
			total += cur * 3600
		case 'm':
			total += cur * 60
		case 's':
			total += cur
		default:
			return 0
		}
		cur = 0
		hasDigit = false
	}
	if hasDigit {
		total += cur
	}
	if total < 0 {
		return 0
	}
	return total
}
