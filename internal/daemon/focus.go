package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

func (d *Daemon) FocusRun(ctx context.Context, id, viewerBlock string) (ipc.FocusRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return ipc.FocusRunResult{}, err
	}
	if run.Status == model.RunAwaitingMerge {
		return ipc.FocusRunResult{}, fmt.Errorf("run %s is awaiting merge and its agent is closed; resume it to open a terminal", run.ID)
	}
	if strings.TrimSpace(run.RexSessionID) == "" && strings.TrimSpace(run.RexBlockID) == "" {
		return ipc.FocusRunResult{}, fmt.Errorf("run %s has no rex session", run.ID)
	}
	res, err := d.rex.FocusRun(ctx, rex.FocusTarget{
		RexHost:     run.RexHost,
		SessionID:   run.RexSessionID,
		WindowID:    run.RexWindowID,
		BlockID:     run.RexBlockID,
		ViewerBlock: strings.TrimSpace(viewerBlock),
	})
	if err != nil {
		return ipc.FocusRunResult{}, err
	}
	nextSession, nextWindow := strings.TrimSpace(res.SessionID), strings.TrimSpace(res.WindowID)
	if (nextSession != "" && nextSession != run.RexSessionID) || (nextWindow != "" && nextWindow != run.RexWindowID) {
		if nextSession != "" {
			run.RexSessionID = nextSession
		}
		if nextWindow != "" || nextSession != "" {
			run.RexWindowID = nextWindow
		}
		if mayTouch(run) == nil {
			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
				d.broadcastEvent("run.updated", &run)
			}
		}
		d.logRun(run, debuglog.Entry{
			Level:     "info",
			Component: "focus",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "focus.location_synced",
			Details: map[string]any{
				"session_id": run.RexSessionID,
				"window_id":  run.RexWindowID,
				"block_id":   run.RexBlockID,
			},
		})
	}
	return ipc.FocusRunResult{SessionID: run.RexSessionID, WindowID: run.RexWindowID}, nil
}
