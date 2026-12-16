package lyrics

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	ansiEscapeRe      = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	enhancedLRCTagRe  = regexp.MustCompile(`<\d{1,3}:\d{2}(?::\d{2})?(?:[.,:]\d{1,3})?>`)
	captionNoiseRe    = regexp.MustCompile(`(?i)(?:\[\s*(?:m[uú]sica|music|aplausos|applause|risas|laughter|silencio|silence|instrumental|cheering|v[ií]toreo|ovaci[oó]n|sonido\s+ambiente|__+|\s*[♪♫♩♬]+\s*)\s*\]|\(\s*(?:m[uú]sica|music|aplausos|applause|risas|laughter|instrumental)\s*\))`)
	catalogBracketRe  = regexp.MustCompile(`\[[A-Z]{2,5}[-_ ]?\d{2,6}\]`)
	yearParenRe       = regexp.MustCompile(`[\(\[]\s*(?:19\d{2}|20\d{2})\s*[\)\]]`)
	liveYearParenRe   = regexp.MustCompile(`(?i)[\(\[]\s*live(?:\s+\d{4}|\s+at\s+[^\)\]]+|\s+in\s+[^\)\]]+|\s+from\s+[^\)\]]+)?\s*[\)\]]`)
	artistFeatParenRe = regexp.MustCompile(`(?i)[\(\[]\s*(?:ft\.?|feat\.?|featuring)\b[^\)\]]*[\)\]]`)
	artistFeatTailRe  = regexp.MustCompile(`(?i)\s+\b(?:ft\.?|feat\.?|featuring)\b.*$`)
	musicNoteTrimSet  = "♪♫♩♬ \t"
)

// sanitizeLyricLine strips ANSI escape sequences, control/zero-width characters,
// Enhanced LRC inline word timestamps, YouTube caption noise cues ([Música],
// [Applause], [ __ ]), and decorative leading/trailing music notes.
func sanitizeLyricLine(raw string) string {
	if raw == "" {
		return ""
	}
	s := ansiEscapeRe.ReplaceAllString(raw, "")
	s = enhancedLRCTagRe.ReplaceAllString(s, "")
	s = captionNoiseRe.ReplaceAllString(s, " ")

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060':
			continue
		case '\t', '\n', '\r':
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}

	cleaned := collapseSpaces(b.String())
	cleaned = strings.Trim(cleaned, musicNoteTrimSet)
	cleaned = collapseSpaces(cleaned)
	if cleaned == "" || isOnlyMusicOrPunct(cleaned) {
		return ""
	}
	return cleaned
}

func isOnlyMusicOrPunct(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// sanitizeWordCueText cleans a single Enhanced LRC or YouTube JSON3 word/syllable
// cue while preserving a single leading or trailing space boundary so adjacent
// cues reconstruct the exact spacing of the full lyric line.
func sanitizeWordCueText(raw string) string {
	if raw == "" {
		return ""
	}
	s := ansiEscapeRe.ReplaceAllString(raw, "")
	s = enhancedLRCTagRe.ReplaceAllString(s, "")
	s = captionNoiseRe.ReplaceAllString(s, " ")

	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060':
			continue
		case '\t', '\n', '\r', ' ':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}

	cleaned := b.String()
	trimmed := strings.Trim(cleaned, musicNoteTrimSet)
	if trimmed == "" || isOnlyMusicOrPunct(trimmed) {
		return ""
	}
	leadSpace := strings.HasPrefix(cleaned, " ")
	trailSpace := strings.HasSuffix(cleaned, " ")
	out := trimmed
	if leadSpace {
		out = " " + out
	}
	if trailSpace {
		out += " "
	}
	return out
}

