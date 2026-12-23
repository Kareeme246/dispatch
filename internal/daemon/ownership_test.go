package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func writePrompts(t *testing.T, run model.Run) {
	t.Helper()
	if err := os.MkdirAll(run.RunDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"prompt.md", "system_prompt.md", "task_prompt.md"} {
		if err := os.WriteFile(filepath.Join(run.RunDir, name), []byte("do it"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopDuringProvisionLeavesNoAgent(t *testing.T) {
	closeRun := func(d *Daemon, id string) (model.Run, error) {
		res, err := d.CloseRun(context.Background(), id, true)
		return res.Run, err
	}
	cancelRun := func(d *Daemon, id string) (model.Run, error) {
		return d.CancelRun(context.Background(), id)
	}
	for _, tc := range []struct {
		name   string
		status model.RunStatus
		stop   func(*Daemon, string) (model.Run, error)
	}{
		{"close provisioning", model.RunProvisioning, closeRun},
		{"cancel provisioning", model.RunProvisioning, cancelRun},
		{"close queued", model.RunQueued, closeRun},
		{"cancel queued", model.RunQueued, cancelRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &rexServer{}
			var d *Daemon
			var run model.Run
			interleaved := false
			_, st, _, daemon := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
				out, stderr, err := server.run(dir, name, args)
				if !interleaved && strings.HasPrefix(joinedCall(name, args), "rex window ls") {
					interleaved = true
					if tc.status == model.RunProvisioning {
						d.provisionAndStart(context.Background(), run)
					} else if terr := d.TickScheduler(context.Background()); terr != nil {
						t.Errorf("tick: %v", terr)
					}
				}
				return out, stderr, err
			})
			d = daemon
			run = newLifecycleRun(t, st, "run-race", tc.status)
			run.RexBlockID, run.RexWindowID = "", ""
			run, _ = st.UpdateRun(run)
			writePrompts(t, run)

			if _, err := tc.stop(d, run.ID); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetRun(run.ID)
			if !interleaved || got.Status != model.RunCancelled || got.RexBlockID != "" || len(server.livePanes()) != 0 {
				t.Fatalf("interleaved=%v live=%v run=%+v", interleaved, server.livePanes(), got)
			}
		})
	}
}

func TestStopKeepsRecordOfAgentTheProvisionerCouldNotClose(t *testing.T) {
	for _, stop := range []string{"close", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			server := &rexServer{}
			var d *Daemon
			stopped := make(chan error, 1)
			listed, aborted := make(chan struct{}), make(chan struct{})
			_, st, _, daemon := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
				if len(args) > 2 && args[0] == "-S" {
					args = args[2:]
				}
				call := joinedCall(name, args)
				switch {
				case strings.HasPrefix(call, "rex block close"):
					return nil, []byte("internal error"), errors.New("exit 1")
				case strings.HasPrefix(call, "rex window ls"):
					out, stderr, err := server.run(dir, name, args)
					close(listed)
					<-aborted
					return out, stderr, err
				case strings.HasPrefix(call, "rex window new"):
					go func() {
						var err error
						if stop == "close" {
							_, err = d.CloseRun(context.Background(), "run-stuck", true)
						} else {
							_, err = d.CancelRun(context.Background(), "run-stuck")
						}
						stopped <- err
					}()
					<-listed
				}
				return server.run(dir, name, args)
			})
			d = daemon
			run := remoteRun(t, st, "run-stuck", model.RunProvisioning)
			run.RexBlockID, run.RexWindowID = "", ""
			run, _ = st.UpdateRun(run)
			writePrompts(t, run)

			d.provisionAndStart(context.Background(), run)
			close(aborted)
			if err := <-stopped; err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetRun(run.ID)
			if len(server.livePanes()) != 1 || got.Status != model.RunCancelled || got.RexBlockID != "blk-1" || !got.PendingCleanup || got.WorktreePath == "" {
				t.Fatalf("lost track of a live agent: live=%v run=%+v", server.livePanes(), got)
			}
		})
	}
}

func TestUnlaunchedRunsRefuseFinishAndCleanup(t *testing.T) {
	server := &rexServer{}
	_, st, _, d := setupTestEnv(t, server.run)
	queued := newLifecycleRun(t, st, "run-queued-clean", model.RunQueued)
	if _, err := d.CleanupRun(context.Background(), queued.ID); err == nil || server.returned != 0 {
		t.Fatalf("cleaned up the worktree of a run about to start: err=%v returned=%d", err, server.returned)
	}
	for _, status := range []model.RunStatus{model.RunQueued, model.RunProvisioning} {
		run := newLifecycleRun(t, st, "run-finish-"+string(status), status)
		if _, err := d.FinishRun(context.Background(), ipc.FinishRunParams{ID: run.ID, Force: true}); err == nil {
			t.Fatalf("finished a %s run", status)
		}
		if got, _ := st.GetRun(run.ID); got.Status != status {
			t.Fatalf("refused finish changed %s to %s", status, got.Status)
		}
	}
}

