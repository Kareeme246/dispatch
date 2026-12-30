package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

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
		"--issue", "github:42",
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
		"--issue", "github:99",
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
		implRun.Subagents != model.SubagentsSmall || implRun.Context != "Split backend and frontend verification" ||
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
		{"run", "start", "--project", "demo-app", "--issue", "github:42", "--task", "invalid-task", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "github:42", "--priority", "urgent", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "github:42", "--subagents", "99", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "github:42", "--harness", "unknown-bot", "--no-daemon"},
		{"run", "start", "--project", "demo-app", "--issue", "github:42", "--bogus-flag", "1"},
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
		"--issue", "github:42",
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
		Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "20261211-120000-github42-prxy",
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
	wantArgs := []string{"-S", "worker1", "forward", "open", "--url-only", "-s", "sess-remote-1", "blk-remote-42"}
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
	wantTargetArgs := []string{"-S", "worker1", "forward", "open", "-s", "sess-remote-1", "4387"}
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
		Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "20261211-120000-github42-rsm1",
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
		"--issue", "github:310",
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
		"--issue", "github:310",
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
		"--issue", "github:310",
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
		"--issue", "github:311",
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
		"--issue", "github:311",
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
		"--issue", "github:312",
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
		"--issue", "github:312",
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
