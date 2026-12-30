package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

const FileName = "usage.json"

var sessionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Usage struct {
	Input     int64   `json:"input_tokens"`
	Output    int64   `json:"output_tokens"`
	CacheRead int64   `json:"cache_read_tokens"`
	CostUSD   float64 `json:"cost_usd,omitempty"`
}

func (u Usage) Tokens() int64 {
	return u.Input + u.Output
}

func (u Usage) Recorded() bool {
	return u.Tokens()+u.CacheRead > 0
}

func (u Usage) Plus(other Usage) Usage {
	return Usage{
		Input:     u.Input + other.Input,
		Output:    u.Output + other.Output,
		CacheRead: u.CacheRead + other.CacheRead,
		CostUSD:   u.CostUSD + other.CostUSD,
	}
}

type Reader struct {
	harnesses *harness.Registry
	runner    execx.Runner

	mu      sync.Mutex
	known   map[string]reading
	threads map[string]codexThread
}

type reading struct {
	files string
	usage Usage
}

func NewReader(harnesses *harness.Registry, runner execx.Runner) *Reader {
	return &Reader{harnesses: harnesses, runner: runner, known: map[string]reading{}, threads: map[string]codexThread{}}
}

func (r *Reader) Read(ctx context.Context, run model.Run) (Usage, bool) {
	if !run.RunsHere() {
		return readCopy(run)
	}
	session := strings.TrimSpace(run.HarnessSessionID)
	if run.Sandboxed() || !sessionID.MatchString(session) {
		return Usage{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var files []string
	var read func() (Usage, error)
	switch r.harnesses.AdapterFor(run.Harness) {
	case "claude":
		files = claudeFiles(r.harnesses.StateDir(run.Harness, "CLAUDE_CONFIG_DIR", ".claude"), session)
		read = func() (Usage, error) { return readClaude(files, session) }
	case "codex":
		files = r.codexFiles(r.harnesses.CodexHomeLocal(run.Harness), session)
		read = func() (Usage, error) { return r.readCodex(files, session) }
	case "pi":
		files = piFiles(r.harnesses.StateDir(run.Harness, "PI_CODING_AGENT_DIR", ".pi/agent"), session)
		read = func() (Usage, error) { return readPi(files) }
	case "opencode":
		files = openCodeFiles(r.harnesses.StateDir(run.Harness, "XDG_DATA_HOME", ".local/share"))
		read = func() (Usage, error) { return r.readOpenCode(ctx, files, session) }
	}
	if len(files) == 0 {
		return Usage{}, false
	}
	state := fingerprint(files)
	if last, ok := r.known[session]; ok && last.files == state {
		return last.usage, last.usage.Recorded()
	}
	usage, err := read()
	if err != nil {
		return Usage{}, false
	}
	r.known[session] = reading{files: state, usage: usage}
	return usage, usage.Recorded()
}

func fingerprint(files []string) string {
	var b strings.Builder
	for _, path := range files {
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(&b, "%s %d %d\n", path, info.Size(), info.ModTime().UnixNano())
		}
	}
	return b.String()
}

func readCopy(run model.Run) (Usage, bool) {
	if strings.TrimSpace(run.RunDir) == "" {
		return Usage{}, false
	}
	raw, err := os.ReadFile(filepath.Join(run.RunDir, FileName))
	if err != nil {
		return Usage{}, false
	}
	var u Usage
	if err := json.Unmarshal(raw, &u); err != nil {
		return Usage{}, false
	}
	return u, u.Recorded()
}

func (r *Reader) Save(ctx context.Context, run model.Run) error {
	u, ok := r.Read(ctx, run)
	if !ok || !run.RunsHere() {
		return nil
	}
	if saved, ok := readCopy(run); ok && saved == u {
		return nil
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(run.RunDir, ".usage-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(raw, '\n'))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(run.RunDir, FileName))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
