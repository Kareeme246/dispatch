package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

var (
	dockerSecrets = map[string]string{"claude": "anthropic", "codex": "openai", "agy": "google"}
	hostSettings  = []struct {
		key, safe, fix string
		restart        bool
	}{
		{"browser.enabled", "false", "set browser.enabled false", false},
		{"claude.chrome", "false", "set claude.chrome false", false},
		{"clipboard.imagePaste", "false", "set clipboard.imagePaste false", false},
		{"clipboard.textCopy", "false", "set clipboard.textCopy false", false},
		{"ssh.agentForwardingEnabled", "false", "set ssh.agentForwardingEnabled false", true},
		{"ssh.agentSocketPath", "", "unset ssh.agentSocketPath", true},
	}
	closedTargets = []struct{ target, open string }{
		{"dispatch-check.example.com", "the sandbox network policy lets agents reach every host"},
		{"host.docker.internal:80", "the sandbox network policy lets agents reach this machine"},
		{"localhost:80", "the sandbox network policy lets agents reach this machine"},
	}
)

func setupDockerFix(agent string) string {
	return "run 'dispatch sandbox setup docker --agent " + agent + "'"
}

func (d *Docker) Check(ctx context.Context, agent string) []CheckResult {
	if err := knownAgent(agent); err != nil {
		return []CheckResult{failed("agent", err.Error(), "")}
	}
	settings, err := d.settings()
	if err != nil {
		return []CheckResult{failed("settings", err.Error(), "correct config.yaml")}
	}
	results := []CheckResult{}
	for _, check := range []func(context.Context) CheckResult{d.checkTool, d.checkService} {
		result := check(ctx)
		results = append(results, result)
		if !result.OK {
			return results
		}
	}
	results = append(results, d.checkHostAccess(ctx), d.checkNetwork(ctx))
	image, own := imageFor(settings, agent)
	results = append(results, d.checkImage(ctx, agent, image, own))
	return append(results, d.checkSecrets(ctx, agent)...)
}

func (d *Docker) checkTool(ctx context.Context) CheckResult {
	const install = "install Docker Sandboxes " + dockerMinimum + " or newer: https://docs.docker.com/ai/sandboxes/"
	if _, err := d.tool.runner.LookPath(d.tool.name); err != nil {
		return failed("tool", "sbx is not installed", install)
	}
	var version struct {
		Client struct {
			Version string `json:"version"`
		} `json:"client"`
	}
	out, err := d.output(ctx, commandLimit, "version", "--json")
	if err == nil {
		err = json.Unmarshal(out, &version)
	}
	if err != nil {
		return failed("tool", "sbx does not run: "+err.Error(), install)
	}
	if !atLeast(version.Client.Version, dockerMinimum) {
		return failed("tool", fmt.Sprintf("sbx %q is too old", version.Client.Version), install)
	}
	return passed("tool", "sbx "+version.Client.Version)
}

func (d *Docker) checkService(ctx context.Context) CheckResult {
	if _, err := d.list(ctx); err != nil {
		return failed("service", "sbx does not answer: "+err.Error(), "run 'sbx login', or 'sbx diagnose' if you are signed in")
	}
	return passed("service", "sbx answers")
}

func (d *Docker) checkHostAccess(ctx context.Context) CheckResult {
	for _, setting := range hostSettings {
		out, err := d.output(ctx, commandLimit, "settings", "get", setting.key)
		if err != nil {
			return failed("host-access", fmt.Sprintf("sbx does not say whether %s is on: %s", setting.key, err), "run 'sbx settings get "+setting.key+"'")
		}
		if value := strings.Trim(strings.TrimSpace(string(out)), `"`); value != setting.safe {
			fix := "sbx settings " + setting.fix
			if setting.restart {
				fix += " && sbx daemon restart"
			}
			return failed("host-access", fmt.Sprintf("sbx lets sandboxes use this machine through %s", setting.key), "run '"+fix+"'")
		}
	}
	return passed("host-access", "sandboxes cannot use the browser, clipboard or ssh agent")
}

func (d *Docker) checkNetwork(ctx context.Context) CheckResult {
	const fix = "remove that rule with 'sbx policy rm', and run 'sbx policy ls --wide' to see the rules"
	for _, closed := range closedTargets {
		out, err := d.output(ctx, commandLimit, "policy", "check", "network", "--json", closed.target)
		allowed, known := policyAnswer(out)
		if !known {
			message := "sbx does not say whether the network is closed"
			if err != nil {
				message += ": " + err.Error()
			}
			return failed("network", message, "run 'sbx policy init balanced'")
		}
		if allowed {
			return failed("network", closed.open, fix)
		}
	}
	return passed("network", "only allowed hosts can be reached")
}

func policyAnswer(out []byte) (allowed, known bool) {
	var answer struct {
		Allowed  *bool  `json:"allowed"`
		Decision string `json:"decision"`
	}
	if json.Unmarshal(out, &answer) != nil {
		return false, false
	}
	decision := strings.ToLower(answer.Decision)
	switch {
	case answer.Allowed != nil:
		return *answer.Allowed, true
	case strings.HasPrefix(decision, "deny"), strings.HasPrefix(decision, "denied"), strings.HasPrefix(decision, "block"):
		return false, true
	case strings.HasPrefix(decision, "allow"):
		return true, true
	default:
		return false, false
	}
}

func (d *Docker) checkImage(ctx context.Context, agent, image string, own bool) CheckResult {
	if own {
		return passed("image", "your image "+image)
	}
	out, err := d.output(ctx, commandLimit, "template", "ls", "--quiet")
	if err != nil {
		return failed("image", "the sandbox images could not be listed: "+err.Error(), "")
	}
	if !slices.ContainsFunc(strings.Fields(string(out)), func(name string) bool { return name == image || strings.HasSuffix(name, "/"+image) }) {
		return missing("image", "the sandbox image is missing or out of date", setupDockerFix(agent))
	}
	return passed("image", "image "+image)
}

func (d *Docker) checkSecrets(ctx context.Context, agent string) []CheckResult {
	out, err := d.output(ctx, commandLimit, "secret", "ls", "--global", "--quiet")
	have := strings.Fields(string(out))
	results := []CheckResult{}
	for _, want := range []struct{ id, secret, label string }{
		{"github", "github", "GitHub credential"},
		{"agent-credential", dockerSecrets[agent], agent + " credential"},
	} {
		switch {
		case err != nil:
			results = append(results, failed(want.id, "the "+want.label+" could not be checked: "+err.Error(), ""))
		case !slices.Contains(have, want.secret):
			results = append(results, failed(want.id, "there is no "+want.label+" for docker sandboxes", setupDockerFix(agent)))
		default:
			results = append(results, passed(want.id, want.label+" "+want.secret))
		}
	}
	return results
}