// foldDiacritics lowercases s and maps common Latin accented characters to ASCII
// equivalents for fuzzy artist/track comparison across LRCLib and YouTube.
func foldDiacritics(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á', 'à', 'ä', 'â', 'ã', 'å':
			b.WriteByte('a')
		case 'é', 'è', 'ë', 'ê':
			b.WriteByte('e')
		case 'í', 'ì', 'ï', 'î':
			b.WriteByte('i')
		case 'ó', 'ò', 'ö', 'ô', 'õ', 'ø':
			b.WriteByte('o')
		case 'ú', 'ù', 'ü', 'û':
			b.WriteByte('u')
		case 'ñ':
			b.WriteByte('n')
		case 'ç':
			b.WriteByte('c')
		case 'ý', 'ÿ':
			b.WriteByte('y')
		case '’', '‘', '`', '´':
			b.WriteByte('\'')
		default:
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '\'' {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return collapseSpaces(b.String())
}

func tokenizeForMatch(s string) []string {
	folded := foldDiacritics(s)
	if folded == "" {
		return nil
	}
	raw := strings.Fields(folded)
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		tok = strings.Trim(tok, "'")
		if len(tok) <= 1 {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func tokenOverlapScore(queryTokens, candTokens []string) float64 {
	if len(queryTokens) == 0 || len(candTokens) == 0 {
		return 0
	}
	candSet := make(map[string]bool, len(candTokens))
	for _, t := range candTokens {
		candSet[t] = true
	}
	hits := 0
	for _, t := range queryTokens {
		if candSet[t] {
			hits++
		}
	}
	qRatio := float64(hits) / float64(len(queryTokens))
	cRatio := float64(hits) / float64(len(candTokens))
	return 0.65*qRatio + 0.35*cRatio
}

func tokenSubsetRatio(needles, haystack []string) float64 {
	if len(needles) == 0 || len(haystack) == 0 {
		return 0
	}
	set := make(map[string]bool, len(haystack))
	for _, t := range haystack {
		set[t] = true
	}
	hits := 0
	for _, t := range needles {
		if set[t] {
			hits++
		}
	}
	return float64(hits) / float64(len(needles))
}

// ExtractArtistTrack derives a clean (artist, track) pair from a YouTube video
// title and channel name for exact LRCLib /api/get lookups.
func ExtractArtistTrack(rawTitle, channel string) (artist, track string) {
	s := strings.TrimSpace(rawTitle)
	if s != "" {
		s = trailingPipeAnyRe.ReplaceAllString(s, "")
		s = catalogBracketRe.ReplaceAllString(s, " ")
		s = liveYearParenRe.ReplaceAllString(s, " ")
		s = yearParenRe.ReplaceAllString(s, " ")
		s = artistFeatParenRe.ReplaceAllString(s, " ")
		s = featClauseRe.ReplaceAllString(s, " ")
		s = cleanTitleText(s)
		s = parenNoiseRe.ReplaceAllString(s, " ")
		s = bracketNoiseRe.ReplaceAllString(s, " ")
		s = cjkBracketNoiseRe.ReplaceAllString(s, " ")
		s = stripStandaloneFeatTokens(s)
		s = trimDanglingSeparators(s)
		s = collapseSpaces(s)
	}

	ch := cleanChannelName(channel)
	if ch != "" {
		ch = vevoSuffixRe.ReplaceAllString(ch, "")
		ch = collapseSpaces(ch)
	}

	for _, sep := range []string{" - ", " – ", " — "} {
		if left, right, ok := strings.Cut(s, sep); ok {
			left = trimDanglingSeparators(left)
			right = trimDanglingSeparators(right)
			// Strip trailing extra hyphenated segment (e.g. "Artist - Track - Live").
			if rFirst, _, hasExtra := strings.Cut(right, sep); hasExtra && strings.TrimSpace(rFirst) != "" {
				right = trimDanglingSeparators(rFirst)
			}
			if left != "" && right != "" {
				// If channel clearly matches the right side instead of the left, title is "Track - Artist".
				if ch != "" && foldContains(right, ch) && !foldContains(left, ch) {
					return primaryArtist(right), left
				}
				return primaryArtist(left), right
			}
		}
	}

	return primaryArtist(ch), s
}

func primaryArtist(raw string) string {
	s := collapseSpaces(raw)
	if s == "" {
		return ""
	}
	s = artistFeatParenRe.ReplaceAllString(s, " ")
	s = artistFeatTailRe.ReplaceAllString(s, "")
	s = collapseSpaces(s)
	s = channelSuffixRe.ReplaceAllString(s, "")
	s = collapseSpaces(s)
	if stripped := strings.TrimSpace(vevoSuffixRe.ReplaceAllString(s, "")); len([]rune(stripped)) >= 2 {
		s = stripped
	}
	s = trimDanglingSeparators(s)
	return collapseSpaces(s)
}

func splitCollaboratorArtist(artist string) string {
	s := collapseSpaces(artist)
	if s == "" {
		return ""
	}
	for _, sep := range []string{" x ", " X ", " / ", " & ", ", "} {
		if first, _, ok := strings.Cut(s, sep); ok {
			first = strings.TrimSpace(first)
			if len([]rune(first)) >= 3 {
				return first
			}
		}
	}
	return ""
}

func foldContains(haystack, needle string) bool {
	h := foldDiacritics(haystack)
	n := foldDiacritics(needle)
	if h == "" || n == "" {
		return false
	}
	return strings.Contains(h, n)
}
