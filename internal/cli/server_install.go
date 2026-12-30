package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	remoteStepTimeout   = 2 * time.Minute
	remoteUploadTimeout = 15 * time.Minute
	remoteCleanTimeout  = 15 * time.Second
	remoteSwapTimeout   = 5 * time.Minute
	stagedPrefix        = ".dispatch.new"
	staleStagedMinutes  = 24 * 60
)

type remoteMachine struct {
	app     *app
	alias   string
	rexHost string
	home    string
	goos    string
	goarch  string
	tmpDir  string
	staged  string
	stepSeq int
}

func shellWord(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'"
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (m *remoteMachine) runRex(ctx context.Context, timeout time.Duration, args ...string) ([]byte, []byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{"-S", m.rexHost}, args...)
	if er, ok := m.app.runner.(execx.EnvRunner); ok {
		return er.RunWithoutEnv(runCtx, "", link.RexAmbientEnv, "rex", full...)
	}
	return m.app.runner.Run(runCtx, "", "rex", full...)
}

func (m *remoteMachine) closeBlock(ctx context.Context, blockID string) {
	if blockID == "" {
		return
	}
	_, _, _ = m.runRex(context.WithoutCancel(ctx), remoteCleanTimeout, "block", "close", blockID)
}

func parseBlockID(stdout []byte) string {
	for line := range strings.SplitSeq(string(stdout), "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "block:") {
			return trimmed
		}
	}
	return ""
}

