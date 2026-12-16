package views

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
	"github.com/mattn/go-runewidth"
)

func isLyricsInstrumentalGap(lines []lyrics.Line, active int, pos float64) bool {
	return app.IsLyricsInstrumentalGap(lines, active, pos)
}

// lyricsBreakLabel returns the instrumental break indicator with a live m:ss
// countdown to the next vocal entry when >= 1.5s remain.
func lyricsBreakLabel(base string, lines []lyrics.Line, active int, pos float64) string {
	var nextTime float64
	if active < 0 && len(lines) > 0 {
		nextTime = lines[0].Time
	} else if active >= 0 && active+1 < len(lines) {
		nextTime = lines[active+1].Time
	}
	if nextTime > pos {
		rem := nextTime - pos
		if rem >= 1.5 {
			secs := int(math.Ceil(rem))
			return fmt.Sprintf("%s  %d:%02d", base, secs/60, secs%60)
		}
	}
	return base
}

// activeLineProgress estimates [0, 1] vocal sweep progress across lines[active]
// using explicit EndTime or the next line's timestamp (clamped to a natural vocal span).
func activeLineProgress(lines []lyrics.Line, active int, pos float64) float64 {
	if active < 0 || active >= len(lines) {
		return 0
	}
	cur := lines[active]
	elapsed := pos - cur.Time
	if elapsed <= 0 {
		return 0
	}
	dur := 4.0
	if cur.EndTime > cur.Time {
		dur = cur.EndTime - cur.Time
	} else if active+1 < len(lines) {
		dur = lines[active+1].Time - cur.Time
	}
	if dur < 1.2 {
		dur = 1.2
	} else if dur > 9.0 {
		dur = 9.0
	}
	p := elapsed / dur
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

func isGraphemeExtender(r rune) bool {
	if runewidth.RuneWidth(r) == 0 || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
		return true
	}
	switch {
	case r == '\u200c' || r == '\u200d' || r == '\u20e3':
		return true
	case r >= 0xFE00 && r <= 0xFE0F:
		return true
	case r >= 0xE0100 && r <= 0xE01EF:
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF:
		return true
	case r >= 0xE0020 && r <= 0xE007F:
		return true
	}
	return false
}

// splitGraphemeClusters groups zero-width combining marks, variation selectors,
// ZWJ emoji sequences, skin-tone modifiers, and regional indicator pairs with
// their base rune so karaoke sweeps never split a single user-perceived character.
func splitGraphemeClusters(s string) []string {
	if s == "" {
		return nil
	}
	var clusters []string
	joinNext := false
	prevRegional := false
	for _, r := range s {
		isExt := isGraphemeExtender(r)
		isRegional := r >= 0x1F1E6 && r <= 0x1F1FF
		if len(clusters) > 0 && (isExt || joinNext || (isRegional && prevRegional)) {
			clusters[len(clusters)-1] += string(r)
			joinNext = (r == '\u200d')
			if isRegional && prevRegional {
				prevRegional = false
			} else if !isExt {
				prevRegional = false
			}
			continue
		}
		clusters = append(clusters, string(r))
		joinNext = (r == '\u200d' || isExt)
		prevRegional = isRegional
	}
	return clusters
}

// renderKaraokeWrapped renders wrapped rows of the active verse with a smooth
// left-to-right sweep from sungStyle (accent) to unsungStyle (bright white).
func renderKaraokeWrapped(wrapped []string, progress float64, firstPrefix, contPrefix string, sungStyle, unsungStyle lipgloss.Style) []string {
	totalClusters := 0
	clusterLines := make([][]string, len(wrapped))
	for i, w := range wrapped {
		cl := splitGraphemeClusters(w)
		clusterLines[i] = cl
		totalClusters += len(cl)
	}
	if totalClusters == 0 {
		return nil
	}
	litTotal := int(math.Round(progress * float64(totalClusters)))
	if litTotal < 1 && progress > 0.02 {
		litTotal = 1
	}
	if litTotal > totalClusters {
		litTotal = totalClusters
	}

	out := make([]string, 0, len(wrapped))
	consumed := 0
	for wi, cl := range clusterLines {
		prefix := contPrefix
		if wi == 0 {
			prefix = firstPrefix
		}
		prefixStyled := sungStyle.Render(prefix)
		lineLit := litTotal - consumed
		consumed += len(cl)
		switch {
		case lineLit <= 0:
			out = append(out, prefixStyled+unsungStyle.Render(strings.Join(cl, "")))
		case lineLit >= len(cl):
			out = append(out, prefixStyled+sungStyle.Render(strings.Join(cl, "")))
		default:
			out = append(out, prefixStyled+sungStyle.Render(strings.Join(cl[:lineLit], ""))+unsungStyle.Render(strings.Join(cl[lineLit:], "")))
		}
	}
	return out
}

