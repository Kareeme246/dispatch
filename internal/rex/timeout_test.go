package rex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
