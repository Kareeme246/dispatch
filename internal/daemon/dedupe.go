package daemon

import (
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func (d *Daemon) findDuplicateRun(projectName string, reqIssues []model.RunIssue, task model.TaskType, idempotencyKey string, force bool) (model.Run, string, bool, error) {
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return model.Run{}, "", false, err
	}
	if idempotencyKey != "" {
		for _, r := range runs {
			if r.IdempotencyKey == idempotencyKey {
				return r, "idempotency_key", true, nil
			}
		}
	}
	if !force {
		for _, r := range runs {
			if r.Status.IsTerminal() {
				continue
			}
			if r.Project == projectName && r.Task == task && sameRunIssueSet(r.AllIssues(), reqIssues) {
				return r, "active_run", true, nil
			}
		}
	}
	return model.Run{}, "", false, nil
}

func (d *Daemon) logDeduplicatedRun(existing model.Run, reason string, req model.DispatchRequest) {
	d.logger.LogRun(existing.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     existing.ID,
		Host:      existing.AssignedHost,
		Action:    "run.deduplicated",
		Details: map[string]any{
			"reason":          reason,
			"project":         existing.Project,
			"source":          existing.Source,
			"issue_id":        existing.IssueID,
			"task":            string(existing.Task),
			"status":          string(existing.Status),
			"idempotency_key": req.IdempotencyKey,
		},
	})
}
