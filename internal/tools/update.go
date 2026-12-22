package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

type InstallMethod string

const (
	InstallMethodScript   InstallMethod = "script"
	InstallMethodGo       InstallMethod = "go-install"
	InstallMethodHomebrew InstallMethod = "homebrew"
	InstallMethodDev      InstallMethod = "dev"
	InstallMethodUnknown  InstallMethod = "unknown"

	InstallScriptURL   = "https://raw.githubusercontent.com/" + RepoSlug + "/main/install.sh"
	GoInstallPackage   = "github.com/" + RepoSlug + "/cmd/dispatch@latest"
	HomebrewUpgradeCmd = "brew upgrade dispatch"
	ReleaseURLPrefix   = "https://github.com/" + RepoSlug + "/releases/tag/"
)

type InstallInfo struct {
	Method        InstallMethod `json:"install_method"`
	BinaryPath    string        `json:"binary_path,omitempty"`
	ResolvedPath  string        `json:"resolved_path,omitempty"`
	Writable      bool          `json:"writable"`
	CanSelfUpdate bool          `json:"can_self_update"`
	UpdateCommand string        `json:"update_command,omitempty"`
	Reason        string        `json:"reason,omitempty"`
}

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

type DetectOptions struct {
	ExePath        string
	ResolvedPath   string
	HomeDir        string
	CurrentVersion string
	ModuleVersion  string
	Env            func(string) string
	HasGo          bool
	DirWritable    func(string) bool
	PathExists     func(string) bool
}

func ResolveBuildVersion(version, commit, date string) (string, string, string) {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return version, commit, date
	}
	return resolveBuildVersionFromInfo(version, commit, date, info)
}

func resolveBuildVersionFromInfo(version, commit, date string, info *debug.BuildInfo) (string, string, string) {
	ver := strings.TrimSpace(version)
	com := strings.TrimSpace(commit)
	dt := strings.TrimSpace(date)
	if isPlaceholderVersion(ver) && info.Main.Version != "" && info.Main.Version != "(devel)" {
		ver = info.Main.Version
	}
	var vcsRev, vcsTime string
	var vcsModified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			vcsRev = strings.TrimSpace(s.Value)
		case "vcs.time":
			vcsTime = strings.TrimSpace(s.Value)
		case "vcs.modified":
			vcsModified = strings.EqualFold(strings.TrimSpace(s.Value), "true")
		}
	}
	if (com == "" || com == "none") && vcsRev != "" {
		if len(vcsRev) > 7 {
			vcsRev = vcsRev[:7]
		}
		if vcsModified {
			vcsRev += "-dirty"
		}
		com = vcsRev
	}
	if (dt == "" || dt == "unknown") && vcsTime != "" {
		dt = vcsTime
	}
	return ver, com, dt
}

func isPlaceholderVersion(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "dev", "0.1.0-dev":
		return true
	default:
		return false
	}
}

func currentBuildModuleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return ""
	}
	return strings.TrimSpace(info.Main.Version)
}

