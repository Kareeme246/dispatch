package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestConfigRecoverySettings(t *testing.T) {
	baseDir := t.TempDir()
	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "config", "set", "recovery.disconnect_timeout", "3m")
	if code != 0 {
		t.Fatalf("config set disconnect_timeout failed (%d): %s %s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, baseDir, newFakeRunner(), nil, "config", "set", "recovery.wake_grace", "20s")
	if code != 0 {
		t.Fatalf("config set wake_grace failed (%d): %s %s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, newFakeRunner(), nil, "config", "show", "--json")
	if code != 0 {
		t.Fatalf("config show failed (%d): %s %s", code, out, errOut)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal config show: %v\n%s", err, out)
	}
	if got["recovery.disconnect_timeout"] != "3m0s" || got["recovery.wake_grace"] != "20s" {
		t.Fatalf("unexpected recovery config values: %+v", got)
	}

	code, _, _ = runCLI(t, baseDir, newFakeRunner(), nil, "config", "set", "recovery.disconnect_timeout", "bad")
	if code == 0 {
		t.Fatalf("expected invalid duration error")
	}
}

func TestRunResumeFlagValidation(t *testing.T) {
	baseDir := t.TempDir()
	if code, _, _ := runCLI(t, baseDir, newFakeRunner(), nil, "run", "resume"); code == 0 {
		t.Fatalf("expected usage error when no run-id or --all/--interrupted passed")
	}
	if code, _, _ := runCLI(t, baseDir, newFakeRunner(), nil, "run", "resume", "run-1", "--all"); code == 0 {
		t.Fatalf("expected usage error when combining run-id with --all")
	}
}

func TestRunWaitUnblocksOnEscalatedDisconnectedRun(t *testing.T) {
	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Add(-6 * time.Minute)
	_, err = st.CreateRun(model.Run{
		Sandbox:             model.RunSandbox{Provider: model.SandboxNone},
		ID:                  "run-disc-wait",
		Project:             "dispatch",
		Source:              "linear",
		IssueID:             "OFF-24",
		Task:                model.TaskImplement,
		Harness:             "claude",
		AssignedHost:        "pro16",
		Status:              model.RunDisconnected,
		StatusMsg:           "pro16 unreachable (6m)",
		DisconnectedAt:      &now,
		DisconnectEscalated: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "wait", "run-disc-wait", "--timeout", "2s", "--json")
	if code != 0 {
		t.Fatalf("run wait should unblock on escalated disconnected run (%d): %s %s", code, out, errOut)
	}
	var run model.Run
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("unmarshal run wait output: %v\n%s", err, out)
	}
	if run.Status != model.RunDisconnected || !run.DisconnectEscalated {
		t.Fatalf("unexpected run wait payload: %+v", run)
	}
}

func TestRunResumeAllOverLiveDaemon(t *testing.T) {
	baseDir, err := os.MkdirTemp("/tmp", "disp-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.UpsertProject(model.Project{Name: "app", LocalPath: baseDir}); err != nil {
		t.Fatal(err)
	}
	wtCrashed := t.TempDir()
	wtSuspended := t.TempDir()
	if _, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-crashed-cli",
		Project:      "app",
		Source:       "linear",
		IssueID:      "OFF-24",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunParked,
		StopReason:   model.StopReasonProcessCrashed,
		WorktreePath: wtCrashed,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRun(model.Run{
		Sandbox:          model.RunSandbox{Provider: model.SandboxNone},
		ID:               "run-suspended-cli",
		Project:          "app",
		Source:           "linear",
		IssueID:          "OFF-25",
		Task:             model.TaskImplement,
		Harness:          "claude",
		HarnessSessionID: "11111111-2222-4333-8444-555555555555",
		AssignedHost:     "local",
		Status:           model.RunParked,
		StopReason:       model.StopReasonUserSuspend,
		WorktreePath:     wtSuspended,
	}); err != nil {
		t.Fatal(err)
	}

	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-1","label":"dispatch-app"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				return []byte(`{"window_id":"win-res","block_id":"blk-res"}`), nil, nil
			}
		}
		return nil, nil, nil
	}

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- d.Start(ctx)
	}()
	defer func() {
		cancel()
		d.Stop()
		if err := <-done; err != nil {
			t.Errorf("daemon start returned error: %v", err)
		}
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for !client.Ping(context.Background()) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for test daemon")
		}
		time.Sleep(20 * time.Millisecond)
	}

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "resume", "--interrupted", "--json")
	if code != 0 {
		t.Fatalf("run resume --interrupted failed (%d): %s %s", code, out, errOut)
	}
	var res ipc.ResumeAllResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal resume --interrupted: %v\n%s", err, out)
	}
	if len(res.Resumed) != 1 || res.Resumed[0].ID != "run-crashed-cli" {
		t.Fatalf("expected only interrupted run resumed, got %+v", res)
	}

	code, inspectOut, errOut := runCLI(t, baseDir, runner, nil, "run", "inspect", "run-suspended-cli")
	if code != 0 || !strings.Contains(inspectOut, "user_suspend") || !strings.Contains(inspectOut, "11111111-2222-4333-8444-555555555555") {
		t.Fatalf("expected stop_reason and harness_session_id shown in inspect output (%d): %s %s", code, inspectOut, errOut)
	}
}
