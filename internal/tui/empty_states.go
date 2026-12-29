package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

type emptyStateLine struct {
	text  string
	style lipgloss.Style
	key   lipgloss.Style
	cap   string
}

func emptyStateEntriesFromText(text string, style lipgloss.Style) []emptyStateLine {
	paras := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]emptyStateLine, 0, len(paras))
	for _, para := range paras {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		out = append(out, emptyStateLine{text: para, style: style})
	}
	return out
}

func wrapEmptyStateLines(entries []emptyStateLine, width, rows int) []string {
	if width <= 0 || rows <= 0 {
		return nil
	}
	out := make([]string, 0, minInt(rows, 8))
	for _, entry := range entries {
		lead := ""
		if entry.cap != "" {
			lead = entry.key.Render(entry.cap) + " "
		}
		indent := lipgloss.Width(lead)
		for i, line := range wrapText(entry.text, maxInt(1, width-indent)) {
			if len(out) >= rows {
				return out
			}
			if i > 0 {
				lead = strings.Repeat(" ", indent)
			}
			out = append(out, lead+entry.style.Render(line))
		}
	}
	return out
}

func (m *Model) commandEntry(id commandID, text string) []emptyStateLine {
	c := commandByID(id)
	key := capText(m.liveKey(c.action))
	if key == "" || c.refusal(m.app()) != "" {
		return nil
	}
	return []emptyStateLine{{text: text, style: m.styles.rowMuted, key: m.styles.keyCap, cap: key}}
}

func (m *Model) renderEmptyRunsState(width, rows int) []string {
	entries := emptyStateEntriesFromText(m.emptyRunsText(), m.styles.rowMuted)
	if m.isAgentsTab() {
		entries = append(entries, m.commandEntry(cmdNewAgent, "+ new agent")...)
	}
	if _, shown := m.runsHeader(m.headerBudget()); !shown && m.filterAgentsByProject && !m.inOverview() {
		entries = append(entries, m.commandEntry(cmdFilter, "show all projects")...)
	}
	return wrapEmptyStateLines(entries, width, rows)
}

func (m *Model) issueStateEntries() []emptyStateLine {
	st := m.styles
	_, hasProj := m.selectedProject()
	sources := m.availableIssueSources()
	switch {
	case !hasProj:
		return []emptyStateLine{{text: "Select + add project in the sidebar to browse issues.", style: st.rowMuted}}
	case len(sources) == 0:
		return emptyStateEntriesFromText(m.noIssueSourcesNote(), st.rowMuted)
	case m.issuesLoading():
		return []emptyStateLine{{text: m.spinner.View() + " Loading issues...", style: st.rowMuted}}
	case m.issuesErrText() != "":
		entries := []emptyStateLine{{text: m.issuesErrText(), style: st.errorLine}}
		return append(entries, m.commandEntry(cmdRefresh, "retry")...)
	default:
		entries := emptyStateEntriesFromText(m.emptyIssuesText(), st.rowMuted)
		entries = append(entries, m.commandEntry(cmdNewAgent, "start an agent without an issue")...)
		return append(entries, m.commandEntry(cmdNewIssue, "+ new issue")...)
	}
}
