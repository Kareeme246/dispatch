package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestBuildReviewCommand(t *testing.T) {
	cases := []struct {
		name   string
		intent string
		skip   string
		yes    bool
		want   []string
	}{
		{
			name: "interactive default",
			want: []string{"no-mistakes"},
		},
		{
			name: "interactive with skip and yes",
			skip: "docs,ci",
			yes:  true,
			want: []string{"no-mistakes", "--skip", "docs,ci", "--yes"},
		},
		{
			name:   "axi with intent",
			intent: "Add split screen review block",
			want:   []string{"no-mistakes", "axi", "run", "--intent", "Add split screen review block"},
		},
		{
			name:   "axi with intent skip and yes",
			intent: "Fix focus bug",
			skip:   "lint",
			yes:    true,
			want:   []string{"no-mistakes", "axi", "run", "--intent", "Fix focus bug", "--skip", "lint", "--yes"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildReviewCommand(tc.intent, tc.skip, tc.yes)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDispatchRunResolvesSplitReviewBlockAndEnv(t *testing.T) {
	cfg, st, _, d := setupTestEnv(t, nil)
	cfg.Hooks.SplitReviewBlock = true
	if _, err := st.UpsertProject(model.Project{
		Name:      "app",
		LocalPath: "/tmp/app",
		Owner:     "acme",
		Repo:      "app",
		GitHost:   "github.com",
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	runFromCfg, err := d.DispatchRun(context.Background(), model.DispatchRequest{
		Project:        "app",
		Source:         "github",
		IssueID:        "20",
		IssueTitle:     "Split review block",
		Task:           model.TaskImplement,
		Harness:        "claude",
		DeliveryMethod: "adversarial",
	})
	if err != nil {
		t.Fatalf("DispatchRun default from cfg: %v", err)
	}
	if !runFromCfg.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock=true from config")
	}
	sysBytes, err := os.ReadFile(filepath.Join(runFromCfg.RunDir, "system_prompt.md"))
	if err != nil {
		t.Fatalf("read system_prompt.md: %v", err)
	}
	if !strings.Contains(string(sysBytes), "dispatch run review") {
		t.Fatalf("expected split review delivery instructions in system_prompt.md:\n%s", string(sysBytes))
	}

	env := d.buildRunDispatchEnv(runFromCfg, model.Project{Owner: "acme", Repo: "app"}, runFromCfg.ArtifactDir, "dispatch/20-abcd", "")
	if env["DISPATCH_SPLIT_REVIEW_BLOCK"] != "1" {
		t.Fatalf("expected DISPATCH_SPLIT_REVIEW_BLOCK=1, got %#v", env)
	}

	falseVal := false
	runDisabled, err := d.DispatchRun(context.Background(), model.DispatchRequest{
		Project:          "app",
		Source:           "github",
		IssueID:          "21",
		IssueTitle:       "Inline review override",
		Task:             model.TaskImplement,
		Harness:          "claude",
		DeliveryMethod:   "adversarial",
		SplitReviewBlock: &falseVal,
	})
	if err != nil {
		t.Fatalf("DispatchRun override false: %v", err)
	}
	if runDisabled.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock=false when overridden")
	}
	sysBytes2, err := os.ReadFile(filepath.Join(runDisabled.RunDir, "system_prompt.md"))
	if err != nil {
		t.Fatalf("read override system_prompt.md: %v", err)
	}
	if strings.Contains(string(sysBytes2), "dispatch run review") {
		t.Fatalf("did not expect split review delivery instructions when overridden false:\n%s", string(sysBytes2))
	}
	env2 := d.buildRunDispatchEnv(runDisabled, model.Project{Owner: "acme", Repo: "app"}, runDisabled.ArtifactDir, "dispatch/21-abcd", "")
	if _, ok := env2["DISPATCH_SPLIT_REVIEW_BLOCK"]; ok {
		t.Fatalf("did not expect DISPATCH_SPLIT_REVIEW_BLOCK when disabled, got %#v", env2)
	}
}

func TestStartReviewSpawnsSplitBlockAndIsIdempotent(t *testing.T) {
	reviewAlive := false
	splitCalls := 0
	var lastSplitArgs []string
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) > 0 && args[0] == "split" {
			splitCalls++
			lastSplitArgs = append([]string(nil), args...)
			reviewAlive = true
			return []byte(`{"block_id":"blk-review-231"}`), nil, nil
		}
		if name == "rex" && len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "blk-review-231" {
			if reviewAlive {
				return []byte(`{"block":{"id":"blk-review-231"}}`), nil, nil
			}
			return nil, []byte("block not found"), errors.New("exit status 1")
		}
		return nil, nil, nil
	})
	run := newLifecycleRun(t, st, "run-review-1", model.RunWorking)

	res, err := d.StartReview(context.Background(), ipc.StartReviewParams{
		ID:     run.ID,
		Intent: "Implement split review pane",
		Yes:    true,
	})
	if err != nil {
		t.Fatalf("StartReview: %v", err)
	}
	if res.AlreadyOpen || res.BlockID != "blk-review-231" || res.Run.ReviewBlockID != "blk-review-231" {
		t.Fatalf("unexpected StartReview result: %+v", res)
	}
	if splitCalls != 1 {
		t.Fatalf("expected 1 split call, got %d", splitCalls)
	}
	wantArgs := []string{
		"split", "--split=right",
		"-b", "blk-231",
		"-s", "sess-231",
		"-c", "/tmp/wt-231",
		"--label", "review",
		"--keep-open",
		"--focus=false",
		"--json",
		"--", "no-mistakes", "axi", "run", "--intent", "Implement split review pane", "--yes",
	}
	if !reflect.DeepEqual(lastSplitArgs, wantArgs) {
		t.Fatalf("split args mismatch:\ngot:  %v\nwant: %v", lastSplitArgs, wantArgs)
	}

	again, err := d.StartReview(context.Background(), ipc.StartReviewParams{ID: run.ID})
	if err != nil {
		t.Fatalf("StartReview second call: %v", err)
	}
	if !again.AlreadyOpen || again.BlockID != "blk-review-231" {
		t.Fatalf("expected idempotent AlreadyOpen=true, got %+v", again)
	}
	if splitCalls != 1 {
		t.Fatalf("expected no duplicate split call when review block is alive, got %d", splitCalls)
	}

	events, err := st.ReadEvents(res.Run.RunDir)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	foundReviewEvent := false
	for _, ev := range events {
		if ev.Type == "review" && strings.Contains(ev.Message, "blk-review-231") {
			foundReviewEvent = true
			break
		}
	}
	if !foundReviewEvent {
		t.Fatalf("expected review event recorded, got %+v", events)
	}
}

func TestStartReviewOverRPC(t *testing.T) {
	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) > 0 && args[0] == "split" {
			return []byte(`{"block_id":"blk-rpc-review"}`), nil, nil
		}
		return nil, nil, nil
	})
	run := newLifecycleRun(t, st, "run-review-rpc", model.RunWorking)

	resp, shouldStop := d.dispatchRPC(context.Background(), ipc.Request{
		Method: "run.review",
		Params: []byte(`{"id":"` + run.ID + `"}`),
	})
	if shouldStop || !resp.OK {
		t.Fatalf("expected ok RPC response, got ok=%v err=%q", resp.OK, resp.Error)
	}
	updated, err := st.GetRun(run.ID)
	if err != nil || updated.ReviewBlockID != "blk-rpc-review" {
		t.Fatalf("expected persisted ReviewBlockID=blk-rpc-review, got %+v err=%v", updated, err)
	}
}

