package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	tartMinimum   = "2.20.0"
	tartPollEvery = 500 * time.Millisecond

	writeTartEnvScript = `set -eu
mkdir -p "$HOME/dispatch/run"
tmp="$HOME/dispatch/run/.tart-env.$$"
umask 077
cat >"$tmp"
mv "$tmp" "$HOME/dispatch/run/tart-env.sh"
chmod 600 "$HOME/dispatch/run/tart-env.sh"`
)

var tartAgentEnv = map[string]string{
	"claude": "ANTHROPIC_API_KEY",
	"codex":  "OPENAI_API_KEY",
	"agy":    "GEMINI_API_KEY",
}

type Tart struct {
	tool          tool
	settings      func() (config.SandboxConfig, error)
	clock         clock
	goos          string
	goarch        string
	startDetached func(ctx context.Context, name string) (<-chan error, error)
	statFile      func(string) (os.FileInfo, error)
	readSecret    func(ctx context.Context, service string) (string, error)
	hasSecret     func(ctx context.Context, service string) (bool, error)
}

type tartVM struct {
	Source  string `json:"Source"`
	Name    string `json:"Name"`
	State   string `json:"State"`
	Running bool   `json:"Running"`
}

func newTart(runner Runner, settings func() (config.SandboxConfig, error)) *Tart {
	t := &Tart{
		tool:     tool{name: "tart", runner: runner},
		settings: settings,
		clock:    realClock{},
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
		statFile: os.Stat,
	}
	t.startDetached = t.defaultStartDetached
	t.readSecret = t.defaultReadSecret
	t.hasSecret = t.defaultHasSecret
	return t
}

func tartSecretService(secret string) string { return "dispatch-tart-" + secret }

func (t *Tart) defaultStartDetached(_ context.Context, name string) (<-chan error, error) {
	bin, err := t.tool.runner.LookPath(t.tool.name)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "run", "--no-graphics", "--net-softnet", name)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "SSH_AUTH_SOCK=")
	})
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, devNull, devNull
	}
	if err := cmd.Start(); err != nil {
		if devNull != nil {
			_ = devNull.Close()
		}
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if devNull != nil {
			_ = devNull.Close()
		}
		done <- err
		close(done)
	}()
	return done, nil
}

func (t *Tart) defaultHasSecret(ctx context.Context, service string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	err := t.tool.runner.Run(ctx, Call{
		Name:   "security",
		Args:   []string{"find-generic-password", "-s", service, "-a", "dispatch"},
		Stdout: io.Discard,
	})
	if err == nil {
		return true, nil
	}
	var exit *ExitError
	if errors.As(err, &exit) && exit.Code == 44 {
		return false, nil
	}
	return false, err
}

func (t *Tart) defaultReadSecret(ctx context.Context, service string) (string, error) {
	out, err := (tool{name: "security", runner: t.tool.runner}).output(ctx, commandLimit, nil,
		"find-generic-password", "-w", "-s", service, "-a", "dispatch")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (t *Tart) list(ctx context.Context) ([]tartVM, error) {
	out, err := t.tool.output(ctx, commandLimit, nil, "list", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("tart list: %w", err)
	}
	var all []tartVM
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("tart list: %w", err)
	}
	if all == nil {
		return []tartVM{}, nil
	}
	return all, nil
}

func (t *Tart) find(ctx context.Context, name string) (tartVM, bool, error) {
	all, err := t.list(ctx)
	if err != nil {
		return tartVM{}, false, err
	}
	for _, vm := range all {
		if vm.Name == name {
			return vm, true, nil
		}
	}
	return tartVM{}, false, nil
}

func (t *Tart) Restart(ctx context.Context, spec Spec) error {
	if err := errors.Join(ValidName(spec.Name), knownAgent(spec.Agent)); err != nil {
		return err
	}
	settings, err := t.settings()
	if err != nil {
		return err
	}
	vm, known, err := t.find(ctx, spec.Name)
	if err != nil {
		return err
	}
	switch {
	case known:
		if vm.Running || strings.EqualFold(vm.State, "running") || strings.EqualFold(vm.State, "suspended") {
			if err := t.Stop(ctx, spec.Name); err != nil {
				return err
			}
		}
	case spec.MustExist:
		return ErrGone
	default:
		if err := t.create(ctx, spec, settings); err != nil {
			return err
		}
	}
	exited, err := t.startDetached(ctx, spec.Name)
	if err != nil {
		return fmt.Errorf("start tart VM %s: %w", spec.Name, err)
	}
	if err := t.waitReady(ctx, spec.Name, exited); err != nil {
		return errors.Join(err, t.Stop(context.WithoutCancel(ctx), spec.Name))
	}
	if err := t.injectCredentials(ctx, spec.Name, spec.Agent); err != nil {
		return errors.Join(err, t.Stop(context.WithoutCancel(ctx), spec.Name))
	}
	return nil
}

func (t *Tart) create(ctx context.Context, spec Spec, settings config.SandboxConfig) error {
	image, _ := tartImageFor(settings, spec.Agent)
	if _, err := t.tool.output(ctx, startLimit, nil, "clone", image, spec.Name); err != nil {
		return fmt.Errorf("clone tart VM %s from %s: %w", spec.Name, image, err)
	}
	if _, err := t.tool.output(ctx, commandLimit, nil,
		"set", spec.Name,
		"--cpu", strconv.Itoa(settings.CPULimit()),
		"--memory", strconv.Itoa(settings.MemoryMB()),
	); err != nil {
		err = fmt.Errorf("configure tart VM %s: %w", spec.Name, err)
		return errors.Join(err, t.Remove(context.WithoutCancel(ctx), spec.Name))
	}
	return nil
}