func DetectInstallInfo(opts DetectOptions) InstallInfo {
	exePath := strings.TrimSpace(opts.ExePath)
	resolved := strings.TrimSpace(opts.ResolvedPath)
	if resolved == "" {
		resolved = exePath
	}
	if exePath == "" {
		exePath = resolved
	}
	if exePath == "" {
		return InstallInfo{
			Method:        InstallMethodUnknown,
			CanSelfUpdate: true,
			UpdateCommand: scriptInstallCommand("", true),
		}
	}
	cleanExe := filepath.Clean(exePath)
	cleanResolved := filepath.Clean(resolved)
	if strings.HasSuffix(filepath.Base(cleanExe), ".test") {
		return InstallInfo{
			Method:        InstallMethodUnknown,
			BinaryPath:    cleanExe,
			ResolvedPath:  cleanResolved,
			CanSelfUpdate: true,
			UpdateCommand: scriptInstallCommand("", true),
		}
	}

	envFn := opts.Env
	if envFn == nil {
		envFn = func(string) string { return "" }
	}
	writableFn := opts.DirWritable
	if writableFn == nil {
		writableFn = isDirWritable
	}
	existsFn := opts.PathExists
	if existsFn == nil {
		existsFn = func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		}
	}

	exeSlash := filepath.ToSlash(cleanExe)
	resSlash := filepath.ToSlash(cleanResolved)
	resDir := filepath.Dir(cleanResolved)

	if isHomebrewInstall(exeSlash, resSlash) {
		return InstallInfo{
			Method:        InstallMethodHomebrew,
			BinaryPath:    cleanExe,
			ResolvedPath:  cleanResolved,
			Writable:      false,
			CanSelfUpdate: false,
			UpdateCommand: HomebrewUpgradeCmd,
			Reason:        "managed by Homebrew",
		}
	}

	if isGoBinDir(filepath.Dir(cleanExe), opts.HomeDir, envFn) ||
		isGoBinDir(resDir, opts.HomeDir, envFn) ||
		isGoModuleInstall(opts.CurrentVersion, opts.ModuleVersion) {
		writable := writableFn(resDir)
		canSelf := opts.HasGo && writable
		reason := ""
		switch {
		case !opts.HasGo:
			reason = "'go' is not installed on PATH"
		case !writable:
			reason = "Go bin directory is not writable"
		}
		return InstallInfo{
			Method:        InstallMethodGo,
			BinaryPath:    cleanExe,
			ResolvedPath:  cleanResolved,
			Writable:      writable,
			CanSelfUpdate: canSelf,
			UpdateCommand: "go install " + GoInstallPackage,
			Reason:        reason,
		}
	}

	if strings.Contains(resSlash, "/go-build") {
		return InstallInfo{
			Method:        InstallMethodDev,
			BinaryPath:    cleanExe,
			ResolvedPath:  cleanResolved,
			Writable:      false,
			CanSelfUpdate: false,
			UpdateCommand: scriptInstallCommand("", true),
			Reason:        "temporary go run build",
		}
	}

	if existsFn(filepath.Join(resDir, ".git")) {
		return InstallInfo{
			Method:        InstallMethodDev,
			BinaryPath:    cleanExe,
			ResolvedPath:  cleanResolved,
			Writable:      writableFn(resDir),
			CanSelfUpdate: false,
			UpdateCommand: "git pull && make build",
			Reason:        "local repository build",
		}
	}

	writable := writableFn(resDir)
	defaultDir := ""
	if strings.TrimSpace(opts.HomeDir) != "" {
		defaultDir = filepath.Clean(filepath.Join(opts.HomeDir, ".local", "bin"))
	}
	targetDir := ""
	if defaultDir == "" || resDir != defaultDir {
		targetDir = resDir
	}
	reason := ""
	if !writable {
		reason = "install directory is not writable"
	}
	return InstallInfo{
		Method:        InstallMethodScript,
		BinaryPath:    cleanExe,
		ResolvedPath:  cleanResolved,
		Writable:      writable,
		CanSelfUpdate: writable,
		UpdateCommand: scriptInstallCommand(targetDir, writable),
		Reason:        reason,
	}
}

func isHomebrewInstall(exeSlash, resSlash string) bool {
	lowerExe := strings.ToLower(exeSlash)
	lowerRes := strings.ToLower(resSlash)
	for _, needle := range []string{
		"/cellar/dispatch/",
		"/caskroom/dispatch/",
		"/homebrew/opt/dispatch/",
		"/.linuxbrew/opt/dispatch/",
	} {
		if strings.Contains(lowerRes, needle) || strings.Contains(lowerExe, needle) {
			return true
		}
	}
	if strings.HasPrefix(lowerExe, "/opt/homebrew/bin/") || strings.HasPrefix(lowerExe, "/home/linuxbrew/.linuxbrew/bin/") {
		if strings.Contains(lowerRes, "/cellar/") || strings.Contains(lowerRes, "/homebrew/") || strings.Contains(lowerRes, "/.linuxbrew/") {
			return true
		}
	}
	return false
}

