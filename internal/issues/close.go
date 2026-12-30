package issues

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

type IssueCloser interface {
	CloseIssue(ctx context.Context, id string) error
}

func CloseIssue(ctx context.Context, p Provider, id string) error {
	closer, ok := Unwrap(p).(IssueCloser)
	if !ok {
		return ErrUnsupported
	}
	if !model.ValidIssueID(id) {
		return fmt.Errorf("invalid issue ID %q", SanitizeLine(id))
	}
	if err := closer.CloseIssue(ctx, strings.TrimSpace(id)); err != nil {
		return &sanitizedError{err: err}
	}
	return nil
}

const linearWorkflowQuery = `query DispatchIssueWorkflow($id: String!) {
  issue(id: $id) {
    id
    state { type }
    team { states(first: 250) { nodes { id type position } } }
  }
}`

const linearSetStateMutation = `mutation DispatchIssueDone($id: String!, $state: String!) {
  issueUpdate(id: $id, input: { stateId: $state }) { success }
}`

type linearWorkflowState struct {
	ID       string  `json:"id"`
	Type     string  `json:"type"`
	Position float64 `json:"position"`
}

func (l *LinearProvider) CloseIssue(ctx context.Context, id string) error {
	ident, err := linearIssueID(id)
	if err != nil {
		return err
	}
	var data struct {
		Issue *struct {
			ID    string      `json:"id"`
			State linearState `json:"state"`
			Team  struct {
				States struct {
					Nodes []linearWorkflowState `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := l.query(ctx, linearWorkflowQuery, map[string]any{"id": ident}, &data); err != nil {
		return notFound(err, ident)
	}
	if data.Issue == nil {
		return fmt.Errorf("linear issue %s not found", ident)
	}
	if data.Issue.State.closed() {
		return nil
	}
	done, ok := firstCompletedState(data.Issue.Team.States.Nodes)
	if !ok {
		return fmt.Errorf("the Linear team of %s has no completed state", ident)
	}
	var updated struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := l.query(ctx, linearSetStateMutation, map[string]any{"id": data.Issue.ID, "state": done.ID}, &updated); err != nil {
		return err
	}
	if !updated.IssueUpdate.Success {
		return errors.New("linear did not update " + ident)
	}
	return nil
}

func firstCompletedState(states []linearWorkflowState) (linearWorkflowState, bool) {
	var first linearWorkflowState
	found := false
	for _, s := range states {
		if strings.EqualFold(s.Type, "completed") && (!found || s.Position < first.Position) {
			first, found = s, true
		}
	}
	return first, found
}
