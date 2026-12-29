package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	maxChangesWait     = 60 * time.Second
	masterReplyTimeout = 30 * time.Second
)

var (
	errServerRole = errors.New("this machine is a server; start runs on its master")

	masterRunMethods = []string{
		"run.get", "run.close", "run.cancel", "run.suspend", "run.resume", "run.release", "run.finish",
		"run.review", "run.cleanup", "run.act", "queue.reprioritize", "run.files", "run.file", "server.observe",
		"sandbox.open_board",
	}
)

func (d *Daemon) serveMaster(ctx context.Context, conn net.Conn, req ipc.Request) ipc.Response {
	resp := d.answerMaster(ctx, conn, req)
	if resp.Epoch == "" {
		resp.Epoch, _ = d.store.Epoch()
	}
	return resp
}

func (d *Daemon) answerMaster(ctx context.Context, conn net.Conn, req ipc.Request) ipc.Response {
	switch {
	case !d.cfg.IsServer():
		return refuse(ipc.CodeNotServer, "this machine is not set up as a server")
	case d.cfg.PairedMaster != req.MasterID:
		return refuse(ipc.CodeWrongMaster, "this server is paired with another master")
	case slices.Contains(masterRunMethods, req.Method):
		var target ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &target); err != nil {
			return errResponse(fmt.Errorf("invalid %s params: %w", req.Method, err))
		}
		run, err := d.store.GetRun(target.ID)
		if errors.Is(err, store.ErrNotFound) || err == nil && run.MasterID != req.MasterID {
			return refuse(ipc.CodeNotFound, "run "+target.ID+" is not on this server")
		}
		if err != nil {
			return errResponse(err)
		}
	}
	switch req.Method {
	case "server.hello":
		epoch, err := d.store.Epoch()
		return reply(ipc.ServerHello{Protocol: ipc.Protocol, Version: d.cfg.AppVersion, Epoch: epoch}, err)
	case "server.changes":
		watched, stop := whileConnected(ctx, conn)
		defer stop()
		return serve(req, func(p ipc.ServerChangesParams) (ipc.ServerChanges, error) {
			return d.serverChanges(watched, req.MasterID, p)
		})
	case "server.submit":
		return serve(req, func(p ipc.ServerSubmitParams) (model.Run, error) { return d.acceptRun(ctx, req.MasterID, p) })
	case "server.import":
		return serve(req, func(p ipc.ServerImportParams) (model.Run, error) { return d.importRun(req.MasterID, p) })
	case "server.withdraw":
		return serve(req, func(p ipc.RunIDParams) (ipc.ServerWithdrawResult, error) {
			return d.withdrawRun(ctx, req.MasterID, p.ID)
		})
	case "server.observe":
		return serve(req, func(p ipc.ServerObserveParams) (model.Run, error) { return d.observeClosed(req.MasterID, p) })
	case "server.configure":
		return serve(req, func(p ipc.ServerConfigureParams) (ipc.ServerState, error) { return d.configureServer(ctx, p) })
	case "run.files":
		return serve(req, func(p ipc.RunFilesParams) ([]ipc.RunFile, error) { return d.runFilesFor(ctx, p) })
	case "run.file":
		return serve(req, d.runFileChunk)
	case "run.resume_all":
		return serve(req, func(p ipc.ResumeAllParams) (ipc.ResumeAllResult, error) {
			return d.resumeRuns(ctx, p.InterruptedOnly, req.MasterID)
		})
	case "storage.prune":
		return serve(req, func(p ipc.PruneParams) (ipc.PruneResult, error) {
			p.MasterID = req.MasterID
			return d.Prune(ctx, p)
		})
	}
	if !slices.Contains(masterRunMethods, req.Method) {
		return refuse(ipc.CodeNotAllowed, req.Method+" is not available to a master")
	}
	resp, _ := d.dispatchRPC(ctx, req)
	return resp
}

