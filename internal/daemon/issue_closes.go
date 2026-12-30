package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/store"
)

const issueCloseRetryFor = 7 * 24 * time.Hour

func (d *Daemon) closeTrackerIssues(ctx context.Context) {
	if d.cfg.IsServer() {
		return
	}
	pending, err := d.store.PendingIssueCloses()
	if err != nil {
		return
	}
	for _, c := range pending {
		d.closeTrackerIssue(ctx, c)
	}
}

func (d *Daemon) closeTrackerIssue(ctx context.Context, c store.IssueClose) {
	err := issues.ErrUnsupported
	if provider, ok := d.issues.Get(c.Source); ok {
		err = issues.CloseIssue(ctx, provider, c.IssueID)
	}
	if ctx.Err() != nil {
		return
	}
	switch {
	case err == nil:
		_ = d.store.SettleIssueClose(c)
		d.logIssueClose(c, "info", "issue.closed", nil)
	case errors.Is(err, issues.ErrUnsupported):
		_ = d.store.SettleIssueClose(c)
	case time.Since(c.QueuedAt) > issueCloseRetryFor:
		_ = d.store.SettleIssueClose(c)
		d.logIssueClose(c, "error", "issue.close_given_up", err)
	case err.Error() != c.LastError:
		_ = d.store.NoteIssueCloseError(c, err.Error())
		d.logIssueClose(c, "warn", "issue.close", err)
	}
}

func (d *Daemon) logIssueClose(c store.IssueClose, level, action string, err error) {
	entry := debuglog.Entry{
		Level:     level,
		Component: "issues",
		RunID:     c.RunID,
		Action:    action,
		Details:   map[string]any{"source": c.Source, "issue_id": c.IssueID, "project": c.Project},
	}
	if err != nil {
		entry.Error = err.Error()
	}
	d.logger.Log(entry)
}
