package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	forwardTimeout      = 3 * time.Minute
	forwardPruneTimeout = 5 * time.Minute
)

var forwardedMethods = []string{
	"run.close", "run.cancel", "run.suspend", "run.resume", "run.release", "run.finish",
	"run.review", "run.cleanup", "queue.reprioritize", "run.act",
}

func (d *Daemon) forwardCommand(ctx context.Context, req ipc.Request) (ipc.Response, bool) {
	if !slices.Contains(forwardedMethods, req.Method) {
		return ipc.Response{}, false
	}
	var target ipc.RunActionParams
	if json.Unmarshal(req.Params, &target) != nil || req.Method == "run.act" && screenAction(target.Kind) {
		return ipc.Response{}, false
	}
	run, err := d.store.GetRun(strings.TrimSpace(target.ID))
	if err != nil || !run.IsMirror() {
		return ipc.Response{}, false
	}
	if run.Handoff != "" {
		return d.commandDuringHandoff(req.Method, run), true
	}
	sl, client, err := d.serverClient(run.Owner)
	if err != nil {
		return errResponse(err), true
	}
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	var answer json.RawMessage
	epoch, err := client.Call(ctx, req.Method, req.Params, &answer)
	if target.Kind == model.ActionSend && ipc.IsUnknownRunAction(err) {
		return errResponse(fmt.Errorf("dispatch on %[1]s is too old to send messages. Nothing was sent; run 'dispatch server update %[1]s', or jump to the agent", run.Owner)), true
	}
	if err != nil {
		return errResponse(unanswered(run.Owner, err)), true
	}
	return d.mirrorReply(sl.ref(), epoch, answer), true
}

func unanswered(alias string, err error) error {
	var remote *ipc.RemoteError
	if errors.As(err, &remote) {
		return err
	}
	return fmt.Errorf("%s did not answer, so it is not known whether this was done; check the run and try again: %w", alias, err)
}

func (d *Daemon) commandDuringHandoff(method string, run model.Run) ipc.Response {
	if method != "run.cancel" && method != "run.close" {
		if run.Handoff == model.HandoffWithdrawing {
			return errResponse(fmt.Errorf("run %s is being cancelled on %s", run.ID, run.Owner))
		}
		return errResponse(fmt.Errorf("run %s is being sent to %s; try again shortly", run.ID, run.Owner))
	}
	withdrawn, err := d.withdrawHandoff(run)
	if errors.Is(err, store.ErrHandoffMoved) {
		err = fmt.Errorf("run %s just reached %s; try again", run.ID, run.Owner)
	}
	if err != nil {
		return errResponse(err)
	}
	withdrawn = d.shown(withdrawn)
	if method == "run.close" {
		return okResponse(ipc.CloseRunResult{Run: withdrawn})
	}
	return okResponse(withdrawn)
}

func (d *Daemon) mirrorReply(ref store.ServerRef, epoch string, answer json.RawMessage) ipc.Response {
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(answer, &wrapped); err != nil {
		return errResponse(fmt.Errorf("unexpected answer from %s: %w", ref.Alias, err))
	}
	record, nested := wrapped["run"]
	if !nested {
		record = answer
	}
	var run model.Run
	if err := json.Unmarshal(record, &run); err != nil {
		return errResponse(fmt.Errorf("unexpected answer from %s: %w", ref.Alias, err))
	}
	mirror, err := d.applyReply(ref, epoch, run)
	if err != nil {
		return errResponse(err)
	}
	mirror = d.shown(mirror)
	if !nested {
		return okResponse(mirror)
	}
	if wrapped["run"], err = json.Marshal(mirror); err != nil {
		return errResponse(err)
	}
	return okResponse(wrapped)
}

func (d *Daemon) resumeEverywhere(ctx context.Context, params ipc.ResumeAllParams) (ipc.ResumeAllResult, error) {
	res, err := d.ResumeAllRuns(ctx, params.InterruptedOnly)
	if err != nil {
		return res, err
	}
	res.Resumed = d.shownRuns(res.Resumed)
	links := d.serverLinks()
	answers := make([]ipc.ResumeAllResult, len(links))
	var wg sync.WaitGroup
	for i, sl := range links {
		wg.Go(func() { answers[i] = d.resumeOn(ctx, sl, params) })
	}
	wg.Wait()
	for _, answer := range answers {
		res.Resumed = append(res.Resumed, answer.Resumed...)
		res.Failed = append(res.Failed, answer.Failed...)
	}
	return res, nil
}

