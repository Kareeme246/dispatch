package tui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func launchScript(t *testing.T, grace time.Duration, script string, args ...string) *execJob {
	t.Helper()
	launcher := execLauncher{executable: func() (string, error) { return "/bin/sh", nil }, grace: grace}
	job, err := launcher.Launch(append([]string{"-c", script, "sh"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	running, ok := job.(*execJob)
	if !ok {
		t.Fatalf("job %T", job)
	}
	t.Cleanup(func() { _ = running.cmd.Process.Kill() })
	return running
}

func TestServerProcessStreamsStepsBeforeItEnds(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	job := launchScript(t, time.Minute, `echo "Copying dispatch to worker1..." >&2
while [ ! -f "$1" ]; do sleep 0.02; done
echo '[{"alias":"worker1","updated":true}]'
exit 1`, gate)
	if event := job.Next(); event.done || event.step != "Copying dispatch to worker1..." {
		t.Fatalf("event %+v", event)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	event := job.Next()
	if !event.done || event.killed || event.err == nil {
		t.Fatalf("event %+v", event)
	}
	if got := strings.TrimSpace(string(event.stdout)); got != `[{"alias":"worker1","updated":true}]` {
		t.Fatalf("stdout %q", got)
	}
}

func TestServerProcessRunsApartFromTheTerminal(t *testing.T) {
	job := launchScript(t, time.Minute, "while :; do sleep 0.02; done")
	group, err := syscall.Getpgid(job.cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if group == syscall.Getpgrp() {
		t.Fatal("a signal to the terminal would reach the server action")
	}
}

func TestServerProcessInterruptLetsTheCommandFinish(t *testing.T) {
	job := launchScript(t, time.Minute, `trap 'sleep 0.1; echo finished; exit 1' INT
echo ready >&2
while :; do sleep 0.02; done`)
	if event := job.Next(); event.step != "ready" {
		t.Fatalf("event %+v", event)
	}
	job.Interrupt()
	job.Interrupt()
	event := job.Next()
	if !event.done || event.killed || strings.TrimSpace(string(event.stdout)) != "finished" {
		t.Fatalf("event %+v %q", event, event.stdout)
	}
	job.mu.Lock()
	timer, done, killed := job.timer, job.done, job.killed
	job.mu.Unlock()
	if timer != nil || !done || killed {
		t.Fatalf("expected stopped timer after normal exit: timer=%v done=%v killed=%v", timer, done, killed)
	}
	job.Interrupt()
	job.mu.Lock()
	afterTimer := job.timer
	job.mu.Unlock()
	if afterTimer != nil {
		t.Fatal("expected Interrupt after exit not to schedule a grace timer")
	}
}

func TestServerProcessIsKilledOnlyAfterTheGracePeriod(t *testing.T) {
	job := launchScript(t, 300*time.Millisecond, `trap '' INT
echo ready >&2
while :; do sleep 0.02; done`)
	if event := job.Next(); event.step != "ready" {
		t.Fatalf("event %+v", event)
	}
	started := time.Now()
	job.Interrupt()
	event := job.Next()
	if !event.done || !event.killed {
		t.Fatalf("event %+v", event)
	}
	if waited := time.Since(started); waited < 300*time.Millisecond {
		t.Fatalf("killed after %s", waited)
	}
}
