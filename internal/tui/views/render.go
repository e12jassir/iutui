// Package views renders the Hybrid YouTube Web + Minimalist TUI screens
// from application state, theme styles, and thumbnail renderers.
package views

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
	"github.com/mattn/go-runewidth"
)

const (
	minWidth        = 80
	minHeight       = 24
	fullSidebarMinW = 140
	miniGuideMinW   = 100
	fullSidebarW    = 26
	miniGuideW      = 10
	cardWidth       = 30
	cardGap         = 2
	homeThumbH      = 7
	searchThumbW    = 34
	searchThumbH    = 7
)

var (
	spotPurple         = lipgloss.Color("#FF4D6D")
	spotDimBorder      = lipgloss.Color("#2A2F3D")
	spotDimTitle       = lipgloss.Color("#8B93A7")
	spotifyGreen       = lipgloss.Color("#1DB954")
	brailleFrames      = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	renderPaletteMu    sync.RWMutex
	renderPaletteCache = make(map[renderPaletteKey]renderPalette)
)

type renderPaletteKey struct {
	theme   string
	noColor bool
}

type renderPalette struct {
	custom     bool
	theme      theme.Palette
	resolvedTh theme.Theme
	spotAccent lipgloss.Color
	spotBorder lipgloss.Color
	spotTitle  lipgloss.Color
	text       lipgloss.Color
	white      lipgloss.Color
	muted      lipgloss.Color
	dim        lipgloss.Color
	red        lipgloss.Color
	blue       lipgloss.Color
	yellow     lipgloss.Color
	surf       lipgloss.Color
	ctrlBtn    lipgloss.Color

	stBorder      lipgloss.Style
	stBorderFocus lipgloss.Style
	stTitle       lipgloss.Style
	stTitleFocus  lipgloss.Style
	stWhite       lipgloss.Style
	stWhiteBold   lipgloss.Style
	stWhiteSurfB  lipgloss.Style
	stText        lipgloss.Style
	stTextBold    lipgloss.Style
	stMuted       lipgloss.Style
	stMutedBold   lipgloss.Style
	stMutedSurf   lipgloss.Style
	stDim         lipgloss.Style
	stDimBold     lipgloss.Style
	stAccent      lipgloss.Style
	stAccentBold  lipgloss.Style
	stAccentSurf  lipgloss.Style
	stAccentSurfB lipgloss.Style
	stRed         lipgloss.Style
	stRedBold     lipgloss.Style
	stYellowBold  lipgloss.Style
	stCtrlBtn     lipgloss.Style
	stCtrlBtnBold lipgloss.Style
	stGreenBold   lipgloss.Style
	stSurf        lipgloss.Style
}

func (p *renderPalette) compileStyles() {
	p.stBorder = lipgloss.NewStyle().Foreground(p.spotBorder)
	p.stBorderFocus = lipgloss.NewStyle().Foreground(p.spotAccent).Bold(true)
	p.stTitle = lipgloss.NewStyle().Foreground(p.spotTitle)
	p.stTitleFocus = p.stBorderFocus
	p.stWhite = lipgloss.NewStyle().Foreground(p.white)
	p.stWhiteBold = lipgloss.NewStyle().Foreground(p.white).Bold(true)
	p.stWhiteSurfB = lipgloss.NewStyle().Foreground(p.white).Background(p.surf).Bold(true)
	p.stText = lipgloss.NewStyle().Foreground(p.text)
	p.stTextBold = lipgloss.NewStyle().Foreground(p.text).Bold(true)
	p.stMuted = lipgloss.NewStyle().Foreground(p.muted)
	p.stMutedBold = lipgloss.NewStyle().Foreground(p.muted).Bold(true)
	p.stMutedSurf = lipgloss.NewStyle().Foreground(p.muted).Background(p.surf)
	p.stDim = lipgloss.NewStyle().Foreground(p.dim)
	p.stDimBold = lipgloss.NewStyle().Foreground(p.dim).Bold(true)
	p.stAccent = lipgloss.NewStyle().Foreground(p.spotAccent)
	p.stAccentBold = p.stBorderFocus
	p.stAccentSurf = lipgloss.NewStyle().Foreground(p.spotAccent).Background(p.surf)
	p.stAccentSurfB = lipgloss.NewStyle().Foreground(p.spotAccent).Background(p.surf).Bold(true)
	p.stRed = lipgloss.NewStyle().Foreground(p.red)
	p.stRedBold = lipgloss.NewStyle().Foreground(p.red).Bold(true)
	p.stYellowBold = lipgloss.NewStyle().Foreground(p.yellow).Bold(true)
	p.stCtrlBtn = lipgloss.NewStyle().Foreground(p.ctrlBtn)
	p.stCtrlBtnBold = lipgloss.NewStyle().Foreground(p.ctrlBtn).Bold(true)
	p.stGreenBold = lipgloss.NewStyle().Foreground(spotifyGreen).Bold(true)
	p.stSurf = lipgloss.NewStyle().Background(p.surf)
}

