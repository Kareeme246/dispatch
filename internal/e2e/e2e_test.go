package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testBuildVersion = "0.1.0-e2e"

var (
	buildOnce     sync.Once
	builtBinDir   string
	builtBinPath  string
	builtBinError error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinDir != "" {
		_ = os.RemoveAll(builtBinDir)
	}
	os.Exit(code)
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod in %s: %v", root, err)
	}
	return root
}

func buildDispatchBinary(t *testing.T) string {
	t.Helper()
	root := repoRootDir(t)
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "dispatch-e2e-bin-*")
		if err != nil {
			builtBinError = err
			return
		}
		builtBinDir = dir
		binPath := filepath.Join(dir, "dispatch")
		cmd := exec.Command(
			"go", "build",
			"-ldflags", "-X main.version="+testBuildVersion,
			"-o", binPath,
			"github.com/Kareeme246/dispatch/cmd/dispatch",
		)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			builtBinError = fmt.Errorf("go build failed: %w\n%s", err, string(out))
			return
		}
		builtBinPath = binPath
	})
	if builtBinError != nil {
		t.Fatalf("build dispatch binary: %v", builtBinError)
	}
	return builtBinPath
}

type e2eEnv struct {
	t            *testing.T
	binPath      string
	rootDir      string
	homeDir      string
	dispatchHome string
	repoDir      string
	worktreeDir  string
	fakeBinDir   string
	logDir       string
	env          []string
}

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()
	binPath := buildDispatchBinary(t)

	rootDir, err := os.MkdirTemp("/tmp", "dsp-e2e-*")
	if err != nil {
		rootDir = t.TempDir()
	} else {
		t.Cleanup(func() {
			_ = os.RemoveAll(rootDir)
		})
	}

	homeDir := filepath.Join(rootDir, "home")
	dispatchHome := filepath.Join(rootDir, "dh")
	repoDir := filepath.Join(rootDir, "repos", "demo-app")
	worktreeDir := filepath.Join(rootDir, "wt", "demo-app-1")
	fakeBinDir := filepath.Join(rootDir, "bin")
	logDir := filepath.Join(rootDir, "logs")

	for _, dir := range []string{
		filepath.Join(homeDir, ".claude-work"),
		dispatchHome,
		repoDir,
		fakeBinDir,
		logDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("find git in PATH: %v", err)
	}
	if err := os.Symlink(gitPath, filepath.Join(fakeBinDir, "git")); err != nil {
		t.Fatalf("symlink git: %v", err)
	}

	writeFakeScripts(t, fakeBinDir, logDir, worktreeDir)

	controlledPath := fakeBinDir + ":/usr/bin:/bin"
	env := []string{
		"HOME=" + homeDir,
		"DISPATCH_HOME=" + dispatchHome,
		"PATH=" + controlledPath,
		"TMPDIR=" + rootDir,
		"TERM=dumb",
	}

	e := &e2eEnv{
		t:            t,
		binPath:      binPath,
		rootDir:      rootDir,
		homeDir:      homeDir,
		dispatchHome: dispatchHome,
		repoDir:      repoDir,
		worktreeDir:  worktreeDir,
		fakeBinDir:   fakeBinDir,
		logDir:       logDir,
		env:          env,
	}

	e.runGit(repoDir, "init")
	e.runGit(repoDir, "remote", "add", "origin", "https://github.com/acme/demo-app.git")

	return e
}

func writeFakeScripts(t *testing.T, fakeBinDir, logDir, worktreeDir string) {
	t.Helper()

	rexScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
while [ $# -gt 0 ]; do
  case "$1" in
    -S|-C) shift 2 ;;
    *) break ;;
  esac
