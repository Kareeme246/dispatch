package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	hintSeparator = " · "
	capGap        = "  "
	footerGap     = 2
)

func keyText(key string) string {
	switch key {
	case "pgdown":
		return "pgdn"
	case "left":
		return "←"
	case "right":
		return "→"
	case "up":
		return "↑"
	case "down":
		return "↓"
	}
	if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
		return "⇧" + key
	}
	if rest, ok := strings.CutPrefix(key, "ctrl+"); ok {
		return "^" + strings.ToUpper(rest)
	}
	return key
}

func capText(key string) string {
	if key == "enter" {
		return "↵"
	}
	return keyText(key)
}

func joinHints(hints ...string) string {
	out := make([]string, 0, len(hints))
	for _, h := range hints {
		if h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, hintSeparator)
}

func keyHint(key, label string) string {
	if key == "" {
		return ""
	}
	return label + " " + key
}

func (s styles) capFor(text, label string, style lipgloss.Style) string {
	if text == "" {
		return ""
	}
	return style.Render(label+" ") + s.keyCap.Render(text)
}

func joinCaps(caps ...string) string {
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		if c != "" {
			out = append(out, c)
		}
	}
	return strings.Join(out, capGap)
}

func flowCaps(caps []string, width int) []string {
	var lines []string
	for _, c := range caps {
		if c == "" {
			continue
		}
		last := len(lines) - 1
		if last >= 0 && lipgloss.Width(lines[last])+len(capGap)+lipgloss.Width(c) <= width {
			lines[last] += capGap + c
			continue
		}
		lines = append(lines, c)
	}
	return lines
}

func (m *Model) resolveKey(key string) (keyContext, keyAction) {
	if m.hasFocusView() || m.traceOpen() {
		if m.traceOpen() {
			if action := m.keys.action(ctxTrace, key); action != "" {
				return ctxTrace, action
			}
		} else if action := m.keys.action(ctxDetail, key); action != "" && m.detailHandles(action) {
			return ctxDetail, action
		}
		switch action := m.keys.action(ctxMain, key); action {
		case actHelp, actQuit, actRefresh, actSettings, actAddHost, actAddProject, actMessages, actInbox, actPalette, actPrevTab, actNextTab:
			return ctxMain, action
		}
		return "", ""
	}
	if m.inboxFocused() {
		if action := m.keys.action(ctxInbox, key); action != "" {
			return ctxInbox, action
		}
	}
	return ctxMain, m.keys.action(ctxMain, key)
}

func (m *Model) liveKey(action keyAction) string {
	if m.hasDialog() || action == "" {
		return ""
	}
	for _, ctx := range []keyContext{ctxTrace, ctxDetail, ctxInbox, ctxMain} {
		for _, key := range m.keys.keysFor(ctx, action) {
			if gotCtx, got := m.resolveKey(key); gotCtx == ctx && got == action {
				return key
			}
		}
	}
	return ""
}

func (m *Model) livePair(first, second keyAction) string {
	return pairText(m.liveKey(first), m.liveKey(second))
}

func pairText(first, second string) string {
	switch {
	case first == "":
		return keyText(second)
	case second == "":
		return keyText(first)
	default:
		return keyText(first) + "/" + keyText(second)
	}
}

func (m *Model) hintFor(id commandID, t commandTarget) string {
	c := commandByID(id)
	if c.refusal(t) != "" {
		return ""
	}
	_, short := c.text(t)
	if c.pair != "" && c.run == nil {
		return keyHint(m.livePair(c.action, c.pair), short)
	}
	return keyHint(keyText(m.liveKey(c.action)), short)
}

func (m *Model) capForCommand(id commandID, t commandTarget, style lipgloss.Style) string {
	c := commandByID(id)
	if c.refusal(t) != "" {
		return ""
	}
	_, short := c.text(t)
	return m.styles.capFor(capText(m.liveKey(c.action)), short, style)
}

func (m *Model) app() commandTarget {
	proj, _ := m.selectedProject()
	return commandTarget{m: m, project: proj}
}

func (m *Model) forRun(run model.Run) commandTarget {
	return commandTarget{m: m, run: run}
}

func (m *Model) forIssue(issue model.Issue) commandTarget {
	proj, _ := m.selectedProject()
	return commandTarget{m: m, issue: issue, project: proj}
}

func (m *Model) enterCommand(run model.Run) commandID {
	act, pending := run.PendingAction()
	_, board := boardAction(run)
	switch {
	case m.traceOpen():
		return cmdRunDetails
	case m.runDetail != nil && board, m.inboxFocused() && board:
		return cmdRunBoard
	case m.runDetail != nil && pending && act.Kind != model.ActionJump:
		return cmdRunAnswer
	case m.runDetail != nil, m.inboxFocused() && pending && act.Kind != model.ActionApproveDesign:
		return cmdRunJump
	case m.inboxFocused():
		return cmdRunDetails
	case m.hasInboxCard(run.ID):
		return cmdRunAnswer
	case canFocusRun(run):
		return cmdRunJump
	default:
		return cmdRunDetails
	}
}