func lyricsHeaderParts(s *app.State) (title, artist string) {
	title, artist, _ = s.LyricsHeaderAndSubtitle()
	return title, artist
}

func buildLyricsContent(s *app.State, innerW, bodyH int, pal renderPalette) []string {
	vs := s.Catalog().Views
	if s.LyricsLoading {
		return []string{
			"",
			" " + lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(loadingSpinner(s.AnimFrame)+" "+vs.LyricsSearching),
			" " + lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(s.LyricsTrack, max(1, innerW-2))),
		}
	}
	if s.LyricsErr != "" {
		rows := []string{""}
		if trk := strings.TrimSpace(s.LyricsTrack); trk != "" {
			rows = append(rows, " "+lipgloss.NewStyle().Foreground(pal.white).Bold(true).Render(truncatePlain(trk, max(1, innerW-2))))
			rows = append(rows, "")
		}
		rows = append(rows,
			" "+lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(s.LyricsErr, max(1, innerW-2))),
			"",
			" "+lipgloss.NewStyle().Foreground(pal.dim).Render(truncatePlain(vs.LyricsTryAltHint, max(1, innerW-2))),
		)
		return rows
	}

	title, artist := lyricsHeaderParts(s)
	var lines []string
	if title != "" {
		lines = append(lines, " "+lipgloss.NewStyle().Foreground(pal.white).Bold(true).Render(truncatePlain(title, max(1, innerW-2))))
	}
	metaParts := make([]string, 0, 3)
	if artist != "" {
		metaParts = append(metaParts, artist)
	}
	if math.Abs(s.LyricsOffset) >= 0.05 {
		metaParts = append(metaParts, fmt.Sprintf("⏱ %+.1fs", s.LyricsOffset))
	}
	if s.LyricsScroll != 0 {
		metaParts = append(metaParts, vs.LyricsManualScrollTag)
	}
	if len(metaParts) > 0 {
		lines = append(lines, " "+lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(strings.Join(metaParts, " · "), max(1, innerW-2))))
	}
	if len(lines) > 0 {
		ruleW := max(4, innerW-2)
		lines = append(lines, " "+lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", ruleW)))
	}

	availLines := max(1, bodyH-len(lines))
	if len(s.Lyrics.Synced) > 0 {
		effectivePos := s.PlayerStatus.TimePos + s.LyricsOffset
		active := lyrics.ActiveLineIndex(s.Lyrics.Synced, effectivePos)
		inBreak := isLyricsInstrumentalGap(s.Lyrics.Synced, active, effectivePos)
		breakLabel := lyricsBreakLabel(vs.LyricsInstrumental, s.Lyrics.Synced, active, effectivePos)

		wrapW := max(8, innerW-4)
		activeStyle := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true)
		nextStyle := lipgloss.NewStyle().Foreground(pal.text)
		futureStyle := lipgloss.NewStyle().Foreground(pal.muted)
		pastStyle := lipgloss.NewStyle().Foreground(pal.dim)

		var displayRows []string
		activeStartRow := 0
		if active < 0 && inBreak {
			activeStartRow = len(displayRows)
			displayRows = append(displayRows, " "+activeStyle.Render("  "+breakLabel))
			displayRows = append(displayRows, "")
		}
		for i, l := range s.Lyrics.Synced {
			if i > 0 && (l.Time-s.Lyrics.Synced[i-1].Time) >= 10.0 {
				displayRows = append(displayRows, "")
			}
			isCurrent := i == active && !inBreak
			if i == active {
				activeStartRow = len(displayRows)
			}
			wrapped := wrapLyricLine(l.Text, wrapW)
			for wi, wline := range wrapped {
				switch {
				case isCurrent:
					prefix := "  "
					if wi == 0 {
						prefix = "▶ "
					}
					displayRows = append(displayRows, " "+activeStyle.Render(prefix+wline))
				case i < active || (i == active && inBreak):
					displayRows = append(displayRows, " "+pastStyle.Render("  "+wline))
				case i == active+1:
					displayRows = append(displayRows, " "+nextStyle.Render("  "+wline))
				default:
					displayRows = append(displayRows, " "+futureStyle.Render("  "+wline))
				}
			}
			if i == active && inBreak {
				activeStartRow = len(displayRows)
				displayRows = append(displayRows, " "+activeStyle.Render("  "+breakLabel))
			}
		}
		if len(displayRows) == 0 {
			return append(lines, " "+lipgloss.NewStyle().Foreground(pal.muted).Render(vs.LyricsUnavailable))
		}
		maxStart := max(0, len(displayRows)-availLines)
		start := activeStartRow - availLines/3 + s.LyricsScroll
		if start < 0 {
			start = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end := min(len(displayRows), start+availLines)
		return append(lines, displayRows[start:end]...)
	}

	if len(s.Lyrics.Plain) > 0 {
		wrapW := max(8, innerW-3)
		plainStyle := lipgloss.NewStyle().Foreground(pal.text)
		var displayRows []string
		for _, l := range s.Lyrics.Plain {
			for _, wline := range wrapLyricLine(l, wrapW) {
				displayRows = append(displayRows, "  "+plainStyle.Render(wline))
			}
		}
		if len(displayRows) == 0 {
			return append(lines, " "+lipgloss.NewStyle().Foreground(pal.muted).Render(vs.LyricsUnavailable))
		}
		maxStart := max(0, len(displayRows)-availLines)
		start := s.LyricsScroll
		if s.PlayerStatus.Duration > 0 && maxStart > 0 {
			ratio := s.PlayerStatus.TimePos / s.PlayerStatus.Duration
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			start = int(ratio*float64(maxStart)) + s.LyricsScroll
		}
		if start < 0 {
			start = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end := min(len(displayRows), start+availLines)
		return append(lines, displayRows[start:end]...)
	}

	return append(lines, " "+lipgloss.NewStyle().Foreground(pal.muted).Render(vs.LyricsUnavailable))
}

func wrapLyricLine(text string, maxW int) []string {
	return app.WrapLyricLine(text, maxW)
}

func renderLyricsPanel(s *app.State, _ theme.Theme, width, height int, pal renderPalette) string {
	innerW := max(4, width-2)
	bodyH := max(1, height-2)
	content := buildLyricsContent(s, innerW, bodyH, pal)
	return renderSpotatuiPanel(s.Catalog().Views.LyricsPanelTitle, content, width, height, true, pal)
}

func renderLyricsOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, boxH := s.LyricsOverlayBounds()
	innerW := boxW - 4
	content := append([]string{lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(vs.LyricsPanelTitle)}, buildLyricsContent(s, innerW, boxH-3, pal)...)
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(content, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}

func renderLyricsProgressDock(s *app.State, maxW int, pal renderPalette) string {
	if s.Toast != "" {
		return lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(truncatePlain(s.Toast, maxW))
	}
	icon := "󰎈"
	iconCol := pal.spotAccent
	if s.PlayerStatus.Paused {
		icon = "󰏤"
		iconCol = pal.yellow
	}
	posStr := formatClock(s.PlayerStatus.TimePos)
	durStr := formatClock(s.PlayerStatus.Duration)
	barW := max(8, min(maxW-len(posStr)-len(durStr)-8, 44))
	ratio := 0.0
	if s.PlayerStatus.Duration > 0 {
		ratio = s.PlayerStatus.TimePos / s.PlayerStatus.Duration
		if ratio < 0 {
			ratio = 0
		} else if ratio > 1 {
			ratio = 1
		}
	}
	filled := int(math.Round(ratio * float64(barW)))
	if filled > barW {
		filled = barW
	}
	empty := max(0, barW-filled)
	var bar string
	if filled > 0 {
		bar = lipgloss.NewStyle().Foreground(pal.spotAccent).Render(strings.Repeat("━", max(0, filled-1))+"●") +
			lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", empty))
	} else {
		bar = lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", barW))
	}
	return lipgloss.NewStyle().Foreground(iconCol).Bold(true).Render(icon) + "  " +
		lipgloss.NewStyle().Foreground(pal.muted).Render(posStr) + "  " +
		bar + "  " +
		lipgloss.NewStyle().Foreground(pal.dim).Render(durStr)
}

func buildFullscreenLyricsStage(s *app.State, stageW, stageH int, centered bool, pal renderPalette) []string {
	vs := s.Catalog().Views
	align := func(styled string) string {
		w := lipgloss.Width(styled)
		if w >= stageW {
			return truncateStyledLine(styled, stageW)
		}
		if centered {
			return strings.Repeat(" ", (stageW-w)/2) + styled
		}
		return " " + styled
	}

	var stageRows []string
	switch {
	case s.LyricsLoading:
		padTop := max(0, (stageH-2)/2)
		for i := 0; i < padTop; i++ {
			stageRows = append(stageRows, "")
		}
		stageRows = append(stageRows, align(lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render(loadingSpinner(s.AnimFrame)+" "+vs.LyricsSearching)))

	case s.LyricsErr != "":
		padTop := max(0, (stageH-3)/2)
		for i := 0; i < padTop; i++ {
			stageRows = append(stageRows, "")
		}
		stageRows = append(stageRows, align(lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(s.LyricsErr, stageW-4))))
		stageRows = append(stageRows, "")
		stageRows = append(stageRows, align(lipgloss.NewStyle().Foreground(pal.dim).Render(truncatePlain(vs.LyricsTryAltHint, stageW-4))))

	case len(s.Lyrics.Synced) > 0:
		effectivePos := s.PlayerStatus.TimePos + s.LyricsOffset
		active := lyrics.ActiveLineIndex(s.Lyrics.Synced, effectivePos)
		inBreak := isLyricsInstrumentalGap(s.Lyrics.Synced, active, effectivePos)
		breakLabel := lyricsBreakLabel(vs.LyricsInstrumental, s.Lyrics.Synced, active, effectivePos)
		progress := activeLineProgress(s.Lyrics.Synced, active, effectivePos)
		cursor := s.LyricsCursor
		if cursor >= len(s.Lyrics.Synced) {
			cursor = -1
		}
		hoverIdx := s.LyricsHoverIdx
		if hoverIdx >= len(s.Lyrics.Synced) {
			hoverIdx = -1
		}

		wrapW := max(16, stageW-8)
		sungStyle := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true)
		unsungStyle := lipgloss.NewStyle().Foreground(pal.white).Bold(true)
		cursorStyle := lipgloss.NewStyle().Foreground(pal.white).Background(pal.surf).Bold(true).Padding(0, 1)
		hoverStyle := lipgloss.NewStyle().Foreground(pal.white).Background(pal.surf).Bold(true).Padding(0, 1)
		nextStyle := lipgloss.NewStyle().Foreground(pal.text)
		nearFutureStyle := lipgloss.NewStyle().Foreground(pal.muted)
		farStyle := lipgloss.NewStyle().Foreground(pal.dim)

		// Generous 1-line breathing rhythm between verses when terminal has vertical room.
		airy := stageH >= 18

		var allRows []string
		focusRow := 0

		if active < 0 && inBreak {
			if cursor < 0 {
				focusRow = len(allRows)
			}
			allRows = append(allRows, align(sungStyle.Render(breakLabel)))
			allRows = append(allRows, "")
		}

		for i, l := range s.Lyrics.Synced {
			if i > 0 {
				if (l.Time - s.Lyrics.Synced[i-1].Time) >= 10.0 {
					if len(allRows) > 0 && allRows[len(allRows)-1] != "" {
						allRows = append(allRows, "")
					}
					allRows = append(allRows, "")
				} else if airy && len(allRows) > 0 && allRows[len(allRows)-1] != "" {
					allRows = append(allRows, "")
				}
			}

			isCurrent := i == active && !inBreak
			isSelected := i == cursor
			if (isCurrent || isSelected) && len(allRows) > 0 && allRows[len(allRows)-1] != "" {
				allRows = append(allRows, "")
			}
			if cursor >= 0 && isSelected {
				focusRow = len(allRows)
			} else if cursor < 0 && i == active {
				focusRow = len(allRows)
			}

			wrapped := wrapLyricLine(l.Text, wrapW)
			switch {
			case isSelected:
				for wi, wline := range wrapped {
					txt := wline
					if wi == 0 {
						txt = "▸ [" + formatClock(l.Time) + "] " + wline
					}
					allRows = append(allRows, align(cursorStyle.Render(txt)))
				}
			case isCurrent:
				firstPref, contPref := "▶  ", "   "
				if !centered {
					firstPref, contPref = "┃ ", "┃ "
				}
				for _, krow := range renderKaraokeWrapped(wrapped, progress, firstPref, contPref, sungStyle, unsungStyle) {
					allRows = append(allRows, align(krow))
				}
			case i == hoverIdx:
				for wi, wline := range wrapped {
					txt := wline
					if wi == 0 {
						txt = "▸ [" + formatClock(l.Time) + "] " + wline
					}
					allRows = append(allRows, align(hoverStyle.Render(txt)))
				}
			default:
				padPref := ""
				if !centered {
					padPref = "  "
				}
				for _, wline := range wrapped {
					switch {
					case i < active || (i == active && inBreak):
						allRows = append(allRows, align(farStyle.Render(padPref+wline)))
					case i == active+1:
						allRows = append(allRows, align(nextStyle.Render(padPref+wline)))
					case i <= active+3:
						allRows = append(allRows, align(nearFutureStyle.Render(padPref+wline)))
					default:
						allRows = append(allRows, align(farStyle.Render(padPref+wline)))
					}
				}
			}

			if isCurrent || isSelected {
				allRows = append(allRows, "")
			}
			if i == active && inBreak {
				if len(allRows) > 0 && allRows[len(allRows)-1] != "" {
					allRows = append(allRows, "")
				}
				if cursor < 0 {
					focusRow = len(allRows)
				}
				pref := ""
				if !centered {
					pref = "┃ "
				}
				allRows = append(allRows, align(sungStyle.Render(pref+breakLabel)))
				allRows = append(allRows, "")
			}
		}

		maxStart := max(0, len(allRows)-stageH)
		targetOffset := (stageH * 2) / 5
		start := focusRow - targetOffset + s.LyricsScroll
		if start < 0 {
			start = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end := min(len(allRows), start+stageH)
		slice := allRows[start:end]
		if len(slice) < stageH {
			topPad := max(0, (stageH-len(slice))/2)
			for i := 0; i < topPad; i++ {
				stageRows = append(stageRows, "")
			}
		}
		stageRows = append(stageRows, slice...)

	case len(s.Lyrics.Plain) > 0:
		wrapW := max(16, stageW-6)
		plainStyle := lipgloss.NewStyle().Foreground(pal.text)
		var allRows []string
		for _, l := range s.Lyrics.Plain {
			for _, wline := range wrapLyricLine(l, wrapW) {
				allRows = append(allRows, align(plainStyle.Render(wline)))
			}
		}
		maxStart := max(0, len(allRows)-stageH)
		start := s.LyricsScroll
		if s.PlayerStatus.Duration > 0 && maxStart > 0 {
			ratio := s.PlayerStatus.TimePos / s.PlayerStatus.Duration
			if ratio < 0 {
				ratio = 0
			} else if ratio > 1 {
				ratio = 1
			}
			start = int(ratio*float64(maxStart)) + s.LyricsScroll
		}
		if start < 0 {
			start = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end := min(len(allRows), start+stageH)
		stageRows = append(stageRows, allRows[start:end]...)

	default:
		padTop := max(0, (stageH-1)/2)
		for i := 0; i < padTop; i++ {
			stageRows = append(stageRows, "")
		}
		stageRows = append(stageRows, align(lipgloss.NewStyle().Foreground(pal.muted).Render(vs.LyricsUnavailable)))
	}

	for len(stageRows) < stageH {
		stageRows = append(stageRows, "")
	}
	if len(stageRows) > stageH {
		stageRows = stageRows[:stageH]
	}
	return stageRows
}

func renderLyricsActionPills(geom app.LyricsFullscreenGeom, width int, pal renderPalette) string {
	if len(geom.Pills) == 0 {
		return ""
	}
	pillSt := lipgloss.NewStyle().Foreground(pal.muted).Background(pal.surf)
	closeSt := lipgloss.NewStyle().Foreground(pal.spotAccent).Background(pal.surf).Bold(true)
	var b strings.Builder
	col := 0
	for _, p := range geom.Pills {
		if p.X0 > col {
			b.WriteString(strings.Repeat(" ", p.X0-col))
			col = p.X0
		}
		st := pillSt
		if p.Action == app.LyricsPillClose {
			st = closeSt
		}
		rendered := st.Render(p.Label)
		b.WriteString(rendered)
		col += lipgloss.Width(rendered)
	}
	out := b.String()
	if lipgloss.Width(out) > width {
		return truncateStyledLine(out, width)
	}
	return out
}

// renderLyricsFullscreen renders an interactive Zen lyrics canvas with docked player controls.
// On wide terminals (>= 104 cols) with a video ID (unless LyricsZenCentered is toggled on),
// it centers a balanced Apple Music-style 2-column container (max ~108 cols wide so wide
// monitors have symmetrical margins instead of an empty right void). On narrower terminals
// or when centered mode is toggled via 'v', it renders a pure centered lyrics stage.
func renderLyricsFullscreen(s *app.State, width, height int, th theme.Theme, tr thumbs.Renderer, pal renderPalette) string {
	if tr == nil {
		tr = thumbs.NewTextRenderer()
	}
	vs := s.Catalog().Views
	centerFull := func(styled string) string {
		w := lipgloss.Width(styled)
		if w >= width {
			return truncateStyledLine(styled, width)
		}
		return strings.Repeat(" ", (width-w)/2) + styled
	}

	geom := s.LyricsFullscreenLayout()
	title, _, subText := s.LyricsHeaderAndSubtitle()
	if title == "" {
		title = vs.LyricsPanelTitle
	}
	canvasH := geom.CanvasH

	var stageCanvas string
	if geom.UseSplit {
		outerLeftPad := strings.Repeat(" ", geom.OuterLeftPad)
		leftColW := geom.LeftColW
		rightColW := geom.StageW
		bodyH := geom.StageH

		// Left column: Cover art + title + artist + subtle Up next.
		artInnerW := min(32, max(20, leftColW-6))
		artH := min(12, max(4, min(artInnerW*9/24, bodyH-7)))
		tr.Prefetch(s.LyricsVideoID)
		artStr := tr.Render(s.LyricsVideoID, artInnerW, artH)
		artBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(pal.spotBorder).
			Render(artStr)

		centerLeft := func(styled string) string {
			w := lipgloss.Width(styled)
			if w >= leftColW {
				return truncateStyledLine(styled, leftColW)
			}
			return strings.Repeat(" ", (leftColW-w)/2) + styled
		}

		var leftContent []string
		for _, artLine := range strings.Split(artBox, "\n") {
			leftContent = append(leftContent, centerLeft(artLine))
		}
		leftContent = append(leftContent, "")
		titleWrap := wrapLyricLine(title, max(14, leftColW-4))
		for i, tl := range titleWrap {
			if i >= 2 {
				break
			}
			prefix := ""
			if i == 0 {
				prefix = lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("♫ ")
			}
			leftContent = append(leftContent, centerLeft(prefix+lipgloss.NewStyle().Foreground(pal.white).Bold(true).Render(tl)))
		}
		if subText != "" {
			leftContent = append(leftContent, centerLeft(lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(subText, max(14, leftColW-4)))))
		}
		if !geom.DockedPlayer {
			leftContent = append(leftContent, "", centerLeft(renderLyricsProgressDock(s, max(18, leftColW-2), pal)))
		}
		if nextTitle := s.NextUpTrackTitle(); nextTitle != "" && bodyH >= 20 {
			upNext := vs.LyricsUpNextPrefix + " · " + nextTitle
			leftContent = append(leftContent, "", centerLeft(lipgloss.NewStyle().Foreground(pal.dim).Render(truncatePlain(upNext, max(16, leftColW-2)))))
		}

		var leftPadded []string
		topPad := max(0, (bodyH-len(leftContent))/2)
		for i := 0; i < topPad; i++ {
			leftPadded = append(leftPadded, strings.Repeat(" ", leftColW))
		}
		for _, row := range leftContent {
			rw := lipgloss.Width(row)
			if rw < leftColW {
				row += strings.Repeat(" ", leftColW-rw)
			} else if rw > leftColW {
				row = truncateStyledLine(row, leftColW)
			}
			leftPadded = append(leftPadded, row)
		}
		for len(leftPadded) < bodyH {
			leftPadded = append(leftPadded, strings.Repeat(" ", leftColW))
		}
		if len(leftPadded) > bodyH {
			leftPadded = leftPadded[:bodyH]
		}

		// Clean vertical divider with gentle breathing gap.
		divStyle := lipgloss.NewStyle().Foreground(pal.spotBorder)
		divLines := make([]string, bodyH)
		for i := range divLines {
			if i >= 2 && i < bodyH-2 {
				divLines[i] = "  " + divStyle.Render("│") + " "
			} else {
				divLines[i] = "    "
			}
		}

		rightStage := buildFullscreenLyricsStage(s, rightColW, bodyH, false, pal)
		combined := make([]string, 0, canvasH)
		if len(geom.Pills) > 0 {
			combined = append(combined, renderLyricsActionPills(geom, width, pal))
		}
		for i := 0; i < bodyH; i++ {
			combined = append(combined, outerLeftPad+leftPadded[i]+divLines[i]+rightStage[i])
		}
		stageCanvas = padBlock(strings.Join(combined, "\n"), width, canvasH)
	} else {
		// Centered Pure-Lyrics Zen Layout (default — scales cleanly even when zoomed via Ctrl++).
		stageW := min(74, max(22, width-4))
		titleRow := lipgloss.NewStyle().Foreground(pal.spotAccent).Bold(true).Render("♫ ") +
			lipgloss.NewStyle().Foreground(pal.white).Bold(true).Render(truncatePlain(title, max(10, stageW-4)))

		var header []string
		if canvasH >= 11 {
			if len(geom.Pills) > 0 {
				header = append(header, renderLyricsActionPills(geom, width, pal))
			} else if canvasH >= 14 {
				header = append(header, "")
			}
			header = append(header, centerFull(titleRow))
			if subText != "" && canvasH >= 12 {
				header = append(header, centerFull(lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(subText, stageW))))
			}
			if canvasH >= 14 {
				ruleW := min(stageW, max(14, stageW*2/3))
				header = append(header, centerFull(lipgloss.NewStyle().Foreground(pal.spotBorder).Render(strings.Repeat("─", ruleW))))
				header = append(header, "")
			}
		} else {
			header = append(header, centerFull(titleRow))
			if len(geom.Pills) > 0 {
				header = append(header, renderLyricsActionPills(geom, width, pal))
			} else if subText != "" && canvasH >= 10 {
				header = append(header, centerFull(lipgloss.NewStyle().Foreground(pal.muted).Render(truncatePlain(subText, stageW))))
			}
		}

		var footer []string
		if !geom.DockedPlayer {
			if canvasH >= 11 {
				footer = append(footer, "", centerFull(renderLyricsProgressDock(s, stageW, pal)))
			}
			if canvasH >= 18 {
				footer = append(footer, "")
			}
		}

		stageRows := buildFullscreenLyricsStage(s, width, geom.StageH, true, pal)
		out := make([]string, 0, canvasH)
		out = append(out, header...)
		out = append(out, stageRows...)
		out = append(out, footer...)
		stageCanvas = padBlock(strings.Join(out, "\n"), width, canvasH)
	}

	if geom.DockedPlayer {
		playerBar := renderPlayerPanel(s, th, width, pal)
		return fitBlock(stageCanvas+"\n"+playerBar, width, height)
	}
	return fitBlock(stageCanvas, width, height)
}
