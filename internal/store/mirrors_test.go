package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

const testMaster = "11111111-1111-4111-8111-111111111111"

var server1 = ServerRef{Alias: "server1", RexHost: "server1-rex"}

func queuedRun(t *testing.T, s *Store, id string) model.Run {
	t.Helper()
	run, err := s.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: id, MasterID: testMaster, Project: "app", Harness: "claude", Status: model.RunQueued})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func sentRun(t *testing.T, s *Store, id, epoch string) model.Run {
	t.Helper()
	queuedRun(t, s, id)
	run, err := s.BeginHandoff(id, server1.Alias, epoch)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func record(run model.Run, status model.RunStatus, rev int64) model.Run {
	run.Owner, run.Handoff, run.HandoffEpoch, run.HandoffRecover = "", "", "", false
	run.AssignedHost = "local"
	run.RexHost = "local"
	run.RunDir, run.ArtifactDir = "/srv/runs/x", "/srv/runs/x/artifacts"
	run.Status, run.Rev = status, rev
	return run
}

func submit(run model.Run, epoch string) Submission {
	return Submission{Run: run, Epoch: epoch, MaxRuns: 1, Prepare: func(model.Run) error { return nil }}
}

func storedRun(t *testing.T, s *Store, id string) model.Run {
	t.Helper()
	run, err := s.GetRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestMirrorsAreWrittenOnlyThroughTheirOwnFunctions(t *testing.T) {
	s := openTestStore(t)
	mirror := sentRun(t, s, "run-1", "e1")
	if _, err := s.UpdateRun(mirror); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("UpdateRun wrote a mirror: %v", err)
	}
	mirror.Owner = ""
	if _, err := s.UpdateRun(mirror); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("UpdateRun took a run back: %v", err)
	}
	if err := s.DeleteRuns([]string{"run-1"}); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("DeleteRuns removed a mirror: %v", err)
	}
	queuedRun(t, s, "run-2")
	owned, err := s.ListRuns(RunFilter{Owned: true})
	if err != nil || len(owned) != 1 || owned[0].ID != "run-2" {
		t.Fatalf("owned filter: %+v %v", owned, err)
	}
}

func TestMirrorFollowsNewerRevisionsOnly(t *testing.T) {
	s := openTestStore(t)
	sent := sentRun(t, s, "run-1", "e1")
	set := model.ChangeSet{Epoch: "e1", Rev: 5, Reset: true, Runs: []model.Run{record(sent, model.RunWorking, 5)}}
	if _, err := s.ApplyChanges(server1, set); err != nil {
		t.Fatal(err)
	}
	got := storedRun(t, s, "run-1")
	if got.Handoff != "" || got.Owner != "server1" || got.AssignedHost != "server1" || got.RexHost != "server1-rex" || got.RunDir != sent.RunDir || got.Status != model.RunWorking {
		t.Fatalf("mirror mapping: %+v", got)
	}
	if _, applied, err := s.ApplyMirror(server1, "e1", record(sent, model.RunParked, 9)); err != nil || !applied {
		t.Fatalf("newer reply was not applied: %v", err)
	}
	stale := model.ChangeSet{Epoch: "e1", Rev: 7, Runs: []model.Run{record(sent, model.RunWorking, 7)}}
	if changes, err := s.ApplyChanges(server1, stale); err != nil || len(changes) != 0 {
		t.Fatalf("stale answer was applied: %+v %v", changes, err)
	}
	if _, applied, _ := s.ApplyMirror(server1, "e0", record(sent, model.RunFailed, 99)); applied {
		t.Fatal("a reply from another epoch was applied")
	}
	if got = storedRun(t, s, "run-1"); got.Status != model.RunParked {
		t.Fatalf("expected parked, got %s", got.Status)
	}
	if cursor, err := s.ServerCursor("server1"); err != nil || cursor != (ServerCursor{Epoch: "e1", Rev: 7}) {
		t.Fatalf("cursor: %+v %v", cursor, err)
	}
	if _, err := s.ApplyChanges(server1, model.ChangeSet{Epoch: "e1", Rev: 8}); err != nil {
		t.Fatal(err)
	}
	if cursor, _ := s.ServerCursor("server1"); cursor.Rev != 8 {
		t.Fatalf("an empty answer must move the cursor: %+v", cursor)
	}
}

