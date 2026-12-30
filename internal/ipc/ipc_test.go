package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "disp-ipc-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})
	return dir
}

func TestClientRPCRoundTripAndErrors(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "daemon.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var mu sync.Mutex
	var methods []string
	var lastReprio ReprioritizeParams
	var lastList ListRunsParams

	sampleRun := model.Run{
		ID:       "20261211-170000-github42-abcd",
		Project:  "dispatch",
		Source:   "github",
		IssueID:  "42",
		Task:     model.TaskImplement,
		Harness:  "claude",
		Priority: model.PriorityHigh,
		Status:   model.RunQueued,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil && len(line) == 0 {
					return
				}
				var req Request
				if err := json.Unmarshal([]byte(strings.TrimSpace(string(line))), &req); err != nil {
					return
				}
				mu.Lock()
				methods = append(methods, req.Method)
				mu.Unlock()

				var resp Response
				switch req.Method {
				case "status":
					data, _ := json.Marshal(model.DaemonStatus{Running: true, PID: 1234, SocketPath: sock, ActiveRuns: 1, QueuedRuns: 2})
					resp = Response{OK: true, Data: data}
				case "snapshot":
					data, _ := json.Marshal(StateSnapshot{
						Daemon: model.DaemonStatus{Running: true, PID: 1234},
						Hosts:  []model.HostMetrics{{Alias: "local", Verdict: "free"}},
						Runs:   []model.Run{sampleRun},
					})
					resp = Response{OK: true, Data: data}
				case "run.start":
					data, _ := json.Marshal(sampleRun)
					resp = Response{OK: true, Data: data}
				case "run.list":
					var p ListRunsParams
					_ = json.Unmarshal(req.Params, &p)
					mu.Lock()
					lastList = p
					mu.Unlock()
					data, _ := json.Marshal([]model.Run{sampleRun})
					resp = Response{OK: true, Data: data}
				case "run.get":
					var p RunIDParams
					_ = json.Unmarshal(req.Params, &p)
					if p.ID == "missing" {
						resp = Response{OK: false, Error: "not found"}
					} else {
						data, _ := json.Marshal(sampleRun)
						resp = Response{OK: true, Data: data}
					}
				case "run.focus":
					var p FocusRunParams
					_ = json.Unmarshal(req.Params, &p)
					win := "window:1"
					if p.ViewerBlock != "" {
						win = "window:viewer"
					}
					data, _ := json.Marshal(FocusRunResult{SessionID: "session:1", WindowID: win})
					resp = Response{OK: true, Data: data}
				case "run.cancel":
					cancelled := sampleRun
					cancelled.Status = model.RunCancelled
					data, _ := json.Marshal(cancelled)
					resp = Response{OK: true, Data: data}
				case "run.cleanup":
					cleaned := sampleRun
					cleaned.WorktreePath = ""
					data, _ := json.Marshal(cleaned)
					resp = Response{OK: true, Data: data}
				case "run.resume":
					resumed := sampleRun
					resumed.Status = model.RunWorking
					resumed.StatusMsg = "resumed in preserved worktree"
					data, _ := json.Marshal(resumed)
					resp = Response{OK: true, Data: data}
				case "queue.reprioritize":
					var p ReprioritizeParams
					_ = json.Unmarshal(req.Params, &p)
					mu.Lock()
					lastReprio = p
					mu.Unlock()
					updated := sampleRun
					updated.Priority = p.Priority
					data, _ := json.Marshal(updated)
					resp = Response{OK: true, Data: data}
				case "tick", "stop":
					resp = Response{OK: true}
				default:
					resp = Response{OK: false, Error: "unknown method"}
				}
				raw, _ := json.Marshal(resp)
				_, _ = c.Write(append(raw, '\n'))
			}(conn)
		}
	}()

	ctx := context.Background()
	client := NewClient(sock)

	if !client.Ping(ctx) {
		t.Fatalf("expected Ping true")
	}

	st, err := client.Status(ctx)
	if err != nil || !st.Running || st.PID != 1234 || st.ActiveRuns != 1 || st.QueuedRuns != 2 {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}

	snap, err := client.Snapshot(ctx)
	if err != nil || len(snap.Hosts) != 1 || len(snap.Runs) != 1 {
		t.Fatalf("unexpected snapshot: %+v err=%v", snap, err)
	}

	started, err := client.StartRun(ctx, model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "42", Harness: "claude"})
	if err != nil || started.ID != sampleRun.ID {
		t.Fatalf("unexpected start run: %+v err=%v", started, err)
	}

	list, err := client.ListRuns(ctx, "dispatch", model.RunQueued)
	if err != nil || len(list) != 1 {
		t.Fatalf("unexpected list runs: %+v err=%v", list, err)
	}
	mu.Lock()
	gotList := lastList
	mu.Unlock()
	if gotList.Project != "dispatch" || gotList.Status != model.RunQueued {
		t.Fatalf("unexpected list params: %+v", gotList)
	}

	got, err := client.GetRun(ctx, sampleRun.ID)
	if err != nil || got.ID != sampleRun.ID {
		t.Fatalf("unexpected get run: %+v err=%v", got, err)
	}

	if _, err := client.GetRun(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error, got %v", err)
	}

	if res, err := client.FocusRun(ctx, sampleRun.ID, ""); err != nil || res.SessionID != "session:1" || res.WindowID != "window:1" {
		t.Fatalf("focus failed: %+v %v", res, err)
	}
	if res, err := client.FocusRun(ctx, sampleRun.ID, "block:viewer"); err != nil || res.SessionID != "session:1" || res.WindowID != "window:viewer" {
		t.Fatalf("expected the viewer block sent and the result decoded, got %+v %v", res, err)
	}

	cancelled, err := client.CancelRun(ctx, sampleRun.ID)
	if err != nil || cancelled.Status != model.RunCancelled {
		t.Fatalf("unexpected cancel: %+v err=%v", cancelled, err)
	}

	cleaned, err := client.CleanupRun(ctx, sampleRun.ID)
	if err != nil || cleaned.WorktreePath != "" {
		t.Fatalf("unexpected cleanup: %+v err=%v", cleaned, err)
	}

	resumed, err := client.ResumeRun(ctx, sampleRun.ID)
	if err != nil || resumed.Status != model.RunWorking || resumed.StatusMsg != "resumed in preserved worktree" {
		t.Fatalf("unexpected resume: %+v err=%v", resumed, err)
	}

	reprio, err := client.ReprioritizeRun(ctx, sampleRun.ID, model.PriorityCritical)
	if err != nil || reprio.Priority != model.PriorityCritical {
		t.Fatalf("unexpected reprioritize: %+v err=%v", reprio, err)
	}
	mu.Lock()
	gotReprio := lastReprio
	mu.Unlock()
	if gotReprio.ID != sampleRun.ID || gotReprio.Priority != model.PriorityCritical {
		t.Fatalf("unexpected reprio params: %+v", gotReprio)
	}

	if err := client.Tick(ctx); err != nil {
		t.Fatalf("tick failed: %v", err)
	}
	if err := client.Stop(ctx); err != nil {
		t.Fatalf("stop failed: %v", err)
	}

	_ = ln.Close()
	wg.Wait()

	if client.Ping(ctx) {
		t.Fatalf("expected Ping false after listener closed")
	}
}

func TestClientSubscribeStreamsEvents(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "daemon.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = bufio.NewReader(conn).ReadBytes('\n')

		ev1 := Event{
			Type:     "snapshot",
			Snapshot: &StateSnapshot{Daemon: model.DaemonStatus{Running: true}},
		}
		ev2 := Event{
			Type: "run.updated",
			Run:  &model.Run{ID: "run-1", Status: model.RunBlocked},
		}
		b1, _ := json.Marshal(ev1)
		b2, _ := json.Marshal(ev2)
		_, _ = conn.Write(append(b1, '\n'))
		_, _ = conn.Write(append(b2, '\n'))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client := NewClient(sock)
	ch, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}

	var received []Event
	for ev := range ch {
		received = append(received, ev)
	}

	if len(received) != 2 {
		t.Fatalf("expected 2 events, got %d: %+v", len(received), received)
	}
	if received[0].Type != "snapshot" || received[0].Snapshot == nil || !received[0].Snapshot.Daemon.Running {
		t.Fatalf("unexpected first event: %+v", received[0])
	}
	if received[1].Type != "run.updated" || received[1].Run == nil || received[1].Run.Status != model.RunBlocked {
		t.Fatalf("unexpected second event: %+v", received[1])
	}
}
