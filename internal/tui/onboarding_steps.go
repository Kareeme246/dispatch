package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *onboardingModal) inTextInput() bool {
	if m == nil {
		return false
	}
	if m.step == onboardStepHarnesses && m.addingHarness {
		return m.harnessField == 0 || m.harnessField == 2
	}
	if m.step == onboardStepSandboxes && m.sandboxForm != nil {
		return m.sandboxForm.inTextInput()
	}
	return false
}

func (m *onboardingModal) focusHarnessFormField() tea.Cmd {
	m.harnessNameInput.Blur()
	m.harnessEnvInput.Blur()
	switch m.harnessField {
	case 0:
		m.harnessNameInput.Focus()
		return textinput.Blink
	case 2:
		m.harnessEnvInput.Focus()
		return textinput.Blink
	}
	return nil
}

func (m *onboardingModal) updateAddHarnessForm(msg tea.Msg) (onboardingOutcome, bool, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		if m.harnessField == 0 {
			var tiCmd tea.Cmd
			m.harnessNameInput, tiCmd = m.harnessNameInput.Update(msg)
			return onboardNone, false, tiCmd
		}
		if m.harnessField == 2 {
			var tiCmd tea.Cmd
			m.harnessEnvInput, tiCmd = m.harnessEnvInput.Update(msg)
			return onboardNone, false, tiCmd
		}
		return onboardNone, false, nil
	}
	m.errText = ""
	switch keyMsg.String() {
	case "esc":
		m.addingHarness = false
		m.harnessNameInput.Blur()
		m.harnessEnvInput.Blur()
		return onboardNone, false, nil
	case "tab", "down":
		m.harnessField = (m.harnessField + 1) % 3
		return onboardNone, false, m.focusHarnessFormField()
	case "shift+tab", "up":
		m.harnessField = (m.harnessField + 2) % 3
		return onboardNone, false, m.focusHarnessFormField()
	}

	switch m.harnessField {
	case 0:
		if keyMsg.String() == "enter" {
			if strings.TrimSpace(m.harnessNameInput.Value()) == "" {
				m.errText = "Profile name is required"
				return onboardNone, false, nil
			}
			m.harnessField = 1
			return onboardNone, false, m.focusHarnessFormField()
		}
		var tiCmd tea.Cmd
		m.harnessNameInput, tiCmd = m.harnessNameInput.Update(keyMsg)
		return onboardNone, false, tiCmd

	case 1:
		switch keyMsg.String() {
		case "left", "h":
			m.harnessAdapterIdx = (m.harnessAdapterIdx + len(baseAdapterChoices) - 1) % len(baseAdapterChoices)
			return onboardNone, false, nil
		case "right", "l":
			m.harnessAdapterIdx = (m.harnessAdapterIdx + 1) % len(baseAdapterChoices)
			return onboardNone, false, nil
		case "enter":
			m.harnessField = 2
			return onboardNone, false, m.focusHarnessFormField()
		}
		return onboardNone, false, nil

	case 2:
		if keyMsg.String() == "enter" {
			return m.submitOnboardingProfile()
		}
		var tiCmd tea.Cmd
		m.harnessEnvInput, tiCmd = m.harnessEnvInput.Update(keyMsg)
		return onboardNone, false, tiCmd
	}
	return onboardNone, false, nil
}

func (m *onboardingModal) submitOnboardingProfile() (onboardingOutcome, bool, tea.Cmd) {
	if m.harnessReg == nil {
		m.errText = "Harness registry unavailable"
		return onboardNone, false, nil
	}
	name := strings.TrimSpace(m.harnessNameInput.Value())
	if name == "" {
		m.errText = "Profile name is required"
		m.harnessField = 0
		return onboardNone, false, m.focusHarnessFormField()
	}
	envMap, err := parseEnvOverrides(m.harnessEnvInput.Value())
	if err != nil {
		m.errText = err.Error()
		return onboardNone, false, nil
	}
	for _, item := range m.harnesses {
		if strings.EqualFold(item.Name, name) {
			m.errText = fmt.Sprintf("Harness profile %q already exists - choose another name", name)
			m.harnessField = 0
			return onboardNone, false, m.focusHarnessFormField()
		}
	}
	adapter := baseAdapterChoices[m.harnessAdapterIdx]
	hc := config.HarnessConfig{Adapter: adapter, Env: envMap}
	if err := m.harnessReg.UpsertProfile(name, hc); err != nil {
		m.errText = err.Error()
		return onboardNone, false, nil
	}
	m.addingHarness = false
	m.harnessNameInput.Blur()
	m.harnessEnvInput.Blur()
	m.reloadHarnesses(name)
	m.statusMsg = fmt.Sprintf("Added profile %s (adapter: %s)", name, adapter)
	return onboardNone, true, nil
}

