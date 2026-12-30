package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) renderSidebarHosts(width int, rows int) []string {
	selected := m.activePane == paneProjects && m.projectCursor == m.sidebarAddHostIdx()
	if rows < 3 {
		return []string{m.renderAddRow(cmdAddHost, width, selected)}
	}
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
	return append(lines, m.renderAddRow(cmdAddHost, width, selected))
}

func (m *Model) renderAddRow(id commandID, width int, selected bool) string {
	st := m.styles
	c := commandByID(id)
	lead, row, keyCap := "  ", st.rowAdd, st.keyCap
	if selected {
		lead, row, keyCap = "▸ ", st.rowAddSelected, st.keyCapRaised
	}
	label := c.short
	line := row.Render(lead)
	keyRendered := ""
	if key := capText(m.liveKey(c.action)); key != "" {
		candidate := keyCap.Render(key)
		if lipgloss.Width(lead+label+candidate)+1 <= width {
			keyRendered = row.Render(" ") + candidate
		}
	}
	line += row.Render(truncateText(label, maxInt(0, width-lipgloss.Width(line)-lipgloss.Width(keyRendered)))) + keyRendered
	if selected {
		line += row.Render(strings.Repeat(" ", maxInt(0, width-lipgloss.Width(line))))
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(line)
}

func (m *Model) renderSidebarHost(h model.HostMetrics, width int) []string {
	alias := h.Alias
	if alias == "" {
		alias = h.Host
	}
	stale := m.daemonOffline()
	verdict := h.State()
	if stale {
		verdict = "stale"
	}
	vStyle := verdictStyle(verdict, m.styles)
	nameBudget := maxInt(4, width-lipgloss.Width(verdict)-3)
	head := vStyle.Render("●") + " " + m.styles.rowNormal.Render(fmt.Sprintf("%-*s", nameBudget, truncateText(alias, nameBudget))) + " " + vStyle.Render(verdict)
	runsLabel := h.RunsLabel()
	stats := runsLabel
	if stale {
		stats = "metrics stale · " + runsLabel
		if lipgloss.Width(stats) > width-2 {
			stats = "metrics stale"
		}
	} else if h.Link == model.LinkNotSetUp {
		stats = "takes no runs yet"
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
	} else if reason := hostShortReason(h); reason != "" && h.Link == "" {
		stats = runsLabel + " · " + reason
	}
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	return []string{
		clamp.Render(head),
		clamp.Render(m.styles.rowMuted.Render("  " + truncateText(stats, maxInt(1, width-2)))),
	}
}
