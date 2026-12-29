package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func seedActionRun(t *testing.T, status model.RunStatus) (string, string) {
	t.Helper()
	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.UpsertProject(model.Project{
		Name:      "app",
		LocalPath: "/tmp/app",
		Owner:     "acme",
		Repo:      "app",
		GitHost:   "github.com",
	}); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-act-1",
		Project:      "app",
		Source:       "github",
		IssueID:      "15",
		Task:         model.TaskImplement,
		Harness:      "claude",
		AssignedHost: "local",
		Status:       status,
		StatusMsg:    "working",
		Branch:       "dispatch/15-abcd",
		WorktreePath: "/tmp/wt-15",
		RexSessionID: "sess-15",
		RexWindowID:  "win-15",
		RexBlockID:   "blk-15",
	})
	if err != nil {
		t.Fatal(err)
	}
	return baseDir, run.ID
}

func TestRunSuspendAndCloseCLI(t *testing.T) {
	baseDir, runID := seedActionRun(t, model.RunWorking)
	wtOut := "head=abc123\ndirty=2\nunpushed=0\n"
	prList := `[{"number":77,"url":"https://github.com/acme/app/pull/77","state":"OPEN","headRefOid":"abc123"}]`
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "sh":
			return []byte(wtOut), nil, nil
		case "gh":
			if len(args) > 0 && args[0] == "pr" {
				return []byte(prList), nil, nil
			}
			return []byte(`{"state":"OPEN"}`), nil, nil
		default:
			return nil, nil, nil
		}
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "suspend", runID)
	if code != 0 || !strings.Contains(out, "status: parked") || !strings.Contains(out, "suspended · worktree kept") {
		t.Fatalf("expected run suspend to park run (%d):\n%s", code, out)
	}

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "close", runID)
	if code == 0 || (!strings.Contains(out+errOut, "uncommitted changes") && !strings.Contains(out+errOut, "--force")) {
		t.Fatalf("expected dirty run close without --force to fail (%d): out=%s err=%s", code, out, errOut)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "close", runID, "--force")
	if code != 0 || !strings.Contains(out, "status: cancelled") || !strings.Contains(out, "closed by user") {
		t.Fatalf("expected forced close to succeed (%d):\n%s", code, out)
	}
}

func TestRunFinishCLIWaitThenMerge(t *testing.T) {
	baseDir, runID := seedActionRun(t, model.RunWorking)
	polls := 0
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "sh":
			return []byte("head=abc123\ndirty=0\nunpushed=0\ndelivered=1\n"), nil, nil
		case "gh":
			if len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
				polls++
				if polls == 1 {
					return []byte(`[{"number":88,"url":"https://github.com/acme/app/pull/88","state":"OPEN","headRefOid":"abc123"}]`), nil, nil
				}
				return []byte(`[{"number":88,"url":"https://github.com/acme/app/pull/88","state":"MERGED","headRefOid":"abc123"}]`), nil, nil
			}
			if len(args) >= 2 && args[0] == "pr" && args[1] == "view" {
				return []byte(`{"state":"OPEN","mergeStateStatus":"UNKNOWN","statusCheckRollup":[{"name":"ci","status":"IN_PROGRESS"}]}`), nil, nil
			}
			return []byte(`{"state":"OPEN"}`), nil, nil
		default:
			return nil, nil, nil
		}
	}

	t.Setenv("DISPATCH_RUN_ID", runID)
	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish", "--wait", "--interval", "5ms", "--timeout", "2s")
	if code != 0 || !strings.Contains(out, "closed: true") || !strings.Contains(out, "delivered: PR #88 merged") {
		t.Fatalf("expected finish --wait to close after merge (%d): out=%s err=%s", code, out, errOut)
	}
}

