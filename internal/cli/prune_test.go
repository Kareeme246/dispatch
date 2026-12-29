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
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func startTestDaemon(t *testing.T, cfg *config.Config, st *store.Store, runner execx.Runner) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.New(cfg, st, runner).Start(ctx) }()
	client := ipc.NewClient(cfg.SocketPath())
	for !client.Ping(ctx) {
		select {
		case err := <-done:
			stop()
			t.Fatalf("daemon did not start: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("daemon stopped with %v", err)
		}
	})
}

func shortBaseDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "disp-c-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestPruneCLIDryRunApplyAndFlagValidation(t *testing.T) {
	baseDir := shortBaseDir(t)
	cfg, err := config.Load(baseDir)
	if err != nil {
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

	old := time.Now().UTC().Add(-10 * 24 * time.Hour)
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-old-cli",
		Project:      "app",
		Source:       "github",
		IssueID:      "99",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunFinished,
		CreatedAt:    old,
	})
	if err != nil {
		t.Fatal(err)
	}
	run.FinishedAt = &old
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "prompt.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "treehouse" && len(args) > 0 && args[0] == "prune" {
			if strings.Contains(strings.Join(args, " "), "--yes") {
				return []byte("🌳 Pruned 1 stale worktree across 2 pools and reclaimed 128 MiB.\n"), nil, nil
			}
			return []byte("🌳 Dry run: would prune 1 stale worktree across 2 pools and reclaim 128 MiB.\n"), nil, nil
		}
		return nil, nil, nil
	}

	if code, out, _ := runCLI(t, baseDir, runner, nil, "prune"); code == 0 || !strings.Contains(out, "daemon is not running") {
		t.Fatalf("prune must go through the daemon, got code=%d out=%q", code, out)
	}
	startTestDaemon(t, cfg, st, runner)

	code, out, errOut := runCLI(t, baseDir, runner, nil, "prune", "--all", "--older-than", "7d")
	if code != 2 || !strings.Contains(out+errOut, "cannot combine --all with --older-than") {
		t.Fatalf("expected usage error for --all + --older-than, got code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "prune", "--older-than", "bogus")
	if code != 2 || !strings.Contains(out+errOut, "invalid --older-than") {
		t.Fatalf("expected usage error for invalid --older-than, got code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "prune", "--force", "--save-progress")
	if code != 2 || !strings.Contains(out+errOut, "cannot combine --force with --save-progress") {
		t.Fatalf("expected usage error for prune --force --save-progress, got code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "close", "run-old-cli", "--force", "--save-progress")
	if code != 2 || !strings.Contains(out+errOut, "cannot combine --force with --save-progress") {
		t.Fatalf("expected usage error for run close --force --save-progress, got code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "prune")
	if code != 0 {
		t.Fatalf("dispatch prune dry-run failed (%d): %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "dry_run") || !strings.Contains(out, "run-old-cli") || !strings.Contains(out, "dispatch prune --yes") {
		t.Fatalf("expected dry-run preview with apply hint, got:\n%s", out)
	}
	if _, err := st.GetRun("run-old-cli"); err != nil {
		t.Fatalf("dry-run should not delete run-old-cli: %v", err)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "prune", "--yes", "--json")
	if code != 0 {
		t.Fatalf("dispatch prune --yes --json failed (%d): %s %s", code, out, errOut)
	}
	var res ipc.PruneResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal prune json: %v\n%s", err, out)
	}
	if res.DryRun || len(res.Runs) != 1 || res.Runs[0].ID != "run-old-cli" {
		t.Fatalf("unexpected prune json result: %+v", res)
	}
	if _, err := st.GetRun("run-old-cli"); err == nil {
		t.Fatal("expected run-old-cli deleted after --yes")
	}
}

func TestRunInspectOmitsCleanupHintForActiveAndQueuedRuns(t *testing.T) {
	baseDir := t.TempDir()
	cfg, err := config.Load(baseDir)
	if err != nil {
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

	cases := []struct {
		id       string
		status   model.RunStatus
		wantHint bool
	}{
		{id: "run-working-hint", status: model.RunWorking, wantHint: false},
		{id: "run-disc-hint", status: model.RunDisconnected, wantHint: false},
		{id: "run-queued-hint", status: model.RunQueued, wantHint: false},
		{id: "run-parked-hint", status: model.RunParked, wantHint: true},
		{id: "run-failed-hint", status: model.RunFailed, wantHint: true},
	}

	for _, tc := range cases {
		if _, err := st.CreateRun(model.Run{
			Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
			ID:           tc.id,
			Project:      "app",
			Source:       "github",
			IssueID:      "42",
			Task:         model.TaskImplement,
			Harness:      "claude",
			AssignedHost: "local",
			Status:       tc.status,
			WorktreePath: "/tmp/wt-" + tc.id,
		}); err != nil {
			t.Fatal(err)
		}
	}

	runner := newFakeRunner()
	for _, tc := range cases {
		code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "inspect", tc.id)
		if code != 0 {
			t.Fatalf("inspect %s failed (%d): %s %s", tc.id, code, out, errOut)
		}
		hasHint := strings.Contains(out, "dispatch run cleanup "+tc.id)
		if hasHint != tc.wantHint {
			t.Fatalf("status=%s: hasCleanupHint=%v want=%v\n%s", tc.status, hasHint, tc.wantHint, out)
		}
	}
}
