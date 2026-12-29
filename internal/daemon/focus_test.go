package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestFocusRunDoesNotMoveWindowWhenRemoteControlIsOff(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		switch {
		case len(args) >= 2 && args[0] == "client" && args[1] == "ls":
			return []byte(`{"clients":[{"client_id":"client:app","connection_state":"connected","info":{"kind":"app"}}]}`), nil, nil
		case len(args) >= 3 && args[2] == "do":
			return nil, []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General."), errors.New("exit 1")
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "block:viewer":
			return []byte(`{"session_id":"session:viewer","block":{"window_id":"window:tui"}}`), nil, nil
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect":
			return []byte(`{"session_id":"session:agent","block":{"window_id":"window:agent"}}`), nil, nil
		}
		return nil, nil, nil
	})
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-focus-remote-off",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "7",
		Status:       model.RunWorking,
		RexSessionID: "session:agent",
		RexWindowID:  "window:agent",
		RexBlockID:   "block:agent",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	if _, err := d.FocusRun(context.Background(), run.ID, "block:viewer"); err == nil || !strings.Contains(err.Error(), "remote control is off") {
		t.Fatalf("expected Remote Control error instead of moving block, got %v", err)
	}
	if runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 2 && c.Args[0] == "window" && c.Args[1] == "move"
	}) {
		t.Fatalf("FocusRun must never call rex window move")
	}
	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got.RexSessionID != "session:agent" || got.RexWindowID != "window:agent" {
		t.Fatalf("expected stored rex location unchanged, got session=%q window=%q", got.RexSessionID, got.RexWindowID)
	}
}

func TestFocusRunFocusesSameSessionInPlaceWhenRemoteControlIsOff(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		switch {
		case len(args) >= 2 && args[0] == "client" && args[1] == "ls":
			return []byte(`{"clients":[{"client_id":"client:app","connection_state":"connected","info":{"kind":"app"}}]}`), nil, nil
		case len(args) >= 3 && args[2] == "do":
			return nil, []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General."), errors.New("exit 1")
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "block:viewer":
			return []byte(`{"session_id":"session:shared","block":{"window_id":"window:tui"}}`), nil, nil
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect":
			return []byte(`{"session_id":"session:shared","block":{"window_id":"window:agent"}}`), nil, nil
		}
		return nil, nil, nil
	})
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-focus-same-session",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "8",
		Status:       model.RunWorking,
		RexSessionID: "session:shared",
		RexWindowID:  "window:agent",
		RexBlockID:   "block:agent",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	res, err := d.FocusRun(context.Background(), run.ID, "block:viewer")
	if err != nil {
		t.Fatalf("expected same-session in-place focus to succeed, got %v", err)
	}
	if res.SessionID != "session:shared" || res.WindowID != "window:agent" {
		t.Fatalf("unexpected FocusRun result: %+v", res)
	}
	if runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 2 && c.Args[0] == "window" && c.Args[1] == "move"
	}) {
		t.Fatalf("FocusRun must never call rex window move")
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 3 && c.Args[0] == "window" && c.Args[1] == "focus" && c.Args[2] == "window:agent"
	}) {
		t.Fatalf("expected rex window focus for same-session jump")
	}
}

func TestFocusRunSyncsUserMovedBlockLocation(t *testing.T) {
	_, st, runner, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		if name != "rex" {
			return nil, nil, nil
		}
		switch {
		case len(args) >= 2 && args[0] == "client" && args[1] == "ls":
			return []byte(`{"clients":[{"client_id":"client:app","connection_state":"connected","info":{"kind":"app"}}]}`), nil, nil
		case len(args) >= 3 && args[0] == "block" && args[1] == "inspect" && args[2] == "block:agent":
			return []byte(`{"session_id":"session:moved-by-user","block":{"window_id":"window:new"}}`), nil, nil
		}
		return []byte(`{}`), nil, nil
	})
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-focus-synced",
		Project:      "dispatch",
		Source:       "github",
		IssueID:      "9",
		Status:       model.RunWorking,
		RexSessionID: "session:old",
		RexWindowID:  "window:old",
		RexBlockID:   "block:agent",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	res, err := d.FocusRun(context.Background(), run.ID, "block:viewer")
	if err != nil {
		t.Fatalf("expected FocusRun to jump to live location, got %v", err)
	}
	if res.SessionID != "session:moved-by-user" || res.WindowID != "window:new" {
		t.Fatalf("unexpected FocusRun result: %+v", res)
	}
	if runner.hasCall(func(c runnerCall) bool {
		return c.Name == "rex" && len(c.Args) >= 2 && c.Args[0] == "window" && c.Args[1] == "move"
	}) {
		t.Fatalf("FocusRun must never call rex window move")
	}
	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got.RexSessionID != "session:moved-by-user" || got.RexWindowID != "window:new" {
		t.Fatalf("expected synced live location in store, got session=%q window=%q", got.RexSessionID, got.RexWindowID)
	}
}