func (m *Model) runHints(run model.Run) []string {
	t := m.forRun(run)
	enter := m.enterCommand(run)
	hints := []string{m.enterHint(enter, t)}
	for _, id := range []commandID{cmdRunJump, cmdRunSend, cmdRunSuspend, cmdRunResume, cmdRunClose, cmdRunDetails} {
		if id != enter {
			hints = append(hints, m.hintFor(id, t))
		}
	}
	return hints
}

func (m *Model) enterHint(id commandID, t commandTarget) string {
	c := commandByID(id)
	if key := m.liveKey(actOpen); key != "" && c.refusal(t) == "" {
		_, short := c.text(t)
		return keyHint(keyText(key), short)
	}
	return m.hintFor(id, t)
}

func (m *Model) issueHints() []string {
	if m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return nil
	}
	t := m.forIssue(m.issues[m.issueCursor])
	hints := make([]string, 0, 4)
	switch {
	case m.selectedIssueCount() == 0:
		hints = append(hints, m.enterHint(cmdIssueDispatch, t))
	case !m.selectionCapsShown():
		hints = append(hints, keyHint(keyText(m.liveKey(actDispatch)), m.dispatchTogether()), keyHint(keyText(m.liveKey(actBack)), "clear"))
	}
	return append(hints, m.hintFor(cmdIssueSelect, t), m.hintFor(cmdIssueRead, t), m.hintFor(cmdIssueClose, t))
}

func (m *Model) sidebarHints() []string {
	enter := keyText(m.liveKey(actOpen))
	switch {
	case m.projectCursor == 0:
		return []string{keyHint(enter, "add project")}
	case m.projectCursor == 1:
		return []string{keyHint(enter, "overview")}
	case m.projectCursor == m.sidebarAddHostIdx():
		return []string{keyHint(enter, "add host")}
	default:
		if proj, ok := m.sidebarProjectAt(m.projectCursor); ok {
			t := commandTarget{m: m, project: proj}
			return []string{m.hintFor(cmdProjectOpen, t), m.hintFor(cmdProjectInfo, t)}
		}
		return nil
	}
}

func (m *Model) detailHints() []string {
	overflow := false
	var hints []string
	switch {
	case m.runDetail != nil:
		overflow = m.runDetail.overflow
	case m.issueDetail != nil:
		overflow = m.issueDetail.overflow
		hints = append(hints, m.hintFor(cmdIssueDispatch, m.forIssue(m.issueDetail.issue)))
	case m.projectInfo != nil:
		overflow = m.projectInfo.overflow
	}
	if overflow {
		hints = append(hints, m.hintFor(cmdScroll, m.app()))
	}
	return hints
}

func (m *Model) inboxHints() []string {
	var hints []string
	if len(m.inboxRuns()) > 1 {
		hints = append(hints, m.hintFor(cmdCards, m.app()))
	}
	width, rows := m.inboxArea()
	if m.layoutInbox(width, rows).maxScroll > 0 {
		hints = append(hints, m.hintFor(cmdScroll, m.app()))
		lay := m.computeLayout()
		if run, ok := m.inboxRun(); ok && (lay.stacked || lay.height < shortBelowHeight) {
			hints = append(hints, m.hintFor(cmdRunApprove, m.forRun(run)), m.hintFor(cmdRunDeny, m.forRun(run)))
		}
	}
	return hints
}

func (m *Model) selectionHints() []string {
	switch {
	case m.traceOpen():
		return m.traceHints()
	case m.hasFocusView():
		return m.detailHints()
	case m.activePane == paneProjects:
		return m.sidebarHints()
	case m.inboxFocused():
		return m.inboxHints()
	case m.isIssuesTab():
		return m.issueHints()
	}
	if run, ok := m.selectedRun(); ok {
		return m.runHints(run)
	}
	return nil
}

type footerLine struct {
	selection []string
	settings  string
	fixed     []string
}

func (m *Model) footerLine() footerLine {
	if m.wizard != nil {
		return footerLine{selection: strings.Split(m.wizardHint(), hintSeparator)}
	}
	var selection []string
	for _, hint := range m.selectionHints() {
		if hint != "" {
			selection = append(selection, hint)
		}
	}
	return footerLine{
		selection: selection,
		settings:  m.hintFor(cmdSettings, m.app()),
		fixed:     []string{m.hintFor(cmdHelp, m.app()), m.hintFor(cmdPalette, m.app())},
	}
}

func (f footerLine) fit(width, gap int) (left, right string) {
	for {
		left, right = joinHints(f.selection...), joinHints(append([]string{f.settings}, f.fixed...)...)
		need := lipgloss.Width(left) + lipgloss.Width(right)
		if left != "" && right != "" {
			need += gap
		}
		switch {
		case need <= width:
			return left, right
		case f.settings != "":
			f.settings = ""
		case len(f.selection) > 1:
			f.selection = f.selection[:len(f.selection)-1]
		case len(f.fixed) > 1:
			f.fixed = f.fixed[:len(f.fixed)-1]
		case len(f.selection) == 1 && len(f.fixed) > 0:
			f.selection = nil
		default:
			return truncateText(left, width), truncateText(right, width)
		}
	}
}

func (f footerLine) joined(width int) string {
	left, right := f.fit(width, lipgloss.Width(hintSeparator))
	return joinHints(left, right)
}

func (f footerLine) spread(width int) string {
	left, right := f.fit(width, footerGap)
	pad := maxInt(0, width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", pad) + right
}
