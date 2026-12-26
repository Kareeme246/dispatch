package debuglog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxSnippetBytes       = 4096
	truncationSuffix      = "... [truncated]"
	DefaultMaxLogBytes    = 10 * 1024 * 1024
	DefaultPruneKeepBytes = 1 * 1024 * 1024
)

type Entry struct {
	Timestamp  time.Time      `json:"timestamp"`
	Level      string         `json:"level"`
	Component  string         `json:"component"`
	RunID      string         `json:"run_id,omitempty"`
	Host       string         `json:"host,omitempty"`
	Action     string         `json:"action"`
	Command    string         `json:"command,omitempty"`
	DurationMS int64          `json:"duration_ms,omitempty"`
	Stdout     string         `json:"stdout,omitempty"`
	Stderr     string         `json:"stderr,omitempty"`
	Error      string         `json:"error,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
}

type Logger struct {
	mu       sync.Mutex
	filePath string
	maxBytes int64
}

func New(filePath string) *Logger {
	return &Logger{
		filePath: strings.TrimSpace(filePath),
		maxBytes: DefaultMaxLogBytes,
	}
}

func (l *Logger) SetMaxBytes(maxBytes int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.maxBytes = maxBytes
	l.mu.Unlock()
}

func DaemonLogPath(baseDir string) string {
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "daemon.log")
}

func RunLogPath(runDir string) string {
	dir := strings.TrimSpace(runDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "debug.jsonl")
}

func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.filePath
}

func (l *Logger) Log(entry Entry) {
	_ = l.Write("", entry)
}

func (l *Logger) LogRun(runDir string, entry Entry) {
	_ = l.Write(runDir, entry)
}

func (l *Logger) Write(runDir string, entry Entry) error {
	if l == nil {
		return nil
	}
	normalized := normalizeEntry(entry)
	raw, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()

	var firstErr error
	if l.filePath != "" {
		firstErr = appendLine(l.filePath, raw)
		if firstErr == nil && l.maxBytes > 0 {
			if info, serr := os.Stat(l.filePath); serr == nil && info.Size() > l.maxBytes {
				_, _, _, _ = trimFileUnlocked(l.filePath, l.maxBytes/2)
			}
		}
	}
	runLogPath := RunLogPath(runDir)
	if runLogPath != "" && runLogPath != l.filePath {
		if err := appendLine(runLogPath, raw); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func ReadFile(path string, limit int) ([]Entry, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return []Entry{}, nil
	}
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Entry{}, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	entries := make([]Entry, 0)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry Entry
		if uerr := json.Unmarshal([]byte(line), &entry); uerr != nil {
			snippet := TruncateSnippet(line)
			entry = Entry{
				Level:     "warn",
				Component: "daemon",
				Action:    "raw",
				Stderr:    snippet,
				Error:     snippet,
			}
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return entries, nil
}

func TruncateSnippet(s string) string {
	if len(s) <= MaxSnippetBytes {
		return s
	}
	cut := MaxSnippetBytes - len(truncationSuffix)
	if cut < 0 {
		return s[:MaxSnippetBytes]
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + truncationSuffix
}

func normalizeEntry(entry Entry) Entry {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	} else {
		entry.Timestamp = entry.Timestamp.UTC()
	}
	entry.Level = strings.ToLower(strings.TrimSpace(entry.Level))
	if entry.Level == "" {
		entry.Level = "info"
	}
	entry.Component = strings.TrimSpace(entry.Component)
	entry.RunID = strings.TrimSpace(entry.RunID)
	entry.Host = strings.TrimSpace(entry.Host)
	entry.Action = strings.TrimSpace(entry.Action)
	entry.Stdout = TruncateSnippet(entry.Stdout)
	entry.Stderr = TruncateSnippet(entry.Stderr)
	return entry
}

func appendLine(path string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func (l *Logger) TrimDaemonLog(keepBytes int64) (int64, int64, int64, error) {
	if l == nil || strings.TrimSpace(l.filePath) == "" {
		return 0, 0, 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return trimFileUnlocked(l.filePath, keepBytes)
}

func EstimateTrimReclaim(path string, keepBytes int64) (int64, int64, int64, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return 0, 0, 0, nil
	}
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, 0, nil
		}
		return 0, 0, 0, err
	}
	before := info.Size()
	if keepBytes < 0 {
		keepBytes = 0
	}
	if before <= keepBytes {
		return before, before, 0, nil
	}
	if keepBytes == 0 {
		return before, 0, before, nil
	}
	tail, err := readCleanTail(p, before, keepBytes)
	if err != nil {
		return before, before, 0, err
	}
	after := int64(len(tail))
	reclaim := before - after
	if reclaim < 0 {
		reclaim = 0
	}
	return before, after, reclaim, nil
}

func TrimFile(path string, keepBytes int64) (int64, int64, int64, error) {
	return trimFileUnlocked(path, keepBytes)
}

func trimFileUnlocked(path string, keepBytes int64) (int64, int64, int64, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return 0, 0, 0, nil
	}
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, 0, nil
		}
		return 0, 0, 0, err
	}
	before := info.Size()
	if keepBytes < 0 {
		keepBytes = 0
	}
	if before <= keepBytes {
		return before, before, 0, nil
	}

	var tail []byte
	if keepBytes > 0 {
		tail, err = readCleanTail(p, before, keepBytes)
		if err != nil {
			return before, before, 0, err
		}
	}

	tmpPath := fmt.Sprintf("%s.trim.%d", p, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, tail, 0o644); err != nil {
		return before, before, 0, err
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return before, before, 0, err
	}
	after := int64(len(tail))
	reclaimed := before - after
	if reclaimed < 0 {
		reclaimed = 0
	}
	return before, after, reclaimed, nil
}

func readCleanTail(path string, fileSize, keepBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	offset := fileSize - keepBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		} else {
			buf = nil
		}
	}
	return buf, nil
}
