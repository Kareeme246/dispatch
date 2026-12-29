package worktree

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	remotePathExport     = `export PATH="$HOME/.local/bin:$HOME/go/bin:/opt/homebrew/bin:$PATH"`
	defaultRemoteTimeout = 30 * time.Second
	remoteAcquireTimeout = 5 * time.Minute
	remoteCloneTimeout   = 10 * time.Minute
)

type LeaseResult struct {
	Path   string `json:"path"`
	Slot   string `json:"slot"`
	Branch string `json:"branch"`
}

type Manager struct {
	runner execx.Runner
	binary string
}

func NewManager(runner execx.Runner) *Manager {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Manager{
		runner: runner,
		binary: "treehouse",
	}
}

func (m *Manager) Acquire(ctx context.Context, host string, sshTarget string, repoPath string, branch string, leaseHolder string) (LeaseResult, error) {
	branch = strings.TrimSpace(branch)
	leaseHolder = strings.TrimSpace(leaseHolder)
	local := isLocalHost(host)
	var target string
	if !local {
		target = resolveSSHTarget(host, sshTarget)
		if target == "" {
			return LeaseResult{}, fmt.Errorf("missing ssh target for remote host %q", host)
		}
	}

	useBranch := branch != ""
	useLeaseHolder := leaseHolder != ""
	needsCheckout := false

	for {
		var (
			stdout []byte
			stderr []byte
			err    error
		)
		if local {
			args := []string{"get", "--lease", "--json"}
			if useBranch {
				args = append(args, "-b", branch)
			}
			if useLeaseHolder {
				args = append(args, "--lease-holder", leaseHolder)
			}
			stdout, stderr, err = m.runner.Run(ctx, repoPath, m.binary, args...)
		} else {
			cmdParts := []string{m.binary, "get", "--lease", "--json"}
			if useBranch {
				cmdParts = append(cmdParts, "-b", shellQuote(branch))
			}
			if useLeaseHolder {
				cmdParts = append(cmdParts, "--lease-holder", shellQuote(leaseHolder))
			}
			innerCmd := strings.Join(cmdParts, " ")
			if strings.TrimSpace(repoPath) != "" {
				innerCmd = fmt.Sprintf("cd %s && %s", shellQuotePath(repoPath), innerCmd)
			}
			stdout, stderr, err = m.runRemoteWithTimeout(ctx, remoteAcquireTimeout, target, innerCmd)
		}

		if err == nil {
			res, perr := parseLeaseOutput(stdout, branch)
			if perr != nil {
				return LeaseResult{}, perr
			}
			if needsCheckout && branch != "" {
				if cerr := m.checkoutBranch(ctx, local, target, res.Path, branch); cerr != nil {
					return LeaseResult{}, cerr
				}
				res.Branch = branch
			}
			return res, nil
		}

		if isUnknownFlagError(err, stderr) {
			combined := strings.ToLower(string(stderr) + " " + err.Error())
			if useLeaseHolder && strings.Contains(combined, "lease-holder") && !strings.Contains(combined, "'-b'") && !strings.Contains(combined, "'b'") {
				useLeaseHolder = false
				continue
			}
			if useBranch {
				useBranch = false
				needsCheckout = true
				continue
			}
			if useLeaseHolder {
				useLeaseHolder = false
				continue
			}
		}

		if local {
			return LeaseResult{}, wrapCmdError("treehouse get", err, stderr)
		}
		return LeaseResult{}, wrapCmdError("remote treehouse get", err, stderr)
	}
}

func (m *Manager) EnsureRemoteRepo(ctx context.Context, host string, sshTarget string, repoPath string, remoteURL string) (bool, error) {
	if isLocalHost(host) {
		return false, nil
	}
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		return false, fmt.Errorf("repo path is required for remote host %q", host)
	}
	target := resolveSSHTarget(host, sshTarget)
	if target == "" {
		return false, fmt.Errorf("missing ssh target for remote host %q", host)
	}

	repo := shellQuotePath(repoPath)
	remoteURL = strings.TrimSpace(remoteURL)
	if remoteURL == "" {
		innerCmd := fmt.Sprintf("test -e %s/.git || { echo %s >&2; exit 1; }", repo, shellQuote("repo not found at "+repoPath+" and project has no remote url to clone from"))
		_, stderr, err := m.runRemote(ctx, target, innerCmd)
		if err != nil {
			return false, wrapCmdError("remote repo check", err, stderr)
		}
		return false, nil
	}

	const clonedMarker = "dispatch:cloned"
	innerCmd := fmt.Sprintf(
		"if test -e %s/.git; then :; else mkdir -p \"$(dirname %s)\" && git clone --quiet -- %s %s && echo %s; fi",
		repo, repo, shellQuote(remoteURL), repo, clonedMarker,
	)
	stdout, stderr, err := m.runRemoteWithTimeout(ctx, remoteCloneTimeout, target, innerCmd)
	if err != nil {
		return false, wrapCmdError("remote git clone", err, stderr)
	}
	return strings.Contains(string(stdout), clonedMarker), nil
}

