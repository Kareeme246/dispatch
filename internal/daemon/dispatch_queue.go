package daemon

import (
	"fmt"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) createQueuedRun(run model.Run, details []*model.IssueDetail) (model.Run, error) {
	run, err := d.store.PrepareRunDir(run)
	if err == nil {
		err = d.writeRunPrompts(run, details)
	}
	if err != nil {
		_, _ = d.store.RemoveRunDir(run.RunDir)
		return model.Run{}, err
	}

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: run.CreatedAt,
		RunID:     run.ID,
		Type:      "queued",
		Status:    model.RunQueued,
		Message:   "run queued",
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.RequestedHost,
		Action:    "run.queued",
		Details: map[string]any{
			"project":        run.Project,
			"source":         run.Source,
			"issue_id":       run.IssueID,
			"task":           string(run.Task),
			"harness":        run.Harness,
			"model":          run.Model,
			"effort":         run.Effort,
			"priority":       string(run.Priority),
			"design_hook":    run.DesignHook,
			"review":         run.ReviewMethod,
			"merge":          string(run.MergePolicy),
			"requested_host": run.RequestedHost,
		},
	})

	created, err := d.store.CreateRun(run)
	if err != nil {
		_, _ = d.store.RemoveRunDir(run.RunDir)
		return model.Run{}, fmt.Errorf("create run: %w", err)
	}
	return created, nil
}