func TestCleanExitKeepsReportedFinish(t *testing.T) {
	for _, tc := range []struct {
		name, program, process string
		status                 model.RunStatus
		reason                 string
	}{
		{"finished then exit 0", "finished", `{"running":false,"last_exit":0}`, model.RunFinished, ""},
		{"working then exit 0", "working", `{"running":false,"last_exit":0}`, model.RunParked, model.StopReasonProcessExited},
		{"finished then crash", "finished", `{"running":false,"last_exit":{"code":2}}`, model.RunParked, model.StopReasonProcessCrashed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := &lifecycleWorld{prs: "[]", issueState: "OPEN", worktree: cleanWorktree, blockAlive: true, program: tc.program}
			_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
				if name == "rex" && args[len(args)-1] == "process" {
					return []byte(tc.process), nil, nil
				}
				return world.run(dir, name, args)
			})
			run := newLifecycleRun(t, st, "run-exit", model.RunWorking)
			if err := d.PollStatuses(context.Background()); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetRun(run.ID)
			if got.Status != tc.status || got.StopReason != tc.reason {
				t.Fatalf("got status=%s reason=%q msg=%q", got.Status, got.StopReason, got.StatusMsg)
			}
		})
	}
}

func TestPendingStopSurvivesDaemonRestart(t *testing.T) {
	world := &remoteWorld{}
	_, st, _, d := setupTestEnv(t, world.run)
	run := remoteRun(t, st, "run-restart", model.RunFailed)
	run.PendingCleanup = true
	_, _ = st.UpdateRun(run)

	d.migrateLegacyRuns()
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFailed || got.PendingCleanup || !world.sawClose("blk-231") || got.WorktreePath == "" {
		t.Fatalf("expected the pending stop completed after a restart, got %+v", got)
	}
}

func TestRetriedReturnSparesSlotLeasedToAnotherRun(t *testing.T) {
	for name, retry := range map[string]func(*Daemon, string) error{
		"deferred": func(d *Daemon, _ string) error { return d.PollStatuses(context.Background()) },
		"close": func(d *Daemon, id string) error {
			_, err := d.CloseRun(context.Background(), id, true)
			return err
		},
		"cleanup": func(d *Daemon, id string) error {
			_, err := d.CleanupRun(context.Background(), id)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			world := &remoteWorld{}
			_, st, _, d := setupTestEnv(t, world.run)
			old := remoteRun(t, st, "run-old", model.RunCancelled)
			old.RexBlockID = ""
			old.PendingCleanup, old.PendingWorktreeCleanup = true, true
			_, _ = st.UpdateRun(old)
			owner := remoteRun(t, st, "run-new", model.RunWorking)
			owner.RexBlockID = "blk-new"
			_, _ = st.UpdateRun(owner)

			if err := retry(d, old.ID); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetRun(old.ID)
			if world.returnCount() != 0 || got.WorktreePath != "" || got.PendingCleanup {
				t.Fatalf("returned=%d run=%+v", world.returnCount(), got)
			}
			if _, err := d.CloseRun(context.Background(), owner.ID, true); err != nil {
				t.Fatal(err)
			}
			if world.returnCount() != 1 {
				t.Fatalf("expected the owner's own close to return the slot, got %d", world.returnCount())
			}
		})
	}
}

func TestPollAfterSleepHoldsEscalation(t *testing.T) {
	world := &remoteWorld{offline: true}
	_, st, _, d := setupTestEnv(t, world.run)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	awake := time.Duration(0)
	d.recovery.nowFn = func() time.Time { return now }
	d.recovery.wakeClock = func() (time.Time, time.Duration) { return now, awake }

	run := remoteRun(t, st, "run-slept", model.RunWorking)
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	connected := newLifecycleRun(t, st, "run-connected", model.RunWorking)
	connected.AssignedHost, connected.RexHost = "pro16", "pro16"
	_, _ = st.UpdateRun(connected)

	now = now.Add(time.Hour)
	awake += time.Second
	if err := d.pollStatuses(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(run.ID); got.Status != model.RunDisconnected || got.DisconnectEscalated {
		t.Fatalf("escalated straight after wake: %+v", got)
	}
	if got, _ := st.GetRun(connected.ID); got.Status != model.RunWorking {
		t.Fatalf("disconnected straight after wake: %+v", got)
	}

	now, awake = now.Add(20*time.Second), awake+20*time.Second
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRun(run.ID); !got.DisconnectEscalated {
		t.Fatalf("expected escalation once the wake grace ended, got %+v", got)
	}
}

func TestRefusedCloseDoesNotBackOffReachableHost(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		liveRun      bool
	}{
		{"uncertain error", "internal error", false},
		{"timeout after a successful probe", "i/o timeout", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := &remoteWorld{}
			_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
				if strings.Contains(joinedCall(name, args), "block close blk-231") {
					return nil, []byte(tc.stderr), errors.New("exit 1")
				}
				return world.run(dir, name, args)
			})
			stuck := remoteRun(t, st, "run-refused", model.RunCancelled)
			stuck.PendingCleanup = true
			_, _ = st.UpdateRun(stuck)
			if tc.liveRun {
				live := remoteRun(t, st, "run-healthy", model.RunWorking)
				live.RexBlockID, live.WorktreePath = "blk-live", "/tmp/wt-live"
				_, _ = st.UpdateRun(live)
			}
			if err := d.PollStatuses(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.GetRun(stuck.ID); !got.PendingCleanup {
				t.Fatalf("gave up on an uncertain close: %+v", got)
			}
			if d.shouldSkipHostProbe("pro16", d.now(), false) {
				t.Fatal("a refused close put a reachable host into backoff")
			}
		})
	}
}
