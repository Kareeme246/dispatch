package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

const prMerged = "merged"

var ErrHandoffMoved = errors.New("the hand-off of this run has moved on")

type ServerRef struct {
	Alias   string
	RexHost string
}

type MirrorChange struct {
	Prev model.Run
	Run  model.Run
}

func (s *Store) ServerCursor(alias string) (ServerCursor, error) {
	var cursor ServerCursor
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err == nil {
			cursor = st.Servers[alias]
		}
		return err
	})
	return cursor, err
}

func (s *Store) changeRun(id string, fn func(st *persistedState, run *model.Run) error) (model.Run, error) {
	var out model.Run
	err := s.update(func(st *persistedState) error {
		run, ok := st.Runs[id]
		if !ok {
			return ErrNotFound
		}
		if err := fn(st, &run); err != nil {
			return err
		}
		run.UpdatedAt = time.Now().UTC()
		st.Runs[id] = run
		out = run
		return s.WriteManifest(run)
	})
	return out, err
}

func (s *Store) BeginHandoff(id, alias, epoch string) (model.Run, error) {
	return s.changeRun(id, func(_ *persistedState, run *model.Run) error {
		if run.Owner != "" || run.Status != model.RunQueued {
			return ErrHandoffMoved
		}
		run.Owner = alias
		run.Handoff = model.HandoffSending
		run.HandoffEpoch = epoch
		run.HandoffRecover = false
		run.AssignedHost = alias
		run.Rev = 0
		run.NextRetryAt = nil
		run.StatusMsg = "sending to " + alias
		return nil
	})
}

func (s *Store) changeHandoff(id string, want model.HandoffState, fn func(st *persistedState, run *model.Run)) (model.Run, error) {
	return s.changeRun(id, func(st *persistedState, run *model.Run) error {
		if run.Handoff != want {
			return ErrHandoffMoved
		}
		fn(st, run)
		return nil
	})
}

func (s *Store) AcceptHandoff(id string, ref ServerRef, epoch string, record model.Run) (model.Run, error) {
	return s.changeHandoff(id, model.HandoffSending, func(st *persistedState, run *model.Run) {
		st.adopt(run, ref, epoch, record)
	})
}

func (s *Store) AdoptImported(id string, ref ServerRef, epoch string, record model.Run) (model.Run, error) {
	return s.changeRun(id, func(st *persistedState, run *model.Run) error {
		if run.Owner != "" {
			return ErrHandoffMoved
		}
		st.adopt(run, ref, epoch, record)
		return nil
	})
}

func (s *Store) ReturnHandoff(id, reason string) (model.Run, error) {
	return s.changeHandoff(id, model.HandoffSending, func(st *persistedState, run *model.Run) {
		if !run.HasWorkspace() {
			run.AssignedHost = ""
		}
		run.Owner, run.Handoff, run.HandoffEpoch, run.HandoffRecover = "", "", "", false
		run.StatusMsg = "queued: " + reason
		st.stamp(run)
	})
}

func (s *Store) FailHandoff(id, reason string) (model.Run, error) {
	return s.changeHandoff(id, model.HandoffSending, func(st *persistedState, run *model.Run) {
		st.disown(run, model.RunFailed, reason)
	})
}

func (s *Store) WithdrawHandoff(id string) (model.Run, error) {
	return s.changeHandoff(id, model.HandoffSending, func(_ *persistedState, run *model.Run) {
		run.Handoff = model.HandoffWithdrawing
		run.HandoffRecover = false
		run.StatusMsg = "cancelling on " + run.Owner
	})
}

func (s *Store) SettleWithdraw(id string, ref ServerRef, epoch string, record *model.Run) (model.Run, error) {
	return s.changeHandoff(id, model.HandoffWithdrawing, func(st *persistedState, run *model.Run) {
		if record != nil {
			st.adopt(run, ref, epoch, *record)
			return
		}
		msg := "cancelled before it reached " + ref.Alias
		if run.HandoffEpoch != epoch {
			msg = "cancelled; " + ref.Alias + " was reset during hand-off, check it for a running agent"
		}
		st.disown(run, model.RunCancelled, msg)
	})
}

