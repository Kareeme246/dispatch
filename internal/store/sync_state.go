package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	GonePruned    = "pruned"
	GoneWithdrawn = "withdrawn"

	goneRetention = 30 * 24 * time.Hour
)

type GoneRun struct {
	MasterID string    `json:"master_id,omitempty"`
	Rev      int64     `json:"rev"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
}

type ServerCursor struct {
	Epoch string `json:"epoch"`
	Rev   int64  `json:"rev"`
}

var ErrNotOwner = errors.New("this run belongs to a server")

func (s *Store) update(fn func(st *persistedState) error) error {
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if err := fn(st); err != nil {
			return err
		}
		return s.writeStateLocked(st)
	})
}

func (s *Store) Watch() <-chan struct{} {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watch == nil {
		s.watch = make(chan struct{})
	}
	return s.watch
}

func (s *Store) announce(rev int64) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watch != nil && rev != s.seenRev {
		close(s.watch)
		s.watch = nil
	}
	s.seenRev = rev
}

func newEpoch() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (st *persistedState) stamp(r *model.Run) {
	st.Rev++
	r.Rev = st.Rev
}

func (st *persistedState) markGone(id, masterID, reason string, now time.Time) {
	for old, g := range st.Gone {
		if now.Sub(g.At) > goneRetention {
			delete(st.Gone, old)
		}
	}
	st.Rev++
	st.Gone[id] = GoneRun{MasterID: masterID, Rev: st.Rev, Reason: reason, At: now}
}
