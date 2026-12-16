package views

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/mattn/go-runewidth"
)

func renderPlayerPanel(s *app.State, _ theme.Theme, width int, pal renderPalette) string {
	vs := s.Catalog().Views
	innerW := max(10, width-2)
	layout := s.PlayerBarLayout()

	extra := ""
	if s.PlayerStatus.Speed > 0 && math.Abs(s.PlayerStatus.Speed-1.0) > 0.01 {
		extra += " · " + strconv.FormatFloat(math.Round(s.PlayerStatus.Speed*100)/100, 'f', -1, 64) + "x"
	}
	if s.PlayerStatus.LoopFile {
		extra += " · 󰑖"
	}
	if s.PlayerStatus.Muted {
		extra += " · 󰖁"
	}
	if s.ABLoopASet && s.ABLoopBSet {
		extra += " · A↔B"
	} else if s.ABLoopASet {
		extra += " · A…"
	}
	if rem := s.SleepTimerRemainingLabel(); rem != "" {
		extra += " · 󰒲 " + rem
	}
	if s.CastActive != nil {
		extra += " · 󰀂 " + s.CastActive.Name
	}
	panelTitle := vs.PlayerTitle + extra
	if !s.PlayerStatus.IsRunning && s.PlayLoading {
		panelTitle = vs.PlayerTitle + " · " + loadingSpinner(s.AnimFrame) + " " + vs.PlayerOpening
	}

	// Row 1: active track cleanly on left, toast or clickable Queue badge on right.
	rightText := s.Toast
	rightSt := pal.stAccentBold
	if rightText == "" && layout.HasQueue {
		rightText = layout.QueueText
		if s.ShowQueue {
			rightSt = pal.stAccentBold
		} else {
			rightSt = pal.stMuted
		}
	}
	rightStyled := ""
	rightW := 0
	if rightText != "" {
		rightStyled = rightSt.Render(" " + truncatePlain(rightText, max(10, innerW/3)) + " ")
		rightW = lipgloss.Width(rightStyled)
	}

	availLeft := max(8, innerW-rightW-1)
	var leftStyled string
	if s.PlayLoading && s.PlayLoadingTitle != "" {
		trackLabel := loadingSpinner(s.AnimFrame) + " " + i18n.Format(vs.PlayerOpeningInMPV, map[string]string{"title": s.PlayLoadingTitle})
		leftStyled = pal.stAccentBold.Render(" " + truncatePlain(trackLabel, availLeft))
	} else if strings.TrimSpace(s.PlayerStatus.Title) != "" {
		title := strings.TrimSpace(s.PlayerStatus.Title)
		icon := "󰎈"
		iconSt := pal.stAccentBold
		if s.PlayerStatus.Paused {
			icon = "󰏤"
			iconSt = pal.stYellowBold
		}
		ch := findChannelForActive(s, title)
		if ch != "" && strings.Contains(strings.ToLower(title), strings.ToLower(ch)) {
			ch = ""
		}
		fullPlain := icon + " " + title
		if ch != "" {
			fullPlain += " · " + ch
		}
		if runewidth.StringWidth(fullPlain) <= availLeft {
			leftStyled = " " + iconSt.Render(icon) + " " + pal.stWhiteBold.Render(title)
			if ch != "" {
				leftStyled += pal.stMuted.Render(" · " + ch)
			}
		} else {
			titleBudget := max(4, availLeft-runewidth.StringWidth(icon)-1)
			leftStyled = " " + iconSt.Render(icon) + " " +
				pal.stWhiteBold.Render(truncatePlain(fullPlain[len(icon)+1:], titleBudget))
		}
	} else if v, ok := s.SelectedVideo(); ok {
		trackLabel := i18n.Format(vs.PlayerSelected, map[string]string{"title": v.Title})
		if ch := cleanChannelName(v.Channel); ch != "" && !strings.Contains(strings.ToLower(v.Title), strings.ToLower(ch)) {
			trackLabel += " · " + ch
		}
		leftStyled = pal.stText.Render(" " + truncatePlain(trackLabel, availLeft))
	} else {
		leftStyled = pal.stMuted.Render(" " + truncatePlain(vs.PlayerNothingPlaying, availLeft))
	}
	spacer1 := max(0, innerW-lipgloss.Width(leftStyled)-rightW)
	row1 := leftStyled + strings.Repeat(" ", spacer1) + rightStyled

	// Row 2: clock + progress bar + duration.
	posStr := formatClock(s.PlayerStatus.TimePos)
	durStr := formatClock(s.PlayerStatus.Duration)
	barW := max(8, innerW-len(posStr)-len(durStr)-6)
	var progBar string
	if !s.PlayerStatus.IsRunning && s.PlayLoading {
		progBar = pal.stBorder.Render(strings.Repeat("─", barW))
	} else {
		ratio := 0.0
		if s.PlayerStatus.IsRunning && s.PlayerStatus.Duration > 0 {
			ratio = s.PlayerStatus.TimePos / s.PlayerStatus.Duration
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
		}
		filled := int(ratio * float64(barW))
		if filled > barW {
			filled = barW
		}
		var chapterMarkers []bool
		hasMarkers := false
		if s.PlayerStatus.IsRunning && s.PlayerStatus.Duration > 0 && len(s.Chapters) > 1 {
			dur := s.PlayerStatus.Duration
			chapterMarkers = make([]bool, barW)
			for _, ch := range s.Chapters {
				if ch.Time > 0 && ch.Time < dur {
					col := int(ch.Time / dur * float64(barW))
					if col >= 0 && col < barW {
						chapterMarkers[col] = true
						hasMarkers = true
					}
				}
			}
		}
		if hasMarkers {
			thumbCol := -1
			if filled > 0 && filled < barW {
				thumbCol = filled - 1
			}
			var bar strings.Builder
			for col := 0; col < barW; col++ {
				switch {
				case col == thumbCol:
					bar.WriteString(pal.stAccent.Render("●"))
				case chapterMarkers[col]:
					if col < filled {
						bar.WriteString(pal.stAccentBold.Render("┃"))
					} else {
						bar.WriteString(pal.stDim.Render("┃"))
					}
				case col < filled:
					bar.WriteString(pal.stAccent.Render("━"))
				default:
					bar.WriteString(pal.stBorder.Render("─"))
				}
			}
			progBar = bar.String()
		} else if filled > 0 && filled < barW {
			progBar = pal.stAccent.Render(strings.Repeat("━", filled-1)+"●") +
				pal.stBorder.Render(strings.Repeat("─", barW-filled))
		} else {
			progBar = pal.stAccent.Render(strings.Repeat("━", filled)) +
				pal.stBorder.Render(strings.Repeat("─", barW-filled))
		}
	}
	row2 := " " + pal.stMuted.Render(posStr) + "  " + progBar + "  " + pal.stMuted.Render(durStr)

	// Row 3: Nerd Font Studio 3-zone transport aligned identically to layout hitboxes.
	activeID := s.CurrentPlaying.ID
	if activeID == "" {
		if v, ok := s.SelectedVideo(); ok {
			activeID = v.ID
		}
	}
	btnStyle := pal.stCtrlBtnBold
	accentBtnStyle := pal.stAccentBold
	spotifyGreenStyle := pal.stGreenBold

	likeGlyph := "󰋕"
	likeStyle := btnStyle
	if activeID != "" && s.LikedIDs[activeID] {
		likeGlyph = "󰋑"
		likeStyle = spotifyGreenStyle
	}
	saveStyle := btnStyle
	if activeID != "" && s.SavedIDs[activeID] {
		saveStyle = accentBtnStyle
	}
	subLabel := vs.PlayerSubBadge
	subStyle := btnStyle
	if s.IsActiveSubscribed() {
		subLabel = vs.PlayerSubActiveBadge
		subStyle = spotifyGreenStyle
	}
	leftZone := " " + likeStyle.Render(likeGlyph) + "  " + saveStyle.Render("󰥔") + "  " + subStyle.Render(subLabel)

	playGlyph := "󰐊"
	if s.PlayerStatus.IsRunning && !s.PlayerStatus.Paused {
		playGlyph = "󰏤"
	}
	centerZone := btnStyle.Render("󰒮") + "  " + btnStyle.Render("󰑟") + "  " +
		pal.stWhiteBold.Render(playGlyph) + "  " +
		btnStyle.Render("󰈑") + "  " + btnStyle.Render("󰒭")

	leftW := runewidth.StringWidth(" " + likeGlyph + "  󰥔  " + subLabel)
	padCenter := max(1, layout.CenterStartCol-leftW)
	row3Plain := leftZone + strings.Repeat(" ", padCenter) + centerZone

	if layout.ShowVol {
		curW := leftW + padCenter + 13
		padRight := max(1, layout.RightStartCol-curW)
		var rightZone string
		if layout.ShowExtras {
			lrcSt := btnStyle
			if s.ShowLyrics && !s.LyricsFullscreen {
				lrcSt = accentBtnStyle
			}
			fsSt := btnStyle
			if s.ShowLyrics && s.LyricsFullscreen {
				fsSt = accentBtnStyle
			}
			loopSt := btnStyle
			if s.PlayerStatus.LoopFile {
				loopSt = accentBtnStyle
			}
			rightZone = lrcSt.Render("󰲹") + "  " + fsSt.Render("󰊓") + "  " + loopSt.Render("󰑖") + "   "
		}
		rightZone += btnStyle.Render("󰖀") + "  " + pal.stMuted.Render(layout.VolStr) + "  " + btnStyle.Render("󰕾") + " "
		row3Plain += strings.Repeat(" ", padRight) + rightZone
	}
	row3 := truncateStyledLine(row3Plain, innerW)

	return renderSpotatuiPanel(panelTitle, []string{row1, row2, row3}, width, 5, false, pal)
}