done
case "$1" in
  whoami)
    printf '{"session_id":"sess-main","window_id":"win-main","block_id":"blk-main","host_id":"local"}\n'
    ;;
  hosts)
    if [ "$2" = "add" ]; then
      printf '{"added":true,"label":"%%s"}\n' "$3"
    else
      printf '{"hosts":[]}\n'
    fi
    ;;
  ls)
    printf '{"sessions":[]}\n'
    ;;
  new)
    printf '{"session_id":"sess-demo-1"}\n'
    ;;
  window)
    printf '{"window_id":"win-demo-1","block_ids":["blk-demo-1"]}\n'
    ;;
  block)
    case "$*" in
      *program_status*)
        printf '{"records":[{"state":"working","app":"claude","msg":"implementing issue 42","updated_at":"2026-12-14T00:00:00Z"}]}\n'
        ;;
      *process*)
        printf '{"running":true,"foreground":{"name":"claude"}}\n'
        ;;
      *inspect*)
        printf '{"block_id":"blk-demo-1","exists":true}\n'
        ;;
      *)
        printf '{}\n'
        ;;
    esac
    ;;
  capture)
    printf 'claude agent working on issue 42\n'
    ;;
  client)
    printf '{"clients":[{"client_id":"cli-1","connection_state":"connected","info":{"kind":"app","name":"rex-ui"}}]}\n'
    ;;
  events)
    exit 0
    ;;
  *)
    printf '{}\n'
    ;;
esac
`, shellSingleQuote(filepath.Join(logDir, "rex.log")))

	treehouseScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
sub="$1"
shift
case "$sub" in
  get)
    branch="dispatch/default"
    while [ $# -gt 0 ]; do
      if [ "$1" = "-b" ] && [ $# -ge 2 ]; then
        branch="$2"
        shift 2
      else
        shift
      fi
    done
    mkdir -p %s
    printf '{"path":%s,"slot":"slot-1","branch":"%%s"}\n' "$branch"
    ;;
  return)
    printf '{"returned":true}\n'
    ;;
  *)
    printf '{}\n'
    ;;
esac
`, shellSingleQuote(filepath.Join(logDir, "treehouse.log")), shellSingleQuote(worktreeDir), jsonStringForShell(worktreeDir))

	ghAxiScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
if [ "$1" = "issue" ] && [ "$2" = "list" ]; then
  cat <<'EOF'
count: 2 of 2 total
issues[2]{number,title,state,author,created}:
  42,"Add dark mode, with theme toggle",open,alice,2h ago
  43,Fix scheduler race condition,open,bob,1d ago
help[1]:
  Run `+"`gh-axi issue view <number>`"+`
EOF
  exit 0
fi
if [ "$1" = "issue" ] && [ "$2" = "view" ]; then
  cat <<'EOF'
issue:
  number: 42
  title: "Add dark mode, with theme toggle"
  state: open
  author: alice
  created: 2h ago
  type: feature
  labels[2]:
    - ui
    - priority:high
  body: "Implement dark mode support across the dashboard and persist user preference."
comments[1]{author,created,body}:
  bob,1h ago,"Make sure contrast meets WCAG AA."
help[1]:
  Run `+"`gh-axi issue comment 42`"+`
EOF
  exit 0
fi
printf 'ok: true\n'
`, shellSingleQuote(filepath.Join(logDir, "gh-axi.log")))

	monitorMarker := filepath.Join(logDir, "monitor-worker1")
	resourceMonitorScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
if [ "$1" = "add" ]; then
  printf '%%s\n' "$2" > %s
  printf '{"added":"%%s"}\n' "$2"
  exit 0
fi
if [ -f %s ]; then
  cat <<'EOF'
{"header":"ok","generatedAt":"2026-12-14T00:00:00Z","local":{"host":"local","alias":"local","is_local":true,"verdict":"free","cpuPct":12,"memPct":30,"cores":8,"diskFreeGB":120,"reason":"plenty of headroom"},"hosts":[{"host":"worker1.local","alias":"worker1","verdict":"busy","cpuPct":78,"memPct":72,"cores":16,"diskFreeGB":200,"reason":"busy worker"}],"summary":"1 free, 1 busy"}
EOF
else
  cat <<'EOF'
{"header":"ok","generatedAt":"2026-12-14T00:00:00Z","local":{"host":"local","alias":"local","is_local":true,"verdict":"free","cpuPct":12,"memPct":30,"cores":8,"diskFreeGB":120,"reason":"plenty of headroom"},"hosts":[],"summary":"1 free"}
EOF
fi
`, shellSingleQuote(filepath.Join(logDir, "resource-monitor-axi.log")), shellSingleQuote(monitorMarker), shellSingleQuote(monitorMarker))

	claudeScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
