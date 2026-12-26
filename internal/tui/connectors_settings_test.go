package tui

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestSettingsConnectorsTabLinearAPIKeyAndOAuthBoilerplate(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	t.Setenv(config.LinearOAuthClientIDEnv, "")
	m, _, _, _ := newTestHarnessModel(t)

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settingsModal open after ,")
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabAbout {
		t.Fatalf("expected settingsTabAbout after q wrap from project, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabWorkflow {
		t.Fatalf("expected settingsTabWorkflow after second q from project, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabConnectors {
		t.Fatalf("expected settingsTabConnectors after third q from project, got %v", m.settingsModal.tab)
	}
	view := viewText(m)
	if !strings.Contains(view, "connectors") || !strings.Contains(view, "Linear") {
		t.Fatalf("expected connectors tab with Linear row:\n%s", view)
	}

	linearIdx := -1
	for i, item := range m.settingsModal.connectors.items {
		if item.name == model.SourceLinear {
			linearIdx = i
			break
		}
	}
	if linearIdx < 0 {
		t.Fatalf("expected linear in connectors list: %+v", m.settingsModal.connectors.items)
	}
	m.settingsModal.connectors.cursor = linearIdx

	sendKey(m, "o")
	if !strings.Contains(m.settingsModal.errText, "OAuth client ID not set") {
		t.Fatalf("expected unconfigured OAuth guidance, got err=%q", m.settingsModal.errText)
	}

	sendKey(m, "c")
	if m.settingsModal.connectors.editMode != connectorEditLinearOAuthClientID {
		t.Fatalf("expected OAuth client ID edit mode, got %v", m.settingsModal.connectors.editMode)
	}
	m.settingsModal.connectors.input.SetValue("linear-cid-99")
	sendKey(m, "enter")
	if m.cfg.Linear.OAuthClientID != "linear-cid-99" {
		t.Fatalf("expected saved oauth_client_id, got %q", m.cfg.Linear.OAuthClientID)
	}

	sendKey(m, "o")
	gotURL := m.settingsModal.connectors.lastAuthorizeURL
	if !strings.Contains(gotURL, "https://linear.app/oauth/authorize?") ||
		!strings.Contains(gotURL, "client_id=linear-cid-99") ||
		!strings.Contains(gotURL, "code_challenge_method=S256") {
		t.Fatalf("expected PKCE authorize URL, got %q (err=%q)", gotURL, m.settingsModal.errText)
	}

	sendKey(m, "a")
	if m.settingsModal.connectors.editMode != connectorEditLinearAPIKey {
		t.Fatalf("expected API key edit mode, got %v", m.settingsModal.connectors.editMode)
	}
	m.settingsModal.connectors.input.SetValue("lin_api_secret_123")
	sendKey(m, "enter")
	if m.cfg.Linear.APIKey != "lin_api_secret_123" {
		t.Fatalf("expected saved linear.api_key, got %q", m.cfg.Linear.APIKey)
	}
	if prov := m.providerFor(model.SourceLinear); prov == nil || !prov.Available() {
		t.Fatalf("expected Linear provider to become available after saving API key")
	}

	if err := issues.SaveLinearOAuthToken(m.cfg.LinearOAuthTokenPath(), &issues.LinearOAuthToken{AccessToken: "lin_oauth_tmp"}); err != nil {
		t.Fatalf("SaveLinearOAuthToken: %v", err)
	}
	sendKey(m, "x")
	if m.cfg.Linear.APIKey == "" || !strings.Contains(m.settingsModal.statusMsg, "Press x again") {
		t.Fatalf("expected first x to ask for confirmation before clearing, status=%q", m.settingsModal.statusMsg)
	}
	sendKey(m, "x")
	if m.cfg.Linear.APIKey != "" {
		t.Fatalf("expected linear.api_key cleared, got %q", m.cfg.Linear.APIKey)
	}
	if _, err := os.Stat(m.cfg.LinearOAuthTokenPath()); !os.IsNotExist(err) {
		t.Fatalf("expected linear-oauth.json deleted, err=%v", err)
	}
}

func TestSettingsConnectorsTabAcceptsBracketedPaste(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	m, _, _, _ := newTestHarnessModel(t)

	sendKey(m, ",")
	sendKey(m, "q")
	sendKey(m, "q")
	sendKey(m, "q")
	for i, item := range m.settingsModal.connectors.items {
		if item.name == model.SourceLinear {
			m.settingsModal.connectors.cursor = i
			break
		}
	}
	sendKey(m, "a")
	m.Update(tea.PasteMsg{Content: "lin_api_pasted_secret_42\n"})
	sendKey(m, "enter")

	if m.cfg.Linear.APIKey != "lin_api_pasted_secret_42" {
		t.Fatalf("expected pasted Linear API key to be saved, got %q", m.cfg.Linear.APIKey)
	}
	if prov := m.providerFor(model.SourceLinear); prov == nil || !prov.Available() {
		t.Fatal("expected Linear provider to be available after pasting API key")
	}
}
