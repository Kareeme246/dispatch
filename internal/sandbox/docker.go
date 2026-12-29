package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	dockerMinimum = "0.57.0"
	dockerRefused = 125
	connectorHost = "mcp-proxy.anthropic.com"
)

var dockerKits = map[string]string{
	"claude": "claude",
	"codex":  "codex",
	"agy":    "sbx/antigravity:latest",
}

type Docker struct {
	tool     tool
	settings func() (config.SandboxConfig, error)
}

type dockerSandbox struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Created string `json:"created_at"`
}

func (d *Docker) output(ctx context.Context, limit time.Duration, args ...string) ([]byte, error) {
	return d.tool.output(ctx, limit, nil, append([]string{"--no-input"}, args...)...)
}

func (d *Docker) list(ctx context.Context) ([]dockerSandbox, error) {
	out, err := d.output(ctx, commandLimit, "ls", "--json")
	if err != nil {
		return nil, fmt.Errorf("sbx ls: %w", err)
	}
	var all []dockerSandbox
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("sbx ls: %w", err)
	}
	if all == nil || slices.ContainsFunc(all, func(s dockerSandbox) bool { return s.Name == "" }) {
		return nil, errors.New("sbx ls printed no list of names")
	}
	return all, nil
}

func (d *Docker) exists(ctx context.Context, name string) (bool, error) {
	all, err := d.list(ctx)
	return slices.ContainsFunc(all, func(s dockerSandbox) bool { return s.Name == name }), err
}

func (d *Docker) Restart(ctx context.Context, spec Spec) error {
	if err := errors.Join(ValidName(spec.Name), knownAgent(spec.Agent)); err != nil {
		return err
	}
	settings, err := d.settings()
	if err != nil {
		return err
	}
	known, err := d.exists(ctx, spec.Name)
	if err != nil {
		return err
	}
	switch {
	case known:
		if err := d.Stop(ctx, spec.Name); err != nil {
			return err
		}
	case spec.MustExist:
		return ErrGone
	default:
		if err := d.create(ctx, spec, settings); err != nil {
			return err
		}
	}
	if _, err := d.output(ctx, startLimit, "run", "--detach", "--name", spec.Name); err != nil {
		return fmt.Errorf("start sandbox %s: %w", spec.Name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, settleLimit)
	defer cancel()
	if _, _, err := d.Exec(ctx, spec.Name, nil, "true"); err != nil {
		return fmt.Errorf("sandbox %s does not run commands: %w", spec.Name, err)
	}
	return nil
}

func (d *Docker) create(ctx context.Context, spec Spec, settings config.SandboxConfig) error {
	image, own := imageFor(settings, spec.Agent)
	args := []string{
		"create", "--name", spec.Name, "--template", image, "--skills=off", "--static-mcp", "none",
		"--memory", settings.MemoryLimit(), "--cpus", strconv.Itoa(settings.CPULimit()), "--deny-network", connectorHost,
	}
	if !own {
		args = append(args, "--pull", "never")
	}
	if _, err := d.output(ctx, startLimit, append(args, dockerKits[spec.Agent])...); err != nil {
		return fmt.Errorf("create sandbox %s: %w", spec.Name, err)
	}
	hosts := append(slices.Clone(registryHosts), settings.AllowHosts...)
	if _, err := d.output(ctx, commandLimit, "policy", "allow", "network", "--sandbox", spec.Name, strings.Join(hosts, ",")); err != nil {
		err = fmt.Errorf("set the network rules of sandbox %s: %w", spec.Name, err)
		return errors.Join(err, d.Remove(context.WithoutCancel(ctx), spec.Name))
	}
	return nil
}

func (d *Docker) execArgs(name, mode string, argv []string) []string {
	args := []string{"--no-input", "exec"}
	if mode != "" {
		args = append(args, mode)
	}
	return append(append(args, name), argv...)
}

func (d *Docker) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, int, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	mode := ""
	if stdin != nil {
		mode = "-i"
	}
	out, code, err := d.tool.exec(ctx, stdin, d.execArgs(name, mode, argv)...)
	if code == dockerRefused {
		err = fmt.Errorf("sbx could not run the command: %w", err)
	}
	return out, code, err
}

func (d *Docker) Stream(ctx context.Context, name string, argv ...string) (Stream, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return d.tool.stream(ctx, d.execArgs(name, "-i", argv)...)
}

func (d *Docker) CopyOut(ctx context.Context, name, from, to string, limits Limits) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return d.tool.copyOut(ctx, to, limits, d.execArgs(name, "", copyOutCommand(from))...)
}

func (d *Docker) TerminalCommand(name string, argv ...string) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return d.tool.terminal([]string{"exec", "-it", name}, argv)
}

func (d *Docker) Stop(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	known, err := d.exists(ctx, name)
	if err != nil || !known {
		return err
	}
	if _, err := d.output(ctx, settleLimit, "stop", name); err != nil {
		return fmt.Errorf("stop sandbox %s: %w", name, err)
	}
	return nil
}

func (d *Docker) Remove(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	known, err := d.exists(ctx, name)
	if err != nil || !known {
		return err
	}
	if _, err := d.output(ctx, settleLimit, "rm", "--force", name); err != nil {
		return fmt.Errorf("remove sandbox %s: %w", name, err)
	}
	if known, err = d.exists(ctx, name); err == nil && known {
		err = fmt.Errorf("sandbox %s is still there after sbx removed it", name)
	}
	return err
}

func (d *Docker) List(ctx context.Context) ([]Info, error) {
	all, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for _, sandbox := range all {
		if ValidName(sandbox.Name) != nil {
			continue
		}
		created, _ := time.Parse(time.RFC3339, sandbox.Created)
		infos = append(infos, Info{Name: sandbox.Name, Created: created, Running: strings.EqualFold(sandbox.Status, "running")})
	}
	return infos, nil
}

func (d *Docker) Blocked(ctx context.Context, name string) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	out, err := d.output(ctx, commandLimit, "policy", "log", name, "--type", "network", "--json")
	if err != nil {
		return nil, err
	}
	var log struct {
		Blocked []struct {
			Host string `json:"host"`
		} `json:"blocked"`
	}
	if err := json.Unmarshal(out, &log); err != nil {
		return nil, fmt.Errorf("sbx policy log: %w", err)
	}
	hosts := []string{}
	for _, entry := range log.Blocked {
		host, _, _ := strings.Cut(entry.Host, ":")
		if host != "" && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}
