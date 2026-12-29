package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const sandboxProblemLines = 3

type machineAPI interface {
	Prune(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error)
	CheckSandbox(ctx context.Context, params ipc.SandboxParams) (ipc.SandboxReport, error)
}

type sandboxChecker func(ctx context.Context, params ipc.SandboxParams) (ipc.SandboxReport, error)

type sandboxSettingsState struct {
	check   sandboxChecker
	hosts   func() []model.HostMetrics
	tried   model.SandboxProvider
	problem string
}

type sandboxCheckedMsg struct {
	provider model.SandboxProvider
	seq      int
	problem  error
}

func (m *Model) sandboxSettings() sandboxSettingsState {
	state := sandboxSettingsState{hosts: func() []model.HostMetrics { return m.hosts }}
	if m.daemon != nil {
		state.check = m.daemon.CheckSandbox
	}
	return state
}

func (m *harnessSettingsModal) nextSandbox() (bool, tea.Cmd) {
	from := m.workflow.cfg.Sandbox.Provider
	if m.workflow.sandbox.tried != "" {
		from = m.workflow.sandbox.tried
	}
	all := model.SandboxProviders
	next := all[(slices.Index(all, from)+1)%len(all)]
	if next == model.SandboxNone {
		return m.saveSandbox(next), nil
	}
	if m.workflow.sandbox.check == nil {
		m.errText = "The daemon is not running, so no sandbox can be checked"
		return false, nil
	}
	ctx, seq := m.req.begin(requestTimeoutTool)
	m.busy, m.busyText, m.statusMsg = true, fmt.Sprintf("Checking %s...", next), ""
	check := m.workflow.sandbox.check
	return false, func() tea.Msg {
		report, err := check(ctx, ipc.SandboxParams{Provider: next})
		if err == nil && !report.Ready {
			err = errors.New(report.Problem())
		}
		return sandboxCheckedMsg{provider: next, seq: seq, problem: err}
	}
}

func (m *harnessSettingsModal) saveSandbox(provider model.SandboxProvider) bool {
	m.workflow.sandbox.tried, m.workflow.sandbox.problem = "", ""
	if err := m.workflow.cfg.Update(func(c *config.Config) { c.Sandbox.Provider = provider }); err != nil {
		m.errText = fmt.Sprintf("Failed to save config: %v", err)
		return false
	}
	m.statusMsg = fmt.Sprintf("New runs start in %s sandboxes (saved)", provider)
	if provider == model.SandboxNone {
		m.statusMsg = "New runs start without a sandbox (saved)"
	}
	return true
}

func (m *harnessSettingsModal) sandboxChecked(msg sandboxCheckedMsg) bool {
	if !m.req.finish(msg.seq) {
		return false
	}
	m.busy, m.busyText = false, ""
	if msg.problem == nil {
		return m.saveSandbox(msg.provider)
	}
	m.workflow.sandbox.tried, m.workflow.sandbox.problem = msg.provider, msg.problem.Error()
	m.errText = fmt.Sprintf("%s is not ready, so the setting was not changed", msg.provider)
	return false
}

func (m *Model) handleSandboxChecked(msg sandboxCheckedMsg) (tea.Model, tea.Cmd) {
	if m.settingsModal == nil || m.settingsModal.workflow == nil {
		return m, nil
	}
	if !m.settingsModal.sandboxChecked(msg) {
		m.showToast("", false)
		return m, nil
	}
	m.setToast(m.settingsModal.statusMsg, false)
	return m, m.reloadAfterSettings(true)
}

func sandboxText(run model.Run) string {
	text := string(run.Sandbox.Provider)
	switch {
	case run.Sandbox.Name == "":
		return text
	case run.Sandbox.Running:
		return text + " · running"
	default:
		return text + " · stopped"
	}
}

func blockedText(run model.Run) string {
	hosts := ipc.BlockedHosts(run)
	const shown = 3
	if len(hosts) > shown {
		return fmt.Sprintf("%s and %d more", strings.Join(hosts[:shown], ", "), len(hosts)-shown)
	}
	return strings.Join(hosts, ", ")
}

func (m *harnessSettingsModal) renderSandboxSection(st styles, innerWidth int, selected bool) []string {
	if m.workflow == nil {
		return nil
	}
	provider := model.SandboxNone
	if m.workflow.cfg != nil {
		provider = m.workflow.cfg.Sandbox.Provider
	}
	state, desc := checkEnabledState, "· "+string(provider)
	if provider == model.SandboxNone {
		state, desc = checkDisabledState, "· none, agents run on the machine itself"
	}
	label := "sandbox       "
	desc = truncateText(desc, maxInt(8, innerWidth-len(label)-10))
	lines := []string{renderOverlayCheckRow(st, innerWidth, state, label, len(label), desc, st.overlayMuted.Render(desc), selected)}
	muted := func(text string) {
		lines = append(lines, st.overlayMuted.Render(truncateText("     "+text, innerWidth)))
	}
	if m.workflow.sandbox.problem != "" {
		wrapped := wrapText(m.workflow.sandbox.problem, maxInt(10, innerWidth-6))
		if len(wrapped) > sandboxProblemLines {
			wrapped = wrapped[:sandboxProblemLines]
			wrapped[sandboxProblemLines-1] = truncateText(wrapped[sandboxProblemLines-1]+"...", maxInt(10, innerWidth-6))
		}
		for _, line := range wrapped {
			lines = append(lines, st.overlayWarn.Render("     "+line))
		}
		return lines
	}
	if m.workflow.sandbox.hosts == nil {
		return lines
	}
	for _, host := range m.workflow.sandbox.hosts() {
		if text := strings.TrimSpace(host.SandboxLabel()); text != "" {
			muted(model.HostDisplayName(host.Alias, nil) + "  " + text)
		}
	}
	return lines
}
