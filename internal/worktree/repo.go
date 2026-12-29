package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	cloneTimeout = 10 * time.Minute
	clonedMarker = "dispatch:cloned"
)

func (m *Manager) EnsureRepo(ctx context.Context, repoPath, remoteURL string) (bool, error) {
	repoPath = ExpandHome(strings.TrimSpace(repoPath))
	if repoPath == "" {
		return false, errors.New("repo path is required")
	}
	repo := shellQuote(repoPath)
	check := fmt.Sprintf("git -C %s rev-parse --git-dir >/dev/null 2>&1", repo)
	remoteURL = strings.TrimSpace(remoteURL)
	fallback := fmt.Sprintf("{ echo %s >&2; exit 1; }", shellQuote("no git repository at "+repoPath+" and the project has no remote url to clone from"))
	if remoteURL != "" {
		fallback = fmt.Sprintf(
			"{ mkdir -p \"$(dirname %s)\" && git clone --quiet -- %s %s && echo %s; }",
			repo, shellQuote(remoteURL), repo, clonedMarker,
		)
	}
	cloneCtx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	stdout, stderr, err := m.runner.Run(cloneCtx, "", "sh", "-c", check+" || "+fallback)
	if err != nil {
		return false, wrapCmdError("prepare repo", err, stderr)
	}
	return strings.Contains(string(stdout), clonedMarker), nil
}
