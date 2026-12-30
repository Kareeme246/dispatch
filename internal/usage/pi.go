package usage

import (
	"bytes"
	"encoding/json"
	"path/filepath"
)

type piLine struct {
	ID      string   `json:"id"`
	Usage   *piUsage `json:"usage"`
	Message struct {
		Usage *piUsage `json:"usage"`
	} `json:"message"`
}

type piUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func piFiles(dir, session string) []string {
	files, err := filepath.Glob(filepath.Join(dir, "sessions", "*", "*_"+session+".jsonl"))
	if err != nil {
		return nil
	}
	return files
}

func readPi(files []string) (Usage, error) {
	var total Usage
	counted := map[string]bool{}
	add := func(id string, u *piUsage) {
		if u != nil && !counted[id] {
			counted[id] = true
			total = total.Plus(Usage{Input: u.Input + u.CacheWrite, Output: u.Output, CacheRead: u.CacheRead, CostUSD: u.Cost.Total})
		}
	}
	for _, path := range files {
		err := eachLine(path, func(raw []byte) {
			if !bytes.Contains(raw, []byte(`"usage"`)) {
				return
			}
			var line piLine
			if json.Unmarshal(raw, &line) == nil && line.ID != "" {
				add(line.ID, line.Message.Usage)
				add(line.ID, line.Usage)
			}
		})
		if err != nil {
			return Usage{}, err
		}
	}
	return total, nil
}
