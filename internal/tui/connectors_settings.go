package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type connectorEditMode int

const (
	connectorEditNone connectorEditMode = iota
	connectorEditLinearAPIKey
	connectorEditLinearOAuthClientID
)

type connectorSettingsItem struct {
	name        string
	displayName string
	kind        string
	available   bool
	note        string
}

type connectorSettingsState struct {
	cfg              *config.Config
	runner           execx.Runner
	items            []connectorSettingsItem
	cursor           int
	editMode         connectorEditMode
	input            textinput.Model
	lastAuthorizeURL string
	changed          bool
}

func newSettingsModalWithConnectors(reg *harness.Registry, toolMgr *tools.Manager, cfg *config.Config, runner execx.Runner, issueReg *issues.Registry, target *model.Project, providers []issues.Provider) *harnessSettingsModal {
	m := newHarnessSettingsModal(reg, toolMgr)
	in := textinput.New()
	in.CharLimit = 256
	in.SetWidth(48)
	m.connectors = &connectorSettingsState{
		cfg:    cfg,
		runner: runner,
		input:  in,
	}
	m.connectors.reload(issueReg)
	if target != nil {
		if len(providers) == 0 && issueReg != nil {
			providers = issueReg.All()
		}
		m.project = newProjectSettingsState(*target, providers)
		m.tab = settingsTabProject
	}
	return m
}

func (m *harnessSettingsModal) initCmd() tea.Cmd {
	if m.project != nil {
		return m.project.initCmd()
	}
	return nil
}

func (m *harnessSettingsModal) visibleTabs() []settingsTab {
	if m.project != nil {
		return []settingsTab{settingsTabProject, settingsTabHarnesses, settingsTabTools, settingsTabConnectors}
	}
	return []settingsTab{settingsTabHarnesses, settingsTabTools, settingsTabConnectors}
}

func (c *connectorSettingsState) editing() bool {
	return c != nil && c.editMode != connectorEditNone
}

func (c *connectorSettingsState) reload(issueReg *issues.Registry) {
	if c == nil {
		return
	}
	if issueReg == nil && c.cfg != nil {
		issueReg = issues.NewDefaultRegistry(c.runner, c.cfg)
	}
	if issueReg == nil {
		c.items = nil
		c.cursor = 0
		return
	}
	all := issueReg.All()
	items := make([]connectorSettingsItem, 0, len(all))
	for _, p := range all {
		kind := "builtin"
		if !issues.IsBuiltin(p.Name()) {
			kind = "external"
		}
		items = append(items, connectorSettingsItem{
			name:        p.Name(),
			displayName: p.DisplayName(),
			kind:        kind,
			available:   p.Available(),
			note:        p.StatusNote(),
		})
	}
	c.items = items
	if c.cursor >= len(c.items) {
		c.cursor = maxInt(0, len(c.items)-1)
	}
}

func (c *connectorSettingsState) selected() (connectorSettingsItem, bool) {
	if c == nil || c.cursor < 0 || c.cursor >= len(c.items) {
		return connectorSettingsItem{}, false
	}
	return c.items[c.cursor], true
}

func (m *harnessSettingsModal) switchSettingsTab(key string) bool {
	tabs := m.visibleTabs()
	cur := 0
	for i, t := range tabs {
		if t == m.tab {
			cur = i
			break
		}
	}
	var next settingsTab
	switch key {
	case "tab", "right", "l", "]":
		next = tabs[(cur+1)%len(tabs)]
	case "shift+tab", "left", "h", "[":
		next = tabs[(cur+len(tabs)-1)%len(tabs)]
	case "1", "2", "3", "4":
		idx := int(key[0] - '1')
		if idx >= len(tabs) {
			return false
		}
		next = tabs[idx]
	default:
		return false
	}
	if next != m.tab {
		m.tab = next
		switch m.tab {
		case settingsTabHarnesses:
			m.reload("")
		case settingsTabTools:
			m.reloadTools()
		case settingsTabConnectors:
			m.connectors.reload(nil)
		}
	}
	m.statusMsg = ""
	m.errText = ""
	return true
}

func (m *harnessSettingsModal) updateConnectorsForm(msg tea.Msg) (bool, bool, bool, tea.Cmd) {
	c := m.connectors
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		var tiCmd tea.Cmd
		c.input, tiCmd = c.input.Update(msg)
		return false, false, false, tiCmd
	}
	m.errText = ""
	switch keyMsg.String() {
	case "esc":
		c.editMode = connectorEditNone
		c.input.Blur()
		return false, false, false, nil
	case "enter":
		val := strings.TrimSpace(c.input.Value())
		if val == "" {
			m.errText = "Value cannot be empty (press Esc to cancel)"
			return false, false, false, nil
		}
		if c.cfg == nil {
			m.errText = "No dispatch config loaded"
			return false, false, false, nil
		}
		switch c.editMode {
		case connectorEditLinearAPIKey:
			c.cfg.Linear.APIKey = val
			if err := c.cfg.Save(); err != nil {
				m.errText = fmt.Sprintf("Failed to save config: %v", err)
				return false, false, false, nil
			}
			m.statusMsg = "Saved Linear API key to ~/.dispatch/config.yaml"
		case connectorEditLinearOAuthClientID:
			c.cfg.Linear.OAuthClientID = val
			if err := c.cfg.Save(); err != nil {
				m.errText = fmt.Sprintf("Failed to save config: %v", err)
				return false, false, false, nil
			}
			m.statusMsg = "Saved Linear OAuth client ID to ~/.dispatch/config.yaml"
		}
		c.changed = true
		c.editMode = connectorEditNone
		c.input.Blur()
		c.reload(nil)
		return false, true, false, nil
	}
	var tiCmd tea.Cmd
	c.input, tiCmd = c.input.Update(keyMsg)
	return false, false, false, tiCmd
}

