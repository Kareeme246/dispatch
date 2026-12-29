package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestNamedRunIsRunByItsServer(t *testing.T) {
	f := newRealm(t, 1)
	run := f.dispatch("server1", func(r *model.DispatchRequest) {
		r.Source, r.IssueID, r.NewIssue = "", "", &model.IssueDraft{Title: "Fix the login"}
	})
	mirror := f.waitStatus(run.ID, model.RunWorking)
	record := f.servers["server1"].run(run.ID)
	if mirror.Owner != "server1" || mirror.AssignedHost != "server1" || mirror.RexHost != "server1" || mirror.RunDir != run.RunDir {
		t.Fatalf("unexpected mirror %+v", mirror)
	}
	if record.AssignedHost != "local" || record.Repo.Path != "/srv/app" || record.MasterID != testMaster || record.RexHost != "" {
		t.Fatalf("unexpected record %+v", record)
	}
	if task, _ := os.ReadFile(filepath.Join(record.RunDir, ipc.TaskPrompt)); !strings.Contains(string(task), "Fix the login") {
		t.Fatalf("the issue text did not travel: %q", task)
	}
	srv := f.servers["server1"]
	srv.setBlock(record, "idle")
	f.waitStatus(run.ID, model.RunIdle)
	srv.tools.set(func() { srv.tools.prs[record.Branch] = "MERGED" })
	srv.d.TriggerDeliveryCheck(run.ID)
	done := f.waitStatus(run.ID, model.RunFinished)
	if done.WorktreePath != "" || done.PRNumber != 7 || len(srv.tools.returns()) != 1 {
		t.Fatalf("expected the server to wrap up, got %+v", done)
	}
	issue, err := f.master.st.GetIssue("app", run.IssueID)
	if err != nil || !issue.Closed() {
		t.Fatalf("the dispatch issue must be closed on the master, got %+v %v", issue, err)
	}
	eventually(t, "the server's log on the master", func() bool {
		events, _ := os.ReadFile(filepath.Join(run.RunDir, ipc.EventsLog))
		return strings.Contains(string(events), `"delivered"`) && strings.Count(string(events), "run queued") == 1
	})
	if f.master.tools.count(func(c runnerCall) bool { return c.Name == "treehouse" }) != 0 {
		t.Fatal("the master used a worktree for a server's run")
	}
}

func TestNamedRunsAreQueuedByAFullServer(t *testing.T) {
	f := newRealm(t, 1)
	f.startOnServer("server1")
	second := f.dispatch("server1")
	f.waitRun(second.ID, "queued on the server", func(r model.Run) bool {
		return r.Status == model.RunQueued && r.Handoff == "" && r.Owner == "server1" && strings.Contains(r.StatusMsg, "the only slot")
	})
}

func TestAutoRunsGoWhereThereIsASlot(t *testing.T) {
	f := newRealm(t, 1, 1)
	f.master.tools.set(func() { f.master.tools.verdict = "saturated" })
	hosts := map[string]bool{}
	for range 2 {
		run := f.dispatch("auto")
		hosts[f.waitStatus(run.ID, model.RunWorking).Owner] = true
	}
	if !hosts["server1"] || !hosts["server2"] {
		t.Fatalf("expected one run on each server, got %v", hosts)
	}
	third := f.dispatch("auto")
	waiting := f.waitRun(third.ID, "waiting on the master", func(r model.Run) bool { return strings.Contains(r.StatusMsg, "max concurrency (1/1)") })
	if waiting.Owner != "" || waiting.Status != model.RunQueued {
		t.Fatalf("a full fleet must leave the run on the master: %+v", waiting)
	}
	f.master.tools.set(func() { f.master.tools.verdict = "free" })
	f.master.d.TriggerTick()
	if got := f.waitStatus(third.ID, model.RunWorking); got.Owner != "" || got.AssignedHost != "local" {
		t.Fatalf("expected the run on the master itself, got %+v", got)
	}
}

func TestServerRefusesAnAutoRunWhenItIsFuller(t *testing.T) {
	f := newRealm(t, 1)
	f.master.tools.set(func() { f.master.tools.verdict = "saturated" })
	f.startOnServer("server1")
	f.master.d.serverLink("server1").Update(func(s *ipc.ServerState) { s.MaxRuns = 5 })
	run := f.dispatch("auto")
	f.waitRun(run.ID, "back on the master", func(r model.Run) bool {
		return r.Owner == "" && r.Handoff == "" && r.Status == model.RunQueued && r.AssignedHost == "" && f.wires["server1"].requests("server.submit") == 2
	})
	if _, err := f.servers["server1"].st.GetRun(run.ID); err == nil {
		t.Fatal("the server kept a run it refused")
	}
}