printf 'claude-fake 1.0.0\n'
`, shellSingleQuote(filepath.Join(logDir, "claude.log")))

	sshScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %s
printf 'ok\ntreehouse=1\nrex=1\ngh-axi=1\nlavish-axi=1\nno-mistakes=1\nclaude=1\nclaude-work=1\n'
`, shellSingleQuote(filepath.Join(logDir, "ssh.log")))

	scripts := map[string]string{
		"rex":                  rexScript,
		"treehouse":            treehouseScript,
		"gh-axi":               ghAxiScript,
		"resource-monitor-axi": resourceMonitorScript,
		"claude":               claudeScript,
		"ssh":                  sshScript,
	}

	for name, body := range scripts {
		p := filepath.Join(fakeBinDir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatalf("write fake script %s: %v", name, err)
		}
	}
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func jsonStringForShell(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (e *e2eEnv) runGit(dir string, args ...string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = e.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func (e *e2eEnv) run(args ...string) (string, string, int) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.binPath, args...)
	cmd.Env = e.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			e.t.Fatalf("exec dispatch %v failed: %v", args, err)
		}
	}
	return stdout.String(), stderr.String(), code
}

func (e *e2eEnv) mustRun(args ...string) string {
	e.t.Helper()
	stdout, stderr, code := e.run(args...)
	if code != 0 {
		e.t.Fatalf("dispatch %v exited with %d\nstdout:\n%s\nstderr:\n%s", args, code, stdout, stderr)
	}
	return stdout
}

func (e *e2eEnv) mustRunJSON(dst any, args ...string) {
	e.t.Helper()
	stdout := e.mustRun(args...)
	if err := json.Unmarshal([]byte(stdout), dst); err != nil {
		e.t.Fatalf("decode json for dispatch %v: %v\nraw:\n%s", args, err, stdout)
	}
}

func (e *e2eEnv) readToolLog(tool string) string {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.logDir, tool+".log"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		e.t.Fatalf("read %s log: %v", tool, err)
	}
	return string(raw)
}

func (e *e2eEnv) readDaemonLog() string {
	raw, err := os.ReadFile(filepath.Join(e.dispatchHome, "daemon.log"))
	if err != nil {
		return ""
	}
	return string(raw)
}

type versionResp struct {
	Version string `json:"version"`
	Bin     string `json:"bin"`
}

type doctorTool struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Required bool   `json:"required"`
	Path     string `json:"path"`
}

type harnessInfo struct {
	Name         string            `json:"name"`
	Adapter      string            `json:"adapter"`
	Binary       string            `json:"binary"`
	Installed    bool              `json:"installed"`
	Enabled      bool              `json:"enabled"`
	AutoDetected bool              `json:"auto_detected"`
	DefaultModel string            `json:"default_model"`
	Env          map[string]string `json:"env"`
}

type doctorResp struct {
	OK        bool          `json:"ok"`
	Host      string        `json:"host"`
	Role      string        `json:"role"`
	Reachable bool          `json:"reachable"`
	Tools     []doctorTool  `json:"tools"`
	Harnesses []harnessInfo `json:"harnesses"`
}

type toolStatusResp struct {
	Name      string `json:"name"`
	Required  bool   `json:"required"`
	Installed bool   `json:"installed"`
	Path      string `json:"path"`
}

type daemonStatusResp struct {
	Running    bool   `json:"running"`
	PID        int    `json:"pid"`
	SocketPath string `json:"socket_path"`
	ActiveRuns int    `json:"active_runs"`
	QueuedRuns int    `json:"queued_runs"`
}

