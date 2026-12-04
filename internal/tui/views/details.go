package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/mattn/go-runewidth"
)

func renderDetailsSidePanel(s *app.State, th theme.Theme, width, height int, pal renderPalette) string {
	innerW := max(12, width-2)
	bodyH := max(1, height-2)
	content := buildDetailsContent(s, th, innerW, bodyH, pal)
	return renderSpotatuiPanel(s.Catalog().Views.DetailsPanelTitle, content, width, height, true, pal)
}

func renderDetailsOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	_, _, boxW, boxH := s.DetailsModalBounds()
	innerW := max(16, boxW-2)
	bodyH := max(3, boxH-2)
	content := buildDetailsContent(s, th, innerW, bodyH, pal)
	panel := renderSpotatuiPanel(s.Catalog().Views.DetailsPanelTitle, content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

func buildDetailsContent(s *app.State, _ theme.Theme, innerW, bodyH int, pal renderPalette) []string {
	vs := s.Catalog().Views
	lines := make([]string, 0, bodyH)

	// Row 1: Tab strip + close button
	tabs := []string{
		vs.DetailsTabInfo,
		fmt.Sprintf("%s", vs.DetailsTabComments),
		fmt.Sprintf("%s", vs.DetailsTabRelated),
	}
	if len(s.Comments) > 0 {
		tabs[1] = fmt.Sprintf("%s (%d)", vs.DetailsTabComments, len(s.Comments))
	}
	if len(s.Details.Related) > 0 {
		tabs[2] = fmt.Sprintf("%s (%d)", vs.DetailsTabRelated, len(s.Details.Related))
	}

	var tabParts []string
	for i, lbl := range tabs {
		st := lipgloss.NewStyle().Foreground(pal.muted).Padding(0, 1)
		if i == s.DetailsTab {
			st = lipgloss.NewStyle().Foreground(pal.spotAccent).Background(pal.surf).Bold(true).Padding(0, 1)
			lbl = "▸ " + lbl
		}
		tabParts = append(tabParts, st.Render(lbl))
	}
	scrollBadge := ""
	if (s.DetailsTab == 0 && s.DetailsScroll > 0) || (s.DetailsTab == 1 && s.CommentsScroll > 0) {
		scrollBadge = lipgloss.NewStyle().Foreground(pal.dim).Render("⇅ ")
	}
	closeBtn := scrollBadge + lipgloss.NewStyle().Foreground(pal.muted).Bold(true).Render("[✕]")
	tabStrip := strings.Join(tabParts, " ")
	maxTabW := max(8, innerW-lipgloss.Width(closeBtn)-2)
	tabStrip = truncateStyledLine(tabStrip, maxTabW)
	gap := max(1, innerW-lipgloss.Width(tabStrip)-lipgloss.Width(closeBtn)-1)
	lines = append(lines, " "+tabStrip+strings.Repeat(" ", gap-1)+closeBtn+" ")

	divider := lipgloss.NewStyle().Foreground(pal.spotBorder).Render(" " + strings.Repeat("─", max(1, innerW-2)))
	lines = append(lines, divider)

	areaH := max(1, bodyH-3) // header + divider + footer
	var body []string
	var footerText string

	switch s.DetailsTab {
	case 0:
		body = buildDetailsInfoBody(s, innerW, areaH, pal)
		footerText = vs.DetailsFooterInfo
	case 1:
		body = buildDetailsCommentsBody(s, innerW, areaH, pal)
		footerText = vs.DetailsFooterComments
	case 2:
		body = buildDetailsRelatedBody(s, innerW, areaH, pal)
		footerText = vs.DetailsFooterRelated
	}

	for i := 0; i < areaH; i++ {
		if i < len(body) {
			lines = append(lines, truncateStyledLine(body[i], innerW))
		} else {
			lines = append(lines, "")
		}
	}

	footer := " " + lipgloss.NewStyle().Foreground(pal.dim).Render(truncatePlain(footerText, max(6, innerW-2)))
	lines = append(lines, footer)
	return lines
}

func buildDetailsInfoBody(s *app.State, innerW, areaH int, pal renderPalette) []string {
	vs := s.Catalog().Views
	if s.DetailsLoading && s.Details.Description == "" && len(s.Details.Timestamps) == 0 {
		return []string{" " + lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(loadingSpinner(s.AnimFrame)+" "+vs.DetailsLoading)}
	}
	if s.DetailsErr != "" && s.Details.Description == "" {
		return []string{" " + lipgloss.NewStyle().Foreground(pal.red).Render(truncatePlain(s.DetailsErr, max(6, innerW-2)))}
	}

	var all []string
	title := strings.TrimSpace(s.Details.Title)
	if title == "" {
		title = strings.TrimSpace(s.DetailsVideo.Title)
	}
	titleSt := lipgloss.NewStyle().Foreground(pal.white).Bold(true)
	wrapW := max(8, innerW-2)
	for _, wl := range wrapLyricLine(title, wrapW) {
		all = append(all, " "+titleSt.Render(wl))
	}

	ch := strings.TrimSpace(s.Details.Channel)
	if ch == "" {
		ch = strings.TrimSpace(s.DetailsVideo.Channel)
	}
	if s.Details.Subscribers != "" {
		ch = ch + " · " + s.Details.Subscribers
	}
	if ch != "" {
		all = append(all, " "+lipgloss.NewStyle().Foreground(pal.spotAccent).Render(truncatePlain(ch, wrapW)))
	}

	var stats []string
	if s.Details.Views != "" {
		stats = append(stats, s.Details.Views)
	} else if s.DetailsVideo.Views != "" {
		stats = append(stats, s.DetailsVideo.Views)
	}
	if s.Details.Likes != "" {
		stats = append(stats, "👍 "+s.Details.Likes)
	}
	if s.Details.Published != "" {
		stats = append(stats, s.Details.Published)
	}
	if len(stats) > 0 {
		all = append(all, " "+lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(strings.Join(stats, " · "), wrapW)))
	}
	all = append(all, " "+lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", max(4, wrapW))))

	if len(s.Details.Timestamps) > 0 {
		all = append(all, " "+lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render(truncatePlain(vs.DetailsTimestampsHdr, wrapW)))
		maxShow := min(len(s.Details.Timestamps), 8)
		for i := 0; i < maxShow; i++ {
			ts := s.Details.Timestamps[i]
			if i == s.DetailsTimestampIdx {
				row := truncatePlain(fmt.Sprintf(" ▶ ⏱ %s  %s", ts.Label, ts.Title), innerW)
				pad := max(0, innerW-runewidth.StringWidth(row))
				all = append(all, lipgloss.NewStyle().Foreground(pal.white).Background(pal.surf).Bold(true).Render(row+strings.Repeat(" ", pad)))
			} else {
				lbl := lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render("⏱ " + ts.Label)
				ttl := lipgloss.NewStyle().Foreground(pal.text).Render(truncatePlain(ts.Title, max(4, wrapW-runewidth.StringWidth(ts.Label)-5)))
				all = append(all, "   "+lbl+"  "+ttl)
			}
		}
		all = append(all, "")
	}

	desc := strings.TrimSpace(s.Details.Description)
	if desc == "" {
		all = append(all, " "+lipgloss.NewStyle().Foreground(pal.dim).Render(vs.DetailsNoDesc))
	} else {
		descSt := lipgloss.NewStyle().Foreground(pal.text)
		for _, rawLine := range strings.Split(desc, "\n") {
			rawLine = strings.TrimSpace(rawLine)
			if rawLine == "" {
				all = append(all, "")
				continue
			}
			for _, wl := range wrapLyricLine(rawLine, wrapW) {
				all = append(all, " "+descSt.Render(wl))
			}
		}
	}

	if len(all) == 0 {
		return nil
	}
	maxStart := max(0, len(all)-areaH)
	start := max(0, min(maxStart, s.DetailsScroll))
	end := min(len(all), start+areaH)
	return all[start:end]
}

func buildDetailsCommentsBody(s *app.State, innerW, areaH int, pal renderPalette) []string {
	vs := s.Catalog().Views
	wrapW := max(8, innerW-2)

	sortLabel := vs.DetailsSortTop
	if s.CommentsSort == "newest" {
		sortLabel = vs.DetailsSortNewest
	}
	totalTxt := strings.TrimSpace(s.CommentsTotal)
	if totalTxt == "" {
		totalTxt = fmt.Sprintf("%d", len(s.Comments))
	}
	hdrLeft := lipgloss.NewStyle().Foreground(pal.muted).Render(" " + truncatePlain(totalTxt, max(6, wrapW-16)))
	hdrRight := lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render("[s: " + sortLabel + "]")
	gap := max(1, innerW-lipgloss.Width(hdrLeft)-lipgloss.Width(hdrRight)-1)
	topRow := hdrLeft + strings.Repeat(" ", gap) + hdrRight

	if s.CommentsLoading && len(s.Comments) == 0 {
		return []string{topRow, " " + lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(loadingSpinner(s.AnimFrame)+" "+vs.DetailsCommentsLoad)}
	}
	if s.CommentsErr != "" && len(s.Comments) == 0 {
		return []string{topRow, " " + lipgloss.NewStyle().Foreground(pal.red).Render(truncatePlain(s.CommentsErr, wrapW))}
	}
	if len(s.Comments) == 0 {
		return []string{topRow, " " + lipgloss.NewStyle().Foreground(pal.muted).Render(vs.DetailsCommentsEmpty)}
	}

	var rows []string
	for _, c := range s.Comments {
		railCol := pal.spotBorder
		if c.IsPinned || c.IsCreator {
			railCol = pal.spotAccent
		}
		rail := lipgloss.NewStyle().Foreground(railCol).Render("▎")

		var tags []string
		if c.IsPinned {
			tags = append(tags, lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render("📌 "+vs.DetailsPinned))
		}
		if c.IsCreator {
			tags = append(tags, lipgloss.NewStyle().Foreground(pal.yellow).Bold(true).Render("★ "+vs.DetailsCreator))
		}
		if c.IsHearted {
			tags = append(tags, lipgloss.NewStyle().Foreground(pal.red).Bold(true).Render("❤"))
		}
		authorSt := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true)
		if c.IsCreator {
			authorSt = lipgloss.NewStyle().Foreground(pal.yellow).Bold(true)
		}
		hdr := " " + rail + " " + authorSt.Render(truncatePlain(c.Author, max(6, wrapW-12)))
		if c.Published != "" {
			hdr += lipgloss.NewStyle().Foreground(pal.dim).Render(" · " + truncatePlain(c.Published, 18))
		}
		if len(tags) > 0 {
			hdr += "  " + strings.Join(tags, " ")
		}
		rows = append(rows, truncateStyledLine(hdr, innerW))

		textSt := lipgloss.NewStyle().Foreground(pal.text)
		textWrap := max(8, wrapW-3)
		for _, para := range strings.Split(c.Text, "\n") {
			para = strings.TrimSpace(para)
			if para == "" {
				continue
			}
			for _, wl := range wrapLyricLine(para, textWrap) {
				rows = append(rows, " "+rail+" "+textSt.Render(wl))
			}
		}

		var foot []string
		if c.Likes != "" {
			foot = append(foot, "👍 "+c.Likes)
		}
		if c.ReplyCount != "" {
			foot = append(foot, "💬 "+c.ReplyCount)
		}
		if len(foot) > 0 {
			rows = append(rows, " "+rail+" "+lipgloss.NewStyle().Foreground(pal.dim).Render(strings.Join(foot, "   ")))
		}
		rows = append(rows, "")
	}

	if s.CommentsMoreLoading {
		rows = append(rows, " "+lipgloss.NewStyle().Foreground(pal.spotAccent).Render(loadingSpinner(s.AnimFrame)+" "+vs.DetailsLoadingMore))
	} else if s.CommentsNextToken != "" {
		rows = append(rows, " "+lipgloss.NewStyle().Foreground(pal.ctrlBtn).Bold(true).Render(vs.DetailsLoadMoreHint))
	}

	bodySpace := max(1, areaH-1)
	maxStart := max(0, len(rows)-bodySpace)
	start := max(0, min(maxStart, s.CommentsScroll))
	end := min(len(rows), start+bodySpace)
	out := make([]string, 0, areaH)
	out = append(out, topRow)
	out = append(out, rows[start:end]...)
	return out
}

