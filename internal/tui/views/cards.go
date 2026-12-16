package views

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/download"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
)

func renderHomeGrid(s *app.State, th theme.Theme, tr thumbs.Renderer, width, height int, pal renderPalette) string {
	vs := s.Catalog().Views
	items := s.VisibleItems()
	if len(items) == 0 {
		if s.Syncing || s.RemoteChipLoading != "" {
			return renderLoadingBox(vs.LoadingVideos, tabLabel(s.ActiveTab, vs), s.AnimFrame, width, height, pal)
		}
		if s.HomeChip == 1 && s.LiveLoading[s.ActiveTab] {
			return renderLoadingBox(vs.LoadingLive, tabLabel(s.ActiveTab, vs), s.AnimFrame, width, height, pal)
		}
		msg := vs.EmptyView
		icon := "󰍉"
		if s.HomeChip == 1 {
			msg = vs.EmptyLive
			icon = "󰐊"
		}
		return renderEmptyState(icon, msg, width, height, pal)
	}

	cols := max(1, (width+cardGap)/(cardWidth+cardGap))
	actualCardW := (width - (cols-1)*cardGap) / cols
	if actualCardW < cardWidth {
		actualCardW = min(cardWidth, width)
	}

	totalRows := (len(items) + cols - 1) / cols

	startRow := s.ScrollOffset
	if startRow < 0 {
		startRow = 0
	}
	if startRow >= totalRows {
		startRow = max(0, totalRows-1)
	}

	gapStr := strings.Repeat(" ", cardGap)
	var gridRows []string
	renderedH := 0
	for r := startRow; r < totalRows && renderedH < height; r++ {
		var rowCards []string
		for c := 0; c < cols; c++ {
			idx := r*cols + c
			if idx >= len(items) {
				break
			}
			v := items[idx]
			thumbID := v.ID
			if app.IsLocalPlaylistID(v.ID) && v.Thumbnail != "" {
				thumbID = v.Thumbnail
			}
			tr.Prefetch(thumbID)
			selected := idx == s.SelectedIdx
			saved := s.SavedIDs[v.ID]
			liked := s.LikedIDs[v.ID]
			watched := s.HistoryIDs[v.ID]
			subbed := isChannelSubscribed(s, v)
			playing := isVideoPlaying(s, v)
			dlBadge := downloadProgressBadge(s, v.ID)
			card := renderCard(v, selected, saved, liked, watched, subbed, playing, dlBadge, s.VideoProgress(v.ID), th, tr, actualCardW, pal, vs)
			if c > 0 {
				rowCards = append(rowCards, gapStr)
			}
			rowCards = append(rowCards, card)
		}
		joinedRow := lipgloss.JoinHorizontal(lipgloss.Top, rowCards...)
		gridRows = append(gridRows, joinedRow)
		renderedH += lipgloss.Height(joinedRow)
	}

	return fitBlock(strings.Join(gridRows, "\n"), width, height)
}

