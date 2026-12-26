package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestUnfocusedSelectionKeepsColumnsAligned(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	run := model.Run{ID: "run-1", Project: "alpha", Source: "github", IssueID: "7", IssueTitle: "Title", Status: model.RunWorking}
	issue := model.Issue{Source: "github", ID: "7", Title: "Title", State: "open"}
	column := func(line string) int {
		plain := xansi.Strip(line)
		before, _, _ := strings.Cut(plain, "gh#7")
		return lipgloss.Width(before)
	}
	for name, render := range map[string]func(selected bool) string{
		"agents": func(selected bool) string {
			return m.renderAgentItem(run, groupWorking, runColumns{}, 80, selected, false, run.CreatedAt)[0]
		},
		"history":  func(selected bool) string { return m.renderHistoryItem(run, runColumns{}, 80, selected, false)[0] },
		"run rows": func(selected bool) string { return m.renderAgentRow(run, runColumns{}, 80, false, selected) },
		"issues":   func(selected bool) string { return m.renderIssueRow(issue, 80, false, selected) },
	} {
		marked, plain := render(true), render(false)
		if !strings.Contains(marked, cursorMarkGlyph) {
			t.Errorf("%s: selected row has no cursor mark: %q", name, xansi.Strip(marked))
		}
		if strings.Contains(plain, "gh#7") && column(marked) != column(plain) {
			t.Errorf("%s: selection shifts columns: %q vs %q", name, xansi.Strip(marked), xansi.Strip(plain))
		}
	}
}
