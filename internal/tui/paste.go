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

func (m *Model) updateModalMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.wizard != nil {
		done, cancelled, req, cmd := m.wizard.update(msg)
		if cancelled {
			m.wizard = nil
			return m, nil
		}
		if done {
			m.wizard = nil
			return m, tea.Batch(cmd, m.startRunCmd(req))
		}
		return m, cmd
	}
	if m.addProjModal != nil {
		closed, added, cmd := m.addProjModal.update(msg)
		if closed {
			m.addProjModal = nil
		}
		if added != nil {
			m.snapshotCurrentIssuesSelection()
			m.loadProjectsFromStore()
			m.selectProjectByName(added.Name)
			return m, tea.Batch(cmd, m.refreshIssuesForCurrentProjectCmd())
		}
		return m, cmd
	}
	if m.settingsModal != nil {
		closed, changed, launchOnboarding, cmd := m.settingsModal.update(msg)
		if changed || closed {
			m.reloadAfterSettings(changed)
		}
		if closed {
			m.settingsModal = nil
		}
		if launchOnboarding {
			m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
		}
		return m, cmd
	}
	if m.sourcesModal != nil {
		return m.updateSourcesModal(msg)
	}
	if m.addHostModal != nil {
		closed, res, cmd := m.addHostModal.update(msg)
		if closed {
			m.addHostModal = nil
		}
		if res != nil {
			m.hosts = appendHostConfigIfMissing(m.hosts, res.Host)
			return m, tea.Batch(cmd, m.fetchSnapshotCmd())
		}
		return m, cmd
	}
	return m, nil
}
