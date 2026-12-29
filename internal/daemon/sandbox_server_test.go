package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type sandboxRealm struct {
	*realm
	boxes map[string]*fakeSandboxes
}

func newSandboxRealm(t *testing.T, prepare func(m *machine, boxes *fakeSandboxes)) sandboxRealm {
	t.Helper()
	r := sandboxRealm{boxes: map[string]*fakeSandboxes{}}
	r.realm = newRealmWith(t, func(m *machine) {
		r.boxes[m.tools.name] = giveSandboxes(m)
		if prepare != nil {
			prepare(m, r.boxes[m.tools.name])
		}
	}, 1)
	return r
}

func setSandbox(t *testing.T, m *machine, provider model.SandboxProvider) {
	t.Helper()
	cfg, err := config.Load(m.home)
	if err == nil {
		err = cfg.Update(func(c *config.Config) { c.Sandbox.Provider = provider })
	}
	if err != nil {
		t.Fatal(err)
	}
}

func sandboxEverywhere(t *testing.T) func(*machine, *fakeSandboxes) {
	return func(m *machine, _ *fakeSandboxes) { setSandbox(t, m, model.SandboxOpenShell) }
}

func (r sandboxRealm) queuedFor(id, why string) model.Run {
	r.t.Helper()
	return r.waitRun(id, "queued because "+why, func(run model.Run) bool {
		return run.Status == model.RunQueued && run.Handoff == "" && strings.Contains(run.StatusMsg, why)
	})
}

func TestASandboxedRunRunsOnAServer(t *testing.T) {
	r := newSandboxRealm(t, sandboxEverywhere(t))
	boxes := r.boxes["server1"]
	boxes.with(func() { boxes.artifacts["plan.md"] = "first plan"; boxes.blocked = []string{"example.com"} })
	mirror, record := r.startOnServer("server1")
	if mirror.Sandbox.Name != record.Sandbox.Name || mirror.Sandbox.Provider != model.SandboxOpenShell || len(boxes.one(t).agents) != 1 || len(r.boxes["master"].ops) != 0 {
		t.Fatalf("mirror %+v, record %+v, master did %v", mirror.Sandbox, record.Sandbox, r.boxes["master"].ops)
	}
	fetched := func(name, want string) {
		t.Helper()
		eventually(t, name+" to be "+want, func() bool {
			data, _ := os.ReadFile(filepath.Join(mirror.RunDir, name))
			return string(data) == want
		})
	}
	r.servers["server1"].setBlock(record, "idle")
	fetched("artifacts/plan.md", "first plan")
	fetched(ipc.SandboxBlocked, "example.com\n")

	boxes.with(func() { boxes.artifacts["plan.md"] = "second plan" })
	if err := r.client.SyncRunFiles(context.Background(), mirror.ID); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(mirror.RunDir, "artifacts/plan.md")); string(data) != "second plan" {
		t.Fatalf("a requested copy is %q", data)
	}

	if _, err := r.client.CloseRun(context.Background(), mirror.ID, false); err != nil {
		t.Fatal(err)
	}
	if run := r.waitRun(mirror.ID, "closed", func(run model.Run) bool { return run.Status.IsTerminal() }); run.HasWorkspace() || len(boxes.state.boxes) != 0 {
		t.Fatalf("the closed run keeps %+v", run.Sandbox)
	}
	if n := r.servers["server1"].tools.count(func(c runnerCall) bool { return c.Name == "treehouse" }); n != 0 {
		t.Fatal("the server leased a worktree")
	}
}

