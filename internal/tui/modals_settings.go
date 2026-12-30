package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/tools"
)

var baseAdapterChoices = []string{"claude", "agy", "codex", "pi", "opencode"}

const settingsMaxRows = 12

type settingsTab int

const (
	settingsTabProject settingsTab = iota
	settingsTabHarnesses
	settingsTabTools
	settingsTabConnectors
)

type harnessSettingsModal struct {
	fullHeight                   bool
	cfg                          *config.Config
	reg                          *harness.Registry
	toolMgr                      *tools.Manager
	req                          requestTracker
	copyText                     func(string) tea.Cmd
	manualURL                    string
	manualTool                   string
	version                      string
	installInfo                  tools.InstallInfo
	updateNotice                 *tools.UpdateNotice
	updatingDispatch             *bool
	connectors                   *connectorSettingsState
	servers                      *serverActions
	project                      *projectSettingsState
	workflow                     *workflowSettingsState
	tab                          settingsTab
	items                        []harness.HarnessInfo
	cursor                       int
	offset                       int
	tools                        []tools.ToolStatus
	toolCursor                   int
	adding                       bool
	formField                    int
	nameInput                    textinput.Model
	adapterIdx                   int
	envInput                     textinput.Model
	busy                         bool
	busyText, errText, statusMsg string
}

func newHarnessSettingsModal(reg *harness.Registry, toolMgr *tools.Manager) *harnessSettingsModal {
	nameIn := newFormInput("e.g. claude-work", 64, 48)
	envIn := newFormInput("e.g. CLAUDE_CONFIG_DIR=~/.claude-work", 256, 48)

	m := &harnessSettingsModal{
		reg:       reg,
		toolMgr:   toolMgr,
		tab:       settingsTabHarnesses,
		nameInput: nameIn,
		envInput:  envIn,
	}
	m.reload("")
	m.reloadTools()
	return m
}

func (m *harnessSettingsModal) reload(focusName string) {
	if m.reg == nil {
		m.items = nil
		return
	}
	m.items = m.reg.DetectLocal(context.Background())
	if focusName != "" {
		for i, item := range m.items {
			if item.Name == focusName {
				m.cursor = i
				break
			}
		}
	}
	if m.cursor >= len(m.items) {
		m.cursor = maxInt(0, len(m.items)-1)
	}
	m.offset = clampScrollWindow(m.cursor, m.offset, len(m.items), settingsMaxRows)
}

func (m *harnessSettingsModal) reloadTools() {
	if m.toolMgr == nil {
		m.tools = nil
		m.toolCursor = 0
		return
	}
	m.tools = m.toolMgr.CheckAll()
	m.installInfo = m.toolMgr.DetectInstall(m.dispatchVersion())
	if len(m.servers.remotes()) > 0 {
		m.toolCursor = minInt(m.toolCursor, len(m.tools)+2)
	} else if m.toolCursor > len(m.tools)+1 {
		m.toolCursor = len(m.tools) + 1
	}
}

func (m *harnessSettingsModal) focusFormField() tea.Cmd {
	m.nameInput.Blur()
	m.envInput.Blur()
	switch m.formField {
	case 0:
		m.nameInput.Focus()
		return textinput.Blink
	case 2:
		m.envInput.Focus()
		return textinput.Blink
	}
	return nil
}

