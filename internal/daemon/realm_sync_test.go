package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/usage"
)

var storeAll = store.RunFilter{}

func TestServerFinishesWhileTheMasterIsStopped(t *testing.T) {
	f := newRealm(t, 1)
	srv := f.servers["server1"]
	mirror, record := f.startOnServer("server1")
	waiting := f.dispatch("server1")
	f.waitRun(waiting.ID, "queued on the server", func(r model.Run) bool { return r.Owner == "server1" && r.Handoff == "" })
	f.master.stop()
	srv.setBlock(record, "idle")
	srv.waitFor(mirror.ID, model.RunIdle)
	srv.tools.set(func() { srv.tools.prs[record.Branch] = "MERGED" })
	srv.d.TriggerDeliveryCheck(mirror.ID)
	srv.waitFor(mirror.ID, model.RunFinished)
	srv.waitFor(waiting.ID, model.RunWorking)
	f.startMaster()
	if got := f.waitStatus(mirror.ID, model.RunFinished); got.WorktreePath != "" || len(srv.tools.returns()) != 1 {
		t.Fatalf("expected the finished run with its worktree returned, got %+v", got)
	}
	f.waitStatus(waiting.ID, model.RunWorking)
	eventually(t, "the log to arrive", func() bool {
		events, _ := os.ReadFile(filepath.Join(mirror.RunDir, ipc.EventsLog))
		return strings.Contains(string(events), "delivered")
	})
}

func TestUpdatesFlowAfterServerRestartsAndStateLoss(t *testing.T) {
	for name, lose := range map[string]bool{"restart": false, "state lost": true} {
		t.Run(name, func(t *testing.T) {
			f := newRealm(t, 1)
			srv := f.servers["server1"]
			mirror, record := f.startOnServer("server1")
			before := f.waitLink("server1", link.Ready).Epoch
			if lose {
				f.loseState("server1", false)
			} else {
				srv.stop()
				srv.start()
			}
			eventually(t, "the link to come back", func() bool {
				status := f.master.d.serverLink("server1").Status()
				return status.State == link.Ready && (status.Epoch != before) == lose
			})
			srv.setBlock(record, "idle")
			f.waitStatus(mirror.ID, model.RunIdle)
			parked, err := f.client.SuspendRun(context.Background(), mirror.ID)
			if err != nil || parked.Status != model.RunParked || parked.Owner != "server1" {
				t.Fatalf("suspend after the restart: %+v %v", parked, err)
			}
		})
	}
}

func TestLostRunsAreMarkedFailed(t *testing.T) {
	f := newRealm(t, 1)
	mirror, record := f.startOnServer("server1")
	f.loseState("server1", true)
	got := f.waitStatus(mirror.ID, model.RunFailed)
	if got.Owner != "" || !strings.Contains(got.ErrorMsg, "server1 lost this run") || !strings.Contains(got.ErrorMsg, record.WorktreePath) {
		t.Fatalf("unexpected record %+v", got)
	}
}

func TestStaleChangesDoNotUndoACommand(t *testing.T) {
	f := newRealm(t, 1)
	srv := f.servers["server1"]
	mirror, record := f.startOnServer("server1")
	stale := wireRule{hold: make(chan struct{}), held: make(chan struct{}), times: 1}
	f.wires["server1"].rule("server.changes", stale)
	f.wires["server1"].cut(false)
	<-stale.held
	parked, err := func() (model.Run, error) {
		client := srv.asMaster(testMaster)
		run := mustAsk[model.Run](client, "run.suspend", ipc.RunIDParams{ID: record.ID})
		epoch := mustAsk[ipc.ServerHello](client, "server.hello", nil).Epoch
		return f.master.d.applyReply(serverRefFor("server1"), epoch, run)
	}()
	if err != nil || parked.Status != model.RunParked {
		t.Fatalf("unexpected reply %+v %v", parked, err)
	}
	close(stale.hold)
	f.waitLink("server1", link.Ready)
	if got := f.master.run(mirror.ID); got.Status != model.RunParked {
		t.Fatalf("an older answer undid the suspend: %s", got.Status)
	}
}

