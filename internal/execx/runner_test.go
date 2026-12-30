package execx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEnvironWithout(t *testing.T) {
	env := []string{"PATH=/bin", "REX_BLOCK=block:1", "REX_BLOCKS=keep", "HOME=/h"}
	got := environWithout(env, []string{"REX_BLOCK"})
	want := []string{"PATH=/bin", "REX_BLOCKS=keep", "HOME=/h"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
}

func cleanupPIDFile(t *testing.T, pidFile string) {
	t.Helper()
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || pid <= 0 {
			return
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
}

func TestOSRunnerWaitDelayTreatsZeroExitWithLingeringChildAsSuccess(t *testing.T) {
	r := NewOSRunner()
	if r.WaitDelay != defaultWaitDelay {
		t.Fatalf("expected default WaitDelay %v, got %v", defaultWaitDelay, r.WaitDelay)
	}
	r.WaitDelay = 150 * time.Millisecond

	pidFile := filepath.Join(t.TempDir(), "bg.pid")
	cleanupPIDFile(t, pidFile)

	start := time.Now()
	stdout, _, err := r.Run(context.Background(), "", "sh", "-c", "sleep 20 & echo $! > "+pidFile+"; echo ready; exit 0")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected zero-exit command with lingering child to succeed, got err=%v", err)
	}
	if strings.TrimSpace(string(stdout)) != "ready" {
		t.Fatalf("expected stdout %q, got %q", "ready", string(stdout))
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("expected command to return after WaitDelay, took %v", elapsed)
	}
}

func TestOSRunnerWaitDelayBoundsTimedOutCommandWithLingeringChild(t *testing.T) {
	r := &OSRunner{WaitDelay: 150 * time.Millisecond}
	pidFile := filepath.Join(t.TempDir(), "bg.pid")
	cleanupPIDFile(t, pidFile)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, err := r.Run(ctx, "", "sh", "-c", "sleep 20 & echo $! > "+pidFile+"; sleep 20")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("expected timed out command to return promptly after WaitDelay, took %v", elapsed)
	}
}

func TestOwnProcessGroupIsInterruptedOnlyByItsContext(t *testing.T) {
	dir := t.TempDir()
	ready, said := filepath.Join(dir, "ready"), filepath.Join(dir, "said")
	script := "trap 'echo interrupted >" + said + "; exit 0' INT; ps -o pgid= -p $$ >" + ready + "; while :; do sleep 0.05; done"
	ctx, cancel := context.WithCancel(OwnProcessGroup(context.Background()))
	defer cancel()
	go func() {
		for range 500 {
			if raw, err := os.ReadFile(ready); err == nil && strings.TrimSpace(string(raw)) != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	_, _, err := NewOSRunner().Run(ctx, "", "sh", "-c", script)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	raw, err := os.ReadFile(ready)
	if err != nil {
		t.Fatal(err)
	}
	if group, err := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || group == syscall.Getpgrp() {
		t.Fatalf("the child shares the terminal's process group: %q %v", raw, err)
	}
	if raw, err := os.ReadFile(said); err != nil || string(raw) != "interrupted\n" {
		t.Fatalf("the child must get SIGINT and time to clean up: %q %v", raw, err)
	}
}
