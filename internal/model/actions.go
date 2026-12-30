package model

import "time"

type RunActionKind string

const (
	ActionOpenBoard     RunActionKind = "open-board"
	ActionApprove       RunActionKind = "approve"
	ActionDeny          RunActionKind = "deny"
	ActionApproveDesign RunActionKind = "approve-design"
	ActionOpenReview    RunActionKind = "open-review"
	ActionJump          RunActionKind = "jump"
	ActionSend          RunActionKind = "send"
)

const BlockedOnPermission = "permission"

var AllRunActionKinds = []RunActionKind{ActionOpenBoard, ActionApprove, ActionDeny, ActionApproveDesign, ActionOpenReview, ActionJump}

type RunAction struct {
	Kind       RunActionKind `json:"kind"`
	Label      string        `json:"label"`
	Pending    bool          `json:"pending,omitempty"`
	Since      time.Time     `json:"since,omitzero"`
	URL        string        `json:"url,omitempty"`
	Prompt     string        `json:"prompt,omitempty"`
	PromptHash string        `json:"prompt_hash,omitempty"`
	Note       string        `json:"note,omitempty"`
}

func ValidRunActionKind(k RunActionKind) bool {
	for _, known := range AllRunActionKinds {
		if k == known {
			return true
		}
	}
	return false
}

func (a RunAction) sameRequest(b RunAction) bool {
	return a.Kind == b.Kind && a.Label == b.Label && a.Pending == b.Pending && a.URL == b.URL &&
		a.Prompt == b.Prompt && a.PromptHash == b.PromptHash && a.Note == b.Note
}

func CarryActionTimes(prev, next []RunAction, now time.Time) []RunAction {
	out := make([]RunAction, len(next))
	for i, a := range next {
		a.Since = now
		for _, old := range prev {
			if old.sameRequest(a) && !old.Since.IsZero() {
				a.Since = old.Since
				break
			}
		}
		out[i] = a
	}
	return out
}

func SameActions(a, b []RunAction) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].sameRequest(b[i]) || !a[i].Since.Equal(b[i].Since) {
			return false
		}
	}
	return true
}

func (r Run) AvailableActions() []RunAction {
	switch r.Status {
	case RunWorking, RunBlocked, RunIdle:
		return r.Actions
	default:
		return nil
	}
}

func (r Run) Action(kind RunActionKind) (RunAction, bool) {
	for _, a := range r.AvailableActions() {
		if a.Kind == kind {
			return a, true
		}
	}
	return RunAction{}, false
}

func (r Run) PendingAction() (RunAction, bool) {
	for _, a := range r.AvailableActions() {
		if a.Pending {
			return a, true
		}
	}
	return RunAction{}, false
}

func (r Run) NeedsUser() bool {
	switch r.Status {
	case RunBlocked, RunIdle:
		return true
	case RunDisconnected:
		return r.DisconnectEscalated
	case RunParked:
		return r.WasInterrupted()
	case RunAwaitingMerge:
		return r.PRProblem != ""
	case RunFailed:
		return r.HasWorkspace()
	default:
		_, pending := r.PendingAction()
		return pending
	}
}

func (r Run) WaitingSince() time.Time {
	if a, ok := r.PendingAction(); ok && !a.Since.IsZero() {
		return a.Since
	}
	if r.Status == RunDisconnected && r.DisconnectedAt != nil {
		return *r.DisconnectedAt
	}
	if r.Status.IsTerminal() && r.FinishedAt != nil {
		return *r.FinishedAt
	}
	return r.UpdatedAt
}