func (t *Tart) waitReady(ctx context.Context, name string, exited <-chan error) error {
	deadline := t.clock.Now().Add(startLimit)
	for {
		select {
		case err, ok := <-exited:
			if ok && err != nil {
				return fmt.Errorf("tart VM %s exited while booting: %w", name, err)
			}
			return fmt.Errorf("tart VM %s stopped while booting", name)
		default:
		}
		probeCtx, cancel := context.WithTimeout(ctx, commandLimit)
		_, _, err := t.Exec(probeCtx, name, nil, "true")
		cancel()
		if err == nil {
			return nil
		}
		if !t.clock.Now().Before(deadline) {
			return fmt.Errorf("tart VM %s did not respond to tart exec within %s: %w", name, startLimit, err)
		}
		if err := t.clock.Sleep(ctx, tartPollEvery); err != nil {
			return err
		}
	}
}

func (t *Tart) injectCredentials(ctx context.Context, name, agent string) error {
	ghToken, err := t.readSecret(ctx, tartSecretService("github"))
	if err != nil {
		return fmt.Errorf("read GitHub credential from macOS Keychain: %w", err)
	}
	agentToken, err := t.readSecret(ctx, tartSecretService(agent))
	if err != nil {
		return fmt.Errorf("read %s credential from macOS Keychain: %w", agent, err)
	}
	var b strings.Builder
	if ghToken != "" {
		fmt.Fprintf(&b, "export GITHUB_TOKEN=%s\n", ShellQuote(ghToken))
		fmt.Fprintf(&b, "export GH_TOKEN=%s\n", ShellQuote(ghToken))
	}
	if envKey := tartAgentEnv[agent]; envKey != "" && agentToken != "" {
		if agent == "claude" && strings.HasPrefix(agentToken, "sk-ant-oat") {
			fmt.Fprintf(&b, "export CLAUDE_CODE_OAUTH_TOKEN=%s\n", ShellQuote(agentToken))
		} else {
			fmt.Fprintf(&b, "export %s=%s\n", envKey, ShellQuote(agentToken))
		}
	}
	injectCtx, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	if _, _, err := t.Exec(injectCtx, name, strings.NewReader(b.String()), "sh", "-c", writeTartEnvScript); err != nil {
		return fmt.Errorf("write scoped credentials into tart VM %s: %w", name, err)
	}
	return nil
}

func (t *Tart) execArgs(name, mode string, argv []string) []string {
	args := []string{"exec"}
	if mode != "" {
		args = append(args, mode)
	}
	return append(append(args, name), argv...)
}

func (t *Tart) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, int, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	mode := ""
	if stdin != nil {
		mode = "-i"
	}
	return t.tool.exec(ctx, stdin, t.execArgs(name, mode, argv)...)
}

func (t *Tart) Stream(ctx context.Context, name string, argv ...string) (Stream, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return t.tool.stream(ctx, t.execArgs(name, "-i", argv)...)
}

func (t *Tart) CopyOut(ctx context.Context, name, from, to string, limits Limits) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return t.tool.copyOut(ctx, to, limits, t.execArgs(name, "", copyOutCommand(from))...)
}

func (t *Tart) TerminalCommand(name string, argv ...string) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return t.tool.terminal([]string{"exec", "-it", name}, argv)
}

func (t *Tart) Stop(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	vm, known, err := t.find(ctx, name)
	if err != nil || !known {
		return err
	}
	running := vm.Running || strings.EqualFold(vm.State, "running")
	if !running && !strings.EqualFold(vm.State, "suspended") {
		return nil
	}
	if running {
		wipeCtx, cancel := context.WithTimeout(ctx, commandLimit)
		_, _, _ = t.Exec(wipeCtx, name, nil, "sh", "-c", `rm -f "$HOME/dispatch/run/tart-env.sh"`)
		cancel()
	}
	if _, err := t.tool.output(ctx, settleLimit, nil, "stop", name); err != nil {
		return fmt.Errorf("stop tart VM %s: %w", name, err)
	}
	return nil
}

func (t *Tart) Remove(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	vm, known, err := t.find(ctx, name)
	if err != nil || !known {
		return err
	}
	if vm.Running || strings.EqualFold(vm.State, "running") || strings.EqualFold(vm.State, "suspended") {
		_ = t.Stop(ctx, name)
	}
	if _, err := t.tool.output(ctx, settleLimit, nil, "delete", name); err != nil {
		return fmt.Errorf("remove tart VM %s: %w", name, err)
	}
	if _, stillThere, lerr := t.find(ctx, name); lerr == nil && stillThere {
		return fmt.Errorf("tart VM %s is still there after tart delete", name)
	}
	return nil
}

func (t *Tart) List(ctx context.Context) ([]Info, error) {
	all, err := t.list(ctx)
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for _, vm := range all {
		if ValidName(vm.Name) != nil {
			continue
		}
		infos = append(infos, Info{
			Name:    vm.Name,
			Running: vm.Running || strings.EqualFold(vm.State, "running"),
		})
	}
	return infos, nil
}

func (t *Tart) Blocked(context.Context, string) ([]string, error) { return nil, nil }