func (m *Manager) checkoutBranch(ctx context.Context, local bool, target string, worktreePath string, branch string) error {
	if local {
		_, stderr, err := m.runner.Run(ctx, "", "git", "-C", worktreePath, "checkout", "-B", branch)
		if err != nil {
			return wrapCmdError("git checkout", err, stderr)
		}
		return nil
	}
	innerCmd := fmt.Sprintf("git -C %s checkout -B %s", shellQuotePath(worktreePath), shellQuote(branch))
	_, stderr, err := m.runRemote(ctx, target, innerCmd)
	if err != nil {
		return wrapCmdError("remote git checkout", err, stderr)
	}
	return nil
}

func (m *Manager) runRemote(ctx context.Context, target string, innerCmd string) ([]byte, []byte, error) {
	return m.runRemoteWithTimeout(ctx, defaultRemoteTimeout, target, innerCmd)
}

func (m *Manager) runRemoteWithTimeout(ctx context.Context, timeout time.Duration, target string, innerCmd string) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > timeout {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	fullCmd := remotePathExport + " && " + innerCmd
	return m.runner.Run(
		runCtx,
		"",
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=2",
		target,
		"sh",
		"-lc",
		shellQuote(fullCmd),
	)
}

func isUnknownFlagError(err error, stderr []byte) bool {
	combined := strings.ToLower(strings.TrimSpace(string(stderr)))
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(combined, "unknown shorthand flag") ||
		strings.Contains(combined, "unknown flag") ||
		strings.Contains(combined, "flag provided but not defined")
}

func (m *Manager) Return(ctx context.Context, host string, sshTarget string, repoPath string, worktreePath string) error {
	return m.returnWorktree(ctx, host, sshTarget, repoPath, worktreePath, false)
}

func (m *Manager) ReturnForce(ctx context.Context, host string, sshTarget string, repoPath string, worktreePath string) error {
	return m.returnWorktree(ctx, host, sshTarget, repoPath, worktreePath, true)
}

func (m *Manager) returnWorktree(ctx context.Context, host string, sshTarget string, repoPath string, worktreePath string, force bool) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return fmt.Errorf("worktree path is required")
	}
	args := []string{"return", wt}
	if force {
		args = []string{"return", "--force", wt}
	}

	if isLocalHost(host) {
		_, stderr, err := m.runner.Run(ctx, repoPath, m.binary, args...)
		if err != nil {
			return wrapCmdError("treehouse return", err, stderr)
		}
		return nil
	}

	target := resolveSSHTarget(host, sshTarget)
	if target == "" {
		return fmt.Errorf("missing ssh target for remote host %q", host)
	}

	innerCmd := fmt.Sprintf("%s %s %s", m.binary, strings.Join(args[:len(args)-1], " "), shellQuotePath(wt))
	if strings.TrimSpace(repoPath) != "" {
		innerCmd = fmt.Sprintf("cd %s && %s", shellQuotePath(repoPath), innerCmd)
	}

	_, stderr, err := m.runRemote(ctx, target, innerCmd)
	if err != nil {
		return wrapCmdError("remote treehouse return", err, stderr)
	}
	return nil
}

type Status struct {
	Exists    bool
	Head      string
	Dirty     bool
	Unpushed  int
	Delivered bool
}

var commitID = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func (s Status) SafeToReturn() bool {
	if !s.Exists {
		return true
	}
	if s.Dirty || s.Head == "" {
		return false
	}
	return s.Delivered || s.Unpushed == 0
}

func (s Status) KeepReason() string {
	switch {
	case s.Dirty:
		return "uncommitted changes"
	case s.Unpushed > 0:
		return fmt.Sprintf("%d unpushed commit(s)", s.Unpushed)
	default:
		return UninspectableReason
	}
}

