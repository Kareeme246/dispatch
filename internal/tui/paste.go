package tui

import tea "charm.land/bubbletea/v2"

func (m *registerHostModal) updateInputMsg(msg tea.Msg) tea.Cmd {
	if m.busy {
		return nil
	}
	var tiCmd tea.Cmd
	switch m.step {
	case hostStepAlias:
		m.aliasInput, tiCmd = m.aliasInput.Update(msg)
	case hostStepEndpoint:
		m.endpointInput, tiCmd = m.endpointInput.Update(msg)
	case hostStepProjectsRoot:
		m.rootInput, tiCmd = m.rootInput.Update(msg)
	}
	return tiCmd
}
