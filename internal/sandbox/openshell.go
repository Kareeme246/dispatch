package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	openShellMinimum = "0.1.12"
	maxPages         = 100
)

var (
	openShellWaits   = []string{"Provisioning", "Starting", "Stopping", "Deleting", "Unknown", "Unspecified"}
	openShellStopped = []string{"Stopped", "Completed", "Error"}
	deniedHost       = regexp.MustCompile(`DENIED (?:\S+ -> )?([A-Za-z0-9*][A-Za-z0-9.-]{0,252})(?::[0-9]{1,5})? \[`)
	versionNumber    = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)
)

type OpenShell struct {
	tool     tool
	settings func() (config.SandboxConfig, error)
	clock    clock
}

type openShellSandbox struct {
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Created string `json:"created_at"`
}

type openShellCredential struct {
	Name string   `json:"name"`
	Type string   `json:"type"`
	Keys []string `json:"credential_keys"`
}

func (c openShellCredential) usable(provider string) bool {
	return c.Name == provider && c.Type == provider && len(c.Keys) > 0
}

func openShellPages[T any](ctx context.Context, t tool, noun, field string) ([]T, error) {
	all := []T{}
	token := ""
	for range maxPages {
		args := []string{noun, "list", "-o", "json"}
		if token != "" {
			args = append(args, "--page-token", token)
		}
		out, err := t.output(ctx, commandLimit, nil, args...)
		if err != nil {
			return nil, fmt.Errorf("openshell %s list: %w", noun, err)
		}
		var page map[string]json.RawMessage
		if err := json.Unmarshal(out, &page); err != nil {
			return nil, fmt.Errorf("openshell %s list: %w", noun, err)
		}
		var items []T
		if raw, ok := page[field]; !ok {
			return nil, fmt.Errorf("openshell %s list printed no %s", noun, field)
		} else if err := json.Unmarshal(raw, &items); err != nil {
			return nil, fmt.Errorf("openshell %s list: %w", noun, err)
		}
		all = append(all, items...)
		token = ""
		if raw, ok := page["next_page_token"]; ok {
			if err := json.Unmarshal(raw, &token); err != nil {
				return nil, fmt.Errorf("openshell %s list: %w", noun, err)
			}
		}
		if token == "" {
			return all, nil
		}
	}
	return nil, fmt.Errorf("openshell %s list has more than %d pages", noun, maxPages)
}

func (o *OpenShell) phase(ctx context.Context, name string) (string, error) {
	all, err := openShellPages[openShellSandbox](ctx, o.tool, "sandbox", "sandboxes")
	if err != nil {
		return "", err
	}
	for _, sandbox := range all {
		if sandbox.Name == name {
			if sandbox.Phase == "" {
				return "Unknown", nil
			}
			return sandbox.Phase, nil
		}
	}
	return "", nil
}

func (o *OpenShell) waitFor(ctx context.Context, name string, limit time.Duration, done func(phase string) bool) (string, error) {
	deadline := o.clock.Now().Add(limit)
	for {
		phase, err := o.phase(ctx, name)
		if err != nil || done(phase) {
			return phase, err
		}
		if !o.clock.Now().Before(deadline) {
			return phase, fmt.Errorf("sandbox %s is still %s after %s; look at it with 'openshell sandbox get %s'", name, strings.ToLower(phase), limit, name)
		}
		if err := o.clock.Sleep(ctx, pollEvery); err != nil {
			return phase, err
		}
	}
}

