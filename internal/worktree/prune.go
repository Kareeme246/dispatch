package worktree

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	remotePruneTimeout    = 2 * time.Minute
	remoteRemoveBatchSize = 40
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
	reSafePathSeg  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func (m *Manager) PrunePool(ctx context.Context, host string, sshTarget string, apply bool, pruneOrphans bool) PoolPruneResult {
	hostName := strings.TrimSpace(host)
	if hostName == "" {
		hostName = "local"
	}
	res := PoolPruneResult{
		Host:      hostName,
		Applied:   apply,
		Reachable: true,
	}

	args := []string{"prune", "--all"}
	if pruneOrphans {
		args = append(args, "--prune-orphans")
	}
	if apply {
		args = append(args, "--yes")
	}

	var (
		stdout []byte
		stderr []byte
		err    error
	)
	if isLocalHost(hostName) {
		stdout, stderr, err = m.runner.Run(ctx, "", m.binary, args...)
	} else {
		target := resolveSSHTarget(hostName, sshTarget)
		if target == "" {
			res.Reachable = false
			res.Error = fmt.Sprintf("missing ssh target for remote host %q", hostName)
			return res
		}
		innerCmd := m.binary + " " + strings.Join(args, " ")
		stdout, stderr, err = m.runRemoteWithTimeout(ctx, remotePruneTimeout, target, innerCmd)
	}

	rawOut := strings.TrimSpace(string(stdout))
	if rawOut == "" {
		rawOut = strings.TrimSpace(string(stderr))
	}
	res.Output = rawOut
	if err != nil {
		wrapped := wrapCmdError("treehouse prune", err, stderr)
		res.Error = wrapped.Error()
		if !isLocalHost(hostName) && isRemoteUnreachableErr(wrapped) {
			res.Reachable = false
		}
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

func isRemoteUnreachableErr(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection refused",
		"connection reset",
		"connection timed out",
		"operation timed out",
		"no route to host",
		"network is unreachable",
		"could not resolve hostname",
		"broken pipe",
		"permission denied",
		"host key verification failed",
		"context deadline exceeded",
		"exit status 255",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func ValidateRemoteRunRelPath(rel string) bool {
	parts := strings.Split(strings.TrimSpace(rel), "/")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || !reSafePathSeg.MatchString(part) {
			return false
		}
	}
	return true
}

func (m *Manager) RemoveRemoteRunDirs(ctx context.Context, sshTarget string, relPaths []string) error {
	target := strings.TrimSpace(sshTarget)
	if target == "" || len(relPaths) == 0 {
		return nil
	}
	valid := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		trimmed := strings.TrimSpace(rel)
		if ValidateRemoteRunRelPath(trimmed) {
			valid = append(valid, trimmed)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	for start := 0; start < len(valid); start += remoteRemoveBatchSize {
		end := start + remoteRemoveBatchSize
		if end > len(valid) {
			end = len(valid)
		}
		quoted := make([]string, 0, end-start)
		for _, rel := range valid[start:end] {
			quoted = append(quoted, shellQuotePath("~/.dispatch/runs/"+rel))
		}
		innerCmd := "rm -rf -- " + strings.Join(quoted, " ")
		if _, stderr, err := m.runRemote(ctx, target, innerCmd); err != nil {
			return wrapCmdError("remove remote run dirs", err, stderr)
		}
	}
	return nil
}