func TestForwardedCommandsAnswerWithTheMirror(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	mirror, record := f.startOnServer("server1")
	parked, err := f.client.SuspendRun(ctx, mirror.ID)
	if err != nil || parked.Status != model.RunParked || parked.AssignedHost != "server1" || parked.RunDir != mirror.RunDir {
		t.Fatalf("suspend: %+v %v", parked, err)
	}
	res, err := f.client.ResumeAllRuns(ctx, false)
	if err != nil || len(res.Resumed) != 1 || res.Resumed[0].AssignedHost != "server1" {
		t.Fatalf("resume --all: %+v %v", res, err)
	}
	closed, err := f.client.CloseRun(ctx, mirror.ID, true)
	if err != nil || closed.Run.Status != model.RunCancelled || closed.Run.Owner != "server1" {
		t.Fatalf("close: %+v %v", closed, err)
	}
	if got := f.servers["server1"].tools.returns(); len(got) != 1 || got[0] != record.WorktreePath {
		t.Fatalf("returned %v", got)
	}
	if _, err := f.client.SuspendRun(ctx, mirror.ID); err == nil || !strings.Contains(err.Error(), "terminal status") {
		t.Fatalf("a refusal must come through as it is, got %v", err)
	}
}

func TestOfflineServer(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	mirror, _ := f.startOnServer("server1")
	f.wires["server1"].cut(true)
	f.waitLink("server1", link.Offline)
	before := f.master.run(mirror.ID)
	calls := f.master.tools.count(func(runnerCall) bool { return true })
	for name, call := range map[string]func() error{
		"suspend": func() error { _, err := f.client.SuspendRun(ctx, mirror.ID); return err },
		"close":   func() error { _, err := f.client.CloseRun(ctx, mirror.ID, true); return err },
		"cancel":  func() error { _, err := f.client.CancelRun(ctx, mirror.ID); return err },
	} {
		if err := call(); err == nil || err.Error() != "server1 is offline; try again when it is back" {
			t.Fatalf("%s: unexpected answer %v", name, err)
		}
	}
	if f.master.tools.count(func(c runnerCall) bool {
		return c.Name != "resource-monitor-axi" && (c.Name != "rex" || c.Args[0] != "hosts")
	}) > calls {
		t.Fatal("a refused command ran something")
	}
	if got := f.master.run(mirror.ID); got.Rev != before.Rev || got.Status != before.Status {
		t.Fatalf("a refused command changed the record: %+v", got)
	}
	shown, err := f.client.GetRun(ctx, mirror.ID)
	if err != nil || shown.Status != model.RunDisconnected || shown.PreDisconnectStatus != model.RunWorking || !strings.Contains(shown.StatusMsg, "server1 is offline") {
		t.Fatalf("unexpected view %+v %v", shown, err)
	}
	named := f.dispatch("server1")
	f.waitRun(named.ID, "waiting", func(r model.Run) bool {
		return r.Owner == "" && strings.Contains(r.StatusMsg, "waiting for server1 to come online")
	})
	if got := f.waitStatus(f.dispatch("auto").ID, model.RunWorking); got.Owner != "" {
		t.Fatalf("an auto run must go elsewhere, got %+v", got)
	}
	f.wires["server1"].cut(false)
	f.waitLink("server1", link.Ready)
	if shown, _ := f.client.GetRun(ctx, mirror.ID); shown.Status != model.RunWorking {
		t.Fatalf("the run must show as working again, got %s", shown.Status)
	}
	f.waitRun(named.ID, "handed over", func(r model.Run) bool { return r.Owner == "server1" && r.Handoff == "" })
}

