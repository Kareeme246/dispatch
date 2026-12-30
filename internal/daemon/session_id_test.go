package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestDispatchAssignsDeterministicSessionIDAndResumesExactID(t *testing.T) {
	var (
		mu         sync.Mutex
		launchCmd  string
		resumedCmd string
		openCount  int
	)
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte(`{"path":"/tmp/wt-sid","branch":"dispatch/99-sid"}`), nil, nil
			}
		case "rex":
			if len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-sid","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				joined := strings.Join(args, " ")
				mu.Lock()
				openCount++
				n := openCount
				if n == 1 {
					launchCmd = joined
				} else {
					resumedCmd = joined
				}
				mu.Unlock()
				if n == 1 {
					return []byte(`{"window_id":"win-1","block_id":"blk-1"}`), nil, nil
				}
				return []byte(`{"window_id":"win-2","block_id":"blk-2"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	ctx := context.Background()
	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Source:  "github",
		IssueID: "99",
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("DispatchRun: %v", err)
	}
	if len(run.HarnessSessionID) != 36 || run.HarnessSessionID[14] != '4' {
		t.Fatalf("expected deterministic UUIDv4 assigned at dispatch, got %q", run.HarnessSessionID)
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("TickScheduler: %v", err)
	}
	mu.Lock()
	lc := launchCmd
	mu.Unlock()
	if !strings.Contains(lc, "--session-id '"+run.HarnessSessionID+"'") || !strings.Contains(lc, "DISPATCH_HARNESS_SESSION_ID='"+run.HarnessSessionID+"'") {
		t.Fatalf("expected launch command to pass --session-id and env, got:\n%s", lc)
	}

	got, _ := st.GetRun(run.ID)
	got.Status = model.RunParked
	got.RexBlockID = ""
	got.StopReason = model.StopReasonProcessCrashed
	_, _ = st.UpdateRun(got)

	resumed, err := d.ResumeRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.HarnessSessionID != run.HarnessSessionID {
		t.Fatalf("expected HarnessSessionID preserved on resume, got %q want %q", resumed.HarnessSessionID, run.HarnessSessionID)
	}
	mu.Lock()
	rc := resumedCmd
	mu.Unlock()
	if !strings.Contains(rc, "--resume '"+run.HarnessSessionID+"'") || strings.Contains(rc, "--continue") {
		t.Fatalf("expected deterministic --resume without --continue, got:\n%s", rc)
	}
}

func TestLegacyRunWithoutSessionIDUsesContinueFallback(t *testing.T) {
	var resumedCmd string
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-leg","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				resumedCmd = strings.Join(args, " ")
				return []byte(`{"window_id":"win-leg","block_id":"blk-leg"}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-legacy", model.RunParked)
	run.RexBlockID = ""
	run.Harness = "claude"
	run.HarnessSessionID = ""
	_, _ = st.UpdateRun(run)

	if _, err := d.ResumeRun(context.Background(), run.ID); err != nil {
		t.Fatalf("ResumeRun legacy: %v", err)
	}
	if !strings.Contains(resumedCmd, "--continue") || strings.Contains(resumedCmd, "--resume ") {
		t.Fatalf("expected legacy run without session ID to use --continue, got:\n%s", resumedCmd)
	}
}

func TestAgyLogDiscoveryDuringPollAndSuspend(t *testing.T) {
	var resumedCmd string
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-agy","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				resumedCmd = strings.Join(args, " ")
				return []byte(`{"window_id":"win-agy","block_id":"blk-agy-res"}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				return []byte(`{"records":[{"state":"working","app":"agy","msg":"editing"}]}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"running":true,"pid":4242}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-agy-disc", model.RunWorking)
	run.Harness = "agy"
	run.HarnessSessionID = ""
	_, _ = st.UpdateRun(run)

	wantConvID := "bb0e4a9e-4f83-4440-8ced-63e6c2f98e41"
	logContent := "I1223 11:19:06.805504 589 server.go:1552] Created conversation " + wantConvID + " (backend=BACKEND_TYPE_UNSPECIFIED)\n"
	if err := os.WriteFile(filepath.Join(run.RunDir, agyLogFileName), []byte(logContent), 0o644); err != nil {
		t.Fatalf("write agy.log: %v", err)
	}

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	if got.HarnessSessionID != wantConvID {
		t.Fatalf("expected PollStatuses to capture agy conversation ID %q, got %q", wantConvID, got.HarnessSessionID)
	}

	if _, err := d.SuspendRun(context.Background(), run.ID); err != nil {
		t.Fatalf("SuspendRun: %v", err)
	}
	if _, err := d.ResumeRun(context.Background(), run.ID); err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if !strings.Contains(resumedCmd, "--conversation '"+wantConvID+"'") || strings.Contains(resumedCmd, "--continue") {
		t.Fatalf("expected agy resume to target exact --conversation ID, got:\n%s", resumedCmd)
	}

	run2 := newLifecycleRun(t, st, "run-agy-suspend-capture", model.RunWorking)
	run2.Harness = "agy"
	run2.HarnessSessionID = ""
	_, _ = st.UpdateRun(run2)
	wantConvID2 := "3e676b9d-ce98-489d-b654-a713ec12e5c0"
	if err := os.WriteFile(filepath.Join(run2.RunDir, agyLogFileName), []byte("Streaming conversation "+wantConvID2+"\n"), 0o644); err != nil {
		t.Fatalf("write agy.log 2: %v", err)
	}
	suspended, err := d.SuspendRun(context.Background(), run2.ID)
	if err != nil {
		t.Fatalf("SuspendRun 2: %v", err)
	}
	if suspended.HarnessSessionID != wantConvID2 {
		t.Fatalf("expected SuspendRun to capture missing agy ID %q, got %q", wantConvID2, suspended.HarnessSessionID)
	}
}