func (s *Store) ApplyMirror(ref ServerRef, epoch string, record model.Run) (MirrorChange, bool, error) {
	var (
		change  MirrorChange
		applied bool
	)
	err := s.update(func(st *persistedState) error {
		current, ok := st.Runs[record.ID]
		if !ok || current.Owner != ref.Alias || st.Servers[ref.Alias].Epoch != epoch {
			return nil
		}
		var err error
		change, applied, err = s.mirror(st, ref, epoch, record)
		return err
	})
	return change, applied, err
}

func (s *Store) ApplyChanges(ref ServerRef, set model.ChangeSet) ([]MirrorChange, error) {
	var changes []MirrorChange
	err := s.update(func(st *persistedState) error {
		listed := make(map[string]bool, len(set.Runs))
		for _, record := range set.Runs {
			listed[record.ID] = true
			change, applied, err := s.mirror(st, ref, set.Epoch, record)
			if err != nil {
				return err
			}
			if applied {
				changes = append(changes, change)
			}
		}
		for _, gone := range set.Gone {
			listed[gone.ID] = true
		}
		if set.Reset {
			lost, err := s.settleLost(st, ref, set.Epoch, listed)
			if err != nil {
				return err
			}
			changes = append(changes, lost...)
		}
		for _, gone := range set.Gone {
			change, applied, err := s.applyGone(st, ref, gone)
			if err != nil {
				return err
			}
			if applied {
				changes = append(changes, change)
			}
		}
		if cursor := st.Servers[ref.Alias]; cursor.Epoch != set.Epoch || cursor.Rev < set.Rev {
			st.Servers[ref.Alias] = ServerCursor{Epoch: set.Epoch, Rev: set.Rev}
		}
		return nil
	})
	return changes, err
}

func (s *Store) mirror(st *persistedState, ref ServerRef, epoch string, record model.Run) (MirrorChange, bool, error) {
	current, known := st.Runs[record.ID]
	switch {
	case !known:
		current = model.Run{ID: record.ID, Project: record.Project, Repo: record.Repo}
		var err error
		if current, err = s.PrepareRunDir(current); err != nil {
			return MirrorChange{}, false, err
		}
	case current.Owner != "" && current.Owner != ref.Alias, current.Handoff == model.HandoffWithdrawing:
		return MirrorChange{}, false, nil
	case current.Owner == ref.Alias && current.Handoff == "" && current.HandoffEpoch == epoch && record.Rev <= current.Rev:
		return MirrorChange{}, false, nil
	}
	next := current
	st.adopt(&next, ref, epoch, record)
	st.Runs[next.ID] = next
	return MirrorChange{Prev: current, Run: next}, true, s.WriteManifest(next)
}

func (s *Store) settleLost(st *persistedState, ref ServerRef, epoch string, listed map[string]bool) ([]MirrorChange, error) {
	var changes []MirrorChange
	for id, run := range st.Runs {
		if run.Owner != ref.Alias || listed[id] || run.HandoffEpoch == epoch || run.Handoff == model.HandoffWithdrawing {
			continue
		}
		prev := run
		switch {
		case run.Handoff == model.HandoffSending:
			run.HandoffEpoch = epoch
			run.HandoffRecover = true
			run.StatusMsg = "re-sending to " + ref.Alias + " after reset"
		case run.Status.IsTerminal():
			st.disown(&run, run.Status, "")
		default:
			st.disown(&run, model.RunFailed, ref.Alias+" lost this run"+whereabouts(run))
		}
		run.UpdatedAt = time.Now().UTC()
		st.Runs[id] = run
		if err := s.WriteManifest(run); err != nil {
			return changes, err
		}
		changes = append(changes, MirrorChange{Prev: prev, Run: run})
	}
	return changes, nil
}

func (s *Store) applyGone(st *persistedState, ref ServerRef, gone model.GoneRun) (MirrorChange, bool, error) {
	run, ok := st.Runs[gone.ID]
	if !ok || run.Owner != ref.Alias {
		return MirrorChange{}, false, nil
	}
	prev := run
	switch {
	case gone.Reason == GoneWithdrawn && run.Handoff == model.HandoffWithdrawing:
		st.disown(&run, model.RunCancelled, "cancelled before it reached "+ref.Alias)
	case gone.Reason == GonePruned && run.Handoff == "" && run.Status.IsTerminal():
		st.disown(&run, run.Status, "")
	case gone.Reason == GonePruned && run.Handoff == "":
		st.disown(&run, model.RunCancelled, "pruned on "+ref.Alias)
	default:
		return MirrorChange{}, false, nil
	}
	run.UpdatedAt = time.Now().UTC()
	st.Runs[gone.ID] = run
	return MirrorChange{Prev: prev, Run: run}, true, s.WriteManifest(run)
}

