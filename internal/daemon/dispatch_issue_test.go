package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestDispatchRunCreatesADispatchIssueFromADraft(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(string, string, []string) ([]byte, []byte, error) { return nil, nil, nil })
	ctx := context.Background()

	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:        "dispatch",
		NewIssue:       &model.IssueDraft{Title: " Bump lipgloss ", Body: "Fix the sidebar widths."},
		Task:           model.TaskImplement,
		Harness:        "claude",
		IdempotencyKey: "tui-123",
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if run.Source != model.SourceDispatch || run.IssueID != "D-1" || run.IssueTitle != "Bump lipgloss" {
		t.Fatalf("expected a run on dispatch issue D-1, got source=%q id=%q title=%q", run.Source, run.IssueID, run.IssueTitle)
	}
	issue, err := st.GetIssue("dispatch", "D-1")
	if err != nil || issue.State != model.IssueStateOpen || issue.Body != "Fix the sidebar widths." {
		t.Fatalf("expected an open stored issue, got %+v err=%v", issue, err)
	}
	prompt, err := os.ReadFile(filepath.Join(run.RunDir, "task_prompt.md"))
	if err != nil {
		t.Fatalf("read task prompt: %v", err)
	}
	for _, want := range []string{"D-1", "Bump lipgloss", "Fix the sidebar widths.", "dispatch"} {
		if !strings.Contains(string(prompt), want) {
			t.Fatalf("expected the task prompt to mention %q, got:\n%s", want, prompt)
		}
	}

	retry, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project:        "dispatch",
		NewIssue:       &model.IssueDraft{Title: "Bump lipgloss"},
		Task:           model.TaskImplement,
		Harness:        "claude",
		IdempotencyKey: "tui-123",
	})
	if err != nil || retry.ID != run.ID {
		t.Fatalf("expected a retry with the same idempotency key to return %s, got %s err=%v", run.ID, retry.ID, err)
	}
	if all, _ := st.ListIssues("dispatch", "all"); len(all) != 1 {
		t.Fatalf("expected the retry not to create a second issue, got %d", len(all))
	}

	again, err := d.DispatchRun(ctx, model.DispatchRequest{Project: "dispatch", Source: "dispatch", IssueID: "d-1", Task: model.TaskDesign, Harness: "claude"})
	if err != nil || again.IssueID != "D-1" || again.Source != model.SourceDispatch {
		t.Fatalf("expected D-1 to be re-dispatchable like any issue, got %+v err=%v", again, err)
	}
}

func TestDispatchRunRejectsBadIssueInput(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(string, string, []string) ([]byte, []byte, error) { return nil, nil, nil })
	ctx := context.Background()
	cases := map[string]model.DispatchRequest{
		"neither":     {Project: "dispatch", Harness: "claude"},
		"both":        {Project: "dispatch", IssueID: "42", NewIssue: &model.IssueDraft{Title: "x"}, Harness: "claude"},
		"both list":   {Project: "dispatch", Issues: []model.RunIssue{{Source: "github", ID: "42"}}, NewIssue: &model.IssueDraft{Title: "x"}, Harness: "claude"},
		"no title":    {Project: "dispatch", NewIssue: &model.IssueDraft{Body: "only a body"}, Harness: "claude"},
		"bad harness": {Project: "dispatch", NewIssue: &model.IssueDraft{Title: "x"}, Harness: "nope"},
	}
	for name, req := range cases {
		if _, err := d.DispatchRun(ctx, req); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	if all, _ := st.ListIssues("dispatch", "all"); len(all) != 0 {
		t.Fatalf("expected rejected requests to leave no orphan issues, got %d", len(all))
	}
}

func newDispatchIssueRun(t *testing.T, st *store.Store, id string, status model.RunStatus) model.Run {
	t.Helper()
	issue, err := st.CreateIssue("dispatch", model.IssueDraft{Title: "Bump lipgloss"}, "")
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	run := newLifecycleRun(t, st, id, status)
	run.Source = model.SourceDispatch
	run.IssueID = issue.ID
	run, err = st.UpdateRun(run)
	if err != nil {
		t.Fatalf("update run: %v", err)
	}
	return run
}

func TestMergedDispatchRunClosesItsIssue(t *testing.T) {
	world := &lifecycleWorld{prs: mergedPR, worktree: cleanWorktree}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newDispatchIssueRun(t, st, "run-dispatch-merged", model.RunParked)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	issue, _ := st.GetIssue("dispatch", run.IssueID)
	if got.Status != model.RunFinished || !issue.Closed() {
		t.Fatalf("expected the run finished and its dispatch issue closed, got status=%s issue=%s", got.Status, issue.State)
	}
}

