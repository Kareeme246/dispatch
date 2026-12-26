package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestRunDetailViewHierarchySectionsAndDebugToggle(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 38
	m.hosts = []model.HostMetrics{
		{Host: "pro16.local", Alias: "pro16", Verdict: "free"},
		{Host: "local", Alias: "local", IsLocal: true, Verdict: "busy"},
	}

	started := time.Now().Add(-15 * time.Minute)
	finished := started.Add(14*time.Minute + 22*time.Second)
	run := model.Run{
		ID:             "run-off14",
		IdempotencyKey: "idem-off14",
		Project:        "dispatch",
		Source:         "linear",
		IssueID:        "OFF-14",
		IssueTitle:     "Redesign agent info view",
		Task:           model.TaskDesignImplement,
		DesignHook:     "plan",
		DeliveryMethod: "human-review",
		Harness:        "claude",
		Model:          "claude-sonnet-4-5",
		Effort:         "high",
		Subagents:      model.SubagentsSmall,
		Context:        "parallel",
		RequestedHost:  "local",
		AssignedHost:   "pro16",
		Priority:       model.PriorityHigh,
		Status:         model.RunFinished,
		StatusMsg:      "PR #42 merged cleanly",
		Branch:         "feat/off-14-redesign",
		PRNumber:       42,
		PRState:        "merged",
		PRURL:          "https://github.com/acme/dispatch/pull/42",
		WorktreePath:   "/tmp/wt/off-14",
		RunDir:         "/tmp/runs/run-off14",
		ArtifactDir:    "/tmp/artifacts/run-off14",
		RexSessionID:   "sess-off14",
		RexWindowID:    "win-off14",
		RexBlockID:     "blk-off14",
		RexHost:        "pro16",
		StartedAt:      &started,
		FinishedAt:     &finished,
	}
	m.openRunDetail(run, "")

	plain := viewText(m)
	raw := viewRaw(m)

	for _, want := range []string{
		"OFF-14",
		"dispatch",
		"✓ finished",
		"Redesign agent info view",
		"↳ PR #42 merged cleanly",
		"◆ EXECUTION",
		"design+implement",
		"design:plan",
		"Review     self",
		"Merge      human review (PR stays open)",
		"claude",
		"claude-sonnet-4-5",
		"effort:high",
		"subagents:2-5",
		"◆ CONTEXT",
		"parallel",
		"● pro16",
		"requested:local",
		"P1 high",
		"14m 22s",
		"⎇ DELIVERY",
		"feat/off-14-redesign",
		"#42 ✓ merged",
		"↗ github.com/acme/dispatch/pull/42",
		"▸ Debug details (press v to show)",
		"o open PR",
		"v debug",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in redesigned runDetailView:\n%s", want, plain)
		}
	}

	if !strings.Contains(raw, "\x1b]8;;https://github.com/acme/dispatch/pull/42\x1b\\") {
		t.Fatalf("expected clickable OSC 8 hyperlink for PR URL in runDetailView")
	}

	for _, hidden := range []string{
		"run-off14",
		"/tmp/wt/off-14",
		"debug.jsonl",
		"/tmp/runs/run-off14",
		"/tmp/artifacts/run-off14",
		"sess-off14",
		"win:win-off14",
		"blk-off14",
		"idem-off14",
	} {
		if strings.Contains(plain, hidden) {
			t.Fatalf("expected debug detail %q hidden by default:\n%s", hidden, plain)
		}
	}

	sendKey(m, "v")
	if !m.runDetail.showDebug {
		t.Fatalf("expected v to expand debug details")
	}
	expanded := viewText(m)
	for _, want := range []string{
		"▾ Debug details (press v to hide)",
		"run-off14",
		"/tmp/wt/off-14",
		"debug.jsonl",
		"/tmp/runs/run-off14",
		"/tmp/artifacts/run-off14",
		"sess-off14",
		"win:win-off14",
		"blk-off14",
		"host:pro16",
		"idem-off14",
		"v hide debug",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expected %q when debug details are expanded:\n%s", want, expanded)
		}
	}

	sendKey(m, "v")
	if m.runDetail.showDebug {
		t.Fatalf("expected second v to collapse debug details")
	}
	collapsed := viewText(m)
	if strings.Contains(collapsed, "sess-off14") || !strings.Contains(collapsed, "▸ Debug details") {
		t.Fatalf("expected debug details collapsed after second v:\n%s", collapsed)
	}
}

