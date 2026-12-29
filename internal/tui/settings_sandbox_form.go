package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *harnessSettingsModal) inWorkflowSubView() bool {
	return m != nil && m.workflow != nil && (m.workflow.sandboxFormOpen || m.workflow.serversOpen)
}

func (m *harnessSettingsModal) openSandboxForm() tea.Cmd {
	if m.workflow == nil {
		return nil
	}
	if m.workflow.sandboxForm == nil {
		m.workflow.sandboxForm = newSandboxForm(m.workflow.cfg, m.workflow.sandbox.check, "settings")
	} else {
		m.workflow.sandboxForm.cfg = m.workflow.cfg
		m.workflow.sandboxForm.check = m.workflow.sandbox.check
		m.workflow.sandboxForm.loadFromConfig()
	}
	m.workflow.sandboxForm.field = sandboxFieldProvider
	m.workflow.sandboxFormOpen = true
	m.statusMsg = ""
	m.errText = ""
	return m.workflow.sandboxForm.focusField()
}

func (m *harnessSettingsModal) openServersSubView() {
	if m.workflow == nil {
		return
	}
	m.workflow.serversOpen = true
	m.workflow.serverCursor = 0
	m.statusMsg = ""
	m.errText = ""
}

func (m *harnessSettingsModal) configuredRemoteHosts() []config.HostConfig {
	if m.cfg == nil {
		return nil
	}
	out := make([]config.HostConfig, 0, len(m.cfg.Hosts))
	for _, h := range m.cfg.Hosts {
		if strings.TrimSpace(h.Alias) == "" || strings.EqualFold(h.Alias, "local") {
			continue
		}
		out = append(out, h)
	}
	return out
}

func (m *harnessSettingsModal) handleSandboxFormChecked(msg sandboxFormCheckedMsg) (bool, tea.Cmd) {
	if msg.source != "settings" || m.workflow == nil || m.workflow.sandboxForm == nil {
		return false, nil
	}
	if msg.seq != 0 && !m.req.finish(msg.seq) {
		return false, nil
	}
	m.busy = false
	m.busyText = ""
	f := m.workflow.sandboxForm
	if msg.problem != nil {
		f.problem = msg.problem.Error()
		f.readyNote = ""
		f.pendingSave = nil
		m.errText = fmt.Sprintf("%s is not ready, so the setting was not changed", msg.provider)
		return false, nil
	}
	f.problem = ""
	f.readyNote = fmt.Sprintf("%s is ready", msg.provider)
	if msg.save && f.pendingSave != nil {
		next := *f.pendingSave
		f.pendingSave = nil
		note, err := f.saveConfig(next)
		if err != nil {
			m.errText = err.Error()
			return false, nil
		}
		m.workflow.sandbox.tried = ""
		m.workflow.sandbox.problem = ""
		m.workflow.sandboxFormOpen = false
		f.blurAll()
		m.statusMsg = note
		return true, nil
	}
	m.statusMsg = fmt.Sprintf("%s is ready", msg.provider)
	return false, nil
}

