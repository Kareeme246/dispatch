package usage

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
)

type claudeLine struct {
	Type    string `json:"type"`
	Message struct {
		ID    string      `json:"id"`
		Usage claudeUsage `json:"usage"`
	} `json:"message"`
}

type claudeUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

type claudeTotals struct {
	Type        string  `json:"type"`
	SessionID   string  `json:"sessionId"`
	CostUSD     float64 `json:"totalCostUSD"`
	UnknownCost bool    `json:"hasUnknownModelCost"`
	Models      map[string]struct {
		Input      int64 `json:"inputTokens"`
		Output     int64 `json:"outputTokens"`
		CacheRead  int64 `json:"cacheReadInputTokens"`
		CacheWrite int64 `json:"cacheCreationInputTokens"`
	} `json:"modelUsage"`
}

func claudeFiles(dir, session string) []string {
	found, err := filepath.Glob(filepath.Join(dir, "projects", "*", session+".jsonl"))
	if err != nil {
		return nil
	}
	files := found
	for _, path := range found {
		_ = filepath.WalkDir(strings.TrimSuffix(path, ".jsonl"), func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && strings.HasPrefix(entry.Name(), "agent-") && strings.HasSuffix(path, ".jsonl") {
				files = append(files, path)
			}
			return nil
		})
	}
	return files
}

func readClaude(files []string, session string) (Usage, error) {
	if len(files) > 0 {
		if total, ok := claudeSessionTotal(files[0], session); ok {
			return total, nil
		}
	}
	messages := map[string]claudeUsage{}
	for _, path := range files {
		err := eachLine(path, func(raw []byte) {
			if !bytes.Contains(raw, []byte(`"usage"`)) {
				return
			}
			var line claudeLine
			if json.Unmarshal(raw, &line) == nil && line.Type == "assistant" && line.Message.ID != "" {
				messages[line.Message.ID] = line.Message.Usage
			}
		})
		if err != nil {
			return Usage{}, err
		}
	}
	var total Usage
	for _, m := range messages {
		total = total.Plus(Usage{Input: m.Input + m.CacheWrite, Output: m.Output, CacheRead: m.CacheRead})
	}
	return total, nil
}

func claudeSessionTotal(path, session string) (Usage, bool) {
	var total Usage
	found := false
	err := fromEnd(path, func(raw []byte) bool {
		if bytes.Contains(raw, []byte(`"assistant"`)) {
			var line claudeLine
			if json.Unmarshal(raw, &line) == nil && line.Type == "assistant" {
				return true
			}
		}
		if !bytes.Contains(raw, []byte(`"cost-state"`)) {
			return false
		}
		var state claudeTotals
		if json.Unmarshal(raw, &state) != nil || state.Type != "cost-state" || state.SessionID != session {
			return false
		}
		for _, m := range state.Models {
			total = total.Plus(Usage{Input: m.Input + m.CacheWrite, Output: m.Output, CacheRead: m.CacheRead})
		}
		if !state.UnknownCost {
			total.CostUSD = state.CostUSD
		}
		found = true
		return true
	})
	return total, found && err == nil
}
