package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestAddProjectAndRegisterHostModals(t *testing.T) {
	m, _, runner, st := newTestHarnessModel(t)
	repoDir := filepath.Join(t.TempDir(), "gamma")
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case name == "git" && joined == "rev-parse --show-toplevel":
			return []byte(repoDir + "\n"), nil, nil
		case name == "git" && joined == "remote get-url origin":
			return []byte("git@github.com:acme/gamma.git\n"), nil, nil
		default:
			return []byte("ok\n"), nil, nil
		}
	}

	sendKey(m, "a")
	if m.addProjModal != nil {
		t.Fatalf("expected a to no longer open Add Project; projects are added from the sidebar")
	}
	m.activePane = paneProjects
	sendKey(m, "g")
	sendKey(m, "enter")
	if m.addProjModal == nil {
		t.Fatalf("expected Enter on the sidebar's [+ Add Project] to open the Directory Explorer")
	}
	if m.addProjModal.manualMode {
		t.Fatalf("expected addProjectModal to open in Directory Explorer mode by default")
	}
	sendKey(m, "t")
	if !m.addProjModal.manualMode {
		t.Fatalf("expected t to toggle manual path input mode")
	}
	for _, ch := range repoDir {
		sendKey(m, string(ch))
	}
	addCmd := sendKey(m, "enter")
	pumpCmd(m, addCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected addProjectModal closed after successful add")
	}
	saved, err := st.GetProject("gamma")
	if err != nil {
		t.Fatalf("expected project gamma persisted in store: %v", err)
	}
	if saved.Owner != "acme" || saved.Repo != "gamma" {
		t.Fatalf("unexpected project metadata: %+v", saved)
	}

	m.activePane = paneProjects
	m.projectCursor = m.sidebarAddHostIdx()
	pumpCmd(m, sendKey(m, "enter"))
	if m.addHostModal == nil {
		t.Fatalf("expected Add Host open after Enter on + Add Host")
	}
	if m.addHostModal.step != hostStepPick || m.addHostModal.discovering {
		t.Fatalf("expected Add Host to start on the finished machine picker, got step=%v discovering=%v", m.addHostModal.step, m.addHostModal.discovering)
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepAlias {
		t.Fatalf("expected Enter on 'Enter an address manually' to ask for a name, got %v", m.addHostModal.step)
	}
	for _, ch := range "mini" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepEndpoint {
		t.Fatalf("expected hostStepEndpoint after alias, got %v", m.addHostModal.step)
	}
	for _, ch := range "ssh://dev@mini.tailnet.ts.net" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepProjectsRoot {
		t.Fatalf("expected hostStepProjectsRoot after endpoint, got %v", m.addHostModal.step)
	}
	regCmd := sendKey(m, "enter")
	pumpCmd(m, regCmd)
	if m.addHostModal != nil {
		t.Fatalf("expected registerHostModal closed after registration")
	}
	foundHost := false
	for _, h := range m.hosts {
		if h.Alias == "mini" {
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("expected host mini added to model hosts, got %+v", m.hosts)
	}
	foundRexInstall := false
	foundRexAdd := false
	runner.mu.Lock()
	for _, cmdStr := range runner.commands {
		if strings.Contains(cmdStr, "rex server install ssh://dev@mini.tailnet.ts.net") {
			foundRexInstall = true
		}
		if strings.Contains(cmdStr, "rex hosts add mini ssh://dev@mini.tailnet.ts.net") {
			foundRexAdd = true
		}
	}
	runner.mu.Unlock()
	if !foundRexInstall || !foundRexAdd {
		t.Fatalf("expected rex server install and rex hosts add commands, got %v", runner.commands)
	}
}

func TestTopLeftAddProjectAndDirectoryExplorer(t *testing.T) {
	emptyTmp := t.TempDir()
	emptyCfg := config.DefaultConfig(emptyTmp)
	emptyStore, err := store.Open(emptyCfg.DBPath(), emptyCfg.RunsDir())
	if err != nil {
		t.Fatalf("open empty store: %v", err)
	}
	t.Cleanup(func() { _ = emptyStore.Close() })
	emptyModel := newModelWithDeps(emptyCfg, emptyStore, &fakeRunner{}, &fakeDaemon{}, nil)
	if emptyModel.projectCursor != 0 {
		t.Fatalf("expected projectCursor 0 when 0 projects exist, got %d", emptyModel.projectCursor)
	}

	fakeHome := t.TempDir()
	projectsDir := filepath.Join(fakeHome, "projects")
	notesDir := filepath.Join(projectsDir, "notes")
	repo1Dir := filepath.Join(projectsDir, "my-app")
	repo2Dir := filepath.Join(projectsDir, "quick-repo")
	for _, d := range []string{notesDir, repo1Dir, repo2Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for _, repoDir := range []string{repo1Dir, repo2Dir} {
		cmd := exec.Command("git", "init", repoDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init %s: %v (%s)", repoDir, err, string(out))
		}
	}
	t.Setenv("HOME", fakeHome)

	m, _, _, st := newTestHarnessModel(t)
	m.runner = execx.NewOSRunner()

	if m.projectCursor != 2 {
		t.Fatalf("expected initial projectCursor 2 (first project below + add project and (overview)), got %d", m.projectCursor)
	}
	projPaneView := m.renderProjectsPane(m.computeLayout())
	addIdx := strings.Index(projPaneView, "+ add project")
	overviewIdx := strings.Index(projPaneView, "(overview)")
	alphaIdx := strings.Index(projPaneView, "alpha")
	if addIdx < 0 || overviewIdx < 0 || alphaIdx < 0 || addIdx > overviewIdx || overviewIdx > alphaIdx {
		t.Fatalf("expected + add project, (overview), alpha in order; addIdx=%d overviewIdx=%d alphaIdx=%d\n%s", addIdx, overviewIdx, alphaIdx, projPaneView)
	}

	sendKey(m, "k")
	sendKey(m, "k")
	if m.projectCursor != 0 {
		t.Fatalf("expected projectCursor 0 after k k, got %d", m.projectCursor)
	}
	sendKey(m, "enter")
	if m.addProjModal == nil {
		t.Fatalf("expected Directory Explorer modal open after Enter on index 0")
	}
	if m.addProjModal.currentDir != projectsDir {
		t.Fatalf("expected explorer to default to %s, got %s", projectsDir, m.addProjModal.currentDir)
	}

	explorerView := viewText(m)
	if !strings.Contains(explorerView, "[git]") || !strings.Contains(explorerView, "my-app/") || !strings.Contains(explorerView, "notes/") {
		t.Fatalf("expected explorer view to show my-app/ with [git] badge and notes/, got:\n%s", explorerView)
	}

	foundMyApp := false
	for i, e := range m.addProjModal.entries {
		if e.name == "my-app" {
			if !e.isGit {
				t.Fatalf("expected my-app marked as git repo")
			}
			m.addProjModal.cursor = i
			foundMyApp = true
		}
		if e.name == "notes" && e.isGit {
			t.Fatalf("expected notes NOT marked as git repo")
		}
	}
	if !foundMyApp {
		t.Fatalf("expected my-app in explorer entries, got %+v", m.addProjModal.entries)
	}

	sendKey(m, "enter")
	if m.addProjModal.currentDir != repo1Dir {
		t.Fatalf("expected Enter to enter %s, got %s", repo1Dir, m.addProjModal.currentDir)
	}
	if len(m.addProjModal.entries) == 0 || m.addProjModal.entries[0].kind != entryAddCurrent {
		t.Fatalf("expected [+ Add current directory] at top inside git repo, got %+v", m.addProjModal.entries)
	}
	addCmd := sendKey(m, "enter")
	pumpCmd(m, addCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected explorer closed after adding current directory")
	}
	saved1, err := st.GetProject("my-app")
	if err != nil {
		t.Fatalf("expected my-app saved in store: %v", err)
	}
	if saved1.Name != "my-app" {
		t.Fatalf("unexpected saved project: %+v", saved1)
	}

	m.activePane = paneProjects
	m.projectCursor = 0
	sendKey(m, "enter")
	if m.addProjModal == nil {
		t.Fatalf("expected Enter on [+ Add Project] to open Directory Explorer")
	}
	for i, e := range m.addProjModal.entries {
		if e.name == "quick-repo" {
			m.addProjModal.cursor = i
			break
		}
	}
	quickCmd := sendKey(m, "a")
	pumpCmd(m, quickCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected a quick-add on [git] directory to add and close modal")
	}
	if _, err := st.GetProject("quick-repo"); err != nil {
		t.Fatalf("expected quick-repo persisted via a quick-add: %v", err)
	}
}

func TestHarnessSettingsModalToggleAndPersist(t *testing.T) {

	m, _, _, _ := newTestHarnessModel(t)
	homeDir := t.TempDir()
	secondaryDir := filepath.Join(homeDir, ".claude-alt")
	if err := os.MkdirAll(secondaryDir, 0o755); err != nil {
		t.Fatalf("mkdir .claude-alt: %v", err)
	}
	m.harnessReg.SetHomeDir(homeDir)
	m.harnesses = m.harnessReg.DetectLocal(context.Background())

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatalf("expected harness settings modal open after ,")
	}
	sendKey(m, "e")

	settingsView := viewRaw(m)
	if !strings.Contains(settingsView, "✓") || !strings.Contains(settingsView, "118;148;106") {
		t.Fatalf("expected Kanagawa green checkmark ✓ (#76946a) in settings view")
	}
	if !strings.Contains(settingsView, "claude-alt") || !strings.Contains(settingsView, "(auto)") || !strings.Contains(settingsView, "CLAUDE_CONFIG_DIR") {
		t.Fatalf("expected auto-detected claude-alt with (auto) and CLAUDE_CONFIG_DIR in view:\n%s", settingsView)
	}

	secIdx := -1
	for i, item := range m.settingsModal.items {
		if item.Name == "claude-alt" {
			secIdx = i
			break
		}
	}
	if secIdx < 0 {
		t.Fatalf("expected claude-alt in settings items, got %+v", m.settingsModal.items)
	}
	m.settingsModal.cursor = secIdx
	sendKey(m, "enter")

	reloadedCfg, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after toggle: %v", err)
	}
	if hc, ok := reloadedCfg.Harnesses["claude-alt"]; !ok || !hc.Disabled {
		t.Fatalf("expected claude-alt persisted as disabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "esc")
	if m.settingsModal != nil {
		t.Fatalf("expected esc to close settings modal")
	}

	m.activePane = paneMain
	m.mainTab = tabIssues
	sendKey(m, "d")
	pickNth(m, 2)
	for _, opt := range m.wizard.optionsForStep(stepHarness) {
		if opt.Value == "claude-alt" {
			t.Fatalf("expected disabled claude-alt hidden from Dispatch Wizard")
		}
	}
	sendKey(m, "esc")
	sendKey(m, "esc")

	sendKey(m, ",")
	sendKey(m, "e")
	for i, item := range m.settingsModal.items {
		if item.Name == "claude-alt" {
			m.settingsModal.cursor = i
			break
		}
	}
	sendKey(m, "enter")
	reloadedCfg2, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after re-enable: %v", err)
	}
	if hc, ok := reloadedCfg2.Harnesses["claude-alt"]; !ok || hc.Disabled {
		t.Fatalf("expected claude-alt persisted as enabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "n")
	if !m.settingsModal.adding {
		t.Fatalf("expected n to open inline Add Harness Profile form")
	}
	for _, ch := range "claude-work" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	sendKey(m, "enter")
	for _, ch := range "CLAUDE_CONFIG_DIR=~/.claude-work" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.settingsModal.adding {
		t.Fatalf("expected Add Harness Profile form to close after submit, err=%q", m.settingsModal.errText)
	}
	reloadedCfg3, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after upsert profile: %v", err)
	}
	workHC, ok := reloadedCfg3.Harnesses["claude-work"]
	if !ok || workHC.Adapter != "claude" || workHC.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-work" {
		t.Fatalf("expected claude-work persisted in config.yaml, got ok=%v hc=%+v", ok, workHC)
	}

	sendKey(m, "esc")
	m.activePane = paneMain
	m.mainTab = tabIssues
	sendKey(m, "d")
	pickNth(m, 2)
	foundSec := false
	foundWork := false
	for _, opt := range m.wizard.optionsForStep(stepHarness) {
		if opt.Value == "claude-alt" {
			foundSec = true
		}
		if opt.Value == "claude-work" {
			foundWork = true
		}
	}
	if !foundSec || !foundWork {
		t.Fatalf("expected both claude-alt and claude-work in Dispatch Wizard options, got %+v", m.wizard.optionsForStep(stepHarness))
	}
}

func TestFirstRunOnboardingFlowAndPersistence(t *testing.T) {

	tmpDir := t.TempDir()
	homeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeDir, ".claude-alt"), 0o755); err != nil {
		t.Fatalf("mkdir .claude-alt: %v", err)
	}
	t.Setenv("HOME", homeDir)

	cfg := config.DefaultConfig(tmpDir)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	runner := &fakeRunner{
		paths: map[string]string{
			"rex":    "/usr/local/bin/rex",
			"claude": "/usr/local/bin/claude",
			"agy":    "/usr/local/bin/agy",
		},
	}
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		joined := name + " " + strings.Join(args, " ")
		if strings.Contains(joined, "treehouse/main/install.sh") {
			runner.mu.Lock()
			runner.paths["treehouse"] = "/usr/local/bin/treehouse"
			runner.mu.Unlock()
			return []byte("installed treehouse\n"), nil, nil
		}
		return []byte("ok\n"), nil, nil
	}

	m := newModelWithDeps(cfg, st, runner, &fakeDaemon{}, nil)
	m.harnessReg.SetHomeDir(homeDir)
	m.width = 120
	m.height = 36

	if m.onboardingModal == nil {
		t.Fatalf("expected onboardingModal to auto-open when !OnboardingCompleted and 0 projects")
	}
	if m.onboardingModal.step != onboardStepTools {
		t.Fatalf("expected onboarding to start at step 1 (tools), got %v", m.onboardingModal.step)
	}

	step1View := viewRaw(m)
	for _, want := range []string{"tools", "rex", "treehouse", "gh-axi", "resource-monitor-axi", "lavish-axi", "no-mistakes", "(required)", "(optional)", "✓", "○", "192;163;110"} {
		if !strings.Contains(step1View, want) {
			t.Fatalf("expected %q in onboarding step 1 view:\n%s", want, step1View)
		}
	}

	sendKey(m, "j")
	if !strings.Contains(viewRaw(m), "118;148;106") {
		t.Fatalf("expected installed tool rex to render with Kanagawa green ✓ when unselected")
	}
	if m.onboardingModal.toolCursor != 1 {
		t.Fatalf("expected toolCursor 1 (treehouse) after j, got %d", m.onboardingModal.toolCursor)
	}
	installCmd := sendKey(m, "i")
	if installCmd == nil {
		t.Fatalf("expected async tea.Cmd from i on missing treehouse")
	}
	if !m.onboardingModal.busy {
		t.Fatalf("expected onboardingModal busy while installing treehouse")
	}
	busyView := viewRaw(m)
	if !strings.Contains(busyView, "Installing treehouse...") {
		t.Fatalf("expected busy installing status in view, got:\n%s", busyView)
	}
	pumpCmd(m, installCmd)
	if m.onboardingModal.busy {
		t.Fatalf("expected onboardingModal not busy after install completes")
	}
	if !m.onboardingModal.tools[1].Installed {
		t.Fatalf("expected treehouse refreshed to Installed=true after async install")
	}
	if !strings.Contains(m.onboardingModal.statusMsg, "Installed treehouse") {
		t.Fatalf("expected statusMsg 'Installed treehouse', got %q (err=%q)", m.onboardingModal.statusMsg, m.onboardingModal.errText)
	}

	sendKey(m, "enter")
	if m.onboardingModal.step != onboardStepHarnesses {
		t.Fatalf("expected Enter to advance to step 2 (harnesses), got %v", m.onboardingModal.step)
	}
	step2View := viewRaw(m)
	for _, want := range []string{"harnesses", "claude", "claude-alt", "agy", "codex", "pi", "opencode"} {
		if !strings.Contains(step2View, want) {
			t.Fatalf("expected %q in onboarding step 2 view:\n%s", want, step2View)
		}
	}

	secIdx := -1
	for i, h := range m.onboardingModal.harnesses {
		if h.Name == "claude-alt" {
			secIdx = i
			break
		}
	}
	if secIdx < 0 {
		t.Fatalf("expected claude-alt detected in onboarding step 2, got %+v", m.onboardingModal.harnesses)
	}
	m.onboardingModal.harnessCursor = secIdx
	sendKey(m, "enter")

	reloadedAfterToggle, err := config.Load(tmpDir)
	if err != nil {
		t.Fatalf("reload config after onboarding harness toggle: %v", err)
	}
	if hc, ok := reloadedAfterToggle.Harnesses["claude-alt"]; !ok || !hc.Disabled {
		t.Fatalf("expected claude-alt toggled disabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "q")
	if m.onboardingModal.step != onboardStepTools {
		t.Fatalf("expected q on step 2 to return to step 1, got %v", m.onboardingModal.step)
	}
	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepHarnesses {
		t.Fatalf("expected e on step 1 to advance to step 2, got %v", m.onboardingModal.step)
	}
	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepSandboxes {
		t.Fatalf("expected e on step 2 to advance to step 3 (sandboxes), got %v", m.onboardingModal.step)
	}
	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepServers {
		t.Fatalf("expected e on step 3 to advance to step 4 (servers), got %v", m.onboardingModal.step)
	}
	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepProject {
		t.Fatalf("expected e on step 4 to advance to step 5 (project), got %v", m.onboardingModal.step)
	}
	step5View := viewRaw(m)
	if !strings.Contains(step5View, "add your first project") || !strings.Contains(step5View, "directory explorer") {
		t.Fatalf("expected step 5 view to prompt adding first project via directory explorer:\n%s", step5View)
	}

	sendKey(m, "enter")
	if m.onboardingModal != nil {
		t.Fatalf("expected onboardingModal closed after Enter on step 5")
	}
	if m.addProjModal == nil {
		t.Fatalf("expected Directory Explorer (addProjModal) opened immediately after Enter on step 5")
	}
	sendKey(m, "esc")
	if m.addProjModal != nil || m.onboardingModal == nil || m.onboardingModal.step != onboardStepProject {
		t.Fatalf("expected cancelling add-project to reopen onboarding at step 5, add=%v onboarding=%v", m.addProjModal, m.onboardingModal)
	}
	sendKey(m, "s")

	reloadedDone, err := config.Load(tmpDir)
	if err != nil {
		t.Fatalf("reload config after completing onboarding: %v", err)
	}
	if !reloadedDone.OnboardingCompleted {
		t.Fatalf("expected OnboardingCompleted=true persisted after explicit skip")
	}

	secondModel := newModelWithDeps(reloadedDone, st, runner, &fakeDaemon{}, nil)
	if secondModel.onboardingModal != nil {
		t.Fatalf("expected onboardingModal NOT to auto-open once OnboardingCompleted=true")
	}

	escTmp := t.TempDir()
	escCfg := config.DefaultConfig(escTmp)
	escStore, err := store.Open(escCfg.DBPath(), escCfg.RunsDir())
	if err != nil {
		t.Fatalf("open esc store: %v", err)
	}
	t.Cleanup(func() { _ = escStore.Close() })
	escModel := newModelWithDeps(escCfg, escStore, runner, &fakeDaemon{}, nil)
	if escModel.onboardingModal == nil {
		t.Fatalf("expected onboardingModal open on fresh config")
	}
	sendKey(escModel, "esc")
	if escModel.onboardingModal != nil {
		t.Fatalf("expected Esc to finish onboarding")
	}
	escLoaded, err := config.Load(escTmp)
	if err != nil {
		t.Fatalf("load esc config: %v", err)
	}
	if !escLoaded.OnboardingCompleted {
		t.Fatalf("expected Esc to persist OnboardingCompleted=true")
	}
}

func TestSettingsModalToolsAndUpdatesTab(t *testing.T) {

	m, _, runner, _ := newTestHarnessModel(t)
	runner.mu.Lock()
	runner.paths["rex"] = "/usr/local/bin/rex"
	runner.paths["treehouse"] = "/usr/local/bin/treehouse"
	runner.paths["go"] = "/usr/local/bin/go"
	runner.mu.Unlock()

	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		joined := name + " " + strings.Join(args, " ")
		switch {
		case name == "npm" && strings.Contains(joined, "install -g gh-axi"):
			runner.mu.Lock()
			runner.paths["gh-axi"] = "/usr/local/bin/gh-axi"
			runner.mu.Unlock()
			return []byte("added gh-axi\n"), nil, nil
		case name == "treehouse" && len(args) == 1 && args[0] == "update":
			return []byte("treehouse updated\n"), nil, nil
		case name == "gh-axi" && len(args) == 1 && args[0] == "update":
			return []byte("gh-axi updated\n"), nil, nil
		case name == "go" && strings.Contains(joined, "github.com/Kareeme246/dispatch/cmd/dispatch@latest"):
			return []byte("updated dispatch\n"), nil, nil
		case name == "curl":
			return nil, []byte("no release"), context.DeadlineExceeded
		default:
			return []byte("ok\n"), nil, nil
		}
	}

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatalf("expected settingsModal open after ,")
	}
	if m.settingsModal.tab != settingsTabProject {
		t.Fatalf("expected settingsModal to open on project tab when project selected, got %v", m.settingsModal.tab)
	}
	sendKey(m, "e")
	if m.settingsModal.tab != settingsTabHarnesses {
		t.Fatalf("expected e to switch to Harnesses, got %v", m.settingsModal.tab)
	}
	tab1View := viewRaw(m)
	if !strings.Contains(tab1View, "project") || !strings.Contains(tab1View, "harnesses") || !strings.Contains(tab1View, "tools") || !strings.Contains(tab1View, "connectors") {
		t.Fatalf("expected all tab headers in Settings modal view:\n%s", tab1View)
	}

	sendKey(m, "right")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected right to switch to Tools, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabHarnesses {
		t.Fatalf("expected q to switch back to Harnesses, got %v", m.settingsModal.tab)
	}
	sendKey(m, "e")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected e to switch to Tools, got %v", m.settingsModal.tab)
	}

	tab2View := viewRaw(m)
	for _, want := range []string{"dispatch", "rex", "treehouse", "gh-axi", "resource-monitor-axi", "lavish-axi", "no-mistakes", "✓", "○", "118;148;106", "192;163;110"} {
		if !strings.Contains(tab2View, want) {
			t.Fatalf("expected %q in Settings Tab 2 view:\n%s", want, tab2View)
		}
	}

	if m.settingsModal.toolCursor != 0 {
		t.Fatalf("expected initial toolCursor 0 (dispatch), got %d", m.settingsModal.toolCursor)
	}
	ghRow := -1
	for i, tool := range m.settingsModal.tools {
		if tool.Name == "gh-axi" {
			ghRow = i + 1
			break
		}
	}
	if ghRow < 0 {
		t.Fatalf("expected gh-axi in settings tools list")
	}
	for m.settingsModal.toolCursor < ghRow {
		sendKey(m, "j")
	}
	installCmd := sendKey(m, "i")
	if installCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected i on missing gh-axi to start async install")
	}
	pumpCmd(m, installCmd)
	if !m.settingsModal.tools[ghRow-1].Installed {
		t.Fatalf("expected gh-axi refreshed to Installed=true after i")
	}

	updateAllCmd := sendKey(m, "U")
	if updateAllCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected U to start async UpdateInstalled")
	}
	pumpCmd(m, updateAllCmd)
	if m.settingsModal.busy || m.settingsModal.errText != "" {
		t.Fatalf("expected U to finish cleanly, busy=%v err=%q status=%q", m.settingsModal.busy, m.settingsModal.errText, m.settingsModal.statusMsg)
	}

	foundTreehouseUpdate := false
	foundGhAxiUpdate := false
	runner.mu.Lock()
	for _, c := range runner.commands {
		if c == "treehouse update" {
			foundTreehouseUpdate = true
		}
		if c == "gh-axi update" {
			foundGhAxiUpdate = true
		}
	}
	runner.mu.Unlock()
	if !foundTreehouseUpdate || !foundGhAxiUpdate {
		t.Fatalf("expected treehouse update and gh-axi update commands from U, got %v", runner.commands)
	}

	sendKey(m, "o")
	if m.settingsModal != nil {
		t.Fatalf("expected settingsModal closed when pressing o")
	}
	if m.onboardingModal == nil {
		t.Fatalf("expected onboardingModal launched from Settings Tab 2 via o")
	}
}

