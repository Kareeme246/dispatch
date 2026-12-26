package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	hintSeparator   = " · "
	hintRankDefault = 20
	hintRankPrimary = 40
	hintRankHelp    = 100
)

var hintRanks = map[string]int{
	"settings":     1,
	"refresh":      2,
	"projects":     3,
	"tabs":         4,
	"open link":    5,
	"scroll issue": 6,
	"info":         7,
	"add host":     8,
	"pane":         9,
	"messages":     5,
	"cards":        8,
	"prune":        13,
	"close issue":  9,
	"new agent":    10,
	"new issue":    11,
	"explore":      12,
	"quit":         25,
	"back":         30,
	"cancel":       30,
	"prev step":    30,
	"keys":         hintRankHelp,
}

func hintRank(hint string, position int) int {
	if position == 0 {
		return hintRankPrimary
	}
	_, label, _ := strings.Cut(hint, " ")
	if rank, ok := hintRanks[label]; ok {
		return rank
	}
	return hintRankDefault
}

func fitHints(hints string, width int) string {
	parts := strings.Split(hints, hintSeparator)
	ranks := make([]int, len(parts))
	for i, part := range parts {
		ranks[i] = hintRank(part, i)
	}
	for len(parts) > 1 && lipgloss.Width(strings.Join(parts, hintSeparator)) > width {
		drop := len(parts) - 1
		for i := len(parts) - 2; i >= 0; i-- {
			if ranks[i] < ranks[drop] {
				drop = i
			}
		}
		if ranks[drop] == hintRankHelp {
			break
		}
		parts = append(parts[:drop], parts[drop+1:]...)
		ranks = append(ranks[:drop], ranks[drop+1:]...)
	}
	return truncateText(strings.Join(parts, hintSeparator), width)
}
