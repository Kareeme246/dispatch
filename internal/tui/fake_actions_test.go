package tui

import (
	"context"
	"sync"

	"github.com/Kareeme246/dispatch/internal/ipc"
)

type fakeActionState struct {
	mu       sync.Mutex
	acted    []ipc.RunActionParams
	forwards []ipc.ForwardRunParams
	result   ipc.RunActionResult
	err      error
	url      string
}

var fakeActions sync.Map

func (d *fakeDaemon) actions() *fakeActionState {
	fresh := &fakeActionState{url: "http://127.0.0.1:41234"}
	if st, ok := fakeActions.LoadOrStore(d, fresh); ok {
		if state, ok := st.(*fakeActionState); ok {
			return state
		}
	}
	return fresh
}

func (d *fakeDaemon) RunAction(_ context.Context, params ipc.RunActionParams) (ipc.RunActionResult, error) {
	st := d.actions()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.acted = append(st.acted, params)
	return st.result, st.err
}

func (d *fakeDaemon) ForwardRun(_ context.Context, params ipc.ForwardRunParams) (ipc.ForwardRunResult, error) {
	st := d.actions()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.forwards = append(st.forwards, params)
	return ipc.ForwardRunResult{URL: st.url}, st.err
}