func TestAServerThatIsNotReadyGetsNoSandboxedRun(t *testing.T) {
	r := newSandboxRealm(t, func(m *machine, _ *fakeSandboxes) {
		if m.tools.name == "master" {
			setSandbox(t, m, model.SandboxOpenShell)
		}
	})
	run := r.dispatch("server1")
	r.queuedFor(run.ID, "server1: openshell sandboxes are not set up there; run 'dispatch sandbox setup openshell --host server1'")
	if n := r.wires["server1"].requests("server.submit"); n != 0 {
		t.Fatalf("the run was sent %d times", n)
	}
	boxes := r.boxes["server1"]
	boxes.with(func() { boxes.problem = "openshell is stopped" })
	setSandbox(t, r.servers["server1"], model.SandboxOpenShell)
	r.servers["server1"].d.TriggerTick()
	r.queuedFor(run.ID, "server1: openshell is stopped; run 'fix it'")

	boxes.with(func() { boxes.problem = "" })
	r.servers["server1"].d.refreshSandbox(context.Background(), model.SandboxOpenShell, "claude")
	r.waitStatus(run.ID, model.RunWorking)
}

func TestARefusedSandboxedRunIsNotSentAgainUntilTheServerChanges(t *testing.T) {
	r := newSandboxRealm(t, sandboxEverywhere(t))
	eventually(t, "the server to be ready", func() bool {
		status := r.master.d.serverLink("server1").Status()
		return model.SandboxProblem(status.Server.Sandboxes, model.SandboxOpenShell, "claude") == ""
	})
	wire := r.wires["server1"]
	wire.rule("server.submit", wireRule{refusal: &ipc.Response{Error: "openshell was stopped", Code: store.CodeNoSandbox}})
	run := r.dispatch("server1")
	r.queuedFor(run.ID, "openshell was stopped")
	for range 5 {
		if err := r.client.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := wire.requests("server.submit"); n != 1 {
		t.Fatalf("the run was sent %d times", n)
	}
}

func TestAServerThatNeedsASandboxRefusesPlainRuns(t *testing.T) {
	r := newSandboxRealm(t, func(m *machine, _ *fakeSandboxes) {
		if m.tools.name == "server1" {
			setSandbox(t, m, model.SandboxOpenShell)
		}
	})
	run := r.dispatch("server1")
	r.queuedFor(run.ID, "runs agents only in a sandbox")
	server := r.servers["server1"]
	client := ipc.NewMasterClient(server.cfg.SocketPath(), testMaster)
	epoch, err := server.st.Epoch()
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Call(context.Background(), "server.submit", testSubmission(epoch, "run-9"), nil)
	if ipc.ErrorCode(err) != store.CodeNeedsSandbox {
		t.Fatalf("submit answered %v", err)
	}
	if err := os.WriteFile(filepath.Join(server.home, "config.yaml"), []byte("sandbox:\n  provider: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Call(context.Background(), "server.submit", testSubmission(epoch, "run-9"), nil); ipc.ErrorCode(err) != store.CodeNeedsSandbox {
		t.Fatalf("submit with an unreadable setting answered %v", err)
	}
}

func TestAServerThatReportsNoSandboxesGetsNone(t *testing.T) {
	run := testSubmission("", "run-1").Run
	run.Sandbox.Provider = model.SandboxOpenShell
	older := ipc.ServerState{Harnesses: []string{"claude"}}
	if why := sandboxOnServer("server1", run, older); !strings.Contains(why, "not set up there") {
		t.Fatalf("an older server was accepted: %q", why)
	}
	run.Sandbox.Provider = model.SandboxNone
	if why := sandboxOnServer("server1", run, older); why != "" {
		t.Fatalf("a plain run was refused: %q", why)
	}
}

func TestAdoptedSandboxedRunRestoresHomeAndSkipsRefusal(t *testing.T) {
	r := newSandboxRealm(t, sandboxEverywhere(t))
	srv := r.servers["server1"]
	boxes := r.boxes["server1"]
	r.wires["server1"].rule("server.changes", wireRule{dropReply: true})
	r.wires["server1"].rule("server.submit", wireRule{dropReply: true})
	run := r.dispatch("server1")
	orig := srv.waitFor(run.ID, model.RunWorking)

	boxes.with(func() {
		boxes.artifacts["plan.md"] = "after reset"
		boxes.state.boxes[orig.Sandbox.Name].dirty = 1
		boxes.problem = "openshell is stopped"
	})
	srv.d.forgetReadiness(model.SandboxOpenShell)
	r.loseState("server1", true)
	r.wires["server1"].clear("server.submit")
	r.wires["server1"].clear("server.changes")

	got := r.waitStatus(run.ID, model.RunWorking)
	rec := srv.run(run.ID)
	if got.RexBlockID != orig.RexBlockID || rec.Owner != "" || got.Owner != "server1" {
		t.Fatalf("expected live sandboxed agent %q to be re-adopted on server1, got=%+v rec=%+v", orig.RexBlockID, got, rec)
	}
	if rec.Sandbox.Home != fakeHome {
		t.Fatalf("expected re-adopted sandbox Home %q, got %q", fakeHome, rec.Sandbox.Home)
	}
	if err := r.client.SyncRunFiles(context.Background(), run.ID); err != nil {
		t.Fatalf("SyncRunFiles failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(got.RunDir, "artifacts/plan.md")); err != nil || string(data) != "after reset" {
		t.Fatalf("expected re-adopted artifact sync, got %q err=%v", data, err)
	}
	res, err := r.client.CloseRun(context.Background(), run.ID, false)
	if err != nil {
		t.Fatalf("CloseRun returned error: %v", err)
	}
	if !res.NeedsForce {
		t.Fatalf("expected non-forced close to refuse deleting dirty re-adopted sandbox, got %+v", res)
	}
	boxes.with(func() {
		if len(boxes.state.boxes) != 1 {
			t.Fatalf("dirty re-adopted sandbox was deleted: %v", boxes.ops)
		}
	})
}

func TestRecoveredStoppedSandboxAcceptedWhenReadinessFails(t *testing.T) {
	r := newSandboxRealm(t, sandboxEverywhere(t))
	srv := r.servers["server1"]
	boxes := r.boxes["server1"]
	r.wires["server1"].rule("server.changes", wireRule{dropReply: true})
	r.wires["server1"].rule("server.submit", wireRule{dropReply: true})
	run := r.dispatch("server1")
	orig := srv.waitFor(run.ID, model.RunWorking)

	srv.tools.set(func() {
		delete(srv.tools.blocks, orig.RexBlockID)
		delete(srv.tools.windows, orig.RexWindowID)
	})
	boxes.with(func() {
		boxes.problem = "openshell is stopped"
	})
	srv.d.forgetReadiness(model.SandboxOpenShell)
	r.loseState("server1", true)
	r.wires["server1"].clear("server.submit")
	r.wires["server1"].clear("server.changes")

	mirror := r.waitRun(run.ID, "accepted on server1 despite sandbox problem", func(run model.Run) bool {
		return run.Owner == "server1" && run.Handoff == "" && run.Status == model.RunQueued
	})
	rec := srv.run(run.ID)
	if rec.Sandbox.Name != orig.Sandbox.Name || !rec.Sandbox.Launched {
		t.Fatalf("expected server1 to keep recovered sandbox %q, got mirror=%+v rec=%+v", orig.Sandbox.Name, mirror.Sandbox, rec.Sandbox)
	}

	boxes.with(func() { boxes.problem = "" })
	srv.d.refreshSandbox(context.Background(), model.SandboxOpenShell, "claude")
	r.waitStatus(run.ID, model.RunWorking)
	if boxes.one(t).starts < 2 {
		t.Fatalf("expected recovered sandbox to resume once ready, ops=%v", boxes.ops)
	}
}

func TestForgetReadinessWhileTheSandboxIsRead(t *testing.T) {
	r := newSandboxRealm(t, sandboxEverywhere(t))
	d := r.servers["server1"].d
	d.refreshSandbox(context.Background(), model.SandboxOpenShell, "claude")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			d.sandboxProblem(context.Background(), model.SandboxOpenShell, "claude")
		}
	}()
	for range 200 {
		d.forgetReadiness(model.SandboxOpenShell)
	}
	<-done
}
