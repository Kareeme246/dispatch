package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestServerAnswersOnlyItsMaster(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	stranger := srv.asMaster("7f1f2c9e-0000-4000-8000-000000000002")
	for _, method := range []string{"server.hello", "server.changes", "server.submit", "run.close", "snapshot"} {
		if _, err := ask[json.RawMessage](stranger, method, map[string]string{"id": "x"}); ipc.ErrorCode(err) != ipc.CodeWrongMaster {
			t.Fatalf("%s: expected wrong_master, got %v", method, err)
		}
	}
	master := srv.asMaster(testMaster)
	for method, code := range map[string]string{"snapshot": ipc.CodeNotAllowed, "stop": ipc.CodeNotAllowed, "run.start": ipc.CodeNotAllowed, "run.focus": ipc.CodeNotAllowed} {
		if _, err := ask[json.RawMessage](master, method, map[string]string{"id": "x"}); ipc.ErrorCode(err) != code {
			t.Fatalf("%s: expected %s, got %v", method, code, err)
		}
	}
	if _, err := ask[model.Run](master, "run.close", ipc.CloseRunParams{ID: "nope"}); ipc.ErrorCode(err) != ipc.CodeNotFound {
		t.Fatalf("expected not_found, got %v", err)
	}
	if hello := mustAsk[ipc.ServerHello](master, "server.hello", nil); hello.Protocol != ipc.Protocol || hello.Epoch == "" {
		t.Fatalf("unexpected hello %+v", hello)
	}
	if _, err := srv.d.DispatchRun(context.Background(), model.DispatchRequest{Project: "app", Source: "github", IssueID: "1"}); err == nil || !strings.Contains(err.Error(), "start runs on its master") {
		t.Fatalf("expected run start to be refused, got %v", err)
	}
	if _, err := ipc.NewClient(srv.cfg.SocketPath()).Snapshot(context.Background()); err != nil {
		t.Fatalf("the server's own commands must keep working: %v", err)
	}

	plain := newMachine(t, "plain", nil).start()
	if _, err := ask[ipc.ServerHello](plain.asMaster(testMaster), "server.hello", nil); ipc.ErrorCode(err) != ipc.CodeNotServer {
		t.Fatalf("expected not_server, got %v", err)
	}
}

func TestServerStartsRunsUpToItsLimit(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	epoch := mustAsk[ipc.ServerHello](master, "server.hello", nil).Epoch

	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-1"))
	first := srv.waitFor("run-1", model.RunWorking)
	if first.AssignedHost != "local" || !strings.HasPrefix(first.WorktreePath, "/wt/server1/") || first.RunDir == "" {
		t.Fatalf("unexpected run %+v", first)
	}
	if task, _ := os.ReadFile(filepath.Join(first.RunDir, ipc.TaskPrompt)); string(task) != "Do the work" {
		t.Fatalf("task prompt not stored: %q", task)
	}
	if contract, _ := os.ReadFile(filepath.Join(first.RunDir, "system_prompt.md")); !strings.Contains(string(contract), first.WorktreePath) && !strings.Contains(string(contract), first.ArtifactDir) {
		t.Fatalf("the system prompt must use the server's paths:\n%s", contract)
	}

	full := testSubmission(epoch, "run-2")
	full.RequireSlot = true
	if _, err := ask[model.Run](master, "server.submit", full); ipc.ErrorCode(err) != store.CodeNoSlot {
		t.Fatalf("expected no_slot, got %v", err)
	}
	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-3"))
	eventually(t, "the wait reason", func() bool { return strings.Contains(srv.run("run-3").StatusMsg, "the only slot is in use") })
	missing := testSubmission(epoch, "run-4")
	missing.Run.Harness = "nothere"
	if _, err := ask[model.Run](master, "server.submit", missing); ipc.ErrorCode(err) != store.CodeNoHarness {
		t.Fatalf("expected no_harness, got %v", err)
	}

	state := mustAsk[ipc.ServerState](master, "server.configure", ipc.ServerConfigureParams{MaxRuns: new(2)})
	if state.MaxRuns != 2 || !slices.Contains(state.Harnesses, "claude") {
		t.Fatalf("unexpected state %+v", state)
	}
	srv.waitFor("run-3", model.RunWorking)
	if saved, _ := config.Load(srv.home); saved.RunLimit() != 2 || saved.PairedMaster != testMaster {
		t.Fatalf("limit not saved: %+v", saved)
	}
	for _, tool := range []string{"resource-monitor-axi", "ssh"} {
		if srv.tools.count(func(c runnerCall) bool { return c.Name == tool }) != 0 {
			t.Fatalf("a server must not run %s", tool)
		}
	}
	if srv.tools.count(func(c runnerCall) bool { return c.Name == "rex" && c.Args[0] == "hosts" }) != 0 {
		t.Fatal("a server must not list rex hosts")
	}
}

