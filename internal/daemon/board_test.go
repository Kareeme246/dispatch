package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/sandboxboard"
)

func writeLavishState(t *testing.T, stateDir string, sessions map[string]lavishSession) {
	t.Helper()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(lavishStateFile{Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(stateDir, "state.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(stateDir, "state.json")); err != nil {
		t.Fatal(err)
	}
}

func TestLavishSessionKey(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"http://127.0.0.1:4387/session/61151d868c6a25f0", "61151d868c6a25f0"},
		{"http://host.ts.net:4387/session/abc-123/?noGate=1#top", "abc-123"},
		{"http://127.0.0.1:4387/session/abc/extra", ""},
		{"http://127.0.0.1:4387/other/abc", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := lavishSessionKey(tc.url); got != tc.want {
			t.Errorf("lavishSessionKey(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestClassifyLavishSession(t *testing.T) {
	tests := []struct {
		name    string
		session lavishSession
		want    lavishReviewState
	}{
		{
			name:    "open empty",
			session: lavishSession{Status: "open"},
			want:    lavishStateWaiting,
		},
		{
			name:    "feedback queued",
			session: lavishSession{Status: "feedback", PendingPrompts: 1},
			want:    lavishStateWorking,
		},
		{
			name:    "pending prompts while open",
			session: lavishSession{Status: "open", PendingPrompts: 2},
			want:    lavishStateWorking,
		},
		{
			name:    "prompts array non-empty",
			session: lavishSession{Status: "open", Prompts: []json.RawMessage{json.RawMessage(`{}`)}},
			want:    lavishStateWorking,
		},
		{
			name:    "artifact failures non-empty",
			session: lavishSession{Status: "open", ArtifactFailures: []json.RawMessage{json.RawMessage(`{}`)}},
			want:    lavishStateWorking,
		},
		{
			name: "delivered feedback without reply",
			session: lavishSession{
				Status: "open",
				Chat: []lavishChatEntry{
					{Role: "user", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1},
				},
			},
			want: lavishStateWorking,
		},
		{
			name: "delivered feedback answered with reply",
			session: lavishSession{
				Status: "open",
				Chat: []lavishChatEntry{
					{Role: "user", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1, DoneAt: "2026-12-30T05:56:00Z"},
					{Role: "agent"},
				},
			},
			want: lavishStateWaiting,
		},
		{
			name: "legacy pre-receipt user entry",
			session: lavishSession{
				Status: "open",
				Chat: []lavishChatEntry{
					{Role: "user", Receipt: "none", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1},
				},
			},
			want: lavishStateWaiting,
		},
		{
			name: "reopened after ended closes prior delivery seq",
			session: lavishSession{
				Status:            "open",
				ClosedDeliverySeq: 1,
				Chat: []lavishChatEntry{
					{Role: "user", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1},
				},
			},
			want: lavishStateWaiting,
		},
		{
			name:    "ended by user (send and end)",
			session: lavishSession{Status: "ended", EndedBy: "user", PendingPrompts: 1},
			want:    lavishStateEnded,
		},
		{
			name:    "ended by agent",
			session: lavishSession{Status: "ended", EndedBy: "agent"},
			want:    lavishStateEnded,
		},
		{
			name:    "unknown status",
			session: lavishSession{},
			want:    lavishStateUnknown,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyLavishSession(tc.session); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLavishBoardTransitionsOutOfNeedsYou(t *testing.T) {
	const (
		sessionKey = "61151d868c6a25f0"
		boardURL   = "http://127.0.0.1:4387/session/" + sessionKey
	)
	home := t.TempDir()
	stateDir := filepath.Join(home, ".lavish-axi")
	t.Setenv("LAVISH_AXI_STATE_DIR", "")

	agent := &fakeAgent{status: workingStatus}
	d, st, run := newActionRun(t, agent, func(r *model.Run) {
		r.Task, r.DesignHook = model.TaskDesignImplement, "lavish-axi"
	})
	d.userHome = func() (string, error) { return home, nil }
	if err := os.WriteFile(filepath.Join(run.ArtifactDir, "board-url.txt"), []byte(boardURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh open board -> NEEDS YOU.
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {Status: "open"},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || !act.Pending || !run.NeedsUser() {
		t.Fatalf("expected pending open-board in NEEDS YOU, got status=%s actions=%+v", run.Status, run.Actions)
	}

	// 2. Case 1a: feedback sent (not ended), still queued before poll consumes -> WORKING.
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {Status: "feedback", PendingPrompts: 1},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || act.Pending || run.NeedsUser() {
		t.Fatalf("expected working after sending feedback, got status=%s actions=%+v", run.Status, run.Actions)
	}

	// 3. Case 1b: poll consumed feedback, agent still working (no done_at yet) -> WORKING.
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {
			Status: "open",
			Chat: []lavishChatEntry{
				{Role: "user", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1},
			},
		},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || act.Pending || run.NeedsUser() {
		t.Fatalf("expected working while feedback is open, got status=%s actions=%+v", run.Status, run.Actions)
	}

	// 4. Case 1c: agent replies (done_at stamped) -> back to NEEDS YOU.
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {
			Status: "open",
			Chat: []lavishChatEntry{
				{Role: "user", DeliveredAt: "2026-12-30T05:55:00Z", DeliveredSeq: 1, DoneAt: "2026-12-30T05:56:00Z"},
				{Role: "agent"},
			},
		},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || !act.Pending || !run.NeedsUser() {
		t.Fatalf("expected NEEDS YOU again after agent reply, got status=%s actions=%+v", run.Status, run.Actions)
	}

	// 5. Case 2: Send & End -> WORKING (and stays available as non-pending open-board).
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {
			Status:  "ended",
			EndedBy: "user",
			Chat: []lavishChatEntry{
				{Role: "user", DeliveredAt: "2026-12-30T05:58:00Z", DeliveredSeq: 2},
			},
		},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || act.Pending || run.NeedsUser() {
		t.Fatalf("expected working after Send & End, got status=%s actions=%+v", run.Status, run.Actions)
	}
	if run.Status != model.RunWorking {
		t.Fatalf("expected status working after Send & End, got %s", run.Status)
	}

	// 6. Agent explicitly reopens board -> back to NEEDS YOU.
	writeLavishState(t, stateDir, map[string]lavishSession{
		sessionKey: {
			Status:            "open",
			ClosedDeliverySeq: 2,
			Chat: []lavishChatEntry{
				{Role: "user", DeliveredAt: "2026-12-30T05:58:00Z", DeliveredSeq: 2},
			},
		},
	})
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || !act.Pending || !run.NeedsUser() {
		t.Fatalf("expected NEEDS YOU after reopen, got status=%s actions=%+v", run.Status, run.Actions)
	}
}

func TestLavishEndedClearsDaemonBlockWithoutOverridingPermission(t *testing.T) {
	const (
		sessionKey = "ended123"
		boardURL   = "http://127.0.0.1:4387/session/" + sessionKey
	)
	for _, tc := range []struct {
		name    string
		session lavishSession
	}{
		{name: "working", session: lavishSession{Status: "feedback", PendingPrompts: 1}},
		{name: "ended", session: lavishSession{Status: "ended", EndedBy: "user"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			stateDir := filepath.Join(home, ".lavish-axi")
			t.Setenv("LAVISH_AXI_STATE_DIR", "")

			agent := &fakeAgent{status: `{"records":[]}`}
			d, st, run := newActionRun(t, agent, func(r *model.Run) {
				r.Task, r.DesignHook = model.TaskDesign, "lavish-axi"
				r.Status = model.RunBlocked
				r.StatusMsg = awaitingLavishReviewPrefix + boardURL
			})
			d.userHome = func() (string, error) { return home, nil }
			if err := os.WriteFile(filepath.Join(run.ArtifactDir, "board-url.txt"), []byte(boardURL+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			writeLavishState(t, stateDir, map[string]lavishSession{
				sessionKey: tc.session,
			})
			run = pollRun(t, d, st, run.ID)
			if run.Status != model.RunWorking || run.StatusMsg != string(model.RunWorking) || run.NeedsUser() {
				t.Fatalf("expected daemon Lavish block to clear to working, got status=%s msg=%q actions=%+v", run.Status, run.StatusMsg, run.Actions)
			}

			agent.mu.Lock()
			agent.status = permissionStatus
			agent.screen = promptScreen(t, "claude-bash")
			agent.mu.Unlock()
			run = pollRun(t, d, st, run.ID)
			if run.Status != model.RunBlocked || run.StatusMsg != "approve Bash" || !run.NeedsUser() {
				t.Fatalf("expected permission block to remain blocked, got status=%s msg=%q", run.Status, run.StatusMsg)
			}
		})
	}
}

func TestApplyLiveStateLockedClearsDaemonLavishBlock(t *testing.T) {
	const boardURL = "http://127.0.0.1:4387/session/direct123"
	lavishMsg := awaitingLavishReviewPrefix + boardURL

	tests := []struct {
		name       string
		initialMsg string
		state      rex.BlockState
		boardState lavishReviewState
		wantStatus model.RunStatus
		wantMsg    string
		wantNeeds  bool
	}{
		{
			name:       "unreported empty status with working board clears block",
			initialMsg: lavishMsg,
			state:      rex.BlockState{Reported: false},
			boardState: lavishStateWorking,
			wantStatus: model.RunWorking,
			wantMsg:    string(model.RunWorking),
			wantNeeds:  false,
		},
		{
			name:       "unreported empty status with ended board clears block",
			initialMsg: lavishMsg,
			state:      rex.BlockState{Reported: false},
			boardState: lavishStateEnded,
			wantStatus: model.RunWorking,
			wantMsg:    string(model.RunWorking),
			wantNeeds:  false,
		},
		{
			name:       "unreported non-empty status with ended board clears block",
			initialMsg: lavishMsg,
			state:      rex.BlockState{Status: model.RunBlocked, Reported: false},
			boardState: lavishStateEnded,
			wantStatus: model.RunWorking,
			wantMsg:    string(model.RunWorking),
			wantNeeds:  false,
		},
		{
			name:       "unreported empty status with waiting board stays blocked",
			initialMsg: lavishMsg,
			state:      rex.BlockState{Reported: false},
			boardState: lavishStateWaiting,
			wantStatus: model.RunBlocked,
			wantMsg:    lavishMsg,
			wantNeeds:  true,
		},
		{
			name:       "reported permission block with ended board stays blocked",
			initialMsg: lavishMsg,
			state: rex.BlockState{
				Status:    model.RunBlocked,
				Message:   "waiting for permission",
				Reported:  true,
				BlockedOn: model.BlockedOnPermission,
			},
			boardState: lavishStateEnded,
			wantStatus: model.RunBlocked,
			wantMsg:    "waiting for permission",
			wantNeeds:  true,
		},
		{
			name:       "unreported empty status does not clear non-lavish block",
			initialMsg: "waiting for permission",
			state:      rex.BlockState{Reported: false},
			boardState: lavishStateEnded,
			wantStatus: model.RunBlocked,
			wantMsg:    "waiting for permission",
			wantNeeds:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, st, run := newActionRun(t, &fakeAgent{}, func(r *model.Run) {
				r.Task, r.DesignHook = model.TaskDesign, "lavish-axi"
				r.Status = model.RunBlocked
				r.StatusMsg = tc.initialMsg
			})
			out := runProbeOutcome{
				runID:      run.ID,
				blockID:    run.RexBlockID,
				state:      tc.state,
				boardURL:   boardURL,
				boardState: tc.boardState,
			}
			d.pollMu.Lock()
			got := d.applyLiveStateLocked(run, out, d.now())
			d.pollMu.Unlock()
			saved, err := st.GetRun(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.wantStatus || got.StatusMsg != tc.wantMsg || got.NeedsUser() != tc.wantNeeds {
				t.Fatalf("returned run = (status=%s msg=%q needs=%v), want (status=%s msg=%q needs=%v)",
					got.Status, got.StatusMsg, got.NeedsUser(), tc.wantStatus, tc.wantMsg, tc.wantNeeds)
			}
			if saved.Status != tc.wantStatus || saved.StatusMsg != tc.wantMsg || saved.NeedsUser() != tc.wantNeeds {
				t.Fatalf("saved run = (status=%s msg=%q needs=%v), want (status=%s msg=%q needs=%v)",
					saved.Status, saved.StatusMsg, saved.NeedsUser(), tc.wantStatus, tc.wantMsg, tc.wantNeeds)
			}
		})
	}
}

func TestLavishBoardStateUsesSandboxStateDir(t *testing.T) {
	const (
		sessionKey = "sbox999"
		boardURL   = "http://127.0.0.1:4555/session/" + sessionKey
	)
	hostHome := t.TempDir()
	sandboxStateDir := filepath.Join(t.TempDir(), "sandbox-lavish")
	t.Setenv("LAVISH_AXI_STATE_DIR", "")

	// Host state says waiting, sandbox state says ended -> sandbox run must use sandbox state.
	writeLavishState(t, filepath.Join(hostHome, ".lavish-axi"), map[string]lavishSession{
		sessionKey: {Status: "open"},
	})
	writeLavishState(t, sandboxStateDir, map[string]lavishSession{
		sessionKey: {Status: "ended", EndedBy: "user"},
	})

	d := New(nil, nil, nil)
	d.userHome = func() (string, error) { return hostHome, nil }
	d.boards.manager = sandboxboard.NewManager(sandboxboard.Options{
		StateDir: sandboxStateDir,
		DetectTailscale: func(context.Context) (sandboxboard.TailscaleNet, bool) {
			return sandboxboard.TailscaleNet{}, false
		},
	})
	sandboxed := model.Run{Sandbox: model.RunSandbox{Provider: "docker", BoardURL: boardURL}}
	if got := d.lavishBoardState(sandboxed, boardURL); got != lavishStateEnded {
		t.Fatalf("sandboxed lavishBoardState = %v, want %v", got, lavishStateEnded)
	}
	nonSandboxed := model.Run{Sandbox: model.RunSandbox{Provider: "none"}}
	if got := d.lavishBoardState(nonSandboxed, boardURL); got != lavishStateWaiting {
		t.Fatalf("non-sandboxed lavishBoardState = %v, want %v", got, lavishStateWaiting)
	}
}
