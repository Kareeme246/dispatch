package tui

import (
	"context"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const hostPollTimeout = 30 * time.Second

func (m *Model) newServerActions() *serverActions {
	return &serverActions{
		cfg:      m.cfg,
		launcher: execLauncher{executable: os.Executable, grace: serverStopGrace},
		hosts:    func() []model.HostMetrics { return m.hosts },
		offline:  m.daemonOffline,
		local: func() string {
			if m.installedUpdate != "" {
				return m.installedUpdate
			}
			return m.version
		},
	}
}

func (m *Model) showsServers() bool {
	if m.onboardingModal != nil {
		return m.onboardingModal.step == onboardStepServers
	}
	return m.settingsModal != nil && m.settingsModal.workflow != nil && m.settingsModal.workflow.serversOpen
}

func (m *Model) handleServerEvent(msg serverEventMsg) tea.Cmd {
	finished, cmd := m.servers.handleEvent(msg)
	if !finished {
		return cmd
	}
	m.hostsMgr.SetHosts(m.cfg.Hosts)
	if !m.showsServers() {
		texts := make([]string, 0, len(m.servers.outcome))
		failed := false
		for _, line := range m.servers.outcome {
			texts = append(texts, line.text)
			failed = failed || line.tone == serverToneErr
		}
		m.setToast(strings.Join(texts, "; "), failed)
	}
	return m.fetchSnapshotCmd()
}

func (m *Model) pollHostsCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api, fetch := m.daemon, m.fetchSnapshotCmd()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), hostPollTimeout)
		defer cancel()
		_ = api.Tick(ctx)
		return fetch()
	}
}