func TestServersThatCannotBeUsed(t *testing.T) {
	f := newRealm(t, 1)
	bump := func(resp *ipc.Response) { resp.Data = []byte(`{"protocol":99,"version":"9.9.9","epoch":"x"}`) }
	f.wires["server1"].rule("server.hello", wireRule{rewrite: bump})
	f.wires["server1"].cut(false)
	if status := f.waitLink("server1", link.NeedsUpdate); status.Version != "9.9.9" {
		t.Fatalf("unexpected status %+v", status)
	}
	run := f.dispatch("server1")
	f.waitRun(run.ID, "waiting for the update", func(r model.Run) bool { return strings.Contains(r.StatusMsg, "dispatch server update server1") })
	if f.wires["server1"].requests("server.submit") != 0 {
		t.Fatal("a server that needs an update must get no runs")
	}
	f.wires["server1"].clear("server.hello")
	f.waitStatus(run.ID, model.RunWorking)

	srv := f.servers["server1"]
	srv.stop()
	saved, _ := config.Load(srv.home)
	if err := saved.Update(func(c *config.Config) { c.PairedMaster = "7f1f2c9e-0000-4000-8000-00000000000f" }); err != nil {
		t.Fatal(err)
	}
	srv.start()
	eventually(t, "the pairing to be reported", func() bool {
		status := f.master.d.serverLink("server1").Status()
		return status.State == link.Offline && strings.Contains(status.Detail, "paired with another master")
	})
}

