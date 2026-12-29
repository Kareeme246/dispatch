package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func wantsAnyHost(run model.Run) bool {
	host := strings.TrimSpace(run.RequestedHost)
	return host == "" || strings.EqualFold(host, "auto")
}

func (d *Daemon) handOff(run model.Run, sl *serverLink, reason string) bool {
	release, ok := d.tryBackgroundRunOp(run.ID)
	if !ok {
		return false
	}
	defer release()
	alias := sl.Target.Alias
	sent, err := d.store.BeginHandoff(run.ID, alias, sl.Status().Epoch)
	if err != nil {
		return false
	}
	d.logHandoff(sent, "handoff.begin", reason, nil)
	d.broadcastEvent("run.updated", &sent)
	kick(sl.push)
	return true
}

func (d *Daemon) logHandoff(run model.Run, action, message string, err error) {
	entry := debuglog.Entry{Level: "info", Component: "handoff", RunID: run.ID, Host: run.AssignedHost, Action: action, Details: map[string]any{"message": message}}
	if err != nil {
		entry.Level, entry.Error = "warn", err.Error()
	}
	d.logger.Log(entry)
}

func (d *Daemon) pushLoop(ctx context.Context, sl *serverLink) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sl.push:
		}
		for d.pushHandoffs(ctx, sl) {
			if d.links.pause(ctx, handoffRetryDelay) != nil {
				return
			}
		}
	}
}

func (d *Daemon) pushHandoffs(ctx context.Context, sl *serverLink) (again bool) {
	client, err := sl.Client()
	if err != nil {
		return false
	}
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return true
	}
	for _, run := range slices.Backward(runs) {
		if run.Owner != sl.Target.Alias {
			continue
		}
		switch run.Handoff {
		case model.HandoffSending:
			err = d.submitRun(ctx, sl, client, run)
		case model.HandoffWithdrawing:
			err = d.withdrawFrom(ctx, sl, client, run)
		default:
			continue
		}
		if ctx.Err() != nil {
			return false
		}
		if err != nil {
			d.logHandoff(run, "handoff.unanswered", "", err)
			again = true
		}
	}
	return again
}

func (d *Daemon) submission(run model.Run) (ipc.ServerSubmitParams, error) {
	params := ipc.ServerSubmitParams{
		Epoch:           run.HandoffEpoch,
		Run:             run,
		RequireSlot:     wantsAnyHost(run),
		RecoverExisting: run.HandoffRecover,
	}
	if strings.TrimSpace(params.Run.Branch) == "" {
		params.Run.Branch = buildBranchName(params.Run)
	}
	project, err := d.runProject(run)
	if err != nil {
		return params, err
	}
	params.Run.Repo = project.RunRepo()
	params.Run.Repo.Path = worktree.ResolveRepoPath(project, run.AssignedHost, d.freshConfig())
	params.Papers, err = readPapers(run)
	return params, err
}

func readPapers(run model.Run) (ipc.RunPapers, error) {
	var content [3][]byte
	for i, name := range []string{ipc.TaskPrompt, ipc.EventsLog, ipc.DebugLog} {
		data, err := os.ReadFile(filepath.Join(run.RunDir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return ipc.RunPapers{}, err
		}
		content[i] = data
	}
	return ipc.RunPapers{TaskPrompt: string(content[0]), Events: content[1], Debug: content[2]}, nil
}

func (d *Daemon) submitRun(ctx context.Context, sl *serverLink, client *ipc.Client, run model.Run) error {
	params, err := d.submission(run)
	if err != nil {
		return err
	}
	alias := sl.Target.Alias
	var record model.Run
	epoch, err := client.Call(ctx, "server.submit", params, &record)
	var settled model.Run
	switch code := ipc.ErrorCode(err); {
	case err == nil:
		settled, err = d.store.AcceptHandoff(run.ID, sl.ref(), epoch, record)
	case code == store.CodeEpochMismatch:
		return nil
	case code == store.CodeNoSlot:
		sl.Update(func(s *ipc.ServerState) { s.SlotsInUse = max(s.SlotsInUse, s.MaxRuns-s.QueuedRuns) })
		settled, err = d.store.ReturnHandoff(run.ID, alias+" has no free slot")
	case code == store.CodeNoHarness:
		sl.Update(func(s *ipc.ServerState) {
			s.Harnesses = slices.DeleteFunc(slices.Clone(s.Harnesses), func(name string) bool { return name == run.Harness })
		})
		settled, err = d.store.ReturnHandoff(run.ID, noHarnessReason(alias, run.Harness))
	case code == store.CodeNoSandbox:
		sl.Update(func(s *ipc.ServerState) {
			s.Sandboxes = model.WithSandboxProblem(s.Sandboxes, run.Sandbox.Provider, run.Harness, err.Error())
		})
		settled, err = d.store.ReturnHandoff(run.ID, alias+": "+err.Error())
	case code == store.CodeNeedsSandbox:
		sl.Update(func(s *ipc.ServerState) { s.SandboxRequired = true })
		settled, err = d.store.ReturnHandoff(run.ID, alias+" "+needsSandbox)
	case code == store.CodeConflict, code == store.CodeWithdrawn:
		settled, err = d.store.FailHandoff(run.ID, fmt.Sprintf("%s refused this run: %v", alias, err))
	default:
		return err
	}
	return d.handoffSettled(settled, "handoff.answered", err)
}

func (d *Daemon) handoffSettled(run model.Run, action string, err error) error {
	if errors.Is(err, store.ErrHandoffMoved) {
		return nil
	}
	if err != nil {
		return err
	}
	d.logHandoff(run, action, run.StatusMsg, nil)
	shown := d.shown(run)
	d.broadcastEvent("run.updated", &shown)
	if !run.IsMirror() {
		d.TriggerTick()
	}
	return nil
}

func (d *Daemon) withdrawHandoff(run model.Run) (model.Run, error) {
	if run.Handoff == model.HandoffSending {
		moved, err := d.store.WithdrawHandoff(run.ID)
		if err != nil {
			return run, err
		}
		run = moved
		d.logHandoff(run, "handoff.withdraw", "", nil)
		d.broadcastEvent("run.updated", &run)
	}
	if sl := d.serverLink(run.Owner); sl != nil {
		kick(sl.push)
	}
	return run, nil
}

func (d *Daemon) withdrawFrom(ctx context.Context, sl *serverLink, client *ipc.Client, run model.Run) error {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	var res ipc.ServerWithdrawResult
	epoch, err := client.Call(ctx, "server.withdraw", ipc.RunIDParams{ID: run.ID}, &res)
	if ipc.ErrorCode(err) == store.CodeConflict {
		res.Run, err = nil, nil
	}
	if err != nil {
		return err
	}
	settled, err := d.store.SettleWithdraw(run.ID, sl.ref(), epoch, res.Run)
	if err == nil && filesSettled(settled.Status) {
		d.queueCopy(settled)
	}
	return d.handoffSettled(settled, "handoff.withdrawn", err)
}

func noHarnessReason(alias, harness string) string {
	return alias + " does not have " + harness + " installed and enabled"
}
