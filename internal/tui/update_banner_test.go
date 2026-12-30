package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/tools"
	xansi "github.com/charmbracelet/x/ansi"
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
	if !strings.Contains(mainView, "↑ v0.4.0 (settings ,)") {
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
		"↵ copy command",
		"c check",
	} {
		if !strings.Contains(toolsView, want) {
			t.Errorf("expected %q in settings tools view:\n%s", want, toolsView)
		}
	}
	for _, gone := range []string{"run: brew upgrade dispatch", "curl"} {
		if strings.Contains(toolsView, gone) {
			t.Errorf("expected %q removed from settings tools view:\n%s", gone, toolsView)
		}
	}

	cmd := sendKey(m, "u")
	if cmd != nil || m.settingsModal.busy {
		t.Fatal("expected homebrew install not to spawn mutating self-update command")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "press enter to copy update command") {
		t.Fatalf("expected statusMsg to tell how to copy the update command, got %q", m.settingsModal.statusMsg)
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
	if !strings.Contains(m.settingsModal.statusMsg, "v0.5.0") || !strings.Contains(m.settingsModal.statusMsg, "press enter to copy update command") {
		t.Fatalf("expected refreshed status message with v0.5.0, got %q (err=%q)", m.settingsModal.statusMsg, m.settingsModal.errText)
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
	firstLine := strings.Split(projView, "\n")[1]
	if !strings.Contains(firstLine, "v0.2.0") {
		t.Fatalf("expected top-right version v0.2.0 on project header line, got:\n%s", firstLine)
	}

	m.clearProjectSelection()
	overviewView := viewText(m)
	overviewFirstLine := strings.Split(overviewView, "\n")[1]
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
		"https://github.com/Kareeme246/dispatch",
	} {
		if !strings.Contains(aboutView, want) {
			t.Errorf("expected %q in settings about view:\n%s", want, aboutView)
		}
	}
	for _, gone := range []string{"brew upgrade dispatch", "curl"} {
		if strings.Contains(aboutView, gone) {
			t.Errorf("expected %q removed from settings about view:\n%s", gone, aboutView)
		}
	}

	for _, wanted := range []string{"↵ copy command", "u copy command", "c check"} {
		if !strings.Contains(aboutView, wanted) {
			t.Errorf("expected %q in settings about view:\n%s", wanted, aboutView)
		}
	}
	if cmd := sendKey(m, "u"); cmd == nil || m.settingsModal.statusMsg != "Copied update command" {
		t.Fatalf("expected u on about tab to copy update command, got cmd=%v status=%q", cmd != nil, m.settingsModal.statusMsg)
	}
	if cmd := sendKey(m, "o"); cmd != nil {
		t.Fatalf("expected o to do nothing on the about tab")
	}
	if cmd := sendKey(m, "c"); cmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected c on about tab to check for updates, got cmd=%v busy=%v", cmd != nil, m.settingsModal.busy)
	}
}

func TestUpdateIconAndQuickUpdateAction(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	useScriptInstall(m, runner, "v0.9.0")
	m.updateNotice = &tools.UpdateNotice{
		CurrentVersion: "v0.4.0",
		LatestVersion:  "v0.9.0",
		UpdateAvail:    true,
		CanSelfUpdate:  true,
	}

	badge := renderVersionBadge(m.styles, m.version, m.updateAvailable())
	wantBadge := m.styles.overlayWarn.Render("v0.4.0 ↑")
	if badge != wantBadge {
		t.Fatalf("expected warning-styled update icon on version badge, got %q, want %q", badge, wantBadge)
	}
	plainBadge := xansi.Strip(renderVersionBadge(m.styles, m.version, false))
	if plainBadge != "v0.4.0" {
		t.Fatalf("expected plain version badge without update, got %q", plainBadge)
	}

	footer := xansi.Strip(m.renderFooter(120))
	if !strings.Contains(footer, "↑ v0.9.0") || !strings.Contains(footer, "update ⇧U") {
		t.Fatalf("expected quick update action in footer pill, got %q", footer)
	}

	cmd := sendKey(m, "U")
	if cmd == nil {
		t.Fatal("expected U to trigger quick dispatch update")
	}
	if !strings.Contains(m.toastText, "Updating dispatch") {
		t.Fatalf("expected updating toast, got %q", m.toastText)
	}
}