func TestReviewBlockCleanedUpAcrossLifecycleActions(t *testing.T) {
	closedBlock := func(runner *fakeRunner, target string) bool {
		return runner.hasCall(func(c runnerCall) bool {
			return c.Name == "rex" && len(c.Args) >= 3 && c.Args[0] == "block" && c.Args[1] == "close" && c.Args[2] == target
		})
	}

	t.Run("wrapUpDelivered", func(t *testing.T) {
		world := &lifecycleWorld{prs: mergedPR, issueState: "CLOSED", worktree: cleanWorktree, blockAlive: true, program: "done"}
		_, st, runner, d := setupTestEnv(t, world.run)
		run := newLifecycleRun(t, st, "run-rev-deliv", model.RunIdle)
		run.ReviewBlockID = "blk-rev-deliv"
		_, _ = st.UpdateRun(run)

		if err := d.SweepDelivery(context.Background()); err != nil {
			t.Fatalf("SweepDelivery: %v", err)
		}
		got, _ := st.GetRun(run.ID)
		if got.ReviewBlockID != "" {
			t.Fatalf("expected ReviewBlockID cleared on delivery, got %q", got.ReviewBlockID)
		}
		if !closedBlock(runner, "blk-rev-deliv") {
			t.Fatalf("expected blk-rev-deliv closed on delivery")
		}
	})

	t.Run("SuspendRun", func(t *testing.T) {
		world := &lifecycleWorld{blockAlive: true, program: "working"}
		_, st, runner, d := setupTestEnv(t, world.run)
		run := newLifecycleRun(t, st, "run-rev-susp", model.RunWorking)
		run.ReviewBlockID = "blk-rev-susp"
		_, _ = st.UpdateRun(run)

		got, err := d.SuspendRun(context.Background(), run.ID)
		if err != nil {
			t.Fatalf("SuspendRun: %v", err)
		}
		if got.ReviewBlockID != "" {
			t.Fatalf("expected ReviewBlockID cleared on suspend, got %q", got.ReviewBlockID)
		}
		if !closedBlock(runner, "blk-rev-susp") {
			t.Fatalf("expected blk-rev-susp closed on suspend")
		}
	})

	t.Run("CloseRun", func(t *testing.T) {
		world := &lifecycleWorld{prs: openPR, issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: "idle"}
		_, st, runner, d := setupTestEnv(t, world.run)
		run := newLifecycleRun(t, st, "run-rev-close", model.RunIdle)
		run.ReviewBlockID = "blk-rev-close"
		_, _ = st.UpdateRun(run)

		res, err := d.CloseRun(context.Background(), run.ID, true)
		if err != nil {
			t.Fatalf("CloseRun: %v", err)
		}
		if res.Run.ReviewBlockID != "" {
			t.Fatalf("expected ReviewBlockID cleared on close, got %q", res.Run.ReviewBlockID)
		}
		if !closedBlock(runner, "blk-rev-close") {
			t.Fatalf("expected blk-rev-close closed on close")
		}
	})

	t.Run("CancelRun", func(t *testing.T) {
		world := &lifecycleWorld{blockAlive: true, program: "working"}
		_, st, runner, d := setupTestEnv(t, world.run)
		run := newLifecycleRun(t, st, "run-rev-cancel", model.RunWorking)
		run.ReviewBlockID = "blk-rev-cancel"
		_, _ = st.UpdateRun(run)

		got, err := d.CancelRun(context.Background(), run.ID)
		if err != nil {
			t.Fatalf("CancelRun: %v", err)
		}
		if got.ReviewBlockID != "" {
			t.Fatalf("expected ReviewBlockID cleared on cancel, got %q", got.ReviewBlockID)
		}
		if !closedBlock(runner, "blk-rev-cancel") {
			t.Fatalf("expected blk-rev-cancel closed on cancel")
		}
	})
}