func buildDetailsRelatedBody(s *app.State, innerW, areaH int, pal renderPalette) []string {
	vs := s.Catalog().Views
	wrapW := max(8, innerW-2)
	if s.DetailsLoading && len(s.Details.Related) == 0 {
		return []string{" " + lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(loadingSpinner(s.AnimFrame)+" "+vs.DetailsLoading)}
	}
	if len(s.Details.Related) == 0 {
		return []string{" " + lipgloss.NewStyle().Foreground(pal.muted).Render(vs.DetailsRelatedEmpty)}
	}

	visItems := max(1, areaH/3)
	start := 0
	if s.DetailsRelatedIdx >= visItems {
		start = s.DetailsRelatedIdx - visItems + 1
	}
	end := min(len(s.Details.Related), start+visItems)

	var out []string
	for i := start; i < end; i++ {
		v := s.Details.Related[i]
		sel := i == s.DetailsRelatedIdx
		prefix := fmt.Sprintf(" %d. ", i+1)
		if sel {
			prefix = " ▸ "
		}
		tSt := lipgloss.NewStyle().Foreground(pal.text).Bold(sel)
		mSt := lipgloss.NewStyle().Foreground(pal.muted)
		if sel {
			tSt = lipgloss.NewStyle().Foreground(pal.white).Background(pal.surf).Bold(true)
			mSt = lipgloss.NewStyle().Foreground(pal.spotAccent).Background(pal.surf)
		}
		line1 := tSt.Render(truncatePlain(prefix+v.Title, innerW))
		meta := cleanChannelName(v.Channel)
		if meta == "" {
			meta = "-"
		}
		if v.Duration != "" {
			meta += " · " + v.Duration
		}
		if v.Views != "" {
			meta += " · " + v.Views
		}
		line2 := mSt.Render(truncatePlain("    "+meta, innerW))
		if sel {
			if rem := max(0, innerW-lipgloss.Width(line1)); rem > 0 {
				line1 += lipgloss.NewStyle().Background(pal.surf).Render(strings.Repeat(" ", rem))
			}
			if rem := max(0, innerW-lipgloss.Width(line2)); rem > 0 {
				line2 += lipgloss.NewStyle().Background(pal.surf).Render(strings.Repeat(" ", rem))
			}
		}
		out = append(out, line1, line2, "")
		_ = wrapW
	}
	return out
}
