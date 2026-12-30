package usage

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

type codexThread struct {
	id      string
	session string
}

type codexLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type        string      `json:"type"`
		ID          string      `json:"id"`
		SessionID   string      `json:"session_id"`
		ThreadID    string      `json:"thread_id"`
		ThreadTotal *codexUsage `json:"thread_token_usage"`
		Info        *struct {
			Total *codexUsage `json:"total_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

type codexUsage struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Output int64 `json:"output_tokens"`
}

func (u codexUsage) usage() Usage {
	return Usage{Input: max(0, u.Input-u.Cached), Output: u.Output, CacheRead: u.Cached}
}

func (r *Reader) codexFiles(home, session string) []string {
	var rollouts []string
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasPrefix(entry.Name(), "rollout-") && strings.HasSuffix(entry.Name(), ".jsonl") {
			rollouts = append(rollouts, path)
		}
		return nil
	})
	own := slices.IndexFunc(rollouts, func(path string) bool { return strings.HasSuffix(path, "-"+session+".jsonl") })
	if own < 0 {
		return nil
	}
	files := []string{rollouts[own]}
	for _, path := range rollouts[own+1:] {
		if r.codexThreadOf(path).session == session {
			files = append(files, path)
		}
	}
	return files
}

func (r *Reader) codexThreadOf(path string) codexThread {
	if known, ok := r.threads[path]; ok {
		return known
	}
	var thread codexThread
	err := firstLine(path, func(raw []byte) {
		var line codexLine
		if json.Unmarshal(raw, &line) == nil && line.Type == "session_meta" {
			thread = codexThread{id: line.Payload.ID, session: line.Payload.SessionID}
		}
	})
	if err == nil && thread.id != "" {
		r.threads[path] = thread
	}
	return thread
}

func (r *Reader) readCodex(files []string, session string) (Usage, error) {
	var total Usage
	for i, path := range files {
		thread := r.codexThreadOf(path).id
		if i == 0 {
			thread = session
		}
		used, err := codexThreadTotal(path, thread, i == 0)
		if err != nil {
			return Usage{}, err
		}
		total = total.Plus(used)
	}
	return total, nil
}

func codexThreadTotal(path, thread string, main bool) (Usage, error) {
	var recorded, counted *codexUsage
	err := fromEnd(path, func(raw []byte) bool {
		if !bytes.Contains(raw, []byte("_token_usage")) {
			return false
		}
		var line codexLine
		if json.Unmarshal(raw, &line) != nil {
			return false
		}
		if line.Type == "token_usage_record" && line.Payload.ThreadID == thread {
			recorded = line.Payload.ThreadTotal
		}
		if main && counted == nil && line.Payload.Type == "token_count" && line.Payload.Info != nil {
			counted = line.Payload.Info.Total
		}
		return recorded != nil
	})
	switch {
	case err != nil:
		return Usage{}, err
	case recorded != nil:
		return recorded.usage(), nil
	case counted != nil:
		return counted.usage(), nil
	default:
		return Usage{}, nil
	}
}