func TestResetSettlesRunsTheServerNoLongerHas(t *testing.T) {
	s := openTestStore(t)
	for _, id := range []string{"live", "done", "kept"} {
		run := sentRun(t, s, id, "e1")
		status := model.RunWorking
		if id == "done" {
			status = model.RunFinished
		}
		rec := record(run, status, 1)
		rec.Branch, rec.WorktreePath = "feat/"+id, "/srv/wt/"+id
		if _, err := s.AcceptHandoff(id, server1, "e1", rec); err != nil {
			t.Fatal(err)
		}
	}
	sentRun(t, s, "sending", "e1")
	withdrawing := sentRun(t, s, "withdrawing", "e1")
	if _, err := s.WithdrawHandoff(withdrawing.ID); err != nil {
		t.Fatal(err)
	}
	set := model.ChangeSet{Epoch: "e2", Rev: 1, Reset: true, Runs: []model.Run{record(storedRun(t, s, "kept"), model.RunWorking, 1)}}
	if _, err := s.ApplyChanges(server1, set); err != nil {
		t.Fatal(err)
	}
	live := storedRun(t, s, "live")
	if live.Status != model.RunFailed || live.Owner != "" || live.WorktreePath != "" || !strings.Contains(live.ErrorMsg, "server1 lost this run; branch feat/live, worktree /srv/wt/live") {
		t.Fatalf("live run: %+v", live)
	}
	if done := storedRun(t, s, "done"); done.Status != model.RunFinished || done.Owner != "" {
		t.Fatalf("finished run: %+v", done)
	}
	if kept := storedRun(t, s, "kept"); kept.Status != model.RunWorking || kept.HandoffEpoch != "e2" {
		t.Fatalf("kept run: %+v", kept)
	}
	if sending := storedRun(t, s, "sending"); sending.Handoff != model.HandoffSending || sending.HandoffEpoch != "e2" || !sending.HandoffRecover || sending.Owner != "server1" {
		t.Fatalf("sending run must refresh to new epoch for work-preserving resend: %+v", sending)
	}
	if got := storedRun(t, s, "withdrawing"); got.Handoff != model.HandoffWithdrawing {
		t.Fatalf("a withdraw must wait for its answer: %+v", got)
	}
}

func TestPrunedRunsBecomeHistoryOnTheMaster(t *testing.T) {
	s := openTestStore(t)
	for id, status := range map[string]model.RunStatus{"done": model.RunFinished, "parked": model.RunParked} {
		run := sentRun(t, s, id, "e1")
		if _, err := s.AcceptHandoff(id, server1, "e1", record(run, status, 1)); err != nil {
			t.Fatal(err)
		}
	}
	set := model.ChangeSet{Epoch: "e1", Rev: 4, Gone: []model.GoneRun{{ID: "done", Reason: GonePruned}, {ID: "parked", Reason: GonePruned}, {ID: "unknown", Reason: GonePruned}}}
	if _, err := s.ApplyChanges(server1, set); err != nil {
		t.Fatal(err)
	}
	if got := storedRun(t, s, "done"); got.Status != model.RunFinished || got.Owner != "" {
		t.Fatalf("done: %+v", got)
	}
	if got := storedRun(t, s, "parked"); got.Status != model.RunCancelled || got.Owner != "" {
		t.Fatalf("parked: %+v", got)
	}
}