func (o *OpenShell) Restart(ctx context.Context, spec Spec) error {
	if err := errors.Join(ValidName(spec.Name), knownAgent(spec.Agent)); err != nil {
		return err
	}
	settings, err := o.settings()
	if err != nil {
		return err
	}
	phase, err := o.waitFor(ctx, spec.Name, settleLimit, func(phase string) bool { return !slices.Contains(openShellWaits, phase) })
	if err != nil {
		return err
	}
	if phase == "" {
		if spec.MustExist {
			return ErrGone
		}
		if err := o.create(ctx, spec, settings); err != nil {
			return err
		}
	} else {
		if err := o.Stop(ctx, spec.Name); err != nil {
			return err
		}
		if _, err := o.tool.output(ctx, startLimit, nil, "sandbox", "start", spec.Name); err != nil {
			return fmt.Errorf("start sandbox %s: %w", spec.Name, err)
		}
	}
	phase, err = o.waitFor(ctx, spec.Name, startLimit, func(phase string) bool { return !slices.Contains(openShellWaits, phase) })
	if err != nil {
		return err
	}
	if phase != "Ready" {
		return fmt.Errorf("sandbox %s did not start (it is %s); look at it with 'openshell sandbox get %s'", spec.Name, orGone(phase), spec.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, settleLimit)
	defer cancel()
	if _, _, err := o.Exec(ctx, spec.Name, nil, "true"); err != nil {
		return fmt.Errorf("sandbox %s does not run commands: %w", spec.Name, err)
	}
	return nil
}

func orGone(phase string) string {
	if phase == "" {
		return "gone"
	}
	return strings.ToLower(phase)
}

func (o *OpenShell) create(ctx context.Context, spec Spec, settings config.SandboxConfig) error {
	image, _ := imageFor(settings, spec.Agent)
	policy, remove, err := writePolicy(settings.AllowHosts)
	if err != nil {
		return fmt.Errorf("write the sandbox policy: %w", err)
	}
	defer remove()
	args := []string{
		"sandbox", "create", "--name", spec.Name, "--from", image, "--detach", "--policy", policy,
		"--provider", githubProvider, "--provider", agentProviders[spec.Agent], "--no-auto-providers",
		"--memory", openShellMemory(settings.MemoryLimit()), "--cpu", strconv.Itoa(settings.CPULimit()),
	}
	if labelPattern.MatchString(spec.RunID) {
		args = append(args, "--label", labelKey+"="+spec.RunID)
	}
	args = append(args, "--", "sleep", "infinity")
	if _, err := o.tool.output(ctx, startLimit, nil, args...); err != nil {
		return fmt.Errorf("create sandbox %s: %w", spec.Name, err)
	}
	return nil
}

func openShellMemory(limit string) string {
	return strings.TrimRight(limit, "mg") + strings.ToUpper(limit[len(limit)-1:]) + "i"
}

func (o *OpenShell) execArgs(name, tty string, argv []string) []string {
	return append([]string{"sandbox", "exec", "-n", name, tty, "--no-login-shell", "--"}, argv...)
}

func (o *OpenShell) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, int, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	return o.tool.exec(ctx, stdin, o.execArgs(name, "--no-tty", argv)...)
}

func (o *OpenShell) Stream(ctx context.Context, name string, argv ...string) (Stream, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return o.tool.stream(ctx, o.execArgs(name, "--no-tty", argv)...)
}

func (o *OpenShell) CopyOut(ctx context.Context, name, from, to string, limits Limits) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return o.tool.copyOut(ctx, to, limits, o.execArgs(name, "--no-tty", copyOutCommand(from))...)
}

func copyOutCommand(from string) []string {
	const script = `cd "$1" && find . -maxdepth 1 ! -name . ! -name '.*' -print0 | tar --no-recursion --null -cf - -T -`
	return []string{"sh", "-c", script, "copy", from}
}

func (o *OpenShell) TerminalCommand(name string, argv ...string) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return o.tool.terminal(o.execArgs(name, "--tty", nil), argv)
}

func (o *OpenShell) Stop(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	phase, err := o.phase(ctx, name)
	if err != nil {
		return err
	}
	if phase == "" || phase == "Stopped" {
		return nil
	}
	if _, err := o.tool.output(ctx, settleLimit, nil, "sandbox", "stop", name); err != nil {
		return fmt.Errorf("stop sandbox %s: %w", name, err)
	}
	_, err = o.waitFor(ctx, name, settleLimit, func(phase string) bool {
		return phase == "" || slices.Contains(openShellStopped, phase)
	})
	return err
}

func (o *OpenShell) Remove(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	phase, err := o.phase(ctx, name)
	if err != nil || phase == "" {
		return err
	}
	if _, err := o.tool.output(ctx, settleLimit, nil, "sandbox", "delete", name); err != nil {
		return fmt.Errorf("remove sandbox %s: %w", name, err)
	}
	_, err = o.waitFor(ctx, name, settleLimit, func(phase string) bool { return phase == "" })
	return err
}

func (o *OpenShell) List(ctx context.Context) ([]Info, error) {
	all, err := openShellPages[openShellSandbox](ctx, o.tool, "sandbox", "sandboxes")
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for _, sandbox := range all {
		if ValidName(sandbox.Name) != nil {
			continue
		}
		created, _ := time.Parse(time.DateTime, sandbox.Created)
		infos = append(infos, Info{Name: sandbox.Name, Created: created, Running: !slices.Contains(openShellStopped, sandbox.Phase)})
	}
	return infos, nil
}

func (o *OpenShell) Blocked(ctx context.Context, name string) ([]string, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	out, err := o.tool.output(ctx, commandLimit, nil, "logs", name, "-n", "2000")
	if err != nil {
		return nil, err
	}
	hosts := []string{}
	for _, match := range deniedHost.FindAllSubmatch(out, -1) {
		if host := string(match[1]); !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}
