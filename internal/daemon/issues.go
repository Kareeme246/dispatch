package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func newDeliveryChecker(runner execx.Runner, reg *issues.Registry) *delivery.Checker {
	checker := delivery.NewChecker(runner)
	for _, p := range reg.All() {
		if p.Name() != model.SourceGitHub {
			checker.Track(p.Name(), p)
		}
	}
	return checker
}

func (d *Daemon) issueSource(project model.Project, req *model.DispatchRequest) (issues.Provider, error) {
	if !model.ValidIssueID(req.IssueID) {
		return nil, fmt.Errorf("invalid issue_id %q", issues.SanitizeLine(req.IssueID))
	}
	prov, err := d.issues.Resolve(project, req.Source, req.IssueID)
	if err != nil {
		return nil, err
	}
	if !prov.Available() {
		return nil, fmt.Errorf("%s issues are unavailable to the daemon: %s (fix it, then run 'dispatch daemon stop' so the next command restarts the daemon)", prov.DisplayName(), prov.StatusNote())
	}
	req.Source = prov.Name()
	req.IssueID = strings.TrimPrefix(strings.TrimSpace(req.IssueID), "#")
	return prov, nil
}

func (d *Daemon) fetchIssue(ctx context.Context, prov issues.Provider, project model.Project, req *model.DispatchRequest) *model.IssueDetail {
	id := req.IssueID
	detail, err := prov.Get(ctx, project, id)
	if err != nil {
		d.logger.Log(debuglog.Entry{
			Level:     "warn",
			Component: "dispatch",
			Action:    "issue.fetch",
			Error:     err.Error(),
			Details:   map[string]any{"source": prov.Name(), "issue_id": id, "project": project.Name},
		})
		return nil
	}
	if detail != nil && strings.EqualFold(detail.ID, id) {
		req.IssueID = detail.ID
	}
	return detail
}
