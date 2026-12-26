package tui

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestHerdrStyleSettingsNavigationAndActionButtons(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	t.Setenv(config.LinearOAuthClientIDEnv, "")
	m, _, runner, _ := newTestHarnessModel(t)
	useScriptInstall(m, runner, "v0.4.0")

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settingsModal open after ,")
	}
	sendKey(m, "e")

	harnessesView := viewText(m)
	for _, want := range []string{"settings", "project", "harnesses", "tools", "connectors", "workflow", "about", "↵ toggle", "esc close", "j/k select  q/e section"} {
		if !strings.Contains(harnessesView, want) {
			t.Fatalf("expected %q in harnesses settings view:\n%s", want, harnessesView)
		}
	}

	sendKey(m, "right")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected right arrow to switch to tools tab, got %v", m.settingsModal.tab)
	}
	toolsView := viewText(m)
	for _, want := range []string{"tools & updates", "↵ update", "esc close"} {
		if !strings.Contains(toolsView, want) {
			t.Fatalf("expected %q in tools settings view:\n%s", want, toolsView)
		}
	}

	sendKey(m, "l")
	if m.settingsModal.tab != settingsTabConnectors {
		t.Fatalf("expected l to switch to connectors tab, got %v", m.settingsModal.tab)
	}

	sendKey(m, "left")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected left arrow to switch back to tools tab, got %v", m.settingsModal.tab)
	}
	sendKey(m, "h")
	if m.settingsModal.tab != settingsTabHarnesses {
		t.Fatalf("expected h to switch back to harnesses tab, got %v", m.settingsModal.tab)
	}

	sendKey(m, "q")
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabAbout {
		t.Fatalf("expected q wrap from project to switch to about tab, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabWorkflow {
		t.Fatalf("expected q from about to switch to workflow tab, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabConnectors {
		t.Fatalf("expected q from workflow to switch to connectors tab, got %v", m.settingsModal.tab)
	}
	for i, item := range m.settingsModal.connectors.items {
		if item.name == model.SourceLinear {
			m.settingsModal.connectors.cursor = i
			break
		}
	}
	linearView := viewText(m)
	for _, want := range []string{"linear auth", "↵ api key", "esc close"} {
		if !strings.Contains(linearView, want) {
			t.Fatalf("expected %q in connectors view with Linear selected:\n%s", want, linearView)
		}
	}

	sendKey(m, "enter")
	if m.settingsModal.connectors.editMode != connectorEditLinearAPIKey {
		t.Fatalf("expected enter on Linear to open API key form, got %v", m.settingsModal.connectors.editMode)
	}
	formView := viewText(m)
	for _, want := range []string{"linear personal api key", "↵ save", "esc back"} {
		if !strings.Contains(formView, want) {
			t.Fatalf("expected %q in API key sub-form view:\n%s", want, formView)
		}
	}
}
