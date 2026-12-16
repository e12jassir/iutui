package views

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
	"github.com/mattn/go-runewidth"
)

func renderQualityOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, _, _ := s.QualityModalBounds()
	innerW := max(12, boxW-4)
	title := pal.stAccentBold.Render(vs.QualityTitle)
	rows := []string{title, ""}

	selStyle := pal.stWhiteSurfB.Width(innerW)
	for i, opt := range s.QualityOptions() {
		isActive := (!s.AudioOnly && !opt.AudioOnly && s.Quality == opt.Quality) || (s.AudioOnly && opt.AudioOnly)
		marker := "  "
		if i == s.QualityIdx {
			marker = "▶ "
		}
		badge := "○ "
		if isActive {
			badge = "● "
		}
		lineText := fmt.Sprintf("%s%d. %s%s — %s", marker, i+1, badge, opt.Label, opt.Desc)
		lineText = truncatePlain(lineText, innerW)
		if i == s.QualityIdx {
			rows = append(rows, selStyle.Render(lineText))
		} else if isActive {
			rows = append(rows, pal.stAccentBold.Render(lineText))
		} else {
			rows = append(rows, pal.stText.Render(lineText))
		}
	}
	rows = append(rows, "", pal.stDim.Render(truncatePlain(vs.QualityFooter, innerW)))
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}