func (d *Daemon) resumeOn(ctx context.Context, sl *serverLink, params ipc.ResumeAllParams) ipc.ResumeAllResult {
	parked, err := d.store.ListRuns(store.RunFilter{Status: model.RunParked})
	parked = slices.DeleteFunc(parked, func(r model.Run) bool {
		return r.Owner != sl.Target.Alias || params.InterruptedOnly && !r.WasInterrupted()
	})
	if err != nil || len(parked) == 0 {
		return ipc.ResumeAllResult{}
	}
	var (
		res   ipc.ResumeAllResult
		epoch string
	)
	client, err := sl.Client()
	if err == nil {
		callCtx, cancel := context.WithTimeout(ctx, forwardTimeout*time.Duration(len(parked)))
		defer cancel()
		epoch, err = client.Call(callCtx, "run.resume_all", params, &res)
		err = unansweredOrNil(sl.Target.Alias, err)
	}
	if err != nil {
		for _, run := range parked {
			res.Failed = append(res.Failed, ipc.ResumeFailure{RunID: run.ID, Error: err.Error()})
		}
		return res
	}
	for i, run := range res.Resumed {
		if mirror, err := d.applyReply(sl.ref(), epoch, run); err == nil {
			res.Resumed[i] = d.shown(mirror)
		}
	}
	return res
}

func unansweredOrNil(alias string, err error) error {
	if err == nil {
		return nil
	}
	return unanswered(alias, err)
}

func (d *Daemon) pruneEverywhere(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error) {
	host := strings.TrimSpace(params.Host)
	var warnings []string
	var answers []ipc.PruneResult
	for _, sl := range d.serverLinks() {
		alias := sl.Target.Alias
		if host != "" && !strings.EqualFold(host, alias) {
			continue
		}
		answer, err := d.pruneOn(ctx, sl, params)
		if err != nil {
			warnings = append(warnings, alias+": "+err.Error())
			continue
		}
		answers = append(answers, answer)
	}
	res, err := d.Prune(ctx, params)
	if err != nil {
		return res, err
	}
	for _, answer := range answers {
		mergePruned(&res, answer)
	}
	res.Warnings = append(res.Warnings, warnings...)
	return res, nil
}

func (d *Daemon) pruneOn(ctx context.Context, sl *serverLink, params ipc.PruneParams) (ipc.PruneResult, error) {
	var res ipc.PruneResult
	client, err := sl.Client()
	if err != nil {
		var offline *link.OfflineError
		if errors.As(err, &offline) {
			err = errors.New("not pruned; it is " + string(offline.State))
		}
		return res, err
	}
	params.Host = ""
	callCtx, cancel := context.WithTimeout(ctx, forwardPruneTimeout)
	defer cancel()
	if _, err := client.Call(callCtx, "storage.prune", params, &res); err != nil {
		return res, unanswered(sl.Target.Alias, err)
	}
	alias := sl.Target.Alias
	for i := range res.Runs {
		res.Runs[i].Host = alias
	}
	for i := range res.Skipped {
		res.Skipped[i].Host = alias
	}
	for i := range res.Sandboxes {
		res.Sandboxes[i] = alias + ":" + res.Sandboxes[i]
	}
	for i := range res.OrphanDirs {
		res.OrphanDirs[i].Path = alias + ":" + res.OrphanDirs[i].Path
	}
	for i := range res.Pools {
		res.Pools[i].Host = alias
	}
	for i := range res.Warnings {
		res.Warnings[i] = alias + ": " + res.Warnings[i]
	}
	if params.Apply && len(res.Runs) > 0 {
		return res, d.fetchChanges(callCtx, sl, client)
	}
	return res, nil
}

func (d *Daemon) fetchChanges(ctx context.Context, sl *serverLink, client *ipc.Client) error {
	cursor, err := d.store.ServerCursor(sl.Target.Alias)
	if err != nil {
		return err
	}
	var set ipc.ServerChanges
	if _, err := client.Call(ctx, "server.changes", ipc.ServerChangesParams{Epoch: cursor.Epoch, Since: cursor.Rev}, &set); err != nil {
		return err
	}
	return d.applyChanges(sl.ref(), set)
}

func mergePruned(into *ipc.PruneResult, from ipc.PruneResult) {
	for _, item := range from.Runs {
		at := slices.IndexFunc(into.Runs, func(r ipc.PrunedRunItem) bool { return r.ID == item.ID })
		if at < 0 {
			into.Runs = append(into.Runs, item)
			continue
		}
		item.LocalBytes += into.Runs[at].LocalBytes
		into.Runs[at] = item
	}
	into.Skipped = append(into.Skipped, from.Skipped...)
	into.Sandboxes = append(into.Sandboxes, from.Sandboxes...)
	into.OrphanDirs = append(into.OrphanDirs, from.OrphanDirs...)
	into.Pools = append(into.Pools, from.Pools...)
	into.Warnings = append(into.Warnings, from.Warnings...)
	into.ReclaimedBytes += from.ReclaimedBytes
}