func resolveRenderPalette(themeName string) renderPalette {
	norm := strings.ToLower(strings.TrimSpace(themeName))
	noColor := os.Getenv("NO_COLOR") != ""
	key := renderPaletteKey{theme: norm, noColor: noColor}

	renderPaletteMu.RLock()
	if cached, ok := renderPaletteCache[key]; ok {
		renderPaletteMu.RUnlock()
		return cached
	}
	renderPaletteMu.RUnlock()

	var pal renderPalette
	if !noColor && (norm == "" || norm == "youtube-dark") {
		pal = renderPalette{
			custom:     false,
			resolvedTh: theme.DefaultTheme(),
			spotAccent: spotPurple,
			spotBorder: spotDimBorder,
			spotTitle:  spotDimTitle,
			text:       theme.Text,
			white:      theme.White,
			muted:      theme.Muted,
			dim:        theme.Dim,
			red:        theme.Red,
			blue:       theme.Blue,
			yellow:     theme.Yellow,
			surf:       theme.Surf,
			ctrlBtn:    lipgloss.Color("#38BDF8"),
		}
	} else {
		tp := theme.ByName(themeName)
		pal = renderPalette{
			custom:     true,
			theme:      tp,
			resolvedTh: theme.ThemeFromPalette(tp),
			spotAccent: tp.Accent,
			spotBorder: tp.Border,
			spotTitle:  tp.Muted,
			text:       tp.Text,
			white:      tp.White,
			muted:      tp.Muted,
			dim:        tp.Dim,
			red:        tp.Red,
			blue:       tp.Blue,
			yellow:     tp.Yellow,
			surf:       tp.Surf,
			ctrlBtn:    tp.Secondary,
		}
	}
	pal.compileStyles()

	renderPaletteMu.Lock()
	renderPaletteCache[key] = pal
	renderPaletteMu.Unlock()
	return pal
}

func loadingSpinner(frame int) string {
	if frame < 0 {
		frame = -frame
	}
	return brailleFrames[frame%len(brailleFrames)]
}

func renderLoadingBox(title, subtitle string, frame, width, height int, pal renderPalette) string {
	if width < 8 || height < 3 {
		return fitBlock("", width, height)
	}
	spinner := loadingSpinner(frame)
	header := pal.stAccentBold.Render(
		spinner + " " + truncatePlain(title, max(1, width-6)),
	)
	lines := []string{header}
	if strings.TrimSpace(subtitle) != "" {
		lines = append(lines, pal.stMuted.Render(truncatePlain(subtitle, max(1, width-6))))
	}
	placed := lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, strings.Join(lines, "\n"))
	return fitBlock(placed, width, height)
}

