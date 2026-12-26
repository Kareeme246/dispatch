package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRunRowsAlignTheirColumns(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	now := time.Now()
	runs := make([]model.Run, 0, 3)
	for i, issue := range []string{"OFF-3", "OFF-24", "OFF-117"} {
		ended := now.Add(-time.Duration(1+i*700) * time.Minute)
		runs = append(runs, model.Run{
			ID: issue, Project: "alpha", Source: "linear", IssueID: issue, IssueTitle: "Title", Status: model.RunFinished,
			PRNumber: []int{518, 37, 4}[i], PRState: "merged", CreatedAt: ended, UpdatedAt: ended, FinishedAt: &ended,
		})
	}
	cols := m.runColumns(runs, groupDone, now)
	want := ""
	for _, run := range runs {
		row := xansi.Strip(m.renderAgentItem(run, groupDone, cols, 90, false, true, now)[0])
		history := xansi.Strip(m.renderHistoryItem(run, cols, 90, false, true)[0])
		column := func(line, text string) int {
			before, _, _ := strings.Cut(line, text)
			return xansi.StringWidth(before)
		}
		got := fmt.Sprint(column(row, "Title"), column(row, "PR #"), xansi.StringWidth(row), column(history, "Title"))
		if want == "" {
			want = got
		}
		if got != want {
			t.Errorf("%s: columns %s, want %s\n%s", run.ID, got, want, row)
		}
	}
}