func isGoBinDir(dir, homeDir string, envFn func(string) string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	cleanDir := filepath.Clean(dir)
	if gobin := strings.TrimSpace(envFn("GOBIN")); gobin != "" {
		if cleanDir == filepath.Clean(gobin) {
			return true
		}
	}
	if gopath := strings.TrimSpace(envFn("GOPATH")); gopath != "" {
		for _, entry := range filepath.SplitList(gopath) {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			if cleanDir == filepath.Clean(filepath.Join(entry, "bin")) {
				return true
			}
		}
	}
	if strings.TrimSpace(homeDir) != "" {
		if cleanDir == filepath.Clean(filepath.Join(homeDir, "go", "bin")) {
			return true
		}
	}
	return false
}

func isGoModuleInstall(currentVersion, moduleVersion string) bool {
	mv := strings.TrimSpace(moduleVersion)
	if mv == "" || mv == "(devel)" {
		return false
	}
	cv := strings.TrimSpace(currentVersion)
	return cv == "" || normalizeVersion(cv) == normalizeVersion(mv)
}

func scriptInstallCommand(installDir string, writable bool) string {
	shCmd := "sh"
	if installDir != "" {
		shCmd = fmt.Sprintf("DISPATCH_INSTALL_DIR=%s sh", shellQuoteSingle(installDir))
	}
	if !writable {
		shCmd = "sudo " + shCmd
	}
	return fmt.Sprintf("curl -fsSL %s | %s", InstallScriptURL, shCmd)
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".dispatch-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (m *Manager) SetDetectOptionsFn(fn func(currentVersion string) DetectOptions) {
	m.detectOptsFn = fn
}

func (m *Manager) DetectInstall(currentVersion string) InstallInfo {
	if m.detectOptsFn != nil {
		return DetectInstallInfo(m.detectOptsFn(currentVersion))
	}
	exePath, _ := os.Executable()
	resolved := exePath
	if exePath != "" {
		if r, err := filepath.EvalSymlinks(exePath); err == nil {
			resolved = r
		}
	}
	homeDir, _ := os.UserHomeDir()
	_, goErr := m.runner.LookPath("go")
	return DetectInstallInfo(DetectOptions{
		ExePath:        exePath,
		ResolvedPath:   resolved,
		HomeDir:        homeDir,
		CurrentVersion: currentVersion,
		ModuleVersion:  currentBuildModuleVersion(),
		Env:            os.Getenv,
		HasGo:          goErr == nil,
		DirWritable:    isDirWritable,
	})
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
		return res, nil
	}

	if !opts.Force && latest != "" && !res.UpdateAvail && !IsDevVersion(res.CurrentVersion) {
		res.Output = fmt.Sprintf("dispatch %s is already up to date", res.CurrentVersion)
		return res, nil
	}

	switch info.Method {
	case InstallMethodHomebrew:
		res.Output = fmt.Sprintf("dispatch is managed by Homebrew; run '%s' to update", info.UpdateCommand)
		return res, nil

	case InstallMethodDev:
		res.Output = fmt.Sprintf("dispatch is a local build (%s); run '%s' to update", info.Reason, info.UpdateCommand)
		return res, nil

	case InstallMethodGo:
		if !info.CanSelfUpdate {
			res.Output = fmt.Sprintf("cannot run go install automatically (%s); run '%s'", info.Reason, info.UpdateCommand)
			return res, nil
		}
		stdout, stderr, goErr := m.runner.Run(ctx, "", "go", "install", "-v", GoInstallPackage)
		if goErr != nil {
			return res, fmt.Errorf("go install update failed: %s", compactError(stderr, goErr))
		}
		res.Updated = true
		res.Method = "go-install"
		res.Output = compactOutput(stdout, stderr)
		return res, nil

	case InstallMethodScript:
		if !info.CanSelfUpdate {
			res.Output = fmt.Sprintf("install directory is not writable; run '%s'", info.UpdateCommand)
			return res, nil
		}
		if latest == "" {
			return res, fmt.Errorf("could not resolve latest release; run '%s' manually", info.UpdateCommand)
		}
		targetDir := filepath.Dir(info.ResolvedPath)
		scriptCmd := buildReleaseInstallerCmd(latest, targetDir)
		stdout, stderr, err := m.runner.Run(ctx, "", "sh", "-c", scriptCmd)
		if err != nil {
			return res, fmt.Errorf("release installer failed: %s", compactError(stderr, err))
		}
		res.Updated = true
		res.Method = "release-installer"
		res.Output = compactOutput(stdout, stderr)
		return res, nil

	default:
		if latest != "" {
			scriptCmd := buildReleaseInstallerCmd(latest, "")
			stdout, stderr, err := m.runner.Run(ctx, "", "sh", "-c", scriptCmd)
			if err == nil {
				res.Updated = true
				res.Method = "release-installer"
				res.Output = compactOutput(stdout, stderr)
				return res, nil
			}
		}
		if _, err := m.runner.LookPath("go"); err == nil {
			stdout, stderr, goErr := m.runner.Run(ctx, "", "go", "install", "-v", GoInstallPackage)
			if goErr != nil {
				return res, fmt.Errorf("go install update failed: %s", compactError(stderr, goErr))
			}
			res.Updated = true
			res.Method = "go-install"
			res.Output = compactOutput(stdout, stderr)
			return res, nil
		}
		return res, fmt.Errorf("could not download release and 'go' is not installed on PATH")
	}
}

