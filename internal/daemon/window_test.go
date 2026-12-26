package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

type fakePane struct {
	id, label, app string
	exited         bool
}

type fakeWindow struct {
	id, label string
	panes     []*fakePane
}

type rexServer struct {
	mu        sync.Mutex
	windows   []*fakeWindow
	seq       int
	loseReply bool
	returned  int
}

func (r *rexServer) find(id string) *fakePane {
	for _, w := range r.windows {
		for _, p := range w.panes {
			if p.id == id {
				return p
			}
		}
	}
	return nil
}

func (r *rexServer) livePanes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, w := range r.windows {
		for _, p := range w.panes {
			if !p.exited {
				out = append(out, p.app)
			}
		}
	}
	return out
}

func (r *rexServer) addPane(app, label string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	p := &fakePane{id: fmt.Sprintf("blk-%d", r.seq), app: app, label: label}
	w := r.windows[len(r.windows)-1]
	w.panes = append([]*fakePane{p}, w.panes...)
	return p.id
}

func (r *rexServer) run(_, name string, args []string) ([]byte, []byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "treehouse" && args[0] == "return" {
		r.returned++
	}
	if name == "sh" {
		return []byte("head=abc\ndirty=0\nunpushed=0\n"), nil, nil
	}
	if name != "rex" {
		return nil, nil, nil
	}
	missing := func() ([]byte, []byte, error) {
		return nil, []byte("Error: block not found"), errors.New("exit 1")
	}
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "ls --json":
		return []byte(`{"sessions":[{"session_id":"sess-231","label":"dispatch-dispatch"}]}`), nil, nil
	case "window new":
		r.seq++
		id := fmt.Sprintf("blk-%d", r.seq)
		win := &fakeWindow{id: fmt.Sprintf("win-%d", r.seq), label: args[2], panes: []*fakePane{{id: id, app: "claude"}}}
		r.windows = append(r.windows, win)
		if r.loseReply {
			return nil, []byte("connection reset by peer"), errors.New("exit 1")
		}
		return []byte(fmt.Sprintf(`{"window_id":%q,"block_id":%q}`, win.id, id)), nil, nil
	case "window ls":
		list := make([]map[string]any, 0)
		for _, w := range r.windows {
			blocks := make([]map[string]any, 0)
			for _, p := range w.panes {
				blocks = append(blocks, map[string]any{"block_id": p.id, "label": p.label})
			}
			if len(blocks) > 0 {
				list = append(list, map[string]any{"window_id": w.id, "label": w.label, "focused_block_id": blocks[0]["block_id"], "layers": []any{map[string]any{"blocks": blocks}}})
			}
		}
		out, err := json.Marshal(map[string]any{"windows": list})
		return out, nil, err
	case "block inspect":
		if r.find(args[2]) == nil {
			return missing()
		}
		return []byte(`{"block":{}}`), nil, nil
	case "block close":
		for _, w := range r.windows {
			for i, p := range w.panes {
				if p.id == args[2] {
					w.panes = append(w.panes[:i:i], w.panes[i+1:]...)
					return nil, nil, nil
				}
			}
		}
		return missing()
	case "block call":
		p := r.find(args[3])
		if p == nil {
			return missing()
		}
		if args[4] == "process" {
			return []byte(fmt.Sprintf(`{"running":%t,"last_exit":1,"foreground":{"name":%q}}`, !p.exited, p.app)), nil, nil
		}
		return []byte(`{"records":[]}`), nil, nil
	}
	return nil, nil, nil
}