func serve[P, R any](req ipc.Request, handle func(P) (R, error)) ipc.Response {
	var params P
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid %s params: %w", req.Method, err))
		}
	}
	res, err := handle(params)
	return reply(res, err)
}

func reply(v any, err error) ipc.Response {
	var refusal *store.Refusal
	switch {
	case errors.As(err, &refusal):
		return refuse(refusal.Code, refusal.Message)
	case err != nil:
		return errResponse(err)
	default:
		return okResponse(v)
	}
}

func refuse(code, message string) ipc.Response {
	return ipc.Response{Error: message, Code: code}
}

func whileConnected(ctx context.Context, conn net.Conn) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		var one [1]byte
		_, _ = conn.Read(one[:])
		cancel()
	}()
	return ctx, cancel
}

func (d *Daemon) serverChanges(ctx context.Context, masterID string, params ipc.ServerChangesParams) (ipc.ServerChanges, error) {
	wait := time.NewTimer(min(time.Duration(params.WaitMS)*time.Millisecond, maxChangesWait))
	defer wait.Stop()
	for waiting := params.WaitMS > 0; ; {
		changed := d.store.Watch()
		news := d.noteSandboxes(ctx)
		set, err := d.store.Changes(masterID, params.Epoch, params.Since)
		if err != nil {
			return ipc.ServerChanges{}, err
		}
		if !waiting || set.Reset || len(set.Runs)+len(set.Gone) > 0 || news.version != news.told {
			state, err := d.serverState(ctx)
			state.Sandboxes, state.SandboxRequired = news.statuses, news.required
			d.toldSandboxes(news.version)
			return ipc.ServerChanges{ChangeSet: set, ServerState: state}, err
		}
		select {
		case <-ctx.Done():
			return ipc.ServerChanges{}, ctx.Err()
		case <-wait.C:
			waiting = false
		case <-changed:
		case <-news.changed:
		}
	}
}

func (d *Daemon) serverState(ctx context.Context) (ipc.ServerState, error) {
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return ipc.ServerState{}, err
	}
	sandboxes, required := d.sandboxesHere(ctx)
	state := ipc.ServerState{MaxRuns: d.runLimit(), Harnesses: d.usableHarnesses(ctx), Sandboxes: sandboxes, SandboxRequired: required}
	for _, run := range runs {
		switch {
		case run.Status == model.RunQueued:
			state.QueuedRuns++
		case run.HoldsHostSlot():
			state.SlotsInUse++
		}
	}
	return state, nil
}

func (d *Daemon) usableHarnesses(ctx context.Context) []string {
	names := []string{}
	for _, info := range d.harnesses.DetectInstalledEnabled(ctx) {
		names = append(names, info.Name)
	}
	return names
}

func (d *Daemon) runLimit() int {
	if fresh, err := config.Load(d.cfg.BaseDir); err == nil {
		return fresh.RunLimit()
	}
	return d.cfg.RunLimit()
}

func (d *Daemon) configureServer(ctx context.Context, params ipc.ServerConfigureParams) (ipc.ServerState, error) {
	if params.MaxRuns != nil && *params.MaxRuns < 0 {
		return ipc.ServerState{}, errors.New("the run limit cannot be negative")
	}
	saved, err := config.Load(d.cfg.BaseDir)
	if err == nil {
		err = saved.Update(func(c *config.Config) { c.MaxRuns = params.MaxRuns })
	}
	if err != nil {
		return ipc.ServerState{}, fmt.Errorf("save the run limit: %w", err)
	}
	d.TriggerTick()
	return d.serverState(ctx)
}