func TestMergedMirrorClosesItsDispatchIssues(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.UpsertProject(model.Project{Name: "app"}); err != nil {
		t.Fatal(err)
	}
	issue, err := s.CreateIssue("app", model.IssueDraft{Title: "Fix it"}, "me")
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "app", Source: model.SourceDispatch, IssueID: issue.ID, Status: model.RunQueued})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginHandoff(run.ID, "server1", "e1"); err != nil {
		t.Fatal(err)
	}
	rec := record(run, model.RunFinished, 2)
	rec.PRState = prMerged
	if _, err := s.ApplyChanges(server1, model.ChangeSet{Epoch: "e1", Rev: 2, Reset: true, Runs: []model.Run{rec}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetIssue("app", issue.ID); err != nil || !got.Closed() {
		t.Fatalf("issue is still open: %+v %v", got, err)
	}
}

func TestHandoffStepsAreCompareAndSet(t *testing.T) {
	s := openTestStore(t)
	run := sentRun(t, s, "run-1", "e1")
	if _, err := s.BeginHandoff("run-1", "server2", "e9"); !errors.Is(err, ErrHandoffMoved) {
		t.Fatalf("a run was sent twice: %v", err)
	}
	if _, err := s.WithdrawHandoff("run-1"); err != nil {
		t.Fatal(err)
	}
	for name, step := range map[string]func() error{
		"accept": func() error {
			_, err := s.AcceptHandoff("run-1", server1, "e1", record(run, model.RunQueued, 1))
			return err
		},
		"return": func() error { _, err := s.ReturnHandoff("run-1", "full"); return err },
		"fail":   func() error { _, err := s.FailHandoff("run-1", "no"); return err },
	} {
		if err := step(); !errors.Is(err, ErrHandoffMoved) {
			t.Fatalf("%s after withdraw: %v", name, err)
		}
	}
	if changes, err := s.ApplyChanges(server1, model.ChangeSet{Epoch: "e1", Rev: 1, Reset: true, Runs: []model.Run{record(run, model.RunQueued, 1)}}); err != nil || len(changes) != 0 {
		t.Fatalf("the feed settled a withdraw: %+v %v", changes, err)
	}
	if got, err := s.SettleWithdraw("run-1", server1, "e1", nil); err != nil || got.Status != model.RunCancelled || got.Owner != "" {
		t.Fatalf("withdraw: %+v %v", got, err)
	}
	sentRun(t, s, "run-2", "e1")
	if got, err := s.ReturnHandoff("run-2", "server1 is full"); err != nil || got.Owner != "" || got.Status != model.RunQueued || got.AssignedHost != "" {
		t.Fatalf("return: %+v %v", got, err)
	}
}

func TestSubmitChecksInOrder(t *testing.T) {
	s := openTestStore(t)
	epoch, err := s.Epoch()
	if err != nil {
		t.Fatal(err)
	}
	code := func(sub Submission) string {
		_, _, _, err := s.Submit(sub)
		var refusal *Refusal
		if errors.As(err, &refusal) {
			return refusal.Code
		}
		if err != nil {
			t.Fatal(err)
		}
		return ""
	}
	run := model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", MasterID: testMaster, Project: "app", RunDir: "/elsewhere", Status: model.RunQueued}
	if got := code(submit(run, "old")); got != CodeEpochMismatch {
		t.Fatalf("epoch: %q", got)
	}
	prepared := 0
	sub := submit(run, epoch)
	sub.RequireSlot = true
	sub.Prepare = func(model.Run) error { prepared++; return nil }
	stored, _, created, err := s.Submit(sub)
	if err != nil || !created || !strings.HasPrefix(stored.RunDir, s.RunsDir()) {
		t.Fatalf("submit: %+v created=%v err=%v", stored, created, err)
	}
	if again, _, created, err := s.Submit(sub); err != nil || created || again.Rev != stored.Rev || prepared != 1 {
		t.Fatalf("repeat: created=%v prepared=%d err=%v", created, prepared, err)
	}
	other := run
	other.MasterID = "someone else"
	if got := code(submit(other, epoch)); got != CodeConflict {
		t.Fatalf("other master: %q", got)
	}
	next := run
	next.ID = "run-2"
	full := submit(next, epoch)
	full.RequireSlot, full.Refusal = true, &Refusal{Code: CodeNoHarness}
	if got := code(full); got != CodeNoSlot {
		t.Fatalf("full: %q", got)
	}
	full.RequireSlot = false
	if got := code(full); got != CodeNoHarness {
		t.Fatalf("harness: %q", got)
	}
	if found, _, err := s.Withdraw("run-2", testMaster); err != nil || found != nil {
		t.Fatalf("withdraw of an unknown run: %+v %v", found, err)
	}
	if got := code(submit(next, epoch)); got != CodeWithdrawn {
		t.Fatalf("withdrawn: %q", got)
	}
	if found, _, err := s.Withdraw("run-1", testMaster); err != nil || found == nil {
		t.Fatalf("withdraw of an arrived run: %v", err)
	}
}

func TestChangesAreFilteredByMasterAndSurviveALostStateFile(t *testing.T) {
	s := openTestStore(t)
	queuedRun(t, s, "run-1")
	if _, err := s.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "foreign", MasterID: "someone else", Project: "app"}); err != nil {
		t.Fatal(err)
	}
	queuedRun(t, s, "old")
	if err := s.DeleteRuns([]string{"old"}); err != nil {
		t.Fatal(err)
	}
	first, err := s.Changes(testMaster, "", 0)
	if err != nil || !first.Reset || len(first.Runs) != 1 || len(first.Gone) != 1 {
		t.Fatalf("first: %+v %v", first, err)
	}
	if idle, err := s.Changes(testMaster, first.Epoch, first.Rev); err != nil || idle.Reset || len(idle.Runs)+len(idle.Gone) != 0 {
		t.Fatalf("idle: %+v %v", idle, err)
	}
	if err := os.Remove(s.statePath); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := s.Changes(testMaster, first.Epoch, first.Rev)
	if err != nil || !rebuilt.Reset || rebuilt.Epoch == first.Epoch || len(rebuilt.Runs) != 1 || rebuilt.Runs[0].ID != "run-1" {
		t.Fatalf("rebuilt: %+v %v", rebuilt, err)
	}
	woken := s.Watch()
	if _, err := s.UpdateRun(storedRun(t, s, "run-1")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-woken:
	default:
		t.Fatal("a run write did not wake the feed")
	}
	next, err := s.Changes(testMaster, rebuilt.Epoch, rebuilt.Rev)
	if err != nil || next.Reset || len(next.Runs) != 1 {
		t.Fatalf("after rebuild: %+v %v", next, err)
	}
	if _, err := os.Stat(filepath.Join(s.runsDir, "app", "old", "manifest.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the manifest of a pruned run is still there: %v", err)
	}
}