type runResp struct {
	ID             string `json:"id"`
	Project        string `json:"project"`
	Source         string `json:"source"`
	IssueID        string `json:"issue_id"`
	IssueTitle     string `json:"issue_title"`
	Task           string `json:"task"`
	DesignHook     string `json:"design_hook"`
	Harness        string `json:"harness"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	Subagents      string `json:"subagents"`
	RequestedHost  string `json:"requested_host"`
	AssignedHost   string `json:"assigned_host"`
	Priority       string `json:"priority"`
	DeliveryMethod string `json:"delivery_method"`
	Status         string `json:"status"`
	StatusMsg      string `json:"status_msg"`
	ErrorMsg       string `json:"error_msg"`
	Branch         string `json:"branch"`
	WorktreePath   string `json:"worktree_path"`
	RexHost        string `json:"rex_host"`
	RexSessionID   string `json:"rex_session_id"`
	RexWindowID    string `json:"rex_window_id"`
	RexBlockID     string `json:"rex_block_id"`
	RunDir         string `json:"run_dir"`
	ArtifactDir    string `json:"artifact_dir"`
}

type runEventResp struct {
	RunID   string `json:"run_id"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Source  string `json:"source"`
}

type runInspectResp struct {
	Run    runResp        `json:"run"`
	Events []runEventResp `json:"events"`
}