func TestAddedHostsSitAtTheBottomOfTheSidebar(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.hosts = []model.HostMetrics{
		{Alias: "local", Verdict: "free", CPUPct: 12, MemPct: 40},
		{Alias: "pro16", Verdict: "busy", CPUPct: 80, MemPct: 70, ActiveRuns: 1},
	}
	lines := strings.Split(viewText(m), "\n")
	footer := len(lines) - 1
	tail := strings.Join(lines[footer-6:footer], "\n")
	for _, want := range []string{"hosts", "local", "0 runs · CPU 12% MEM 40%", "pro16", "busy", "1 run · CPU 80% MEM 70%"} {
		if !strings.Contains(tail, want) {
			t.Fatalf("expected %q bottom-aligned in the sidebar, got:\n%s", want, tail)
		}
	}
	if !strings.Contains(lines[footer-2], "1 run") || !strings.Contains(lines[footer-1], "+ add host") {
		t.Fatalf("expected the hosts then + add host directly above the footer, got %q / %q", lines[footer-2], lines[footer-1])
	}
}

func TestSidebarAddHostPicksADiscoveredMachine(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneProjects
	sendKey(m, "G")
	if m.projectCursor != m.sidebarAddHostIdx() {
		t.Fatalf("expected G in the sidebar to land on [+ Add Host], got cursor %d", m.projectCursor)
	}
	if !strings.Contains(viewText(m), "▸ + add host  n") {
		t.Fatalf("expected + add host highlighted in the sidebar")
	}
	sendKey(m, "enter")
	if m.addHostModal == nil || m.addHostModal.step != hostStepPick {
		t.Fatalf("expected Enter on + add host to open the machine picker")
	}
	m.Update(hostsDiscoveredMsg{candidates: []hosts.Candidate{
		{Alias: "gpu-box", Endpoint: "ssh://gpu-box.example.ts.net", Source: "Tailscale", Detail: "linux · online", NeedsRexSetup: true},
	}})
	view := viewText(m)
	if !strings.Contains(view, "gpu-box") || !strings.Contains(view, "enter an address manually") {
		t.Fatalf("expected discovered machines and the manual option in the picker:\n%s", view)
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepProjectsRoot || m.addHostModal.aliasInput.Value() != "gpu-box" || m.addHostModal.endpointInput.Value() != "ssh://gpu-box.example.ts.net" || !m.addHostModal.setupRex {
		t.Fatalf("expected picking a machine to prefill its name and address and go to confirm, got step=%v alias=%q endpoint=%q", m.addHostModal.step, m.addHostModal.aliasInput.Value(), m.addHostModal.endpointInput.Value())
	}
	sendKey(m, "esc")
	if m.addHostModal.step != hostStepPick {
		t.Fatalf("expected Esc on confirm to return to the picker for a picked machine, got %v", m.addHostModal.step)
	}
}