func TestRunDetailViewErrorCalloutProminence(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 110
	m.height = 34

	run := model.Run{
		ID:           "run-err",
		Project:      "alpha",
		Source:       "github",
		IssueID:      "99",
		IssueTitle:   "Handle timeout",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       model.RunFailed,
		ErrorMsg:     "agent exited with code 1",
		StatusMsg:    "failed during tests",
	}
	m.openRunDetail(run, "rex block gone")

	plain := viewText(m)
	for _, want := range []string{
		"✗ failed",
		"▲ ERROR",
		"┃ Focus failed: rex block gone",
		"┃ agent exited with code 1",
		"┃ Status: failed during tests",
		"◆ EXECUTION",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in error runDetailView:\n%s", want, plain)
		}
	}

	errIdx := strings.Index(plain, "▲ ERROR")
	execIdx := strings.Index(plain, "◆ EXECUTION")
	if errIdx < 0 || execIdx < 0 || errIdx < execIdx {
		t.Fatalf("expected ERROR callout to appear below EXECUTION section:\n%s", plain)
	}
}

func TestRunDetailViewNarrowAndWideWidthsDoNotOverflow(t *testing.T) {
	st := defaultStyles()
	km := defaultKeyMap()
	started := time.Now().Add(-3 * time.Minute)
	v := newRunDetailView(model.Run{
		ID:             "run-long-identifier-1234567890",
		Project:        "very-long-project-name-for-narrow-check",
		Source:         "github",
		IssueID:        "12345",
		IssueTitle:     "A very long issue title that must wrap cleanly across multiple narrow lines without overflowing",
		Task:           model.TaskDesignImplement,
		DesignHook:     "architecture-review",
		DeliveryMethod: "pull-request",
		Harness:        "claude",
		Model:          "claude-opus-4-6-extended",
		Effort:         "max",
		Subagents:      model.SubagentsMedium,
		AssignedHost:   "workstation-pro-studio",
		Status:         model.RunWorking,
		StatusMsg:      "Running full verification pipeline across all packages",
		Branch:         "feat/very-long-branch-name-for-narrow-terminal-wrapping-check",
		PRNumber:       404,
		PRState:        "open",
		PRURL:          "https://github.com/organization/repository/pull/404",
		WorktreePath:   "/Users/example/worktrees/very-long-project/issue-12345",
		RunDir:         "/Users/example/.dispatch/runs/run-long-identifier-1234567890",
		RexSessionID:   "sess-1234567890",
		RexBlockID:     "blk-1234567890",
		StartedAt:      &started,
	}, nil, "")

	for _, debugOn := range []bool{false, true} {
		v.showDebug = debugOn
		for _, width := range []int{36, 48, 80, 120} {
			lines := v.render(st, km, width, 28, "⠋")
			if len(lines) != 28 {
				t.Fatalf("width=%d debug=%v: expected 28 lines, got %d", width, debugOn, len(lines))
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > width {
					t.Fatalf("width=%d debug=%v line %d overflowed (%d > %d): %q", width, debugOn, i, w, width, xansi.Strip(line))
				}
			}
		}
	}
}