func TestForgetServerNeedsForceForUnfinishedRuns(t *testing.T) {
	s := openTestStore(t)
	sentRun(t, s, "run-1", "e1")
	if _, err := s.ForgetServer(server1, false); err == nil {
		t.Fatal("expected a refusal")
	}
	if _, err := s.ForgetServer(server1, true); err != nil {
		t.Fatal(err)
	}
	if got := storedRun(t, s, "run-1"); got.Status != model.RunCancelled || got.Owner != "" {
		t.Fatalf("run: %+v", got)
	}
}

func TestDisownAndWithdrawClearHandoffRecover(t *testing.T) {
	s := openTestStore(t)
	for _, id := range []string{"fail", "withdraw", "forget"} {
		sentRun(t, s, id, "e1")
	}
	if _, err := s.ApplyChanges(server1, model.ChangeSet{Epoch: "e2", Rev: 1, Reset: true}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"fail", "withdraw", "forget"} {
		if got := storedRun(t, s, id); !got.HandoffRecover {
			t.Fatalf("expected %s to have HandoffRecover after epoch reset", id)
		}
	}
	if got, err := s.FailHandoff("fail", "refused"); err != nil || got.HandoffRecover {
		t.Fatalf("FailHandoff left HandoffRecover: %+v err=%v", got, err)
	}
	if got, err := s.WithdrawHandoff("withdraw"); err != nil || got.HandoffRecover {
		t.Fatalf("WithdrawHandoff left HandoffRecover: %+v err=%v", got, err)
	}
	if got, err := s.SettleWithdraw("withdraw", server1, "e2", nil); err != nil || got.HandoffRecover {
		t.Fatalf("SettleWithdraw left HandoffRecover: %+v err=%v", got, err)
	}
	if _, err := s.ForgetServer(server1, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"fail", "withdraw", "forget"} {
		got := storedRun(t, s, id)
		if got.HandoffRecover {
			t.Fatalf("%s still has HandoffRecover in state", id)
		}
		raw, err := os.ReadFile(filepath.Join(got.RunDir, "manifest.json"))
		if err != nil {
			t.Fatalf("read manifest for %s: %v", id, err)
		}
		if strings.Contains(string(raw), "handoff_recover") {
			t.Fatalf("%s manifest still contains handoff_recover: %s", id, raw)
		}
	}
}