func (m *remoteMachine) exec(ctx context.Context, script string) (string, error) {
	m.stepSeq++
	rdir := fmt.Sprintf("%s/s%d", m.tmpDir, m.stepSeq)
	wrapped := "d=" + shellWord(rdir) + `; umask 077; mkdir -p "$d"; sh -c ` + shellWord(script) + ` >"$d/out" 2>"$d/err"`
	runOut, runErrBytes, runErr := m.runRex(ctx, remoteStepTimeout, "run", "-s", link.DispatchSession, "--wait", "--focus=false", "--", "sh", "-c", wrapped)
	if blockID := parseBlockID(runOut); blockID != "" {
		defer m.closeBlock(ctx, blockID)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	localDir, mkErr := os.MkdirTemp("", "dispatch-rex-out-")
	if mkErr != nil {
		if runErr != nil {
			return "", remoteFailure(runOut, runErrBytes, runErr)
		}
		return "", mkErr
	}
	defer func() { _ = os.RemoveAll(localDir) }()

	_, cpErrBytes, cpErr := m.runRex(ctx, remoteStepTimeout, "cp", "-r", "-s", link.DispatchSession, ":"+rdir, localDir)
	if cpErr != nil {
		if runErr != nil {
			return "", remoteFailure(runOut, runErrBytes, runErr)
		}
		return "", fmt.Errorf("read command output from %s: %w", m.alias, remoteFailure(nil, cpErrBytes, cpErr))
	}
	stdout := readCopiedFile(localDir, path.Base(rdir), "out")
	stderr := readCopiedFile(localDir, path.Base(rdir), "err")
	if runErr != nil {
		if len(stdout) == 0 && len(stderr) == 0 {
			return "", remoteFailure(runOut, runErrBytes, runErr)
		}
		return string(stdout), remoteFailure(stdout, stderr, runErr)
	}
	return string(stdout), nil
}

func readCopiedFile(localDir, base, name string) []byte {
	for _, candidate := range []string{
		filepath.Join(localDir, base, name),
		filepath.Join(localDir, name),
	} {
		if data, err := os.ReadFile(candidate); err == nil {
			return data
		}
	}
	return nil
}

func (m *remoteMachine) cleanup(ctx context.Context) {
	if m == nil || m.tmpDir == "" {
		return
	}
	args := []string{"run", "-s", link.DispatchSession, "--wait", "--focus=false", "--", "rm", "-rf", m.tmpDir}
	if m.staged != "" {
		args = append(args, m.staged)
	}
	out, _, _ := m.runRex(context.WithoutCancel(ctx), remoteCleanTimeout, args...)
	m.closeBlock(ctx, parseBlockID(out))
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

func (a *app) reachMachine(ctx context.Context, alias, rexHost string) (*remoteMachine, error) {
	if strings.TrimSpace(rexHost) == "" {
		rexHost = alias
	}
	m := &remoteMachine{
		app:     a,
		alias:   alias,
		rexHost: rexHost,
		tmpDir:  "/tmp/dsp-setup-" + randomHex(8),
	}
	if err := (link.Rex{Runner: m.app.runner}).EnsureSession(ctx, m.rexHost); err != nil {
		return nil, fmt.Errorf("cannot reach %s over rex: %w", rexHost, err)
	}
	out, err := m.exec(ctx, `printf 'dispatch-probe %s %s %s\n' "$(uname -s)" "$(uname -m)" "$HOME"`)
	if err != nil {
		m.cleanup(ctx)
		return nil, fmt.Errorf("cannot reach %s over rex: %w", rexHost, err)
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
		m.cleanup(ctx)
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

func staleStagedSweep(binDir string, minutes int) string {
	return "find " + shellWord(binDir) + " -maxdepth 1 -name " + shellWord(stagedPrefix+"*") + " -cmin +" + strconv.Itoa(minutes) + " -exec rm -f {} +"
}

func (m *remoteMachine) upload(ctx context.Context, binary string) error {
	prepare := "mkdir -p " + shellWord(m.binDir()) + " && { " + staleStagedSweep(m.binDir(), staleStagedMinutes) + "; true; }"
	if _, err := m.exec(ctx, prepare); err != nil {
		return fmt.Errorf("prepare %s on %s: %w", m.binDir(), m.alias, err)
	}
	m.staged = path.Join(m.binDir(), stagedPrefix+"-"+randomHex(8))
	stdout, stderr, err := m.runRex(ctx, remoteUploadTimeout, "cp", "-s", link.DispatchSession, binary, ":"+m.staged)
	if err != nil {
		return fmt.Errorf("copy dispatch to %s: %w", m.alias, remoteFailure(stdout, stderr, err))
	}
	if _, err := m.exec(ctx, "chmod 755 "+shellWord(m.staged)); err != nil {
		return fmt.Errorf("mark dispatch executable on %s: %w", m.alias, err)
	}
	return nil
}

func joinScript(binary, master string, check bool) string {
	script := shellWord(binary) + " server join --json --master " + shellWord(master)
	if check {
		script += " --check"
	}
	return script
}

func (m *remoteMachine) join(ctx context.Context, script string) (joinReport, error) {
	var report joinReport
	out, err := m.exec(ctx, script)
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
	report, err := a.stageServer(ctx, m, master, step)
	if ctx.Err() != nil {
		return report, unchangedByInterrupt(m.alias)
	}
	if err != nil {
		return report, err
	}
	report, err = a.swapServer(ctx, m, master, step)
	if err != nil && ctx.Err() != nil {
		return report, fmt.Errorf("interrupted, and %w", err)
	}
	return report, err
}

func (a *app) stageServer(ctx context.Context, m *remoteMachine, master string, step func(string)) (joinReport, error) {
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
	step("Checking " + m.alias)
	report, err := m.join(ctx, joinScript(m.staged, master, true))
	if err != nil {
		return report, err
	}
	return report, notReady(m.alias, report)
}

func (a *app) swapServer(ctx context.Context, m *remoteMachine, master string, step func(string)) (joinReport, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), remoteSwapTimeout)
	defer cancel()
	step("Starting the service on " + m.alias)
	target := path.Join(m.binDir(), "dispatch")
	report, err := m.join(ctx, "mv -f "+shellWord(m.staged)+" "+shellWord(target)+" && "+joinScript(target, master, false))
	if err != nil {
		return report, fmt.Errorf("replace and restart dispatch on %s: %w", m.alias, err)
	}
	return report, notReady(m.alias, report)
}

func notReady(alias string, report joinReport) error {
	if len(report.Problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s is not ready: %s", alias, strings.Join(report.Problems, "; "))
}

func unchangedByInterrupt(alias string) error {
	return fmt.Errorf("interrupted; dispatch on %s was not changed", alias)
}

func installedButInterrupted(alias, version string) error {
	return fmt.Errorf("interrupted; dispatch %s is installed and running on %s, but the link was not checked", version, alias)
}

func (a *app) saveServer(ctx context.Context, name, target, rexHost, socket string) (config.HostConfig, error) {
	hc, known := a.hosts.Find(name)
	if !known {
		if rexHost == "" {
			_, rexHost = a.hosts.ResolveSSHTarget(ctx, name)
		}
		hc = config.HostConfig{Alias: name, Transport: "rex", RexHost: rexHost, ResourceHost: target}
	}
	if hc.RexHost == "" {
		hc.RexHost = rexHost
	}
	if hc.SSH == "" && target != "" {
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