func (m *harnessSettingsModal) updateWorkflowSubView(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	w := m.workflow
	if w.sandboxFormOpen {
		return m.updateSettingsSandboxForm(msg)
	}
	if w.serversOpen {
		return m.updateSettingsServersSubView(msg)
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) updateSettingsSandboxForm(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	f := m.workflow.sandboxForm
	if f == nil {
		m.workflow.sandboxFormOpen = false
		return false, false, false, nil
	}
	if m.busy {
		if keyMsg, ok := msg.(tea.KeyMsg); ok && keyMsg.String() == "esc" {
			m.req.cancelNow()
			m.busy = false
			m.busyText = ""
			m.statusMsg = "Canceled"
			m.errText = ""
		}
		return false, false, false, nil
	}
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, false, false, f.updateNonKey(msg)
	}
	m.errText = ""
	switch keyMsg.String() {
	case "esc":
		f.blurAll()
		m.workflow.sandboxFormOpen = false
		return false, false, false, nil
	case "ctrl+r":
		return m.startSettingsSandboxFormCheck(false)
	case "ctrl+y":
		return m.copySettingsSandboxSetupCmd()
	case "ctrl+s":
		return m.submitSettingsSandboxForm()
	}
	if !f.inTextInput() {
		switch keyMsg.String() {
		case "c":
			return m.startSettingsSandboxFormCheck(false)
		case "y":
			return m.copySettingsSandboxSetupCmd()
		}
	}
	if keyMsg.String() == "enter" {
		if f.field < sandboxFieldCount-1 {
			f.field++
			return false, false, false, f.focusField()
		}
		return m.submitSettingsSandboxForm()
	}
	if handled, cmd := f.updateFieldKey(keyMsg); handled {
		return false, false, false, cmd
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) startSettingsSandboxFormCheck(save bool) (bool, bool, bool, tea.Cmd) {
	cmd, note, err := m.workflow.sandboxForm.checkCmd(&m.req, save)
	if err != nil {
		m.errText = err.Error()
		return false, false, false, nil
	}
	if cmd == nil {
		m.statusMsg = note
		return false, false, false, nil
	}
	m.busy = true
	m.busyText = note
	m.statusMsg = ""
	m.errText = ""
	return false, false, false, cmd
}

func (m *harnessSettingsModal) copySettingsSandboxSetupCmd() (bool, bool, bool, tea.Cmd) {
	cmdStr := m.workflow.sandboxForm.setupCommand()
	if cmdStr == "" {
		m.statusMsg = "Select docker, openshell, or tart first to copy its setup command"
		return false, false, false, nil
	}
	m.statusMsg = "Copied: " + cmdStr
	return false, false, false, m.copyCommand(cmdStr)
}

func (m *harnessSettingsModal) submitSettingsSandboxForm() (bool, bool, bool, tea.Cmd) {
	f := m.workflow.sandboxForm
	next, err := f.buildConfig()
	if err != nil {
		m.errText = err.Error()
		return false, false, false, nil
	}
	if next.Provider == model.SandboxNone {
		note, err := f.saveConfig(next)
		if err != nil {
			m.errText = err.Error()
			return false, false, false, nil
		}
		m.workflow.sandbox.tried = ""
		m.workflow.sandbox.problem = ""
		m.workflow.sandboxFormOpen = false
		f.blurAll()
		m.statusMsg = note
		return false, true, false, nil
	}
	f.pendingSave = &next
	return m.startSettingsSandboxFormCheck(true)
}

func (m *harnessSettingsModal) updateSettingsServersSubView(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, false, false, nil
	}
	remotes := m.configuredRemoteHosts()
	rows := len(remotes) + 1
	if m.workflow.serverCursor >= rows {
		m.workflow.serverCursor = maxInt(0, rows-1)
	}
	m.errText = ""
	if handleListNavKey(keyMsg.String(), &m.workflow.serverCursor, rows) {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "esc":
		m.workflow.serversOpen = false
		return false, false, false, nil
	case "y":
		if m.workflow.serverCursor >= 0 && m.workflow.serverCursor < len(remotes) {
			cmdStr := "dispatch server setup " + remotes[m.workflow.serverCursor].Alias
			m.statusMsg = "Copied: " + cmdStr
			return false, false, false, m.copyCommand(cmdStr)
		}
		m.statusMsg = "Select a configured server to copy its setup command"
		return false, false, false, nil
	case "enter":
		if m.workflow.serverCursor == len(remotes) {
			m.workflow.serversOpen = false
			m.workflow.openAddHost = true
			return true, false, false, nil
		}
		if m.workflow.serverCursor >= 0 && m.workflow.serverCursor < len(remotes) {
			cmdStr := "dispatch server setup " + remotes[m.workflow.serverCursor].Alias
			m.statusMsg = "Copied: " + cmdStr
			return false, false, false, m.copyCommand(cmdStr)
		}
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) viewWorkflowSubView(st styles, boxWidth, innerWidth, maxHeight int, spinnerFrame string) string {
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	if m.workflow.sandboxFormOpen {
		body := m.workflow.sandboxForm.renderLines(st, innerWidth, "edit sandbox provider, memory, cpus, Tart macOS VM limits, and allowed hosts")
		statusLines = append(statusLines, m.workflow.sandboxForm.statusLines(st, innerWidth)...)
		hint := "tab field  ctrl+s save  ctrl+r check  ctrl+y copy setup"
		primary := " ctrl+s save "
		cancel := " esc back "
		if m.busy {
			primary = ""
			cancel = " esc cancel "
			hint = "working...  esc cancel"
		}
		return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, hint, primary, cancel)
	}

	remotes := m.configuredRemoteHosts()
	body := []string{
		st.overlaySection.Render(" remote rex servers"),
		st.overlaySubtitle.Render(truncateText(" manage remote Mac and Linux dispatch servers connected via Rex forwarding", innerWidth)),
		"",
	}
	if len(remotes) == 0 {
		body = append(body, st.overlayMuted.Render("   no remote servers configured yet"))
	} else {
		for i, h := range remotes {
			meta := truncateText(remoteHostSummary(h)+" · enter/y copy server setup", maxInt(10, innerWidth-24))
			body = append(body, renderOverlayCheckRow(
				st,
				innerWidth,
				checkEnabledState,
				truncateText(h.Alias, 14),
				14,
				meta,
				st.overlayMuted.Render(meta),
				i == m.workflow.serverCursor,
			))
		}
	}
	body = append(body,
		"",
		renderOverlayChoiceRow(st, innerWidth, "+ add remote rex server (guided picker or manual address)", m.workflow.serverCursor == len(remotes)),
		"",
		st.overlayMuted.Render(truncateText(" tip: run `dispatch server setup <alias>` to install/start the remote daemon over Rex", innerWidth)),
	)
	primary := " ↵ add server "
	if m.workflow.serverCursor >= 0 && m.workflow.serverCursor < len(remotes) {
		primary = " ↵ copy setup "
	}
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, "j/k select  enter action  y copy setup", primary, " esc back ")
}