func buildReleaseInstallerCmd(tag, installDir string) string {
	envParts := []string{}
	if strings.TrimSpace(installDir) != "" {
		envParts = append(envParts, "DISPATCH_INSTALL_DIR="+shellQuoteSingle(installDir))
	}
	envParts = append(envParts, "DISPATCH_VERSION="+tag)
	return fmt.Sprintf("curl -fsSL %s | %s sh", InstallScriptURL, strings.Join(envParts, " "))
}

func (m *Manager) FetchLatestRelease(ctx context.Context) (string, string) {
	if _, err := m.runner.LookPath("gh"); err == nil {
		out, _, err := m.runner.Run(ctx, "", "gh", "api", fmt.Sprintf("repos/%s/releases/latest", RepoSlug), "--jq", ".tag_name")
		if err == nil {
			tag := strings.TrimSpace(string(out))
			if IsValidReleaseTag(tag) {
				return tag, ReleaseURLPrefix + tag
			}
		}
	}
	out, _, err := m.runner.Run(ctx, "", "curl", "-fsSL", fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", RepoSlug))
	if err == nil {
		var payload struct {
			TagName string `json:"tag_name"`
			HTMLURL string `json:"html_url"`
		}
		if json.Unmarshal(out, &payload) == nil {
			tag := strings.TrimSpace(payload.TagName)
			if IsValidReleaseTag(tag) {
				url := strings.TrimSpace(payload.HTMLURL)
				if url == "" {
					url = ReleaseURLPrefix + tag
				}
				return tag, url
			}
		}
	}
	out, _, err = m.runner.Run(ctx, "", "curl", "-fsSI", "-o", "/dev/null", "-w", "%{redirect_url}", fmt.Sprintf("https://github.com/%s/releases/latest", RepoSlug))
	if err == nil {
		if tag := parseTagFromReleaseURL(string(out)); IsValidReleaseTag(tag) {
			return tag, ReleaseURLPrefix + tag
		}
	}
	return "", ""
}

func parseTagFromReleaseURL(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	idx := strings.LastIndex(u, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	tag := u[idx+len("/releases/tag/"):]
	if cut, _, ok := strings.Cut(tag, "?"); ok {
		tag = cut
	}
	if cut, _, ok := strings.Cut(tag, "#"); ok {
		tag = cut
	}
	return strings.Trim(tag, "/")
}