func (m *harnessSettingsModal) update(msg tea.Msg) (closed bool, changed bool, launchOnboarding bool, cmd tea.Cmd) {
	if doneMsg, ok := msg.(toolActionDoneMsg); ok {
		if doneMsg.seq != 0 && !m.req.finish(doneMsg.seq) {
			return false, false, false, nil
		}
		m.busy = false
		m.busyText = ""
		m.reloadTools()
		m.statusMsg, m.errText = formatToolActionResult(doneMsg)
		return false, false, false, nil
	}

	if checkedMsg, ok := msg.(sandboxFormCheckedMsg); ok {
		changed, cmd := m.handleSandboxFormChecked(checkedMsg)
		return false, changed, false, cmd
	}

	if handled, changed, cmd := m.handleProjectAsyncMsg(msg); handled {
		return false, changed, false, cmd
	}

	if m.connectors.editing() {
		return m.updateConnectorsForm(msg)
	}

	if m.project.inSubView() {
		return m.updateProjectSubView(msg)
	}

	if m.inWorkflowSubView() {
		return m.updateWorkflowSubView(msg)
	}

	if m.connectors != nil && m.connectors.confirmClear {
		if km, ok := msg.(tea.KeyPressMsg); ok && km.String() != "x" {
			m.connectors.confirmClear = false
			m.statusMsg = "Canceled clearing Linear credentials"
			return false, false, false, nil
		}
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		if m.adding {
			if m.formField == 0 {
				var tiCmd tea.Cmd
				m.nameInput, tiCmd = m.nameInput.Update(msg)
				return false, false, false, tiCmd
			}
			if m.formField == 2 {
				var tiCmd tea.Cmd
				m.envInput, tiCmd = m.envInput.Update(msg)
				return false, false, false, tiCmd
			}
		}
		return false, false, false, nil
	}

	if m.busy {
		if keyMsg.String() == "esc" {
			m.req.cancelNow()
			m.busy = false
			m.busyText = ""
			m.statusMsg = "Canceled"
			m.errText = ""
		}
		return false, false, false, nil
	}

	if m.adding {
		m.errText = ""
		switch keyMsg.String() {
		case "esc":
			m.adding = false
			m.nameInput.Blur()
			m.envInput.Blur()
			return false, false, false, nil
		case "tab", "down":
			m.formField = (m.formField + 1) % 3
			return false, false, false, m.focusFormField()
		case "shift+tab", "up":
			m.formField = (m.formField + 2) % 3
			return false, false, false, m.focusFormField()
		}

		switch m.formField {
		case 0:
			if keyMsg.String() == "enter" {
				if strings.TrimSpace(m.nameInput.Value()) == "" {
					m.errText = "Profile name is required"
					return false, false, false, nil
				}
				m.formField = 1
				return false, false, false, m.focusFormField()
			}
			var tiCmd tea.Cmd
			m.nameInput, tiCmd = m.nameInput.Update(keyMsg)
			return false, false, false, tiCmd

		case 1:
			switch keyMsg.String() {
			case "left", "h":
				m.adapterIdx = (m.adapterIdx + len(baseAdapterChoices) - 1) % len(baseAdapterChoices)
				return false, false, false, nil
			case "right", "l":
				m.adapterIdx = (m.adapterIdx + 1) % len(baseAdapterChoices)
				return false, false, false, nil
			case "enter":
				m.formField = 2
				return false, false, false, m.focusFormField()
			}
			return false, false, false, nil

		case 2:
			if keyMsg.String() == "enter" {
				c, ch, scmd := m.submitNewProfile()
				return c, ch, false, scmd
			}
			var tiCmd tea.Cmd
			m.envInput, tiCmd = m.envInput.Update(keyMsg)
			return false, false, false, tiCmd
		}
		return false, false, false, nil
	}

	m.errText = ""
	switch keyMsg.String() {
	case "esc", ",":
		return true, false, false, nil
	}
	if m.switchSettingsTab(keyMsg.String()) {
		return false, false, false, nil
	}

	if closed, changed, launch, cmd, handled := m.dispatchSettingsTab(keyMsg); handled {
		return closed, changed, launch, cmd
	}

	if m.tab == settingsTabTools {
		prevCursor := m.toolCursor
		hasMachines := len(m.servers.remotes()) > 0
		rowCount := len(m.tools) + 2
		if hasMachines {
			rowCount++
		}
		if handleListNavKey(keyMsg.String(), &m.toolCursor, rowCount) {
			if m.toolCursor != prevCursor {
				m.manualURL = ""
				m.manualTool = ""
			}
			return false, false, false, nil
		}
		if m.toolCursor == len(m.tools)+1 && keyMsg.String() == "enter" {
			return true, false, true, nil
		}
		if hasMachines && m.toolCursor == len(m.tools)+2 && keyMsg.String() == "enter" {
			m.openServersSubView()
			return false, false, false, nil
		}
		if cmd, handled := m.handleDispatchUpdateKey(keyMsg.String()); handled {
			return false, false, false, cmd
		}
		switch keyMsg.String() {
		case "enter":
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			if !t.Installed {
				if !t.CanInstall {
					if url := strings.TrimSpace(t.ManualURL); url != "" {
						m.manualURL = url
						m.manualTool = t.Name
						m.statusMsg = ""
						m.errText = ""
					} else {
						m.errText = fmt.Sprintf("%s needs a manual install but no manual URL is configured", t.Name)
					}
					return false, false, false, nil
				}
				ctx, seq := m.req.begin(requestTimeoutTool)
				m.busy = true
				m.busyText = fmt.Sprintf("Installing %s...", t.Name)
				m.statusMsg = ""
				return false, false, false, installToolCmd(ctx, "settings", seq, m.toolMgr, t.Name)
			}
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd(ctx, "settings", seq, m.toolMgr, t.Name)
		case "i":
			if m.toolCursor == 0 {
				m.statusMsg = "dispatch is already installed. Update it instead"
				return false, false, false, nil
			}
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			if t.Installed {
				m.statusMsg = fmt.Sprintf("%s is already installed", t.Name)
				return false, false, false, nil
			}
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Installing %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, installToolCmd(ctx, "settings", seq, m.toolMgr, t.Name)
		case "u":
			idx := m.toolCursor - 1
			if idx < 0 || idx >= len(m.tools) {
				return false, false, false, nil
			}
			t := m.tools[idx]
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = fmt.Sprintf("Updating %s...", t.Name)
			m.statusMsg = ""
			return false, false, false, updateToolCmd(ctx, "settings", seq, m.toolMgr, t.Name)
		case "I":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Installing missing tools..."
			m.statusMsg = ""
			return false, false, false, installMissingToolsCmd(ctx, "settings", seq, m.toolMgr)
		case "U":
			ctx, seq := m.req.begin(requestTimeoutTool)
			m.busy = true
			m.busyText = "Updating installed tools..."
			m.statusMsg = ""
			return false, false, false, updateInstalledToolsCmd(ctx, "settings", seq, m.toolMgr)
		case "y":
			if m.manualURL == "" {
				m.statusMsg = "Highlight a manual-only tool and open it to show its URL first"
				return false, false, false, nil
			}
			return false, false, false, m.copyCommand(m.manualURL)
		case "O":
			if m.manualURL == "" {
				m.statusMsg = "Highlight a manual-only tool and open it to show its URL first"
				return false, false, false, nil
			}
			return false, false, false, openExternalURLCmd(m.manualURL)
		case "o":
			return true, false, true, nil
		}
		return false, false, false, nil
	}

	if handleListNavKey(keyMsg.String(), &m.cursor, len(m.items)) {
		m.offset = clampScrollWindow(m.cursor, m.offset, len(m.items), settingsMaxRows)
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "enter":
		if m.reg == nil || m.cursor < 0 || m.cursor >= len(m.items) {
			return false, false, false, nil
		}
		item := m.items[m.cursor]
		nextEnabled := !item.Enabled
		if err := m.reg.SetEnabled(item.Name, nextEnabled); err != nil {
			m.errText = err.Error()
			return false, false, false, nil
		}
		m.reload(item.Name)
		state := "disabled"
		if nextEnabled {
			state = "enabled"
		}
		m.statusMsg = fmt.Sprintf("%s %s (saved)", item.Name, state)
		return false, true, false, nil
	case "n":
		m.adding = true
		m.formField = 0
		m.adapterIdx = 0
		m.nameInput.SetValue("")
		m.envInput.SetValue("")
		m.statusMsg = ""
		m.errText = ""
		return false, false, false, m.focusFormField()
	case "o":
		return true, false, true, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) submitNewProfile() (closed bool, changed bool, cmd tea.Cmd) {
	if m.reg == nil {
		m.errText = "Harness registry unavailable"
		return false, false, nil
	}
	name := strings.TrimSpace(m.nameInput.Value())
	if name == "" {
		m.errText = "Profile name is required"
		m.formField = 0
		return false, false, m.focusFormField()
	}
	envMap, err := parseEnvOverrides(m.envInput.Value())
	if err != nil {
		m.errText = err.Error()
		return false, false, nil
	}
	adapter := baseAdapterChoices[m.adapterIdx]
	hc := config.HarnessConfig{
		Adapter: adapter,
		Env:     envMap,
	}
	if _, exists := m.reg.Get(name); exists {
		m.errText = fmt.Sprintf("Harness profile %q already exists - choose another name", name)
		m.formField = 0
		return false, false, m.focusFormField()
	}
	for _, item := range m.items {
		if strings.EqualFold(item.Name, name) {
			m.errText = fmt.Sprintf("Harness profile %q already exists - choose another name", name)
			m.formField = 0
			return false, false, m.focusFormField()
		}
	}
	if err := m.reg.UpsertProfile(name, hc); err != nil {
		m.errText = err.Error()
		return false, false, nil
	}
	m.adding = false
	m.nameInput.Blur()
	m.envInput.Blur()
	m.reload(name)
	m.statusMsg = fmt.Sprintf("Added profile %s (adapter: %s)", name, adapter)
	return false, true, nil
}

func (m *harnessSettingsModal) copyCommand(text string) tea.Cmd {
	copyFn := m.copyText
	if copyFn == nil {
		copyFn = copyToClipboardCmd
	}
	return copyFn(text)
}