func TestResumeNeverAttachesToLeftoverPane(t *testing.T) {
	for _, tc := range []struct{ name, app, label string }{
		{"review pane", "no-mistakes", "review"},
		{"user shell", "zsh", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &rexServer{}
			_, st, _, d := setupTestEnv(t, server.run)
			run := newLifecycleRun(t, st, "run-pane", model.RunParked)
			run.RexBlockID, run.RexWindowID = "", ""
			_, _ = st.UpdateRun(run)
			first, err := d.ResumeRun(context.Background(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			extra := server.addPane(tc.app, tc.label)
			if tc.label == "review" {
				first.ReviewBlockID = extra
				_, _ = st.UpdateRun(first)
			}
			server.mu.Lock()
			server.find(first.RexBlockID).exited = true
			server.mu.Unlock()
			_ = d.PollStatuses(context.Background())
			if got, _ := st.GetRun(run.ID); got.Status != model.RunParked || got.ReviewBlockID != "" {
				t.Fatalf("expected a parked run without a review pane, got %+v", got)
			}
			if live := strings.Join(server.livePanes(), ","); tc.label == "review" && live != "" {
				t.Fatalf("expected the review pane closed, live=%s", live)
			}

			second, err := d.ResumeRun(context.Background(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if second.RexBlockID == extra || !strings.Contains(strings.Join(server.livePanes(), ","), "claude") {
				t.Fatalf("resume attached to %s instead of launching an agent", second.RexBlockID)
			}
		})
	}
}

func TestLostLaunchReplyReattachesToAgentPaneNotSplit(t *testing.T) {
	server := &rexServer{loseReply: true}
	_, st, _, d := setupTestEnv(t, server.run)
	run := newLifecycleRun(t, st, "run-split", model.RunParked)
	run.RexBlockID = ""
	_, _ = st.UpdateRun(run)
	if _, err := d.ResumeRun(context.Background(), run.ID); err == nil {
		t.Fatal("expected the lost reply reported")
	}
	shell := server.addPane("zsh", "")
	got, err := d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RexBlockID == shell || strings.Join(server.livePanes(), ",") != "zsh,claude" {
		t.Fatalf("expected the live agent pane reattached without a second agent, block=%s live=%v", got.RexBlockID, server.livePanes())
	}
}

func TestOrphanFromLostLaunchIsStoppedBeforeWorktreeReturns(t *testing.T) {
	for name, act := range map[string]struct {
		do       func(d *Daemon, id string) error
		returned int
	}{
		"close": {func(d *Daemon, id string) error {
			_, err := d.CloseRun(context.Background(), id, true)
			return err
		}, 1},
		"cleanup": {func(d *Daemon, id string) error {
			_, err := d.CleanupRun(context.Background(), id)
			return err
		}, 1},
		"cancel": {func(d *Daemon, id string) error {
			_, err := d.CancelRun(context.Background(), id)
			return err
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			server := &rexServer{loseReply: true}
			_, st, _, d := setupTestEnv(t, server.run)
			run := newLifecycleRun(t, st, "run-orphan", model.RunParked)
			if _, err := d.ResumeRun(context.Background(), run.ID); err == nil {
				t.Fatal("expected the lost reply reported")
			}
			if err := act.do(d, run.ID); err != nil {
				t.Fatal(err)
			}
			if live := server.livePanes(); len(live) != 0 || server.returned != act.returned {
				t.Fatalf("live=%v returned=%d, want no agents and %d returns", live, server.returned, act.returned)
			}
		})
	}
}

func TestExhaustedProvisionRetriesStopOrphan(t *testing.T) {
	server := &rexServer{loseReply: true}
	_, st, _, d := setupTestEnv(t, server.run)
	run := newLifecycleRun(t, st, "run-exhaust", model.RunProvisioning)
	run.RexBlockID, run.RexSessionID = "", ""
	run.ProvisionAttempts = maxProvisionRetries
	run, _ = st.UpdateRun(run)
	d.provisionAndStart(context.Background(), run)
	got, _ := st.GetRun(run.ID)
	if got.Status != model.RunFailed || len(server.livePanes()) != 0 || server.returned != 1 {
		t.Fatalf("expected the orphan stopped before rollback, live=%v returned=%d run=%+v", server.livePanes(), server.returned, got)
	}
}

func TestCleanupRefusesLiveRun(t *testing.T) {
	server := &rexServer{}
	_, st, _, d := setupTestEnv(t, server.run)
	run := newLifecycleRun(t, st, "run-live-clean", model.RunWorking)
	if _, err := d.CleanupRun(context.Background(), run.ID); err == nil || server.returned != 0 {
		t.Fatalf("expected cleanup of a live run refused, err=%v returned=%d", err, server.returned)
	}
}

func TestWakeGraceHoldsEscalationAndLastSeenIsLastProbe(t *testing.T) {
	for _, backoff := range []bool{false, true} {
		t.Run(fmt.Sprintf("backoff=%t", backoff), func(t *testing.T) {
			world := &remoteWorld{}
			_, st, _, d := setupTestEnv(t, world.run)
			now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
			d.recovery.nowFn = func() time.Time { return now }
			run := remoteRun(t, st, "run-wake-esc", model.RunWorking)
			poll := func(force bool) model.Run {
				if err := d.pollStatuses(context.Background(), force); err != nil {
					t.Fatal(err)
				}
				got, _ := st.GetRun(run.ID)
				return got
			}
			poll(true)
			now = now.Add(3 * time.Hour)
			lastProbe := now
			poll(true)
			world.set(func() { world.offline = true })
			now = now.Add(3 * time.Second)
			got := poll(true)
			if got.LastSeenAt == nil || !got.LastSeenAt.Equal(lastProbe) {
				t.Fatalf("expected last_seen_at %s, got %v", lastProbe, got.LastSeenAt)
			}

			now = now.Add(time.Hour)
			d.handleWakeJump(time.Hour)
			if backoff {
				d.recordHostUnreachable("pro16", now)
			}
			if got = poll(!backoff); got.DisconnectEscalated || !got.HoldsHostSlot() {
				t.Fatalf("escalated during wake grace: %+v", got)
			}
			now = now.Add(d.cfg.Recovery.WakeGraceDuration() + time.Second)
			if got = poll(true); !got.DisconnectEscalated {
				t.Fatal("expected escalation once wake grace ended")
			}
		})
	}
}