func renderCard(v model.Video, selected, saved, liked, watched, subbed, playing bool, dlBadge string, progress float64, th theme.Theme, tr thumbs.Renderer, cardW int, pal renderPalette, vs i18n.ViewStrings) string {
	innerW := max(4, cardW-4) // border(2) + padding(2)
	thumbH := max(homeThumbH, min(11, innerW*9/32))

	// 1. Thumbnail block (isolated on its own rows, never overlapped).
	thumbID := v.ID
	if app.IsLocalPlaylistID(v.ID) && v.Thumbnail != "" {
		thumbID = v.Thumbnail
	}
	thumbStr := tr.Render(thumbID, innerW, thumbH)

	// 2. Meta badges row IMMEDIATELY BELOW the thumbnail.
	var badgeParts []string
	if v.IsLive {
		badgeParts = append(badgeParts, th.BadgeLive.Render(vs.BadgeLive))
	} else {
		dur := v.Duration
		if dur == "" {
			dur = "--:--"
		}
		badgeParts = append(badgeParts, th.BadgeDuration.Render(dur))
	}
	if liked {
		badgeParts = append(badgeParts, lipgloss.NewStyle().Foreground(lipgloss.Color("#1DB954")).Bold(true).Render("󰋑"))
	}
	if saved {
		badgeParts = append(badgeParts, lipgloss.NewStyle().Foreground(pal.yellow).Bold(true).Render("󰥔"))
	}
	if playing {
		badgeParts = append(badgeParts, lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(vs.BadgePlaying))
	} else if watched && progress <= 0 {
		badgeParts = append(badgeParts, lipgloss.NewStyle().Foreground(pal.dim).Render("󰄬"))
	}
	if dlBadge != "" {
		badgeParts = append(badgeParts, lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(dlBadge))
	}
	joinedBadges := strings.Join(badgeParts, " ")
	if progress > 0 && !v.IsLive {
		usedW := lipgloss.Width(joinedBadges)
		barW := innerW - usedW - 1
		if barW >= 4 {
			filled := int(float64(barW)*progress + 0.5)
			if filled < 1 {
				filled = 1
			}
			if filled > barW {
				filled = barW
			}
			redBar := lipgloss.NewStyle().Foreground(pal.red).Render(strings.Repeat("━", filled))
			dimBar := lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", barW-filled))
			joinedBadges = joinedBadges + " " + redBar + dimBar
		}
	}
	metaRow := truncateStyledLine(joinedBadges, innerW)

	// 3. Symmetric 2-line title + clean channel + views (no avatar box).
	titleLines := wrapTwoLines(v.Title, innerW)
	titleStyle := lipgloss.NewStyle().Foreground(pal.text).Bold(true)
	if selected {
		titleStyle = titleStyle.Foreground(pal.white)
	}
	line1 := titleLines[0]
	if line1 == "" {
		line1 = " "
	}
	line2 := titleLines[1]
	if line2 == "" {
		line2 = " "
	}
	t1 := titleStyle.Render(line1)
	t2 := titleStyle.Render(line2)

	// 4. Channel & views (suppress generic "YouTube" filler).
	chName := cleanChannelName(v.Channel)
	var ch string
	if chName == "" {
		ch = lipgloss.NewStyle().Foreground(pal.dim).Render("-")
	} else if subbed {
		chFg := pal.muted
		if selected {
			chFg = pal.text
		}
		ch = lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("★ ") +
			lipgloss.NewStyle().Foreground(chFg).Render(truncatePlain(chName, max(1, innerW-2)))
	} else {
		chFg := pal.muted
		if selected {
			chFg = pal.text
		}
		ch = lipgloss.NewStyle().Foreground(pal.dim).Render("󰀄 ") +
			lipgloss.NewStyle().Foreground(chFg).Render(truncatePlain(chName, max(1, innerW-2)))
	}

	vwText := strings.TrimSpace(formatViewsLine(v, vs))
	if vwText == "" {
		vwText = " "
	}
	vwFg := pal.dim
	if selected {
		vwFg = pal.muted
	}
	vw := lipgloss.NewStyle().Foreground(vwFg).Render(truncatePlain(vwText, innerW))

	body := strings.Join([]string{thumbStr, metaRow, t1, t2, ch, vw}, "\n")
	style := th.Card
	if selected {
		style = th.CardSelected
	} else if playing {
		style = th.Card.Border(lipgloss.RoundedBorder()).BorderForeground(pal.spotBorder)
	}
	return style.Width(max(1, cardW-2)).Height(thumbH + 5).Render(body)
}

func renderSearchList(s *app.State, th theme.Theme, tr thumbs.Renderer, width, height int, pal renderPalette) string {
	vs := s.Catalog().Views
	items := s.VisibleItems()
	if len(items) == 0 {
		if s.View == app.ViewPlaylist {
			if s.PlaylistPending {
				return renderLoadingBox(vs.LoadingPlaylist, s.PlaylistTitle, s.AnimFrame, width, height, pal)
			}
			return renderEmptyState("󰲸", vs.EmptyPlaylist, width, height, pal)
		}
		if s.View == app.ViewChannel {
			if s.ChannelPending {
				return renderLoadingBox(vs.LoadingChannel, s.ChannelTitle, s.AnimFrame, width, height, pal)
			}
			return renderEmptyState("󰗃", vs.EmptyChannel, width, height, pal)
		}
		if s.SearchPending {
			return renderLoadingBox(i18n.Format(vs.SearchingQuery, map[string]string{"query": s.SearchQuery}), vs.YouTubeResults, s.AnimFrame, width, height, pal)
		}
		msg := i18n.Format(vs.NoResultsFor, map[string]string{"query": s.SearchQuery})
		if s.SearchQuery == "" {
			msg = vs.PressSlashToSearch
		}
		return renderEmptyState("󰍉", msg, width, height, pal)
	}

	curIdx := s.ActiveListIndex()
	startIdx := s.ActiveListScroll()
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= len(items) {
		startIdx = max(0, len(items)-1)
	}

	var rows []string
	usedH := 0
	for i := startIdx; i < len(items) && usedH < height; i++ {
		v := items[i]
		tr.Prefetch(v.ID)
		dlBadge := downloadProgressBadge(s, v.ID)
		row := renderSearchRow(v, i == curIdx, s.SavedIDs[v.ID], s.LikedIDs[v.ID], s.HistoryIDs[v.ID], isChannelSubscribed(s, v), isVideoPlaying(s, v), dlBadge, s.VideoProgress(v.ID), th, tr, width, pal, vs)
		rows = append(rows, row)
		usedH += lipgloss.Height(row)
	}
	return fitBlock(strings.Join(rows, "\n"), width, height)
}

