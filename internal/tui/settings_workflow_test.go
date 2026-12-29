package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *fakeDaemon) StartReview(_ context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.sessionState()
	st.reviews = append(st.reviews, params)
	return ipc.StartReviewResult{
		Run: model.Run{
			ID:            params.ID,
			Project:       "alpha",
			Source:        "github",
			IssueID:       "42",
			Status:        model.RunWorking,
			RexBlockID:    "blk-42",
			ReviewBlockID: "blk-review-42",
			WorktreePath:  "/tmp/wt-42",
		},
		BlockID:     "blk-review-42",
		Command:     []string{"no-mistakes"},
		AlreadyOpen: st.reviewAlready,
	}, nil
}

func (d *fakeDaemon) reviewCalls() []ipc.StartReviewParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil {
		return nil
	}
	out := make([]ipc.StartReviewParams, len(d.session.reviews))
	copy(out, d.session.reviews)
	return out
}

func TestSettingsWorkflowTabTogglesSplitReviewAndPersists(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settingsModal open after ,")
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabAbout {
		t.Fatalf("expected about tab after q wrap from project, got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabWorkflow {
		t.Fatalf("expected workflow tab after second q from project, got %v", m.settingsModal.tab)
	}

	view := viewText(m)
	for _, want := range []string{"workflow & review", "split review block", "↵ toggle", "esc close"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in workflow tab view:\n%s", want, view)
		}
	}

	if m.cfg.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock default false")
	}

	sendKey(m, "enter")
	if !m.cfg.Hooks.SplitReviewBlock {
		t.Fatalf("expected Enter to enable SplitReviewBlock")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "enabled") {
		t.Fatalf("expected enabled status message, got %q", m.settingsModal.statusMsg)
	}
	if !strings.Contains(m.toastText, "enabled") {
		t.Fatalf("expected enabled toast confirmation, got %q", m.toastText)
	}

	reloaded, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !reloaded.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock=true persisted to config.yaml")
	}

	sendKey(m, " ")
	if m.cfg.Hooks.SplitReviewBlock {
		t.Fatalf("expected Space to disable SplitReviewBlock in workflow tab")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "disabled") {
		t.Fatalf("expected disabled status message, got %q", m.settingsModal.statusMsg)
	}
	reloaded2, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("config.Load after disable: %v", err)
	}
	if reloaded2.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock=false persisted to config.yaml")
	}
}

func TestRunDetailShowsReviewBlockAndTriggersSplitReview(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 38

	run := model.Run{
		ID:            "run-rev-tui",
		Project:       "alpha",
		Source:        "linear",
		IssueID:       "OFF-20",
		IssueTitle:    "Split review pane",
		Task:          model.TaskImplement,
		Harness:       "claude",
		Status:        model.RunWorking,
		WorktreePath:  "/tmp/wt-42",
		RexSessionID:  "sess-42",
		RexWindowID:   "win-42",
		RexBlockID:    "blk-42",
		ReviewBlockID: "blk-review-initial",
		Sandbox:       model.RunSandbox{Provider: model.SandboxNone},
	}
	m.runs = []model.Run{run}
	m.openRunDetail(run, "")

	sendKey(m, "v")
	expanded := viewText(m)
	for _, want := range []string{"Review Block", "blk-review-initial"} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expected %q in run detail debug section:\n%s", want, expanded)
		}
	}

	cmd := sendKey(m, "R")
	if cmd == nil {
		t.Fatalf("expected R in runDetailView to return startReview cmd")
	}
	pumpCmd(m, cmd)

	calls := daemon.reviewCalls()
	if len(calls) != 1 || calls[0].ID != "run-rev-tui" {
		t.Fatalf("expected 1 StartReview call for run-rev-tui, got %+v", calls)
	}
	if m.runDetail == nil || m.runDetail.run.ReviewBlockID != "blk-review-42" {
		t.Fatalf("expected runDetail updated with ReviewBlockID=blk-review-42, got %+v", m.runDetail)
	}
	if !strings.Contains(m.toastText, "blk-review-42") {
		t.Fatalf("expected toast with review block ID, got %q", m.toastText)
	}
}