func useScriptInstall(m *Model, runner *fakeRunner, latest string) {
	m.version = "0.4.0"
	m.cfg.AppVersion = m.version
	m.toolMgr.SetDetectOptionsFn(func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/Users/alice/.local/bin/dispatch",
			HomeDir:        "/Users/alice",
			CurrentVersion: ver,
			DirWritable:    func(string) bool { return true },
			PathExists:     func(string) bool { return false },
		}
	})
	runner.mu.Lock()
	defer runner.mu.Unlock()
	runner.paths["gh"] = "/usr/local/bin/gh"
	runner.runFn = func(_ context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
		switch name {
		case "gh":
			return []byte(latest + "\n"), nil, nil
		case "curl":
			return []byte("#!/bin/sh\n"), nil, nil
		}
		return []byte("ok\n"), nil, nil
	}
}

func TestTUISelfUpdateClearsNoticeUntilANewerRelease(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	useScriptInstall(m, runner, "v0.5.0")
	pumpCmd(m, m.checkUpdateOnInitCmd())
	if !strings.Contains(viewText(m), "↑ v0.5.0") {
		t.Fatalf("expected the startup check to show the pill:\n%s", viewText(m))
	}
	sendKey(m, ",")
	for m.settingsModal.tab != settingsTabTools {
		sendKey(m, "e")
	}
	updateCmd := sendKey(m, "u")
	if updateCmd == nil || !m.settingsModal.busy || !strings.Contains(viewText(m), "Updating dispatch...") {
		t.Fatalf("expected u on the dispatch row to start an update:\n%s", viewText(m))
	}
	pumpCmd(m, updateCmd)
	if m.settingsModal.busy || !strings.Contains(m.settingsModal.statusMsg, "Updated dispatch to v0.5.0") {
		t.Fatalf("status=%q err=%q", m.settingsModal.statusMsg, m.settingsModal.errText)
	}
	if view := viewText(m); strings.Contains(view, "v0.5.0 available") || strings.Contains(view, "↑ v0.5.0") || m.settingsModal.toolsNeedAttention() && m.settingsModal.dispatchUpdateAvailable() {
		t.Fatalf("expected the update notice cleared:\n%s", view)
	}

	pumpCmd(m, sendKey(m, "c"))
	if m.updateNotice != nil || !strings.Contains(m.settingsModal.statusMsg, "restart to use it") {
		t.Fatalf("notice=%+v status=%q", m.updateNotice, m.settingsModal.statusMsg)
	}
	useScriptInstall(m, runner, "v0.6.0")
	pumpCmd(m, sendKey(m, "c"))
	if m.updateNotice == nil || !m.settingsModal.dispatchUpdateAvailable() {
		t.Fatal("expected a newer release to be announced again")
	}
}

func TestTUIUpdatePillFollowsKeyBindings(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.updateNotice = &tools.UpdateNotice{LatestVersion: "v0.5.0", UpdateAvail: true}
	delete(m.keys.bindings[ctxMain], ",")
	m.keys.bindings[ctxMain]["S"] = actSettings
	if view := viewText(m); !strings.Contains(view, "↑ v0.5.0 (settings ⇧S)") {
		t.Fatalf("expected the rebound key in the pill:\n%s", view)
	}
	delete(m.keys.bindings[ctxMain], "S")
	if view := viewText(m); !strings.Contains(view, "↑ v0.5.0") || strings.Contains(view, "↑ v0.5.0 (") {
		t.Fatalf("expected no key hint when settings is unbound:\n%s", view)
	}
}

func TestTUIDevBuildsCheckOnlyOnRequest(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	useScriptInstall(m, runner, "v0.5.0")
	m.version = "v0.4.0-3-gabc1234"
	if m.checkUpdateOnInitCmd() != nil {
		t.Fatal("expected no startup check for a dev build")
	}
	sendKey(m, ",")
	for m.settingsModal.tab != settingsTabTools {
		sendKey(m, "e")
	}
	pumpCmd(m, sendKey(m, "c"))
	if !m.settingsModal.dispatchUpdateAvailable() || m.updateNotice != nil {
		t.Fatalf("expected the result only in settings: modal=%+v footer=%+v", m.settingsModal.updateNotice, m.updateNotice)
	}
}

