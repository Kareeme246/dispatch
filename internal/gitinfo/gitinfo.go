package gitinfo

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
)

type RepoInfo struct {
	RootPath  string
	Name      string
	RemoteURL string
	Host      string
	Owner     string
	Repo      string
}

func Inspect(ctx context.Context, runner execx.Runner, dir string) (RepoInfo, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return RepoInfo{}, err
	}
	rootOut, _, err := runner.Run(ctx, absDir, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return RepoInfo{}, fmt.Errorf("directory %s is not a git repository: %w", absDir, err)
	}
	root := strings.TrimSpace(string(rootOut))
	if root == "" {
		root = absDir
	}
	remoteOut, _, err := runner.Run(ctx, root, "git", "remote", "get-url", "origin")
	remoteURL := ""
	if err == nil {
		remoteURL = strings.TrimSpace(string(remoteOut))
	}
	host, owner, repo := ParseRemoteURL(remoteURL)
	name := filepath.Base(root)
	if repo != "" {
		name = repo
	}
	return RepoInfo{
		RootPath:  root,
		Name:      name,
		RemoteURL: remoteURL,
		Host:      host,
		Owner:     owner,
		Repo:      repo,
	}, nil
}

func ParseRemoteURL(raw string) (host string, owner string, repo string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ""
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", "", ""
		}
		host = u.Hostname()
		owner, repo = splitOwnerRepo(u.Path)
		return host, owner, repo
	}
	if atIdx := strings.Index(raw, "@"); atIdx >= 0 {
		rest := raw[atIdx+1:]
		if colonIdx := strings.Index(rest, ":"); colonIdx > 0 {
			host = rest[:colonIdx]
			owner, repo = splitOwnerRepo(rest[colonIdx+1:])
			return host, owner, repo
		}
	}
	if colonIdx := strings.Index(raw, ":"); colonIdx > 0 && !strings.HasPrefix(raw, "/") {
		host = raw[:colonIdx]
		owner, repo = splitOwnerRepo(raw[colonIdx+1:])
		return host, owner, repo
	}
	return "", "", ""
}

func splitOwnerRepo(path string) (string, string) {
	clean := strings.Trim(path, "/")
	clean = strings.TrimSuffix(clean, ".git")
	parts := strings.Split(clean, "/")
	if len(parts) < 2 {
		return "", ""
	}
	owner := parts[len(parts)-2]
	repo := parts[len(parts)-1]
	return owner, repo
}
