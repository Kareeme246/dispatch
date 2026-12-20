package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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

func newSettingsModalWithConnectors(reg *harness.Registry, toolMgr *tools.Manager, cfg *config.Config, runner execx.Runner, issueReg *issues.Registry) *harnessSettingsModal {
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
	return m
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
	var next settingsTab
	switch key {
	case "e", "]", "tab":
		next = (m.tab + 1) % 3
	case "q", "[", "shift+tab":
		next = (m.tab + 2) % 3
	case "1":
		next = settingsTabHarnesses
	case "2":
		next = settingsTabTools
	case "3":
		next = settingsTabConnectors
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

func (m *harnessSettingsModal) renderSettingsTabBar(st styles) string {
	tabs := []struct {
		tab   settingsTab
		label string
	}{
		{settingsTabHarnesses, "[1 Harnesses]"},
		{settingsTabTools, "[2 Tools & Updates]"},
		{settingsTabConnectors, "[3 Connectors]"},
	}
	parts := make([]string, 0, len(tabs))
	for _, t := range tabs {
		if m.tab == t.tab {
			parts = append(parts, st.tabActive.Render(t.label))
		} else {
			parts = append(parts, st.tabInactive.Render(t.label))
		}
	}
	return strings.Join(parts, " ")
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
	case "a":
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

func (m *harnessSettingsModal) viewConnectorsForm(st styles, boxWidth, innerWidth int) string {
	c := m.connectors
	c.input.SetWidth(maxInt(20, innerWidth-4))
	var title, subtitle, label string
	switch c.editMode {
	case connectorEditLinearAPIKey:
		title = "Set Linear Personal API Key"
		subtitle = "Linear -> Settings -> Account -> Security & Access -> Personal API keys (Read scope)"
		label = "API Key (saved to ~/.dispatch/config.yaml at mode 0600):"
	case connectorEditLinearOAuthClientID:
		title = "Set Linear OAuth Client ID"
		redirect := config.DefaultLinearOAuthRedirect
		if c.cfg != nil {
			redirect = c.cfg.LinearOAuthRedirectURI()
		}
		subtitle = fmt.Sprintf("Create a Public (PKCE) OAuth app with callback URL %s", redirect)
		label = "Client ID (saved to linear.oauth_client_id):"
	}
	lines := []string{
		st.modalTitle.Render(title),
		st.modalSubtitle.Render(truncateText(subtitle, innerWidth)),
		"",
		st.stepCurrent.Render("▸ " + label),
		c.input.View(),
	}
	if m.errText != "" {
		lines = append(lines, "", st.modalErr.Render(truncateText(m.errText, innerWidth)))
	}
	lines = append(lines, "", st.modalHint.Render("Enter save · Esc back"))
	return st.modalBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func (m *harnessSettingsModal) renderConnectorsTab(st styles, innerWidth int) ([]string, string) {
	c := m.connectors
	lines := []string{
		st.modalSubtitle.Render("Issue source connectors & authentication:"),
		st.rowMuted.Render(strings.Repeat("─", innerWidth)),
	}
	if c == nil || len(c.items) == 0 {
		lines = append(lines, st.rowMuted.Render("No issue source connectors registered."))
		return lines, "q/e/Tab switch tab · Esc close"
	}
	for i, item := range c.items {
		icon := st.checkEnabled.Render("✓")
		if !item.available {
			icon = st.checkDisabled.Render("○")
		}
		if i == c.cursor {
			rowPlain := fmt.Sprintf("%s (%s) - %s", item.displayName, item.kind, item.note)
			lines = append(lines, icon+" "+st.rowSelected.Width(maxInt(1, innerWidth-2)).Render("▸ "+truncateText(rowPlain, maxInt(10, innerWidth-4))))
		} else {
			budget := maxInt(8, innerWidth-len(item.displayName)-len(item.kind)-10)
			lines = append(lines, icon+" "+st.rowNormal.Render("  "+item.displayName)+" "+st.badgeAuto.Render("("+item.kind+")")+" "+st.rowMuted.Render(truncateText("- "+item.note, budget)))
		}
	}

	hint := "j/k move · q/e/Tab switch tab · Esc close"
	if sel, ok := c.selected(); ok && sel.name == model.SourceLinear {
		oauth := issues.NewLinearOAuthClient(c.cfg)
		clientStatus := "not configured"
		if oauth.Configured() {
			clientStatus = fmt.Sprintf("configured (%s)", oauth.ClientIDOrigin)
		}
		lines = append(lines,
			"",
			st.rowMuted.Render(strings.Repeat("─", innerWidth)),
			st.stepCurrent.Render("Linear Auth"),
			st.rowMuted.Render(truncateText("OAuth Client ID: "+clientStatus+" · Callback: "+oauth.RedirectURI, innerWidth)),
		)
		hint = "a set API key · c set OAuth client ID · o OAuth login · x clear auth · q/e/Tab tab · Esc close"
	}
	return lines, hint
}

func (m *Model) reloadAfterSettings(changed bool) {
	if m.harnessReg != nil {
		m.harnesses = m.harnessReg.DetectLocal(context.Background())
	}
	if changed && m.cfg != nil {
		m.issueReg = issues.NewDefaultRegistry(m.runner, m.cfg)
		m.issueProviders = m.issueReg.All()
	}
}
