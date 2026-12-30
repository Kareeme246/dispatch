package cli

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestConfigShowAndSetSplitReviewBlock(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	code, out, errOut := runCLI(t, baseDir, runner, nil, "config", "show")
	if code != 0 || !strings.Contains(out, "hooks.split_review_block: false") {
		t.Fatalf("expected config show default false (%d): out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "config", "set", "hooks.split_review_block", "true")
	if code != 0 || !strings.Contains(out, "value: true") {
		t.Fatalf("expected config set true (%d): out=%s err=%s", code, out, errOut)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !cfg.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock=true persisted to config.yaml")
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "config", "set", "hooks.split_review_block", "notabool")
	if code != 2 || !strings.Contains(out+errOut, "invalid boolean value") {
		t.Fatalf("expected usage error for invalid boolean (%d): out=%s err=%s", code, out, errOut)
	}
}

func TestRunStartSplitReviewFlags(t *testing.T) {
	baseDir, _ := seedActionRun(t, model.RunFinished)
	runner := newFakeRunner()

	code, out, errOut := runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "app",
		"--issue", "github:20",
		"--harness", "claude",
		"--delivery", "adversarial",
		"--split-review",
		"--no-daemon",
	)
	if code != 0 || !strings.Contains(out, "split_review_block: true") {
		t.Fatalf("expected --split-review to enable SplitReviewBlock (%d): out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "app",
		"--issue", "github:21",
		"--harness", "claude",
		"--split-review",
		"--no-split-review",
		"--no-daemon",
	)
	if code != 2 || !strings.Contains(out+errOut, "cannot combine --split-review and --no-split-review") {
		t.Fatalf("expected conflicting split-review flags to fail (%d): out=%s err=%s", code, out, errOut)
	}
}

func TestRunReviewCLILocalAndDaemonIPC(t *testing.T) {
	baseDir, runID := seedActionRun(t, model.RunWorking)
	var splitArgs []string
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) > 0 && args[0] == "split" {
			splitArgs = append([]string(nil), args...)
			return []byte(`{"block_id":"blk-cli-rev"}`), nil, nil
		}
		return nil, nil, nil
	}

	t.Setenv("DISPATCH_RUN_ID", runID)
	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "review", "--intent", "Validate split review", "--yes")
	if code != 0 || !strings.Contains(out, "block_id: blk-cli-rev") || !strings.Contains(out, "already_open: false") {
		t.Fatalf("expected run review to succeed (%d): out=%s err=%s", code, out, errOut)
	}
	joined := strings.Join(splitArgs, " ")
	for _, want := range []string{"split --split=right", "-b blk-15", "--keep-open", "--label review", "--focus=false", "no-mistakes axi run --intent Validate split review --yes"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in split args, got %q", want, joined)
		}
	}

	ipcBaseDir, err := os.MkdirTemp("/tmp", "disp-rev-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ipcBaseDir) })
	cfg := config.DefaultConfig(ipcBaseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	ln, err := net.Listen("unix", cfg.SocketPath())
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var gotMethod string
	var gotParams ipc.StartReviewParams
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				line, _ := bufio.NewReader(c).ReadBytes('\n')
				var req ipc.Request
				_ = json.Unmarshal(line, &req)
				var resp ipc.Response
				switch req.Method {
				case "status":
					data, _ := json.Marshal(model.DaemonStatus{Running: true})
					resp = ipc.Response{OK: true, Data: data}
				case "run.get":
					data, _ := json.Marshal(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: runID, Status: model.RunWorking, RexBlockID: "blk-15", WorktreePath: "/tmp/wt-15"})
					resp = ipc.Response{OK: true, Data: data}
				case "run.review":
					gotMethod = req.Method
					_ = json.Unmarshal(req.Params, &gotParams)
					data, _ := json.Marshal(ipc.StartReviewResult{
						Run:         model.Run{ID: runID, ReviewBlockID: "blk-ipc-rev"},
						BlockID:     "blk-ipc-rev",
						Command:     []string{"no-mistakes"},
						AlreadyOpen: true,
					})
					resp = ipc.Response{OK: true, Data: data}
				}
				raw, _ := json.Marshal(resp)
				_, _ = c.Write(append(raw, '\n'))
			}(conn)
		}
	}()

	code, out, errOut = runCLI(t, ipcBaseDir, runner, nil, "run", "review", runID, "--skip", "docs")
	if code != 0 || !strings.Contains(out, "block_id: blk-ipc-rev") || !strings.Contains(out, "already_open: true") {
		t.Fatalf("expected IPC run review to succeed (%d): out=%s err=%s", code, out, errOut)
	}
	if gotMethod != "run.review" || gotParams.ID != runID || gotParams.Skip != "docs" {
		t.Fatalf("unexpected IPC review call: method=%q params=%+v", gotMethod, gotParams)
	}
}

func TestRunReviewCLIStandaloneFallback(t *testing.T) {
	baseDir := t.TempDir()
	var splitArgs []string
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "rex" && len(args) > 0 && args[0] == "split" {
			splitArgs = append([]string(nil), args...)
			return []byte(`{"block_id":"blk-standalone-rev"}`), nil, nil
		}
		return nil, nil, nil
	}

	t.Setenv("DISPATCH_RUN_ID", "remote-run-99")
	t.Setenv("REX_BLOCK", "blk-remote-anchor")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "review")
	if code != 0 || !strings.Contains(out, "block_id: blk-standalone-rev") || !strings.Contains(out, "standalone: true") {
		t.Fatalf("expected standalone fallback to succeed (%d): out=%s err=%s", code, out, errOut)
	}
	joined := strings.Join(splitArgs, " ")
	for _, want := range []string{"split --split=right", "-b blk-remote-anchor", "--label review", "--keep-open", "--focus=false", "-- no-mistakes"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in standalone split args, got %q", want, joined)
		}
	}

	t.Setenv("DISPATCH_RUN_ID", "")
	t.Setenv("REX_BLOCK", "")
	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "review")
	if code != 2 || !strings.Contains(out+errOut, "missing run ID and anchor Rex block") {
		t.Fatalf("expected usage error without run ID or anchor (%d): out=%s err=%s", code, out, errOut)
	}
}
