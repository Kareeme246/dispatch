package worktree

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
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

func (m *Manager) Acquire(ctx context.Context, repoPath string, branch string, leaseHolder string) (LeaseResult, error) {
	branch = strings.TrimSpace(branch)
	leaseHolder = strings.TrimSpace(leaseHolder)
	useBranch := branch != ""
	useLeaseHolder := leaseHolder != ""
	needsCheckout := false

	for {
		args := []string{"get", "--lease", "--json"}
		if useBranch {
			args = append(args, "-b", branch)
		}
		if useLeaseHolder {
			args = append(args, "--lease-holder", leaseHolder)
		}
		stdout, stderr, err := m.runner.Run(ctx, repoPath, m.binary, args...)
		if err == nil {
			res, perr := parseLeaseOutput(stdout, branch)
			if perr != nil {
				return LeaseResult{}, perr
			}
			if needsCheckout && branch != "" {
				if _, stderr, err := m.runner.Run(ctx, "", "git", "-C", res.Path, "checkout", "-B", branch); err != nil {
					return LeaseResult{}, wrapCmdError("git checkout", err, stderr)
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
		return LeaseResult{}, wrapCmdError("treehouse get", err, stderr)
	}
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

func (m *Manager) Return(ctx context.Context, repoPath string, worktreePath string) error {
	return m.returnWorktree(ctx, repoPath, worktreePath, false)
}

func (m *Manager) ReturnForce(ctx context.Context, repoPath string, worktreePath string) error {
	return m.returnWorktree(ctx, repoPath, worktreePath, true)
}

func resolvedPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func (m *Manager) FindByBranch(ctx context.Context, repoPath, branch string) (string, error) {
	repoPath = strings.TrimSpace(repoPath)
	branch = strings.TrimSpace(branch)
	if repoPath == "" || branch == "" {
		return "", nil
	}
	stdout, stderr, err := m.runner.Run(ctx, "", "git", "-C", repoPath, "worktree", "list", "--porcelain")
	if err != nil {
		return "", wrapCmdError("git worktree list", err, stderr)
	}
	wantRef := "refs/heads/" + branch
	cleanRepo := resolvedPath(repoPath)
	var currentPath string
	var currentRef string
	var prunable bool
	match := func() string {
		if !prunable && currentPath != "" && currentRef == wantRef && resolvedPath(currentPath) != cleanRepo {
			return currentPath
		}
		return ""
	}
	for line := range strings.SplitSeq(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			if found := match(); found != "" {
				return found, nil
			}
			currentPath, currentRef, prunable = "", "", false
		case strings.HasPrefix(line, "worktree "):
			currentPath = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "branch "):
			currentRef = strings.TrimSpace(strings.TrimPrefix(line, "branch "))
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			prunable = true
		}
	}
	return match(), nil
}

func (m *Manager) returnWorktree(ctx context.Context, repoPath string, worktreePath string, force bool) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return fmt.Errorf("worktree path is required")
	}
	args := []string{"return", wt}
	if force {
		args = []string{"return", "--force", wt}
	}
	if _, stderr, err := m.runner.Run(ctx, repoPath, m.binary, args...); err != nil {
		return wrapCmdError("treehouse return", err, stderr)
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

func DescribeKeepReason(kind, reason string) string {
	if reason == UninspectableReason {
		return "could not inspect " + kind
	}
	return kind + " has " + reason
}

func (m *Manager) Inspect(ctx context.Context, worktreePath string, deliveredHead string) (Status, error) {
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
		shellQuote(wt), delivered,
	)
	stdout, stderr, err := m.runner.Run(ctx, "", "sh", "-c", script)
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

func wrapCmdError(op string, err error, stderr []byte) error {
	msg := strings.TrimSpace(string(stderr))
	if msg != "" {
		return fmt.Errorf("%s failed: %w: %s", op, err, msg)
	}
	return fmt.Errorf("%s failed: %w", op, err)
}
