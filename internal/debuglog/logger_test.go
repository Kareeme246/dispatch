package debuglog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLoggerWriteAndDualOutput(t *testing.T) {
	baseDir := t.TempDir()
	runDir := filepath.Join(baseDir, "runs", "run-1")
	globalPath := DaemonLogPath(baseDir)
	runPath := RunLogPath(runDir)

	logger := New(globalPath)
	if logger.Path() != globalPath {
		t.Fatalf("expected logger path %q, got %q", globalPath, logger.Path())
	}

	ts := time.Date(2026, 12, 14, 5, 0, 0, 0, time.UTC)
	if err := logger.Write("", Entry{
		Timestamp: ts,
		Level:     "info",
		Component: "daemon",
		Action:    "daemon.start",
		Details:   map[string]any{"pid": 1234},
	}); err != nil {
		t.Fatalf("write global entry: %v", err)
	}

	if err := logger.Write(runDir, Entry{
		Component:  "worktree",
		RunID:      "run-1",
		Host:       "worker1",
		Action:     "worktree.acquire",
		Command:    "treehouse get",
		DurationMS: 42,
		Stdout:     "acquired",
		Stderr:     "",
		Details:    map[string]any{"branch": "dispatch/42-ab12"},
	}); err != nil {
		t.Fatalf("write run entry: %v", err)
	}

	globalEntries, err := ReadFile(globalPath, 0)
	if err != nil {
		t.Fatalf("read global log: %v", err)
	}
	if len(globalEntries) != 2 {
		t.Fatalf("expected 2 global entries, got %d", len(globalEntries))
	}
	if globalEntries[0].Action != "daemon.start" || !globalEntries[0].Timestamp.Equal(ts) {
		t.Fatalf("unexpected first global entry: %+v", globalEntries[0])
	}
	if globalEntries[1].Level != "info" || globalEntries[1].RunID != "run-1" || globalEntries[1].DurationMS != 42 || globalEntries[1].Timestamp.IsZero() {
		t.Fatalf("unexpected second global entry: %+v", globalEntries[1])
	}

	runEntries, err := ReadFile(runPath, 0)
	if err != nil {
		t.Fatalf("read run log: %v", err)
	}
	if len(runEntries) != 1 {
		t.Fatalf("expected 1 run entry, got %d", len(runEntries))
	}
	if runEntries[0].Action != "worktree.acquire" || runEntries[0].Host != "worker1" || runEntries[0].Command != "treehouse get" {
		t.Fatalf("unexpected run entry: %+v", runEntries[0])
	}
	if runEntries[0].Details["branch"] != "dispatch/42-ab12" {
		t.Fatalf("unexpected run entry details: %+v", runEntries[0].Details)
	}
}

func TestLoggerSnippetTruncation(t *testing.T) {
	baseDir := t.TempDir()
	globalPath := DaemonLogPath(baseDir)
	logger := New(globalPath)

	bigASCII := strings.Repeat("a", MaxSnippetBytes+500)
	bigUTF8 := strings.Repeat("é", MaxSnippetBytes)

	if err := logger.Write("", Entry{
		Level:     "error",
		Component: "rex",
		Action:    "rex.open_window",
		Stdout:    bigASCII,
		Stderr:    bigUTF8,
		Error:     "exit status 1",
	}); err != nil {
		t.Fatalf("write truncated entry: %v", err)
	}

	entries, err := ReadFile(globalPath, 0)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if len(e.Stdout) > MaxSnippetBytes || !strings.HasSuffix(e.Stdout, truncationSuffix) {
		t.Fatalf("expected stdout truncated to <=%d bytes with suffix, got len=%d", MaxSnippetBytes, len(e.Stdout))
	}
	if len(e.Stderr) > MaxSnippetBytes || !strings.HasSuffix(e.Stderr, truncationSuffix) {
		t.Fatalf("expected stderr truncated to <=%d bytes with suffix, got len=%d", MaxSnippetBytes, len(e.Stderr))
	}
	if !utf8.ValidString(e.Stderr) {
		t.Fatalf("expected truncated utf8 stderr to remain valid UTF-8")
	}

	exact := strings.Repeat("x", MaxSnippetBytes)
	if got := TruncateSnippet(exact); got != exact {
		t.Fatalf("expected exact %d byte snippet untouched, got len=%d", MaxSnippetBytes, len(got))
	}
}

func TestLoggerConcurrentWrites(t *testing.T) {
	baseDir := t.TempDir()
	runDir := filepath.Join(baseDir, "runs", "run-concurrent")
	globalPath := DaemonLogPath(baseDir)
	logger := New(globalPath)

	const workers = 12
	const perWorker = 25

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				logger.LogRun(runDir, Entry{
					Level:     "debug",
					Component: "scheduler",
					RunID:     "run-concurrent",
					Action:    fmt.Sprintf("tick.%d.%d", id, i),
				})
			}
		}(w)
	}
	wg.Wait()

	total := workers * perWorker
	globalEntries, err := ReadFile(globalPath, 0)
	if err != nil {
		t.Fatalf("read global file: %v", err)
	}
	if len(globalEntries) != total {
		t.Fatalf("expected %d global entries, got %d", total, len(globalEntries))
	}

	runEntries, err := ReadFile(RunLogPath(runDir), 0)
	if err != nil {
		t.Fatalf("read run file: %v", err)
	}
	if len(runEntries) != total {
		t.Fatalf("expected %d run entries, got %d", total, len(runEntries))
	}
}

func TestReadFileTailingMissingAndRawLines(t *testing.T) {
	baseDir := t.TempDir()
	missingPath := filepath.Join(baseDir, "does-not-exist.jsonl")

	empty, err := ReadFile(missingPath, 50)
	if err != nil {
		t.Fatalf("expected nil error for missing file, got %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", empty)
	}

	logPath := DaemonLogPath(baseDir)
	logger := New(logPath)
	for i := 1; i <= 10; i++ {
		logger.Log(Entry{
			Level:     "info",
			Component: "daemon",
			Action:    fmt.Sprintf("step.%d", i),
		})
	}

	tail3, err := ReadFile(logPath, 3)
	if err != nil {
		t.Fatalf("read tail 3: %v", err)
	}
	if len(tail3) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(tail3))
	}
	if tail3[0].Action != "step.8" || tail3[1].Action != "step.9" || tail3[2].Action != "step.10" {
		t.Fatalf("unexpected tail3 actions: %+v", tail3)
	}

	all, err := ReadFile(logPath, 0)
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if len(all) != 10 {
		t.Fatalf("expected 10 entries, got %d", len(all))
	}

	allOver, err := ReadFile(logPath, 100)
	if err != nil {
		t.Fatalf("read over limit: %v", err)
	}
	if len(allOver) != 10 {
		t.Fatalf("expected 10 entries, got %d", len(allOver))
	}

	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open for raw append: %v", err)
	}
	if _, err := f.WriteString("raw stderr panic line\n"); err != nil {
		_ = f.Close()
		t.Fatalf("append raw line: %v", err)
	}
	_ = f.Close()

	last1, err := ReadFile(logPath, 1)
	if err != nil {
		t.Fatalf("read with raw line: %v", err)
	}
	if len(last1) != 1 || last1[0].Action != "raw" || last1[0].Error != "raw stderr panic line" {
		t.Fatalf("unexpected raw entry fallback: %+v", last1)
	}

	var nilLogger *Logger
	nilLogger.Log(Entry{Action: "noop"})
	nilLogger.LogRun(baseDir, Entry{Action: "noop"})
	if nilLogger.Path() != "" {
		t.Fatalf("expected empty path for nil logger")
	}
}
