package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *registerHostModal) updateInputMsg(msg tea.Msg) tea.Cmd {
	if m.busy {
		return nil
	}
	m.errText = ""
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
	if paste, ok := msg.(tea.PasteMsg); ok {
		paste.Content = strings.ReplaceAll(paste.Content, "\r\n", "\n")
		msg = paste
	}
	if m.palette != nil {
		return m, m.updatePalette(msg)
	}
	if m.messagesOverlay != nil {
		return m.updateMessagesOverlay(msg)
	}
	if m.pruneModal != nil {
		return m.updatePruneModal(msg)
	}
	if m.closeConfirm != nil {
		run := m.closeConfirm.run
		outcome, closed := m.closeConfirm.update(msg)
		if closed {
			m.closeConfirm = nil
		}
		switch outcome {
		case closeConfirmDiscard:
			return m, m.closeRun(run, true)
		case closeConfirmSaveBranch:
			return m, m.closeRunSaveProgress(run)
		case closeConfirmSuspend:
			return m, m.suspendRun(run)
		}
		return m, nil
	}
	if m.releaseConfirm != nil {
		return m, m.updateReleaseConfirm(msg)
	}
	if m.sendMessage != nil {
		return m, m.updateSendMessage(msg)
	}
	if m.issueEditor != nil {
		return m.updateIssueEditorMsg(msg)
	}
	if m.onboardingModal != nil {
		_, _, cmd := m.onboardingModal.update(msg)
		return m, cmd
	}
	if m.wizard != nil {
		if m.wizard.submitting {
			if keyMsg, ok := msg.(tea.KeyPressMsg); ok && keyMsg.String() == "esc" {
				m.dispatchReq.cancelNow()
				m.wizard.submitting = false
				m.wizard.submitErr = "Dispatch canceled"
				return m, nil
			}
			return m, nil
		}
		if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
			if m.wizard.canRetryIssueDetails() &&
				m.keys.action(ctxMain, keyMsg.String()) == actRefresh {
				if retryCmd := m.retryWizardIssueDetailsCmd(); retryCmd != nil {
					return m, retryCmd
				}
			}
		}
		done, cancelled, req, cmd := m.wizard.update(msg)
		if cancelled {
			m.wizard.saveDraftToStore()
			m.wizard = nil
			return m, nil
		}
		if done {
			if req.SplitReviewBlock == nil && m.cfg != nil {
				v := m.cfg.Hooks.SplitReviewBlock
				req.SplitReviewBlock = &v
			}
			return m, tea.Batch(cmd, m.startRunCmd(req))
		}
		return m, cmd
	}
	if m.addProjModal != nil {
		closed, added, cmd := m.addProjModal.update(msg)
		if closed {
			m.addProjModal = nil
			if added == nil && m.onboardingAddProject {
				m.onboardingAddProject = false
				ob := m.newOnboarding()
				ob.step = onboardStepProject
				ob.statusMsg = "Add a project, or skip this step"
				m.onboardingModal = ob
				return m, nil
			}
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
		var extraCmds []tea.Cmd
		if cmd != nil {
			extraCmds = append(extraCmds, cmd)
		}
		if proj := m.settingsModal.takeUpdatedProject(); proj != nil {
			if rcmd := m.applyProjectSourcesUpdate(*proj); rcmd != nil {
				extraCmds = append(extraCmds, rcmd)
			}
		} else if changed || closed {
			if changed && m.settingsModal.tab == settingsTabWorkflow && m.settingsModal.statusMsg != "" {
				m.setToast(m.settingsModal.statusMsg, false)
			}
			if rcmd := m.reloadAfterSettings(changed); rcmd != nil {
				extraCmds = append(extraCmds, rcmd)
			}
		}
		openAddHost := m.settingsModal.takeOpenAddHost()
		if closed {
			m.settingsModal = nil
		}
		if launchOnboarding {
			m.onboardingModal = m.newOnboarding()
		}
		if openAddHost {
			if hcmd := m.openAddHost(); hcmd != nil {
				extraCmds = append(extraCmds, hcmd)
			}
		}
		if len(extraCmds) == 0 {
			return m, nil
		}
		return m, tea.Batch(extraCmds...)
	}
	if m.addHostModal != nil {
		closed, res, cmd := m.addHostModal.update(msg)
		if closed {
			m.addHostModal = nil
			if res == nil && m.onboardingAddHost {
				m.onboardingAddHost = false
				ob := m.newOnboarding()
				ob.step = onboardStepServers
				ob.statusMsg = "Add a remote server or continue to projects"
				m.onboardingModal = ob
				return m, nil
			}
		}
		if res != nil {
			m.hosts = appendHostConfigIfMissing(m.hosts, res.Host)
			return m, tea.Batch(cmd, m.fetchSnapshotCmd())
		}
		return m, cmd
	}
	return m, nil
}