func TestRunDetailViewCustomToggleDebugKeyBinding(t *testing.T) {
	dir := t.TempDir()
	keysPath := filepath.Join(dir, "keys.toml")
	if err := os.WriteFile(keysPath, []byte("[keys.detail]\nv = \"no_op\"\nz = \"toggle_debug\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(keysPath)
	if len(warnings) != 0 {
		t.Fatalf("unexpected keymap warnings: %v", warnings)
	}
	if km.action(ctxDetail, "z") != actToggleDebug {
		t.Fatalf("expected z bound to actToggleDebug, got %q", km.action(ctxDetail, "z"))
	}

	m, _, _, _ := newTestHarnessModel(t)
	m.keys = km
	m.openRunDetail(model.Run{
		ID:      "run-custom-key",
		Project: "alpha",
		Source:  "github",
		IssueID: "77",
		Status:  model.RunWorking,
	}, "")

	plain := viewText(m)
	if !strings.Contains(plain, "press z to show") || !strings.Contains(plain, "z debug") {
		t.Fatalf("expected custom toggle key z reflected in hint and footer:\n%s", plain)
	}
	sendKey(m, "z")
	if !m.runDetail.showDebug {
		t.Fatalf("expected custom key z to toggle debug details on")
	}
	if !strings.Contains(viewText(m), "run-custom-key") {
		t.Fatalf("expected Run ID visible after pressing custom toggle key z")
	}
}

func TestFormatRunDurationAndTimingVariants(t *testing.T) {
	cases := []struct {
		dur  time.Duration
		want string
	}{
		{-5 * time.Second, "0s"},
		{45 * time.Second, "45s"},
		{5 * time.Minute, "5m"},
		{5*time.Minute + 9*time.Second, "5m 9s"},
		{2 * time.Hour, "2h"},
		{2*time.Hour + 15*time.Minute, "2h 15m"},
		{48 * time.Hour, "2d"},
		{50 * time.Hour, "2d 2h"},
	}
	for _, tc := range cases {
		if got := formatRunDuration(tc.dur); got != tc.want {
			t.Fatalf("formatRunDuration(%v) = %q, want %q", tc.dur, got, tc.want)
		}
	}

	st := defaultStyles()
	now := time.Now()
	created := now.Add(-10 * time.Minute)
	queuedParts := formatRunTiming(st, model.Run{Status: model.RunQueued, CreatedAt: created}, now)
	if len(queuedParts) != 1 || !strings.Contains(queuedParts[0].plain, "created 10m ago") {
		t.Fatalf("unexpected queued timing parts: %+v", queuedParts)
	}
	if emptyParts := formatRunTiming(st, model.Run{}, now); len(emptyParts) != 0 {
		t.Fatalf("expected no timing parts when all timestamps are zero, got %+v", emptyParts)
	}
}

func TestRunDetailRefreshesOnRunEventsAndSnapshotsKeepingScrollAndDebug(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 100
	m.height = 14

	code := 137
	crashed := model.Run{
		ID:             "run-live-refresh",
		Project:        "alpha",
		Source:         "github",
		IssueID:        "55",
		IssueTitle:     "Refresh open run detail",
		Task:           model.TaskImplement,
		Harness:        "claude",
		AssignedHost:   "local",
		Status:         model.RunParked,
		StopReason:     model.StopReasonProcessCrashed,
		ExitCode:       &code,
		ErrorMsg:       "process exited with code 137",
		LastOutputTail: "signal: killed",
		WorktreePath:   "/tmp/wt-55",
		RunDir:         "/tmp/runs/run-live-refresh",
		RexSessionID:   "sess-55",
		RexWindowID:    "win-55",
	}
	m.runs = []model.Run{crashed}
	m.openRunDetail(crashed, "")
	m.runDetail.showDebug = true

	if !m.runDetail.hasErrorSection() {
		t.Fatalf("expected error section present for crashed run")
	}
	m.runDetail.scroll = 0
	before := viewText(m)
	if !strings.Contains(before, "crashed (exit 137)") || !strings.Contains(before, "parked") {
		t.Fatalf("expected crashed parked state initially:\n%s", before)
	}
	m.runDetail.scroll = 3
	_ = viewText(m)
	if m.runDetail.scroll != 3 {
		t.Fatalf("expected scroll=3 to be in range before update, got %d", m.runDetail.scroll)
	}

	resumed := crashed
	resumed.Status = model.RunWorking
	resumed.StopReason = ""
	resumed.ExitCode = nil
	resumed.ErrorMsg = ""
	resumed.LastOutputTail = ""
	resumed.StatusMsg = "resumed in preserved worktree"
	resumed.RexBlockID = "blk-resumed-55"

	m.Update(subEventMsg{ev: ipc.Event{Type: "run.updated", Run: &resumed}})
	if m.runDetail == nil {
		t.Fatalf("expected runDetail to remain open after run update event")
	}
	if !m.runDetail.showDebug || m.runDetail.scroll != 3 {
		t.Fatalf("expected showDebug=true and scroll=3 preserved, got debug=%v scroll=%d", m.runDetail.showDebug, m.runDetail.scroll)
	}
	afterResumeScrolled := viewText(m)
	if !strings.Contains(afterResumeScrolled, "working") || !strings.Contains(afterResumeScrolled, "resumed in preserved worktree") || !strings.Contains(afterResumeScrolled, "▾ Debug details") {
		t.Fatalf("expected detail view refreshed to working while keeping debug open:\n%s", afterResumeScrolled)
	}
	if m.runDetail.run.RexBlockID != "blk-resumed-55" {
		t.Fatalf("expected runDetail.run.RexBlockID updated to blk-resumed-55, got %q", m.runDetail.run.RexBlockID)
	}
	if m.runDetail.hasErrorSection() {
		t.Fatalf("expected error section cleared after resume, run=%+v", m.runDetail.run)
	}
	m.runDetail.scroll = 0
	afterResumeTop := viewText(m)
	if strings.Contains(afterResumeTop, "crashed") || strings.Contains(afterResumeTop, "PROCESS CRASHED") {
		t.Fatalf("expected crashed state cleared after resume:\n%s", afterResumeTop)
	}

	crashedAgain := resumed
	crashedAgain.Status = model.RunParked
	crashedAgain.StopReason = model.StopReasonProcessCrashed
	exitSeven := 7
	crashedAgain.ExitCode = &exitSeven
	crashedAgain.ErrorMsg = "process exited with code 7"
	crashedAgain.RexBlockID = ""
	m.runDetail.scroll = 2

	m.Update(snapshotLoadedMsg{snapshot: ipc.StateSnapshot{
		Runs:  []model.Run{crashedAgain},
		Hosts: m.hosts,
	}})
	if m.runDetail == nil || !m.runDetail.showDebug || m.runDetail.scroll != 2 {
		t.Fatalf("expected showDebug and scroll preserved across snapshot reload, detail=%+v", m.runDetail)
	}
	if !m.runDetail.hasErrorSection() {
		t.Fatalf("expected error section restored after snapshot crash reload")
	}
	m.runDetail.scroll = 99
	afterCrash := viewText(m)
	if !strings.Contains(afterCrash, "crashed (exit 7)") {
		t.Fatalf("expected detail view refreshed to crashed on snapshot reload:\n%s", afterCrash)
	}
}
