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

const historyTabLabel = "history"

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
	tabs := m.mainTabs()
	items := make([]tabItem, 0, len(tabs))
	for _, tab := range tabs {
		items = append(items, tabItem{
			label:  m.tabLabel(tab),
			active: tab == m.currentTab(),
		})
	}
	return renderPaneTabBar(m.styles, items, focused)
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
	label := "agents"
	if c := m.activeAgentCount(); c > 0 {
		label = fmt.Sprintf("agents %d", c)
	}
	if waiting := len(m.inboxRuns()); waiting > 0 && (!m.isAgentsTab() || m.hasFocusView()) {
		label += fmt.Sprintf(" · ! %d", waiting)
	}
	return label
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
	return m.agentRuns()
}

func runEndedAt(r model.Run) time.Time {
	if r.FinishedAt != nil {
		return *r.FinishedAt
	}
	return r.UpdatedAt
}

func (m *Model) emptyRunsText() string {
	filterHint := ""
	if !m.inOverview() && m.filterAgentsByProject {
		if hint := strings.TrimSpace(m.keys.hint(ctxMain, actToggleFilter, "to show all projects")); hint != "" {
			filterHint = " Press " + hint + "."
		}
	}
	switch {
	case m.isHistoryTab():
		if proj, ok := m.selectedProject(); ok && m.filterAgentsByProject {
			return "No past runs for " + proj.Name + "." + filterHint + " Delivered, failed and cancelled runs land here."
		}
		return "No past runs yet. Delivered, failed and cancelled runs land here."
	case m.inOverview():
		return "No agents running. Select a project to browse its issues and dispatch one."
	default:
		base := "No agents running."
		if proj, ok := m.selectedProject(); ok && m.filterAgentsByProject {
			base = "No agents running for " + proj.Name + "."
		}
		if hint := strings.TrimSpace(m.keys.hint(ctxMain, actNewAgent, "")); hint != "" {
			base += " Dispatch an issue from the Issues tab, or press " + hint + " to start one without an issue."
		} else {
			base += " Switch to the issues tab and press Enter to dispatch."
		}
		return base + filterHint
	}
}

func runMessage(run model.Run) string {
	if run.Status == model.RunDisconnected {
		return formatDisconnectedRunMessage(run, time.Now())
	}
	if run.WasInterrupted() {
		return formatInterruptedRunMessage(run)
	}
	msg := strings.TrimSpace(run.StatusMsg)
	if run.Status == model.RunFailed && strings.TrimSpace(run.ErrorMsg) != "" {
		msg = strings.TrimSpace(run.ErrorMsg)
	}
	if msg == "" {
		msg = run.Status.Label()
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

func (m *Model) noteRunTransition(run model.Run) {
	prev, ok := m.findRunByID(run.ID)
	if !ok || !prev.Status.IsLive() || run.Status.IsLive() {
		return
	}
	status := strings.TrimSpace(run.Status.Label())
	if status == "" {
		status = "finished"
	}
	detail := strings.TrimSpace(run.StatusMsg)
	if detail == "" && run.Status == model.RunFailed {
		detail = strings.TrimSpace(run.ErrorMsg)
	}
	note := fmt.Sprintf("%s %s - also in History", formatRunIssueBadge(run), status)
	if detail != "" && !strings.EqualFold(detail, status) {
		note = fmt.Sprintf("%s %s: %s - also in History", formatRunIssueBadge(run), status, detail)
	}
	m.setToast(note, run.Status == model.RunFailed)
}

func (m *Model) selectedRun() (model.Run, bool) {
	runs := m.visibleRuns()
	if m.agentCursor < 0 || m.agentCursor >= len(runs) {
		return model.Run{}, false
	}
	return runs[m.agentCursor], true
}

func closeActionHint(km keyMap, run model.Run) string {
	switch {
	case run.Status.IsTerminal() && strings.TrimSpace(run.WorktreePath) != "":
		return km.hint(ctxDetail, actClose, "clean up worktree")
	case !run.Status.IsTerminal():
		return km.hint(ctxDetail, actClose, "close")
	default:
		return ""
	}
}

func (m *Model) runsTabActionHint() string {
	run, ok := m.selectedRun()
	if m.isHistoryTab() || (ok && run.Status.IsTerminal()) {
		if ok && strings.TrimSpace(run.WorktreePath) != "" {
			return joinHints(m.keys.hint(ctxMain, actResume, "resume"), m.keys.hint(ctxMain, actClose, "clean up"))
		}
		return ""
	}
	if !ok {
		return m.keys.hint(ctxMain, actJumpToBlock, "jump")
	}
	switch {
	case run.Status == model.RunParked || run.Status == model.RunAwaitingMerge:
		return joinHints(m.keys.hint(ctxMain, actResume, "resume"), m.keys.hint(ctxMain, actClose, "close"))
	case run.Status == model.RunDisconnected:
		return m.keys.hint(ctxMain, actClose, "close")
	case run.Status == model.RunQueued:
		return m.keys.hint(ctxMain, actClose, "close")
	case run.Status == model.RunProvisioning:
		return joinHints(m.keys.hint(ctxMain, actJumpToBlock, "jump"), m.keys.hint(ctxMain, actClose, "close"))
	case run.Status.IsActive():
		return joinHints(
			m.keys.hint(ctxMain, actJumpToBlock, "jump"),
			m.keys.hint(ctxMain, actSuspend, "suspend"),
			m.keys.hint(ctxMain, actClose, "close"),
		)
	default:
		return m.keys.hint(ctxMain, actClose, "close")
	}
}

func (m *Model) projectAttentionCounts(now time.Time) map[string]int {
	counts := make(map[string]int)
	for _, r := range m.runs {
		if g, ok := agentGroupOf(r, now); ok && g == groupNeedsYou {
			counts[r.Project]++
		}
	}
	return counts
}
