package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const (
	binaryName      = "dispatch"
	accessWriteMode = 0x2
)

var (
	goBuildDirPattern = regexp.MustCompile(`/go-build[0-9]*/`)
	shellSafePattern  = regexp.MustCompile(`^[0-9A-Za-z_./-]+$`)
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

func (o DetectOptions) env(key string) string {
	if o.Env == nil {
		return ""
	}
	return strings.TrimSpace(o.Env(key))
}

func (o DetectOptions) dirWritable(dir string) bool {
	if o.DirWritable == nil {
		return isDirWritable(dir)
	}
	return o.DirWritable(dir)
}

func (o DetectOptions) pathExists(path string) bool {
	if o.PathExists == nil {
		_, err := os.Stat(path)
		return err == nil
	}
	return o.PathExists(path)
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
			UpdateCommand: scriptInstallCommand("", true),
			Reason:        "could not locate the running binary",
		}
	}

	info := InstallInfo{BinaryPath: filepath.Clean(exePath), ResolvedPath: filepath.Clean(resolved)}
	exeSlash := filepath.ToSlash(info.BinaryPath)
	resSlash := filepath.ToSlash(info.ResolvedPath)
	resDir := filepath.Dir(info.ResolvedPath)

	if isHomebrewInstall(exeSlash, resSlash) {
		info.Method = InstallMethodHomebrew
		info.UpdateCommand = HomebrewUpgradeCmd
		info.Reason = "managed by Homebrew"
		return info
	}
	if goBuildDirPattern.MatchString(resSlash) {
		info.Method = InstallMethodDev
		info.UpdateCommand = scriptInstallCommand("", true)
		info.Reason = "temporary go run build"
		return info
	}

	info.Writable = opts.dirWritable(resDir)
	if opts.pathExists(filepath.Join(resDir, ".git")) {
		info.Method = InstallMethodDev
		info.UpdateCommand = "git pull && make build"
		info.Reason = "local repository build"
		return info
	}
	if filepath.Base(info.ResolvedPath) != binaryName {
		info.Method = InstallMethodUnknown
		info.UpdateCommand = scriptInstallCommand("", true)
		info.Reason = fmt.Sprintf("the running binary is not named %s", binaryName)
		return info
	}
	if isGoBinDir(filepath.Dir(info.BinaryPath), opts) || isGoBinDir(resDir, opts) ||
		isGoModuleInstall(opts.CurrentVersion, opts.ModuleVersion) {
		info.Method = InstallMethodGo
		info.CanSelfUpdate = opts.HasGo && info.Writable
		info.UpdateCommand = goInstallCommand(resDir, opts)
		switch {
		case !opts.HasGo:
			info.Reason = "'go' is not installed on PATH"
		case !info.Writable:
			info.Reason = "Go bin directory is not writable"
		}
		return info
	}

	info.Method = InstallMethodScript
	info.CanSelfUpdate = info.Writable
	targetDir := resDir
	if info.Writable && opts.HomeDir != "" && resDir == filepath.Join(opts.HomeDir, ".local", "bin") {
		targetDir = ""
	}
	info.UpdateCommand = scriptInstallCommand(targetDir, info.Writable)
	if !info.Writable {
		info.Reason = "install directory is not writable"
	}
	return info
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

func goBinDirs(opts DetectOptions) []string {
	var dirs []string
	if gobin := opts.env("GOBIN"); gobin != "" {
		dirs = append(dirs, filepath.Clean(gobin))
	}
	for _, entry := range filepath.SplitList(opts.env("GOPATH")) {
		if entry = strings.TrimSpace(entry); entry != "" {
			dirs = append(dirs, filepath.Join(entry, "bin"))
		}
	}
	if home := strings.TrimSpace(opts.HomeDir); home != "" {
		dirs = append(dirs, filepath.Join(home, "go", "bin"))
	}
	return dirs
}

func isGoBinDir(dir string, opts DetectOptions) bool {
	return slices.Contains(goBinDirs(opts), filepath.Clean(dir))
}

func goInstallCommand(dir string, opts DetectOptions) string {
	command := "go install " + GoInstallPackage
	if dirs := goBinDirs(opts); len(dirs) > 0 && dirs[0] == dir {
		return command
	}
	return "GOBIN=" + shellQuote(dir) + " " + command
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
		shCmd = fmt.Sprintf("DISPATCH_INSTALL_DIR=%s sh", shellQuote(installDir))
	}
	if !writable {
		shCmd = "sudo " + shCmd
	}
	return fmt.Sprintf("curl -fsSL %s | %s", InstallScriptURL, shCmd)
}

func shellQuote(s string) string {
	if shellSafePattern.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isDirWritable(dir string) bool {
	return strings.TrimSpace(dir) != "" && syscall.Access(dir, accessWriteMode) == nil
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
	if r, err := filepath.EvalSymlinks(homeDir); err == nil {
		homeDir = r
	}
	_, goErr := m.runner.LookPath("go")
	return DetectInstallInfo(DetectOptions{
		ExePath:        exePath,
		ResolvedPath:   resolved,
		HomeDir:        homeDir,
		CurrentVersion: currentVersion,
		ModuleVersion:  moduleInstallVersion(),
		Env:            os.Getenv,
		HasGo:          goErr == nil,
	})
}