func TestRunWaitsForAServerThatLacksItsHarness(t *testing.T) {
	f := newRealm(t, 1)
	run := f.dispatch("server1", func(r *model.DispatchRequest) { r.Harness = "codex" })
	f.waitStatus(run.ID, model.RunWorking)
	srv := f.servers["server1"]
	srv.tools.set(func() { srv.tools.missing["claude"] = true })
	second := f.dispatch("server1")
	f.waitRun(second.ID, "waiting for the harness", func(r model.Run) bool {
		return r.Owner == "" && strings.Contains(r.StatusMsg, "does not have claude")
	})
}

func TestLostSubmitReplyGivesOneRunAndKeepsItsLogs(t *testing.T) {
	f := newRealm(t, 1)
	f.wires["server1"].rule("server.submit", wireRule{dropReply: true, times: 2})
	f.wires["server1"].rule("server.changes", wireRule{hold: make(chan struct{})})
	run := f.dispatch("server1")
	mirror := f.waitRun(run.ID, "accepted", func(r model.Run) bool { return r.Owner == "server1" && r.Handoff == "" })
	if got := f.wires["server1"].requests("server.submit"); got != 3 {
		t.Fatalf("expected the same submit three times, got %d", got)
	}
	runs, _ := f.servers["server1"].st.ListRuns(storeAll)
	if len(runs) != 1 {
		t.Fatalf("expected one run, got %d", len(runs))
	}
	f.servers["server1"].waitFor(mirror.ID, model.RunWorking)
	events, _ := os.ReadFile(filepath.Join(runs[0].RunDir, ipc.EventsLog))
	if strings.Count(string(events), "received from the master") != 1 || strings.Count(string(events), "run queued") != 1 {
		t.Fatalf("a repeated submit reset or repeated the log:\n%s", events)
	}
}

func TestCancelWhileSending(t *testing.T) {
	for name, tc := range map[string]struct {
		rule    wireRule
		arrived bool
	}{
		"never arrived": {rule: wireRule{blockRequest: true}},
		"arrived":       {rule: wireRule{dropReply: true}, arrived: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRealm(t, 1)
			srv := f.servers["server1"]
			f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
			f.wires["server1"].rule("server.submit", tc.rule)
			run := f.dispatch("server1")
			f.waitRun(run.ID, "sending", func(r model.Run) bool { return r.Handoff == model.HandoffSending })
			if tc.arrived {
				srv.waitFor(run.ID, model.RunWorking)
			}
			if _, err := f.client.SuspendRun(context.Background(), run.ID); err == nil || !strings.Contains(err.Error(), "being sent to server1") {
				t.Fatalf("other commands must wait, got %v", err)
			}
			if got, err := f.client.CancelRun(context.Background(), run.ID); err != nil || got.Handoff != model.HandoffWithdrawing {
				t.Fatalf("unexpected cancel answer %+v %v", got, err)
			}
			f.wires["server1"].clear("server.changes")
			f.waitStatus(run.ID, model.RunCancelled)
			if got := len(srv.tools.returns()); tc.arrived && got != 1 || !tc.arrived && got != 0 {
				t.Fatalf("returned %d worktrees", got)
			}
			if _, err := srv.st.GetRun(run.ID); (err == nil) != tc.arrived {
				t.Fatalf("unexpected record on the server: %v", err)
			}
		})
	}
}

func TestAcceptedReplyAfterWithdrawStillCloses(t *testing.T) {
	f := newRealm(t, 1)
	srv := f.servers["server1"]
	late := wireRule{hold: make(chan struct{}), held: make(chan struct{}), times: 1}
	f.wires["server1"].rule("server.changes", wireRule{hold: make(chan struct{})})
	f.wires["server1"].rule("server.submit", late)
	run := f.dispatch("server1")
	<-late.held
	srv.waitFor(run.ID, model.RunWorking)
	if _, err := f.client.CloseRun(context.Background(), run.ID, true); err != nil {
		t.Fatal(err)
	}
	close(late.hold)
	if got := f.waitStatus(run.ID, model.RunCancelled); got.WorktreePath != "" || len(srv.tools.returns()) != 1 {
		t.Fatalf("expected the server to clean up, got %+v", got)
	}
	if got := srv.run(run.ID); got.Status != model.RunCancelled {
		t.Fatalf("the server kept running it: %s", got.Status)
	}
}