func (st *persistedState) serverInUse(alias string) error {
	live := 0
	for _, run := range st.Runs {
		if run.Owner == alias && (run.Handoff != "" || run.Status.IsLive()) {
			live++
		}
	}
	if live > 0 {
		return fmt.Errorf("%s still has %d unfinished run(s)", alias, live)
	}
	return nil
}

func (s *Store) ServerInUse(alias string) error {
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		return st.serverInUse(alias)
	})
}

func (s *Store) ForgetServer(ref ServerRef, force bool) ([]MirrorChange, error) {
	var changes []MirrorChange
	err := s.update(func(st *persistedState) error {
		if err := st.serverInUse(ref.Alias); err != nil && !force {
			return err
		}
		for id, run := range st.Runs {
			if run.Owner != ref.Alias {
				continue
			}
			prev := run
			if run.Handoff != "" || run.Status.IsLive() {
				st.disown(&run, model.RunCancelled, ref.Alias+" was removed"+whereabouts(run))
			} else {
				st.disown(&run, run.Status, "")
			}
			run.UpdatedAt = time.Now().UTC()
			st.Runs[id] = run
			if err := s.WriteManifest(run); err != nil {
				return err
			}
			changes = append(changes, MirrorChange{Prev: prev, Run: run})
		}
		delete(st.Servers, ref.Alias)
		return nil
	})
	return changes, err
}

func (st *persistedState) adopt(run *model.Run, ref ServerRef, epoch string, record model.Run) {
	prev := *run
	*run = record
	run.Owner = ref.Alias
	run.Handoff = ""
	run.HandoffEpoch = epoch
	run.HandoffRecover = false
	run.AssignedHost = ref.Alias
	run.RunDir, run.ArtifactDir = prev.RunDir, prev.ArtifactDir
	if prev.Repo.Name != "" {
		run.Repo = prev.Repo
	}
	if host := strings.TrimSpace(record.RexHost); host == "" || strings.EqualFold(host, "local") {
		run.RexHost = ref.RexHost
	}
	if delivered(*run) && !delivered(prev) {
		st.closeInternalIssues(*run)
		if prev.Status != "" {
			st.queueIssueCloses(trackerCloses(*run))
		}
	}
}

func (st *persistedState) disown(run *model.Run, status model.RunStatus, reason string) {
	now := time.Now().UTC()
	run.Owner, run.Handoff, run.HandoffEpoch, run.HandoffRecover = "", "", "", false
	run.DropWorkspace()
	run.RexHost, run.RexSessionID, run.RexWindowID, run.RexBlockID, run.ReviewBlockID = "", "", "", "", ""
	run.Actions = nil
	run.DisconnectedAt, run.PreDisconnectStatus, run.DisconnectEscalated = nil, "", false
	run.Status = status
	if reason != "" {
		run.StatusMsg = reason
	}
	if status == model.RunFailed && reason != "" {
		run.ErrorMsg = reason
	}
	if run.FinishedAt == nil {
		run.FinishedAt = &now
	}
	st.stamp(run)
}

func delivered(run model.Run) bool {
	return run.Status == model.RunFinished && run.PRState == prMerged
}

func (st *persistedState) closeInternalIssues(run model.Run) {
	now := time.Now().UTC()
	for _, it := range run.AllIssues() {
		if it.Source != model.SourceDispatch {
			continue
		}
		key := CanonicalIssueID(it.ID)
		issue, ok := st.Issues[run.Project][key]
		if !ok || issue.Closed() {
			continue
		}
		issue.State = model.IssueStateClosed
		issue.UpdatedAt = now
		issue.ClosedAt = &now
		st.Issues[run.Project][key] = issue
	}
}

func whereabouts(run model.Run) string {
	parts := slices.DeleteFunc([]string{labelled("branch ", run.Branch), labelled(run.WorkspaceKind()+" ", run.WorkspaceLabel())}, func(s string) bool { return s == "" })
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, ", ")
}

func labelled(label, value string) string {
	if value = strings.TrimSpace(value); value == "" {
		return ""
	}
	return label + value
}
