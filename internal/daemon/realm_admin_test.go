package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (f *realm) oldRun(id, host string, status model.RunStatus, worktree string) model.Run {
	f.t.Helper()
	now := time.Now().UTC()
	run, err := f.master.st.CreateRun(model.Run{
		Sandbox: model.RunSandbox{Provider: model.SandboxNone},
		ID:      id, Project: "app", Source: "github", IssueID: "4", Task: model.TaskImplement, Harness: "claude",
		AssignedHost: host, RequestedHost: host, RexHost: "server1", Status: status, WorktreePath: worktree, Branch: "dispatch/4-" + id, CreatedAt: now,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, ipc.TaskPrompt), []byte("old task"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return run
}

func TestSnapshotShowsTheLinkAsItIsNow(t *testing.T) {
	f := newRealm(t, 1)
	stale := []model.HostMetrics{{Alias: "server1", Host: "server1.local", Link: model.LinkNotSetUp}}
	f.master.d.mu.Lock()
	f.master.d.lastHosts = stale
	f.master.d.mu.Unlock()
	hosts := f.master.d.Snapshot().Hosts
	at := slices.IndexFunc(hosts, func(h model.HostMetrics) bool { return h.Alias == "server1" })
	if at < 0 || hosts[at].Link != string(link.Ready) || hosts[at].MaxRuns != 1 {
		t.Fatalf("expected the live link state, got %+v", hosts)
	}
	if stale[0].Link != model.LinkNotSetUp {
		t.Fatal("the snapshot must not change the daemon's own list")
	}
}

func TestImportContinuesWhereItStopped(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	f.oldRun("run-a", "server1.local", model.RunParked, "/wt/old/a")
	f.oldRun("run-b", "server1", model.RunFinished, "/wt/old/b")
	f.oldRun("run-c", "server1.local", model.RunFinished, "")
	f.oldRun("run-d", "other", model.RunParked, "/wt/old/d")
	f.wires["server1"].rule("server.import", wireRule{dropReply: true, times: 1})
	first, err := f.client.ImportToServer(ctx, "server1")
	if err != nil || len(first.Imported) != 1 || len(first.Failed) != 1 {
		t.Fatalf("unexpected first import %+v %v", first, err)
	}
	if _, err := f.client.ImportToServer(ctx, "server1"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-a", "run-b"} {
		mirror := f.waitRun(id, "handed over", func(r model.Run) bool { return r.Owner == "server1" })
		record := f.servers["server1"].run(id)
		if mirror.AssignedHost != "server1" || record.AssignedHost != "local" || record.Repo.Path != "/srv/app" || record.MasterID != testMaster {
			t.Fatalf("unexpected records %+v %+v", mirror, record)
		}
		if task, _ := os.ReadFile(filepath.Join(record.RunDir, ipc.TaskPrompt)); string(task) != "old task" {
			t.Fatalf("the task prompt did not travel: %q", task)
		}
	}
	for _, id := range []string{"run-c", "run-d"} {
		if got := f.master.run(id); got.Owner != "" {
			t.Fatalf("%s must stay on the master", id)
		}
	}
	if third, err := f.client.ImportToServer(ctx, "server1"); err != nil || len(third.Imported)+len(third.Failed) != 0 {
		t.Fatalf("nothing should be left: %+v %v", third, err)
	}
	if resumed, err := f.client.ResumeRun(ctx, "run-a"); err != nil || resumed.Status != model.RunWorking {
		t.Fatalf("an imported run must resume on its server: %+v %v", resumed, err)
	}
	if _, err := f.client.CleanupRun(ctx, "run-b"); err != nil {
		t.Fatal(err)
	}
	if got := f.servers["server1"].tools.returns(); len(got) != 1 || got[0] != "/wt/old/b" {
		t.Fatalf("returned %v", got)
	}
}

func TestForgetServer(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	mirror, _ := f.startOnServer("server1")
	if _, err := f.client.ForgetServer(ctx, "server1", false); err == nil || !strings.Contains(err.Error(), "1 unfinished run") {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if got := f.master.d.serverLink("server1").Status().State; got != link.Ready {
		t.Fatalf("a refusal must not touch the link, it is %s", got)
	}
	if saved, _ := config.Load(f.master.home); !saved.Hosts[0].Server || saved.Hosts[0].Socket == "" {
		t.Fatalf("a refusal must keep the server: %+v", saved.Hosts[0])
	}
	f.wires["server1"].cut(true)
	cancelled, err := f.client.ForgetServer(ctx, "server1", true)
	if err != nil || len(cancelled) != 1 {
		t.Fatalf("unexpected result %v %v", cancelled, err)
	}
	if got := f.master.run(mirror.ID); got.Status != model.RunCancelled || got.Owner != "" || !strings.Contains(got.StatusMsg, "server1 was removed") {
		t.Fatalf("unexpected record %+v", got)
	}
	servers, err := f.client.ListServers(ctx)
	if err != nil || len(servers) != 1 || servers[0].Link != model.LinkNotSetUp {
		t.Fatalf("unexpected servers %+v %v", servers, err)
	}
	run := f.dispatch("server1")
	f.waitRun(run.ID, "waiting for setup", func(r model.Run) bool { return strings.Contains(r.StatusMsg, "dispatch server setup server1") })
}

func TestLimitReachesTheServer(t *testing.T) {
	f := newRealm(t, 1)
	ctx := context.Background()
	f.startOnServer("server1")
	second := f.dispatch("server1")
	f.waitRun(second.ID, "queued there", func(r model.Run) bool { return r.Owner == "server1" && r.Handoff == "" })
	state, err := f.client.LimitServer(ctx, "server1", new(2))
	if err != nil || state.MaxRuns != 2 {
		t.Fatalf("unexpected state %+v %v", state, err)
	}
	f.waitStatus(second.ID, model.RunWorking)
	servers, err := f.client.ListServers(ctx)
	if err != nil || servers[0].MaxRuns != 2 || servers[0].Link != "ready" || servers[0].Version == "" && f.master.cfg.AppVersion != "" {
		t.Fatalf("unexpected servers %+v %v", servers, err)
	}
	if state, err = f.client.LimitServer(ctx, "server1", nil); err != nil || state.MaxRuns != config.DefaultMaxRuns {
		t.Fatalf("default must reset the limit: %+v %v", state, err)
	}
	f.wires["server1"].cut(true)
	f.waitLink("server1", link.Offline)
	if _, err := f.client.LimitServer(ctx, "server1", new(4)); err == nil || !strings.Contains(err.Error(), "is offline") {
		t.Fatalf("expected the offline answer, got %v", err)
	}
}