func TestRunFinishCLIStandaloneFallback(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	closedBlock := false
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "git":
			if len(args) >= 1 && args[0] == "status" {
				return []byte(""), nil, nil
			}
			if len(args) >= 1 && args[0] == "merge-base" {
				return nil, nil, nil
			}
		case "gh":
			if len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
				return []byte(`[{"number":91,"url":"https://github.com/acme/app/pull/91","state":"MERGED","headRefOid":"deadbeef"}]`), nil, nil
			}
		case "sh":
			if len(args) >= 4 && args[3] == "blk-remote-91" {
				closedBlock = true
			}
			return nil, nil, nil
		}
		return nil, nil, nil
	}

	t.Setenv("DISPATCH_RUN_ID", "remote-unknown-id")
	t.Setenv("DISPATCH_BRANCH", "dispatch/91-beef")
	t.Setenv("DISPATCH_REPO", "acme/app")
	t.Setenv("REX_BLOCK", "blk-remote-91")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish")
	if code != 0 || !strings.Contains(out, "closed: true") || !closedBlock {
		t.Fatalf("expected standalone finish to verify PR and close REX_BLOCK (%d): closedBlock=%v out=%s err=%s", code, closedBlock, out, errOut)
	}
}

func TestRunFinishCLIInProcessSelfCloseClosesCallerBlock(t *testing.T) {
	baseDir, runID := seedActionRun(t, model.RunIdle)
	closedBlock := false
	returnedWorktree := false
	returnedBeforeBlockClose := false
	closedOwnBlockDirectly := false
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "treehouse":
			if len(args) >= 2 && args[0] == "return" && args[1] == "/tmp/wt-15" {
				returnedWorktree = true
			}
			return nil, nil, nil
		case "rex":
			if len(args) >= 3 && args[0] == "block" && args[1] == "close" && args[2] == "blk-15" {
				closedOwnBlockDirectly = true
			}
			return nil, nil, nil
		case "sh":
			if len(args) >= 4 && strings.Contains(args[1], "rex block close") && args[3] == "blk-15" {
				closedBlock = true
				returnedBeforeBlockClose = returnedWorktree
				return nil, nil, nil
			}
			return []byte("head=abc123\ndirty=0\nunpushed=0\ndelivered=1\n"), nil, nil
		case "gh":
			if len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
				return []byte(`[{"number":89,"url":"https://github.com/acme/app/pull/89","state":"MERGED","headRefOid":"abc123"}]`), nil, nil
			}
			return []byte(`{"state":"CLOSED"}`), nil, nil
		default:
			return nil, nil, nil
		}
	}

	t.Setenv("DISPATCH_RUN_ID", runID)
	t.Setenv("REX_BLOCK", "blk-15")
	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish")
	if code != 0 || !strings.Contains(out, "closed: true") {
		t.Fatalf("expected in-process finish to close run (%d): out=%s err=%s", code, out, errOut)
	}
	if !closedBlock {
		t.Fatalf("expected in-process self-close to close $REX_BLOCK via detached rex block close")
	}
	if closedOwnBlockDirectly {
		t.Fatalf("expected in-process finish not to close its own block synchronously")
	}
	if !returnedWorktree || !returnedBeforeBlockClose {
		t.Fatalf("expected worktree returned before the caller block close was scheduled, returned=%v before=%v", returnedWorktree, returnedBeforeBlockClose)
	}

	cfg := config.DefaultConfig(baseDir)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	got, err := st.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.RunFinished || got.RexBlockID != "" || got.RexWindowID != "" || got.WorktreePath != "" {
		t.Fatalf("expected finished run with no live block or worktree recorded, got status=%s block=%q window=%q wt=%q", got.Status, got.RexBlockID, got.RexWindowID, got.WorktreePath)
	}
}

