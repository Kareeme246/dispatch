package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type fakeCall struct {
	Dir  string
	Name string
	Args []string
}

type fakeRunner struct {
	mu       sync.Mutex
	calls    []fakeCall
	bins     map[string]string
	handlers func(dir, name string, args []string) ([]byte, []byte, error)
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		bins: map[string]string{
			"rex":                  "/usr/local/bin/rex",
			"treehouse":            "/usr/local/bin/treehouse",
			"gh-axi":               "/usr/local/bin/gh-axi",
			"resource-monitor-axi": "/usr/local/bin/resource-monitor-axi",
			"claude":               "/usr/local/bin/claude",
		},
	}
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	cp := make([]string, len(args))
	copy(cp, args)
	f.calls = append(f.calls, fakeCall{Dir: dir, Name: name, Args: cp})
	handler := f.handlers
	f.mu.Unlock()

	if handler != nil {
		return handler(dir, name, cp)
	}
	return f.defaultHandle(dir, name, cp)
}

func (f *fakeRunner) defaultHandle(dir, name string, args []string) ([]byte, []byte, error) {
	switch name {
	case "git":
		if len(args) >= 2 && args[0] == "rev-parse" {
			return []byte(dir + "\n"), nil, nil
		}
		if len(args) >= 3 && args[0] == "remote" && args[1] == "get-url" {
			return []byte("git@github.com:acme/demo-app.git\n"), nil, nil
		}
	case "resource-monitor-axi":
		return []byte(`{"header":"ok","generatedAt":"2026-12-11T00:00:00Z","local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":14,"memPct":42,"reason":"idle"},"hosts":[]}`), nil, nil
	case "rex":
		if len(args) >= 1 && args[0] == "hosts" {
			if len(args) >= 2 && args[1] == "add" {
				return []byte("ok\n"), nil, nil
			}
			return []byte(`{"hosts":[]}`), nil, nil
		}
		if len(args) >= 1 && args[0] == "ls" {
			return []byte(`{"sessions":[]}`), nil, nil
		}
		if len(args) >= 1 && args[0] == "new" {
			return []byte(`{"session_id":"sess-1"}`), nil, nil
		}
		if len(args) >= 1 && args[0] == "window" {
			return []byte(`{"window_id":"win-1","block_id":"blk-1"}`), nil, nil
		}
		if len(args) >= 1 && args[0] == "send-key" {
			return []byte("ok\n"), nil, nil
		}
	case "treehouse":
		if len(args) >= 1 && args[0] == "lease" {
			return []byte(`{"path":"/tmp/wt-demo","branch":"dispatch/42-abcd"}`), nil, nil
		}
		return []byte("ok\n"), nil, nil
	case "gh-axi":
		if len(args) >= 2 && args[0] == "issue" && args[1] == "list" {
			return []byte("issues[1]{number,title,state,author,created}:\n  42,Fix OAuth redirect,open,alice,2026-12-10\n"), nil, nil
		}
		if len(args) >= 2 && args[0] == "issue" && args[1] == "view" {
			return []byte("issue:\n  number: 42\n  title: Fix OAuth redirect\n  state: open\n  author: alice\n  created: 2026-12-10\n  body: OAuth callback fails on subdomain.\n"), nil, nil
		}
	case "open", "xdg-open", "lavish-axi":
		return []byte("opened\n"), nil, nil
	}
	return nil, nil, errors.New("unexpected command: " + name + " " + strings.Join(args, " "))
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func runCLIWithOpts(t *testing.T, opts Options, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opts.Stdout = &stdout
	opts.Stderr = &stderr
	if opts.Version == "" {
		opts.Version = "0.1.0-test"
	}
	code := Execute(args, opts)
	return code, stdout.String(), stderr.String()
}

func runCLI(t *testing.T, baseDir string, runner execx.Runner, launcher TUILauncher, args ...string) (int, string, string) {
	t.Helper()
	return runCLIWithOpts(t, Options{
		BaseDir:   baseDir,
		Runner:    runner,
		Version:   "0.1.0-test",
		LaunchTUI: launcher,
	}, args...)
}

func TestBareHomeDashboard(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; out=%s", code, out)
	}
	required := []string{
		"bin:",
		"description:",
		"daemon:",
		"  running: false",
		"projects[0]{name,repo,path}: []",
		"runs[0]{id,project,issue,task,harness,host,priority,status,msg,pr}: []",
		"hosts[",
		"{alias,verdict,cpuPct,memPct,activeRuns,reason}:",
		"help[",
		"Run 'dispatch' in a terminal to open the TUI, or 'dispatch --headless' / 'dispatch status' for the dashboard",
	}
	for _, want := range required {
		if !strings.Contains(out, want) {
			t.Errorf("home output missing %q\nfull output:\n%s", want, out)
		}
	}
}

func TestHelpTOONFormat(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "--help")
	if code != 0 {
		t.Fatalf("expected exit 0 for --help, got %d; out=%s", code, out)
	}
	for _, want := range []string{"usage:", "description:", "commands[", "flags[", "examples["} {
		if !strings.Contains(out, want) {
			t.Errorf("root --help missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "start", "--help")
	if code != 0 {
		t.Fatalf("expected exit 0 for run start --help, got %d; out=%s", code, out)
	}
	for _, want := range []string{
		"usage: dispatch run start",
		"description:",
		"flags[",
		"--project",
		"--design-hook",
		"--subagents-note",
		"--delivery",
		"examples[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run start --help missing %q\nfull output:\n%s", want, out)
		}
	}
}

