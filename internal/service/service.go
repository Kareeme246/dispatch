package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

const (
	launchdLabel = "io.github.kareeme246.dispatch"
	systemdUnit  = "dispatch.service"
	pathMarker   = "dispatch-path:"
	pathTimeout  = 15 * time.Second
)

type Service struct {
	Runner  execx.Runner
	OS      string
	Home    string
	UID     int
	Binary  string
	BaseDir string
	Path    string
}

func LoginPath(ctx context.Context, runner execx.Runner, home, shell string) string {
	parts := []string{filepath.Join(home, ".local", "bin")}
	if shell != "" {
		for _, flags := range []string{"-ilc", "-lc"} {
			if found := shellPath(ctx, runner, shell, flags); found != "" {
				parts = append(parts, filepath.SplitList(found)...)
				break
			}
		}
	}
	parts = append(parts, filepath.Join(home, "go", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	var unique []string
	for _, dir := range parts {
		if filepath.IsAbs(dir) && !slices.Contains(unique, dir) {
			unique = append(unique, dir)
		}
	}
	return strings.Join(unique, string(os.PathListSeparator))
}

func shellPath(ctx context.Context, runner execx.Runner, shell, flags string) string {
	ctx, cancel := context.WithTimeout(ctx, pathTimeout)
	defer cancel()
	out, _, err := runner.Run(ctx, "", shell, flags, "echo \""+pathMarker+"$PATH\"")
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if _, found, ok := strings.Cut(line, pathMarker); ok {
			return strings.TrimSpace(found)
		}
	}
	return ""
}

func (s Service) file() (path string, content []byte, err error) {
	switch s.OS {
	case "darwin":
		return filepath.Join(s.Home, "Library", "LaunchAgents", launchdLabel+".plist"), s.plist(), nil
	case "linux":
		return filepath.Join(s.Home, ".config", "systemd", "user", systemdUnit), s.unit(), nil
	default:
		return "", nil, fmt.Errorf("no service support for %s", s.OS)
	}
}

func (s Service) plist() []byte {
	text := func(v string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(v))
		return "<string>" + b.String() + "</string>"
	}
	log := filepath.Join(s.BaseDir, "service.log")
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>` + text(launchdLabel) + `
	<key>ProgramArguments</key>
	<array>` + text(s.Binary) + "<string>daemon</string><string>start</string><string>--foreground</string>" + `</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>` + text(s.Path) + `
		<key>DISPATCH_HOME</key>` + text(s.BaseDir) + `
	</dict>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>AbandonProcessGroup</key><true/>
	<key>LimitLoadToSessionType</key>
	<array><string>Aqua</string><string>Background</string></array>
	<key>StandardOutPath</key>` + text(log) + `
	<key>StandardErrorPath</key>` + text(log) + `
</dict>
</plist>
`)
}

func (s Service) unit() []byte {
	return []byte(`[Unit]
Description=Dispatch server

[Service]
ExecStart=` + systemdQuote(s.Binary) + ` daemon start --foreground
Environment=` + systemdQuote("PATH="+s.Path) + `
Environment=` + systemdQuote("DISPATCH_HOME="+s.BaseDir) + `
Restart=on-failure
RestartSec=5
KillMode=process

[Install]
WantedBy=default.target
`)
}

func systemdQuote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(v) + `"`
}

func (s Service) Stop(ctx context.Context) error {
	path, _, err := s.file()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if s.OS == "darwin" {
		for _, domain := range s.domains() {
			_, _, _ = s.Runner.Run(ctx, "", "launchctl", "bootout", domain+"/"+launchdLabel)
		}
		return nil
	}
	return s.systemctl(ctx, "stop", systemdUnit)
}

func (s Service) Start(ctx context.Context) (warnings []string, err error) {
	path, content, err := s.file()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return nil, err
	}
	if s.OS == "darwin" {
		return nil, s.bootstrap(ctx, path)
	}
	if err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return nil, err
	}
	if err := s.systemctl(ctx, "enable", systemdUnit); err != nil {
		return nil, err
	}
	if err := s.systemctl(ctx, "restart", systemdUnit); err != nil {
		return nil, err
	}
	if _, stderr, err := s.Runner.Run(ctx, "", "loginctl", "enable-linger"); err != nil {
		warnings = append(warnings, "the service stops when you log out: loginctl enable-linger failed: "+detail(stderr, err))
	}
	return warnings, nil
}

func (s Service) Uninstall(ctx context.Context) error {
	if err := s.Stop(ctx); err != nil {
		return err
	}
	path, _, err := s.file()
	if err != nil {
		return err
	}
	if s.OS == "linux" {
		_ = s.systemctl(ctx, "disable", systemdUnit)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s Service) domains() []string {
	uid := strconv.Itoa(s.UID)
	return []string{"gui/" + uid, "user/" + uid}
}

func (s Service) bootstrap(ctx context.Context, path string) error {
	var failures []string
	for _, domain := range s.domains() {
		_, stderr, err := s.Runner.Run(ctx, "", "launchctl", "bootstrap", domain, path)
		if err == nil {
			return nil
		}
		failures = append(failures, domain+": "+detail(stderr, err))
	}
	return fmt.Errorf("start the launchd service: %s", strings.Join(failures, "; "))
}

func (s Service) systemctl(ctx context.Context, args ...string) error {
	full := append([]string{"XDG_RUNTIME_DIR=/run/user/" + strconv.Itoa(s.UID), "systemctl", "--user"}, args...)
	if _, stderr, err := s.Runner.Run(ctx, "", "env", full...); err != nil {
		return fmt.Errorf("systemctl --user %s: %s", strings.Join(args, " "), detail(stderr, err))
	}
	return nil
}

func detail(stderr []byte, err error) string {
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return msg
	}
	return err.Error()
}
