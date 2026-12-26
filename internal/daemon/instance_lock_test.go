package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestDaemonSingleInstanceLockRejectsConcurrentStartAndWaitsForRelease(t *testing.T) {
	origWait := daemonLockWait
	daemonLockWait = 250 * time.Millisecond
	t.Cleanup(func() { daemonLockWait = origWait })

	base := shortTempDir(t)
	cfg := config.DefaultConfig(base)
	st, err := store.Open(cfg.StatePath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	runner := &fakeRunner{}
	d1 := New(cfg, st, runner)

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- d1.Start(ctx1)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(2 * time.Second)
	for !client.Ping(context.Background()) {
		if time.Now().After(deadline) {
			cancel1()
			t.Fatalf("first daemon did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !IsLockHeld(cfg) {
		cancel1()
		t.Fatalf("expected daemon lock held while running")
	}

	d2 := New(cfg, st, runner)
	start := time.Now()
	err = d2.Start(context.Background())
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "another daemon already owns") {
		cancel1()
		t.Fatalf("expected clear lock error for second daemon, got %v", err)
	}
	if elapsed < 200*time.Millisecond || elapsed > 2*time.Second {
		cancel1()
		t.Fatalf("expected bounded lock wait around 250ms, got %v", elapsed)
	}

	daemonLockWait = 2 * time.Second
	d3 := New(cfg, st, runner)
	errCh3 := make(chan error, 1)
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	go func() {
		errCh3 <- d3.Start(ctx3)
	}()

	time.Sleep(80 * time.Millisecond)
	d1.Stop()

	select {
	case err := <-errCh1:
		if err != nil {
			t.Fatalf("first daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("first daemon did not exit")
	}

	deadline = time.Now().Add(2 * time.Second)
	for !client.Ping(context.Background()) {
		if time.Now().After(deadline) {
			t.Fatalf("replacement daemon did not become ready after first released lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(cfg.SocketPath()); err != nil {
		t.Fatalf("expected replacement socket intact, stat err=%v", err)
	}
	if _, err := os.Stat(cfg.PIDPath()); err != nil {
		t.Fatalf("expected replacement pid file intact, stat err=%v", err)
	}

	d3.Stop()
	if err := WaitUntilStopped(context.Background(), cfg, 0, 3*time.Second); err != nil {
		t.Fatalf("WaitUntilStopped after replacement stop: %v", err)
	}
	select {
	case err := <-errCh3:
		if err != nil {
			t.Fatalf("replacement daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("replacement daemon did not exit")
	}
}

func TestRemoveOwnedFilePreservesReplacementSocketAndPID(t *testing.T) {
	dir := shortTempDir(t)
	sockPath := filepath.Join(dir, "daemon.sock")
	pidPath := filepath.Join(dir, "daemon.pid")

	ln1, sockInfo1, err := bindOwnedSocket(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	pidInfo1, err := writeOwnedPIDFile(dir, pidPath)
	if err != nil {
		_ = ln1.Close()
		t.Fatal(err)
	}
	_ = ln1.Close()

	ln2, sockInfo2, err := bindOwnedSocket(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = ln2.Close()
		removeOwnedFile(sockPath, sockInfo2)
	}()
	pidInfo2, err := writeOwnedPIDFile(dir, pidPath)
	if err != nil {
		t.Fatal(err)
	}
	defer removeOwnedFile(pidPath, pidInfo2)

	if os.SameFile(sockInfo1, sockInfo2) {
		t.Fatalf("expected replacement socket to have distinct file identity")
	}
	if os.SameFile(pidInfo1, pidInfo2) {
		t.Fatalf("expected replacement pid file to have distinct file identity")
	}

	removeOwnedFile(sockPath, sockInfo1)
	removeOwnedFile(pidPath, pidInfo1)

	if _, err := os.Lstat(sockPath); err != nil {
		t.Fatalf("stale removeOwnedFile deleted replacement socket: %v", err)
	}
	if _, err := os.Lstat(pidPath); err != nil {
		t.Fatalf("stale removeOwnedFile deleted replacement pid file: %v", err)
	}

	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("replacement socket not dialable after atomic install: %v", err)
	}
	_ = conn.Close()
}

func TestWaitUntilStoppedBlocksUntilLockReleasedOrTimesOut(t *testing.T) {
	cfg := config.DefaultConfig(shortTempDir(t))
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireInstanceLock(context.Background(), cfg.LockPath(), time.Second)
	if err != nil {
		t.Fatal(err)
	}

	if err := WaitUntilStopped(context.Background(), cfg, 0, 120*time.Millisecond); err == nil {
		lock.Release()
		t.Fatalf("expected WaitUntilStopped timeout while lock held")
	}

	go func() {
		time.Sleep(100 * time.Millisecond)
		lock.Release()
	}()
	start := time.Now()
	if err := WaitUntilStopped(context.Background(), cfg, 0, 2*time.Second); err != nil {
		t.Fatalf("expected WaitUntilStopped to succeed once lock released, got %v", err)
	}
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond || elapsed > 1500*time.Millisecond {
		t.Fatalf("unexpected WaitUntilStopped duration: %v", elapsed)
	}
}

func TestWaitUntilStoppedTreatsUnreapedZombieAsStopped(t *testing.T) {
	cfg := config.DefaultConfig(shortTempDir(t))
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isZombieProcess(cmd.Process.Pid) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !isZombieProcess(cmd.Process.Pid) {
		t.Fatalf("expected unreaped exited child pid %d to enter zombie state", cmd.Process.Pid)
	}
	if err := WaitUntilStopped(context.Background(), cfg, cmd.Process.Pid, 500*time.Millisecond); err != nil {
		t.Fatalf("expected WaitUntilStopped to treat zombie pid %d as stopped, got %v", cmd.Process.Pid, err)
	}
}

func TestStreamCommandLinesReturnsPromptlyOnCancelWithLingeringDescendant(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "bg.pid")
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var sawReady atomic.Bool
	readyCh := make(chan struct{})
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)
		streamCommandLines(ctx, "sh", []string{"-c", "sleep 20 & echo $! > " + pidFile + "; echo ready; sleep 20"}, func(line string) {
			if strings.TrimSpace(line) == "ready" && sawReady.CompareAndSwap(false, true) {
				close(readyCh)
			}
		})
	}()

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for ready line")
	}

	start := time.Now()
	cancel()
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("streamCommandLines hung after ctx cancel with lingering descendant holding stdout")
	}
	if elapsed := time.Since(start); elapsed >= 1500*time.Millisecond {
		t.Fatalf("expected prompt exit after cancel, took %v", elapsed)
	}
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
