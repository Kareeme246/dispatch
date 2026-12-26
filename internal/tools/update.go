package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

var errReleaseUnresolved = errors.New("could not resolve the latest dispatch release")

type InstallMethod string

const (
	InstallMethodScript   InstallMethod = "script"
	InstallMethodGo       InstallMethod = "go-install"
	InstallMethodHomebrew InstallMethod = "homebrew"
	InstallMethodDev      InstallMethod = "dev"
	InstallMethodUnknown  InstallMethod = "unknown"

	InstallScriptURL   = "https://raw.githubusercontent.com/" + RepoSlug + "/main/install.sh"
	goInstallModule    = "github.com/" + RepoSlug + "/cmd/dispatch"
	GoInstallPackage   = goInstallModule + "@latest"
	HomebrewUpgradeCmd = "brew upgrade dispatch"
	ReleaseURLPrefix   = "https://github.com/" + RepoSlug + "/releases/tag/"
)

type UpdateNotice struct {
	CurrentVersion string        `json:"current_version"`
	LatestVersion  string        `json:"latest_version"`
	ReleaseURL     string        `json:"release_url,omitempty"`
	UpdateAvail    bool          `json:"update_available"`
	InstallMethod  InstallMethod `json:"install_method,omitempty"`
	CanSelfUpdate  bool          `json:"can_self_update"`
	UpdateCommand  string        `json:"update_command,omitempty"`
	CheckedAt      time.Time     `json:"checked_at,omitempty"`
}

type SelfUpdateOptions struct {
	CurrentVersion string
	CheckOnly      bool
	Force          bool
	CachePath      string
}

func (m *Manager) SelfUpdate(ctx context.Context, currentVersion string, checkOnly bool) (SelfUpdateResult, error) {
	return m.SelfUpdateWithOptions(ctx, SelfUpdateOptions{
		CurrentVersion: currentVersion,
		CheckOnly:      checkOnly,
	})
}

func (m *Manager) SelfUpdateWithOptions(ctx context.Context, opts SelfUpdateOptions) (SelfUpdateResult, error) {
	current := strings.TrimSpace(opts.CurrentVersion)
	info := m.DetectInstall(current)
	res := SelfUpdateResult{
		CurrentVersion: current,
		InstallMethod:  info.Method,
		CanSelfUpdate:  info.CanSelfUpdate,
		UpdateCommand:  info.UpdateCommand,
		BinaryPath:     info.BinaryPath,
	}

	latest, releaseURL := m.FetchLatestRelease(ctx)
	res.LatestVersion = latest
	res.ReleaseURL = releaseURL
	if latest != "" && IsNewerVersion(res.CurrentVersion, latest) {
		res.UpdateAvail = true
	}
	if opts.CachePath != "" && latest != "" {
		_ = WriteUpdateCache(opts.CachePath, UpdateCache{
			CheckedAt:     time.Now().UTC(),
			LatestVersion: latest,
			ReleaseURL:    releaseURL,
		})
	}
	if opts.CheckOnly {
		if latest == "" {
			return res, errReleaseUnresolved
		}
		if !IsComparableVersion(current) {
			res.Output = fmt.Sprintf("this build (%s) has no release version to compare with %s", current, latest)
		}
		return res, nil
	}

	if !opts.Force && latest != "" && !res.UpdateAvail && !IsDevVersion(res.CurrentVersion) {
		res.Output = fmt.Sprintf("dispatch %s is already up to date", res.CurrentVersion)
		return res, nil
	}

	if !info.CanSelfUpdate {
		res.Output = fmt.Sprintf("cannot update automatically (%s); run '%s' to update", info.Reason, info.UpdateCommand)
		return res, nil
	}

	targetDir := filepath.Dir(info.ResolvedPath)
	var output string
	var err error
	if info.Method == InstallMethodGo {
		res.Method = "go-install"
		output, err = m.runGoInstall(ctx, latest, targetDir)
	} else {
		res.Method = "release-installer"
		output, err = m.runReleaseInstaller(ctx, latest, targetDir)
	}
	if err != nil {
		return res, err
	}
	res.Updated = true
	res.Output = output
	return res, nil
}

func (m *Manager) runGoInstall(ctx context.Context, tag, targetDir string) (string, error) {
	pkg := GoInstallPackage
	if strings.HasPrefix(tag, "v") {
		pkg = goInstallModule + "@" + tag
	}
	stdout, stderr, err := m.runner.Run(ctx, "", "env", "GOBIN="+targetDir, "go", "install", "-v", pkg)
	if err != nil {
		return "", fmt.Errorf("go install update failed: %s", compactError(stderr, err))
	}
	return compactOutput(stdout, stderr), nil
}

func (m *Manager) runReleaseInstaller(ctx context.Context, tag, targetDir string) (string, error) {
	if tag == "" {
		return "", errReleaseUnresolved
	}
	script, stderr, err := m.runner.Run(ctx, "", "curl", "-fsSL", InstallScriptURL)
	if err != nil {
		return "", fmt.Errorf("download release installer: %s", compactError(stderr, err))
	}
	if !strings.HasPrefix(string(script), "#!") {
		return "", fmt.Errorf("download release installer: %s did not return a shell script", InstallScriptURL)
	}
	stdout, stderr, err := m.runner.Run(ctx, "", "env", "DISPATCH_INSTALL_DIR="+targetDir, "DISPATCH_VERSION="+tag, "sh", "-c", string(script))
	if err != nil {
		return "", fmt.Errorf("release installer failed: %s", compactError(stderr, err))
	}
	return compactOutput(stdout, stderr), nil
}
