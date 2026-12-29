package worktree

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

type PoolPruneResult struct {
	Host         string `json:"host"`
	Applied      bool   `json:"applied"`
	Reachable    bool   `json:"reachable"`
	Candidates   int    `json:"candidates,omitempty"`
	Removed      int    `json:"removed,omitempty"`
	Skipped      int    `json:"skipped,omitempty"`
	ReclaimLabel string `json:"reclaim_label,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Output       string `json:"output,omitempty"`
	Error        string `json:"error,omitempty"`
}

var (
	reDryRunCount  = regexp.MustCompile(`(?i)would prune\s+(\d+)\s+stale worktree`)
	reAppliedCount = regexp.MustCompile(`(?i)pruned\s+(\d+)\s+stale worktree`)
	reSkippedCount = regexp.MustCompile(`(?i)skipped\s+(\d+)\s+unsafe`)
	reReclaimSize  = regexp.MustCompile(`(?i)reclaim(?:ed)?\s+([0-9.]+\s*[KMGTP]?i?B)`)
)

func (m *Manager) PrunePool(ctx context.Context, apply bool, pruneOrphans bool) PoolPruneResult {
	res := PoolPruneResult{Host: "local", Applied: apply, Reachable: true}

	args := []string{"prune", "--all"}
	if pruneOrphans {
		args = append(args, "--prune-orphans")
	}
	if apply {
		args = append(args, "--yes")
	}

	stdout, stderr, err := m.runner.Run(ctx, "", m.binary, args...)
	rawOut := strings.TrimSpace(string(stdout))
	if rawOut == "" {
		rawOut = strings.TrimSpace(string(stderr))
	}
	res.Output = rawOut
	if err != nil {
		res.Error = wrapCmdError("treehouse prune", err, stderr).Error()
		return res
	}

	parseTreehousePruneOutput(&res, rawOut, apply)
	return res
}

func parseTreehousePruneOutput(res *PoolPruneResult, rawOut string, apply bool) {
	lines := strings.Split(rawOut, "\n")
	for _, line := range lines {
		cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "🌳"))
		if cleaned == "" {
			continue
		}
		if res.Summary == "" {
			res.Summary = cleaned
		}
		if m := reDryRunCount.FindStringSubmatch(cleaned); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				res.Candidates = n
			}
		}
		if m := reAppliedCount.FindStringSubmatch(cleaned); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				if apply {
					res.Removed = n
				} else {
					res.Candidates = n
				}
			}
		}
		if m := reSkippedCount.FindStringSubmatch(cleaned); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				res.Skipped = n
			}
		}
		if m := reReclaimSize.FindStringSubmatch(cleaned); len(m) == 2 && res.ReclaimLabel == "" {
			res.ReclaimLabel = strings.TrimSpace(m[1])
		}
	}
	if res.Summary == "" {
		if apply {
			res.Summary = "no stale worktrees to prune"
		} else {
			res.Summary = "no stale worktrees found"
		}
	}
}