func TestTUIQuickUpdateReviewEdgeCases(t *testing.T) {
	t.Run("dev build main check points to settings", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.version = "v0.4.0-3-gabc1234"
		_, _ = m.Update(updateCheckDoneMsg{
			source: "main",
			notice: &tools.UpdateNotice{
				CurrentVersion: m.version,
				LatestVersion:  "v0.5.0",
				UpdateAvail:    true,
				CanSelfUpdate:  true,
			},
		})
		if m.updateNotice != nil {
			t.Fatalf("expected dev build to leave m.updateNotice nil, got %+v", m.updateNotice)
		}
		if !strings.Contains(m.toastText, "open settings (,)") || strings.Contains(m.toastText, "press ⇧U") {
			t.Fatalf("unexpected dev build toast: %q", m.toastText)
		}
	})

	t.Run("non-comparable and unchecked versions are not reported up to date", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.version = "abc1234"
		_, _ = m.Update(updateCheckDoneMsg{
			source: "main",
			notice: &tools.UpdateNotice{
				CurrentVersion: "abc1234",
				LatestVersion:  "v0.5.0",
				UpdateAvail:    false,
			},
		})
		if strings.Contains(m.toastText, "up to date") || !strings.Contains(m.toastText, "no release version") {
			t.Fatalf("unexpected non-comparable main toast: %q", m.toastText)
		}

		sendKey(m, ",")
		for m.settingsModal.tab != settingsTabAbout {
			sendKey(m, "e")
		}
		sendKey(m, "u")
		if strings.Contains(m.settingsModal.statusMsg, "up to date") || !strings.Contains(m.settingsModal.statusMsg, "press c to check") {
			t.Fatalf("unexpected unchecked about status: %q", m.settingsModal.statusMsg)
		}

		m.settingsModal.updateNotice = &tools.UpdateNotice{
			CurrentVersion: "abc1234",
			LatestVersion:  "v0.5.0",
			UpdateAvail:    false,
		}
		sendKey(m, "enter")
		if strings.Contains(m.settingsModal.statusMsg, "up to date") || !strings.Contains(m.settingsModal.statusMsg, "no release version") {
			t.Fatalf("unexpected non-comparable about status: %q", m.settingsModal.statusMsg)
		}

		m.settingsModal.version = "0.4.0"
		m.settingsModal.updateNotice = &tools.UpdateNotice{
			CurrentVersion: "0.4.0",
			LatestVersion:  "v0.5.0",
			UpdateAvail:    false,
		}
		sendKey(m, "u")
		if m.settingsModal.statusMsg != "dispatch is up to date (latest release v0.5.0)" {
			t.Fatalf("unexpected comparable about status: %q", m.settingsModal.statusMsg)
		}
	})

	t.Run("unbound keys omit empty key hints in main toasts", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.version = "0.4.0"
		delete(m.keys.bindings[ctxMain], "U")
		_, _ = m.Update(updateCheckDoneMsg{
			source: "main",
			notice: &tools.UpdateNotice{
				CurrentVersion: "0.4.0",
				LatestVersion:  "v0.5.0",
				UpdateAvail:    true,
				CanSelfUpdate:  true,
			},
		})
		if m.toastText != "Update available: v0.5.0" {
			t.Fatalf("unexpected unbound update_dispatch toast: %q", m.toastText)
		}

		delete(m.keys.bindings[ctxMain], ",")
		_, _ = m.Update(updateCheckDoneMsg{
			source: "main",
			notice: &tools.UpdateNotice{
				CurrentVersion: "0.4.0",
				LatestVersion:  "v0.5.0",
				UpdateAvail:    true,
				CanSelfUpdate:  false,
			},
		})
		if m.toastText != "Update available: v0.5.0 — open settings to update" {
			t.Fatalf("unexpected unbound settings toast: %q", m.toastText)
		}
	})

	t.Run("non-self-update quick action returns settings init cmd", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.issueProviders = []issues.Provider{&scopeListingProvider{
			scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{
				name:      "linear",
				available: true,
			}},
			scopes: []issues.ScopeOption{{Scope: "OFF", Label: "team: OFF", Kind: "team"}},
		}}
		m.activePane = paneProjects
		m.projectCursor = 1
		m.updateNotice = &tools.UpdateNotice{
			CurrentVersion: "0.4.0",
			LatestVersion:  "v0.5.0",
			UpdateAvail:    true,
			CanSelfUpdate:  false,
		}
		cmd := sendKey(m, "U")
		if cmd == nil {
			t.Fatal("expected openSettings init cmd to be returned")
		}
		if m.settingsModal == nil || m.settingsModal.tab != settingsTabTools || m.settingsModal.toolCursor != 0 {
			t.Fatalf("expected settings modal on tools row 0, got %+v", m.settingsModal)
		}
	})

	t.Run("quick update guards concurrent self-updates", func(t *testing.T) {
		m, _, runner, _ := newTestHarnessModel(t)
		useScriptInstall(m, runner, "v0.9.0")
		m.updateNotice = &tools.UpdateNotice{
			CurrentVersion: "v0.4.0",
			LatestVersion:  "v0.9.0",
			UpdateAvail:    true,
			CanSelfUpdate:  true,
		}
		first := sendKey(m, "U")
		if first == nil || !m.updatingDispatch {
			t.Fatalf("expected first U to start update and set in-flight flag, cmd=%v updating=%v", first != nil, m.updatingDispatch)
		}
		second := sendKey(m, "U")
		if second != nil {
			t.Fatal("expected second U while updating not to start another command")
		}
		if !strings.Contains(m.toastText, "already in progress") {
			t.Fatalf("expected in-progress toast, got %q", m.toastText)
		}
		sendKey(m, ",")
		for m.settingsModal.tab != settingsTabTools {
			sendKey(m, "e")
		}
		if cmd := sendKey(m, "u"); cmd != nil {
			t.Fatal("expected settings tools u while main update in flight not to start another command")
		}
		if !strings.Contains(m.settingsModal.statusMsg, "already in progress") {
			t.Fatalf("expected settings tools in-progress status, got %q", m.settingsModal.statusMsg)
		}
		m.settingsModal.statusMsg = ""
		for m.settingsModal.tab != settingsTabAbout {
			sendKey(m, "e")
		}
		if cmd := sendKey(m, "u"); cmd != nil {
			t.Fatal("expected settings about u while main update in flight not to start another command")
		}
		if !strings.Contains(m.settingsModal.statusMsg, "already in progress") {
			t.Fatalf("expected settings about in-progress status, got %q", m.settingsModal.statusMsg)
		}
		_, _ = m.Update(toolActionDoneMsg{
			source:     "main",
			action:     "self-update",
			selfUpdate: &tools.SelfUpdateResult{Updated: true, LatestVersion: "v0.9.0", Method: string(tools.InstallMethodScript)},
		})
		if m.updatingDispatch {
			t.Fatal("expected updatingDispatch cleared on toolActionDoneMsg")
		}

		m.settingsModal.updateNotice = &tools.UpdateNotice{
			CurrentVersion: "v0.4.0",
			LatestVersion:  "v0.10.0",
			UpdateAvail:    true,
			CanSelfUpdate:  true,
		}
		settingsUpdate := sendKey(m, "u")
		if settingsUpdate == nil || !m.updatingDispatch || !m.settingsModal.busy {
			t.Fatalf("expected settings about u to start update and set shared flag, cmd=%v updating=%v busy=%v", settingsUpdate != nil, m.updatingDispatch, m.settingsModal.busy)
		}
		sendKey(m, "esc")
		if m.settingsModal.busy || !m.updatingDispatch {
			t.Fatalf("expected esc cancel to clear busy while keeping updatingDispatch until completion, busy=%v updating=%v", m.settingsModal.busy, m.updatingDispatch)
		}
		_, _ = m.Update(toolActionDoneMsg{
			source: "settings",
			action: "self-update",
			err:    context.Canceled,
		})
		if m.updatingDispatch {
			t.Fatal("expected updatingDispatch cleared on settings self-update toolActionDoneMsg")
		}
	})
}