func formatClock(seconds float64) string {
	if seconds <= 0 {
		return "00:00"
	}
	total := int(seconds)
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

func cleanChannelName(ch string) string {
	ch = strings.TrimSpace(ch)
	if ch == "" || ch == "-" || strings.EqualFold(ch, "YouTube") {
		return ""
	}
	return ch
}

// findChannelForActive resolves the active track's channel in deterministic order
// (never iterating maps randomly and never returning generic "YouTube").
func findChannelForActive(s *app.State, title string) string {
	if ch := cleanChannelName(s.CurrentPlaying.Channel); ch != "" && (s.CurrentPlaying.Title == title || s.PlayerStatus.VideoID == s.CurrentPlaying.ID) {
		return ch
	}
	for _, v := range s.Queue {
		if v.Title == title {
			if ch := cleanChannelName(v.Channel); ch != "" {
				return ch
			}
		}
	}
	for _, v := range s.SearchResults {
		if v.Title == title {
			if ch := cleanChannelName(v.Channel); ch != "" {
				return ch
			}
		}
	}
	tabOrder := []model.Tab{
		model.TabMusic,
		model.TabHome,
		model.TabLiked,
		model.TabHistory,
		model.TabWatchLater,
		model.TabSubscriptions,
		model.TabDownloads,
	}
	for _, tab := range tabOrder {
		for _, v := range s.Feeds[tab] {
			if v.Title == title {
				if ch := cleanChannelName(v.Channel); ch != "" {
					return ch
				}
			}
		}
	}
	return ""
}