const UninspectableReason = "could not inspect worktree"

func DescribeKeepReason(reason string) string {
	if reason == UninspectableReason {
		return reason
	}
	return "worktree has " + reason
}

func (m *Manager) Inspect(ctx context.Context, host string, sshTarget string, worktreePath string, deliveredHead string) (Status, error) {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return Status{}, nil
	}
	delivered := "echo delivered=0"
	if oid := strings.ToLower(strings.TrimSpace(deliveredHead)); commitID.MatchString(oid) {
		delivered = fmt.Sprintf("if git merge-base --is-ancestor HEAD %s 2>/dev/null; then echo delivered=1; else echo delivered=0; fi", oid)
	}
	script := fmt.Sprintf(
		"if [ ! -d %[1]s ]; then echo missing; exit 0; fi; cd %[1]s && echo \"head=$(git rev-parse HEAD)\" && echo \"dirty=$(git status --porcelain | wc -l | tr -d ' ')\" && echo \"unpushed=$(git rev-list --count HEAD --not --remotes)\" && %[2]s",
		shellQuotePath(wt), delivered,
	)
	var (
		stdout []byte
		stderr []byte
		err    error
	)
	if isLocalHost(host) {
		stdout, stderr, err = m.runner.Run(ctx, "", "sh", "-c", script)
	} else {
		target := resolveSSHTarget(host, sshTarget)
		if target == "" {
			return Status{}, fmt.Errorf("missing ssh target for remote host %q", host)
		}
		stdout, stderr, err = m.runRemote(ctx, target, script)
	}
	if err != nil {
		return Status{}, wrapCmdError("inspect worktree", err, stderr)
	}
	return parseStatus(string(stdout))
}

func parseStatus(out string) (Status, error) {
	if strings.TrimSpace(out) == "missing" {
		return Status{}, nil
	}
	st := Status{Exists: true}
	seen := 0
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "head":
			st.Head = strings.TrimSpace(val)
			seen++
		case "dirty":
			st.Dirty = strings.TrimSpace(val) != "0"
			seen++
		case "delivered":
			st.Delivered = strings.TrimSpace(val) == "1"
		case "unpushed":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return Status{}, fmt.Errorf("parse unpushed count %q: %w", val, err)
			}
			st.Unpushed = n
			seen++
		}
	}
	if seen < 3 {
		return Status{}, fmt.Errorf("unexpected worktree status output: %q", strings.TrimSpace(out))
	}
	return st, nil
}

func (m *Manager) SyncPromptToRemote(ctx context.Context, sshTarget string, remoteRunDir string, promptContent []byte) (string, error) {
	return m.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "prompt.md", promptContent)
}

func (m *Manager) SyncFileToRemote(ctx context.Context, sshTarget string, remoteRunDir string, fileName string, content []byte) (string, error) {
	target := strings.TrimSpace(sshTarget)
	if target == "" {
		return "", fmt.Errorf("ssh target is required")
	}
	runDir := strings.TrimRight(strings.TrimSpace(remoteRunDir), "/")
	if runDir == "" {
		return "", fmt.Errorf("remote run dir is required")
	}
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", fmt.Errorf("remote file name is required")
	}

	destPath := runDir + "/" + fileName
	artifactsDir := runDir + "/artifacts"
	encoded := base64.StdEncoding.EncodeToString(content)

	innerCmd := fmt.Sprintf(
		"mkdir -p %s %s && b64=%s && (printf '%%s' \"$b64\" | base64 -d > %s 2>/dev/null || printf '%%s' \"$b64\" | base64 -D > %s)",
		shellQuotePath(runDir),
		shellQuotePath(artifactsDir),
		shellQuote(encoded),
		shellQuotePath(destPath),
		shellQuotePath(destPath),
	)

	_, stderr, err := m.runRemote(ctx, target, innerCmd)
	if err != nil {
		return "", wrapCmdError("sync prompt to remote", err, stderr)
	}
	return destPath, nil
}