func renderSearchRow(v model.Video, selected, saved, liked, watched, subbed, playing bool, dlBadge string, progress float64, th theme.Theme, tr thumbs.Renderer, rowW int, pal renderPalette, vs i18n.ViewStrings) string {
	innerW := max(10, rowW-4)
	tw := min(searchThumbW, max(12, innerW/3))
	thumbStr := tr.Render(v.ID, tw, searchThumbH)

	infoW := max(8, innerW-tw-2)
	titleStyle := lipgloss.NewStyle().Foreground(pal.text).Bold(true)
	if selected {
		titleStyle = titleStyle.Foreground(pal.white)
	}
	titleLines := wrapTwoLines(v.Title, infoW)
	t1 := titleStyle.Render(titleLines[0])
	t2 := titleStyle.Render(titleLines[1])
	vwFg := pal.dim
	if selected {
		vwFg = pal.muted
	}
	views := lipgloss.NewStyle().Foreground(vwFg).Render(truncatePlain(formatViewsLine(v, vs), infoW))
	chName := cleanChannelName(v.Channel)
	var chLine string
	if chName == "" {
		chLine = lipgloss.NewStyle().Foreground(pal.dim).Render("-")
	} else if subbed {
		chFg := pal.muted
		if selected {
			chFg = pal.text
		}
		chLine = lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("★ ") +
			lipgloss.NewStyle().Foreground(chFg).Render(truncatePlain(chName, max(1, infoW-2)))
	} else {
		chFg := pal.muted
		if selected {
			chFg = pal.text
		}
		chLine = lipgloss.NewStyle().Foreground(pal.dim).Render("󰀄 ") +
			lipgloss.NewStyle().Foreground(chFg).Render(truncatePlain(chName, max(1, infoW-2)))
	}

	var badges []string
	if v.IsLive {
		badges = append(badges, th.BadgeLive.Render(vs.BadgeLive))
	} else {
		dur := v.Duration
		if dur == "" {
			dur = "--:--"
		}
		badges = append(badges, th.BadgeDuration.Render(dur))
	}
	if liked {
		badges = append(badges, lipgloss.NewStyle().Foreground(lipgloss.Color("#1DB954")).Bold(true).Render("󰋑"))
	}
	if saved {
		badges = append(badges, lipgloss.NewStyle().Foreground(pal.yellow).Bold(true).Render(vs.BadgeSaved))
	}
	if playing {
		badges = append(badges, lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(vs.BadgePlaying))
	} else if watched && progress <= 0 {
		badges = append(badges, lipgloss.NewStyle().Foreground(pal.dim).Render("󰄬"))
	}
	if dlBadge != "" {
		badges = append(badges, lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(dlBadge))
	}
	joinedBadges := strings.Join(badges, " ")
	if progress > 0 && !v.IsLive {
		usedW := lipgloss.Width(joinedBadges)
		barW := min(24, infoW-usedW-1)
		if barW >= 5 {
			filled := int(float64(barW)*progress + 0.5)
			if filled < 1 {
				filled = 1
			}
			if filled > barW {
				filled = barW
			}
			redBar := lipgloss.NewStyle().Foreground(pal.red).Render(strings.Repeat("━", filled))
			dimBar := lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", barW-filled))
			joinedBadges = joinedBadges + " " + redBar + dimBar
		}
	}
	badgeLine := truncateStyledLine(joinedBadges, infoW)

	rightCol := strings.Join([]string{t1, t2, views, chLine, badgeLine}, "\n")
	joined := lipgloss.JoinHorizontal(lipgloss.Top, thumbStr, "  ", rightCol)

	style := th.Card
	if selected {
		style = th.CardSelected
	} else if playing {
		style = th.Card.Border(lipgloss.RoundedBorder()).BorderForeground(pal.spotBorder)
	}
	return style.Width(max(1, rowW-2)).Render(joined)
}

