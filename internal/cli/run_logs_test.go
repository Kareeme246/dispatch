package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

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
		Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "20261214-051000-github55-logs",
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
