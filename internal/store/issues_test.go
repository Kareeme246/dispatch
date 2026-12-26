package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	tmp := t.TempDir()
	s, err := Open(filepath.Join(tmp, "state.json"), filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return s
}

func TestDispatchIssuesAreNumberedPerProjectAndPersist(t *testing.T) {
	s := openTestStore(t)

	first, err := s.CreateIssue("app", model.IssueDraft{Title: "  Bump lipgloss  ", Body: "\nFix widths\n"}, "kareem")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if first.ID != "D-1" || first.Title != "Bump lipgloss" || first.Body != "Fix widths" || first.State != model.IssueStateOpen || first.Author != "kareem" {
		t.Fatalf("unexpected first issue %+v", first)
	}
	second, _ := s.CreateIssue("app", model.IssueDraft{Title: "Second"}, "")
	other, _ := s.CreateIssue("api", model.IssueDraft{Title: "Other project"}, "")
	if second.ID != "D-2" || other.ID != "D-1" {
		t.Fatalf("expected per-project numbering, got app=%s api=%s", second.ID, other.ID)
	}

	reopened, err := Open(s.statePath, s.runsDir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := reopened.GetIssue("app", "d-1")
	if err != nil || got.Title != "Bump lipgloss" {
		t.Fatalf("expected a case-insensitive lookup after reopen, got %+v err=%v", got, err)
	}
	if _, err := reopened.GetIssue("api", "D-2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for a missing issue, got %v", err)
	}
}

func TestDispatchIssueStateAndListing(t *testing.T) {
	s := openTestStore(t)
	for _, title := range []string{"one", "two", "three"} {
		if _, err := s.CreateIssue("app", model.IssueDraft{Title: title}, ""); err != nil {
			t.Fatalf("create %s: %v", title, err)
		}
	}
	closed, err := s.SetIssueState("app", "D-2", model.IssueStateClosed)
	if err != nil || !closed.Closed() || closed.ClosedAt == nil {
		t.Fatalf("expected D-2 closed with a timestamp, got %+v err=%v", closed, err)
	}

	open, _ := s.ListIssues("app", model.IssueStateOpen)
	if len(open) != 2 || open[0].ID != "D-3" || open[1].ID != "D-1" {
		t.Fatalf("expected open issues newest first, got %+v", open)
	}
	all, _ := s.ListIssues("app", "all")
	if len(all) != 3 {
		t.Fatalf("expected every issue for all, got %d", len(all))
	}

	reopened, err := s.SetIssueState("app", "d-2", model.IssueStateOpen)
	if err != nil || reopened.Closed() || reopened.ClosedAt != nil {
		t.Fatalf("expected D-2 reopened, got %+v err=%v", reopened, err)
	}
	if _, err := s.SetIssueState("app", "D-9", model.IssueStateClosed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound closing a missing issue, got %v", err)
	}
	if _, err := s.SetIssueState("app", "D-1", "done"); err == nil {
		t.Fatalf("expected an invalid state to be rejected")
	}
	if _, err := s.CreateIssue("app", model.IssueDraft{Title: "  "}, ""); err == nil {
		t.Fatalf("expected an empty title to be rejected")
	}
}
