package store

import (
	"crypto/rand"
	"encoding/hex"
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