func TestRunCloseCLIProvisioningNeedsForce(t *testing.T) {
	baseDir, runID := seedActionRun(t, model.RunProvisioning)
	runner := newFakeRunner()
	runner.handlers = func(_, _ string, _ []string) ([]byte, []byte, error) { return nil, nil, nil }

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "close", runID)
	if code == 0 || !strings.Contains(out+errOut, "still provisioning") || !strings.Contains(out+errOut, "--force") {
		t.Fatalf("expected provisioning close without --force to ask for --force (%d): out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "close", runID, "--force")
	if code != 0 || !strings.Contains(out, "status: cancelled") || !strings.Contains(out, "cancelled while provisioning") {
		t.Fatalf("expected forced close to cancel provisioning run (%d): out=%s err=%s", code, out, errOut)
	}
	forceReturned := false
	for _, c := range runner.calls {
		if c.Name == "treehouse" && strings.Join(c.Args, " ") == "return --force /tmp/wt-15" {
			forceReturned = true
		}
	}
	if !forceReturned {
		t.Fatalf("expected forced close without a daemon to force-return the leased worktree, calls=%+v", runner.calls)
	}
	cfg := config.DefaultConfig(baseDir)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if got, _ := st.GetRun(runID); got.WorktreePath != "" {
		t.Fatalf("expected cancelled provisioning run to have no worktree recorded, got %q", got.WorktreePath)
	}
}

func TestRunFinishCLIStandaloneAcceptsPushedHeadAfterBranchUpdate(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "git":
			switch args[0] {
			case "merge-base":
				return nil, []byte("not ancestor"), errors.New("exit 1")
			case "rev-list":
				return []byte("0\n"), nil, nil
			}
		case "gh":
			if args[1] == "list" {
				return []byte(`[{"number":92,"url":"u","state":"OPEN","headRefOid":"feed"}]`), nil, nil
			}
			if args[1] == "view" {
				return []byte(`{"state":"MERGED","mergeStateStatus":"UNKNOWN","statusCheckRollup":[]}`), nil, nil
			}
		}
		return nil, nil, nil
	}
	t.Setenv("DISPATCH_RUN_ID", "remote-unknown-id")
	t.Setenv("DISPATCH_BRANCH", "dispatch/92-feed")
	t.Setenv("DISPATCH_REPO", "acme/app")
	t.Setenv("REX_BLOCK", "")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish")
	if code != 0 || !strings.Contains(out, "closed: true") || !strings.Contains(out, "PR #92 merged") {
		t.Fatalf("expected merged PR with pushed HEAD to finish even when list lags (%d): out=%s err=%s", code, out, errOut)
	}
}

func TestRunFinishCLIStandaloneWaitsForGreenPRToMerge(t *testing.T) {
	baseDir := t.TempDir()
	polls := 0
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "git":
			return nil, nil, nil
		case "gh":
			if args[1] == "list" {
				polls++
				if polls < 3 {
					return []byte(`[{"number":93,"url":"u","state":"OPEN","headRefOid":"abc"}]`), nil, nil
				}
				return []byte(`[{"number":93,"url":"u","state":"MERGED","headRefOid":"abc"}]`), nil, nil
			}
			return []byte(`{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"}]}`), nil, nil
		}
		return nil, nil, nil
	}
	t.Setenv("DISPATCH_RUN_ID", "remote-unknown-id")
	t.Setenv("DISPATCH_BRANCH", "dispatch/93-abc")
	t.Setenv("REX_BLOCK", "")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish")
	if code == 0 || !strings.Contains(out+errOut, "waiting for it to merge") {
		t.Fatalf("expected green unmerged PR without --wait to fail (%d): out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "finish", "--wait", "--interval", "5ms", "--timeout", "2s")
	if code != 0 || !strings.Contains(out, "PR #93 merged") {
		t.Fatalf("expected --wait to keep polling a green PR until it merges (%d): out=%s err=%s", code, out, errOut)
	}
}

func TestRunFinishCLIStandaloneRetriesFailedPRLookup(t *testing.T) {
	baseDir := t.TempDir()
	lookups := 0
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "gh" && args[1] == "list" {
			lookups++
			if lookups == 1 {
				return nil, []byte("HTTP 502: Bad Gateway"), errors.New("exit 1")
			}
			return []byte(`[{"number":94,"url":"u","state":"MERGED","headRefOid":"abc"}]`), nil, nil
		}
		return nil, nil, nil
	}
	t.Setenv("DISPATCH_RUN_ID", "remote-unknown-id")
	t.Setenv("DISPATCH_BRANCH", "dispatch/94-abc")
	t.Setenv("REX_BLOCK", "")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish", "--wait", "--interval", "5ms", "--timeout", "2s")
	if code != 0 || !strings.Contains(out, "PR #94 merged") || lookups != 2 {
		t.Fatalf("expected a failed PR lookup to be retried under --wait (%d, lookups=%d): out=%s err=%s", code, lookups, out, errOut)
	}
}