func renderCastOverlay(s *app.State, width, height int, _ theme.Theme, pal renderPalette) string {
	boxW := min(max(48, width-14), 66)
	innerW := max(24, boxW-2)

	titleLeft := " " + pal.stAccentBold.Render("󰀂 Cast") + " " + pal.stMuted.Render("· TV & Devices")
	statusTag := "Local"
	if s.CastActive != nil {
		statusTag = "● " + s.CastActive.Name
	}
	maxTag := max(8, innerW-lipgloss.Width(titleLeft)-2)
	rightTag := pal.stDim.Render(truncatePlain(statusTag, maxTag) + " ")
	hdrGap := max(1, innerW-lipgloss.Width(titleLeft)-lipgloss.Width(rightTag))
	hdrLine := titleLeft + strings.Repeat(" ", hdrGap) + rightTag
	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	renderRow := func(idx int, label, rightMeta string, active bool) string {
		sel := s.CastIdx == idx
		marker := "  "
		if sel {
			marker = "▶ "
		}
		dot := "○ "
		if active {
			dot = "● "
		}

		rightW := runewidth.StringWidth(rightMeta)
		maxLbl := max(8, innerW-runewidth.StringWidth(marker+dot)-rightW-3)
		lbl := truncatePlain(label, maxLbl)
		used := runewidth.StringWidth(marker+dot+lbl) + rightW + 1
		gapW := max(1, innerW-used)

		if sel {
			dotSt := pal.stMutedSurf
			if active {
				dotSt = pal.stAccentSurfB
			}
			return pal.stAccentSurfB.Render(marker) +
				dotSt.Render(dot) +
				pal.stWhiteSurfB.Render(lbl) +
				pal.stSurf.Render(strings.Repeat(" ", gapW)) +
				pal.stMutedSurf.Render(rightMeta) +
				pal.stSurf.Render(" ")
		}

		lblSt := pal.stText
		dotSt := pal.stDim
		if active {
			lblSt = pal.stAccentBold
			dotSt = pal.stAccentBold
		}
		return pal.stDim.Render(marker) +
			dotSt.Render(dot) +
			lblSt.Render(lbl) +
			strings.Repeat(" ", gapW) +
			pal.stMuted.Render(rightMeta) + " "
	}

	content := make([]string, 0, 12)
	content = append(content, hdrLine, divider, "")
	content = append(content, renderRow(0, "Local (mpv)", "this PC", s.CastActive == nil))

	if s.CastLoading {
		content = append(content, "", "  "+pal.stMuted.Render(truncatePlain(loadingSpinner(s.AnimFrame)+" Scanning Wi-Fi for DLNA TVs…", innerW-3)))
	} else if s.CastErr != "" {
		content = append(content, "", "  "+pal.stYellowBold.Render(truncatePlain("⚠ "+s.CastErr, innerW-3)))
	} else if len(s.CastDevices) == 0 {
		content = append(content, "", "  "+pal.stDim.Render(truncatePlain("No DLNA devices found. Press r to rescan.", innerW-3)))
	} else {
		content = append(content, "")
		for i, dev := range s.CastDevices {
			active := s.CastActive != nil && s.CastActive.ID == dev.ID
			meta := strings.ToUpper(string(dev.Protocol)) + " · " + dev.Host
			content = append(content, renderRow(i+1, dev.Name, meta, active))
		}
	}

	footer := " " + pal.stDim.Render(truncatePlain("j/k navigate · Enter connect · r rescan · Esc close", max(10, innerW-2)))
	content = append(content, "", divider, footer)

	boxH := min(max(len(content)+2, 10), max(10, height-4))
	panel := renderSpotatuiPanel("Cast", content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

func renderSettingsOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, boxH, scroll, visBodyH, layout := s.SettingsModalWindow()
	innerW := max(20, boxW-2)
	rows := s.SettingsRows()
	if len(rows) == 0 {
		return ""
	}
	selIdx := s.SettingsIdx
	if selIdx < 0 || selIdx >= len(rows) {
		selIdx = 0
	}

	titleLeft := pal.stAccentBold.Render(vs.SettingsHeader)
	titleLeftW := lipgloss.Width(titleLeft)
	scrollInd := ""
	if len(layout) > visBodyH {
		hasAbove := scroll > 0
		hasBelow := scroll+visBodyH < len(layout)
		switch {
		case hasAbove && hasBelow:
			scrollInd = " ⇅"
		case hasAbove:
			scrollInd = " ↑"
		case hasBelow:
			scrollInd = " ↓"
		}
	}
	tagPlain := fmt.Sprintf("%s · %d/%d%s ", s.ThemeName, selIdx+1, len(rows), scrollInd)
	maxTag := max(4, innerW-titleLeftW-1)
	rightTag := pal.stMuted.Render(truncatePlain(tagPlain, maxTag))
	hdrGap := max(1, innerW-titleLeftW-lipgloss.Width(rightTag))
	hdrLine := titleLeft + strings.Repeat(" ", hdrGap) + rightTag

	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	renderSettingRow := func(r app.SettingRow) string {
		sel := r.Index == selIdx
		marker := "  "
		if sel {
			marker = "▶ "
		}
		var rightTxt string
		if r.IsBool {
			if r.Enabled {
				rightTxt = vs.SettingsEnabled
			} else {
				rightTxt = vs.SettingsDisabled
			}
		} else if sel {
			rightTxt = "◀ " + r.Value + " ▶"
		} else {
			rightTxt = "  " + r.Value + "  "
		}

		maxRight := max(12, innerW/2)
		rightPlain := truncatePlain(rightTxt, maxRight)
		rightW := runewidth.StringWidth(rightPlain)
		maxLeft := max(8, innerW-rightW-3)

		badge := ""
		if r.Shortcut != "" {
			badge = " [" + r.Shortcut + "]"
		}
		if runewidth.StringWidth(marker+r.Label+badge) > maxLeft {
			badge = ""
		}
		lblText := truncatePlain(r.Label, max(4, maxLeft-runewidth.StringWidth(marker)-runewidth.StringWidth(badge)))
		leftW := runewidth.StringWidth(marker) + runewidth.StringWidth(lblText) + runewidth.StringWidth(badge)
		gapW := max(1, innerW-1-leftW-rightW)

		markerSt := pal.stText
		lblSt := pal.stText
		badgeSt := pal.stDim
		valSt := pal.stMuted
		bgSt := lipgloss.NewStyle()
		if r.IsBool && r.Enabled {
			valSt = pal.stCtrlBtnBold
		} else if r.IsBool {
			valSt = pal.stDim
		}
		if sel {
			markerSt = pal.stAccentSurfB
			lblSt = pal.stWhiteSurfB
			badgeSt = pal.stMutedSurf
			valSt = pal.stAccentSurfB
			bgSt = pal.stSurf
		}

		row := markerSt.Render(marker) + lblSt.Render(lblText)
		if badge != "" {
			row += badgeSt.Render(badge)
		}
		return row + bgSt.Render(strings.Repeat(" ", gapW)) + valSt.Render(rightPlain) + bgSt.Render(" ")
	}

	content := make([]string, 0, visBodyH+5)
	content = append(content, hdrLine, divider)

	for pos := scroll; pos < scroll+visBodyH; pos++ {
		if pos >= len(layout) {
			content = append(content, "")
			continue
		}
		line := layout[pos]
		switch {
		case line.IsSpacer:
			content = append(content, "")
		case line.IsSection:
			accentSym := pal.stAccentBold.Render("◆")
			secTxt := pal.stDimBold.Render(line.Section)
			used := 2 + 1 + 1 + runewidth.StringWidth(line.Section) + 1
			rem := max(1, innerW-used-1)
			rule := pal.stBorder.Render(strings.Repeat("─", rem))
			content = append(content, truncateStyledLine("  "+accentSym+" "+secTxt+" "+rule, innerW))
		case line.SettingIdx >= 0 && line.SettingIdx < len(rows):
			content = append(content, renderSettingRow(rows[line.SettingIdx]))
		default:
			content = append(content, "")
		}
	}

	descBar := " " + pal.stCtrlBtnBold.Render("ⓘ") + " " +
		pal.stMuted.Render(truncatePlain(rows[selIdx].Desc, max(8, innerW-4)))
	footer := " " + pal.stDim.Render(
		truncatePlain(vs.SettingsFooter, max(10, innerW-2)),
	)

	content = append(content, divider, descBar, footer)

	panel := renderSpotatuiPanel(vs.SettingsPanelTitle, content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

func renderStillWatchingOverlay(s *app.State, width, height int, _ theme.Theme, tr thumbs.Renderer, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, boxH, _, _, _, _, _ := s.StillWatchingModalBounds()
	innerW := max(20, boxW-2)
	bodyH := max(5, boxH-2)

	hdrLeft := pal.stAccentBold.Render(vs.StillWatchingTitle)
	hdrLeftW := lipgloss.Width(hdrLeft)
	badgeTxt := vs.StillWatchingBadgeIdle
	if s.AutoplayTracksSinceInput > 0 {
		badgeTxt = i18n.Format(vs.StillWatchingBadgeTracks, map[string]string{"n": strconv.Itoa(s.AutoplayTracksSinceInput)})
	}
	hdrLine := hdrLeft
	if maxBadge := innerW - hdrLeftW - 2; maxBadge >= 8 {
		hdrRight := pal.stMuted.Render(truncatePlain(badgeTxt, maxBadge) + " ")
		hdrGap := max(1, innerW-hdrLeftW-lipgloss.Width(hdrRight))
		hdrLine = hdrLeft + strings.Repeat(" ", hdrGap) + hdrRight
	}

	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	rawTrack := strings.TrimSpace(s.PlayerStatus.Title)
	if rawTrack == "" {
		rawTrack = strings.TrimSpace(s.CurrentPlaying.Title)
	}
	if rawTrack == "" {
		rawTrack = strings.TrimSpace(s.PlayLoadingTitle)
	}
	rawArtist := strings.TrimSpace(s.CurrentPlaying.Channel)
	if rawArtist == "" && rawTrack != "" {
		rawArtist = findChannelForActive(s, rawTrack)
	}
	song, artist := cleanQueueSongAndArtist(rawTrack, rawArtist, "")
	if song == "" {
		song = vs.StillWatchingPausedBadge
	}
	if artist == "" {
		artist = vs.StillWatchingIdleSub
	}

	vid := strings.TrimSpace(s.PlayerStatus.VideoID)
	if vid == "" {
		vid = player.ExtractYouTubeID(s.CurrentPlaying.ID)
	}

	// Build a crisp inline status/progress row for the paused track card.
	statusMeta := pal.stYellowBold.Render(vs.StillWatchingPausedBadge)
	if s.PlayerStatus.Duration > 0 {
		posStr := formatClock(s.PlayerStatus.TimePos)
		durStr := formatClock(s.PlayerStatus.Duration)
		ratio := s.PlayerStatus.TimePos / s.PlayerStatus.Duration
		if ratio < 0 {
			ratio = 0
		} else if ratio > 1 {
			ratio = 1
		}
		miniBarW := 10
		if innerW < 46 {
			miniBarW = 6
		}
		filled := int(ratio * float64(miniBarW))
		if filled > miniBarW {
			filled = miniBarW
		}
		var miniBar string
		if filled > 0 && filled < miniBarW {
			miniBar = pal.stAccent.Render(strings.Repeat("━", filled-1)+"●") + pal.stBorder.Render(strings.Repeat("─", miniBarW-filled))
		} else {
			miniBar = pal.stAccent.Render(strings.Repeat("━", filled)) + pal.stBorder.Render(strings.Repeat("─", miniBarW-filled))
		}
		statusMeta = pal.stYellowBold.Render("⏸") + " " + pal.stMuted.Render(posStr) + " " + miniBar + " " + pal.stDim.Render(durStr)
	}

	const coverW = 10
	const coverH = 3
	showCover := tr != nil && vid != "" && innerW >= 38 && bodyH >= 11
	rail := pal.stAccentBold.Render("▎")

	var cardLines []string
	if showCover {
		tr.Prefetch(vid)
		thumbRaw := tr.Render(vid, coverW, coverH)
		thumbRows := strings.Split(thumbRaw, "\n")
		infoW := max(8, innerW-coverW-7)
		infoRows := []string{
			pal.stWhiteBold.Render(truncatePlain(song, infoW)),
			pal.stMuted.Render(truncatePlain("󰀄 "+artist, infoW)),
			truncateStyledLine(statusMeta, infoW),
		}
		for r := 0; r < coverH; r++ {
			tLine := strings.Repeat(" ", coverW)
			if r < len(thumbRows) && thumbRows[r] != "" {
				tLine = thumbRows[r]
			}
			cardLines = append(cardLines, "  "+rail+" "+tLine+"  "+infoRows[r])
		}
	} else {
		infoW := max(8, innerW-6)
		cardLines = []string{
			"  " + rail + " " + pal.stAccentBold.Render("󰎈") + " " + pal.stWhiteBold.Render(truncatePlain(song, max(4, infoW-2))),
			"  " + rail + " " + pal.stMuted.Render(truncatePlain("󰀄 "+artist, infoW)),
			"  " + rail + " " + truncateStyledLine(statusMeta, infoW),
		}
	}

	contLabel := "  " + vs.StillWatchingBtnContinue + "  "
	pauseLabel := "  " + vs.StillWatchingBtnPause + "  "
	contW := runewidth.StringWidth(contLabel)
	pauseW := runewidth.StringWidth(pauseLabel)
	const btnGap = 3
	btnStart := max(1, (innerW-(contW+btnGap+pauseW))/2)

	var contBtn, pauseBtn string
	if s.StillWatchingIdx == 0 {
		contBtn = pal.stAccentSurfB.Render(contLabel)
		pauseBtn = pal.stMuted.Render(pauseLabel)
	} else {
		contBtn = pal.stMuted.Render(contLabel)
		pauseBtn = pal.stWhiteSurfB.Render(pauseLabel)
	}
	btnRow := strings.Repeat(" ", btnStart) + contBtn + strings.Repeat(" ", btnGap) + pauseBtn

	msgLine := lipgloss.PlaceHorizontal(innerW, lipgloss.Center, pal.stMuted.Render(truncatePlain(vs.StillWatchingLine1, max(8, innerW-4))))
	footerLine := lipgloss.PlaceHorizontal(innerW, lipgloss.Center, pal.stDim.Render(truncatePlain(vs.StillWatchingFooter, max(8, innerW-2))))

	var content []string
	if bodyH >= 13 {
		content = []string{
			hdrLine,
			divider,
			"",
			cardLines[0],
			cardLines[1],
			cardLines[2],
			"",
			msgLine,
			"",
			btnRow,
			"",
			divider,
			footerLine,
		}
	} else {
		// Compact fallback for zoomed/tiny terminals (<17 rows tall).
		content = []string{
			hdrLine,
			divider,
			cardLines[0],
			cardLines[2],
			btnRow,
			divider,
			footerLine,
		}
	}

	panel := renderSpotatuiPanel(vs.StillWatchingPanelTitle, content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

type helpItem struct {
	keys string
	desc string
}

type helpSection struct {
	title string
	items []helpItem
}

func renderHelpColumn(sections []helpSection, colW, keyColW int, withSpacers bool, pal renderPalette) []string {
	var lines []string
	keyStyle := pal.stCtrlBtnBold
	descStyle := pal.stText
	accentStyle := pal.stAccentBold
	secStyle := pal.stDimBold
	ruleStyle := pal.stBorder

	for si, sec := range sections {
		if si > 0 && withSpacers {
			lines = append(lines, "")
		}
		used := 1 + 1 + 1 + runewidth.StringWidth(sec.title) + 1
		rem := max(1, colW-used-1)
		hdr := " " + accentStyle.Render("◆") + " " + secStyle.Render(sec.title) + " " + ruleStyle.Render(strings.Repeat("─", rem))
		lines = append(lines, truncateStyledLine(hdr, colW))

		for _, it := range sec.items {
			kw := runewidth.StringWidth(it.keys)
			padK := max(1, keyColW-kw+1)
			descAvail := max(6, colW-1-kw-padK)
			row := " " + keyStyle.Render(it.keys) + strings.Repeat(" ", padK) + descStyle.Render(truncatePlain(it.desc, descAvail))
			lines = append(lines, truncateStyledLine(row, colW))
		}
	}
	return lines
}

func renderHelpOverlay(s *app.State, width, height int, _ theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	leftSections := []helpSection{
		{
			title: vs.HelpSecNav,
			items: []helpItem{
				{keys: "j/k / ↑/↓", desc: vs.HelpNavMove},
				{keys: "h/l / ←/→", desc: vs.HelpNavSide},
				{keys: "1..5 · Tab", desc: vs.HelpNavTabs},
				{keys: "/ · [ / ]", desc: vs.HelpNavSearch},
				{keys: "r · g", desc: vs.HelpNavReload},
			},
		},
		{
			title: vs.HelpSecLib,
			items: []helpItem{
				{keys: "w / W", desc: vs.HelpLibSave},
				{keys: "s · q", desc: vs.HelpLibSub},
				{keys: "u · d", desc: vs.HelpLibQueue},
			},
		},
	}

	rightSections := []helpSection{
		{
			title: vs.HelpSecPlay,
			items: []helpItem{
				{keys: "Enter / a / v", desc: vs.HelpPlayStart},
				{keys: "Space · n / p", desc: vs.HelpPlayPause},
				{keys: ", / . · - / +", desc: vs.HelpPlaySeek},
				{keys: "{ / } / 0 · R", desc: vs.HelpPlaySpeed},
				{keys: "M · K · e", desc: vs.HelpPlayExtras},
				{keys: "x / V · m", desc: vs.HelpPlayAudio},
				{keys: "o / l / ^L · f", desc: vs.HelpPlayChapters},
				{keys: "z/Z · y", desc: vs.HelpPlaySync},
				{keys: "C / P", desc: vs.HelpPlaySubsPiP},
			},
		},
		{
			title: vs.HelpSecSys,
			items: []helpItem{
				{keys: "i · \\ · E · N", desc: vs.HelpDetailsSearch},
				{keys: "A", desc: vs.HelpSysAutoplay},
				{keys: "b / t", desc: vs.HelpSysTheme},
				{keys: "S · ?", desc: vs.HelpSysSettings},
				{keys: "Esc · Q", desc: vs.HelpSysQuit},
			},
		},
	}

	var boxW int
	wide := width >= 96
	if wide {
		boxW = min(100, width-6)
	} else {
		boxW = min(74, max(36, width-6))
	}
	innerW := max(24, boxW-2)

	hdrLeft := pal.stAccentBold.Render(vs.HelpHeader)
	hdrLeftW := lipgloss.Width(hdrLeft)
	verTag := ""
	if s != nil {
		if ver := strings.TrimSpace(s.AppVersion); ver != "" {
			if !strings.HasPrefix(ver, "v") {
				ver = "v" + ver
			}
			verTag = ver
		}
	}
	hdrLine := hdrLeft
	if verTag != "" {
		hdrRight := pal.stMuted.Render(truncatePlain(verTag+" ", max(2, innerW-hdrLeftW-1)))
		hdrGap := max(1, innerW-hdrLeftW-lipgloss.Width(hdrRight))
		hdrLine = hdrLeft + strings.Repeat(" ", hdrGap) + hdrRight
	}

	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))
	footer := " " + pal.stDim.Render(
		truncatePlain(vs.HelpFooter, max(10, innerW-2)),
	)

	maxH := max(10, height-2)
	availBody := max(1, maxH-6) // 2 borders + hdr + top div + bottom div + footer

	var bodyLines []string
	if wide {
		leftW := min(41, (innerW-3)*42/100)
		rightW := max(16, innerW-leftW-3)
		leftLines := renderHelpColumn(leftSections, leftW, 10, true, pal)
		rightLines := renderHelpColumn(rightSections, rightW, 13, true, pal)
		nRows := max(len(leftLines), len(rightLines))
		div := pal.stBorder.Render(" │ ")
		for i := 0; i < nRows; i++ {
			l := ""
			if i < len(leftLines) {
				l = leftLines[i]
			}
			r := ""
			if i < len(rightLines) {
				r = rightLines[i]
			}
			padL := max(0, leftW-lipgloss.Width(l))
			bodyLines = append(bodyLines, l+strings.Repeat(" ", padL)+div+r)
		}
	} else {
		allSections := append(append([]helpSection{}, leftSections...), rightSections...)
		bodyLines = renderHelpColumn(allSections, innerW, 13, true, pal)
		if len(bodyLines) > availBody {
			bodyLines = renderHelpColumn(allSections, innerW, 13, false, pal)
		}
	}

	if len(bodyLines) > availBody {
		bodyLines = bodyLines[:availBody]
	}

	content := make([]string, 0, len(bodyLines)+4)
	content = append(content, hdrLine, divider)
	content = append(content, bodyLines...)
	content = append(content, divider, footer)

	boxH := min(maxH, len(content)+2)
	panel := renderSpotatuiPanel(vs.HelpPanelTitle, content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

func currentPlaylistIndex(items []player.PlaylistItem) int {
	for i, it := range items {
		if it.Current {
			return i
		}
	}
	return -1
}

func renderQueueOverlay(s *app.State, width, height int, _ theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	start, end, boxW, _, _, boxH, _ := s.QueueModalWindow()
	innerW := max(20, boxW-2)
	total := len(s.MPVPlaylist)
	curIdx := currentPlaylistIndex(s.MPVPlaylist)

	hdrTitleTxt := i18n.Format(vs.QueueTitle, map[string]string{"n": strconv.Itoa(total)})
	posBadge := ""
	if total > 0 && curIdx >= 0 {
		posBadge = fmt.Sprintf("▶ %d/%d ", curIdx+1, total)
	}
	closeTxt := "[✕]"
	rightRaw := posBadge + closeTxt
	maxTitleW := max(10, innerW-runewidth.StringWidth(rightRaw)-3)
	hdrLeft := pal.stAccentBold.Render(truncatePlain(hdrTitleTxt, maxTitleW))
	hdrRight := ""
	if posBadge != "" {
		hdrRight = pal.stMuted.Render(posBadge)
	}
	hdrRight += pal.stMutedBold.Render(closeTxt)
	hdrGap := max(1, innerW-lipgloss.Width(hdrLeft)-lipgloss.Width(hdrRight)-1)
	hdrLine := hdrLeft + strings.Repeat(" ", hdrGap) + hdrRight + " "
	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	visRows := max(1, end-start)
	hasScrollbar := total > visRows && end > start
	contentW := innerW
	if hasScrollbar {
		contentW = max(14, innerW-2)
	}

	var bodyRows []string
	if total == 0 {
		empty := lipgloss.PlaceHorizontal(contentW, lipgloss.Center, pal.stMuted.Render(truncatePlain(vs.QueueEmpty, max(8, contentW-2))))
		bodyRows = append(bodyRows, empty)
	} else {
		for i := start; i < end; i++ {
			it := s.MPVPlaylist[i]
			rawTitle := strings.TrimSpace(it.Title)
			if rawTitle == "" {
				rawTitle = strings.TrimSpace(it.Filename)
			}
			if rawTitle == "" {
				rawTitle = i18n.Format(vs.QueueTrackN, map[string]string{"n": strconv.Itoa(it.Index + 1)})
			}
			name, artist := cleanQueueSongAndArtist(rawTitle, it.Artist, "")
			selected := i == s.QueueIdx
			played := curIdx >= 0 && i < curIdx
			nextUp := curIdx >= 0 && i == curIdx+1

			dur := strings.TrimSpace(it.Duration)
			var statusPlain string
			switch {
			case it.Current:
				if s.PlayerStatus.Paused {
					statusPlain = "⏸ " + vs.QueueSidePaused
				} else {
					statusPlain = "● " + vs.QueueSidePlaying
				}
			case nextUp:
				statusPlain = "󰐑 " + vs.QueueSideNextUp
			case played:
				statusPlain = "✓"
			}
			rightPlain := ""
			if dur != "" && statusPlain != "" {
				rightPlain = dur + " · " + statusPlain
			} else if dur != "" {
				rightPlain = dur
			} else if statusPlain != "" {
				rightPlain = statusPlain
			}
			if rightPlain != "" {
				rightPlain = " " + rightPlain + " "
			}
			rightW := runewidth.StringWidth(rightPlain)
			if rightW > contentW/2 {
				rightPlain = ""
				rightW = 0
			}

			railChar := " "
			prefix := fmt.Sprintf("%2d. ", i+1)
			if it.Current {
				railChar = "▎"
				if s.PlayerStatus.Paused {
					prefix = " ⏸ "
				} else {
					prefix = " ▶ "
				}
			} else if selected {
				railChar = "▎"
				prefix = fmt.Sprintf("▸%2d. ", i+1)
			}

			availLeft := max(6, contentW-1-runewidth.StringWidth(railChar)-1-runewidth.StringWidth(prefix)-rightW-1)
			artistSuffix := ""
			if artist != "" && availLeft >= 24 {
				maxArtist := min(18, availLeft/3)
				artistSuffix = " · " + truncatePlain(artist, maxArtist)
			}
			songBudget := max(4, availLeft-runewidth.StringWidth(artistSuffix))
			songTxt := truncatePlain(name, songBudget)
			usedLeft := 1 + runewidth.StringWidth(railChar) + 1 + runewidth.StringWidth(prefix) + runewidth.StringWidth(songTxt) + runewidth.StringWidth(artistSuffix)
			gapW := max(1, contentW-usedLeft-rightW)

			if selected {
				railSt := pal.stAccentSurfB
				if it.Current && !s.PlayerStatus.Paused {
					railSt = pal.stGreenBold.Background(pal.surf)
				}
				rightSt := pal.stMutedSurf
				switch {
				case it.Current && s.PlayerStatus.Paused:
					rightSt = pal.stYellowBold.Background(pal.surf)
				case it.Current:
					rightSt = pal.stGreenBold.Background(pal.surf)
				case nextUp:
					rightSt = pal.stAccentSurfB
				}
				row := pal.stSurf.Render(" ") +
					railSt.Render(railChar) +
					pal.stSurf.Render(" ") +
					pal.stAccentSurfB.Render(prefix) +
					pal.stWhiteSurfB.Render(songTxt) +
					pal.stMutedSurf.Render(artistSuffix) +
					pal.stSurf.Render(strings.Repeat(" ", gapW)) +
					rightSt.Render(rightPlain)
				bodyRows = append(bodyRows, truncateStyledLine(row, contentW))
			} else {
				railSt := pal.stBorder
				prefSt := pal.stDim
				titleSt := pal.stText
				artSt := pal.stDim
				rightSt := pal.stDim
				switch {
				case it.Current:
					railSt = pal.stGreenBold
					prefSt = pal.stGreenBold
					titleSt = pal.stAccentBold
					artSt = pal.stMuted
					if s.PlayerStatus.Paused {
						railSt = pal.stYellowBold
						prefSt = pal.stYellowBold
						rightSt = pal.stYellowBold
					} else {
						rightSt = pal.stGreenBold
					}
				case nextUp:
					prefSt = pal.stCtrlBtnBold
					titleSt = pal.stWhite
					artSt = pal.stMuted
					rightSt = pal.stCtrlBtnBold
				case played:
					prefSt = pal.stDim
					titleSt = pal.stDim
					artSt = pal.stDim
					rightSt = pal.stDim
				}
				row := " " + railSt.Render(railChar) + " " +
					prefSt.Render(prefix) +
					titleSt.Render(songTxt) +
					artSt.Render(artistSuffix) +
					strings.Repeat(" ", gapW) +
					rightSt.Render(rightPlain)
				bodyRows = append(bodyRows, truncateStyledLine(row, contentW))
			}
		}
	}

	content := make([]string, 0, visRows+4)
	content = append(content, hdrLine, divider)
	if hasScrollbar && visRows >= 3 {
		thumbH := max(1, visRows*visRows/max(1, total))
		maxStart := max(1, total-visRows)
		thumbTop := min(visRows-thumbH, start*(visRows-thumbH)/maxStart)
		trackGlyph := pal.stBorder.Render("│")
		thumbGlyph := pal.stAccentBold.Render("┃")
		for r := 0; r < len(bodyRows); r++ {
			row := truncateStyledLine(bodyRows[r], contentW)
			pad := max(0, contentW-lipgloss.Width(row))
			sb := trackGlyph
			if r >= thumbTop && r < thumbTop+thumbH {
				sb = thumbGlyph
			}
			content = append(content, row+strings.Repeat(" ", pad)+" "+sb)
		}
	} else {
		content = append(content, bodyRows...)
	}

	footerTxt := vs.QueueFooter
	if runewidth.StringWidth(footerTxt) > innerW-2 {
		for _, cand := range []string{
			"↑/↓ · Enter · J/K · S · x · c · Esc",
			"↑/↓ · Enter · x · c · Esc",
			"↑/↓ · Enter · Esc",
		} {
			if runewidth.StringWidth(cand) <= innerW-2 {
				footerTxt = cand
				break
			}
		}
	}
	footerLine := " " + pal.stDim.Render(truncatePlain(footerTxt, max(8, innerW-2)))
	content = append(content, divider, footerLine)

	panel := renderSpotatuiPanel(vs.QueueSidePanel, content, boxW, boxH, true, pal)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, panel)
}

func cleanQueueSongAndArtist(rawTitle, rawArtist, fallbackArtist string) (song, artist string) {
	song = strings.TrimSpace(rawTitle)
	artist = strings.TrimSpace(rawArtist)
	if strings.EqualFold(artist, "YouTube") {
		artist = ""
	}

	separators := []string{" — ", " – ", " - "}
	if artist == "" {
		for _, sep := range separators {
			if idx := strings.Index(song, sep); idx > 0 {
				candArtist := strings.TrimSpace(song[:idx])
				candSong := strings.TrimSpace(song[idx+len(sep):])
				if candArtist != "" && candSong != "" {
					artist = candArtist
					song = candSong
					break
				}
			}
		}
	} else {
		artist = strings.TrimSuffix(artist, " - Topic")
		baseArtist := strings.TrimSpace(artist)
		for _, suf := range []string{" Oficial", " Official", " VEVO", "VEVO"} {
			if len(baseArtist) > len(suf) && strings.EqualFold(baseArtist[len(baseArtist)-len(suf):], suf) {
				baseArtist = strings.TrimSpace(baseArtist[:len(baseArtist)-len(suf)])
			}
		}
		for _, cand := range []string{artist, baseArtist} {
			if cand == "" {
				continue
			}
			stripped := false
			for _, sep := range separators {
				if rest, ok := trimFoldPrefix(song, cand+sep); ok {
					song = rest
					stripped = true
					break
				}
			}
			if stripped {
				break
			}
		}
	}

	if artist == "" {
		artist = fallbackArtist
	}
	return song, artist
}

func trimFoldPrefix(s, prefix string) (string, bool) {
	if prefix == "" {
		return s, false
	}
	for i := range s {
		if i > 0 && strings.EqualFold(s[:i], prefix) {
			rest := strings.TrimSpace(s[i:])
			if rest != "" {
				return rest, true
			}
			return s, false
		}
		if i > len(prefix)*3+4 {
			break
		}
	}
	return s, false
}

func renderQueueSidePanel(s *app.State, _ theme.Theme, tr thumbs.Renderer, width, height int, pal renderPalette) string {
	vs := s.Catalog().Views
	innerW := max(12, width-2)
	bodyH := max(1, height-2)
	start, end, _, _, _, _ := s.QueueSideWindow()
	total := len(s.MPVPlaylist)
	curIdx := currentPlaylistIndex(s.MPVPlaylist)

	hdrTitleTxt := i18n.Format(vs.QueueSideTitle, map[string]string{"n": strconv.Itoa(total)})
	posTag := ""
	if total > 0 && curIdx >= 0 {
		posTag = fmt.Sprintf("▶ %d/%d ", curIdx+1, total)
	}
	closeTxt := "[✕]"
	rightReserve := runewidth.StringWidth(closeTxt) + 2
	if posTag != "" && innerW-runewidth.StringWidth(hdrTitleTxt)-runewidth.StringWidth(posTag)-rightReserve >= 1 {
		rightReserve += runewidth.StringWidth(posTag)
	} else {
		posTag = ""
	}
	maxTitleW := max(6, innerW-rightReserve)
	hdrTitle := pal.stAccentBold.Render(truncatePlain(hdrTitleTxt, maxTitleW))
	hdrRight := ""
	if posTag != "" {
		hdrRight = pal.stDim.Render(posTag)
	}
	closeBtn := pal.stMutedBold.Render(closeTxt)
	hdrGap := max(1, innerW-lipgloss.Width(hdrTitle)-lipgloss.Width(hdrRight)-lipgloss.Width(closeBtn)-1)
	hdrRow := hdrTitle + strings.Repeat(" ", hdrGap) + hdrRight + closeBtn + " "
	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	lines := make([]string, 0, bodyH)
	lines = append(lines, hdrRow, divider)

	itemAreaH := max(1, bodyH-3) // header + divider + footer
	hasScrollbar := total > (end-start) && (end > start)
	contentW := innerW
	if hasScrollbar {
		contentW = max(10, innerW-2)
	}

	var itemRows []string
	if total == 0 {
		topPad := max(0, (itemAreaH-4)/2)
		for p := 0; p < topPad; p++ {
			itemRows = append(itemRows, "")
		}
		itemRows = append(itemRows,
			lipgloss.PlaceHorizontal(contentW, lipgloss.Center, pal.stAccentBold.Render("󰲸")),
			lipgloss.PlaceHorizontal(contentW, lipgloss.Center, pal.stMutedBold.Render(truncatePlain(vs.QueueSideEmpty, max(8, contentW-2)))),
			lipgloss.PlaceHorizontal(contentW, lipgloss.Center, pal.stDim.Render(truncatePlain(vs.QueueEmptyHint, max(8, contentW-2)))),
		)
	} else {
		showCover := tr != nil && contentW >= 24
		const coverW = 10
		const coverH = 3
		selRail := pal.stAccentBold.Render("▎")
		curRail := pal.stGreenBold.Render("▎")
		pausedRail := pal.stYellowBold.Render("▎")
		nextRail := pal.stCtrlBtn.Render("▎")

		renderSurfaceLine := func(st lipgloss.Style, txt string, w int) string {
			t := truncatePlain(txt, w)
			pad := max(0, w-runewidth.StringWidth(t))
			return st.Render(t + strings.Repeat(" ", pad))
		}

		for i := start; i < end; i++ {
			if len(itemRows) >= itemAreaH {
				break
			}
			it := s.MPVPlaylist[i]
			vid := it.VideoID
			if vid == "" {
				vid = player.ExtractYouTubeID(it.Filename)
			}
			if showCover && vid != "" {
				tr.Prefetch(vid)
			}

			rawTitle := strings.TrimSpace(it.Title)
			if rawTitle == "" {
				rawTitle = strings.TrimSpace(it.Filename)
			}
			if rawTitle == "" {
				rawTitle = i18n.Format(vs.QueueTrackN, map[string]string{"n": strconv.Itoa(it.Index + 1)})
			}
			name, artist := cleanQueueSongAndArtist(rawTitle, it.Artist, vs.QueueSideMix)

			selected := i == s.QueueIdx
			played := curIdx >= 0 && i < curIdx
			nextUp := curIdx >= 0 && i == curIdx+1

			prefix := fmt.Sprintf("%02d · ", i+1)
			if it.Current {
				if s.PlayerStatus.Paused {
					prefix = "󰏤 "
				} else {
					prefix = "󰎈 "
				}
			} else if selected {
				prefix = fmt.Sprintf("▸ %02d · ", i+1)
			}

			dur := strings.TrimSpace(it.Duration)
			var statusTxt string
			switch {
			case it.Current:
				if s.PlayerStatus.Paused {
					statusTxt = "⏸ " + vs.QueueSidePaused
				} else {
					statusTxt = "● " + vs.QueueSidePlaying
				}
			case nextUp:
				statusTxt = "󰐑 " + vs.QueueSideNextUp
			case played:
				statusTxt = "✓ " + vs.QueueSidePlayed
			default:
				statusTxt = vs.QueueSideQueued
			}
			meta := statusTxt
			if dur != "" {
				meta = dur + " · " + statusTxt
			}

			rail := " "
			switch {
			case selected:
				rail = selRail
			case it.Current && s.PlayerStatus.Paused:
				rail = pausedRail
			case it.Current:
				rail = curRail
			case nextUp:
				rail = nextRail
			}

			titleSt := pal.stText
			artistSt := pal.stMuted
			metaSt := pal.stDim
			switch {
			case it.Current:
				titleSt = pal.stAccentBold
				artistSt = pal.stText
				if s.PlayerStatus.Paused {
					metaSt = pal.stYellowBold
				} else {
					metaSt = pal.stGreenBold
				}
			case nextUp:
				titleSt = pal.stWhite
				artistSt = pal.stMuted
				metaSt = pal.stCtrlBtnBold
			case played:
				titleSt = pal.stDim
				artistSt = pal.stDim
				metaSt = pal.stDim
			}
			if selected {
				titleSt = pal.stWhiteSurfB
				artistSt = pal.stMutedSurf
				switch {
				case it.Current && s.PlayerStatus.Paused:
					metaSt = pal.stYellowBold.Background(pal.surf)
				case it.Current:
					metaSt = pal.stGreenBold.Background(pal.surf)
				case nextUp:
					metaSt = pal.stCtrlBtnBold.Background(pal.surf)
				default:
					metaSt = pal.stAccentSurfB
				}
			}

			if showCover && vid != "" {
				infoW := max(8, contentW-coverW-5)
				thumbRaw := tr.Render(vid, coverW, coverH)
				thumbRows := strings.Split(thumbRaw, "\n")
				var infoRows []string
				if selected {
					infoRows = []string{
						renderSurfaceLine(titleSt, " "+prefix+name, infoW),
						renderSurfaceLine(artistSt, " 󰀄 "+artist, infoW),
						renderSurfaceLine(metaSt, " "+meta, infoW),
					}
				} else {
					infoRows = []string{
						titleSt.Render(" " + truncatePlain(prefix+name, max(4, infoW-1))),
						artistSt.Render(" " + truncatePlain("󰀄 "+artist, max(4, infoW-1))),
						metaSt.Render(" " + truncatePlain(meta, max(4, infoW-1))),
					}
				}
				for r := 0; r < coverH && len(itemRows) < itemAreaH; r++ {
					tLine := strings.Repeat(" ", coverW)
					if r < len(thumbRows) && thumbRows[r] != "" {
						tLine = thumbRows[r]
					}
					itemRows = append(itemRows, " "+rail+" "+tLine+" "+infoRows[r])
				}
			} else {
				infoW := max(8, contentW-4)
				var infoRows []string
				if selected {
					infoRows = []string{
						" " + rail + " " + renderSurfaceLine(titleSt, " "+prefix+name, infoW),
						" " + rail + " " + renderSurfaceLine(artistSt, "   󰀄 "+artist, infoW),
						" " + rail + " " + renderSurfaceLine(metaSt, "   "+meta, infoW),
					}
				} else {
					infoRows = []string{
						" " + rail + " " + titleSt.Render(truncatePlain(prefix+name, infoW)),
						" " + rail + "   " + artistSt.Render(truncatePlain("󰀄 "+artist, max(4, infoW-2))),
						" " + rail + "   " + metaSt.Render(truncatePlain(meta, max(4, infoW-2))),
					}
				}
				for _, ir := range infoRows {
					if len(itemRows) >= itemAreaH {
						break
					}
					itemRows = append(itemRows, ir)
				}
			}
			if i+1 < end && len(itemRows) < itemAreaH {
				if curIdx >= 0 && i == curIdx {
					label := " " + vs.QueueSideUpNextHdr + " "
					rem := max(2, contentW-4-runewidth.StringWidth(label))
					itemRows = append(itemRows, "  "+pal.stBorder.Render("──")+pal.stDimBold.Render(label)+pal.stBorder.Render(strings.Repeat("─", rem)))
				} else {
					itemRows = append(itemRows, "  "+pal.stBorder.Render(strings.Repeat("─", max(4, contentW-4))))
				}
			}
		}
	}

	for len(itemRows) < itemAreaH {
		itemRows = append(itemRows, "")
	}

	if hasScrollbar && itemAreaH >= 3 {
		vis := max(1, end-start)
		thumbH := max(1, itemAreaH*vis/max(1, total))
		maxStart := max(1, total-vis)
		thumbTop := min(itemAreaH-thumbH, start*(itemAreaH-thumbH)/maxStart)
		trackGlyph := pal.stBorder.Render("│")
		thumbGlyph := pal.stAccentBold.Render("┃")
		for r := 0; r < itemAreaH; r++ {
			row := truncateStyledLine(itemRows[r], contentW)
			pad := max(0, contentW-lipgloss.Width(row))
			sb := trackGlyph
			if r >= thumbTop && r < thumbTop+thumbH {
				sb = thumbGlyph
			}
			lines = append(lines, row+strings.Repeat(" ", pad)+" "+sb)
		}
	} else {
		lines = append(lines, itemRows[:itemAreaH]...)
	}

	footerRight := ""
	if total > 0 && end >= start && end > 0 {
		footerRight = fmt.Sprintf("%d–%d/%d", start+1, end, total)
	}
	availLeft := max(8, innerW-2-runewidth.StringWidth(footerRight)-1)
	footerLeft := vs.QueueSideFooter
	if runewidth.StringWidth(footerLeft) > availLeft {
		for _, candidate := range []string{
			"↑/↓ · Enter · J/K · S · x · c · Esc",
			"↑/↓ · Enter · x · c · Esc",
			"↑/↓ · Enter · x · Esc",
			"↑/↓ · Enter · Esc",
		} {
			if runewidth.StringWidth(candidate) <= availLeft {
				footerLeft = candidate
				break
			}
		}
	}
	leftRendered := pal.stDim.Render(truncatePlain(footerLeft, availLeft))
	footer := " " + leftRendered
	if footerRight != "" {
		rightRendered := pal.stAccentBold.Render(footerRight)
		gap := max(1, innerW-2-lipgloss.Width(leftRendered)-lipgloss.Width(rightRendered))
		footer = " " + leftRendered + strings.Repeat(" ", gap) + rightRendered
	}
	lines = append(lines, footer)

	return renderSpotatuiPanel("", lines, width, height, true, pal)
}

func renderChaptersOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	title := pal.stAccentBold.Render(vs.ChaptersTitle)
	rows := []string{title, ""}

	start, end, boxW, _, _, _, _ := s.ChaptersModalWindow()
	innerW := boxW - 4
	for i := start; i < end; i++ {
		ch := s.Chapters[i]
		ts := formatClock(ch.Time)
		label := fmt.Sprintf("  %s  %s", ts, ch.Title)
		if i == s.ChapterIdx {
			label = fmt.Sprintf("▶ %s  %s", ts, ch.Title)
			rows = append(rows, pal.stWhiteBold.Render(truncatePlain(label, innerW)))
		} else {
			rows = append(rows, pal.stText.Render(truncatePlain(label, innerW)))
		}
	}
	rows = append(rows, "", pal.stDim.Render(vs.ChaptersFooter))
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}

func renderSearchFiltersOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, _ := s.SearchFiltersModalBounds()
	innerW := max(16, boxW-4)
	title := pal.stAccentBold.Render(vs.FilterModalTitle)
	rows := []string{title, ""}
	selStyle := pal.stWhiteSurfB.Width(innerW)

	opts := s.SearchFilterOptionLabels()
	for i, pair := range opts {
		sel := i == s.SearchFilterRow
		prefix := "  "
		if sel {
			prefix = "▶ "
		}
		valTxt := "◀ " + pair[1] + " ▶"
		if !sel {
			valTxt = "  " + pair[1] + "  "
		}
		lblW := runewidth.StringWidth(prefix + pair[0])
		valW := runewidth.StringWidth(valTxt)
		gap := max(1, innerW-lblW-valW)
		if sel {
			line := prefix + pair[0] + strings.Repeat(" ", gap) + valTxt
			rows = append(rows, selStyle.Render(truncatePlain(line, innerW)))
		} else {
			line := pal.stText.Render(prefix+pair[0]) + strings.Repeat(" ", gap) + pal.stCtrlBtn.Render(valTxt)
			rows = append(rows, truncateStyledLine(line, innerW))
		}
	}

	rows = append(rows, "")
	for bi, label := range []string{vs.FilterModalApply, vs.FilterModalReset} {
		rowIdx := 4 + bi
		sel := s.SearchFilterRow == rowIdx
		prefix := "  [ "
		if sel {
			prefix = "▶ [ "
		}
		txt := prefix + label + " ]"
		if sel {
			rows = append(rows, selStyle.Render(truncatePlain(txt, innerW)))
		} else if bi == 0 {
			rows = append(rows, pal.stAccentBold.Render(truncatePlain(txt, innerW)))
		} else {
			rows = append(rows, pal.stAccent.Render(truncatePlain(txt, innerW)))
		}
	}

	rows = append(rows, "", pal.stDim.Render(truncatePlain(vs.FilterModalFooter, innerW)))
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}

func renderPlaylistModal(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, _, _ := s.PlaylistModalBounds()
	innerW := max(16, boxW-4)
	title := pal.stAccentBold.Render(vs.PlaylistModalTitle)
	rows := []string{title, ""}
	selStyle := pal.stWhiteSurfB.Width(innerW)

	if s.PlaylistCreating {
		rows = append(rows,
			pal.stText.Render(truncatePlain(vs.PlaylistModalPrompt, innerW)),
			selStyle.Render(truncatePlain(" "+s.PlaylistNewName+"█", innerW)),
			"",
			pal.stDim.Render(truncatePlain(vs.PlaylistModalFooter, innerW)),
		)
		modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
	}

	totalItems := len(s.PlaylistModalItems) + 1
	maxVis := min(10, totalItems)
	start := 0
	if s.PlaylistModalIdx >= maxVis {
		start = s.PlaylistModalIdx - maxVis + 1
	}
	end := min(totalItems, start+maxVis)

	for i := start; i < end; i++ {
		sel := i == s.PlaylistModalIdx
		prefix := "  "
		if sel {
			prefix = "▶ "
		}
		var line string
		if i < len(s.PlaylistModalItems) {
			pl := s.PlaylistModalItems[i]
			mark := "[ ]"
			if app.PlaylistHasVideo(pl, s.PlaylistModalTarget.ID) {
				mark = "[✓]"
			}
			countStr := i18n.Format(vs.PlaylistCountFmt, map[string]string{"n": strconv.Itoa(len(pl.Videos))})
			line = fmt.Sprintf("%s%s %s (%s)", prefix, mark, pl.Name, countStr)
		} else {
			line = prefix + vs.PlaylistModalCreate
		}
		if sel {
			rows = append(rows, selStyle.Render(truncatePlain(line, innerW)))
		} else if i == len(s.PlaylistModalItems) {
			rows = append(rows, pal.stCtrlBtnBold.Render(truncatePlain(line, innerW)))
		} else {
			rows = append(rows, pal.stText.Render(truncatePlain(line, innerW)))
		}
	}

	rows = append(rows, "", pal.stDim.Render(truncatePlain(vs.PlaylistModalFooter, innerW)))
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}

func renderPaletteOverlay(s *app.State, width, height int, th theme.Theme, pal renderPalette) string {
	vs := s.Catalog().Views
	_, _, boxW, _, _ := s.PaletteModalBounds()
	innerW := max(20, boxW-4)
	title := pal.stAccentBold.Render(truncatePlain(vs.PaletteTitle, innerW))
	selStyle := pal.stWhiteSurfB.Width(innerW)

	inputText := "> " + s.PaletteQuery + "█"
	if strings.TrimSpace(s.PaletteQuery) == "" {
		inputText = "> █  " + vs.PalettePlaceholder
	}
	inputLine := selStyle.Render(truncatePlain(inputText, innerW))
	rows := []string{title, inputLine, ""}

	cmds := s.FilteredPaletteCommands()
	if len(cmds) == 0 {
		rows = append(rows, pal.stMuted.Render(truncatePlain(vs.PaletteEmpty, innerW)))
	} else {
		maxVis := min(10, len(cmds))
		start := 0
		if s.PaletteIdx >= maxVis {
			start = s.PaletteIdx - maxVis + 1
		}
		end := min(len(cmds), start+maxVis)
		for i := start; i < end; i++ {
			c := cmds[i]
			sel := i == s.PaletteIdx
			prefix := "  "
			if sel {
				prefix = "▶ "
			}
			shortcut := "[" + c.Shortcut + "]"
			maxLabel := max(8, innerW-runewidth.StringWidth(prefix)-runewidth.StringWidth(shortcut)-2)
			lbl := truncatePlain(c.Label, maxLabel)
			gap := max(1, innerW-runewidth.StringWidth(prefix+lbl)-runewidth.StringWidth(shortcut))
			if sel {
				line := prefix + lbl + strings.Repeat(" ", gap) + shortcut
				rows = append(rows, selStyle.Render(truncatePlain(line, innerW)))
			} else {
				left := pal.stText.Render(prefix + lbl)
				right := pal.stAccentBold.Render(shortcut)
				rows = append(rows, truncateStyledLine(left+strings.Repeat(" ", gap)+right, innerW))
			}
		}
	}

	rows = append(rows, "", pal.stDim.Render(truncatePlain(vs.PaletteFooter, innerW)))
	modal := th.Toast.BorderForeground(pal.spotAccent).Width(boxW - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, modal)
}