func TestEndToEndWorkflow(t *testing.T) {
	env := newE2EEnv(t)

	var ver versionResp
	env.mustRunJSON(&ver, "version", "--json")
	if ver.Version != testBuildVersion {
		t.Fatalf("version = %q, want %q", ver.Version, testBuildVersion)
	}
	if ver.Bin == "" {
		t.Fatalf("expected non-empty bin path in version output")
	}

	for _, args := range [][]string{{"--headless"}, {"status"}} {
		out := env.mustRun(args...)
		for _, want := range []string{"bin:", "description:", "daemon:", "projects[", "hosts[", "help["} {
			if !strings.Contains(out, want) {
				t.Fatalf("dispatch %v output missing %q\noutput:\n%s", args, want, out)
			}
		}
	}

	var doc doctorResp
	env.mustRunJSON(&doc, "doctor", "--json")
	if !doc.OK {
		t.Fatalf("expected doctor ok=true, got false: %+v", doc)
	}
	doctorToolByName := make(map[string]doctorTool, len(doc.Tools))
	for _, dt := range doc.Tools {
		doctorToolByName[dt.Name] = dt
	}
	for _, name := range []string{"rex", "treehouse", "gh-axi", "resource-monitor-axi"} {
		dt, ok := doctorToolByName[name]
		if !ok || dt.Status != "ok" {
			t.Fatalf("doctor tool %q = %+v (found=%v), want status ok", name, dt, ok)
		}
	}

	var toolList []toolStatusResp
	env.mustRunJSON(&toolList, "tools", "ls", "--json")
	toolByName := make(map[string]toolStatusResp, len(toolList))
	for _, ts := range toolList {
		toolByName[ts.Name] = ts
	}
	for _, name := range []string{"rex", "treehouse", "gh-axi", "resource-monitor-axi"} {
		ts, ok := toolByName[name]
		if !ok || !ts.Installed {
			t.Fatalf("tools ls %q = %+v (found=%v), want installed=true", name, ts, ok)
		}
		if !strings.HasPrefix(ts.Path, env.fakeBinDir) {
			t.Fatalf("tools ls %q path = %q, want prefix %q", name, ts.Path, env.fakeBinDir)
		}
	}

	harnessTOON := env.mustRun("harness", "ls")
	if !strings.Contains(harnessTOON, "harnesses[") || !strings.Contains(harnessTOON, "claude-work") {
		t.Fatalf("harness ls TOON missing claude-work:\n%s", harnessTOON)
	}
	workProfile := findHarnessJSON(t, env, "claude-work")
	if !workProfile.AutoDetected {
		t.Fatalf("expected claude-work auto_detected=true, got %+v", workProfile)
	}
	if !workProfile.Installed || !workProfile.Enabled {
		t.Fatalf("expected claude-work installed=true enabled=true, got %+v", workProfile)
	}
	wantWorkConfigDir := filepath.Join(env.homeDir, ".claude-work")
	if workProfile.Env["CLAUDE_CONFIG_DIR"] != wantWorkConfigDir {
		t.Fatalf("claude-work CLAUDE_CONFIG_DIR = %q, want %q", workProfile.Env["CLAUDE_CONFIG_DIR"], wantWorkConfigDir)
	}

	disableOut := env.mustRun("harness", "toggle", "claude-work", "--disable")
	if !strings.Contains(disableOut, "enabled: false") {
		t.Fatalf("expected disabled output, got:\n%s", disableOut)
	}
	if h := findHarnessJSON(t, env, "claude-work"); h.Enabled {
		t.Fatalf("expected claude-work enabled=false after --disable, got %+v", h)
	}

	enableOut := env.mustRun("harness", "toggle", "claude-work", "--enable")
	if !strings.Contains(enableOut, "enabled: true") {
		t.Fatalf("expected re-enabled output, got:\n%s", enableOut)
	}
	if h := findHarnessJSON(t, env, "claude-work"); !h.Enabled {
		t.Fatalf("expected claude-work enabled=true after --enable, got %+v", h)
	}

	addHarnessOut := env.mustRun(
		"harness", "add", "claude-extra",
		"--adapter", "claude",
		"--env", "CLAUDE_CONFIG_DIR=~/.claude-extra",
	)
	if !strings.Contains(addHarnessOut, "name: claude-extra") {
		t.Fatalf("unexpected harness add output:\n%s", addHarnessOut)
	}
	extraProfile := findHarnessJSON(t, env, "claude-extra")
	if extraProfile.Adapter != "claude" || !extraProfile.Enabled || extraProfile.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-extra" {
		t.Fatalf("unexpected persisted claude-extra profile: %+v", extraProfile)
	}

	projAddOut := env.mustRun("project", "add", env.repoDir)
	if !strings.Contains(projAddOut, "name: demo-app") || !strings.Contains(projAddOut, "repo: acme/demo-app") {
		t.Fatalf("unexpected project add output:\n%s", projAddOut)
	}
	projListOut := env.mustRun("project", "ls")
	if !strings.Contains(projListOut, "projects[") || !strings.Contains(projListOut, "demo-app") || !strings.Contains(projListOut, "acme/demo-app") {
		t.Fatalf("unexpected project ls output:\n%s", projListOut)
	}
	projInspectOut := env.mustRun("project", "inspect", "demo-app")
	if !strings.Contains(projInspectOut, "name: demo-app") || !strings.Contains(projInspectOut, "git_host: github.com") {
		t.Fatalf("unexpected project inspect output:\n%s", projInspectOut)
	}

	issueListOut := env.mustRun("issue", "ls", "--project", "demo-app")
	for _, want := range []string{"issues[", "42", "Add dark mode, with theme toggle", "43", "Fix scheduler race condition"} {
		if !strings.Contains(issueListOut, want) {
			t.Fatalf("issue ls output missing %q:\n%s", want, issueListOut)
		}
	}
	if !strings.Contains(env.readToolLog("gh-axi"), "issue list -R acme/demo-app") {
		t.Fatalf("expected gh-axi issue list invocation, log:\n%s", env.readToolLog("gh-axi"))
	}

	hostRegOut := env.mustRun("host", "register", "worker1", "ssh://worker1.local", "--add-monitor")
	if !strings.Contains(hostRegOut, "alias: worker1") || !strings.Contains(hostRegOut, "rex_registered: true") || !strings.Contains(hostRegOut, "monitor_added: true") {
		t.Fatalf("unexpected host register output:\n%s", hostRegOut)
	}
	hostListOut := env.mustRun("host", "ls")
	if !strings.Contains(hostListOut, "hosts[") || !strings.Contains(hostListOut, "local") || !strings.Contains(hostListOut, "worker1") {
		t.Fatalf("unexpected host ls output:\n%s", hostListOut)
	}
	if !strings.Contains(env.readToolLog("rex"), "hosts add worker1 ssh://worker1.local") {
		t.Fatalf("expected rex hosts add invocation, log:\n%s", env.readToolLog("rex"))
	}
	if !strings.Contains(env.readToolLog("resource-monitor-axi"), "add worker1.local") {
		t.Fatalf("expected resource-monitor-axi add invocation, log:\n%s", env.readToolLog("resource-monitor-axi"))
	}

	env.mustRun("daemon", "start")
	t.Cleanup(func() {
		_, _, _ = env.run("daemon", "stop")
	})

	var dStatus daemonStatusResp
	env.mustRunJSON(&dStatus, "daemon", "status", "--json")
	if !dStatus.Running || dStatus.PID <= 0 {
		t.Fatalf("expected daemon running=true with pid>0, got %+v\ndaemon.log:\n%s", dStatus, env.readDaemonLog())
	}

	var started runResp
	env.mustRunJSON(
		&started,
		"run", "start",
		"--project", "demo-app",
		"--issue", "github:42",
		"--task", "design+implement",
		"--design-hook", "lavish-axi",
		"--harness", "claude-work",
		"--effort", "high",
		"--subagents", "2-5",
		"--host", "auto",
		"--priority", "high",
		"--delivery", "adversarial",
		"--json",
	)
	if started.ID == "" {
		t.Fatalf("expected non-empty run ID, got %+v", started)
	}
	if started.Project != "demo-app" || started.IssueID != "42" || started.Task != "design+implement" ||
		started.DesignHook != "lavish-axi" || started.Harness != "claude-work" || started.Model != "" ||
		started.Effort != "high" || started.Subagents != "2-5" || started.Priority != "high" ||
		started.DeliveryMethod != "adversarial" {
		t.Fatalf("unexpected started run metadata: %+v", started)
	}
	if started.IssueTitle != "Add dark mode, with theme toggle" {
		t.Fatalf("expected issue title from gh-axi view, got %q", started.IssueTitle)
	}

	var inspected runInspectResp
	deadline := time.Now().Add(10 * time.Second)
	for {
		env.mustRunJSON(&inspected, "run", "inspect", started.ID, "--json")
		if inspected.Run.Status == "working" {
			break
		}
		if inspected.Run.Status == "failed" {
			t.Fatalf("run %s transitioned to failed: %s\ndaemon.log:\n%s", started.ID, inspected.Run.ErrorMsg, env.readDaemonLog())
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for run %s to reach working (last status=%q msg=%q)\ndaemon.log:\n%s",
				started.ID, inspected.Run.Status, inspected.Run.StatusMsg, env.readDaemonLog())
		}
		time.Sleep(100 * time.Millisecond)
	}

	if inspected.Run.AssignedHost != "local" {
		t.Fatalf("expected assigned_host=local, got %q", inspected.Run.AssignedHost)
	}
	if inspected.Run.WorktreePath != env.worktreeDir {
		t.Fatalf("expected worktree_path=%q, got %q", env.worktreeDir, inspected.Run.WorktreePath)
	}
	if inspected.Run.RexSessionID != "sess-demo-1" || inspected.Run.RexWindowID != "win-demo-1" || inspected.Run.RexBlockID != "blk-demo-1" {
		t.Fatalf("unexpected rex identifiers: session=%q window=%q block=%q",
			inspected.Run.RexSessionID, inspected.Run.RexWindowID, inspected.Run.RexBlockID)
	}

	runDir := filepath.Join(env.dispatchHome, "runs", "demo-app", started.ID)
	for _, fileName := range []string{"manifest.json", "system_prompt.md", "task_prompt.md", "events.jsonl"} {
		fullPath := filepath.Join(runDir, fileName)
		info, err := os.Stat(fullPath)
		if err != nil {
			t.Fatalf("expected %s to exist on disk: %v", fullPath, err)
		}
		if info.Size() == 0 {
			t.Fatalf("expected %s to be non-empty", fullPath)
		}
	}

	sysPromptBytes, err := os.ReadFile(filepath.Join(runDir, "system_prompt.md"))
	if err != nil {
		t.Fatalf("read system_prompt.md: %v", err)
	}
	if !strings.Contains(string(sysPromptBytes), "lavish-axi") || !strings.Contains(string(sysPromptBytes), "no-mistakes") {
		t.Fatalf("system_prompt.md missing expected hooks:\n%s", string(sysPromptBytes))
	}

	taskPromptBytes, err := os.ReadFile(filepath.Join(runDir, "task_prompt.md"))
	if err != nil {
		t.Fatalf("read task_prompt.md: %v", err)
	}
	if !strings.Contains(string(taskPromptBytes), "Add dark mode, with theme toggle") {
		t.Fatalf("task_prompt.md missing issue title:\n%s", string(taskPromptBytes))
	}

	rexLog := env.readToolLog("rex")
	for _, want := range []string{"new dispatch-demo-app", "window new", "CLAUDE_CONFIG_DIR", "--append-system-prompt-file", `PATH="$HOME/.local/bin:`} {
		if !strings.Contains(rexLog, want) {
			t.Fatalf("rex log missing %q:\n%s", want, rexLog)
		}
	}
	if strings.Contains(rexLog, "--model") {
		t.Fatalf("rex log should omit --model when not specified:\n%s", rexLog)
	}
	if !strings.Contains(env.readToolLog("treehouse"), "get --lease --json") {
		t.Fatalf("treehouse log missing lease get:\n%s", env.readToolLog("treehouse"))
	}

	env.mustRun("run", "cancel", started.ID)
	env.mustRun("run", "cleanup", started.ID)
	if !strings.Contains(env.readToolLog("treehouse"), "return "+env.worktreeDir) {
		t.Fatalf("treehouse log missing return invocation:\n%s", env.readToolLog("treehouse"))
	}
	var afterCleanup runInspectResp
	env.mustRunJSON(&afterCleanup, "run", "inspect", started.ID, "--json")
	if afterCleanup.Run.WorktreePath != "" {
		t.Fatalf("expected empty worktree_path after cleanup, got %q", afterCleanup.Run.WorktreePath)
	}

	env.mustRun("daemon", "stop")
	stopDeadline := time.Now().Add(5 * time.Second)
	for {
		env.mustRunJSON(&dStatus, "daemon", "status", "--json")
		if !dStatus.Running {
			break
		}
		if time.Now().After(stopDeadline) {
			t.Fatalf("timed out waiting for daemon to stop, status=%+v", dStatus)
		}
		time.Sleep(50 * time.Millisecond)
	}

	statePath := filepath.Join(env.dispatchHome, "state.json")
	if err := os.Remove(statePath); err != nil {
		t.Fatalf("remove state.json: %v", err)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected state.json to be deleted, stat err=%v", err)
	}

	var rebuiltRuns []runResp
	env.mustRunJSON(&rebuiltRuns, "run", "ls", "--history", "--json")
	foundRebuilt := false
	for _, r := range rebuiltRuns {
		if r.ID == started.ID {
			foundRebuilt = true
			if r.Project != "demo-app" || r.IssueID != "42" || r.Harness != "claude-work" {
				t.Fatalf("unexpected rebuilt run fields: %+v", r)
			}
		}
	}
	if !foundRebuilt {
		t.Fatalf("expected rebuilt run %s after deleting state.json, got %+v", started.ID, rebuiltRuns)
	}
}

func findHarnessJSON(t *testing.T, env *e2eEnv, name string) harnessInfo {
	t.Helper()
	var list []harnessInfo
	env.mustRunJSON(&list, "harness", "ls", "--json")
	for _, h := range list {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("harness %q not found in harness ls --json: %+v", name, list)
	return harnessInfo{}
}

func TestZeroCommentsAcrossRepo(t *testing.T) {
	root := repoRootDir(t)
	fset := token.NewFileSet()
	checked := 0

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		checked++
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		for _, group := range file.Comments {
			for _, c := range group.List {
				if strings.HasPrefix(c.Text, "//go:") {
					continue
				}
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				t.Fatalf("comment found in %s at line %d; comments are prohibited across Go files (compiler directives such as //go:embed are allowed)",
					rel, fset.Position(c.Pos()).Line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo %s: %v", root, err)
	}
	if checked == 0 {
		t.Fatalf("expected to inspect at least one .go file under %s", root)
	}
}
