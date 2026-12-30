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

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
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
		"--review",
		"--merge",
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

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "view", "github:42", "--project", "demo-app")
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
		"role: master",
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
				"tool:treehouse=/opt/homebrew/bin/treehouse", "tool:gh=/opt/homebrew/bin/gh",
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
		"role: host",
		"ssh: worker1.local",
		"reachable: true",
		"rex,ok,true,/opt/homebrew/bin/rex,",
		"treehouse,ok,true,/opt/homebrew/bin/treehouse,",
		"gh-axi,recommended_missing,false,",
		"lavish-axi,ok,false,/opt/homebrew/bin/lavish-axi,",
		"no-mistakes,optional_missing,false,",
		"resource-monitor-axi,master_only,false,",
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
	if !workerRep.OK || workerRep.Role != "host" || workerRep.Host != "worker1" || !workerRep.Reachable {
		t.Fatalf("unexpected worker report: %+v", workerRep)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--all")
	if code != 0 {
		t.Fatalf("doctor --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"hosts[2]{host,role,reachable,ok,missing_required,harnesses,error}:",
		"local,master,true,true,",
		"worker1,host,true,true,",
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
