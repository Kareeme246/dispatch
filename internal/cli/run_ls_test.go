package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func seedLifecycleRuns(t *testing.T) string {
	t.Helper()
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
	older := time.Now().Add(-48 * time.Hour).UTC()
	newer := time.Now().Add(-1 * time.Hour).UTC()
	runs := []model.Run{
		{ID: "run-working", Project: "app", IssueID: "1", Status: model.RunWorking, StatusMsg: "editing"},
		{ID: "run-parked", Project: "app", IssueID: "2", Status: model.RunParked, StatusMsg: "Rex terminal closed · worktree kept", WorktreePath: "/tmp/wt-2"},
		{ID: "run-old", Project: "app", IssueID: "3", Status: model.RunFinished, StatusMsg: "delivered: PR #9 merged", PRNumber: 9, PRState: "merged", FinishedAt: &older},
		{ID: "run-new", Project: "app", IssueID: "4", Status: model.RunCancelled, StatusMsg: "cancelled", FinishedAt: &newer},
	}
	for _, r := range runs {
		r.Sandbox.Provider = model.SandboxNone
		if _, err := st.CreateRun(r); err != nil {
			t.Fatal(err)
		}
	}
	return baseDir
}

func TestRunLsScopesLiveHistoryAndAll(t *testing.T) {
	baseDir := seedLifecycleRuns(t)
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "ls")
	if code != 0 {
		t.Fatalf("run ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "runs[2]{id,project,issue,host,status,msg,pr,created}") || !strings.Contains(out, "run-working") || !strings.Contains(out, "run-parked") || strings.Contains(out, "run-old") {
		t.Fatalf("expected only live runs by default:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "ls", "--history")
	if code != 0 {
		t.Fatalf("run ls --history failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "runs[2]{id,project,issue,host,status,msg,pr,finished}") || strings.Index(out, "run-new") > strings.Index(out, "run-old") || strings.Contains(out, "run-working") {
		t.Fatalf("expected past runs newest first:\n%s", out)
	}
	if !strings.Contains(out, "#9 merged") {
		t.Fatalf("expected the PR column filled:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "ls", "--all", "--fields", "id")
	if code != 0 || !strings.Contains(out, "runs[4]{id}") {
		t.Fatalf("expected every run with --all (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "ls", "--status", "parked")
	if code != 0 || !strings.Contains(out, "runs[1]") || !strings.Contains(out, "Run 'dispatch run resume run-parked'") {
		t.Fatalf("expected the parked run with a resume hint (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "ls", "--status", "bogus")
	if code == 0 || !strings.Contains(out, "parked") {
		t.Fatalf("expected an invalid status error listing parked (%d):\n%s", code, out)
	}
}

func TestRunWaitReturnsWhenRunNeedsAttention(t *testing.T) {
	baseDir := seedLifecycleRuns(t)
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "wait", "run-parked")
	if code != 0 || !strings.Contains(out, "status: parked") || !strings.Contains(out, "dispatch run resume run-parked") {
		t.Fatalf("expected wait to return at once for a parked run (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "wait", "run-working", "--timeout", "50ms", "--interval", "10ms")
	if code == 0 || !strings.Contains(out, "still working") || !strings.Contains(out, "dispatch run wait run-working") {
		t.Fatalf("expected a timeout with a hint to keep waiting (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "wait", "run-parked", "--until", "done", "--timeout", "30ms", "--interval", "10ms")
	if code == 0 || !strings.Contains(out, "still parked") {
		t.Fatalf("expected --until done to keep waiting on a parked run (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "wait", "run-old", "--until", "done", "--json")
	if code != 0 || !strings.Contains(out, `"status": "finished"`) {
		t.Fatalf("expected JSON for a finished run (%d):\n%s", code, out)
	}
}

func TestSkillShowPrintsGuide(t *testing.T) {
	code, out, _ := runCLI(t, t.TempDir(), newFakeRunner(), nil, "skill", "show")
	if code != 0 || !strings.HasPrefix(out, "# Dispatch") || !strings.Contains(out, "dispatch run start --project app --issue github:42 --host worker1") {
		t.Fatalf("expected the agent guide (%d):\n%s", code, out)
	}
}
