package store

import (
	"slices"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	CodeEpochMismatch = "epoch_mismatch"
	CodeConflict      = "conflict"
	CodeWithdrawn     = "withdrawn"
	CodeNoSlot        = "no_slot"
	CodeNoHarness     = "no_harness"
	CodeNoSandbox     = "no_sandbox"
)

type Refusal struct {
	Code    string
	Message string
}

func (r *Refusal) Error() string {
	return r.Message
}

type Submission struct {
	Run         model.Run
	Epoch       string
	RequireSlot bool
	MaxRuns     int
	HasHarness  bool
	Prepare     func(model.Run) error
}

func (s *Store) Epoch() (string, error) {
	var epoch string
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err == nil {
			epoch = st.Epoch
		}
		return err
	})
	return epoch, err
}

func (s *Store) Submit(sub Submission) (run model.Run, epoch string, created bool, err error) {
	err = s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		epoch = st.Epoch
		if sub.Epoch != st.Epoch {
			return &Refusal{Code: CodeEpochMismatch, Message: "the server's state was reset"}
		}
		existing, known, err := st.runOfMaster(sub.Run.ID, sub.Run.MasterID)
		if err != nil || known {
			run = existing
			return err
		}
		if _, gone := st.Gone[sub.Run.ID]; gone {
			return &Refusal{Code: CodeWithdrawn, Message: "run " + sub.Run.ID + " was withdrawn"}
		}
		if sub.RequireSlot && st.slotsTaken() >= sub.MaxRuns {
			return &Refusal{Code: CodeNoSlot, Message: "no free slot"}
		}
		if !sub.HasHarness {
			return &Refusal{Code: CodeNoHarness, Message: "harness " + sub.Run.Harness + " is not available"}
		}
		if _, err := sub.Run.SandboxProvider(); err != nil {
			return &Refusal{Code: CodeNoSandbox, Message: err.Error()}
		}
		next := sub.Run
		next.RunDir, next.ArtifactDir = "", ""
		if next, err = s.PrepareRunDir(next); err != nil {
			return err
		}
		if err := sub.Prepare(next); err != nil {
			return err
		}
		next.UpdatedAt = time.Now().UTC()
		st.stamp(&next)
		st.Runs[next.ID] = next
		if err := s.writeStateLocked(st); err != nil {
			return err
		}
		run, created = next, true
		return s.WriteManifest(next)
	})
	return run, epoch, created, err
}

func (s *Store) Import(run model.Run, prepare func(model.Run) error) (imported model.Run, created bool, err error) {
	err = s.update(func(st *persistedState) error {
		existing, known, err := st.runOfMaster(run.ID, run.MasterID)
		if err != nil || known {
			imported = existing
			return err
		}
		if _, gone := st.Gone[run.ID]; gone {
			return &Refusal{Code: CodeWithdrawn, Message: "run " + run.ID + " was already removed there"}
		}
		if _, err := run.SandboxProvider(); err != nil {
			return err
		}
		next := run
		next.RunDir, next.ArtifactDir = "", ""
		if next, err = s.PrepareRunDir(next); err != nil {
			return err
		}
		if err := prepare(next); err != nil {
			return err
		}
		st.stamp(&next)
		st.Runs[next.ID] = next
		imported, created = next, true
		return s.WriteManifest(next)
	})
	return imported, created, err
}

func (s *Store) Withdraw(id, masterID string) (run *model.Run, epoch string, err error) {
	err = s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		epoch = st.Epoch
		existing, known, err := st.runOfMaster(id, masterID)
		if err != nil {
			return err
		}
		if known {
			run = &existing
			return nil
		}
		if _, gone := st.Gone[id]; gone {
			return nil
		}
		st.markGone(id, masterID, GoneWithdrawn, time.Now().UTC())
		return s.writeStateLocked(st)
	})
	return run, epoch, err
}

func (s *Store) Changes(masterID, epoch string, since int64) (model.ChangeSet, error) {
	var set model.ChangeSet
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		set = model.ChangeSet{Epoch: st.Epoch, Rev: st.Rev, Reset: epoch != st.Epoch || since > st.Rev}
		if set.Reset {
			since = 0
		}
		for _, run := range st.Runs {
			if run.MasterID == masterID && run.Rev > since {
				set.Runs = append(set.Runs, run)
			}
		}
		for id, gone := range st.Gone {
			if gone.MasterID == masterID && gone.Rev > since {
				set.Gone = append(set.Gone, model.GoneRun{ID: id, Reason: gone.Reason})
			}
		}
		return nil
	})
	slices.SortFunc(set.Runs, func(a, b model.Run) int { return int(a.Rev - b.Rev) })
	slices.SortFunc(set.Gone, func(a, b model.GoneRun) int { return strings.Compare(a.ID, b.ID) })
	return set, err
}

func (s *Store) SetObservedClosed(id, masterID string, closed []string) (model.Run, bool, error) {
	var (
		out     model.Run
		changed bool
	)
	closed = slices.Compact(slices.Sorted(slices.Values(closed)))
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		run, known, err := st.runOfMaster(id, masterID)
		if err != nil {
			return err
		}
		if !known {
			return ErrNotFound
		}
		out = run
		if slices.Equal(run.ObservedClosed, closed) {
			return nil
		}
		run.ObservedClosed = closed
		st.stamp(&run)
		st.Runs[id] = run
		if err := s.writeStateLocked(st); err != nil {
			return err
		}
		out, changed = run, true
		return s.WriteManifest(run)
	})
	return out, changed, err
}

func (st *persistedState) runOfMaster(id, masterID string) (model.Run, bool, error) {
	run, ok := st.Runs[id]
	if ok && run.MasterID != masterID {
		return model.Run{}, false, &Refusal{Code: CodeConflict, Message: "run " + id + " belongs to another master"}
	}
	return run, ok, nil
}

func (st *persistedState) slotsTaken() int {
	taken := 0
	for _, run := range st.Runs {
		if run.Status == model.RunQueued || run.HoldsHostSlot() {
			taken++
		}
	}
	return taken
}