func TestSubmitTwiceKeepsOneRunAndItsLogs(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	epoch := mustAsk[ipc.ServerHello](master, "server.hello", nil).Epoch
	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-1"))
	run := srv.waitFor("run-1", model.RunWorking)
	before, _ := os.ReadFile(filepath.Join(run.RunDir, ipc.EventsLog))
	again := testSubmission(epoch, "run-1")
	again.Papers = ipc.RunPapers{TaskPrompt: "changed", Events: []byte("reset\n")}
	if got := mustAsk[model.Run](master, "server.submit", again); got.Status != model.RunWorking {
		t.Fatalf("expected the existing run, got %+v", got)
	}
	after, _ := os.ReadFile(filepath.Join(run.RunDir, ipc.EventsLog))
	task, _ := os.ReadFile(filepath.Join(run.RunDir, ipc.TaskPrompt))
	if string(before) != string(after) || string(task) != "Do the work" {
		t.Fatal("a repeated submit touched the files of the run")
	}
}

func TestWithdrawClosesARunThatArrived(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	epoch := mustAsk[ipc.ServerHello](master, "server.hello", nil).Epoch
	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-1"))
	started := srv.waitFor("run-1", model.RunWorking)
	res := mustAsk[ipc.ServerWithdrawResult](master, "server.withdraw", ipc.RunIDParams{ID: "run-1"})
	if res.Run == nil || res.Run.Status != model.RunCancelled || res.Run.WorktreePath != "" {
		t.Fatalf("expected the closed run, got %+v", res.Run)
	}
	if got := srv.tools.returns(); !slices.Equal(got, []string{started.WorktreePath}) {
		t.Fatalf("worktree not returned: %v", got)
	}
	if res := mustAsk[ipc.ServerWithdrawResult](master, "server.withdraw", ipc.RunIDParams{ID: "run-2"}); res.Run != nil {
		t.Fatalf("run-2 never arrived, got %+v", res.Run)
	}
	if _, err := ask[model.Run](master, "server.submit", testSubmission(epoch, "run-2")); ipc.ErrorCode(err) != store.CodeWithdrawn {
		t.Fatalf("expected withdrawn, got %v", err)
	}
}

func TestChangesWakesUpAndStopsWithTheClient(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	first := mustAsk[ipc.ServerChanges](master, "server.changes", ipc.ServerChangesParams{})
	if !first.Reset || first.MaxRuns != 1 {
		t.Fatalf("expected a full list, got %+v", first)
	}
	answer := make(chan ipc.ServerChanges, 1)
	go func() {
		set, _ := ask[ipc.ServerChanges](master, "server.changes", ipc.ServerChangesParams{Epoch: first.Epoch, Since: first.Rev, WaitMS: 25000})
		answer <- set
	}()
	mustAsk[model.Run](master, "server.submit", testSubmission(first.Epoch, "run-1"))
	select {
	case set := <-answer:
		if set.Reset || len(set.Runs) != 1 || set.Runs[0].ID != "run-1" {
			t.Fatalf("unexpected changes %+v", set)
		}
	case <-time.After(waitLimit):
		t.Fatal("the long poll did not wake up")
	}
	srv.waitFor("run-1", model.RunWorking)
	rev := mustAsk[ipc.ServerChanges](master, "server.changes", ipc.ServerChangesParams{Epoch: first.Epoch}).Rev
	ctx, cancel := context.WithCancel(context.Background())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _ = master.client.Call(ctx, "server.changes", ipc.ServerChangesParams{Epoch: first.Epoch, Since: rev, WaitMS: 60000}, nil)
	}()
	cancel()
	<-gone
	srv.stop()
}

