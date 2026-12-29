package tui

import (
	"slices"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
)

const (
	matchLetter    = 10
	matchWordStart = 8
	matchInRow     = 6
	matchGap       = 4
	matchTitle     = 20
	matchNote      = 10
)

func fuzzyMatch(query, text string) (int, []int, bool) {
	q, t := []rune(strings.ToLower(query)), []rune(strings.ToLower(text))
	if len(q) == 0 || len(t) < len(q) || len([]rune(text)) != len(t) {
		return 0, nil, false
	}
	const none = -1 << 30
	scores := make([][]int, len(q))
	from := make([][]int, len(q))
	for i := range q {
		scores[i], from[i] = make([]int, len(t)), make([]int, len(t))
		best, bestAt := none, -1
		for j := range t {
			if i > 0 && j > 1 && scores[i-1][j-2] > best {
				best, bestAt = scores[i-1][j-2], j-2
			}
			scores[i][j], from[i][j] = none, -1
			if q[i] != t[j] {
				continue
			}
			letter := matchLetter
			if startsWord(t, j) {
				letter += matchWordStart
			}
			if i == 0 {
				scores[i][j] = letter
				continue
			}
			if j > 0 && scores[i-1][j-1] != none {
				scores[i][j], from[i][j] = scores[i-1][j-1]+letter+matchInRow, j-1
			}
			if best != none && best+letter-matchGap > scores[i][j] {
				scores[i][j], from[i][j] = best+letter-matchGap, bestAt
			}
		}
	}
	last := len(q) - 1
	end := 0
	for j := range t {
		if scores[last][j] > scores[last][end] {
			end = j
		}
	}
	if scores[last][end] == none {
		return 0, nil, false
	}
	hits := make([]int, len(q))
	for i, j := last, end; i >= 0; i-- {
		hits[i] = j
		j = from[i][j]
	}
	if scattered(hits, t) > len(q)/2 {
		return 0, nil, false
	}
	return scores[last][end], hits, true
}

func startsWord(text []rune, at int) bool {
	if at == 0 {
		return true
	}
	return !unicode.IsLetter(text[at-1]) && !unicode.IsDigit(text[at-1])
}

func scattered(hits []int, text []rune) int {
	jumps := 0
	for i := 1; i < len(hits); i++ {
		if hits[i] != hits[i-1]+1 && !startsWord(text, hits[i]) {
			jumps++
		}
	}
	return jumps
}

func (e paletteEntry) match(query string) (paletteEntry, bool) {
	for _, term := range strings.Fields(query) {
		titleScore, titleHits, inTitle := fuzzyMatch(term, e.title)
		noteScore, noteHits, inNote := fuzzyMatch(term, e.note)
		switch {
		case inTitle && (!inNote || titleScore+matchTitle >= noteScore+matchNote):
			e.score += titleScore + matchTitle
			e.titleHits = append(slices.Clone(e.titleHits), titleHits...)
		case inNote:
			e.score += noteScore + matchNote
			e.noteHits = append(slices.Clone(e.noteHits), noteHits...)
		case strings.Contains(strings.ToLower(e.hidden), strings.ToLower(term)):
			e.score += matchLetter * len([]rune(term))
		default:
			return e, false
		}
	}
	return e, true
}

func rankEntries(entries []paletteEntry, query string) []paletteEntry {
	var out []paletteEntry
	for _, entry := range entries {
		if matched, ok := entry.match(query); ok {
			matched.group = ""
			out = append(out, matched)
		}
	}
	slices.SortStableFunc(out, func(a, b paletteEntry) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return len(a.title) - len(b.title)
	})
	return out
}

func renderHits(text string, hits []int, base, hit lipgloss.Style) string {
	if len(hits) == 0 {
		return base.Render(text)
	}
	var out, run strings.Builder
	inHit := false
	flush := func() {
		if run.Len() == 0 {
			return
		}
		style := base
		if inHit {
			style = hit
		}
		out.WriteString(style.Render(run.String()))
		run.Reset()
	}
	for i, r := range []rune(text) {
		if marked := slices.Contains(hits, i); marked != inHit {
			flush()
			inHit = marked
		}
		run.WriteRune(r)
	}
	flush()
	return out.String()
}
