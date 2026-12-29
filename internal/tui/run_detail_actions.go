package tui

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

type runActor interface {
	ResumeRun(ctx context.Context, id string) (model.Run, error)
	StartReview(ctx context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error)
	RunAction(ctx context.Context, params ipc.RunActionParams) (ipc.RunActionResult, error)
	ForwardRun(ctx context.Context, params ipc.ForwardRunParams) (ipc.ForwardRunResult, error)
}

const errorBelowHint = "error below ↓"

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	selected, hadRun := m.selectedRun()
	_, isKey := msg.(tea.KeyPressMsg)
	next, cmd := m.handleMsg(msg)
	switch msg.(type) {
	case snapshotLoadedMsg, subEventMsg, runActionMsg, runCloseMsg:
		if hadRun {
			m.reselectRun(selected.ID)
		}
	}
	m.syncInbox(isKey)
	return next, cmd
}

func (m *Model) reselectRun(runID string) {
	for i, r := range m.visibleRuns() {
		if r.ID == runID {
			m.agentCursor = i
		}
	}
	m.clampAgentCursor()
}

func (m *Model) detailHandles(action keyAction) bool {
	switch action {
	case actCopyError, actOpen, actMessages:
		return m.runDetail != nil
	default:
		return true
	}
}

func (m *Model) primaryDetailAction(run model.Run) tea.Cmd {
	act, ok := run.PendingAction()
	if !ok {
		if m.runDetail.canFocus() {
			return m.jumpToRun(run)
		}
		return nil
	}
	switch act.Kind {
	case model.ActionOpenBoard, model.ActionOpenReview:
		return m.runActionCmd(run, act)
	case model.ActionJump:
		return m.jumpToRun(run)
	default:
		cmd := m.jumpToInbox()
		m.selectInboxRun(run.ID)
		m.syncInbox(true)
		return cmd
	}
}

func (m *runDetailView) renderActionsSection(st styles, km keyMap, width int) []string {
	act, ok := m.run.PendingAction()
	if !ok {
		return nil
	}
	enter, jump := km.keysFor(ctxDetail, actOpen), km.keysFor(ctxDetail, actJumpToBlock)
	label := act.Label
	switch act.Kind {
	case model.ActionApprove, model.ActionDeny:
		label = "read and answer the permission prompt"
	case model.ActionApproveDesign:
		label = "open in needs-you"
	case model.ActionJump:
		label = "jump to the agent"
	}
	line := strings.Repeat(" ", detailIndentWidth)
	if len(enter) > 0 {
		line += st.detailAccentVal.Render(displayKey(enter[0])) + " " + st.detailValue.Render(label)
	}
	if act.Kind != model.ActionJump && len(jump) > 0 && canFocusRun(m.run) {
		line += "   " + st.detailAccentVal.Render(displayKey(jump[0])) + " " + st.detailValue.Render("jump")
	}
	out := []string{st.sectionLabel.Render("◆ ACTIONS"), line}
	if act.Note != "" {
		for _, l := range wrapText(act.Note, maxInt(10, width-detailIndentWidth)) {
			out = append(out, strings.Repeat(" ", detailIndentWidth)+st.detailMutedVal.Render(l))
		}
	}
	return out
}

func (m *runDetailView) renderStatusLines(st styles, width int, hasErr bool) []string {
	arrow := st.statusStyle(m.run.Status).Render("↳") + " "
	budget := maxInt(10, width-2)
	if !hasErr {
		msg := strings.TrimSpace(m.run.StatusMsg)
		if msg == "" {
			return nil
		}
		var out []string
		for i, line := range wrapText(msg, budget) {
			lead := "  "
			if i == 0 {
				lead = arrow
			}
			out = append(out, lead+st.detailMutedVal.Render(line))
		}
		return out
	}
	summary := runMessage(m.run)
	if m.extraErr != "" {
		summary = "focus failed: " + m.extraErr
	} else if msg := strings.TrimSpace(m.run.StatusMsg); m.run.Status == model.RunFailed && msg != "" {
		summary = msg
	}
	suffix := " · " + errorBelowHint
	summary = truncateText(summary, maxInt(4, budget-lipgloss.Width(suffix)))
	return []string{arrow + st.detailMutedVal.Render(summary) + st.errorLine.Render(suffix)}
}

func (m *runDetailView) errorText() string {
	if !m.hasErrorSection() {
		return ""
	}
	var parts []string
	add := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			parts = append(parts, text)
		}
	}
	if m.extraErr != "" {
		add("Focus failed: " + m.extraErr)
	}
	add(m.run.ErrorMsg)
	if hasNonZeroExitCode(m.run) {
		add(fmt.Sprintf("Exit code: %d", *m.run.ExitCode))
	}
	if msg := strings.TrimSpace(m.run.StatusMsg); msg != "" && msg != strings.TrimSpace(m.run.ErrorMsg) {
		add("Status: " + msg)
	}
	if tail := strings.TrimSpace(m.run.LastOutputTail); tail != "" {
		add("Last terminal output:\n" + tail)
	}
	return strings.Join(parts, "\n")
}

func (m *runDetailView) renderErrorWithCopy(st styles, km keyMap, width int) []string {
	lines := renderRunDiagnosticSection(m, st, width, time.Now())
	if hint := km.hint(ctxDetail, actCopyError, "copy error"); hint != "" && m.errorText() != "" {
		lines = append(lines, st.syncTag.Render(strings.Repeat(" ", detailIndentWidth)+hint))
	}
	return lines
}

func (m *Model) copyRunError() tea.Cmd {
	text := m.runDetail.errorText()
	if text == "" {
		m.setToast("This run has no error to copy", false)
		return nil
	}
	return m.copyText(text)
}

func (m *Model) openURLCmd(url string) tea.Cmd {
	runner := m.runner
	return func() tea.Msg {
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		_, _, err := runner.Run(context.Background(), "", opener, url)
		return externalURLOpenedMsg{url: url, err: err}
	}
}

func (m *Model) proxySelectedRun() tea.Cmd {
	run, ok := m.selectedRun()
	if !ok {
		m.setToast("No agent run selected", true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	host := strings.TrimSpace(run.AssignedHost)
	ctx, seq := m.beginRunRequest(run.ID, "proxying...", requestTimeoutQuick)
	return func() tea.Msg {
		res, err := api.ForwardRun(ctx, ipc.ForwardRunParams{ID: run.ID})
		return runProxiedMsg{runID: run.ID, host: host, output: res.URL, err: err, seq: seq}
	}
}
