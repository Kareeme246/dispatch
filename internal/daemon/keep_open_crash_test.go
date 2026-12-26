package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestOpenAgentWindowKeepOpenPreservesCrashStateUntilPolled(t *testing.T) {
	var (
		mu          sync.Mutex
		keepOpen    bool
		blockExists bool
		exited      bool
		blockClosed bool
	)

	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "treehouse":
			if len(args) > 0 && args[0] == "get" {
				return []byte("/tmp/wt-keep-open\n"), nil, nil
			}
			return nil, nil, nil
		case "gh":
			if len(args) > 0 && args[0] == "pr" {
				return []byte("[]"), nil, nil
			}
			return []byte(`{"state":"OPEN","title":"Keep open crash test","body":"repro"}`), nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[{"session_id":"sess-ko","label":"dispatch-dispatch"}]}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "window" && args[1] == "new" {
				sep := slices.Index(args, "--")
				flagArgs := args
				if sep >= 0 {
					flagArgs = args[:sep]
				}
				keepOpen = slices.Contains(flagArgs, "--keep-open")
				blockExists = true
				exited = false
				return []byte(`{"window_id":"win-ko","block_id":"blk-ko"}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "close" {
				blockExists = false
				blockClosed = true
				return nil, nil, nil
			}
			if len(args) >= 2 && args[0] == "block" && args[1] == "inspect" {
				if !blockExists {
					return nil, []byte("Error: block not found"), errors.New("exit 1")
				}
				return []byte(`{"session_id":"sess-ko","block":{"block_id":"blk-ko","window_id":"win-ko"}}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "program_status" {
				if !blockExists {
					return nil, []byte("Error: block not found"), errors.New("exit 1")
				}
				return []byte(`{"records":[{"state":"working","app":"claude","msg":"running"}]}`), nil, nil
			}
			if len(args) >= 5 && args[0] == "block" && args[1] == "call" && args[4] == "process" {
				if !blockExists {
					return nil, []byte("Error: block not found"), errors.New("exit 1")
				}
				if exited {
					return []byte(`{"running":false,"last_exit":{"code":7}}`), nil, nil
				}
				return []byte(`{"running":true}`), nil, nil
			}
			if len(args) >= 2 && args[0] == "capture" {
				if !blockExists {
					return nil, []byte("Error: block not found"), errors.New("exit 1")
				}
				return []byte("compiling...\nfatal: exit 7 crash\n"), nil, nil
			}
		}
		return nil, nil, nil
	})

	run := newLifecycleRun(t, st, "run-keep-open-crash", model.RunParked)
	run.RexBlockID = ""
	run.RexWindowID = ""
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte("# Task"), 0o644); err != nil {
		t.Fatal(err)
	}

	resumed, err := d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.RexBlockID != "blk-ko" {
		t.Fatalf("expected launched block blk-ko, got %q", resumed.RexBlockID)
	}

	mu.Lock()
	exited = true
	if !keepOpen {
		blockExists = false
	}
	mu.Unlock()

	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatalf("PollStatuses: %v", err)
	}

	got, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.RunParked || got.StopReason != model.StopReasonProcessCrashed {
		t.Fatalf("expected parked with process_crashed (not block_vanished), got status=%s stop_reason=%q", got.Status, got.StopReason)
	}
	if got.ExitCode == nil || *got.ExitCode != 7 {
		t.Fatalf("expected exit_code=7, got %v", got.ExitCode)
	}
	if !strings.Contains(got.LastOutputTail, "fatal: exit 7 crash") {
		t.Fatalf("expected captured output tail, got %q", got.LastOutputTail)
	}
	rawTail, err := os.ReadFile(filepath.Join(got.RunDir, lastOutputFileName))
	if err != nil || !strings.Contains(string(rawTail), "fatal: exit 7 crash") {
		t.Fatalf("expected last_output.txt persisted, err=%v raw=%q", err, string(rawTail))
	}
	mu.Lock()
	closed := blockClosed
	mu.Unlock()
	if !closed || got.RexBlockID != "" {
		t.Fatalf("expected dead block closed and cleared, closed=%v blockID=%q", closed, got.RexBlockID)
	}
}
