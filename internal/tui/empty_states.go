package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

type emptyStateLine struct {
	text  string
	style lipgloss.Style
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
		for _, line := range wrapText(entry.text, width) {
			if len(out) >= rows {
				return out
			}
			out = append(out, entry.style.Render(line))
		}
	}
	return out
}

func (m *Model) renderEmptyRunsState(width, rows int) []string {
	entries := emptyStateEntriesFromText(m.emptyRunsText(), m.styles.rowMuted)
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
		if hint := strings.TrimSpace(m.keys.hint(ctxMain, actRefresh, "to retry")); hint != "" {
			entries = append(entries, emptyStateLine{text: "Press " + hint + ".", style: st.rowMuted})
		}
		return entries
	default:
		return emptyStateEntriesFromText(m.emptyIssuesText(), st.rowMuted)
	}
}
