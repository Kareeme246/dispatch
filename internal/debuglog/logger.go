package debuglog

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxSnippetBytes  = 4096
	truncationSuffix = "... [truncated]"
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
}

func New(filePath string) *Logger {
	return &Logger{
		filePath: strings.TrimSpace(filePath),
	}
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
		if err := appendLine(l.filePath, raw); err != nil && firstErr == nil {
			firstErr = err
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
