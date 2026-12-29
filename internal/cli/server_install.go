package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	remoteStepTimeout   = 2 * time.Minute
	remoteUploadTimeout = 15 * time.Minute
	stagedName          = ".dispatch.new"
)

type remoteMachine struct {
	app    *app
	alias  string
	target string
	home   string
	goos   string
	goarch string
}

func shellWord(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'"
}

func (m *remoteMachine) ssh(ctx context.Context, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteStepTimeout)
	defer cancel()
	stdout, stderr, err := m.app.runner.Run(ctx, "", "ssh", append(m.sshOptions(), "sh -c "+shellWord(script))...)
	if err != nil {
		return string(stdout), remoteFailure(stdout, stderr, err)
	}
	return string(stdout), nil
}

func (m *remoteMachine) sshOptions() []string {
	return []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "--", m.target}
}

func remoteFailure(stdout, stderr []byte, err error) error {
	var reported struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(stdout, &reported) == nil && reported.Error != "" {
		return errors.New(reported.Error)
	}
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return errors.New(msg)
	}
	return err
}

func (a *app) reachMachine(ctx context.Context, alias, target string) (*remoteMachine, error) {
	m := &remoteMachine{app: a, alias: alias, target: target}
	out, err := m.ssh(ctx, `printf 'dispatch-probe %s %s %s\n' "$(uname -s)" "$(uname -m)" "$HOME"`)
	if err != nil {
		return nil, fmt.Errorf("cannot reach %s over ssh: %w", target, err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if probe, ok := strings.CutPrefix(line, "dispatch-probe "); ok {
			fields := strings.SplitN(strings.TrimSpace(probe), " ", 3)
			if len(fields) == 3 && path.IsAbs(fields[2]) {
				m.goos, m.goarch, m.home = strings.ToLower(fields[0]), goArch(fields[1]), fields[2]
			}
		}
	}
	if (m.goos != "darwin" && m.goos != "linux") || m.goarch == "" {
		return nil, fmt.Errorf("%s is not a supported machine (macOS or Linux on amd64 or arm64)", alias)
	}
	return m, nil
}

func goArch(machine string) string {
	switch machine {
	case "x86_64", "amd64":
		return "amd64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return ""
	}
}

func (a *app) binaryFor(ctx context.Context, m *remoteMachine, dir string) (string, error) {
	if m.goos == runtime.GOOS && m.goarch == runtime.GOARCH {
		return os.Executable()
	}
	if tools.IsDevVersion(a.opts.Version) {
		return "", fmt.Errorf("this is a development build for %s/%s and %s is %s/%s; use a released version", runtime.GOOS, runtime.GOARCH, m.alias, m.goos, m.goarch)
	}
	return a.tools.DownloadBinary(ctx, a.opts.Version, m.goos, m.goarch, dir)
}

func (m *remoteMachine) binDir() string {
	return path.Join(m.home, ".local", "bin")
}

func (m *remoteMachine) upload(ctx context.Context, binary string) error {
	staged := path.Join(m.binDir(), stagedName)
	script := "mkdir -p " + shellWord(m.binDir()) + " && cat > " + shellWord(staged) + " && chmod 755 " + shellWord(staged)
	ctx, cancel := context.WithTimeout(ctx, remoteUploadTimeout)
	defer cancel()
	args := append([]string{"-c", `file=$1; shift; exec ssh "$@" < "$file"`, "sh", binary}, m.sshOptions()...)
	stdout, stderr, err := m.app.runner.Run(ctx, "", "sh", append(args, "sh -c "+shellWord(script))...)
	if err != nil {
		return fmt.Errorf("copy dispatch to %s: %w", m.alias, remoteFailure(stdout, stderr, err))
	}
	return nil
}

func (m *remoteMachine) join(ctx context.Context, binary, master string, check bool) (joinReport, error) {
	script := shellWord(path.Join(m.binDir(), binary)) + " server join --json --master " + shellWord(master)
	if check {
		script += " --check"
	}
	var report joinReport
	out, err := m.ssh(ctx, script)
	if err != nil {
		return report, err
	}
	if at := strings.Index(out, "{"); at >= 0 {
		out = out[at:]
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		return report, fmt.Errorf("unexpected answer from %s: %w", m.alias, err)
	}
	return report, nil
}

func (a *app) installServer(ctx context.Context, m *remoteMachine, step func(string)) (joinReport, error) {
	master, err := a.cfg.MasterID()
	if err != nil {
		return joinReport{}, err
	}
	dir, err := os.MkdirTemp("", "dispatch-server-")
	if err != nil {
		return joinReport{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	step("Copying dispatch " + a.opts.Version + " to " + m.alias)
	binary, err := a.binaryFor(ctx, m, dir)
	if err != nil {
		return joinReport{}, err
	}
	if err := m.upload(ctx, binary); err != nil {
		return joinReport{}, err
	}
	staged := shellWord(path.Join(m.binDir(), stagedName))
	step("Checking " + m.alias)
	report, err := m.join(ctx, stagedName, master, true)
	if err == nil && len(report.Problems) > 0 {
		err = fmt.Errorf("%s is not ready: %s", m.alias, strings.Join(report.Problems, "; "))
	}
	if err != nil {
		_, _ = m.ssh(ctx, "rm -f "+staged)
		return report, err
	}
	step("Starting the service on " + m.alias)
	if _, err := m.ssh(ctx, "mv -f "+staged+" "+shellWord(path.Join(m.binDir(), "dispatch"))); err != nil {
		return report, fmt.Errorf("replace dispatch on %s: %w", m.alias, err)
	}
	report, err = m.join(ctx, "dispatch", master, false)
	if err == nil && len(report.Problems) > 0 {
		err = fmt.Errorf("%s is not ready: %s", m.alias, strings.Join(report.Problems, "; "))
	}
	return report, err
}

func (a *app) saveServer(ctx context.Context, name, target, socket string) (config.HostConfig, error) {
	hc, known := a.hosts.Find(name)
	if !known {
		_, rexHost := a.hosts.ResolveSSHTarget(ctx, name)
		hc = config.HostConfig{Alias: name, Transport: "rex", RexHost: rexHost, ResourceHost: target}
	}
	if hc.SSH == "" {
		hc.SSH = target
	}
	hc.Server, hc.Socket = true, socket
	err := a.cfg.Update(func(c *config.Config) {
		for i := range c.Hosts {
			if c.Hosts[i].Alias == hc.Alias {
				c.Hosts[i] = hc
				return
			}
		}
		c.Hosts = append(c.Hosts, hc)
	})
	return hc, err
}