func renderSpotatuiPanel(title string, content []string, width, height int, focused bool, pal renderPalette) string {
	if width < 4 {
		width = 4
	}
	if height < 3 {
		height = 3
	}
	borderStyle := pal.stBorder
	titleStyle := pal.stTitle
	if focused {
		borderStyle = pal.stBorderFocus
		titleStyle = pal.stTitleFocus
	}

	innerW := width - 2
	var top strings.Builder
	top.WriteString(borderStyle.Render("╭"))
	if title != "" {
		t := truncatePlain(title, max(1, innerW-1))
		tw := runewidth.StringWidth(t)
		top.WriteString(titleStyle.Render(t))
		if rem := innerW - tw; rem > 0 {
			top.WriteString(borderStyle.Render(strings.Repeat("─", rem)))
		}
	} else {
		top.WriteString(borderStyle.Render(strings.Repeat("─", innerW)))
	}
	top.WriteString(borderStyle.Render("╮"))

	bodyH := height - 2
	lines := make([]string, 0, height)
	lines = append(lines, top.String())
	vert := borderStyle.Render("│")
	for i := 0; i < bodyH; i++ {
		row := ""
		if i < len(content) {
			row = content[i]
		}
		rw := lipgloss.Width(row)
		if rw > innerW {
			row = truncateStyledLine(row, innerW)
			rw = lipgloss.Width(row)
		}
		pad := max(0, innerW-rw)
		lines = append(lines, vert+row+strings.Repeat(" ", pad)+vert)
	}
	lines = append(lines, borderStyle.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return strings.Join(lines, "\n")
}

// Render produces the full terminal UI frame for the given application state,
// theme, and thumbnail renderer, strictly bounded to s.Width x s.Height.
func Render(s *app.State, th theme.Theme, tr thumbs.Renderer) string {
	if s == nil {
		return ""
	}
	if tr == nil {
		tr = thumbs.NewTextRenderer()
	}
	pal := resolveRenderPalette(s.ThemeName)
	if pal.custom || strings.TrimSpace(s.ThemeName) != "" {
		th = pal.resolvedTh
	}
	// Allow Fullscreen Zen lyrics to scale cleanly down to 28x8 so zooming the
	// terminal font (Ctrl++ in Ghostty) makes lyrics genuinely huge without hitting
	// the 80x24 grid minimum.
	if s.ShowLyrics && s.LyricsFullscreen && s.Width >= 28 && s.Height >= 8 {
		if s.ActiveModal() == app.ModalNone && (!s.ShowQueue || s.QueueSideWidth() != 0) {
			return renderLyricsFullscreen(s, s.Width, s.Height, th, tr, pal)
		}
		if s.Width < minWidth || s.Height < minHeight {
			switch {
			case s.ShowStillWatching:
				return fitBlock(renderStillWatchingOverlay(s, s.Width, s.Height, th, tr, pal), s.Width, s.Height)
			case s.ShowPalette:
				return fitBlock(renderPaletteOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowCastModal:
				return fitBlock(renderCastOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowQualityModal:
				return fitBlock(renderQualityOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowSearchFilters:
				return fitBlock(renderSearchFiltersOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowPlaylistModal:
				return fitBlock(renderPlaylistModal(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowQueue && s.QueueSideWidth() == 0:
				return fitBlock(renderQueueOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowChapters:
				return fitBlock(renderChaptersOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowSettings:
				return fitBlock(renderSettingsOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			case s.ShowHelp:
				return fitBlock(renderHelpOverlay(s, s.Width, s.Height, th, pal), s.Width, s.Height)
			}
			return renderLyricsFullscreen(s, s.Width, s.Height, th, tr, pal)
		}
	}
	if s.Width < minWidth || s.Height < minHeight {
		return renderTooSmall(s.Width, s.Height, th, pal, s.Catalog().Views)
	}

	topBar := renderTopPanels(s, th, tr, s.Width, pal)

	hasPlayer := s.HasPlayerBar()
	middleH := s.Height - 3 // top(3)
	if hasPlayer {
		middleH = s.Height - 8 // top(3) + player(5)
	}
	if middleH < 4 {
		middleH = 4
	}

	sideW := sidebarWidthFor(s.Width)
	remW := s.Width - sideW
	lyricsSideW := s.LyricsSideWidth()
	queueSideW := s.QueueSideWidth()
	detailsSideW := s.DetailsSideWidth()
	mainW := remW - lyricsSideW - queueSideW - detailsSideW

	mainPane := renderMain(s, th, tr, mainW, middleH, pal)
	if s.Focus == app.FocusSearch && len(s.SearchSuggestions) > 0 {
		sugCount := min(6, len(s.SearchSuggestions))
		sugH := sugCount + 2
		if middleH-sugH < 4 {
			sugH = max(0, middleH-4)
		}
		if sugH >= 3 {
			sugPanel := renderSearchSuggestionsPanel(s, mainW, sugH, pal)
			mainPane = overlayTopLeftBlock(mainPane, sugPanel, mainW, middleH)
		}
	}

	var panes []string
	switch {
	case s.Width >= fullSidebarMinW:
		panes = append(panes, renderSidebarFull(s, th, fullSidebarW, middleH, pal))
	case s.Width >= miniGuideMinW:
		panes = append(panes, renderMiniGuide(s, th, miniGuideW, middleH, pal))
	}
	panes = append(panes, mainPane)
	if lyricsSideW > 0 {
		panes = append(panes, renderLyricsPanel(s, th, lyricsSideW, middleH, pal))
	} else if queueSideW > 0 {
		panes = append(panes, renderQueueSidePanel(s, th, tr, queueSideW, middleH, pal))
	} else if detailsSideW > 0 {
		panes = append(panes, renderDetailsSidePanel(s, th, detailsSideW, middleH, pal))
	}
	middle := panes[0]
	if len(panes) > 1 {
		middle = lipgloss.JoinHorizontal(lipgloss.Top, panes...)
	}

	var parts []string
	parts = append(parts, topBar)
	parts = append(parts, middle)
	if hasPlayer {
		playerBar := renderPlayerPanel(s, th, s.Width, pal)
		parts = append(parts, playerBar)
	}
	frame := lipgloss.JoinVertical(lipgloss.Left, parts...)
	if s.ShowStillWatching {
		frame = renderStillWatchingOverlay(s, s.Width, s.Height, th, tr, pal)
	} else if s.ShowPalette {
		frame = renderPaletteOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowCastModal {
		frame = renderCastOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowQualityModal {
		frame = renderQualityOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowSearchFilters {
		frame = renderSearchFiltersOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowPlaylistModal {
		frame = renderPlaylistModal(s, s.Width, s.Height, th, pal)
	} else if s.ShowQueue && queueSideW == 0 {
		frame = renderQueueOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowChapters {
		frame = renderChaptersOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowSettings {
		frame = renderSettingsOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowHelp {
		frame = renderHelpOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowLyrics && s.LyricsFullscreen {
		frame = renderLyricsFullscreen(s, s.Width, s.Height, th, tr, pal)
	} else if s.ShowLyrics && lyricsSideW == 0 {
		frame = renderLyricsOverlay(s, s.Width, s.Height, th, pal)
	} else if s.ShowDetails && detailsSideW == 0 {
		frame = renderDetailsOverlay(s, s.Width, s.Height, th, pal)
	}
	return fitBlock(frame, s.Width, s.Height)
}

func renderSearchSuggestionsPanel(s *app.State, panelW, sugH int, pal renderPalette) string {
	innerW := max(4, panelW-2)

	maxItems := max(1, min(len(s.SearchSuggestions), sugH-2))
	title := s.Catalog().Views.SuggestionsTitle

	rows := make([]string, 0, maxItems)
	for i := 0; i < maxItems; i++ {
		sug := s.SearchSuggestions[i]
		if i == s.SuggestIdx {
			row := "▸ " + sug
			rows = append(rows, pal.stAccentBold.Render(truncatePlain(row, innerW)))
		} else {
			row := "  " + sug
			rows = append(rows, pal.stText.Render(truncatePlain(row, innerW)))
		}
	}

	return renderSpotatuiPanel(title, rows, panelW, sugH, true, pal)
}

func overlayTopLeftBlock(base, overlay string, width, height int) string {
	baseLines := strings.Split(padBlock(base, width, height), "\n")
	overLines := strings.Split(overlay, "\n")
	for i := 0; i < len(overLines) && i < len(baseLines); i++ {
		line := overLines[i]
		w := lipgloss.Width(line)
		if w > width {
			baseLines[i] = truncateStyledLine(line, width)
			continue
		}
		rightSuffix := dropLeftColumns(baseLines[i], w)
		composed := line + rightSuffix
		if cw := lipgloss.Width(composed); cw < width {
			composed += strings.Repeat(" ", width-cw)
		} else if cw > width {
			composed = truncateStyledLine(composed, width)
		}
		baseLines[i] = composed
	}
	return strings.Join(baseLines, "\n")
}

// dropLeftColumns skips the first cols display cells of an ANSI-styled line while
// tracking active SGR attributes so the remaining right-hand content keeps its
// exact colors and alignment untouched.
func dropLeftColumns(s string, cols int) string {
	if cols <= 0 {
		return s
	}
	var activeSGR strings.Builder
	skipped := 0
	i := 0
	n := len(s)
	for i < n {
		if s[i] == '\x1b' {
			if i+1 < n && s[i+1] == '[' {
				j := i + 2
				for j < n && (s[j] < 0x40 || s[j] > 0x7E) {
					j++
				}
				if j < n {
					seq := s[i : j+1]
					if s[j] == 'm' {
						if seq == "\x1b[0m" || seq == "\x1b[m" {
							activeSGR.Reset()
						} else {
							activeSGR.WriteString(seq)
						}
					}
					i = j + 1
					continue
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := runewidth.RuneWidth(r)
		if r == 0x10EEEE && rw == 0 {
			rw = 1
		}
		if rw == 0 {
			if skipped < cols {
				i += size
				continue
			}
			// Combining mark immediately after the last skipped cell still belongs to that skipped cell.
			if skipped == cols {
				i += size
				continue
			}
		}
		if skipped >= cols {
			if activeSGR.Len() > 0 {
				return "\x1b[0m" + activeSGR.String() + s[i:]
			}
			return "\x1b[0m" + s[i:]
		}
		skipped += rw
		i += size
	}
	return ""
}

func renderTooSmall(w, h int, th theme.Theme, pal renderPalette, vs i18n.ViewStrings) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	msg1 := vs.TooSmallTitle
	msg2 := i18n.Format(vs.TooSmallCurrent, map[string]string{
		"w":  strconv.Itoa(w),
		"h":  strconv.Itoa(h),
		"mw": strconv.Itoa(minWidth),
		"mh": strconv.Itoa(minHeight),
	})
	msg3 := vs.TooSmallHint

	boxStyle := th.Toast.Align(lipgloss.Center)
	content := strings.Join([]string{
		pal.stRedBold.Render(truncatePlain(msg1, max(1, w-4))),
		pal.stText.Render(truncatePlain(msg2, max(1, w-4))),
		pal.stMuted.Render(truncatePlain(msg3, max(1, w-4))),
	}, "\n")
	box := boxStyle.Render(content)
	placed := lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, box)
	return fitBlock(placed, w, h)
}

func sidebarWidthFor(totalW int) int {
	switch {
	case totalW >= fullSidebarMinW:
		return fullSidebarW
	case totalW >= miniGuideMinW:
		return miniGuideW
	default:
		return 0
	}
}

func renderTopPanels(s *app.State, _ theme.Theme, _ thumbs.Renderer, width int, pal renderPalette) string {
	sideW := sidebarWidthFor(width)
	remW := width - sideW
	actionsW := 15
	searchPanelW := max(24, remW-actionsW)
	innerW := searchPanelW - 2

	isLoading := s.Syncing || s.SearchPending || s.SearchMoreLoading || s.ChannelPending || s.ChannelMoreLoading || s.PlaylistPending || s.PlaylistMoreLoading || s.LyricsLoading || s.DetailsLoading || s.CommentsLoading || s.CommentsMoreLoading || s.LiveLoading[s.ActiveTab] || s.FeedMoreLoading[s.ActiveTab] || s.RemoteChipLoading != ""
	syncSt := pal.stMuted
	syncIcon := "󰑐"
	if isLoading {
		syncSt = pal.stAccentBold
		syncIcon = loadingSpinner(s.AnimFrame)
	}
	syncBtn := syncSt.Render(" " + syncIcon + " ")
	syncBtnW := lipgloss.Width(syncBtn)
	textAvail := max(4, innerW-syncBtnW-2)

	var leftTxt string
	if s.Focus == app.FocusSearch {
		if s.SearchDraft == "" && s.SearchQuery != "" {
			if textAvail >= 4 {
				leftTxt = " " + pal.stWhite.Render("█") + " " + pal.stMuted.Render(truncatePlain(s.SearchQuery, max(0, textAvail-3)))
			} else {
				leftTxt = " " + pal.stWhite.Render("█")
			}
		} else {
			leftTxt = renderSearchInputLine(s.SearchDraft, s.SearchCursorPos(), textAvail, pal, s.Catalog().Views)
		}
	} else {
		searchText := "󰍉 " + s.Catalog().Views.SearchPlaceholder
		textStyle := pal.stMuted
		if s.SearchQuery != "" {
			searchText = "󰍉 " + s.SearchQuery
			textStyle = pal.stWhite
		}
		leftTxt = textStyle.Render(" " + truncatePlain(searchText, max(1, textAvail-1)))
	}
	gap := max(1, innerW-lipgloss.Width(leftTxt)-syncBtnW-1)
	searchRow := leftTxt + strings.Repeat(" ", gap) + syncBtn + " "
	searchPanel := renderSpotatuiPanel("", []string{searchRow}, searchPanelW, 3, s.Focus == app.FocusSearch, pal)

	actStyle := pal.stMuted
	if s.ShowHelp {
		actStyle = pal.stAccentBold
	}
	setStyle := pal.stMuted
	if s.ShowSettings {
		setStyle = pal.stAccentBold
	}
	quitStyle := pal.stMuted
	actionsRow := "  " + actStyle.Render("󰋗") + "   " + setStyle.Render("󰒓") + "   " + quitStyle.Render("󰐥") + "  "
	actionsPanel := renderSpotatuiPanel("", []string{actionsRow}, actionsW, 3, s.ShowHelp || s.ShowSettings || s.ShowChapters, pal)

	right := lipgloss.JoinHorizontal(lipgloss.Top, searchPanel, actionsPanel)
	if sideW <= 0 {
		return fitBlock(right, width, 3)
	}

	accentBrand := pal.stRedBold
	if s.ThemeName == "terminal" {
		accentBrand = pal.stAccentBold
	}
	brandText := accentBrand.Render("▶") + " " + pal.stWhiteBold.Render("iutui")
	if sideW >= fullSidebarW {
		if ver := strings.TrimSpace(s.AppVersion); ver != "" {
			if !strings.HasPrefix(ver, "v") {
				ver = "v" + ver
			}
			brandText += pal.stDim.Render(" · " + ver)
		}
	}
	brandInner := max(2, sideW-2)
	brandCentered := lipgloss.PlaceHorizontal(brandInner, lipgloss.Center, truncateStyledLine(brandText, brandInner))
	brandPanel := renderSpotatuiPanel("", []string{brandCentered}, sideW, 3, false, pal)

	return fitBlock(lipgloss.JoinHorizontal(lipgloss.Top, brandPanel, right), width, 3)
}

func renderSearchInputLine(draft string, cursor int, avail int, pal renderPalette, vs i18n.ViewStrings) string {
	whiteStyle := pal.stWhite
	cursorStyle := pal.stWhiteBold.Reverse(true)
	mutedStyle := pal.stMuted

	if draft == "" {
		if avail >= 10 {
			return " " + whiteStyle.Render("█") + mutedStyle.Render(" "+truncatePlain(vs.SearchPlaceholder, max(0, avail-3)))
		}
		return " " + whiteStyle.Render("█")
	}

	runes := []rune(draft)
	if cursor < 0 {
		cursor = 0
	} else if cursor > len(runes) {
		cursor = len(runes)
	}

	budget := max(1, avail-1)
	widths := make([]int, len(runes))
	totalW := 0
	for i, r := range runes {
		w := runewidth.RuneWidth(r)
		if w <= 0 {
			w = 1
		}
		widths[i] = w
		totalW += w
	}

	if cursor == len(runes) {
		if totalW+1 <= budget {
			return " " + whiteStyle.Render(draft+"█")
		}
		rem := max(0, budget-2)
		used := 0
		start := len(runes)
		for i := len(runes) - 1; i >= 0; i-- {
			if used+widths[i] > rem {
				break
			}
			used += widths[i]
			start = i
		}
		return " " + whiteStyle.Render("…"+string(runes[start:])+"█")
	}

	if totalW <= budget {
		var b strings.Builder
		b.WriteByte(' ')
		if cursor > 0 {
			b.WriteString(whiteStyle.Render(string(runes[:cursor])))
		}
		b.WriteString(cursorStyle.Render(string(runes[cursor])))
		if cursor+1 < len(runes) {
			b.WriteString(whiteStyle.Render(string(runes[cursor+1:])))
		}
		return b.String()
	}

	windowWidth := func(st, en int) int {
		w := 0
		if st > 0 {
			w++
		}
		for i := st; i < en; i++ {
			w += widths[i]
		}
		if en < len(runes) {
			w++
		}
		return w
	}

	start, end := cursor, cursor+1
	preferLeft := true
	for {
		grew := false
		if preferLeft {
			if start > 0 && windowWidth(start-1, end) <= budget {
				start--
				grew = true
			} else if end < len(runes) && windowWidth(start, end+1) <= budget {
				end++
				grew = true
			}
		} else {
			if end < len(runes) && windowWidth(start, end+1) <= budget {
				end++
				grew = true
			} else if start > 0 && windowWidth(start-1, end) <= budget {
				start--
				grew = true
			}
		}
		if !grew {
			break
		}
		preferLeft = !preferLeft
	}

	var prefix strings.Builder
	if start > 0 {
		prefix.WriteRune('…')
	}
	prefix.WriteString(string(runes[start:cursor]))

	var suffix strings.Builder
	suffix.WriteString(string(runes[cursor+1 : end]))
	if end < len(runes) {
		suffix.WriteRune('…')
	}

	var outB strings.Builder
	outB.WriteByte(' ')
	if prefix.Len() > 0 {
		outB.WriteString(whiteStyle.Render(prefix.String()))
	}
	outB.WriteString(cursorStyle.Render(string(runes[cursor])))
	if suffix.Len() > 0 {
		outB.WriteString(whiteStyle.Render(suffix.String()))
	}
	out := outB.String()
	if avail > 0 && lipgloss.Width(out) > avail {
		return truncateStyledLine(out, avail)
	}
	return out
}

func renderChips(s *app.State, th theme.Theme, width int, pal renderPalette) string {
	var line string
	switch s.View {
	case app.ViewChannel:
		parts := make([]string, 0, len(app.ChannelTabKeys))
		for i := range app.ChannelTabKeys {
			lbl := s.ChannelTabLabel(i)
			if i == s.ChannelTab {
				parts = append(parts, th.ChipActive.Render(lbl))
			} else {
				parts = append(parts, th.Chip.Render(lbl))
			}
		}
		line = " " + strings.Join(parts, " ")
		if s.ChannelContinuation != "" && s.Toast == "" {
			hint := pal.stDim.Render(s.Catalog().Views.DetailsLoadMoreHint)
			if rem := width - lipgloss.Width(line) - lipgloss.Width(hint) - 2; rem > 0 {
				line += strings.Repeat(" ", rem) + hint
			}
		}
	case app.ViewPlaylist:
		vs := s.Catalog().Views
		tag := th.ChipActive.Render(vs.PlaylistLocalTag)
		if !s.PlaylistIsLocal {
			tag = th.ChipActive.Render(vs.TabPlaylists)
		}
		count := th.Chip.Render(i18n.Format(vs.PlaylistCountFmt, map[string]string{"n": strconv.Itoa(len(s.PlaylistVideos))}))
		line = " " + tag + " " + count
		if s.PlaylistContinuation != "" && s.Toast == "" {
			hint := pal.stDim.Render(vs.DetailsLoadMoreHint)
			if rem := width - lipgloss.Width(line) - lipgloss.Width(hint) - 2; rem > 0 {
				line += strings.Repeat(" ", rem) + hint
			}
		}
	default:
		chips := s.ActiveHomeChips()
		active := s.HomeChip

		parts := make([]string, 0, len(chips))
		for i, c := range chips {
			lbl := s.ChipLabel(c.Label)
			if i == active {
				parts = append(parts, th.ChipActive.Render(lbl))
			} else {
				parts = append(parts, th.Chip.Render(lbl))
			}
		}
		line = " " + strings.Join(parts, " ")
		if (s.HasPlayerBar() || s.Toast == "") && s.FeedMoreLoading[s.ActiveTab] {
			vs := s.Catalog().Views
			rightHint := pal.stAccentBold.Render(loadingSpinner(s.AnimFrame) + " " + vs.DetailsLoadingMore)
			if rem := width - lipgloss.Width(line) - lipgloss.Width(rightHint) - 1; rem > 0 {
				line += strings.Repeat(" ", rem) + rightHint
			}
		}
	}
	if !s.HasPlayerBar() && s.Toast != "" {
		maxToast := min(runewidth.StringWidth(s.Toast), max(12, width/3))
		toastTxt := truncatePlain(s.Toast, maxToast)
		toastStyled := pal.stAccentBold.Render(toastTxt)
		toastW := lipgloss.Width(toastStyled)
		maxLeft := max(0, width-toastW-2)
		if maxLeft >= 8 {
			if lipgloss.Width(line) > maxLeft {
				line = truncateStyledLine(line, maxLeft)
			}
			leftW := lipgloss.Width(line)
			spacer := max(1, width-leftW-toastW-1)
			line = line + strings.Repeat(" ", spacer) + toastStyled
		}
	}
	if s.LibraryFilterActive || strings.TrimSpace(s.LibraryFilter) != "" {
		pill := renderLibraryFilterPill(s, max(8, width/3), pal)
		pillW := lipgloss.Width(pill)
		maxLeft := max(0, width-pillW-2)
		if maxLeft >= 8 && pillW > 0 {
			if lipgloss.Width(line) > maxLeft {
				line = truncateStyledLine(line, maxLeft)
			}
			leftW := lipgloss.Width(line)
			spacer := max(1, width-leftW-pillW-1)
			line = line + strings.Repeat(" ", spacer) + pill
		}
	}
	return fitBlock(line, width, 1)
}

func renderLibraryFilterPill(s *app.State, maxW int, pal renderPalette) string {
	cursor := ""
	st := pal.stAccent
	if s.LibraryFilterActive {
		cursor = "█"
		st = pal.stAccentBold
	}
	txt := truncatePlain("󰈲 "+s.LibraryFilter+cursor, maxW)
	return st.Render(txt)
}

func renderSidebarFull(s *app.State, th theme.Theme, width, height int, pal renderPalette) string {
	vs := s.Catalog().Views
	innerW := max(4, width-2)
	sectionStyle := pal.stDimBold
	divider := pal.stBorder.Render(" " + strings.Repeat("─", max(1, innerW-2)))

	// Row 0 (y=3) is the rounded panel top border; PRINCIPAL sits at y=4 -> tabs at y=5..7.
	var lines []string
	lines = append(lines, sectionStyle.Render(vs.SidebarMain))
	for _, t := range []model.Tab{model.TabHome, model.TabMusic, model.TabSubscriptions} {
		lines = append(lines, renderSidebarTabLine(t, tabLabel(t, vs), t == s.ActiveTab, s.Focus == app.FocusSidebar, "", th, innerW, pal))
	}

	lines = append(lines, divider)
	lines = append(lines, sectionStyle.Render(vs.SidebarLibrary))
	for _, t := range []model.Tab{model.TabHistory, model.TabWatchLater, model.TabPlaylists, model.TabLiked, model.TabDownloads} {
		lines = append(lines, renderSidebarTabLine(t, tabLabel(t, vs), t == s.ActiveTab, s.Focus == app.FocusSidebar, "", th, innerW, pal))
	}

	lines = append(lines, divider)
	lines = append(lines, sectionStyle.Render(vs.SidebarSubscriptions))
	if len(s.Subscriptions) == 0 {
		lines = append(lines, pal.stDim.Render(vs.SidebarNoChannels))
	} else {
		maxSubs := min(len(s.Subscriptions), 4)
		subIcon := pal.stMuted.Render("󰀄")
		for i := 0; i < maxSubs; i++ {
			if len(lines) >= height-3 {
				break
			}
			sub := s.Subscriptions[i]
			displayName := s.SubscriptionDisplayName(sub)
			name := truncatePlain(displayName, max(1, innerW-6))
			lines = append(lines, "  "+subIcon+"  "+pal.stText.Render(name))
		}
		if len(s.Subscriptions) > maxSubs && len(lines) < height-2 {
			lines = append(lines, pal.stDim.Render(i18n.Format(vs.SidebarMoreSubs, map[string]string{"n": strconv.Itoa(len(s.Subscriptions) - maxSubs)})))
		}
	}

	return renderSpotatuiPanel("", lines, width, height, s.Focus == app.FocusSidebar, pal)
}

func monoTabIcon(t model.Tab) string {
	switch t {
	case model.TabHome:
		return "󰋜"
	case model.TabMusic:
		return "󰝚"
	case model.TabSubscriptions:
		return "󰗃"
	case model.TabHistory:
		return "󰋚"
	case model.TabWatchLater:
		return "󰥔"
	case model.TabPlaylists:
		return "󰲸"
	case model.TabLiked:
		return "󰋑"
	case model.TabDownloads:
		return "󰇚"
	default:
		return "•"
	}
}

func renderSidebarTabLine(t model.Tab, name string, active, focused bool, badge string, th theme.Theme, width int, pal renderPalette) string {
	if active {
		rail := pal.stAccentSurfB.Render("▎")
		textSt := pal.stWhiteSurfB
		if focused {
			textSt = pal.stAccentSurfB
		}
		badgeSt := pal.stMutedSurf
		maxLabel := max(1, width-2)
		if badge != "" && width > 14 {
			bw := runewidth.StringWidth(badge) + 1
			maxLabel = max(1, width-2-bw)
		} else {
			badge = ""
		}
		lbl := truncatePlain(" "+monoTabIcon(t)+"  "+name, maxLabel)
		row := rail + textSt.Render(lbl)
		used := 1 + runewidth.StringWidth(lbl)
		if badge != "" {
			pad := max(1, width-used-runewidth.StringWidth(badge)-1)
			row += textSt.Render(strings.Repeat(" ", pad)) + badgeSt.Render(badge+" ")
			return row
		}
		if pad := max(0, width-used); pad > 0 {
			row += textSt.Render(strings.Repeat(" ", pad))
		}
		return row
	}
	if badge != "" && width > 14 {
		bw := runewidth.StringWidth(badge) + 1
		lbl := truncatePlain("  "+monoTabIcon(t)+"  "+name, max(1, width-bw-2))
		pad := max(1, width-runewidth.StringWidth(lbl)-runewidth.StringWidth(badge)-1)
		return pal.stMuted.Render(lbl) +
			strings.Repeat(" ", pad) +
			pal.stDim.Render(badge+" ")
	}
	lbl := truncatePlain("  "+monoTabIcon(t)+"  "+name, max(1, width-1))
	pad := max(0, width-runewidth.StringWidth(lbl))
	return pal.stMuted.Render(lbl) + strings.Repeat(" ", pad)
}

func centerPlainStyled(plain string, width int, st lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	trimmed := truncatePlain(plain, width)
	w := runewidth.StringWidth(trimmed)
	padLeft := max(0, (width-w)/2)
	padRight := max(0, width-w-padLeft)
	return strings.Repeat(" ", padLeft) + st.Render(trimmed) + strings.Repeat(" ", padRight)
}

func renderMiniGuide(s *app.State, _ theme.Theme, width, height int, pal renderPalette) string {
	innerW := max(4, width-2)
	boxInner := max(2, innerW-2)
	vs := s.Catalog().Views

	tabs := []model.Tab{model.TabHome, model.TabMusic, model.TabSubscriptions, model.TabHistory, model.TabDownloads}
	lines := make([]string, 0, len(tabs)*3+1)
	borderSt := pal.stAccentBold
	actIconSt := pal.stAccentBold
	actLblSt := pal.stWhiteBold
	inactIconSt := pal.stMuted
	inactLblSt := pal.stDim

	for _, t := range tabs {
		icon := monoTabIcon(t)
		lbl := shortTabLabel(t, vs)
		if t == s.ActiveTab && s.View == app.ViewHome {
			iconTok := " " + icon + " "
			tokW := runewidth.StringWidth(iconTok)
			leftDashes := max(0, (boxInner-tokW)/2)
			rightDashes := max(0, boxInner-tokW-leftDashes)
			top := borderSt.Render("╭"+strings.Repeat("─", leftDashes)) +
				actIconSt.Render(iconTok) +
				borderSt.Render(strings.Repeat("─", rightDashes)+"╮")
			lbRow := borderSt.Render("│") + centerPlainStyled(lbl, boxInner, actLblSt) + borderSt.Render("│")
			bot := borderSt.Render("╰" + strings.Repeat("─", boxInner) + "╯")
			lines = append(lines, top, lbRow, bot)
			continue
		}
		lines = append(lines,
			centerPlainStyled(icon, innerW, inactIconSt),
			centerPlainStyled(lbl, innerW, inactLblSt),
			"",
		)
	}
	return renderSpotatuiPanel("", lines, width, height, s.Focus == app.FocusSidebar, pal)
}

func renderMain(s *app.State, th theme.Theme, tr thumbs.Renderer, width, height int, pal renderPalette) string {
	innerW := max(10, width-2)
	showChips := s.View != app.ViewSearch
	bodyH := max(1, height-2)
	if !showChips {
		bodyH = max(1, height-1)
	}

	headerRow := ""
	if s.View == app.ViewSearch || s.View == app.ViewChannel || s.View == app.ViewPlaylist {
		vs := s.Catalog().Views
		headerIcon := "󰍉"
		title := i18n.Format(vs.HeaderSearch, map[string]string{"query": s.SearchQuery})
		if s.View == app.ViewSearch && !s.SearchFilter.IsDefault() {
			if sum := s.SearchFilterSummary(); sum != "" {
				title += " · " + i18n.Format(vs.SearchFilterBadge, map[string]string{"summary": sum})
			}
		}
		switch s.View {
		case app.ViewChannel:
			headerIcon = "󰗃"
			title = i18n.Format(vs.HeaderChannel, map[string]string{"title": s.ChannelTitle})
			if strings.TrimSpace(s.ChannelSubscribers) != "" {
				title += " · " + s.ChannelSubscribers
			}
		case app.ViewPlaylist:
			headerIcon = "󰲸"
			title = i18n.Format(vs.HeaderPlaylist, map[string]string{"title": s.PlaylistTitle})
		}
		headerRow = pal.stAccentBold.Render(" "+headerIcon) + " " +
			pal.stWhiteBold.Render(truncatePlain(title, max(4, innerW-6)))
		if s.View == app.ViewSearch && !s.SearchPending && s.SearchContinuation != "" && (s.HasPlayerBar() || s.Toast == "") {
			hint := pal.stDim.Render(vs.DetailsLoadMoreHint)
			if rem := innerW - lipgloss.Width(headerRow) - lipgloss.Width(hint) - 1; rem > 0 {
				headerRow += strings.Repeat(" ", rem) + hint
			}
		}
	}
	if !showChips && !s.HasPlayerBar() && s.Toast != "" {
		leftW := lipgloss.Width(headerRow)
		avail := innerW - leftW - 2
		if avail >= 8 {
			toastTxt := truncatePlain(s.Toast, avail)
			toastStyled := pal.stAccentBold.Render(toastTxt)
			spacer := max(1, innerW-leftW-lipgloss.Width(toastStyled)-1)
			headerRow = headerRow + strings.Repeat(" ", spacer) + toastStyled
		}
	}
	if !showChips && (s.LibraryFilterActive || strings.TrimSpace(s.LibraryFilter) != "") {
		leftW := lipgloss.Width(headerRow)
		avail := innerW - leftW - 2
		if avail >= 4 {
			pill := renderLibraryFilterPill(s, avail, pal)
			spacer := max(1, innerW-leftW-lipgloss.Width(pill)-1)
			headerRow = headerRow + strings.Repeat(" ", spacer) + pill
		}
	}
	if pad := max(0, innerW-lipgloss.Width(headerRow)); pad > 0 {
		headerRow += strings.Repeat(" ", pad)
	}

	var body string
	if s.View == app.ViewSearch || s.View == app.ViewChannel || s.View == app.ViewPlaylist {
		body = renderSearchList(s, th, tr, innerW, bodyH, pal)
	} else {
		body = renderHomeGrid(s, th, tr, innerW, bodyH, pal)
	}

	bodyLines := strings.Split(body, "\n")
	allLines := make([]string, 0, height)
	allLines = append(allLines, " "+truncateStyledLine(headerRow, innerW)+" ")
	if showChips {
		chips := renderChips(s, th, innerW, pal)
		allLines = append(allLines, " "+truncateStyledLine(chips, innerW)+" ")
	}
	for i := 0; i < bodyH; i++ {
		row := ""
		if i < len(bodyLines) {
			row = bodyLines[i]
		}
		rw := lipgloss.Width(row)
		if rw > innerW {
			row = truncateStyledLine(row, innerW)
			rw = lipgloss.Width(row)
		}
		pad := max(0, innerW-rw)
		allLines = append(allLines, " "+row+strings.Repeat(" ", pad)+" ")
	}
	return fitBlock(strings.Join(allLines, "\n"), width, height)
}

func fitBlock(s string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	var clamp *lipgloss.Style
	for i, l := range lines {
		if lipgloss.Width(l) > width {
			if clamp == nil {
				st := lipgloss.NewStyle().MaxWidth(width)
				clamp = &st
			}
			lines[i] = clamp.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}

func wrapTwoLines(text string, width int) [2]string {
	if width <= 0 {
		return [2]string{"", ""}
	}
	text = strings.TrimSpace(text)
	if runewidth.StringWidth(text) <= width {
		return [2]string{text, ""}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return [2]string{"", ""}
	}

	var line1 strings.Builder
	idx := 0
	for idx < len(words) {
		w := words[idx]
		cand := w
		if line1.Len() > 0 {
			cand = line1.String() + " " + w
		}
		if runewidth.StringWidth(cand) <= width {
			if line1.Len() > 0 {
				line1.WriteByte(' ')
			}
			line1.WriteString(w)
			idx++
		} else {
			if line1.Len() == 0 {
				// Single word longer than width: hard-split by runes.
				line1.WriteString(runewidth.Truncate(w, width, ""))
				rest := strings.TrimPrefix(w, line1.String())
				words[idx] = rest
			}
			break
		}
	}

	rem := strings.Join(words[idx:], " ")
	line2 := truncatePlain(rem, width)
	return [2]string{line1.String(), line2}
}

func truncatePlain(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	return runewidth.Truncate(s, maxW, "…")
}

func truncateStyledLine(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	return lipgloss.NewStyle().MaxWidth(maxW).Render(s)
}

func tabLabel(t model.Tab, vs i18n.ViewStrings) string {
	switch t {
	case model.TabHome:
		return vs.TabHome
	case model.TabMusic:
		return vs.TabMusic
	case model.TabSubscriptions:
		return vs.TabSubscriptions
	case model.TabHistory:
		return vs.TabHistory
	case model.TabWatchLater:
		return vs.TabWatchLater
	case model.TabPlaylists:
		return vs.TabPlaylists
	case model.TabLiked:
		return vs.TabLiked
	case model.TabDownloads:
		return vs.TabDownloads
	default:
		return t.String()
	}
}

func shortTabLabel(t model.Tab, vs i18n.ViewStrings) string {
	switch t {
	case model.TabHome:
		return vs.TabHome
	case model.TabMusic:
		return vs.TabMusic
	case model.TabSubscriptions:
		return vs.ShortTabSubs
	case model.TabDownloads:
		return vs.ShortTabDownloads
	case model.TabHistory:
		return vs.ShortTabHistory
	default:
		return tabLabel(t, vs)
	}
}

func padBlock(s string, width, height int) string {
	clamped := fitBlock(s, width, height)
	if height <= 0 {
		return clamped
	}
	lines := strings.Split(clamped, "\n")
	blank := strings.Repeat(" ", max(0, width))
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return strings.Join(lines[:height], "\n")
}