func TestRunFinishCLIRefusesUnknownOrMissingRunID(t *testing.T) {
	baseDir := t.TempDir()
	closedBlock := false
	runner := newFakeRunner()
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "sh" && len(args) >= 4 && args[3] == "blk-user" {
			closedBlock = true
		}
		if name == "gh" {
			return []byte(`[{"number":95,"url":"u","state":"MERGED","headRefOid":"abc"}]`), nil, nil
		}
		return nil, nil, nil
	}
	t.Setenv("REX_BLOCK", "blk-user")
	t.Setenv("DISPATCH_RUN_ID", "")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "finish", "--force", "-m", "completed manually")
	if code != 2 || !strings.Contains(out+errOut, "missing run ID") {
		t.Fatalf("expected missing run ID usage error (%d): out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "finish", "mistyped-id", "--force")
	if code == 0 || !strings.Contains(out+errOut, "not found") {
		t.Fatalf("expected unknown run ID to fail as not found (%d): out=%s err=%s", code, out, errOut)
	}
	t.Setenv("DISPATCH_RUN_ID", "agent-run-id")
	code, out, errOut = runCLI(t, baseDir, runner, nil, "run", "finish", "other-run-id")
	if code == 0 || !strings.Contains(out+errOut, "not found") {
		t.Fatalf("expected explicit ID different from DISPATCH_RUN_ID to fail as not found (%d): out=%s err=%s", code, out, errOut)
	}
	if closedBlock {
		t.Fatalf("expected no $REX_BLOCK close when the run could not be resolved")
	}
}

func startFakeDaemon(t *testing.T, finish func(call int, conn net.Conn)) (string, *int) {
	t.Helper()
	baseDir, err := os.MkdirTemp("/tmp", "disp-c-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", cfg.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	calls := 0
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &req)
				switch req.Method {
				case "status":
					_, _ = conn.Write([]byte(`{"ok":true,"data":{"running":true}}` + "\n"))
				case "run.get":
					_, _ = conn.Write([]byte(`{"ok":true,"data":{"id":"run-ipc","status":"working"}}` + "\n"))
				case "run.finish":
					mu.Lock()
					calls++
					n := calls
					mu.Unlock()
					finish(n, conn)
				default:
					_, _ = conn.Write([]byte(`{"ok":false,"error":"unknown method"}` + "\n"))
				}
			}(conn)
		}
	}()
	return baseDir, &calls
}

func TestRunFinishCLIRetriesDaemonTransportErrorsUnderWait(t *testing.T) {
	baseDir, calls := startFakeDaemon(t, func(call int, conn net.Conn) {
		if call == 1 {
			return
		}
		_, _ = conn.Write([]byte(`{"ok":true,"data":{"closed":true,"reason":"delivered: PR #5 merged","run":{"id":"run-ipc","status":"finished"}}}` + "\n"))
	})
	t.Setenv("REX_BLOCK", "")
	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "finish", "run-ipc", "--wait", "--interval", "5ms", "--timeout", "2s")
	if code != 0 || !strings.Contains(out, "delivered: PR #5 merged") || *calls != 2 {
		t.Fatalf("expected a dropped daemon connection to be retried under --wait (%d, calls=%d): out=%s err=%s", code, *calls, out, errOut)
	}
}

func TestRunFinishCLIReturnsDaemonApplicationErrorsImmediately(t *testing.T) {
	baseDir, calls := startFakeDaemon(t, func(_ int, conn net.Conn) {
		_, _ = conn.Write([]byte(`{"ok":false,"error":"run run-ipc is already cancelled"}` + "\n"))
	})
	t.Setenv("REX_BLOCK", "")
	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "finish", "run-ipc", "--wait", "--interval", "5ms", "--timeout", "2s")
	if code == 0 || !strings.Contains(out+errOut, "already cancelled") || *calls != 1 {
		t.Fatalf("expected daemon-reported errors to end --wait at once (%d, calls=%d): out=%s err=%s", code, *calls, out, errOut)
	}
}
