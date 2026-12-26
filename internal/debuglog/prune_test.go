package debuglog

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoggerAutoRotatesAndTrimPreservesValidJSONL(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "daemon.log")
	logger := New(logPath)
	logger.SetMaxBytes(4096)

	for i := 0; i < 60; i++ {
		if err := logger.Write("", Entry{
			Level:     "info",
			Component: "daemon",
			Action:    fmt.Sprintf("tick.%02d", i),
			Stdout:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 4096 {
		t.Fatalf("expected auto-rotation to keep daemon.log <= 4096 bytes, got %d", info.Size())
	}
	entries, err := ReadFile(logPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected rotated log to preserve recent entries")
	}
	for _, ev := range entries {
		if ev.Action == "raw" {
			t.Fatalf("expected clean newline boundary after rotation, got malformed raw entry: %+v", ev)
		}
	}
	if entries[len(entries)-1].Action != "tick.59" {
		t.Fatalf("expected newest entry tick.59 retained, got %s", entries[len(entries)-1].Action)
	}

	beforeEst, afterEst, reclaimEst, err := EstimateTrimReclaim(logPath, 512)
	if err != nil {
		t.Fatal(err)
	}
	if beforeEst != info.Size() || reclaimEst <= 0 || afterEst > 512 {
		t.Fatalf("unexpected trim estimate: before=%d after=%d reclaim=%d", beforeEst, afterEst, reclaimEst)
	}

	before, after, reclaimed, err := logger.TrimDaemonLog(512)
	if err != nil {
		t.Fatal(err)
	}
	if before != beforeEst || after != afterEst || reclaimed != reclaimEst {
		t.Fatalf("trim mismatch: got (%d,%d,%d) want (%d,%d,%d)", before, after, reclaimed, beforeEst, afterEst, reclaimEst)
	}
	afterEntries, err := ReadFile(logPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEntries) == 0 || afterEntries[len(afterEntries)-1].Action != "tick.59" {
		t.Fatalf("expected valid tail entries after TrimDaemonLog, got %+v", afterEntries)
	}
	for _, ev := range afterEntries {
		if ev.Action == "raw" {
			t.Fatalf("expected clean JSONL lines after TrimDaemonLog, got raw: %+v", ev)
		}
	}
}
