package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	doneWindow         = 24 * time.Hour
	agentMessageMin    = 24
	groupSpacingMinRow = 20
)

type agentGroup int

const (
	groupNeedsYou agentGroup = iota
	groupWorking
	groupQueued
	groupAwaitingMerge
	groupParked
	groupFailed
	groupDone
	groupCount
)

var agentGroupTitles = [groupCount]string{"NEEDS YOU", "WORKING", "QUEUED", "AWAITING MERGE", "PARKED", "FAILED · last 24h", "DONE · last 24h"}

func agentGroupOf(run model.Run, now time.Time) (agentGroup, bool) {
	if run.Status.IsTerminal() {
		if run.Status == model.RunCancelled || now.Sub(runEndedAt(run)) > doneWindow {
			return 0, false
		}
		if run.NeedsUser() {
			return groupNeedsYou, true
		}
		if run.Status == model.RunFailed {
			return groupFailed, true
		}
		return groupDone, true
	}
	switch {
	case run.NeedsUser():
		return groupNeedsYou, true
	case run.Status == model.RunQueued:
		return groupQueued, true
	case run.Status == model.RunAwaitingMerge:
		return groupAwaitingMerge, true
	case run.Status == model.RunParked:
		return groupParked, true
	default:
		return groupWorking, true
	}
}