func TestClosedIssuesReachTheServer(t *testing.T) {
	f := newRealm(t, 1)
	run := f.dispatch("server1", func(r *model.DispatchRequest) {
		r.Source, r.IssueID, r.NewIssue = "", "", &model.IssueDraft{Title: "Write notes"}
	})
	f.waitStatus(run.ID, model.RunWorking)
	srv := f.servers["server1"]
	srv.setBlock(srv.run(run.ID), "idle")
	f.waitStatus(run.ID, model.RunIdle)
	if _, err := f.master.st.SetIssueState("app", run.IssueID, model.IssueStateClosed); err != nil {
		t.Fatal(err)
	}
	if err := f.master.d.SweepDelivery(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.waitStatus(run.ID, model.RunFinished)
}

func TestFilesFollowTheServer(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	mirror, record := f.startOnServer("server1")
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(record.RunDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(name, want string) {
		t.Helper()
		if err := f.master.d.syncRunFiles(ctx, mirror.ID); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(filepath.Join(mirror.RunDir, name)); string(got) != want {
			t.Fatalf("%s: got %d bytes %.40q, want %d bytes", name, len(got), got, len(want))
		}
	}
	long := strings.Repeat("line\n", ipc.MaxFileChunk/4)
	started, err := os.ReadFile(filepath.Join(record.RunDir, ipc.DebugLog))
	if err != nil {
		t.Fatal(err)
	}
	long = string(started) + long
	put(ipc.DebugLog, long)
	put("artifacts/plan.md", "# one")
	expect(ipc.DebugLog, long)
	expect("artifacts/plan.md", "# one")
	before := f.wires["server1"].requests("run.file")
	expect("artifacts/plan.md", "# one")
	if f.wires["server1"].requests("run.file") != before {
		t.Fatal("unchanged files were copied again")
	}
	put(ipc.DebugLog, long+"more\n")
	expect(ipc.DebugLog, long+"more\n")
	put(ipc.DebugLog, "fresh\n")
	expect(ipc.DebugLog, "fresh\n")
	put("artifacts/plan.md", "# two")
	expect("artifacts/plan.md", "# two")
	if err := os.Symlink("/etc/hosts", filepath.Join(record.RunDir, "artifacts", "link.md")); err != nil {
		t.Fatal(err)
	}
	expect("artifacts/link.md", "")
	arts, err := f.master.st.ListArtifacts("app", mirror.ID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("unexpected artifacts %+v %v", arts, err)
	}
	put("artifacts/plan.md", "# three")
	srv := f.servers["server1"]
	srv.setBlock(record, "blocked")
	f.waitStatus(mirror.ID, model.RunBlocked)
	eventually(t, "the copy after the run blocked", func() bool {
		got, _ := os.ReadFile(filepath.Join(mirror.RunDir, "artifacts/plan.md"))
		return string(got) == "# three"
	})
}

func TestTokenCountsFollowTheServerWithoutTheTranscript(t *testing.T) {
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	f := newRealm(t, 1)
	mirror, record := f.startOnServer("server1")
	if record.HarnessSessionID == "" {
		t.Fatalf("the server run has no session id: %+v", record)
	}
	transcript := filepath.Join(claudeDir, "projects", "-work-app", record.HarnessSessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"id":"m1","content":"private words","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":70}}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	f.servers["server1"].setBlock(record, "idle")
	f.waitStatus(mirror.ID, model.RunIdle)
	copied := filepath.Join(mirror.RunDir, usage.FileName)
	eventually(t, "the token counts of the server run", func() bool {
		_, err := os.Stat(copied)
		return err == nil
	})
	raw, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"input_tokens":10,"output_tokens":5,"cache_read_tokens":70}` + "\n"; string(raw) != want {
		t.Fatalf("copied %q, want %q", raw, want)
	}
	got, ok := f.master.d.usage.Read(context.Background(), f.master.run(mirror.ID))
	if !ok || got != (usage.Usage{Input: 10, Output: 5, CacheRead: 70}) {
		t.Fatalf("the master reads %+v (found %v)", got, ok)
	}
}

func TestPruneRunsOnServersAndTheMaster(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	mirror, record := f.startOnServer("server1")
	if _, err := f.client.CloseRun(ctx, mirror.ID, true); err != nil {
		t.Fatal(err)
	}
	preview, err := f.client.Prune(ctx, ipc.PruneParams{All: true, SkipLogs: true})
	if err != nil || len(preview.Runs) != 1 || preview.Runs[0].Host != "server1" {
		t.Fatalf("unexpected preview %+v %v", preview, err)
	}
	if _, err := f.servers["server1"].st.GetRun(record.ID); err != nil {
		t.Fatal("a preview must not delete anything")
	}
	res, err := f.client.Prune(ctx, ipc.PruneParams{All: true, Apply: true, SkipLogs: true})
	if err != nil || len(res.Runs) != 1 || len(res.Warnings) != 0 {
		t.Fatalf("unexpected result %+v %v", res, err)
	}
	for name, m := range map[string]*machine{"server": f.servers["server1"], "master": f.master} {
		if _, err := m.st.GetRun(mirror.ID); err == nil {
			t.Fatalf("the %s kept the pruned run", name)
		}
	}
	if _, err := os.Stat(mirror.RunDir); !os.IsNotExist(err) {
		t.Fatalf("the master kept the run directory: %v", err)
	}
	f.wires["server1"].cut(true)
	f.waitLink("server1", link.Offline)
	res, err = f.client.Prune(ctx, ipc.PruneParams{All: true, SkipLogs: true})
	if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "server1: not pruned; it is offline") {
		t.Fatalf("an offline server must be named: %+v %v", res, err)
	}
}

func TestWakeReconnectsAtOnce(t *testing.T) {
	f := newRealm(t, 1)
	f.master.stop()
	f.master.ready = func(d *Daemon) {
		d.links.transport = f.wires
		d.links.pause = func(ctx context.Context, _ time.Duration) error { return pauseFor(ctx, time.Hour) }
	}
	f.startMaster()
	f.wires["server1"].cut(true)
	f.waitLink("server1", link.Connecting)
	f.master.d.handleWakeJump(time.Hour)
	f.waitLink("server1", link.Offline)
	f.wires["server1"].cut(false)
	f.master.d.handleWakeJump(time.Hour)
	f.waitLink("server1", link.Ready)
}
