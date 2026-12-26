package rex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func TestKilledCommandIsReportedAsConnectivityError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	c := NewClient(execx.NewOSRunner())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := c.CloseBlock(ctx, "pro16", "blk-1")
	if !errors.Is(err, context.DeadlineExceeded) || !IsConnectivityError(err) {
		t.Fatalf("expected a killed command to count as unreachable, got %v", err)
	}
}

func TestTimedOutCommandWithLingeringChildIsConnectivityError(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "bg.pid")
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	script := "#!/bin/sh\nsleep 20 &\necho $! > " + pidFile + "\nsleep 20\n"
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	runner := &execx.OSRunner{WaitDelay: 150 * time.Millisecond}
	c := NewClient(runner)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.InspectBlockState(ctx, "pro16", "blk-1")
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) || !IsConnectivityError(err) || !IsUnreachable(err) {
		t.Fatalf("expected connectivity timeout error, got %v", err)
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("expected bounded return with lingering child, took %v", elapsed)
	}
}