func TestFinishAndCloseOfAMergedRunCloseItsDispatchIssues(t *testing.T) {
	end := map[string]func(d *Daemon, id string) error{
		"finish": func(d *Daemon, id string) error {
			res, err := d.FinishRun(context.Background(), ipc.FinishRunParams{ID: id})
			if err == nil && !res.Closed {
				return errors.New(res.Reason)
			}
			return err
		},
		"close": func(d *Daemon, id string) error {
			_, err := d.CloseRun(context.Background(), id, false)
			return err
		},
	}
	for name, act := range end {
		t.Run(name, func(t *testing.T) {
			world := &lifecycleWorld{prs: mergedPR, worktree: cleanWorktree, blockAlive: true, program: "idle"}
			_, st, _, d := setupTestEnv(t, world.run)
			run := newDispatchIssueRun(t, st, "run-dispatch-"+name, model.RunIdle)
			extra, err := st.CreateIssue("dispatch", model.IssueDraft{Title: "Second"}, "")
			if err != nil {
				t.Fatalf("create issue: %v", err)
			}
			run.Issues = []model.RunIssue{{Source: "github", ID: "42"}, {Source: "dispatch", ID: run.IssueID}, {Source: "dispatch", ID: extra.ID}}
			if _, err := st.UpdateRun(run); err != nil {
				t.Fatalf("update run: %v", err)
			}
			if err := act(d, run.ID); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if open, _ := st.ListIssues("dispatch", "open"); len(open) != 0 {
				t.Fatalf("expected every dispatch issue of the merged run closed, still open: %+v", open)
			}
		})
	}
}

func TestConcurrentDraftRetriesCreateOneIssue(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(string, string, []string) ([]byte, []byte, error) { return nil, nil, nil })
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := d.DispatchRun(context.Background(), model.DispatchRequest{
				Project: "dispatch", NewIssue: &model.IssueDraft{Title: "Once"}, Harness: "claude", IdempotencyKey: "same",
			}); err != nil {
				t.Errorf("dispatch: %v", err)
			}
		})
	}
	wg.Wait()
	if all, _ := st.ListIssues("dispatch", "all"); len(all) != 1 {
		t.Fatalf("expected one issue for one idempotency key, got %d", len(all))
	}
}

func TestClosingADispatchIssueFinishesARunWithoutAPR(t *testing.T) {
	world := &lifecycleWorld{prs: "[]", worktree: "head=abc123\ndirty=0\nunpushed=0\n"}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newDispatchIssueRun(t, st, "run-dispatch-closed", model.RunParked)

	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunParked {
		t.Fatalf("expected an open dispatch issue to keep the run waiting, got %s", got.Status)
	}

	if _, err := st.SetIssueState("dispatch", run.IssueID, model.IssueStateClosed); err != nil {
		t.Fatalf("close issue: %v", err)
	}
	if err := d.SweepDelivery(context.Background()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunFinished || got.StatusMsg != "delivered: issue closed" {
		t.Fatalf("expected a closed dispatch issue to finish the run, got status=%s msg=%q", got.Status, got.StatusMsg)
	}
}

func TestReportedFinishWithoutMergeKeepsDispatchIssueOpen(t *testing.T) {
	world := &lifecycleWorld{prs: "[]", worktree: "head=abc123\ndirty=0\nunpushed=0\n", blockAlive: true, program: "finished"}
	_, st, _, d := setupTestEnv(t, world.run)
	run := newDispatchIssueRun(t, st, "run-dispatch-design", model.RunWorking)

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	got, _ := st.GetRun(run.ID)
	issue, _ := st.GetIssue("dispatch", run.IssueID)
	if got.Status != model.RunFinished || issue.Closed() {
		t.Fatalf("expected a finished design-style run to leave its issue open for follow-up work, got status=%s issue=%s", got.Status, issue.State)
	}
}

func TestDispatchRunRefusesAnIssueWithoutASource(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(string, string, []string) ([]byte, []byte, error) { return nil, nil, nil })
	for name, req := range map[string]model.DispatchRequest{
		"single": {Project: "dispatch", IssueID: "42", Harness: "claude"},
		"list":   {Project: "dispatch", Harness: "claude", Issues: []model.RunIssue{{Source: "github", ID: "7"}, {ID: "ENG-7"}}},
	} {
		if _, err := d.DispatchRun(context.Background(), req); !errors.Is(err, model.ErrIssueSourceMissing) {
			t.Errorf("%s: expected a missing source error, got %v", name, err)
		}
	}
	runs, err := st.ListRuns(store.RunFilter{})
	if err != nil || len(runs) != 0 {
		t.Fatalf("expected no run to be stored, got %d err=%v", len(runs), err)
	}
}
