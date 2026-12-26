package tui

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

type runColumns struct {
	badge int
	tag   int
	age   int
}

func padRight(text string, width int) string {
	return text + strings.Repeat(" ", maxInt(0, width-lipgloss.Width(text)))
}

func (m *Model) runColumns(runs []model.Run, g agentGroup, now time.Time) runColumns {
	var cols runColumns
	for _, run := range runs {
		cols.badge = max(cols.badge, min(lipgloss.Width(formatRunIssueBadge(run)), maxAlignedBadgeWidth))
		cols.tag = max(cols.tag, lipgloss.Width(m.agentTag(run, g).text))
		cols.age = max(cols.age, lipgloss.Width(runElapsed(run, g, now)))
	}
	return cols
}