func (d *Daemon) acceptRun(ctx context.Context, masterID string, params ipc.ServerSubmitParams) (model.Run, error) {
	run := params.Run
	run.MasterID = masterID
	settleHere(&run)
	clearPaneIDs(&run)
	run.RexSessionID = ""
	run.DropWorkspace()
	run.Status, run.StatusMsg = model.RunQueued, "queued"
	run.NextRetryAt, run.AvoidHosts = nil, nil
	requireSlot := params.RequireSlot
	adopted := false
	hasWork := false
	if params.RecoverExisting {
		if _, err := d.store.GetRun(run.ID); errors.Is(err, store.ErrNotFound) {
			adopted, hasWork = d.recoverExistingEnv(ctx, &run)
			if adopted || hasWork {
				requireSlot = false
			}
		}
	}
	var refusal *store.Refusal
	if !adopted {
		refusal = d.refuseSubmission(ctx, run)
		if hasWork && refusal != nil && (refusal.Code == store.CodeNoSandbox || refusal.Code == store.CodeNoHarness) {
			refusal = nil
		}
	}
	accepted, _, created, err := d.store.Submit(store.Submission{
		Run:         run,
		Epoch:       params.Epoch,
		RequireSlot: requireSlot,
		MaxRuns:     d.runLimit(),
		Refusal:     refusal,
		Prepare:     func(r model.Run) error { return writePapers(r, params.Papers) },
	})
	if err != nil || !created {
		return accepted, err
	}
	if adopted {
		d.noteReceived(accepted, "adopted", "re-adopted live agent after reset")
		return accepted, nil
	}
	d.noteReceived(accepted, "queued", "received from the master")
	d.TriggerTick()
	return accepted, nil
}

func (d *Daemon) importRun(masterID string, params ipc.ServerImportParams) (model.Run, error) {
	run := params.Run
	run.MasterID = masterID
	settleHere(&run)
	imported, created, err := d.store.Import(run, func(r model.Run) error { return writePapers(r, params.Papers) })
	if err != nil || !created {
		return imported, err
	}
	d.noteReceived(imported, "imported", "taken over from the master")
	d.TriggerDeliveryCheck(imported.ID)
	return imported, nil
}

func settleHere(run *model.Run) {
	run.Owner, run.Handoff, run.HandoffEpoch, run.HandoffRecover = "", "", "", false
	run.AssignedHost, run.RexHost = "local", ""
	run.Actions = nil
}

func (d *Daemon) noteReceived(run model.Run, event, message string) {
	d.appendEvent(run, model.RunEvent{Timestamp: d.now(), RunID: run.ID, Type: event, Status: run.Status, Message: message, Source: "daemon"})
	d.logRun(run, debuglog.Entry{Level: "info", Component: "server", RunID: run.ID, Action: "server." + event})
	d.broadcastEvent("run.updated", &run)
}

func writePapers(run model.Run, papers ipc.RunPapers) error {
	for name, content := range map[string][]byte{
		ipc.TaskPrompt: []byte(papers.TaskPrompt),
		ipc.EventsLog:  papers.Events,
		ipc.DebugLog:   papers.Debug,
	} {
		if len(content) == 0 {
			continue
		}
		if err := os.WriteFile(filepath.Join(run.RunDir, name), content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	return nil
}

func (d *Daemon) withdrawRun(ctx context.Context, masterID, id string) (ipc.ServerWithdrawResult, error) {
	run, _, err := d.store.Withdraw(id, masterID)
	if err != nil || run == nil {
		return ipc.ServerWithdrawResult{}, err
	}
	if run.Status.IsTerminal() && !run.HasWorkspace() {
		return ipc.ServerWithdrawResult{Run: run}, nil
	}
	res, err := d.CloseRun(ctx, id, true)
	if err != nil {
		return ipc.ServerWithdrawResult{}, err
	}
	return ipc.ServerWithdrawResult{Run: &res.Run}, nil
}

func (d *Daemon) observeClosed(masterID string, params ipc.ServerObserveParams) (model.Run, error) {
	run, changed, err := d.store.SetObservedClosed(params.ID, masterID, params.Closed)
	if err == nil && changed {
		d.TriggerDeliveryCheck(run.ID)
	}
	return run, err
}
