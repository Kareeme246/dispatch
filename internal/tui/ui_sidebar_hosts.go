package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) renderSidebarHosts(width int, rows int) []string {
	lines := []string{
		m.styles.dividerMuted.Render(strings.Repeat("─", width)),
		m.styles.sectionLabel.MaxWidth(width).MaxHeight(1).Render(truncateText("hosts", width)),
	}
	if len(m.hosts) == 0 {
		lines = append(lines, m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText("No hosts added yet", width)))
	}
	capacityRows := maxInt(0, rows-3)
	limit := minInt(len(m.hosts), capacityRows/sidebarHostRowsPerHost)
	moreCount := 0
	if len(m.hosts) > limit {
		limit = minInt(len(m.hosts), maxInt(0, capacityRows-1)/sidebarHostRowsPerHost)
		moreCount = len(m.hosts) - limit
	}
	for i := 0; i < limit; i++ {
		lines = append(lines, m.renderSidebarHost(m.hosts[i], width)...)
	}
	if moreCount > 0 {
		more := fmt.Sprintf("  +%d more hosts", moreCount)
		lines = append(lines, m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText(more, width)))
	}
	label := truncateText("+ add host", width-2)
	if m.activePane == paneProjects && m.projectCursor == m.sidebarAddHostIdx() {
		lines = append(lines, m.styles.rowAddSelected.Width(width).MaxWidth(width).MaxHeight(1).Render("▸ "+label))
	} else {
		lines = append(lines, m.styles.rowAdd.MaxWidth(width).MaxHeight(1).Render("  "+label))
	}
	return lines
}

func (m *Model) renderSidebarHost(h model.HostMetrics, width int) []string {
	alias := h.Alias
	if alias == "" {
		alias = h.Host
	}
	stale := m.daemonOffline()
	verdict := h.Verdict
	if verdict == "" {
		verdict = "unknown"
	}
	if stale {
		verdict = "stale"
	}
	vStyle := verdictStyle(verdict, m.styles)
	nameBudget := maxInt(4, width-lipgloss.Width(verdict)-3)
	head := vStyle.Render("●") + " " + m.styles.rowNormal.Render(fmt.Sprintf("%-*s", nameBudget, truncateText(alias, nameBudget))) + " " + vStyle.Render(verdict)
	runsLabel := fmt.Sprintf("%d runs", h.ActiveRuns)
	if h.ActiveRuns == 1 {
		runsLabel = "1 run"
	}
	stats := runsLabel
	if stale {
		stats = "metrics stale · " + runsLabel
		if lipgloss.Width(stats) > width-2 {
			stats = "metrics stale"
		}
	} else if h.CPUPct != 0 || h.MemPct != 0 {
		for _, candidate := range []string{
			fmt.Sprintf("%s · CPU %.0f%% MEM %.0f%%", runsLabel, h.CPUPct, h.MemPct),
			fmt.Sprintf("%s · %.0f%% cpu %.0f%% mem", runsLabel, h.CPUPct, h.MemPct),
		} {
			stats = candidate
			if lipgloss.Width(candidate) <= width-2 {
				break
			}
		}
	} else if reason := hostShortReason(h); reason != "" {
		stats = runsLabel + " · " + reason
	}
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	return []string{
		clamp.Render(head),
		clamp.Render(m.styles.rowMuted.Render("  " + truncateText(stats, maxInt(1, width-2)))),
	}
}
