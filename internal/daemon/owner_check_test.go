package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func serverRefFor(alias string) store.ServerRef {
	return store.ServerRef{Alias: alias, RexHost: alias}
}

func TestRunsOfAServerAreRefusedBeforeAnyCommandRuns(t *testing.T) {
	ctx := context.Background()
	methods := map[string]func(*Daemon, string) error{
		"cancel":  func(d *Daemon, id string) error { _, err := d.CancelRun(ctx, id); return err },
		"close":   func(d *Daemon, id string) error { _, err := d.CloseRun(ctx, id, true); return err },
		"suspend": func(d *Daemon, id string) error { _, err := d.SuspendRun(ctx, id); return err },
		"resume":  func(d *Daemon, id string) error { _, err := d.ResumeRun(ctx, id); return err },
		"cleanup": func(d *Daemon, id string) error { _, err := d.CleanupRun(ctx, id); return err },
		"release": func(d *Daemon, id string) error {
			_, err := d.ReleaseRun(ctx, ipc.ReleaseRunParams{ID: id, Force: true})
			return err
		},
		"finish": func(d *Daemon, id string) error {
			_, err := d.FinishRun(ctx, ipc.FinishRunParams{ID: id, Force: true})
			return err
		},
		"review": func(d *Daemon, id string) error {
			_, err := d.StartReview(ctx, ipc.StartReviewParams{ID: id})
			return err
		},
		"reprioritize": func(d *Daemon, id string) error {
			_, err := d.ReprioritizeRun(ctx, id, model.PriorityHigh)
			return err
		},
		"approve": func(d *Daemon, id string) error {
			_, err := d.RunAction(ctx, ipc.RunActionParams{ID: id, Kind: model.ActionApprove, PromptHash: "x"})
			return err
		},
		"deny": func(d *Daemon, id string) error {
			_, err := d.RunAction(ctx, ipc.RunActionParams{ID: id, Kind: model.ActionDeny, PromptHash: "x"})
			return err
		},
		"send": func(d *Daemon, id string) error {
			_, err := d.RunAction(ctx, ipc.RunActionParams{ID: id, Kind: model.ActionSend, Text: "x"})
			return err
		},
		"approve design": func(d *Daemon, id string) error {
			_, err := d.RunAction(ctx, ipc.RunActionParams{ID: id, Kind: model.ActionApproveDesign})
			return err
		},
	}
	for name, call := range methods {
		t.Run(name, func(t *testing.T) {
			_, st, runner, d := setupTestEnv(t, nil)
			queued, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "dispatch", Status: model.RunQueued})
			if err != nil {
				t.Fatal(err)
			}
			mirror, err := st.BeginHandoff(queued.ID, "server1", "e1")
			if err != nil {
				t.Fatal(err)
			}
			record := newLifecycleRun(t, st, "template", model.RunWorking)
			record.ID, record.Rev = mirror.ID, 1
			if mirror, err = st.AcceptHandoff(mirror.ID, serverRefFor("server1"), "e1", record); err != nil {
				t.Fatal(err)
			}
			if err := call(d, mirror.ID); err == nil || !strings.Contains(err.Error(), "belongs to server1") {
				t.Fatalf("expected the ownership error, got %v", err)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("commands ran before the check: %+v", runner.calls)
			}
			if got, _ := st.GetRun(mirror.ID); got.Rev != mirror.Rev || got.Status != mirror.Status {
				t.Fatalf("the mirror changed: %+v", got)
			}
		})
	}
}

func TestOwnerLoopsLeaveMirrorsAndUnmanagedRunsAlone(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, nil)
	ctx := context.Background()
	queued, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "dispatch", Status: model.RunQueued})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginHandoff(queued.ID, "server1", "e1"); err != nil {
		t.Fatal(err)
	}
	record := newLifecycleRun(t, st, "template", model.RunWorking)
	record.ID, record.Rev = queued.ID, 1
	if _, err := st.AcceptHandoff(queued.ID, serverRefFor("server1"), "e1", record); err != nil {
		t.Fatal(err)
	}
	template, _ := st.GetRun("template")
	template.AssignedHost = "worker1"
	if _, err := st.UpdateRun(template); err != nil {
		t.Fatal(err)
	}
	if err := d.ReconcileInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.PollStatuses(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.SweepDelivery(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Prune(ctx, ipc.PruneParams{Apply: true, All: true, IncludeParked: true, Force: true, SkipPools: true, SkipLogs: true}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("a loop acted on a run it does not own: %+v", runner.calls)
	}
	if got, err := d.CancelRun(ctx, "template"); err != nil || got.Status != model.RunCancelled || !strings.Contains(got.StatusMsg, "check worker1") {
		t.Fatalf("expected a record-only cancel, got %+v %v", got, err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("a record-only cancel ran commands: %+v", runner.calls)
	}
}
