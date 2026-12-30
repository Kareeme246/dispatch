package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) dispatchTargets(req *model.DispatchRequest) ([]resolvedDispatchIssue, *model.IssueDraft, error) {
	draft := req.NewIssue
	if draft == nil || strings.TrimSpace(draft.Title+draft.Body) == "" {
		req.NewIssue = nil
		resolved, err := d.resolveDispatchIssues(req)
		return resolved, nil, err
	}
	if len(model.NormalizeDispatchIssues(*req)) > 0 {
		return nil, nil, errors.New("pass either issue_id or new_issue, not both")
	}
	clean, err := issues.NormalizeDispatchDraft(*draft)
	if err != nil {
		return nil, nil, fmt.Errorf("new_issue: %w", err)
	}
	return nil, &clean, nil
}

func (d *Daemon) createDraftIssue(ctx context.Context, project model.Project, req *model.DispatchRequest, draft model.IssueDraft) ([]resolvedDispatchIssue, *model.Run, error) {
	existing, dupReason, found, err := d.findDuplicateRun(project.Name, nil, req.Task, req.IdempotencyKey, true)
	if err != nil {
		return nil, nil, fmt.Errorf("check duplicate run: %w", err)
	}
	if found {
		d.logDeduplicatedRun(existing, dupReason, *req)
		return nil, &existing, nil
	}
	prov, ok := d.issues.Get(model.SourceDispatch)
	if !ok || !prov.Available() {
		return nil, nil, errors.New("dispatch issues are unavailable to the daemon")
	}
	detail, err := issues.CreateProjectIssue(ctx, prov, project, issues.CreateIssueRequest{Title: draft.Title, Body: draft.Body})
	if err != nil {
		return nil, nil, fmt.Errorf("create dispatch issue: %w", err)
	}
	d.logger.Log(debuglog.Entry{
		Level:     "info",
		Component: "dispatch",
		Action:    "issue.created",
		Details:   map[string]any{"source": model.SourceDispatch, "issue_id": detail.ID, "project": project.Name},
	})
	req.Source = model.SourceDispatch
	req.IssueID = detail.ID
	req.IssueTitle = detail.Title
	req.NewIssue = nil
	resolved, err := d.resolveDispatchIssues(req)
	return resolved, nil, err
}

func (d *Daemon) closeDeliveredIssues(run model.Run, state delivery.State) {
	if state.PRState != delivery.PRMerged || d.cfg.IsServer() {
		return
	}
	if err := d.store.QueueIssueCloses(run); err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{Level: "warn", Component: "dispatch", RunID: run.ID, Action: "issue.close", Error: err.Error()})
	}
	for _, it := range run.AllIssues() {
		if !issues.IsInternal(it.Source) {
			continue
		}
		if _, err := d.store.SetIssueState(run.Project, it.ID, model.IssueStateClosed); err != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "warn",
				Component: "dispatch",
				RunID:     run.ID,
				Action:    "issue.close",
				Error:     err.Error(),
				Details:   map[string]any{"issue_id": it.ID, "project": run.Project},
			})
		}
	}
}
