package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

type forwardKey struct {
	runID  string
	target string
}

type actionState struct {
	forwardMu sync.Mutex
	forwards  map[forwardKey]*rex.Forward
	probeMu   sync.Mutex
	probes    map[probeKey]probeResult
}

func newActionState() *actionState {
	return &actionState{forwards: make(map[forwardKey]*rex.Forward), probes: make(map[probeKey]probeResult)}
}

func (d *Daemon) activeForwardURL(runID, target string) string {
	if d.actions == nil {
		return ""
	}
	d.actions.forwardMu.Lock()
	defer d.actions.forwardMu.Unlock()
	if existing := d.actions.forwards[forwardKey{runID: runID, target: target}]; existing != nil && existing.Alive() {
		return existing.URL
	}
	return ""
}

func (d *Daemon) forwardForRun(ctx context.Context, run model.Run, target string, urlOnly bool) (string, error) {
	key := forwardKey{runID: run.ID, target: target}
	d.actions.forwardMu.Lock()
	if existing := d.actions.forwards[key]; existing != nil && existing.Alive() {
		url := existing.URL
		d.actions.forwardMu.Unlock()
		return url, nil
	}
	fwd, err := d.rex.StartForward(ctx, rex.ForwardOptions{
		RexHost:   d.resolveRunRexHost(run),
		SessionID: run.RexSessionID,
		Target:    target,
		URLOnly:   urlOnly,
	})
	if err != nil {
		d.actions.forwardMu.Unlock()
		return "", err
	}
	d.actions.forwards[key] = fwd
	url := fwd.URL
	d.actions.forwardMu.Unlock()
	if d.store != nil && isLoopbackURL(target) {
		d.broadcastShownRun(run.ID)
	}
	return url, nil
}

func (d *Daemon) pruneRunActions() {
	runs, err := d.store.ListActiveRuns()
	if err != nil {
		return
	}
	active := make(map[string]bool, len(runs))
	for _, r := range runs {
		active[r.ID] = true
	}
	var ended []*rex.Forward
	d.actions.forwardMu.Lock()
	for key, fwd := range d.actions.forwards {
		if !active[key.runID] {
			ended = append(ended, fwd)
			delete(d.actions.forwards, key)
		}
	}
	d.actions.forwardMu.Unlock()
	for _, fwd := range ended {
		fwd.Close()
	}
	d.actions.probeMu.Lock()
	for key := range d.actions.probes {
		if !active[key.runID] {
			delete(d.actions.probes, key)
		}
	}
	d.actions.probeMu.Unlock()
}

func (d *Daemon) closeForwards() {
	d.actions.forwardMu.Lock()
	defer d.actions.forwardMu.Unlock()
	var wg sync.WaitGroup
	for key, fwd := range d.actions.forwards {
		wg.Go(fwd.Close)
		delete(d.actions.forwards, key)
	}
	wg.Wait()
}

func isWebURL(target string) bool {
	return strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (d *Daemon) ForwardRun(ctx context.Context, params ipc.ForwardRunParams) (ipc.ForwardRunResult, error) {
	run, err := d.store.GetRun(strings.TrimSpace(params.ID))
	if err != nil {
		return ipc.ForwardRunResult{}, err
	}
	target := strings.TrimSpace(params.Target)
	if run.Sandboxed() {
		boardURL := d.runBoardURL(ctx, run)
		if boardURL == "" || (target != "" && target != boardURL) {
			return ipc.ForwardRunResult{}, refuseInSandbox(run, "only its host-managed Lavish board can be opened from here")
		}
		target = boardURL
	}
	if target == "" {
		target = d.runBoardURL(ctx, run)
	}
	if target == "" {
		target = strings.TrimSpace(run.RexBlockID)
	}
	if target == "" {
		return ipc.ForwardRunResult{}, fmt.Errorf("run %s has no board URL or Rex block to forward", run.ID)
	}
	url, err := d.reachableURL(ctx, run, target)
	if err != nil {
		return ipc.ForwardRunResult{}, err
	}
	return ipc.ForwardRunResult{Target: target, URL: url}, nil
}

func (d *Daemon) reachableURL(ctx context.Context, run model.Run, target string) (string, error) {
	if isWebURL(target) && (!isRemoteRexHost(d.resolveRunRexHost(run)) || !isLoopbackURL(target)) {
		return target, nil
	}
	return d.forwardForRun(ctx, run, target, true)
}

func (d *Daemon) handleActionRPC(ctx context.Context, req ipc.Request) ipc.Response {
	if req.Method == "run.forward" {
		var params ipc.ForwardRunParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.forward params: %w", err))
		}
		res, err := d.ForwardRun(ctx, params)
		if err != nil {
			return errResponse(err)
		}
		return okResponse(res)
	}
	var params ipc.RunActionParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return errResponse(fmt.Errorf("invalid run.act params: %w", err))
	}
	res, err := d.RunAction(ctx, params)
	if err != nil {
		return errResponse(err)
	}
	return okResponse(res)
}
