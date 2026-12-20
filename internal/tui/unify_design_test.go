package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
)

func TestInlineThreePaneVerticalDispatchAndIssueContext(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 140
	m.height = 38
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0

	cmd := sendKey(m, "enter")
	if m.wizard == nil {
		t.Fatalf("expected Enter on Issues tab to enter Dispatch workflow directly")
	}
	if m.issueDetail != nil {
		t.Fatalf("expected Enter on Issues tab not to open standalone issueDetailView")
	}
	pumpCmd(m, cmd)

	raw := viewRaw(m)
	plain := viewText(m)

	for _, want := range []string{
		"projects",
		"alpha",
		"dispatch · gh#42",
		"▾  task",
		"Implement TUI dashboard",
		"↗ github.com/acme/alpha/issues/42",
		"2-column workspace TUI",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in inline 3-pane dispatch view:\n%s", want, plain)
		}
	}
	if !strings.Contains(raw, "\x1b]8;;https://github.com/acme/alpha/issues/42\x1b\\") {
		t.Fatalf("expected clickable OSC 8 hyperlink in dispatch issue context pane")
	}

	sendKey(m, "2")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected stepHarness after selecting Implement, got %v", m.wizard.currentStep())
	}
	sendKey(m, "esc")
	if m.wizard == nil || m.wizard.currentStep() != stepTask {
		t.Fatalf("expected Esc to pop 1 wizard step back to stepTask, got wizard=%v", m.wizard)
	}
	sendKey(m, "esc")
	if m.wizard != nil {
		t.Fatalf("expected Esc on step 0 to cancel Dispatch workflow")
	}
}

func TestShiftIExploresIssueWithClickableLinkAndSpaceIsNeverAnAction(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 130
	m.height = 36
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0

	cmd := sendKey(m, "I")
	pumpCmd(m, cmd)
	if m.issueDetail == nil {
		t.Fatalf("expected Shift+I to open 100%%-main issueDetailView")
	}
	raw := viewRaw(m)
	if !strings.Contains(raw, "\x1b]8;;https://github.com/acme/alpha/issues/42\x1b\\") {
		t.Fatalf("expected OSC 8 hyperlink in issueDetailView")
	}
	sendKey(m, "enter")
	if m.issueDetail == nil {
		t.Fatalf("expected Enter NOT to close issueDetailView")
	}
	sendKey(m, "esc")
	if m.issueDetail != nil {
		t.Fatalf("expected Esc to close issueDetailView")
	}

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatalf("expected Settings open on ,")
	}
	sendKey(m, "e")
	before := m.settingsModal.items[0].Enabled
	sendKey(m, " ")
	sendKey(m, "space")
	if m.settingsModal.items[0].Enabled != before {
		t.Fatalf("expected Space never to toggle harness in Settings")
	}
	sendKey(m, "esc")
}

func TestSettingsLeadingLeftCheckmarkAlignmentAndNoDoubleBorder(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	sendKey(m, ",")
	sendKey(m, "e")
	harnessesView := viewText(m)
	for _, line := range strings.Split(harnessesView, "\n") {
		if strings.Contains(line, "claude") && (strings.Contains(line, "✓") || strings.Contains(line, "○")) {
			markIdx := strings.IndexAny(line, "✓○")
			nameIdx := strings.Index(line, "claude")
			if markIdx > nameIdx {
				t.Fatalf("expected leading left checkmark before harness name, got %q", line)
			}
		}
	}
	for _, forbidden := range []string{"╔", "╚", "║"} {
		if strings.Contains(harnessesView, forbidden) {
			t.Fatalf("expected no legacy DoubleBorder %q in settings view", forbidden)
		}
	}
	sendKey(m, "esc")

	sendKey(m, "?")
	helpView := viewText(m)
	for _, forbidden := range []string{"╔", "╚", "║"} {
		if strings.Contains(helpView, forbidden) {
			t.Fatalf("expected no legacy DoubleBorder %q in help overlay", forbidden)
		}
	}
	sendKey(m, "q")
	if m.quitting {
		t.Fatalf("expected q in help overlay not to quit app")
	}
	sendKey(m, "esc")
	if m.showHelp {
		t.Fatalf("expected esc in help overlay to close help")
	}

	sendKey(m, "n")
	if m.addHostModal == nil {
		t.Fatalf("expected n to open Register Host modal via actAddHost")
	}
	hostView := viewText(m)
	for _, forbidden := range []string{"╔", "╚", "║"} {
		if strings.Contains(hostView, forbidden) {
			t.Fatalf("expected no legacy DoubleBorder %q in register host modal", forbidden)
		}
	}
	sendKey(m, "esc")

	m.setToast("Timed pill check", false)
	if m.toastText == "" {
		t.Fatalf("expected toastText set")
	}
	m.toastExpiresAt = time.Now().Add(-time.Second)
	m.Update(spinner.TickMsg{})
	if m.toastText != "" {
		t.Fatalf("expected expired toast cleared on spinner tick, got %q", m.toastText)
	}
}

