package store

import (
	"slices"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

type IssueClose struct {
	Project   string    `json:"project"`
	Source    string    `json:"source"`
	IssueID   string    `json:"issue_id"`
	RunID     string    `json:"run_id"`
	QueuedAt  time.Time `json:"queued_at"`
	LastError string    `json:"last_error,omitempty"`
}

func (c IssueClose) sameIssue(o IssueClose) bool {
	return c.Project == o.Project && c.Source == o.Source && c.IssueID == o.IssueID
}

func trackerCloses(run model.Run) []IssueClose {
	var out []IssueClose
	for _, it := range run.AllIssues() {
		if it.Source == "" || it.Source == model.SourceDispatch || it.Source == model.SourceGitHub {
			continue
		}
		out = append(out, IssueClose{Project: run.Project, Source: it.Source, IssueID: it.ID, RunID: run.ID, QueuedAt: time.Now().UTC()})
	}
	return out
}

func (st *persistedState) queueIssueCloses(closes []IssueClose) {
	for _, c := range closes {
		if !slices.ContainsFunc(st.IssueCloses, c.sameIssue) {
			st.IssueCloses = append(st.IssueCloses, c)
		}
	}
}

func (s *Store) QueueIssueCloses(run model.Run) error {
	closes := trackerCloses(run)
	if len(closes) == 0 {
		return nil
	}
	return s.update(func(st *persistedState) error {
		st.queueIssueCloses(closes)
		return nil
	})
}

func (s *Store) PendingIssueCloses() ([]IssueClose, error) {
	var out []IssueClose
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err == nil {
			out = st.IssueCloses
		}
		return err
	})
	return out, err
}

func (s *Store) SettleIssueClose(c IssueClose) error {
	return s.update(func(st *persistedState) error {
		st.IssueCloses = slices.DeleteFunc(st.IssueCloses, c.sameIssue)
		return nil
	})
}

func (s *Store) NoteIssueCloseError(c IssueClose, reason string) error {
	return s.update(func(st *persistedState) error {
		if i := slices.IndexFunc(st.IssueCloses, c.sameIssue); i >= 0 {
			st.IssueCloses[i].LastError = reason
		}
		return nil
	})
}
