package worktree

import (
	"context"
	"fmt"
	"strings"
)

func (m *Manager) RemoteFileExists(ctx context.Context, host, sshTarget, path string) (bool, error) {
	target := resolveSSHTarget(host, sshTarget)
	if target == "" {
		return false, fmt.Errorf("missing ssh target for remote host %q", host)
	}
	stdout, stderr, err := m.runRemote(ctx, target, fmt.Sprintf("if [ -s %s ]; then echo yes; else echo no; fi", shellQuotePath(path)))
	if err != nil {
		return false, wrapCmdError("check remote file", err, stderr)
	}
	return strings.TrimSpace(string(stdout)) == "yes", nil
}