func TestAddProjectManualModeEscStepsBackToExplorer(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.addProjModal = newAddProjectModalAt(m.runner, m.store, t.TempDir())
	sendKey(m, "t")
	if !m.addProjModal.manualMode {
		t.Fatalf("expected t to enter manual path mode")
	}
	sendKey(m, "esc")
	if m.addProjModal == nil || m.addProjModal.manualMode {
		t.Fatalf("expected Esc in manual mode to step back to explorer, not close modal")
	}
	sendKey(m, "esc")
	if m.addProjModal != nil {
		t.Fatalf("expected Esc in explorer to close Add Project modal")
	}
}

func TestExtensibleGhosttyThemeImportAndKanagawaDefault(t *testing.T) {
	k := KanagawaTheme()
	if k.Name != "kanagawa" || k.PanelBg != "#1f1f28" || k.Accent != "#7e9cd8" || k.Text != "#dcd7ba" || k.Surface0 != "#2a2a37" || k.Surface1 != "#363646" {
		t.Fatalf("unexpected KanagawaTheme tokens: %+v", k)
	}

	themesDir := t.TempDir()
	ghosttyTheme := strings.Join([]string{
		"# Sample Ghostty / iTerm2-Color-Schemes format",
		"background = #1a1b26",
		"foreground = #c0caf5",
		"selection-background = #283457",
		"palette = 0=#15161e",
		"palette = 1=#f7768e",
		"palette = 2=#9ece6a",
		"palette = 3=#e0af68",
		"palette = 4=#7aa2f7",
		"palette = 5=#bb9af7",
		"palette = 6=#7dcfff",
		"palette = 7=#a9b1d6",
		"palette = 8=#414868",
		"palette = 11=#ff9e64",
	}, "\n")
	if err := os.WriteFile(filepath.Join(themesDir, "tokyo-night"), []byte(ghosttyTheme), 0o600); err != nil {
		t.Fatal(err)
	}

	resolved := ResolveTheme("tokyo-night", themesDir)
	if resolved.Name != "tokyo-night" || resolved.PanelBg != "#1a1b26" || resolved.Accent != "#7aa2f7" || resolved.Green != "#9ece6a" || resolved.Surface1 != "#283457" {
		t.Fatalf("expected Ghostty theme file to resolve cleanly, got %+v", resolved)
	}

	fallback := ResolveTheme("does-not-exist", themesDir)
	if fallback.Name != "kanagawa" || fallback.PanelBg != "#1f1f28" {
		t.Fatalf("expected unknown theme to fall back to Kanagawa, got %+v", fallback)
	}
}

func TestKeyBindingsAndHelpSectionsOverhaul(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 140
	m.height = 42

	sendKey(m, "?")
	help := viewText(m)

	for _, want := range []string{
		"workspace",
		"agents",
		"issues",
		"history",
		"detail views",
		"modals & dispatch",
		"q / e",
		"j / k",
		"Ctrl+C",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("expected %q in help overlay:\n%s", want, help)
		}
	}

	for _, forbidden := range []string{
		"Back to Projects sidebar",
		"Jump to Agents tab",
		"Jump to Issues tab",
		"Jump to History tab",
		"Issues tab:",
		"Tab / Shift+Tab",
		"space is never used as an action",
		"j / down",
		"k / up",
		"h / left",
		"l / right",
	} {
		if strings.Contains(help, forbidden) {
			t.Fatalf("expected %q removed from help overlay:\n%s", forbidden, help)
		}
	}
	sendKey(m, "esc")

	m.activePane = paneMain
	m.mainTab = tabIssues
	sendKey(m, "enter")
	if m.wizard == nil || m.wizard.currentStep() != stepTask {
		t.Fatalf("expected dispatch wizard open at stepTask")
	}
	sendKey(m, "e")
	if m.wizard.stepIdx != 1 {
		t.Fatalf("expected e in dispatch wizard to advance step, got %d", m.wizard.stepIdx)
	}
	sendKey(m, "q")
	if m.wizard.stepIdx != 0 {
		t.Fatalf("expected q in dispatch wizard to go back one step, got %d", m.wizard.stepIdx)
	}
	sendKey(m, "esc")

	m.addProjModal = newAddProjectModalAt(m.runner, m.store, t.TempDir())
	sendKey(m, "e")
	if !m.addProjModal.manualMode {
		t.Fatalf("expected e in Add Project explorer to switch to manual path tab")
	}
	sendKey(m, "esc")
	sendKey(m, "esc")
}