func (m *harnessSettingsModal) updateConnectorsTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd) {
	c := m.connectors
	if c == nil {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "j", "down":
		if c.cursor < len(c.items)-1 {
			c.cursor++
		}
		return false, false, false, nil
	case "k", "up":
		if c.cursor > 0 {
			c.cursor--
		}
		return false, false, false, nil
	case "g":
		c.cursor = 0
		return false, false, false, nil
	case "G":
		c.cursor = maxInt(0, len(c.items)-1)
		return false, false, false, nil
	}

	sel, ok := c.selected()
	if !ok || sel.name != model.SourceLinear {
		return false, false, false, nil
	}

	switch keyMsg.String() {
	case "a", "enter":
		c.editMode = connectorEditLinearAPIKey
		c.input.EchoMode = textinput.EchoPassword
		c.input.EchoCharacter = '•'
		c.input.Placeholder = "lin_api_..."
		c.input.SetValue("")
		c.input.Focus()
		m.statusMsg = ""
		m.errText = ""
		return false, false, false, textinput.Blink
	case "c":
		c.editMode = connectorEditLinearOAuthClientID
		c.input.EchoMode = textinput.EchoNormal
		c.input.Placeholder = "Linear OAuth App Client ID"
		if c.cfg != nil {
			c.input.SetValue(c.cfg.Linear.OAuthClientID)
		} else {
			c.input.SetValue("")
		}
		c.input.Focus()
		m.statusMsg = ""
		m.errText = ""
		return false, false, false, textinput.Blink
	case "o":
		oauth := issues.NewLinearOAuthClient(c.cfg)
		if !oauth.Configured() {
			m.errText = fmt.Sprintf("OAuth client ID not set — press c to save one (callback: %s) or a for an API key", oauth.RedirectURI)
			return false, false, false, nil
		}
		pair, err := issues.NewPKCEPair()
		if err != nil {
			m.errText = fmt.Sprintf("OAuth PKCE setup failed: %v", err)
			return false, false, false, nil
		}
		state, err := issues.NewOAuthState()
		if err != nil {
			m.errText = fmt.Sprintf("OAuth state setup failed: %v", err)
			return false, false, false, nil
		}
		authURL, err := oauth.AuthorizeURL(state, pair.Challenge)
		if err != nil {
			m.errText = err.Error()
			return false, false, false, nil
		}
		c.lastAuthorizeURL = authURL
		m.statusMsg = "Linear OAuth PKCE flow boilerplate ready (browser callback listener not wired yet)"
		return false, false, false, nil
	case "x":
		if c.cfg == nil {
			return false, false, false, nil
		}
		cleared := false
		if err := issues.DeleteLinearOAuthToken(c.cfg.LinearOAuthTokenPath()); err != nil {
			m.errText = fmt.Sprintf("Failed to clear OAuth token: %v", err)
			return false, false, false, nil
		}
		if c.cfg.Linear.APIKey != "" {
			c.cfg.Linear.APIKey = ""
			if err := c.cfg.Save(); err != nil {
				m.errText = fmt.Sprintf("Failed to update config: %v", err)
				return false, false, false, nil
			}
			cleared = true
		}
		c.lastAuthorizeURL = ""
		c.changed = true
		c.reload(nil)
		if key, origin := c.cfg.LinearAPIKey(); key != "" && origin == config.LinearAPIKeyEnv {
			m.statusMsg = "Cleared stored Linear credentials (LINEAR_API_KEY env var is still set)"
		} else if cleared {
			m.statusMsg = "Cleared stored Linear credentials"
		} else {
			m.statusMsg = "Cleared stored Linear OAuth token"
		}
		return false, true, false, nil
	}
	return false, false, false, nil
}

func (m *Model) reloadAfterSettings(changed bool) tea.Cmd {
	if m.harnessReg != nil {
		m.harnesses = m.harnessReg.DetectLocal(context.Background())
	}
	if changed && m.cfg != nil {
		m.issueReg = issues.NewDefaultRegistry(m.runner, m.cfg)
		m.issueProviders = m.issueReg.All()
		if m.settingsModal != nil && m.settingsModal.project != nil {
			return m.settingsModal.project.refreshProviders(m.issueProviders)
		}
	}
	return nil
}