func (m *onboardingModal) copyCommand(text string) tea.Cmd {
	if m.copyText != nil {
		return m.copyText(text)
	}
	return copyToClipboardCmd(text)
}

func (m *onboardingModal) updateSandboxStep(msg tea.Msg) (onboardingOutcome, bool, tea.Cmd) {
	f := m.sandboxForm
	if f == nil {
		return onboardNone, false, nil
	}
	if checked, ok := msg.(sandboxFormCheckedMsg); ok {
		if checked.source != "onboarding" {
			return onboardNone, false, nil
		}
		if checked.seq != 0 && !m.req.finish(checked.seq) {
			return onboardNone, false, nil
		}
		m.busy = false
		m.busyText = ""
		if checked.problem != nil {
			f.problem = checked.problem.Error()
			f.readyNote = ""
			f.pendingSave = nil
			m.errText = fmt.Sprintf("%s is not ready; run %s first or keep none", checked.provider, f.setupCommand())
			return onboardNone, false, nil
		}
		f.problem = ""
		f.readyNote = fmt.Sprintf("%s is ready", checked.provider)
		if checked.save && f.pendingSave != nil {
			next := *f.pendingSave
			f.pendingSave = nil
			note, err := f.saveConfig(next)
			if err != nil {
				m.errText = err.Error()
				return onboardNone, false, nil
			}
			m.statusMsg = note
			return onboardNone, true, nil
		}
		m.statusMsg = fmt.Sprintf("%s is ready", checked.provider)
		return onboardNone, false, nil
	}

	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return onboardNone, false, f.updateNonKey(msg)
	}
	m.errText = ""

	switch keyMsg.String() {
	case "esc":
		m.markCompleted()
		return onboardFinished, false, nil
	case "ctrl+r":
		return m.startSandboxCheck(false)
	case "ctrl+y":
		return m.copySandboxSetupCmd()
	case "ctrl+s":
		return m.submitSandboxForm()
	case "ctrl+n":
		f.blurAll()
		m.step = onboardStepServers
		m.servers.reload()
		m.statusMsg = ""
		m.errText = ""
		return onboardNone, false, nil
	case "ctrl+p":
		f.blurAll()
		m.step = onboardStepHarnesses
		m.statusMsg = ""
		m.errText = ""
		m.reloadHarnesses("")
		return onboardNone, false, nil
	}

	if !f.inTextInput() {
		switch keyMsg.String() {
		case "c":
			return m.startSandboxCheck(false)
		case "y":
			return m.copySandboxSetupCmd()
		case "q":
			f.blurAll()
			m.step = onboardStepHarnesses
			m.statusMsg = ""
			m.errText = ""
			m.reloadHarnesses("")
			return onboardNone, false, nil
		case "e":
			f.blurAll()
			m.step = onboardStepServers
			m.servers.reload()
			m.statusMsg = ""
			m.errText = ""
			return onboardNone, false, nil
		}
	}

	if keyMsg.String() == "enter" {
		if f.field < sandboxFieldCount-1 {
			f.field++
			return onboardNone, false, f.focusField()
		}
		return m.submitSandboxForm()
	}

	if handled, cmd := f.updateFieldKey(keyMsg); handled {
		return onboardNone, false, cmd
	}
	return onboardNone, false, nil
}

func (m *onboardingModal) sandboxNavHint() string {
	if m.sandboxForm.inTextInput() {
		return "^P back · ^N next"
	}
	return "q back · e next"
}

func (m *onboardingModal) startSandboxCheck(save bool) (onboardingOutcome, bool, tea.Cmd) {
	cmd, note, err := m.sandboxForm.checkCmd(&m.req, save)
	if err != nil {
		m.errText = err.Error()
		return onboardNone, false, nil
	}
	if cmd == nil {
		m.statusMsg = note
		return onboardNone, false, nil
	}
	m.busy = true
	m.busyText = note
	m.statusMsg = ""
	m.errText = ""
	return onboardNone, false, cmd
}

func (m *onboardingModal) copySandboxSetupCmd() (onboardingOutcome, bool, tea.Cmd) {
	cmdStr := m.sandboxForm.setupCommand()
	if cmdStr == "" {
		m.statusMsg = "Select docker, openshell, or tart first to copy its setup command"
		return onboardNone, false, nil
	}
	m.statusMsg = "Copied: " + cmdStr
	return onboardNone, false, m.copyCommand(cmdStr)
}

