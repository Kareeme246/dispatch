package store

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

const DispatchIssuePrefix = "D-"

func (s *Store) CreateIssue(project string, draft model.IssueDraft, author string) (model.InternalIssue, error) {
	project = strings.TrimSpace(project)
	title := strings.TrimSpace(draft.Title)
	if project == "" {
		return model.InternalIssue{}, fmt.Errorf("project is required")
	}
	if title == "" {
		return model.InternalIssue{}, fmt.Errorf("issue title is required")
	}
	now := time.Now().UTC()
	var created model.InternalIssue
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		byID := st.Issues[project]
		if byID == nil {
			byID = map[string]model.InternalIssue{}
			st.Issues[project] = byID
		}
		seq := st.IssueSeq[project]
		for {
			seq++
			if _, taken := byID[issueID(seq)]; !taken {
				break
			}
		}
		st.IssueSeq[project] = seq
		created = model.InternalIssue{
			Project:   project,
			ID:        issueID(seq),
			Title:     title,
			Body:      strings.TrimSpace(draft.Body),
			State:     model.IssueStateOpen,
			Author:    strings.TrimSpace(author),
			CreatedAt: now,
			UpdatedAt: now,
		}
		byID[created.ID] = created
		return s.writeStateLocked(st)
	})
	return created, err
}

func (s *Store) GetIssue(project, id string) (model.InternalIssue, error) {
	var found model.InternalIssue
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		issue, ok := st.Issues[strings.TrimSpace(project)][CanonicalIssueID(id)]
		if !ok {
			return ErrNotFound
		}
		found = issue
		return nil
	})
	return found, err
}

func (s *Store) ListIssues(project, state string) ([]model.InternalIssue, error) {
	state = strings.ToLower(strings.TrimSpace(state))
	var out []model.InternalIssue
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		for _, issue := range st.Issues[strings.TrimSpace(project)] {
			if state != "" && state != "all" && issue.State != state {
				continue
			}
			out = append(out, issue)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		return issueNumber(out[i].ID) > issueNumber(out[j].ID)
	})
	return out, err
}

func (s *Store) SetIssueState(project, id, state string) (model.InternalIssue, error) {
	state = strings.ToLower(strings.TrimSpace(state))
	if state != model.IssueStateOpen && state != model.IssueStateClosed {
		return model.InternalIssue{}, fmt.Errorf("invalid issue state %q", state)
	}
	var updated model.InternalIssue
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		project = strings.TrimSpace(project)
		key := CanonicalIssueID(id)
		issue, ok := st.Issues[project][key]
		if !ok {
			return ErrNotFound
		}
		if issue.State == state {
			updated = issue
			return nil
		}
		now := time.Now().UTC()
		issue.State = state
		issue.UpdatedAt = now
		issue.ClosedAt = nil
		if state == model.IssueStateClosed {
			issue.ClosedAt = &now
		}
		st.Issues[project][key] = issue
		updated = issue
		return s.writeStateLocked(st)
	})
	return updated, err
}

func CanonicalIssueID(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

func issueID(n int) string {
	return DispatchIssuePrefix + strconv.Itoa(n)
}

func issueNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, DispatchIssuePrefix))
	return n
}
