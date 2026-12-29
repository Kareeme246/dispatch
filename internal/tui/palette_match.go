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

type matchTier int

const (
	tierNone matchTier = iota
	tierHidden
	tierWordStarts
	tierPrefix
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
			letter, starts := matchLetter, startsWord(t, j)
			if starts {
				letter += matchWordStart
			}
			if i == 0 {
				if starts {
					scores[i][j] = letter
				}
				continue
			}
			if j > 0 && scores[i-1][j-1] != none {
				scores[i][j], from[i][j] = scores[i-1][j-1]+letter+matchInRow, j-1
			}
			if starts && best != none && best+letter-matchGap > scores[i][j] {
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
	return scores[last][end], hits, true
}

func startsWord(text []rune, at int) bool {
	return at == 0 || !inWord(text[at-1]) || !inWord(text[at])
}

func inWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func matchTierOf(term, text string) (matchTier, int, []int) {
	score, hits, ok := fuzzyMatch(term, text)
	if !ok {
		return tierNone, 0, nil
	}
	if last := len(hits) - 1; hits[last]-hits[0] == last {
		if end := hits[last] + 1; end == len([]rune(text)) || !inWord([]rune(text)[end]) {
			score += matchWordStart
		}
		return tierPrefix, score, hits
	}
	return tierWordStarts, score, hits
}

func (e paletteEntry) match(query string) (paletteEntry, bool) {
	e.tier = tierPrefix
	for _, term := range strings.Fields(query) {
		titleTier, titleScore, titleHits := matchTierOf(term, e.title)
		noteTier, noteScore, noteHits := matchTierOf(term, e.note)
		hiddenTier, _, _ := matchTierOf(term, e.hidden)
		tier := max(titleTier, noteTier)
		switch {
		case tier == tierNone && hiddenTier == tierPrefix:
			tier = tierHidden
			e.score += matchLetter * len([]rune(term))
		case tier == tierNone:
			return e, false
		case titleTier == tier && (noteTier < tier || titleScore+matchTitle >= noteScore+matchNote):
			e.score += titleScore + matchTitle
			e.titleHits = append(slices.Clone(e.titleHits), titleHits...)
		default:
			e.score += noteScore + matchNote
			e.noteHits = append(slices.Clone(e.noteHits), noteHits...)
		}
		e.tier = min(e.tier, tier)
	}
	return e, true
}

func (e paletteEntry) fitNote(room int) (string, []int) {
	need := room - lipgloss.Width(e.title) - paletteNoteGap
	note, hits := e.note, e.noteHits
	for _, shorter := range e.shortNotes {
		if lipgloss.Width(note) <= need {
			break
		}
		note, hits = shorter, moveHits(e.note, shorter, e.noteHits)
	}
	return note, hits
}

func moveHits(full, shorter string, hits []int) []int {
	kept := strings.Split(shorter, hintSeparator)
	var out []int
	from, to := 0, 0
	for _, part := range strings.Split(full, hintSeparator) {
		if len(kept) > 0 && strings.HasPrefix(part, kept[0]) {
			size := len([]rune(kept[0]))
			for _, hit := range hits {
				if hit >= from && hit < from+size {
					out = append(out, hit-from+to)
				}
			}
			to += size + len([]rune(hintSeparator))
			kept = kept[1:]
		}
		from += len([]rune(part)) + len([]rune(hintSeparator))
	}
	return out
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
		if a.tier != b.tier {
			return int(b.tier - a.tier)
		}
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