func ResolveRepoPath(project model.Project, hostAlias string, cfg *config.Config) string {
	alias := strings.TrimSpace(hostAlias)
	if isLocalHost(alias) {
		return ExpandHome(project.LocalPath)
	}

	if len(project.HostPaths) > 0 {
		if p, ok := project.HostPaths[alias]; ok && strings.TrimSpace(p) != "" {
			return p
		}
		for k, p := range project.HostPaths {
			if strings.EqualFold(strings.TrimSpace(k), alias) && strings.TrimSpace(p) != "" {
				return p
			}
		}
	}

	if cfg != nil {
		for _, hc := range cfg.Hosts {
			if hostConfigMatchesAlias(hc, alias) && strings.TrimSpace(hc.ProjectsRoot) != "" {
				name := strings.TrimSpace(project.Name)
				if name == "" && project.LocalPath != "" {
					name = filepath.Base(project.LocalPath)
				}
				root := strings.TrimRight(strings.TrimSpace(hc.ProjectsRoot), "/")
				if name == "" {
					return root
				}
				return root + "/" + name
			}
		}
	}

	return collapseHome(project.LocalPath)
}

func parseLeaseOutput(stdout []byte, requestedBranch string) (LeaseResult, error) {
	trimmed := strings.TrimSpace(string(stdout))
	if trimmed == "" {
		return LeaseResult{}, fmt.Errorf("empty output from treehouse get")
	}

	if res, ok := parseLeaseJSON(trimmed, requestedBranch); ok {
		return res, nil
	}

	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if res, ok := parseLeaseJSON(line, requestedBranch); ok {
			return res, nil
		}
		return LeaseResult{
			Path:   line,
			Branch: requestedBranch,
		}, nil
	}

	return LeaseResult{}, fmt.Errorf("could not parse worktree path from treehouse output: %q", trimmed)
}

func parseLeaseJSON(raw string, requestedBranch string) (LeaseResult, bool) {
	if !strings.HasPrefix(raw, "{") {
		return LeaseResult{}, false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return LeaseResult{}, false
	}

	path := firstString(obj, "path", "worktree_path", "worktree", "dir")
	slot := firstString(obj, "slot", "name")
	branch := firstString(obj, "branch")

	for _, nestedKey := range []string{"worktree", "lease"} {
		if nested, ok := obj[nestedKey].(map[string]any); ok {
			if path == "" {
				path = firstString(nested, "path", "worktree_path", "dir")
			}
			if slot == "" {
				slot = firstString(nested, "slot", "name")
			}
			if branch == "" {
				branch = firstString(nested, "branch")
			}
		}
	}

	if path == "" {
		return LeaseResult{}, false
	}
	if branch == "" {
		branch = requestedBranch
	}
	return LeaseResult{
		Path:   path,
		Slot:   slot,
		Branch: branch,
	}, true
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func isLocalHost(host string) bool {
	h := strings.TrimSpace(host)
	return h == "" || strings.EqualFold(h, "local")
}

func resolveSSHTarget(host, sshTarget string) string {
	if s := strings.TrimSpace(sshTarget); s != "" {
		return s
	}
	return strings.TrimSpace(host)
}

func hostConfigMatchesAlias(hc config.HostConfig, alias string) bool {
	target := strings.ToLower(strings.TrimSpace(alias))
	if target == "" {
		return false
	}
	for _, candidate := range []string{hc.Alias, hc.ResourceHost, hc.RexHost, hc.SSH} {
		c := strings.ToLower(strings.TrimSpace(candidate))
		if c == "" {
			continue
		}
		if c == target {
			return true
		}
		if shortName(c) == target || c == shortName(target) {
			return true
		}
	}
	return false
}

func shortName(s string) string {
	if idx := strings.Index(s, "."); idx > 0 {
		return s[:idx]
	}
	return s
}

func ExpandHome(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed != "~" && !strings.HasPrefix(trimmed, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(trimmed, "~"))
}

func collapseHome(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanP := filepath.Clean(p)
	cleanH := filepath.Clean(home)
	if cleanP == cleanH {
		return "~"
	}
	prefix := cleanH + string(filepath.Separator)
	if strings.HasPrefix(cleanP, prefix) {
		return "~/" + filepath.ToSlash(strings.TrimPrefix(cleanP, prefix))
	}
	return p
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellQuotePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "~" {
		return "~"
	}
	if strings.HasPrefix(trimmed, "~/") {
		rest := strings.TrimPrefix(trimmed, "~/")
		return "~/" + shellQuote(rest)
	}
	return shellQuote(trimmed)
}

func wrapCmdError(op string, err error, stderr []byte) error {
	msg := strings.TrimSpace(string(stderr))
	if msg != "" {
		return fmt.Errorf("%s failed: %w: %s", op, err, msg)
	}
	return fmt.Errorf("%s failed: %w", op, err)
}