func TestServerTakesIssueStatesFromItsMaster(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	epoch := mustAsk[ipc.ServerHello](master, "server.hello", nil).Epoch
	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-1"))
	run := srv.waitFor("run-1", model.RunWorking)
	srv.setBlock(run, "idle")
	srv.waitFor("run-1", model.RunIdle)
	if err := srv.d.SweepDelivery(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := srv.run("run-1"); got.Status != model.RunIdle {
		t.Fatalf("an unreported issue must count as open, got %s", got.Status)
	}
	key := run.AllIssues()[0].Key()
	mustAsk[model.Run](master, "server.observe", ipc.ServerObserveParams{ID: "run-1", Closed: []string{key}})
	done := srv.waitFor("run-1", model.RunFinished)
	if done.WorktreePath != "" || len(srv.tools.returns()) != 1 {
		t.Fatalf("expected the worktree returned, got %+v", done)
	}
}

func TestImportKeepsTheRunAsItWas(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	params := ipc.ServerImportParams{Run: testSubmission("", "run-old").Run, Papers: ipc.RunPapers{TaskPrompt: "old", Debug: []byte("{}\n")}}
	params.Run.Status, params.Run.WorktreePath, params.Run.Branch = model.RunParked, "/wt/old/1", "dispatch/off-1"
	params.Run.AssignedHost, params.Run.RexHost, params.Run.RunDir = "server1", "server1", "/master/runs/run-old"
	for range 2 {
		got := mustAsk[model.Run](master, "server.import", params)
		if got.Status != model.RunParked || got.WorktreePath != "/wt/old/1" || got.AssignedHost != "local" || got.RexHost != "" {
			t.Fatalf("unexpected import %+v", got)
		}
	}
	if resumed := mustAsk[model.Run](master, "run.resume", ipc.RunIDParams{ID: "run-old"}); resumed.Status != model.RunWorking {
		t.Fatalf("an imported run must resume, got %+v", resumed)
	}
}

func TestRunFilesListsAndServesOnlyRegularFiles(t *testing.T) {
	srv := newServer(t, "server1", 1).start()
	master := srv.asMaster(testMaster)
	epoch := mustAsk[ipc.ServerHello](master, "server.hello", nil).Epoch
	mustAsk[model.Run](master, "server.submit", testSubmission(epoch, "run-1"))
	run := srv.waitFor("run-1", model.RunWorking)
	secret := filepath.Join(srv.home, "config.yaml")
	big := strings.Repeat("x", ipc.MaxFileChunk+10)
	for name, content := range map[string]string{"plan.md": "# plan", "big.txt": big} {
		if err := os.WriteFile(filepath.Join(run.ArtifactDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(secret, filepath.Join(run.ArtifactDir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(run.ArtifactDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	huge, err := os.Create(filepath.Join(run.ArtifactDir, "huge.bin"))
	if err == nil {
		err = huge.Truncate(ipc.MaxFileSize + 1)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = huge.Close()
	var names []string
	for _, f := range mustAsk[[]ipc.RunFile](master, "run.files", ipc.RunIDParams{ID: "run-1"}) {
		names = append(names, f.Name)
		if wantHash := !isRunLog(f.Name) && f.Size <= ipc.MaxFileSize; wantHash != (f.SHA256 != "") {
			t.Fatalf("unexpected hash for %+v", f)
		}
	}
	slices.Sort(names)
	if want := []string{"artifacts/big.txt", "artifacts/huge.bin", "artifacts/plan.md", "debug.jsonl", "events.jsonl"}; !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v", names, want)
	}
	head := mustAsk[ipc.RunFileChunk](master, "run.file", ipc.RunFileParams{ID: "run-1", Name: "artifacts/big.txt"})
	tail := mustAsk[ipc.RunFileChunk](master, "run.file", ipc.RunFileParams{ID: "run-1", Name: "artifacts/big.txt", Offset: int64(len(head.Data))})
	if len(head.Data) != ipc.MaxFileChunk || string(head.Data)+string(tail.Data) != big {
		t.Fatalf("unexpected chunks %d + %d", len(head.Data), len(tail.Data))
	}
	for _, name := range []string{"artifacts/link.md", "artifacts/sub", "../../config.yaml", "artifacts/../manifest.json", "manifest.json", "/etc/hosts", "artifacts/", ""} {
		if _, err := ask[ipc.RunFileChunk](master, "run.file", ipc.RunFileParams{ID: "run-1", Name: name}); err == nil {
			t.Fatalf("%q must be refused", name)
		}
	}
	if err := os.Rename(run.ArtifactDir, run.ArtifactDir+"-real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srv.home, run.ArtifactDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ask[ipc.RunFileChunk](master, "run.file", ipc.RunFileParams{ID: "run-1", Name: "artifacts/config.yaml"}); err == nil {
		t.Fatal("a symlinked artifact dir must be refused")
	}
}
