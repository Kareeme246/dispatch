package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

type projectSandboxChoice struct {
	provider model.SandboxProvider
	label    string
}

var projectSandboxChoices = []projectSandboxChoice{
	{provider: "", label: "inherit (use global sandbox setting)"},
	{provider: model.SandboxDocker, label: "docker (Docker Sandboxes)"},
	{provider: model.SandboxOpenShell, label: "openshell (OpenShell)"},
	{provider: model.SandboxTart, label: "tart (Tart ephemeral macOS VM)"},
}

func (p *projectSettingsState) sandboxRowIndex() int {
	return len(p.providers)
}

func (p *projectSettingsState) totalRows() int {
	return len(p.providers) + 1
}

func (p *projectSettingsState) onSandboxRow() bool {
	return p != nil && p.providerCursor == p.sandboxRowIndex()
}

func (p *projectSettingsState) syncSandboxChoiceCursor() {
	p.sandboxCursor = 0
	for i, c := range projectSandboxChoices {
		if c.provider == p.project.SandboxProvider {
			p.sandboxCursor = i
			break
		}
	}
}

func (m *harnessSettingsModal) projectSandboxSummary() (string, bool) {
	if m.project == nil {
		return "inherit", false
	}
	if m.project.project.SandboxProvider != "" {
		return string(m.project.project.SandboxProvider) + " (project override)", true
	}
	global := model.SandboxNone
	if m.cfg != nil && m.cfg.Sandbox.Provider != "" {
		global = m.cfg.Sandbox.Provider
	}
	return fmt.Sprintf("inherit (global: %s)", global), global != model.SandboxNone
}

func (m *harnessSettingsModal) updateProjectSandboxPicker(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	p := m.project
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, false, false, nil
	}
	m.errText = ""
	if handleListNavKey(keyMsg.String(), &p.sandboxCursor, len(projectSandboxChoices)) {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "esc":
		p.pickingSandbox = false
		return false, false, false, nil
	case "enter":
		choice := projectSandboxChoices[p.sandboxCursor]
		p.project.SandboxProvider = choice.provider
		p.pickingSandbox = false
		cp := p.project
		p.updatedProject = &cp
		if choice.provider == "" {
			m.statusMsg = fmt.Sprintf("%s sandbox set to inherit global default", p.project.Name)
		} else {
			m.statusMsg = fmt.Sprintf("%s sandbox override set to %s", p.project.Name, choice.provider)
		}
		return false, true, false, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) viewProjectSandboxPicker(st styles, boxWidth, innerWidth, maxHeight int, spinnerFrame string) string {
	p := m.project
	body := []string{
		st.overlaySection.Render(truncateText(" "+p.project.Name+" · sandbox provider", innerWidth)),
		st.overlaySubtitle.Render(truncateText(" override the sandbox for this project (cannot weaken a global sandbox to none)", innerWidth)),
		"",
	}
	for i, c := range projectSandboxChoices {
		state := checkDisabledState
		if c.provider == p.project.SandboxProvider {
			state = checkEnabledState
		}
		body = append(body, renderOverlayCheckRow(
			st,
			innerWidth,
			state,
			truncateText(c.label, maxInt(10, innerWidth-8)),
			0,
			"",
			"",
			i == p.sandboxCursor,
		))
	}
	statusLines := m.settingsStatusLines(st, innerWidth, spinnerFrame)
	return m.renderSettingsOverlay(st, boxWidth, maxHeight, body, statusLines, "j/k select  enter apply", " ↵ apply ", " esc back ")
}