func (m *Model) openAddHost() tea.Cmd {
	m.addHostModal = newRegisterHostModal(m.hostsMgr)
	existing := make([]string, 0, len(m.hosts)+len(m.cfg.Hosts))
	for _, h := range m.hosts {
		existing = append(existing, h.Alias)
	}
	for _, h := range m.cfg.Hosts {
		existing = append(existing, h.Alias)
	}
	return m.addHostModal.discoverCmd(existing)
}

func (m *Model) modalAllowsHelp() bool {
	switch {
	case m.messagesOverlay != nil, m.pruneModal != nil, m.closeConfirm != nil, m.releaseConfirm != nil:
		return true
	case m.onboardingModal != nil:
		return !m.onboardingModal.inTextInput()
	case m.settingsModal != nil:
		if m.settingsModal.adding || m.settingsModal.connectors.editing() || m.settingsModal.inWorkflowSubView() {
			return false
		}
		return m.settingsModal.project == nil || !m.settingsModal.project.inSubView()
	case m.addProjModal != nil:
		return !m.addProjModal.manualMode
	case m.addHostModal != nil:
		return m.addHostModal.step == hostStepPick
	case m.wizard != nil:
		return !m.wizard.editingCustomModel && m.wizard.currentStep() != stepIssue && m.wizard.currentStep() != stepContext
	case m.issueEditor != nil:
		return m.issueEditor.currentTarget().kind == editorFocusSource
	default:
		return false
	}
}

func (m *Model) renderActiveModal(lay layoutMetrics) (string, bool) {
	st := m.styles
	if m.toastText != "" {
		st.overlayToast = m.toastText
		st.overlayToastErr = m.toastErr
	}
	if m.showHelp {
		return renderOverlayCenter(lay.width, lay.height, renderHelpOverlay(st, m.keys, m.keysPath(), lay.width, lay.height, &m.helpScroll)), true
	}
	if m.messagesOverlay != nil {
		return renderOverlayCenter(lay.width, lay.height, m.renderMessagesOverlay(lay.width, lay.height)), true
	}
	if m.pruneModal != nil {
		return renderOverlayCenter(lay.width, lay.height, m.pruneModal.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	if m.closeConfirm != nil {
		return renderOverlayCenter(lay.width, lay.height, m.closeConfirm.view(st, lay.width, lay.height)), true
	}
	if m.releaseConfirm != nil {
		return renderOverlayCenter(lay.width, lay.height, m.releaseConfirm.view(st, lay.width, lay.height)), true
	}
	if m.sendMessage != nil {
		return renderOverlayCenter(lay.width, lay.height, m.sendMessage.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	if m.issueEditor != nil {
		return renderOverlayCenter(lay.width, lay.height, m.issueEditor.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	if m.onboardingModal != nil {
		return renderOverlayCenter(lay.width, lay.height, m.onboardingModal.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	if m.addProjModal != nil {
		return renderOverlayCenter(lay.width, lay.height, m.addProjModal.view(st, lay.width, lay.height)), true
	}
	if m.settingsModal != nil {
		return renderOverlayCenter(lay.width, lay.height, m.settingsModal.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	if m.addHostModal != nil {
		return renderOverlayCenter(lay.width, lay.height, m.addHostModal.view(st, lay.width, lay.height, m.spinner.View())), true
	}
	return "", false
}