func TestCodexLocalRolloutDiscoveryExcludesPriorSlotRuns(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	var resumedCmd string
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" {
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-cx","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				resumedCmd = strings.Join(args, " ")
				return []byte(`{"window_id":"win-cx","block_id":"blk-cx-res"}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				return []byte(`{"records":[{"state":"working","app":"codex","msg":"coding"}]}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				return []byte(`{"running":true,"pid":7777}`), nil, nil
			}
		}
		return nil, nil, nil
	})

	wtDir := t.TempDir()
	now := time.Now().UTC()
	started := now.Add(-1 * time.Minute)

	priorRun := newLifecycleRun(t, st, "run-codex-old", model.RunFinished)
	priorRun.Harness = "codex"
	priorRun.WorktreePath = wtDir
	priorRun.HarnessSessionID = "01a2567c-0000-7000-8000-000000000001"
	_, _ = st.UpdateRun(priorRun)

	curRun := newLifecycleRun(t, st, "run-codex-cur", model.RunWorking)
	curRun.Harness = "codex"
	curRun.WorktreePath = wtDir
	curRun.StartedAt = &started
	curRun.HarnessSessionID = ""
	_, _ = st.UpdateRun(curRun)

	sessDir := filepath.Join(codexHome, "sessions", "2026", "12", "23")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	priorRollout := `{"timestamp":"` + now.Format(time.RFC3339Nano) + `","type":"session_meta","payload":{"session_id":"01a2567c-0000-7000-8000-000000000001","cwd":"` + wtDir + `"}}` + "\n"
	curID := "01a2567c-ac5e-7142-be9e-e5c4755c2e08"
	curRollout := `{"timestamp":"` + now.Format(time.RFC3339Nano) + `","type":"session_meta","payload":{"session_id":"` + curID + `","cwd":"` + wtDir + `"}}` + "\n"
	otherDirRollout := `{"timestamp":"` + now.Add(5*time.Second).Format(time.RFC3339Nano) + `","type":"session_meta","payload":{"session_id":"01a2567c-9999-7999-8999-999999999999","cwd":"/tmp/somewhere-else"}}` + "\n"

	_ = os.WriteFile(filepath.Join(sessDir, "rollout-1-old.jsonl"), []byte(priorRollout), 0o644)
	_ = os.WriteFile(filepath.Join(sessDir, "rollout-2-cur.jsonl"), []byte(curRollout), 0o644)
	_ = os.WriteFile(filepath.Join(sessDir, "rollout-3-other.jsonl"), []byte(otherDirRollout), 0o644)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses codex: %v", err)
	}
	got, _ := st.GetRun(curRun.ID)
	if got.HarnessSessionID != curID {
		t.Fatalf("expected codex rollout discovery to capture %q (excluding prior run and other dir), got %q", curID, got.HarnessSessionID)
	}

	got.Status = model.RunParked
	got.RexBlockID = ""
	_, _ = st.UpdateRun(got)

	if _, err := d.ResumeRun(context.Background(), curRun.ID); err != nil {
		t.Fatalf("ResumeRun codex: %v", err)
	}
	if !strings.Contains(resumedCmd, "'codex' resume") || !strings.Contains(resumedCmd, "'"+curID+"'") || strings.Contains(resumedCmd, "--last") {
		t.Fatalf("expected codex deterministic resume by UUID without --last, got:\n%s", resumedCmd)
	}
}

func TestMatchAgySummaryRowsFiltersWorkspaceTimeAndExcluded(t *testing.T) {
	wt := "/Users/elgohr/.treehouse/dispatch-1f817b/1/dispatch"
	started := time.Date(2026, 12, 23, 17, 19, 0, 0, time.UTC)
	tsv := strings.Join([]string{
		"old-conv-id\t[\"file://" + wt + "\"]\t2026-12-21 20:43:37.000000+00:00",
		"assigned-conv-id\t[\"file://" + wt + "\"]\t2026-12-23 17:20:00.000000+00:00",
		"other-wt-id\t[\"file:///Users/elgohr/other\"]\t2026-12-23 17:25:00.000000+00:00",
		"target-conv-id\t[\"file://" + wt + "\"]\t2026-12-23 17:19:10.500000+00:00",
	}, "\n")

	got := matchAgySummaryRows(tsv, []string{wt}, started, map[string]bool{"assigned-conv-id": true})
	if got != "target-conv-id" {
		t.Fatalf("expected target-conv-id, got %q", got)
	}
}
