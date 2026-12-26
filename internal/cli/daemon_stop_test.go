package cli

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestDaemonStopWaitsForLockReleaseAndFileCleanup(t *testing.T) {
	baseDir, err := os.MkdirTemp("", "dsp-stop-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })

	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	runner := newFakeRunner()
	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for !client.Ping(context.Background()) {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("timed out waiting for test daemon")
		}
		time.Sleep(20 * time.Millisecond)
	}

	code, out, errOut := runCLI(t, baseDir, runner, nil, "daemon", "stop", "--json")
	if code != 0 {
		t.Fatalf("daemon stop failed (%d): %s %s", code, out, errOut)
	}
	if daemon.IsLockHeld(cfg) {
		t.Fatalf("expected daemon lock already released when daemon stop returned")
	}
	if _, err := os.Stat(cfg.SocketPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected socket removed before daemon stop returned, stat err=%v", err)
	}
	if _, err := os.Stat(cfg.PIDPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected pid file removed before daemon stop returned, stat err=%v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon goroutine did not exit")
	}
}
