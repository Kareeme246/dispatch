package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/tools"
)

func TestTUIUpdateBannerAndSettingsToolsDetail(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	m.version = "0.2.0"
	m.toolMgr.SetDetectOptionsFn(func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/opt/homebrew/bin/dispatch",
			ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
			CurrentVersion: ver,
		}
	})

	notice := &tools.UpdateNotice{
		CurrentVersion: "0.2.0",
		LatestVersion:  "v0.4.0",
		UpdateAvail:    true,
		InstallMethod:  tools.InstallMethodHomebrew,
		CanSelfUpdate:  false,
		UpdateCommand:  tools.HomebrewUpgradeCmd,
	}
	_, _ = m.Update(updateCheckDoneMsg{source: "init", notice: notice})

	mainView := viewText(m)
	if !strings.Contains(mainView, "↑ v0.4.0 (, tools)") {
		t.Fatalf("expected footer update pill in main view:\n%s", mainView)
	}

	m.setToast("Transient message", false)
	withToast := viewText(m)
	if !strings.Contains(withToast, "Transient message") || strings.Contains(withToast, "↑ v0.4.0") {
		t.Fatalf("expected transient toast to take precedence over update pill:\n%s", withToast)
	}
	m.toastText = ""

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal open")
	}
	if !m.settingsModal.toolsNeedAttention() {
		t.Fatal("expected tools tab attention badge when dispatch update is available")
	}
	for m.settingsModal.tab != settingsTabTools {
		sendKey(m, "e")
	}

	toolsView := viewText(m)
	for _, want := range []string{
		"(homebrew)",
		"0.2.0 → v0.4.0 available",
		"dispatch update",
		"run: brew upgrade dispatch",
		"↵ command",
		"c check",
	} {
		if !strings.Contains(toolsView, want) {
			t.Errorf("expected %q in settings tools view:\n%s", want, toolsView)
		}
	}

	cmd := sendKey(m, "u")
	if cmd != nil || m.settingsModal.busy {
		t.Fatal("expected homebrew install not to spawn mutating self-update command")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "brew upgrade dispatch") {
		t.Fatalf("expected brew upgrade command in statusMsg, got %q", m.settingsModal.statusMsg)
	}

	runner.mu.Lock()
	runner.paths["gh"] = "/opt/homebrew/bin/gh"
	runner.mu.Unlock()
	runner.runFn = func(_ context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
		if name == "gh" {
			return []byte("v0.5.0\n"), nil, nil
		}
		return []byte("ok\n"), nil, nil
	}

	checkCmd := sendKey(m, "c")
	if checkCmd == nil || !m.settingsModal.busy {
		t.Fatal("expected c key to start forced update check")
	}
	pumpCmd(m, checkCmd)
	if m.settingsModal.busy {
		t.Fatal("expected busy cleared after check")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "v0.5.0") || !strings.Contains(m.settingsModal.statusMsg, "brew upgrade dispatch") {
		t.Fatalf("expected refreshed status message with v0.5.0 and brew command, got %q (err=%q)", m.settingsModal.statusMsg, m.settingsModal.errText)
	}
}

func TestTUITopRightVersionAndSettingsAboutTab(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.version = "0.2.0"
	m.cfg.AppVersion = "0.2.0"
	m.cfg.AppCommit = "deadbee"
	m.cfg.AppDate = "2026-12-22T12:00:00Z"
	m.toolMgr.SetDetectOptionsFn(func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/opt/homebrew/bin/dispatch",
			ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
			CurrentVersion: ver,
		}
	})

	projView := viewText(m)
	firstLine := strings.Split(projView, "\n")[0]
	if !strings.Contains(firstLine, "v0.2.0") {
		t.Fatalf("expected top-right version v0.2.0 on project header line, got:\n%s", firstLine)
	}

	m.clearProjectSelection()
	overviewView := viewText(m)
	overviewFirstLine := strings.Split(overviewView, "\n")[0]
	if !strings.Contains(overviewFirstLine, "v0.2.0") {
		t.Fatalf("expected top-right version v0.2.0 on overview header line, got:\n%s", overviewFirstLine)
	}

	_, _ = m.Update(updateCheckDoneMsg{
		source: "init",
		notice: &tools.UpdateNotice{
			CurrentVersion: "0.2.0",
			LatestVersion:  "v0.4.0",
			UpdateAvail:    true,
			InstallMethod:  tools.InstallMethodHomebrew,
			CanSelfUpdate:  false,
			UpdateCommand:  tools.HomebrewUpgradeCmd,
		},
	})

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal open")
	}
	for m.settingsModal.tab != settingsTabAbout {
		sendKey(m, "e")
	}

	aboutView := viewText(m)
	for _, want := range []string{
		"about dispatch",
		"0.2.0 → v0.4.0 available",
		"deadbee",
		"2026-12-22T12:00:00Z",
		"homebrew",
		"brew upgrade dispatch",
		"https://github.com/Kareeme246/dispatch",
		"↵ command",
	} {
		if !strings.Contains(aboutView, want) {
			t.Errorf("expected %q in settings about view:\n%s", want, aboutView)
		}
	}

	cmd := sendKey(m, "u")
	if cmd != nil || m.settingsModal.busy {
		t.Fatal("expected homebrew install in about tab not to run mutating self-update")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "brew upgrade dispatch") {
		t.Fatalf("expected brew upgrade command in statusMsg, got %q", m.settingsModal.statusMsg)
	}
}