func renderEmptyState(icon, msg string, width, height int, pal renderPalette) string {
	maxW := max(1, width-6)
	ic := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(icon)
	txt := lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(msg, maxW))
	block := lipgloss.JoinVertical(lipgloss.Center, ic, txt)
	if height < 4 {
		block = txt
	}
	placed := lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, block)
	return fitBlock(placed, width, height)
}

func isChannelSubscribed(s *app.State, v model.Video) bool {
	if s == nil || len(s.Subscriptions) == 0 {
		return false
	}
	cid := strings.TrimSpace(v.ChannelID)
	chName := cleanChannelName(v.Channel)
	for _, sub := range s.Subscriptions {
		trimmed := strings.TrimSpace(sub)
		if trimmed == "" {
			continue
		}
		if cid != "" && strings.EqualFold(trimmed, cid) {
			return true
		}
		if chName != "" && (strings.EqualFold(trimmed, chName) || strings.EqualFold(strings.TrimPrefix(trimmed, "@"), chName)) {
			return true
		}
		if lbl := strings.TrimSpace(s.SubscriptionLabels[sub]); lbl != "" && chName != "" && strings.EqualFold(lbl, chName) {
			return true
		}
	}
	return false
}

func formatViewsLine(v model.Video, vs i18n.ViewStrings) string {
	views := localizeViews(strings.TrimSpace(v.Views), vs)
	pub := formatRelativeDate(strings.TrimSpace(v.Published), vs)
	switch {
	case views != "" && pub != "":
		return views + " · " + pub
	case views != "":
		return views
	case pub != "":
		return pub
	default:
		return ""
	}
}

func localizeViews(raw string, vs i18n.ViewStrings) string {
	if raw == "" {
		return ""
	}
	if strings.HasSuffix(raw, " vistas") {
		return strings.TrimSuffix(raw, " vistas") + " " + vs.ViewsSuffix
	}
	if strings.HasSuffix(raw, " viendo") {
		return strings.TrimSuffix(raw, " viendo") + " " + vs.WatchingSuffix
	}
	return raw
}

func formatRelativeDate(raw string, vs i18n.ViewStrings) string {
	if raw == "" {
		return ""
	}
	layouts := []string{time.RFC3339, "2006-01-02", "20060102"}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			days := int(time.Since(t).Hours() / 24)
			switch {
			case days <= 0:
				hours := int(time.Since(t).Hours())
				if hours <= 1 {
					return vs.RelToday
				}
				return i18n.Format(vs.RelHoursAgo, map[string]string{"n": strconv.Itoa(hours)})
			case days == 1:
				return vs.RelYesterday
			case days < 7:
				return i18n.Format(vs.RelDaysAgo, map[string]string{"n": strconv.Itoa(days)})
			case days < 30:
				return i18n.Format(vs.RelWeeksAgo, map[string]string{"n": strconv.Itoa(days / 7)})
			case days < 365:
				return i18n.Format(vs.RelMonthsAgo, map[string]string{"n": strconv.Itoa(days / 30)})
			default:
				return i18n.Format(vs.RelYearsAgo, map[string]string{"n": strconv.Itoa(days / 365)})
			}
		}
	}
	return raw
}

func isVideoPlaying(s *app.State, v model.Video) bool {
	if !s.PlayerStatus.IsRunning {
		return false
	}
	if v.ID != "" && s.PlayerStatus.VideoID != "" {
		if s.PlayerStatus.VideoID == v.ID {
			return true
		}
		if seed := model.MixSeedVideoID(v.ID); seed != "" && seed == s.PlayerStatus.VideoID {
			return true
		}
	}
	if v.ID != "" && s.PlayerStatus.Title == "" && s.CurrentPlaying.ID == v.ID {
		return true
	}
	return s.PlayerStatus.Title != "" && s.PlayerStatus.Title == v.Title
}

func downloadProgressBadge(s *app.State, id string) string {
	if s == nil || len(s.DownloadProgress) == 0 || id == "" {
		return ""
	}
	it, ok := s.DownloadProgress[id]
	if !ok {
		return ""
	}
	switch it.Status {
	case download.StatusPending:
		return s.Catalog().Views.DownloadQueued
	case download.StatusDownloading:
		if spd := strings.TrimSpace(it.Speed); spd != "" {
			return fmt.Sprintf("⬇ %.0f%% · %s", it.Progress, spd)
		}
		return fmt.Sprintf("⬇ %.0f%%", it.Progress)
	default:
		return ""
	}
}