func TestEpochChangeWhileSending(t *testing.T) {
	t.Run("arrived and restored from manifests", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		f.loseState("server1", false)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitStatus(run.ID, model.RunWorking)
		if got.RexBlockID != orig.RexBlockID || got.WorktreePath != orig.WorktreePath {
			t.Fatalf("expected restored run to keep its block and worktree: orig=%+v got=%+v", orig, got)
		}
	})

	t.Run("arrived and lost state re-adopts live agent", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		f.loseState("server1", true)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitStatus(run.ID, model.RunWorking)
		if got.RexBlockID != orig.RexBlockID {
			t.Fatalf("expected live agent block %q to be re-adopted without starting a second agent, got %q", orig.RexBlockID, got.RexBlockID)
		}
		if got.WorktreePath != orig.WorktreePath {
			t.Fatalf("expected existing worktree %q to be preserved, got %q", orig.WorktreePath, got.WorktreePath)
		}
		if opens := srv.tools.count(func(c runnerCall) bool {
			return c.Name == "rex" && len(c.Args) >= 2 && c.Args[0] == "window" && c.Args[1] == "new"
		}); opens != 1 {
			t.Fatalf("expected exactly 1 agent window opened, got %d", opens)
		}
	})

	t.Run("arrived and agent died reuses existing worktree with recovery prompt", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		srv.tools.set(func() {
			delete(srv.tools.blocks, orig.RexBlockID)
			delete(srv.tools.windows, orig.RexWindowID)
		})
		f.loseState("server1", true)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitStatus(run.ID, model.RunWorking)
		if got.WorktreePath != orig.WorktreePath {
			t.Fatalf("expected existing worktree %q to be reused, got %q", orig.WorktreePath, got.WorktreePath)
		}
		if gets := srv.tools.count(func(c runnerCall) bool { return c.Name == "treehouse" && len(c.Args) >= 1 && c.Args[0] == "get" }); gets != 1 {
			t.Fatalf("expected existing worktree to be reused instead of leasing a second one, treehouse get count=%d", gets)
		}
		rec := srv.run(run.ID)
		if _, err := os.Stat(filepath.Join(rec.RunDir, resumePromptFileName)); err != nil {
			t.Fatalf("expected recovery prompt to be written when reusing existing worktree: %v", err)
		}
	})

	t.Run("arrived and lost state re-adopts even when harness check fails", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		srv.tools.set(func() { srv.tools.missing["claude"] = true })
		f.loseState("server1", true)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitStatus(run.ID, model.RunWorking)
		if got.Owner != "server1" || got.RexBlockID != orig.RexBlockID {
			t.Fatalf("expected live agent %q to be re-adopted despite missing harness check, got %+v", orig.RexBlockID, got)
		}
	})

	t.Run("recovered worktree is preserved when provision fails permanently", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		srv.tools.set(func() {
			delete(srv.tools.blocks, orig.RexBlockID)
			delete(srv.tools.windows, orig.RexWindowID)
			srv.tools.opened = func([]string) error { return errors.New("rex window refused") }
		})
		f.loseState("server1", true)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitStatus(run.ID, model.RunParked)
		rec := srv.run(run.ID)
		if rec.WorktreePath != orig.WorktreePath || got.WorktreePath != orig.WorktreePath {
			t.Fatalf("expected recovered worktree %q preserved on provision failure, got=%q rec=%q", orig.WorktreePath, got.WorktreePath, rec.WorktreePath)
		}
		if returned := srv.tools.returns(); len(returned) != 0 {
			t.Fatalf("expected recovered worktree not to be returned, got returns=%v", returned)
		}
	})

	t.Run("arrived and agent died keeps recovered worktree when harness check fails", func(t *testing.T) {
		f := newRealm(t, 1)
		srv := f.servers["server1"]
		f.wires["server1"].rule("server.changes", wireRule{dropReply: true})
		f.wires["server1"].rule("server.submit", wireRule{dropReply: true})
		run := f.dispatch("server1")
		orig := srv.waitFor(run.ID, model.RunWorking)
		srv.tools.set(func() {
			delete(srv.tools.blocks, orig.RexBlockID)
			delete(srv.tools.windows, orig.RexWindowID)
			srv.tools.missing["claude"] = true
		})
		f.loseState("server1", true)
		f.wires["server1"].clear("server.submit")
		f.wires["server1"].clear("server.changes")
		got := f.waitRun(run.ID, "accepted on server1 with recovered worktree", func(r model.Run) bool {
			return r.Owner == "server1" && r.Handoff == "" && r.WorktreePath == orig.WorktreePath
		})
		if got.Owner != "server1" || srv.run(run.ID).WorktreePath != orig.WorktreePath {
			t.Fatalf("expected server1 to keep recovered worktree %q despite missing harness, got=%+v", orig.WorktreePath, got)
		}
		if returned := srv.tools.returns(); len(returned) != 0 {
			t.Fatalf("expected recovered worktree not returned, got %v", returned)
		}
	})
}
