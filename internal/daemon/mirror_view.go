package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) shown(run model.Run) model.Run {
	if !run.IsMirror() || run.Handoff != "" || !run.Status.IsLive() {
		return d.shownBoardURL(run)
	}
	status := link.Status{State: link.Offline}
	if sl := d.serverLink(run.Owner); sl != nil {
		status = sl.Status()
	}
	var away string
	switch status.State {
	case link.Ready, link.Connecting:
		return d.shownBoardURL(run)
	case link.NeedsUpdate:
		away = run.Owner + " needs an update"
	default:
		away = run.Owner + " is offline"
	}
	if !run.Status.IsActive() {
		run.StatusMsg = joinNotes(run.StatusMsg, away)
		return run
	}
	if run.Status != model.RunDisconnected {
		run.PreDisconnectStatus = run.Status
	}
	run.StatusMsg = fmt.Sprintf("%s · last seen %s", away, run.PreDisconnectStatus.Label())
	run.Status = model.RunDisconnected
	run.Actions = nil
	if !status.Since.IsZero() {
		run.DisconnectedAt = &status.Since
	}
	return run
}

func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + " · " + b
}

func (d *Daemon) shownRuns(runs []model.Run) []model.Run {
	for i := range runs {
		runs[i] = d.shown(runs[i])
	}
	return runs
}

func (d *Daemon) describeLinks(hosts []model.HostMetrics) []model.HostMetrics {
	for i := range hosts {
		h := &hosts[i]
		if h.IsLocal {
			continue
		}
		sl := d.serverLink(h.Alias)
		if sl == nil {
			h.Link = model.LinkNotSetUp
			continue
		}
		status := sl.Status()
		h.Link, h.LinkDetail, h.Version = string(status.State), status.Detail, status.Version
		h.MaxRuns, h.QueuedRuns, h.Harnesses = status.Server.MaxRuns, status.Server.QueuedRuns, status.Server.Harnesses
		h.Sandboxes, h.SandboxRequired = status.Server.Sandboxes, status.Server.SandboxRequired
		if status.State == link.Ready {
			h.ActiveRuns = status.Server.SlotsInUse
		}
	}
	return hosts
}

func syncedBoardURL(run model.Run) string {
	for _, action := range run.Actions {
		if action.Kind == model.ActionOpenBoard {
			return action.URL
		}
	}
	return ""
}

func (d *Daemon) shownBoardURL(run model.Run) model.Run {
	if d.actions == nil {
		return run
	}
	var actions []model.RunAction
	for i, action := range run.Actions {
		if action.Kind != model.ActionOpenBoard || !isLoopbackURL(action.URL) {
			continue
		}
		fwdURL := d.activeForwardURL(run.ID, action.URL)
		if fwdURL == "" || fwdURL == action.URL {
			continue
		}
		if actions == nil {
			actions = append([]model.RunAction(nil), run.Actions...)
		}
		actions[i].URL = fwdURL
	}
	if actions != nil {
		run.Actions = actions
	}
	if rawURL, ok := strings.CutPrefix(run.StatusMsg, awaitingLavishReviewPrefix); ok && isLoopbackURL(rawURL) {
		if fwdURL := d.activeForwardURL(run.ID, rawURL); fwdURL != "" && fwdURL != rawURL {
			run.StatusMsg = awaitingLavishReviewPrefix + fwdURL
		}
	}
	return run
}

func (d *Daemon) broadcastShownRun(runID string) {
	fresh, err := d.store.GetRun(runID)
	if err != nil {
		return
	}
	d.broadcastEvent("run.updated", &fresh)
}

func (d *Daemon) openMirrorBoard(run model.Run, url string) {
	d.links.mu.Lock()
	ctx := d.links.ctx
	d.links.mu.Unlock()
	key := run.ID + "|" + url
	d.pollMu.Lock()
	opened := d.openedBoards[key]
	d.openedBoards[key] = true
	d.pollMu.Unlock()
	if ctx == nil || opened {
		return
	}
	go func() {
		entry := debuglog.Entry{Level: "info", Component: "lavish", RunID: run.ID, Host: run.AssignedHost, Action: "lavish.board_opened", Details: map[string]any{"board_url": url}}
		if isLoopbackURL(url) {
			fwdURL, err := d.forwardForRun(ctx, run, url, false)
			if err != nil {
				entry.Level, entry.Error = "warn", err.Error()
			} else if fwdURL != "" {
				entry.Details["forwarded_url"] = fwdURL
			}
		}
		d.logger.Log(entry)
	}()
}

func (d *Daemon) reportClosedIssues(ctx context.Context, run model.Run) {
	if !run.IsMirror() || run.Handoff != "" || !awaitsDelivery(run.Status) {
		return
	}
	sl, client, err := d.serverClient(run.Owner)
	if err != nil {
		return
	}
	project, err := d.runProject(run)
	if err != nil {
		return
	}
	closed, err := d.delivery.ClosedElsewhere(ctx, project, run)
	if err != nil {
		d.logRun(run, debuglog.Entry{Level: "warn", Component: "lifecycle", RunID: run.ID, Host: run.Owner, Action: "delivery.check", Error: err.Error()})
		return
	}
	if sameSet(closed, run.ObservedClosed) {
		return
	}
	var record model.Run
	epoch, err := client.Call(ctx, "server.observe", ipc.ServerObserveParams{ID: run.ID, Closed: closed}, &record)
	if err == nil {
		_, err = d.applyReply(sl.ref(), epoch, record)
	}
	if err != nil {
		d.logRun(run, debuglog.Entry{Level: "warn", Component: "lifecycle", RunID: run.ID, Host: run.Owner, Action: "delivery.report", Error: err.Error()})
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]bool, len(a))
	for _, v := range a {
		seen[v] = true
	}
	for _, v := range b {
		if !seen[v] {
			return false
		}
	}
	return true
}
