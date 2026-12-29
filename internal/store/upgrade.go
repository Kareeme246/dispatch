package store

import (
	"errors"

	"github.com/Kareeme246/dispatch/internal/model"
)

var ErrSandboxChanged = errors.New("the sandbox of a run cannot change after it was created")

func (st *persistedState) upgrade() {
	if st.Version >= stateVersion {
		return
	}
	if st.Version < sandboxedRunsSince {
		for id, run := range st.Runs {
			st.Runs[id] = withoutSandbox(run)
		}
	}
	st.Version, st.upgraded = stateVersion, true
}

func withoutSandbox(run model.Run) model.Run {
	if run.Sandbox.Provider == "" {
		run.Sandbox.Provider = model.SandboxNone
	}
	return run
}