func (m *harnessSettingsModal) takeOpenAddHost() bool {
	if m == nil || m.workflow == nil || !m.workflow.openAddHost {
		return false
	}
	m.workflow.openAddHost = false
	return true
}

func (m *harnessSettingsModal) renderSandboxFormRow(st styles, innerWidth int, selected bool) string {
	cfg := config.SandboxConfig{}
	isServer := false
	if m.workflow != nil && m.workflow.cfg != nil {
		cfg = m.workflow.cfg.Sandbox
		isServer = m.workflow.cfg.IsServer()
	}
	summary := fmt.Sprintf("· %s, %d cpu, tart max %d vm", cfg.MemoryLimit(), cfg.CPULimit(), cfg.TartMaxVMs(isServer))
	if len(cfg.AllowHosts) > 0 {
		summary += fmt.Sprintf(", %d allow host(s)", len(cfg.AllowHosts))
	}
	label := "sandbox form  "
	desc := truncateText(summary, maxInt(8, innerWidth-len(label)-10))
	return renderOverlayCheckRow(st, innerWidth, checkNone, label, len(label), desc, st.overlayMuted.Render(desc), selected)
}

func (m *harnessSettingsModal) renderServersRow(st styles, innerWidth int, selected bool) string {
	remotes := m.configuredRemoteHosts()
	state := checkDisabledState
	desc := "· none configured · add a remote Rex server"
	if len(remotes) == 1 {
		state = checkEnabledState
		desc = "· 1 server (" + remotes[0].Alias + ")"
	} else if len(remotes) > 1 {
		state = checkEnabledState
		desc = fmt.Sprintf("· %d servers configured", len(remotes))
	}
	label := "remote servers"
	desc = truncateText(desc, maxInt(8, innerWidth-len(label)-10))
	return renderOverlayCheckRow(st, innerWidth, state, label, len(label), desc, st.overlayMuted.Render(desc), selected)
}

func renderReplayOnboardingRow(st styles, innerWidth int, selected bool) string {
	label := "replay onboarding"
	desc := truncateText("· re-run the guided setup walkthrough", maxInt(8, innerWidth-len(label)-10))
	return renderOverlayCheckRow(st, innerWidth, checkNone, label, len(label), desc, st.overlayMuted.Render(desc), selected)
}