func TestProjectCRUDAndFormats(t *testing.T) {
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir, "--host", "gpu1:/srv/demo-app", "--linear-team", "ENG")
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "project:") || !strings.Contains(out, "name: demo-app") || !strings.Contains(out, "host_paths[1]{host,path}:") {
		t.Errorf("unexpected project add output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "ls")
	if code != 0 {
		t.Fatalf("project ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "projects[1]{name,repo,path,git_host,sources,hosts}:") || !strings.Contains(out, "demo-app,acme/demo-app,") {
		t.Errorf("unexpected project ls output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "ls", "--fields", "name,repo")
	if code != 0 {
		t.Fatalf("project ls --fields failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "projects[1]{name,repo}:\n  demo-app,acme/demo-app\n") {
		t.Errorf("unexpected filtered project ls output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "ls", "--json")
	if code != 0 {
		t.Fatalf("project ls --json failed (%d): %s", code, out)
	}
	var listed []model.Project
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("invalid json from project ls: %v\nout=%s", err, out)
	}
	if len(listed) != 1 || listed[0].Name != "demo-app" || listed[0].Sources["linear"] != "ENG" {
		t.Fatalf("unexpected json projects: %+v", listed)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "inspect", "demo-app")
	if code != 0 {
		t.Fatalf("project inspect failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "repo: acme/demo-app") || !strings.Contains(out, "gpu1,/srv/demo-app") {
		t.Errorf("unexpected project inspect output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "remove", "demo-app")
	if code != 0 {
		t.Fatalf("project remove failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "removed: demo-app") {
		t.Errorf("unexpected project remove output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "inspect", "demo-app")
	if code == 0 {
		t.Fatalf("expected non-zero exit inspecting removed project")
	}
	if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
		t.Errorf("expected AXI error on missing project:\n%s", out)
	}
}

func TestHostRegisterRexOnly(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "host", "peers")
	if code != 2 {
		t.Fatalf("expected exit 2 for removed host peers command, got %d; out=%s", code, out)
	}
	if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
		t.Errorf("expected AXI error for removed host peers:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"host", "register", "worker1", "ssh://worker1.local",
		"--projects-root", "/srv/repos",
		"--skip-probe",
	)
	if code != 0 {
		t.Fatalf("host register positional endpoint failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"host:",
		"  alias: worker1",
		"  transport: rex",
		"  ssh: worker1.local",
		"  rex_registered: true",
		"  projects_root: /srv/repos",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("host register output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"host", "register", "gpu1",
		"--endpoint", "ssh://dev@gpu1.local",
		"--skip-probe",
	)
	if code != 0 {
		t.Fatalf("host register --endpoint failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  transport: rex") || !strings.Contains(out, "  ssh: dev@gpu1.local") {
		t.Errorf("unexpected host register --endpoint output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"host", "register", "builder",
		"--address", "10.0.0.12",
		"--user", "ops",
		"--port", "2222",
		"--skip-probe",
		"--json",
	)
	if code != 0 {
		t.Fatalf("host register --address --json failed (%d): %s", code, out)
	}
	var regJSON struct {
		Host          config.HostConfig `json:"host"`
		RexRegistered bool              `json:"rex_registered"`
	}
	if err := json.Unmarshal([]byte(out), &regJSON); err != nil {
		t.Fatalf("unmarshal host register json: %v\nout=%s", err, out)
	}
	if regJSON.Host.Alias != "builder" || regJSON.Host.Transport != "rex" || regJSON.Host.SSH != "ops@10.0.0.12" || !regJSON.RexRegistered {
		t.Fatalf("unexpected host register json: %+v", regJSON)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if len(cfg.Hosts) != 3 || cfg.Hosts[0].Alias != "worker1" || cfg.Hosts[0].Transport != "rex" {
		t.Fatalf("hosts not persisted in config: %+v", cfg.Hosts)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "host", "ls", "--fields", "alias,verdict")
	if code != 0 {
		t.Fatalf("host ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "hosts[") || !strings.Contains(out, "worker1,") {
		t.Errorf("expected worker1 in host ls output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "host", "register", "local", "ssh://local")
	if code != 2 {
		t.Fatalf("expected exit code 2 for reserved alias, got %d; out=%s", code, out)
	}
	if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
		t.Errorf("expected AXI error for reserved alias:\n%s", out)
	}
}

func TestRunStartAutomationAndValidation(t *testing.T) {
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "42",
		"--task", "design",
		"--design-hook", "native-plan",
		"--harness", "claude",
		"--effort", "high",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("design run start failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"run:",
		"  project: demo-app",
		"  issue: 42",
		"  task: design",
		"  design_hook: native-plan",
		"  harness: claude",
		"  effort: high",
		"  status: queued",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("design run output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "99",
		"--task", "implement",
		"--delivery", "adversarial",
		"--subagents", "2-5",
		"--subagents-note", "Split backend and frontend verification",
		"--priority", "high",
		"--harness", "claude",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("implement run start failed (%d): %s", code, out)
	}
	var implRun model.Run
	if err := json.Unmarshal([]byte(out), &implRun); err != nil {
		t.Fatalf("unmarshal run json: %v\nout=%s", err, out)
	}
	if implRun.Task != model.TaskImplement || implRun.DeliveryMethod != "adversarial" ||
		implRun.Model != "" ||
		implRun.Subagents != model.SubagentsSmall || implRun.SubagentsNote != "Split backend and frontend verification" ||
		implRun.Priority != model.PriorityHigh {
		t.Fatalf("unexpected implement run fields: %+v", implRun)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "inspect", implRun.ID)
	if code != 0 {
		t.Fatalf("run inspect failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "events[") || !strings.Contains(out, "artifacts[") {
		t.Errorf("expected events and artifacts in run inspect:\n%s", out)
	}

	if err := os.WriteFile(filepath.Join(implRun.ArtifactDir, "design.html"), []byte("<html>ok</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "artifact", "ls", "--run", implRun.ID)
	if code != 0 {
		t.Fatalf("artifact ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "design.html") {
		t.Errorf("expected design.html in artifact ls:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "artifact", "open", implRun.ID, "--lavish")
	if code != 0 {
		t.Fatalf("artifact open --lavish failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "opener: lavish-axi") {
		t.Errorf("expected lavish-axi opener:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "queue", "reprioritize", implRun.ID, "--priority", "critical")
	if code != 0 {
		t.Fatalf("queue reprioritize failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "priority: critical") {
		t.Errorf("expected critical priority:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "cancel", implRun.ID)
	if code != 0 {
		t.Fatalf("run cancel failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "status: cancelled") {
		t.Errorf("expected cancelled status:\n%s", out)
	}

	invalidCases := [][]string{
		{"run", "start", "--project", "demo-app", "--issue", "42", "--task", "invalid-task", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "42", "--priority", "urgent", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "42", "--subagents", "99", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "42", "--harness", "unknown-bot", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "42", "--bogus-flag", "1"},
	}
	for _, tc := range invalidCases {
		code, out, _ = runCLI(t, baseDir, runner, nil, tc...)
		if code != 2 {
			t.Errorf("args %v: expected exit code 2, got %d; out=%s", tc, code, out)
		}
		if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
			t.Errorf("args %v: expected AXI error+help on stdout:\n%s", tc, out)
		}
		if strings.Contains(strings.ToLower(out), "see --help") {
			t.Errorf("args %v: error output must not say 'see --help':\n%s", tc, out)
		}
	}
}

func TestRunStartViaLiveDaemonIPC(t *testing.T) {
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("in-process daemon did not start listening")
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "status")
	if code != 0 || !strings.Contains(out, "running: true") {
		t.Fatalf("expected running daemon status, got code=%d out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "42",
		"--task", "implement",
		"--harness", "claude",
	)
	if code != 0 {
		t.Fatalf("run start via IPC failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "run:") || !strings.Contains(out, "issue: 42") {
		t.Errorf("unexpected IPC run start output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "stop")
	if code != 0 || !strings.Contains(out, "stopped: true") {
		t.Fatalf("daemon stop failed (%d): %s", code, out)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for daemon stop")
	}
}

func TestIssueAndHarnessCommands(t *testing.T) {
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--fields", "id,title,state")
	if code != 0 {
		t.Fatalf("issue ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "issues[1]{id,title,state}:\n  42,Fix OAuth redirect,open\n") {
		t.Errorf("unexpected issue ls output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "view", "42", "--project", "demo-app")
	if code != 0 {
		t.Fatalf("issue view failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "title: Fix OAuth redirect") || !strings.Contains(out, "OAuth callback fails") {
		t.Errorf("unexpected issue view output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "ls")
	if code != 0 {
		t.Fatalf("harness ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "harnesses[") || !strings.Contains(out, "{name,adapter,binary,installed,enabled,auto_detected,default_model,models,efforts}:") || !strings.Contains(out, "claude,claude,claude,true,true,false,,,") {
		t.Errorf("unexpected harness ls output:\n%s", out)
	}
}

func TestDoctorReportsToolsAndHarnesses(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	delete(runner.bins, "treehouse")
	delete(runner.bins, "lavish-axi")

	code, out, _ := runCLI(t, baseDir, runner, nil, "doctor")
	if code != 0 {
		t.Fatalf("doctor failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: false",
		"host: local",
		"role: orchestrator",
		"tools[6]{name,status,required,path,hint}:",
		"rex,ok,true,",
		"treehouse,missing,true,",
		"lavish-axi,optional_missing,false,",
		"harnesses[",
		"claude,claude,true,",
		"help[",
		"Install treehouse",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output missing %q\nfull output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tailscale") {
		t.Errorf("doctor output should not include tailscale:\n%s", out)
	}
}

func TestDoctorRemoteWorkerAndAll(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil,
		"host", "register", "worker1", "ssh://worker1.local",
		"--skip-probe",
	)
	if code != 0 {
		t.Fatalf("host register failed (%d): %s", code, out)
	}

	sshProbeCount := 0
	var lastSSHArgs []string
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "ssh" {
			sshProbeCount++
			lastSSHArgs = append([]string(nil), args...)
			return []byte(strings.Join([]string{
				"tool:rex=/opt/homebrew/bin/rex",
				"tool:treehouse=/opt/homebrew/bin/treehouse",
				"tool:gh-axi=",
				"tool:lavish-axi=/opt/homebrew/bin/lavish-axi",
				"tool:no-mistakes=",
				"harness:claude=/opt/homebrew/bin/claude",
				"harness:agy=",
				"harness:codex=/opt/homebrew/bin/codex",
				"harness:pi=",
				"harness:opencode=",
			}, "\n") + "\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--host", "worker1")
	if code != 0 {
		t.Fatalf("doctor --host worker1 failed (%d): %s", code, out)
	}
	if sshProbeCount != 1 {
		t.Fatalf("expected single SSH probe, got %d", sshProbeCount)
	}
	if len(lastSSHArgs) < 7 || lastSSHArgs[0] != "-o" || lastSSHArgs[1] != "BatchMode=yes" || lastSSHArgs[2] != "-o" || lastSSHArgs[3] != "ConnectTimeout=5" || lastSSHArgs[4] != "worker1.local" || lastSSHArgs[5] != "sh" || lastSSHArgs[6] != "-lc" {
		t.Fatalf("unexpected ssh probe args: %v", lastSSHArgs)
	}
	for _, want := range []string{
		"ok: true",
		"host: worker1",
		"role: worker",
		"ssh: worker1.local",
		"reachable: true",
		"rex,ok,true,/opt/homebrew/bin/rex,",
		"treehouse,ok,true,/opt/homebrew/bin/treehouse,",
		"gh-axi,recommended_missing,false,",
		"lavish-axi,ok,false,/opt/homebrew/bin/lavish-axi,",
		"no-mistakes,optional_missing,false,",
		"resource-monitor-axi,orchestrator_only,false,",
		"claude,claude,true,",
		"codex,codex,true,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor --host worker1 missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--host", "worker1", "--json")
	if code != 0 {
		t.Fatalf("doctor --host worker1 --json failed (%d): %s", code, out)
	}
	var workerRep doctorReport
	if err := json.Unmarshal([]byte(out), &workerRep); err != nil {
		t.Fatalf("unmarshal worker doctor json: %v\nout=%s", err, out)
	}
	if !workerRep.OK || workerRep.Role != "worker" || workerRep.Host != "worker1" || !workerRep.Reachable {
		t.Fatalf("unexpected worker report: %+v", workerRep)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--all")
	if code != 0 {
		t.Fatalf("doctor --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"hosts[2]{host,role,reachable,ok,missing_required,harnesses,error}:",
		"local,orchestrator,true,true,",
		"worker1,worker,true,true,",
		"tools[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor --all missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--host", "worker1", "--all")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 when combining --host and --all, got %d; out=%s", code, out)
	}
}

func TestRunProxyAndInspectHint(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	run := model.Run{
		ID:            "20261211-120000-github42-prxy",
		Project:       "demo-app",
		Source:        "github",
		IssueID:       "42",
		IssueTitle:    "Remote design board",
		Task:          model.TaskDesign,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "worker1",
		AssignedHost:  "worker1",
		Priority:      model.PriorityNormal,
		Status:        model.RunWorking,
		RexHost:       "worker1",
		RexSessionID:  "sess-remote-1",
		RexWindowID:   "win-remote-1",
		RexBlockID:    "blk-remote-42",
		RunDir:        filepath.Join(cfg.RunsDir(), "20261211-120000-github42-prxy"),
		ArtifactDir:   filepath.Join(cfg.RunsDir(), "20261211-120000-github42-prxy", "artifacts"),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	var rexCalls [][]string
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) >= 3 && args[0] == "-S" && args[2] == "forward" {
			rexCalls = append(rexCalls, append([]string(nil), args...))
			return []byte("http://127.0.0.1:4387\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "inspect", run.ID)
	if code != 0 {
		t.Fatalf("run inspect failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "Run 'dispatch run proxy "+run.ID+"'") {
		t.Errorf("expected run inspect to suggest dispatch run proxy for remote run:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "proxy", run.ID, "--url-only")
	if code != 0 {
		t.Fatalf("run proxy failed (%d): %s", code, out)
	}
	if len(rexCalls) != 1 {
		t.Fatalf("expected 1 rex forward call, got %d", len(rexCalls))
	}
	wantArgs := []string{"-S", "worker1", "forward", "open", "--url-only", "blk-remote-42"}
	if strings.Join(rexCalls[0], " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("expected rex args %v, got %v", wantArgs, rexCalls[0])
	}
	for _, want := range []string{
		"proxy:",
		"  run_id: " + run.ID,
		"  target: blk-remote-42",
		"  url_only: true",
		"  rex_host: worker1",
		"  url: http://127.0.0.1:4387",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run proxy output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "proxy", run.ID, "--target", "4387", "--json")
	if code != 0 {
		t.Fatalf("run proxy --target --json failed (%d): %s", code, out)
	}
	if len(rexCalls) != 2 {
		t.Fatalf("expected 2 rex forward calls, got %d", len(rexCalls))
	}
	wantTargetArgs := []string{"-S", "worker1", "forward", "open", "4387"}
	if strings.Join(rexCalls[1], " ") != strings.Join(wantTargetArgs, " ") {
		t.Fatalf("expected rex args %v, got %v", wantTargetArgs, rexCalls[1])
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal proxy json: %v\nout=%s", err, out)
	}
	if payload["target"] != "4387" || payload["url"] != "http://127.0.0.1:4387" || payload["rex_host"] != "worker1" {
		t.Fatalf("unexpected proxy json payload: %+v", payload)
	}
}

func TestTUILauncherInvoked(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	called := 0
	launcher := func(cfg *config.Config, st *store.Store, r execx.Runner, client *ipc.Client) error {
		called++
		if cfg == nil || st == nil || r == nil || client == nil {
			return errors.New("nil dependency passed to TUILauncher")
		}
		return nil
	}

	code, out, _ := runCLI(t, baseDir, runner, launcher, "--tui")
	if code != 0 {
		t.Fatalf("--tui failed (%d): %s", code, out)
	}
	if called != 1 {
		t.Fatalf("expected LaunchTUI called once via --tui, got %d", called)
	}

	code, out, _ = runCLI(t, baseDir, runner, launcher, "tui")
	if code != 0 {
		t.Fatalf("tui subcommand failed (%d): %s", code, out)
	}
	if called != 2 {
		t.Fatalf("expected LaunchTUI called twice after tui subcommand, got %d", called)
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir:       baseDir,
		Runner:        runner,
		LaunchTUI:     launcher,
		IsInteractive: func() bool { return true },
	})
	if code != 0 {
		t.Fatalf("bare dispatch on interactive TTY failed (%d): %s", code, out)
	}
	if called != 3 {
		t.Fatalf("expected LaunchTUI called on interactive bare dispatch, got %d", called)
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir:       baseDir,
		Runner:        runner,
		LaunchTUI:     launcher,
		IsInteractive: func() bool { return false },
	})
	if code != 0 {
		t.Fatalf("bare dispatch on non-TTY failed (%d): %s", code, out)
	}
	if called != 3 {
		t.Fatalf("expected LaunchTUI NOT called on non-TTY bare dispatch, got %d", called)
	}
	if !strings.Contains(out, "daemon:") || !strings.Contains(out, "projects[") {
		t.Errorf("expected AXI dashboard on non-TTY bare dispatch:\n%s", out)
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir:       baseDir,
		Runner:        runner,
		LaunchTUI:     launcher,
		IsInteractive: func() bool { return true },
	}, "--headless")
	if code != 0 {
		t.Fatalf("dispatch --headless failed (%d): %s", code, out)
	}
	if called != 3 {
		t.Fatalf("expected LaunchTUI NOT called with --headless, got %d", called)
	}
	if !strings.Contains(out, "daemon:") || !strings.Contains(out, "projects[") {
		t.Errorf("expected AXI dashboard with --headless:\n%s", out)
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir:       baseDir,
		Runner:        runner,
		LaunchTUI:     launcher,
		IsInteractive: func() bool { return true },
	}, "status")
	if code != 0 {
		t.Fatalf("dispatch status failed (%d): %s", code, out)
	}
	if called != 3 {
		t.Fatalf("expected LaunchTUI NOT called with status subcommand, got %d", called)
	}
	if !strings.Contains(out, "daemon:") || !strings.Contains(out, "projects[") {
		t.Errorf("expected AXI dashboard with dispatch status:\n%s", out)
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir:       baseDir,
		Runner:        runner,
		LaunchTUI:     launcher,
		IsInteractive: func() bool { return true },
	}, "--json")
	if code != 0 {
		t.Fatalf("dispatch --json failed (%d): %s", code, out)
	}
	if called != 3 {
		t.Fatalf("expected LaunchTUI NOT called with --json, got %d", called)
	}
	var home homePayload
	if err := json.Unmarshal([]byte(out), &home); err != nil {
		t.Fatalf("expected valid JSON home payload with --json: %v\nout=%s", err, out)
	}
}

func TestVersionCommand(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, _ := runCLIWithOpts(t, Options{
		BaseDir: baseDir,
		Runner:  runner,
		Version: "0.1.0-test",
		Commit:  "abc1234",
		Date:    "2026-12-14T00:00:00Z",
	}, "version")
	if code != 0 {
		t.Fatalf("version failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"version: 0.1.0-test",
		"commit: abc1234",
		"date: 2026-12-14T00:00:00Z",
		"bin:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("version output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLIWithOpts(t, Options{
		BaseDir: baseDir,
		Runner:  runner,
		Version: "0.1.0-test",
		Commit:  "abc1234",
		Date:    "2026-12-14T00:00:00Z",
	}, "version", "--json")
	if code != 0 {
		t.Fatalf("version --json failed (%d): %s", code, out)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal version json: %v\nout=%s", err, out)
	}
	if payload["version"] != "0.1.0-test" || payload["commit"] != "abc1234" || payload["date"] != "2026-12-14T00:00:00Z" || payload["bin"] == "" {
		t.Fatalf("unexpected version json payload: %+v", payload)
	}
}

func TestRunResumeAndInspectHint(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC()
	run1 := model.Run{
		ID:            "20261211-120000-github42-rsm1",
		Project:       "demo-app",
		Source:        "github",
		IssueID:       "42",
		IssueTitle:    "Resume after crash",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "local",
		AssignedHost:  "local",
		Priority:      model.PriorityNormal,
		Status:        model.RunFailed,
		StatusMsg:     "rex session ended unexpectedly",
		ErrorMsg:      "rex session lost",
		Branch:        "dispatch/42-rsm1",
		WorktreePath:  "/tmp/wt-rsm1",
		RunDir:        filepath.Join(cfg.RunsDir(), "20261211-120000-github42-rsm1"),
		ArtifactDir:   filepath.Join(cfg.RunsDir(), "20261211-120000-github42-rsm1", "artifacts"),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	run2 := run1
	run2.ID = "20261211-120001-github43-rsm2"
	run2.IssueID = "43"
	run2.Branch = "dispatch/43-rsm2"
	run2.WorktreePath = "/tmp/wt-rsm2"
	run2.RunDir = filepath.Join(cfg.RunsDir(), run2.ID)
	run2.ArtifactDir = filepath.Join(cfg.RunsDir(), run2.ID, "artifacts")

	if _, err := st.CreateRun(run1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRun(run2); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "inspect", run1.ID)
	if code != 0 {
		t.Fatalf("run inspect failed (%d): %s", code, out)
	}
	wantHint := "Run 'dispatch run resume " + run1.ID + "' to resume in the preserved worktree"
	if !strings.Contains(out, wantHint) {
		t.Errorf("run inspect missing resume hint %q\nfull output:\n%s", wantHint, out)
	}

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("in-process daemon did not start listening")
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "resume", run1.ID)
	if code != 0 {
		t.Fatalf("run resume failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"run:",
		"  id: " + run1.ID,
		"  status: working",
		"  status_msg: resumed in preserved worktree",
		"Run 'dispatch run focus " + run1.ID + "'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run resume output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "resume", run2.ID, "--json")
	if code != 0 {
		t.Fatalf("run resume --json failed (%d): %s", code, out)
	}
	var resumedRun model.Run
	if err := json.Unmarshal([]byte(out), &resumedRun); err != nil {
		t.Fatalf("unmarshal resumed run json: %v\nout=%s", err, out)
	}
	if resumedRun.ID != run2.ID || resumedRun.Status != model.RunWorking || resumedRun.RexSessionID == "" {
		t.Fatalf("unexpected resumed run: %+v", resumedRun)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "stop")
	if code != 0 {
		t.Fatalf("daemon stop failed (%d): %s", code, out)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for daemon stop")
	}
}

func TestHarnessProfilesLsToggleAddAndRunStart(t *testing.T) {
	fakeHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeHome, ".claude-alt"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "ls")
	if code != 0 {
		t.Fatalf("harness ls failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"{name,adapter,binary,installed,enabled,auto_detected,default_model,models,efforts}:",
		"claude,claude,claude,true,true,false,,,",
		"claude-alt,claude,claude,true,true,true,,,",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("harness ls output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "77",
		"--harness", "claude-alt",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("run start with home-detected profile failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  harness: claude-alt") {
		t.Errorf("expected claude-alt harness in run output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--disable")
	if code != 0 {
		t.Fatalf("harness toggle --disable failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  name: claude-alt") || !strings.Contains(out, "  enabled: false") || !strings.Contains(out, "help[") {
		t.Errorf("unexpected harness toggle --disable output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "ls")
	if code != 0 {
		t.Fatalf("harness ls after disable failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "claude-alt,claude,claude,true,false,true,,,") {
		t.Errorf("expected disabled claude-alt in harness ls:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "78",
		"--harness", "claude-alt",
		"--no-daemon",
	)
	if code != 2 {
		t.Fatalf("expected exit 2 when starting disabled harness profile, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--enable", "--json")
	if code != 0 {
		t.Fatalf("harness toggle --enable --json failed (%d): %s", code, out)
	}
	var togglePayload struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(out), &togglePayload); err != nil {
		t.Fatalf("unmarshal toggle json: %v\nout=%s", err, out)
	}
	if togglePayload.Name != "claude-alt" || !togglePayload.Enabled {
		t.Fatalf("unexpected toggle json: %+v", togglePayload)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt")
	if code != 0 || !strings.Contains(out, "  enabled: false") {
		t.Fatalf("expected bare toggle to flip enabled to false, got code=%d out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--enable", "--disable")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 combining --enable and --disable, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"harness", "add", "claude-work",
		"--adapter", "claude",
		"--model", "custom-model-a",
		"--env", "CLAUDE_CONFIG_DIR=~/.claude-work",
		"--env", "EXTRA_FLAG=1",
	)
	if code != 0 {
		t.Fatalf("harness add failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"harness:",
		"  name: claude-work",
		"  adapter: claude",
		"  binary: claude",
		"  default_model: custom-model-a",
		"  enabled: true",
		"env[2]{key,value}:",
		"  CLAUDE_CONFIG_DIR,~/.claude-work",
		"  EXTRA_FLAG,1",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("harness add output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"harness", "add", "codex-team",
		"--adapter", "codex",
		"--binary", "/opt/bin/codex",
		"--model", "custom-model-b",
		"--env", "CODEX_HOME=~/.codex-team",
		"--json",
	)
	if code != 0 {
		t.Fatalf("harness add --json failed (%d): %s", code, out)
	}
	var addPayload struct {
		Name         string            `json:"name"`
		Adapter      string            `json:"adapter"`
		Binary       string            `json:"binary"`
		DefaultModel string            `json:"default_model"`
		Enabled      bool              `json:"enabled"`
		Env          map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(out), &addPayload); err != nil {
		t.Fatalf("unmarshal harness add json: %v\nout=%s", err, out)
	}
	if addPayload.Name != "codex-team" || addPayload.Adapter != "codex" || addPayload.Binary != "/opt/bin/codex" || addPayload.DefaultModel != "custom-model-b" || !addPayload.Enabled || addPayload.Env["CODEX_HOME"] != "~/.codex-team" {
		t.Fatalf("unexpected harness add json: %+v", addPayload)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "79",
		"--harness", "claude-work",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("run start with added profile failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  harness: claude-work") {
		t.Errorf("expected claude-work harness in run output:\n%s", out)
	}

	invalidAddCases := [][]string{
		{"harness", "add", "bad1"},
		{"harness", "add", "bad2", "--adapter", "unknown"},
		{"harness", "add", "bad3", "--adapter", "claude", "--env", "NO_EQUALS"},
	}
	for _, tc := range invalidAddCases {
		code, out, _ = runCLI(t, baseDir, runner, nil, tc...)
		if code != 2 {
			t.Errorf("args %v: expected exit 2, got %d; out=%s", tc, code, out)
		}
		if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
			t.Errorf("args %v: expected AXI error+help:\n%s", tc, out)
		}
	}
}

func TestToolsLsInstallAndUpdate(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	delete(runner.bins, "lavish-axi")
	delete(runner.bins, "no-mistakes")

	code, out, _ := runCLI(t, baseDir, runner, nil, "tools", "ls")
	if code != 0 {
		t.Fatalf("tools ls failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"tools[6]{name,role,required,installed,can_install,can_update,path}:",
		"rex,both,true,true,false,false,/usr/local/bin/rex",
		"treehouse,both,true,true,true,true,/usr/local/bin/treehouse",
		"gh-axi,both,true,true,true,true,/usr/local/bin/gh-axi",
		"lavish-axi,both,false,false,true,true,",
		"help[",
		"dispatch tools install --all",
		"dispatch tools update --all",
		"dispatch update --check",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools ls output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "ls", "--fields", "name,installed")
	if code != 0 {
		t.Fatalf("tools ls --fields failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "tools[6]{name,installed}:") || !strings.Contains(out, "  gh-axi,true\n") || !strings.Contains(out, "  lavish-axi,false\n") {
		t.Errorf("unexpected tools ls --fields output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "ls", "--json")
	if code != 0 {
		t.Fatalf("tools ls --json failed (%d): %s", code, out)
	}
	var listed []tools.ToolStatus
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("unmarshal tools ls json: %v\nout=%s", err, out)
	}
	if len(listed) != 6 || listed[0].Name != "rex" || !listed[0].Installed {
		t.Fatalf("unexpected tools ls json: %+v", listed)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install")
	if code != 2 || !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
		t.Fatalf("expected exit 2 with AXI error for bare tools install, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "gh-axi", "--all")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 combining name and --all, got %d; out=%s", code, out)
	}

	var cmds []string
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		switch name {
		case "npm":
			return []byte("added 1 package\n"), nil, nil
		case "treehouse":
			return []byte("treehouse updated\n"), nil, nil
		case "gh-axi":
			return []byte("gh-axi updated\n"), nil, nil
		case "resource-monitor-axi":
			return []byte("resource-monitor-axi updated\n"), nil, nil
		case "go":
			return []byte("installed no-mistakes\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "gh-axi")
	if code != 0 {
		t.Fatalf("tools install gh-axi failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[1]{name,action,ok,command,output,error}:",
		"gh-axi,install,true,npm install -g gh-axi,added 1 package,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools install gh-axi missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "unknown-tool")
	if code != 1 {
		t.Fatalf("expected exit 1 for unknown tool install, got %d; out=%s", code, out)
	}
	if !strings.Contains(out, "ok: false") || !strings.Contains(out, "unknown-tool,install,false") || !strings.Contains(out, "help[") {
		t.Errorf("unexpected unknown tool install output:\n%s", out)
	}

	cmds = nil
	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "--all")
	if code != 0 {
		t.Fatalf("tools install --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[2]{name,action,ok,command,output,error}:",
		"lavish-axi,install,true,npm install -g lavish-axi,added 1 package,",
		"no-mistakes,install,true,go install github.com/kunchenguid/no-mistakes/cmd/no-mistakes@latest,installed no-mistakes,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools install --all missing %q\nfull output:\n%s", want, out)
		}
	}
	if len(cmds) != 2 {
		t.Fatalf("expected 2 install commands, got %d: %v", len(cmds), cmds)
	}

	cmds = nil
	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update", "--all")
	if code != 0 {
		t.Fatalf("tools update --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[3]{name,action,ok,command,output,error}:",
		"treehouse,update,true,treehouse update,treehouse updated,",
		"gh-axi,update,true,gh-axi update,gh-axi updated,",
		"resource-monitor-axi,update,true,resource-monitor-axi update,resource-monitor-axi updated,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools update --all missing %q\nfull output:\n%s", want, out)
		}
	}
	if len(cmds) != 3 {
		t.Fatalf("expected 3 update commands, got %d: %v", len(cmds), cmds)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update", "--all", "--json")
	if code != 0 {
		t.Fatalf("tools update --all --json failed (%d): %s", code, out)
	}
	var updateResults []tools.ActionResult
	if err := json.Unmarshal([]byte(out), &updateResults); err != nil {
		t.Fatalf("unmarshal tools update json: %v\nout=%s", err, out)
	}
	if len(updateResults) != 3 || !updateResults[0].OK {
		t.Fatalf("unexpected tools update json: %+v", updateResults)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 for bare tools update, got %d; out=%s", code, out)
	}
}

func TestSelfUpdateCommand(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	runner.bins["gh"] = "/usr/local/bin/gh"
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "api" {
			return []byte("v0.2.0\n"), nil, nil
		}
		if name == "sh" && len(args) >= 2 && args[0] == "-c" && strings.Contains(args[1], "DISPATCH_VERSION=v0.2.0") {
			return []byte("installed dispatch v0.2.0\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "update", "--check")
	if code != 0 {
		t.Fatalf("update --check failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"current_version: 0.1.0-test",
		"latest_version: v0.2.0",
		"update_available: true",
		"updated: false",
		"help[",
		"Run 'dispatch update' to install the latest dispatch release",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update --check output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "update", "--check", "--json")
	if code != 0 {
		t.Fatalf("update --check --json failed (%d): %s", code, out)
	}
	var checkRes tools.SelfUpdateResult
	if err := json.Unmarshal([]byte(out), &checkRes); err != nil {
		t.Fatalf("unmarshal update --check json: %v\nout=%s", err, out)
	}
	if checkRes.CurrentVersion != "0.1.0-test" || checkRes.LatestVersion != "v0.2.0" || !checkRes.UpdateAvail || checkRes.Updated {
		t.Fatalf("unexpected update --check json: %+v", checkRes)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("in-process daemon did not start listening")
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "update")
	if code != 0 {
		t.Fatalf("update failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"current_version: 0.1.0-test",
		"latest_version: v0.2.0",
		"update_available: true",
		"updated: true",
		"method: release-installer",
		"output: installed dispatch v0.2.0",
		"help[",
		"Run 'dispatch daemon stop && dispatch daemon start' to restart the daemon with the new binary",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "update", "--json")
	if code != 0 {
		t.Fatalf("update --json failed (%d): %s", code, out)
	}
	var updRes tools.SelfUpdateResult
	if err := json.Unmarshal([]byte(out), &updRes); err != nil {
		t.Fatalf("unmarshal update json: %v\nout=%s", err, out)
	}
	if !updRes.Updated || updRes.Method != "release-installer" || updRes.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected update json: %+v", updRes)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "stop")
	if code != 0 {
		t.Fatalf("daemon stop failed (%d): %s", code, out)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for daemon stop")
	}
}

func TestRunLogsDaemonLogsAndInspectDebugLog(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 5, 10, 0, 0, time.UTC)
	runDir := filepath.Join(cfg.RunsDir(), "20261214-051000-github55-logs")
	run := model.Run{
		ID:            "20261214-051000-github55-logs",
		Project:       "demo-app",
		Source:        "github",
		IssueID:       "55",
		IssueTitle:    "Investigate launch failure",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Subagents:     model.SubagentsNone,
		RequestedHost: "worker1",
		AssignedHost:  "worker1",
		Priority:      model.PriorityNormal,
		Status:        model.RunFailed,
		StatusMsg:     "provision failed",
		ErrorMsg:      "open rex agent window: exit 1",
		RunDir:        runDir,
		ArtifactDir:   filepath.Join(runDir, "artifacts"),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	logger := debuglog.New(debuglog.DaemonLogPath(baseDir))
	logger.Log(debuglog.Entry{
		Timestamp: now,
		Level:     "info",
		Component: "daemon",
		Action:    "daemon.start",
		Details:   map[string]any{"pid": 999},
	})
	logger.LogRun(runDir, debuglog.Entry{
		Timestamp:  now.Add(time.Second),
		Level:      "info",
		Component:  "worktree",
		RunID:      run.ID,
		Host:       "worker1",
		Action:     "worktree.acquire",
		Command:    "treehouse get",
		DurationMS: 35,
		Stdout:     "leased /tmp/wt-55",
		Details:    map[string]any{"branch": "dispatch/55-logs"},
	})
	logger.LogRun(runDir, debuglog.Entry{
		Timestamp:  now.Add(2 * time.Second),
		Level:      "error",
		Component:  "rex",
		RunID:      run.ID,
		Host:       "worker1",
		Action:     "rex.open_window",
		Command:    "rex -S worker1 window new",
		DurationMS: 120,
		Stderr:     "dial tcp refused",
		Error:      "exit status 1",
		Details:    map[string]any{"window_name": "55-claude"},
	})

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "inspect", run.ID)
	if code != 0 {
		t.Fatalf("run inspect failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"debug_log:",
		"debug.jsonl",
		"Run 'dispatch run logs " + run.ID + " --full' to inspect launch telemetry and debug logs",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run inspect missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "logs", run.ID)
	if code != 0 {
		t.Fatalf("run logs failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"run_id: " + run.ID,
		"log_path:",
		"logs[2]{time,level,component,action,host,duration_ms,error}:",
		"worktree,worktree.acquire,worker1,35,",
		"rex,rex.open_window,worker1,120,exit status 1",
		"help[",
		"Run 'dispatch run logs " + run.ID + " --full'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run logs output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "logs", run.ID, "--lines", "1", "--full")
	if code != 0 {
		t.Fatalf("run logs --full failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"logs[1]{time,level,component,action,host,duration_ms,error,command,stdout,stderr,details}:",
		"rex -S worker1 window new",
		"dial tcp refused",
		"55-claude",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run logs --full output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "logs", run.ID, "--json")
	if code != 0 {
		t.Fatalf("run logs --json failed (%d): %s", code, out)
	}
	var runLogsPayload struct {
		RunID   string           `json:"run_id"`
		LogPath string           `json:"log_path"`
		Entries []debuglog.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(out), &runLogsPayload); err != nil {
		t.Fatalf("unmarshal run logs json: %v\nout=%s", err, out)
	}
	if runLogsPayload.RunID != run.ID || len(runLogsPayload.Entries) != 2 || runLogsPayload.Entries[1].Command != "rex -S worker1 window new" || runLogsPayload.Entries[1].Stderr != "dial tcp refused" {
		t.Fatalf("unexpected run logs json: %+v", runLogsPayload)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "logs")
	if code != 0 {
		t.Fatalf("daemon logs failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"log_path:",
		"daemon.log",
		"logs[3]{time,level,component,action,run_id,host,duration_ms,error}:",
		"daemon,daemon.start,",
		"worktree,worktree.acquire," + run.ID + ",worker1,35,",
		"rex,rex.open_window," + run.ID + ",worker1,120,exit status 1",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("daemon logs output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "logs", "--lines", "2", "--json")
	if code != 0 {
		t.Fatalf("daemon logs --json failed (%d): %s", code, out)
	}
	var daemonLogsPayload struct {
		LogPath string           `json:"log_path"`
		Entries []debuglog.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(out), &daemonLogsPayload); err != nil {
		t.Fatalf("unmarshal daemon logs json: %v\nout=%s", err, out)
	}
	if len(daemonLogsPayload.Entries) != 2 || daemonLogsPayload.Entries[0].Action != "worktree.acquire" || daemonLogsPayload.Entries[1].Action != "rex.open_window" {
		t.Fatalf("unexpected daemon logs json: %+v", daemonLogsPayload)
	}
}

func TestRunStartIdempotencyFlagsAndDeduplication(t *testing.T) {
	baseDir, err := os.MkdirTemp("/tmp", "disp-cli-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(baseDir)
	})
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "start", "--help")
	if code != 0 {
		t.Fatalf("run start --help failed (%d): %s", code, out)
	}
	for _, want := range []string{"--idempotency-key", "--force"} {
		if !strings.Contains(out, want) {
			t.Errorf("run start --help missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "310",
		"--harness", "claude",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("first no-daemon start failed (%d): %s", code, out)
	}
	var run1 model.Run
	if err := json.Unmarshal([]byte(out), &run1); err != nil {
		t.Fatalf("unmarshal run1: %v", err)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "310",
		"--harness", "claude",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("duplicate no-daemon start failed (%d): %s", code, out)
	}
	var run1Dup model.Run
	if err := json.Unmarshal([]byte(out), &run1Dup); err != nil {
		t.Fatalf("unmarshal run1Dup: %v", err)
	}
	if run1Dup.ID != run1.ID {
		t.Fatalf("expected duplicate --no-daemon start to return %s, got %s", run1.ID, run1Dup.ID)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "310",
		"--harness", "claude",
		"--force",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("forced no-daemon start failed (%d): %s", code, out)
	}
	var run1Forced model.Run
	if err := json.Unmarshal([]byte(out), &run1Forced); err != nil {
		t.Fatalf("unmarshal run1Forced: %v", err)
	}
	if run1Forced.ID == run1.ID {
		t.Fatalf("expected --force to create a distinct run, got same id %s", run1Forced.ID)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "311",
		"--harness", "claude",
		"--idempotency-key", "cli-idem-311",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("keyed no-daemon start failed (%d): %s", code, out)
	}
	var keyedRun model.Run
	if err := json.Unmarshal([]byte(out), &keyedRun); err != nil {
		t.Fatalf("unmarshal keyedRun: %v", err)
	}
	if keyedRun.IdempotencyKey != "cli-idem-311" {
		t.Fatalf("expected idempotency_key=cli-idem-311, got %q", keyedRun.IdempotencyKey)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "cancel", keyedRun.ID)
	if code != 0 {
		t.Fatalf("cancel keyed run failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "311",
		"--harness", "claude",
		"--idempotency-key", "cli-idem-311",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("keyed retry after cancel failed (%d): %s", code, out)
	}
	var keyedRetry model.Run
	if err := json.Unmarshal([]byte(out), &keyedRetry); err != nil {
		t.Fatalf("unmarshal keyedRetry: %v", err)
	}
	if keyedRetry.ID != keyedRun.ID || keyedRetry.Status != model.RunCancelled {
		t.Fatalf("expected keyed retry to return original cancelled run %s, got %+v", keyedRun.ID, keyedRetry)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("in-process daemon did not start listening")
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "312",
		"--harness", "claude",
		"--idempotency-key", "ipc-idem-312",
		"--json",
	)
	if code != 0 {
		t.Fatalf("ipc keyed start failed (%d): %s", code, out)
	}
	var ipcRun1 model.Run
	if err := json.Unmarshal([]byte(out), &ipcRun1); err != nil {
		t.Fatalf("unmarshal ipcRun1: %v", err)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "312",
		"--harness", "claude",
		"--idempotency-key", "ipc-idem-312",
		"--json",
	)
	if code != 0 {
		t.Fatalf("ipc keyed retry failed (%d): %s", code, out)
	}
	var ipcRun2 model.Run
	if err := json.Unmarshal([]byte(out), &ipcRun2); err != nil {
		t.Fatalf("unmarshal ipcRun2: %v", err)
	}
	if ipcRun2.ID != ipcRun1.ID {
		t.Fatalf("expected IPC keyed retry to return %s, got %s", ipcRun1.ID, ipcRun2.ID)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "daemon", "stop")
	if code != 0 {
		t.Fatalf("daemon stop failed (%d): %s", code, out)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for daemon stop")
	}
}