func (m *onboardingModal) submitSandboxForm() (onboardingOutcome, bool, tea.Cmd) {
	next, err := m.sandboxForm.buildConfig()
	if err != nil {
		m.errText = err.Error()
		return onboardNone, false, nil
	}
	if next.Provider == model.SandboxNone {
		note, err := m.sandboxForm.saveConfig(next)
		if err != nil {
			m.errText = err.Error()
			return onboardNone, false, nil
		}
		m.statusMsg = note
		return onboardNone, true, nil
	}
	m.sandboxForm.pendingSave = &next
	return m.startSandboxCheck(true)
}

func (m *onboardingModal) updateServersStep(msg tea.Msg) (onboardingOutcome, bool, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return onboardNone, false, nil
	}
	m.errText = ""
	key := keyMsg.String()
	remotes := m.servers.remotes()
	rows := len(remotes) + 2
	m.serverCursor = maxInt(0, minInt(m.serverCursor, rows-1))
	if handled, cmd := m.servers.handleKey(key, m.serverCursor, m.copyText); handled {
		m.statusMsg = ""
		return onboardNone, false, cmd
	}
	if handleListNavKey(key, &m.serverCursor, rows) {
		return onboardNone, false, nil
	}
	switch key {
	case "esc":
		m.markCompleted()
		return onboardFinished, false, nil
	case "backspace", "h", "left", "q":
		m.step = onboardStepSandboxes
		m.statusMsg = ""
		m.errText = ""
		return onboardNone, false, m.sandboxForm.focusField()
	case "e", "right", "l":
		m.step = onboardStepProject
		m.statusMsg = ""
		m.errText = ""
		return onboardNone, false, nil
	case "enter":
		if m.serverCursor == len(remotes) {
			return onboardOpenAddHost, false, nil
		}
		if m.serverCursor == len(remotes)+1 {
			m.step = onboardStepProject
			m.statusMsg = ""
			m.errText = ""
		}
	}
	return onboardNone, false, nil
}

func (m *onboardingModal) renderAddHarnessBody(st styles, innerWidth int) ([]string, string, string) {
	adapterItems := make([]tabItem, 0, len(baseAdapterChoices))
	for i, a := range baseAdapterChoices {
		adapterItems = append(adapterItems, tabItem{label: a, active: i == m.harnessAdapterIdx})
	}
	nameLbl := st.overlaySubtitle.Render("   profile name")
	if m.harnessField == 0 {
		nameLbl = st.overlaySection.Render(" ▸ profile name")
	}
	adapterLbl := st.overlaySubtitle.Render("   base adapter")
	if m.harnessField == 1 {
		adapterLbl = st.overlaySection.Render(" ▸ base adapter")
	}
	envLbl := st.overlaySubtitle.Render("   env override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work)")
	if m.harnessField == 2 {
		envLbl = st.overlaySection.Render(" ▸ env override (optional, e.g. CLAUDE_CONFIG_DIR=~/.claude-work)")
	}
	body := []string{
		st.overlaySection.Render(" add harness profile"),
		st.overlaySubtitle.Render(truncateText(" create a named profile saved to ~/.dispatch/config.yaml", innerWidth)),
		"",
		nameLbl,
		renderOverlayFormField(st, &m.harnessNameInput, innerWidth, m.harnessField == 0),
		"",
		adapterLbl,
		st.overlayLine.Render("   ") + renderOverlayTabBar(st, adapterItems, maxInt(8, innerWidth-3)),
		"",
		envLbl,
		renderOverlayFormField(st, &m.harnessEnvInput, innerWidth, m.harnessField == 2),
	}
	hint := "tab next field"
	if m.harnessField == 1 {
		hint = "tab next field · h/l choose"
	}
	return body, hint, " ↵ save "
}

func (m *onboardingModal) serversPage(st styles, innerWidth, maxHeight int, spinnerFrame string) serverPage {
	return m.servers.page(st, serverPageInput{
		cursor:     m.serverCursor,
		innerWidth: innerWidth,
		maxHeight:  maxHeight,
		spinner:    spinnerFrame,
		choices:    []serverChoice{{addServerChoice, " ↵ add server "}, {"continue to projects", " ↵ next "}},
		nav:        []string{"q back", "e next"},
		back:       " esc finish ",
	})
}

func onboardingFocusLine(body []string) int {
	return slices.IndexFunc(body, func(line string) bool { return strings.Contains(line, "▸ ") })
}
