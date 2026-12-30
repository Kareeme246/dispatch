package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const openCodeSQL = `WITH RECURSIVE tree(id) AS (
SELECT id FROM %[1]s WHERE id = '%[2]s'
UNION SELECT s.id FROM %[1]s s JOIN tree t ON s.parent_id = t.id
)
SELECT total(tokens_input) + total(tokens_cache_write) AS input,
total(tokens_output) + total(tokens_reasoning) AS output,
total(tokens_cache_read) AS cache_read,
total(cost) AS cost
FROM %[1]s WHERE id IN tree;`

func openCodeFiles(dataDir string) []string {
	db := filepath.Join(dataDir, "opencode", "opencode.db")
	if _, err := os.Stat(db); err != nil {
		return nil
	}
	return []string{db, db + "-wal"}
}

func (r *Reader) readOpenCode(ctx context.Context, files []string, session string) (Usage, error) {
	var lastErr error
	for _, table := range []string{"session_v2", "session"} {
		out, _, err := r.runner.Run(ctx, "", "sqlite3", "-readonly", "-json", files[0], fmt.Sprintf(openCodeSQL, table, session))
		if err != nil {
			lastErr = err
			continue
		}
		var rows []struct {
			Input     float64 `json:"input"`
			Output    float64 `json:"output"`
			CacheRead float64 `json:"cache_read"`
			Cost      float64 `json:"cost"`
		}
		if err := json.Unmarshal(out, &rows); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		for _, row := range rows {
			used := Usage{Input: int64(row.Input), Output: int64(row.Output), CacheRead: int64(row.CacheRead), CostUSD: row.Cost}
			if used.Recorded() {
				return used, nil
			}
		}
	}
	return Usage{}, lastErr
}
