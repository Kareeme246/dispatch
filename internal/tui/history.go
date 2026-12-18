package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

type mainTab int

const (
	tabAgents mainTab = iota
	tabIssues
	tabHistory
)

const historyTabLabel = "[History]"

func (m *Model) mainTabs() []mainTab {
	if m.inOverview() {
		return []mainTab{tabAgents, tabHistory}
	}
	return []mainTab{tabAgents, tabIssues, tabHistory}
}

func (m *Model) currentTab() mainTab {
	if m.inOverview() && m.mainTab == tabIssues {
		return tabAgents
	}
	return m.mainTab
}

func (m *Model) isAgentsTab() bool  { return m.currentTab() == tabAgents }
func (m *Model) isIssuesTab() bool  { return m.currentTab() == tabIssues }
func (m *Model) isHistoryTab() bool { return m.currentTab() == tabHistory }
func (m *Model) isRunsTab() bool    { return !m.isIssuesTab() }

func (m *Model) cycleMainTab(delta int) tea.Cmd {
	tabs := m.mainTabs()
	cur := 0
	for i, t := range tabs {
		if t == m.currentTab() {
			cur = i
		}
	}
	next := ((cur+delta)%len(tabs) + len(tabs)) % len(tabs)
	return m.selectMainTab(tabs[next])
}

func (m *Model) selectMainTab(tab mainTab) tea.Cmd {
	cur := m.currentTab()
	if tab == cur {
		return nil
	}
	m.snapshotCurrentIssuesSelection()
	if cur != tabIssues {
		m.runCursors[cur] = [2]int{m.agentCursor, m.agentOffset}
	}
	m.mainTab = tab
	restore := tabAgents
	if tab == tabHistory {
		restore = tabHistory
	}
	saved := m.runCursors[restore]
	m.agentCursor, m.agentOffset = saved[0], saved[1]
	m.clampAgentCursor()
	if tab == tabIssues {
		return m.loadIssuesCmd()
	}
	return nil
}

func (m *Model) tabLabel(tab mainTab) string {
	switch tab {
	case tabIssues:
		return issuesTabLabel
	case tabHistory:
		return historyTabLabel
	default:
		return m.agentsTabLabel()
	}
}

func (m *Model) renderTabs(focused bool) string {
	parts := make([]string, 0, 3)
	for _, tab := range m.mainTabs() {
		if focused && tab == m.currentTab() {
			parts = append(parts, m.styles.tabActive.Render(m.tabLabel(tab)))
		} else {
			parts = append(parts, m.styles.tabInactive.Render(m.tabLabel(tab)))
		}
	}
	return strings.Join(parts, " ")
}

func (m *Model) activeAgentCount() int {
	count := 0
	for _, r := range m.liveRuns() {
		if r.Status.IsActive() || r.Status == model.RunQueued {
			count++
		}
	}
	return count
}

func (m *Model) agentsTabLabel() string {
	if c := m.activeAgentCount(); c > 0 {
		return fmt.Sprintf("[Agents (%d)]", c)
	}
	return "[Agents]"
}

func (m *Model) runInScope(r model.Run) bool {
	if !m.filterAgentsByProject {
		return true
	}
	proj, ok := m.selectedProject()
	return !ok || r.Project == proj.Name
}

func (m *Model) liveRuns() []model.Run {
	out := make([]model.Run, 0, len(m.runs))
	for _, r := range m.runs {
		if r.Status.IsLive() && m.runInScope(r) {
			out = append(out, r)
		}
	}
	return out
}

func (m *Model) historyRuns() []model.Run {
	out := make([]model.Run, 0, len(m.runs))
	for _, r := range m.runs {
		if r.Status.IsTerminal() && m.runInScope(r) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return runEndedAt(out[i]).After(runEndedAt(out[j])) })
	return out
}

func (m *Model) visibleRuns() []model.Run {
	if m.isHistoryTab() {
		return m.historyRuns()
	}
	return m.liveRuns()
}

func runEndedAt(r model.Run) time.Time {
	if r.FinishedAt != nil {
		return *r.FinishedAt
	}
	return r.UpdatedAt
}

func (m *Model) emptyRunsText() string {
	switch {
	case m.isHistoryTab():
		return "No past runs yet. Delivered, failed and cancelled runs land here."
	case m.inOverview():
		return "No agents running. Select a project to browse its issues and dispatch one."
	default:
		return "No agents running. Switch to the Issues tab and press d to dispatch."
	}
}

func runMessage(run model.Run) string {
	msg := strings.TrimSpace(run.StatusMsg)
	if run.Status == model.RunFailed && strings.TrimSpace(run.ErrorMsg) != "" {
		msg = strings.TrimSpace(run.ErrorMsg)
	}
	if msg == "" {
		msg = string(run.Status)
	}
	if run.Status.IsTerminal() {
		msg += " · " + relativeAge(runEndedAt(run), time.Now())
	}
	return msg
}

func relativeAge(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "unknown time"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func overviewSummary(runs []model.Run) string {
	active, parked := 0, 0
	projects := make(map[string]bool)
	for _, r := range runs {
		switch {
		case r.Status == model.RunParked:
			parked++
		case r.Status.IsActive() || r.Status == model.RunQueued:
			active++
			projects[r.Project] = true
		}
	}
	parts := make([]string, 0, 2)
	if active > 0 {
		parts = append(parts, fmt.Sprintf("%s running on %s", plural(active, "agent", "agents"), plural(len(projects), "project", "projects")))
	}
	if parked > 0 {
		parts = append(parts, fmt.Sprintf("%d parked", parked))
	}
	return strings.Join(parts, " · ")
}

func (m *Model) noteRunTransition(run model.Run) {
	prev, ok := m.findRunByID(run.ID)
	if !ok || !prev.Status.IsLive() || run.Status.IsLive() {
		return
	}
	note := fmt.Sprintf("%s %s: %s - moved to History", formatIssueBadge(run.Source, run.IssueID), run.Status, strings.TrimSpace(run.StatusMsg))
	m.setToast(note, run.Status == model.RunFailed)
}

func (m *Model) selectedRun() (model.Run, bool) {
	runs := m.visibleRuns()
	if m.agentCursor < 0 || m.agentCursor >= len(runs) {
		return model.Run{}, false
	}
	return runs[m.agentCursor], true
}

func hasCleanableWorktree(run model.Run) bool {
	return run.Status == model.RunParked || (run.Status.IsTerminal() && strings.TrimSpace(run.WorktreePath) != "")
}

func prSummary(run model.Run) string {
	if run.PRNumber == 0 {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("#%d %s · %s", run.PRNumber, run.PRState, run.PRURL))
}

func cancelOrCleanupHint(km keyMap, run model.Run) string {
	switch {
	case hasCleanableWorktree(run):
		return km.hint(ctxDetail, actCancelOrCleanup, "clean up worktree")
	case !run.Status.IsTerminal():
		return km.hint(ctxDetail, actCancelOrCleanup, "cancel")
	default:
		return ""
	}
}

func (m *Model) runsTabActionHint() string {
	run, ok := m.selectedRun()
	switch {
	case ok && hasCleanableWorktree(run):
		return joinHints(m.keys.hint(ctxMain, actResume, "resume"), m.keys.hint(ctxMain, actCancelOrCleanup, "clean up"))
	case m.isHistoryTab():
		return ""
	default:
		return m.keys.hint(ctxMain, actJumpToBlock, "jump to block")
	}
}