func groupRuns(runs []model.Run, now time.Time) [groupCount][]model.Run {
	var groups [groupCount][]model.Run
	for _, r := range runs {
		if g, ok := agentGroupOf(r, now); ok {
			groups[g] = append(groups[g], r)
		}
	}
	sort.SliceStable(groups[groupNeedsYou], func(i, j int) bool {
		return groups[groupNeedsYou][i].WaitingSince().Before(groups[groupNeedsYou][j].WaitingSince())
	})
	sort.SliceStable(groups[groupQueued], func(i, j int) bool {
		a, b := groups[groupQueued][i], groups[groupQueued][j]
		if a.Priority.Rank() != b.Priority.Rank() {
			return a.Priority.Rank() < b.Priority.Rank()
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})
	for _, ended := range [][]model.Run{groups[groupFailed], groups[groupDone]} {
		sort.SliceStable(ended, func(i, j int) bool { return runEndedAt(ended[i]).After(runEndedAt(ended[j])) })
	}
	return groups
}

func (m *Model) agentGroups() [groupCount][]model.Run {
	runs := make([]model.Run, 0, len(m.runs))
	for _, r := range m.runs {
		if m.runInScope(r) {
			runs = append(runs, r)
		}
	}
	return groupRuns(runs, time.Now())
}

func (m *Model) agentRuns() []model.Run {
	groups := m.agentGroups()
	var out []model.Run
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

type agentListRow struct {
	group  agentGroup
	run    int
	start  int
	height int
}

func (m *Model) agentListRows(paneRows int) ([]agentListRow, int) {
	groups := m.agentGroups()
	var rows []agentListRow
	line, run := 0, 0
	for g, runs := range groups {
		if len(runs) == 0 {
			continue
		}
		if line > 0 && paneRows >= groupSpacingMinRow {
			line++
		}
		rows = append(rows, agentListRow{group: agentGroup(g), run: -1, start: line, height: 1})
		line++
		height := 2
		if agentGroup(g) == groupDone {
			height = 1
		}
		for range runs {
			rows = append(rows, agentListRow{group: agentGroup(g), run: run, start: line, height: height})
			line += height
			run++
		}
	}
	return rows, line
}

func (m *Model) resourceErrLines(width int) []string {
	warning := strings.TrimSpace(m.resourceErr)
	if warning == "" || width <= 0 {
		return nil
	}
	wrapped := wrapText("▲ "+warning, width)
	if m.height < shortBelowHeight {
		wrapped = []string{truncateText("▲ "+warning, width)}
	}
	out := make([]string, 0, len(wrapped))
	for _, l := range wrapped {
		out = append(out, m.styles.errorLine.Render(l))
	}
	return out
}

func (m *Model) runsPaneListWidth(lay layoutMetrics) int {
	width := lay.mainInnerW
	if m.inboxVisible() && lay.width >= inboxMinTerminalWidth {
		width -= m.inboxWidth(width) + 3
	}
	return width
}

func (m *Model) runsViewportRows(lay layoutMetrics) int {
	return maxInt(1, lay.paneInnerH-lay.headRows-len(m.resourceErrLines(m.runsPaneListWidth(lay))))
}

func (m *Model) issuesViewportRows(lay layoutMetrics) int {
	return maxInt(1, lay.issuesListRows-len(m.resourceErrLines(lay.mainInnerW)))
}

func (m *Model) clampAgentsAndIssues() {
	m.clampAgentCursor()
	m.clampIssueCursor()
}

func (m *Model) clampAgentCursor() {
	total := len(m.visibleRuns())
	if total == 0 {
		m.agentCursor = 0
		m.agentOffset = 0
		return
	}
	m.agentCursor = maxInt(0, minInt(m.agentCursor, total-1))
	lay := m.computeLayout()
	visible := m.runsViewportRows(lay)
	if !m.isAgentsTab() {
		if m.isHistoryTab() {
			visible = maxInt(1, visible/2)
		}
		m.agentOffset = adjustOffset(m.agentCursor, m.agentOffset, visible, total)
		return
	}
	rows, lines := m.agentListRows(visible)
	for i, row := range rows {
		if row.run != m.agentCursor {
			continue
		}
		top := row.start
		if i > 0 && rows[i-1].run < 0 {
			top = rows[i-1].start
		}
		m.agentOffset = adjustOffset(row.start+row.height-1, m.agentOffset, visible, lines)
		m.agentOffset = minInt(m.agentOffset, top)
	}
}

func (s styles) groupStyle(g agentGroup) lipgloss.Style {
	switch g {
	case groupNeedsYou:
		return s.tinted(s.theme.Peach)
	case groupWorking:
		return s.tinted(s.theme.Teal)
	case groupQueued:
		return s.tinted(s.theme.Yellow)
	case groupFailed:
		return s.errorLine
	case groupDone, groupAwaitingMerge:
		return s.tinted(s.theme.Green)
	default:
		return s.tinted(s.theme.Overlay1)
	}
}

type textSeg struct {
	text  string
	style lipgloss.Style
}

func segsWidth(segs []textSeg) int {
	w := 0
	for _, s := range segs {
		w += lipgloss.Width(s.text)
	}
	return w
}

func renderSegs(segs []textSeg, width int, highlight rowHighlight) string {
	var b strings.Builder
	for _, s := range segs {
		if width <= 0 {
			break
		}
		text := truncateText(s.text, width)
		width -= lipgloss.Width(text)
		style := s.style
		if highlight != nil {
			style = highlight(style)
		}
		b.WriteString(style.Render(text))
	}
	return b.String()
}

func renderSplitLine(left, right []textSeg, width int, highlight rowHighlight) string {
	rightW := segsWidth(right)
	leftRoom := width
	if rightW > 0 {
		leftRoom = maxInt(1, width-rightW-1)
	}
	line := renderSegs(left, leftRoom, highlight)
	gap := strings.Repeat(" ", maxInt(0, width-minInt(segsWidth(left), leftRoom)-rightW))
	if highlight != nil {
		gap = highlight(lipgloss.NewStyle()).Render(gap)
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(line + gap + renderSegs(right, rightW, highlight))
}

func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func sinceText(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	return shortDuration(now.Sub(t))
}

func runElapsed(run model.Run, g agentGroup, now time.Time) string {
	switch {
	case g == groupNeedsYou:
		return sinceText(run.WaitingSince(), now)
	case g == groupDone || g == groupFailed:
		return sinceText(runEndedAt(run), now)
	case g == groupParked || g == groupAwaitingMerge:
		return sinceText(run.UpdatedAt, now)
	case run.StartedAt != nil && g != groupQueued:
		return sinceText(*run.StartedAt, now)
	default:
		return sinceText(run.CreatedAt, now)
	}
}

func runSourceMark(run model.Run, st styles) textSeg {
	source := run.Source
	if all := run.AllIssues(); len(all) > 0 {
		source = all[0].Source
	}
	glyph, colour := st.sourceMark(source)
	return textSeg{glyph + " ", st.tinted(colour)}
}

func runTitle(run model.Run) string {
	if title := strings.TrimSpace(run.IssueTitle); title != "" {
		return title
	}
	return string(run.Task)
}

func waitingLabel(run model.Run) string {
	act, ok := run.PendingAction()
	if !ok {
		if strings.TrimSpace(run.PRProblem) != "" {
			return "PR problem"
		}
		return ""
	}
	switch act.Kind {
	case model.ActionApprove, model.ActionDeny:
		return "permission"
	case model.ActionApproveDesign:
		return "design approval"
	case model.ActionOpenBoard:
		return "Lavish review"
	case model.ActionOpenReview:
		return "review gate"
	default:
		if run.BlockedOn != "" {
			return run.BlockedOn
		}
		return "waiting for you"
	}
}

func agentMessage(run model.Run, g agentGroup) string {
	if act, ok := run.PendingAction(); ok {
		switch act.Kind {
		case model.ActionApprove:
			ask := strings.TrimPrefix(strings.TrimSpace(run.StatusMsg), "approve ")
			if ask == "" || strings.Contains(ask, "permission") {
				return "waiting for permission"
			}
			return "permission: " + ask
		case model.ActionApproveDesign:
			return "design is ready for your approval"
		case model.ActionOpenBoard:
			return "awaiting Lavish review"
		case model.ActionOpenReview:
			return "review is waiting at a gate"
		}
	}
	if problem := strings.TrimSpace(run.PRProblem); problem != "" {
		return problem
	}
	msg := runMessage(run)
	switch {
	case g == groupQueued && (msg == "" || msg == string(model.RunQueued)):
		return "waiting for a free host"
	case run.Status == model.RunIdle && msg == string(model.RunIdle):
		msg = "done, waiting for you"
	}
	if run.Status == model.RunIdle && run.PRNumber > 0 {
		return fmt.Sprintf("PR #%d open · %s", run.PRNumber, msg)
	}
	return msg
}

func (m *Model) agentMetaVariants(run model.Run) []string {
	name := strings.TrimSpace(run.Harness)
	host := strings.TrimSpace(run.AssignedHost)
	if run.Status == model.RunDisconnected {
		host = ""
	}
	if host != "" {
		host = model.HostDisplayName(host, m.hosts)
	}
	join := func(parts ...string) string {
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			if part != "" {
				kept = append(kept, part)
			}
		}
		return strings.Join(kept, " · ")
	}
	full := strings.TrimSpace(name + " " + strings.TrimSpace(run.Model))
	return []string{join(full, host), join(name, host), name}
}

func (m *Model) agentGlyph(run model.Run, g agentGroup) textSeg {
	st := m.styles
	if g == groupNeedsYou && (run.Status == model.RunBlocked || run.Status == model.RunIdle || run.Status == model.RunWorking || run.Status == model.RunAwaitingMerge) {
		return textSeg{"!", st.tinted(st.theme.Peach).Bold(true)}
	}
	if run.WasInterrupted() {
		return textSeg{"⚠", st.statusStyle(model.RunFailed)}
	}
	return textSeg{statusGlyph(run.Status, m.spinner.View()), st.statusStyle(run.Status)}
}

func (m *Model) agentTag(run model.Run, g agentGroup) textSeg {
	st := m.styles
	switch {
	case g == groupQueued && run.Priority != "":
		style := st.badgePriority
		switch run.Priority {
		case model.PriorityCritical:
			style = st.badgeP0
		case model.PriorityHigh:
			style = st.badgeP1
		}
		return textSeg{run.Priority.Badge(), style}
	case (g == groupDone || g == groupFailed) && run.PRNumber > 0:
		return textSeg{formatPRBadge(run.PRNumber, run.PRState), st.prStateStyle(run.PRState)}
	}
	return textSeg{}
}

func (m *Model) agentRightSegs(run model.Run, g agentGroup, cols runColumns, now time.Time) []textSeg {
	var segs []textSeg
	if tag := m.agentTag(run, g); tag.text != "" {
		segs = append(segs, textSeg{padRight(tag.text, cols.tag) + "  ", tag.style})
	}
	if elapsed := runElapsed(run, g, now); elapsed != "" {
		pad := strings.Repeat(" ", maxInt(0, cols.age-lipgloss.Width(elapsed)))
		segs = append(segs, textSeg{pad + elapsed, m.styles.rowMuted})
	}
	return segs
}

func (m *Model) renderAgentItem(run model.Run, g agentGroup, cols runColumns, width int, selected, focused bool, now time.Time) []string {
	st := m.styles
	glyph := m.agentGlyph(run, g)
	restW := maxInt(1, width-2)
	var highlight rowHighlight
	if selected && focused {
		highlight = st.highlighted
	}

	badge := textSeg{padRight(formatRunIssueBadge(run), cols.badge) + "  ", st.badgeIssue}
	head := []textSeg{runSourceMark(run, st), badge, {runTitle(run), st.rowNormal}}
	first := glyph.style.Render(glyph.text) + st.cursorGap(selected && !focused) + renderSplitLine(head, m.agentRightSegs(run, g, cols, now), restW, highlight)
	if g == groupDone {
		return []string{first}
	}

	msg := agentMessage(run, g)
	if g == groupFailed {
		msg = runReason(run)
	}
	if m.inOverview() {
		msg = run.Project + " · " + msg
	}
	msgStyle := st.rowMuted
	switch {
	case g == groupFailed, g == groupNeedsYou && (run.Status == model.RunFailed || run.WasInterrupted()):
		msgStyle = st.errorLine
	case g == groupNeedsYou:
		msgStyle = st.tinted(st.theme.Yellow)
	}
	if pending := m.runPendingLabel(run.ID); pending != "" {
		msg = m.spinner.View() + " " + pending
		msgStyle = st.tinted(st.theme.Yellow)
	}
	meta := ""
	for _, variant := range m.agentMetaVariants(run) {
		if variant != "" && restW-lipgloss.Width(variant)-3 >= minInt(lipgloss.Width(msg), agentMessageMin) {
			meta = " · " + variant
			break
		}
	}
	msg = truncateText(msg, maxInt(1, restW-lipgloss.Width(meta)))
	sub := []textSeg{{msg, msgStyle}, {meta, st.syncTag}}
	return []string{first, "  " + renderSplitLine(sub, nil, restW, highlight)}
}

func (m *Model) renderAgentList(width, rows int, focused bool) []string {
	runs := m.agentRuns()
	if len(runs) == 0 {
		return m.renderEmptyRunsState(width, rows)
	}
	now := time.Now()
	plan, total := m.agentListRows(rows)
	lines := make([]string, total)
	groups := m.agentGroups()
	var cols [groupCount]runColumns
	for g, members := range groups {
		cols[g] = m.runColumns(members, agentGroup(g), now)
	}
	for _, row := range plan {
		if row.run < 0 {
			title := m.styles.groupStyle(row.group).Bold(true).Render(agentGroupTitles[row.group])
			lines[row.start] = title + m.styles.syncTag.Render(fmt.Sprintf(" %d", len(groups[row.group])))
			continue
		}
		copy(lines[row.start:], m.renderAgentItem(runs[row.run], row.group, cols[row.group], width, row.run == m.agentCursor, focused, now))
	}
	offset := maxInt(0, minInt(m.agentOffset, total-rows))
	return m.withAddRow(lines[offset:minInt(total, offset+rows)], cmdNewAgent, width, rows)
}

func (m *Model) withAddRow(lines []string, id commandID, width, rows int) []string {
	row := m.capForCommand(id, m.app(), m.styles.rowMuted)
	if row == "" || len(lines) >= rows {
		return lines
	}
	if rows >= groupSpacingMinRow && len(lines)+1 < rows {
		lines = append(lines, "")
	}
	return append(lines, lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render("  "+row))
}

func (m *Model) agentCounts(width int) string {
	groups := m.agentGroups()
	labels := [groupCount]string{"needs you", "working", "queued", "awaiting merge", "parked", "", ""}
	order := []agentGroup{groupNeedsYou, groupWorking, groupQueued, groupAwaitingMerge, groupParked}
	if m.inboxVisible() && m.inboxWide() {
		order = append(order[1:], groupNeedsYou)
	}
	var counts [groupCount]string
	used := 0
	for _, g := range order {
		label := labels[g]
		if len(groups[g]) == 0 {
			continue
		}
		if g == groupNeedsYou && len(groups[g]) > 1 {
			label = "need you"
		}
		text := fmt.Sprintf("● %d %s", len(groups[g]), label)
		if used+len(capGap)+lipgloss.Width(text) > width {
			continue
		}
		counts[g] = capGap + m.styles.groupStyle(g).Render(text)
		used += len(capGap) + lipgloss.Width(text)
	}
	return strings.Join(counts[:], "")
}

func (m *Model) renderRunsPane(lay layoutMetrics, focused bool, divStyle lipgloss.Style) string {
	width := lay.mainInnerW
	inboxW := 0
	inboxOnly := false
	if m.inboxVisible() {
		if m.inboxWide() {
			inboxW = m.inboxWidth(width)
			width -= inboxW + 3
		} else {
			inboxOnly = m.inboxFocused()
		}
	}

	offline := m.daemonStatusTag(width)
	header := fitWorkspaceHeader(m.styles, width, offline, inboxW == 0, m.version, m.updateAvailable(), func(leftBudget int) string {
		if inboxOnly {
			return m.inboxTitle()
		}
		left := m.runsHeader(leftBudget)
		if m.isAgentsTab() {
			room := leftBudget - lipgloss.Width(left)
			if room > 0 {
				left += m.agentCounts(room)
			}
		}
		return left
	})
	listDiv := divStyle
	if m.inboxFocused() && inboxW > 0 {
		listDiv = m.styles.dividerMuted
	}
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	hintRow := ""
	if !inboxOnly {
		hintRow = m.mainHintRow(width)
	}
	lines := []string{hintRow, clamp.Render(header), listDiv.Render(strings.Repeat("─", width))}
	lines = lines[len(lines)-lay.headRows:]
	lines = append(lines, m.resourceErrLines(width)...)
	rows := m.runsViewportRows(lay)
	switch {
	case inboxOnly:
		lines = append(lines, m.renderInbox(width, rows)...)
	case m.isAgentsTab():
		lines = append(lines, m.renderAgentList(width, rows, focused && !m.inboxFocused())...)
	default:
		lines = append(lines, m.renderOverviewHistory(width, rows, focused)...)
	}
	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	lines = lines[:lay.paneInnerH]
	if inboxW > 0 {
		m.joinInbox(lines, width, inboxW, lay.headRows)
	}
	content := strings.Join(lines, "\n")
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderOverviewHistory(width, rows int, focused bool) []string {
	return m.renderHistoryList(width, rows, focused)
}

func (m *Model) renderHistoryList(width, rows int, focused bool) []string {
	runs := m.historyRuns()
	if len(runs) == 0 {
		return m.renderEmptyRunsState(width, rows)
	}
	visible := maxInt(1, rows/2)
	offset := maxInt(0, minInt(m.agentOffset, maxInt(0, len(runs)-visible)))
	var lines []string
	cols := m.runColumns(runs, groupDone, time.Now())
	for i := offset; i < len(runs) && i < offset+visible; i++ {
		lines = append(lines, m.renderHistoryItem(runs[i], cols, width, i == m.agentCursor, focused)...)
	}
	return lines[:minInt(len(lines), rows)]
}

func (m *Model) historyRightSegs(run model.Run) []textSeg {
	st := m.styles
	var segs []textSeg
	if run.Status == model.RunFailed {
		segs = append(segs, textSeg{"failed  ", st.errorLine})
	}
	if run.PRNumber > 0 {
		segs = append(segs, textSeg{formatPRBadge(run.PRNumber, run.PRState) + "  ", st.prStateStyle(run.PRState)})
	}
	return segs
}

func (m *Model) renderHistoryItem(run model.Run, cols runColumns, width int, selected, focused bool) []string {
	st := m.styles
	glyph := textSeg{statusGlyph(run.Status, ""), st.statusStyle(run.Status)}
	restW := maxInt(1, width-2)
	var highlight rowHighlight
	if selected && focused {
		highlight = st.highlighted
	}
	head := []textSeg{runSourceMark(run, st), {padRight(formatRunIssueBadge(run), cols.badge) + "  ", st.badgeIssue}, {runTitle(run), st.rowNormal}}
	msg := runMessage(run)
	if m.inOverview() {
		msg = run.Project + " · " + msg
	}
	if pending := m.runPendingLabel(run.ID); pending != "" {
		msg = m.spinner.View() + " " + pending
		if m.inOverview() {
			msg = run.Project + " · " + msg
		}
	}
	sub := []textSeg{{msg, st.rowMuted}}
	return []string{
		glyph.style.Render(glyph.text) + st.cursorGap(selected && !focused) + renderSplitLine(head, m.historyRightSegs(run), restW, highlight),
		"  " + renderSplitLine(sub, nil, restW, highlight),
	}
}

func (m *Model) renderAgentRow(run model.Run, cols runColumns, width int, highlighted bool, cursorMark bool) string {
	statusBadge := renderRunStatusBadge(run, m.spinner.View(), m.styles)
	rest := padRight(formatRunIssueBadge(run), cols.badge) + "  " + runMessage(run)
	restW := maxInt(1, width-lipgloss.Width(statusBadge)-1)
	var highlight rowHighlight
	if highlighted {
		highlight = m.styles.highlighted
	}
	return statusBadge + m.styles.cursorGap(cursorMark) + renderSplitLine([]textSeg{{rest, m.styles.rowNormal}}, nil, restW, highlight)
}
