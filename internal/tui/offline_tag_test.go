package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestOfflineTagStaysVisibleInRunDetail(t *testing.T) {
	for _, width := range []int{110, 160} {
		m, _, _, _ := newTestHarnessModel(t)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m.activePane, m.mainTab = paneMain, tabAgents
		run := m.visibleRuns()[0]
		run.IssueID = strings.Repeat("9", 60)
		m.openRunDetail(run, "")
		if strings.Contains(viewText(m), "daemon offline") {
			t.Fatal("offline tag shown while the daemon is online")
		}
		m.daemonOnline = false
		if view := viewText(m); !strings.Contains(view, "daemon offline (reconnecting...)") || !strings.Contains(view, "› Run") {
			t.Fatalf("width %d: offline tag missing from run detail:\n%s", width, view)
		}
	}
}
