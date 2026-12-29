package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

func (o *OpenShell) Check(ctx context.Context, agent string) []CheckResult {
	if err := knownAgent(agent); err != nil {
		return []CheckResult{failed("agent", err.Error(), "")}
	}
	settings, err := o.settings()
	if err != nil {
		return []CheckResult{failed("settings", err.Error(), "correct config.yaml")}
	}
	results := []CheckResult{}
	for _, check := range []func(context.Context) CheckResult{o.checkTool, o.checkGateway, o.checkDriver} {
		result := check(ctx)
		results = append(results, result)
		if !result.OK {
			return results
		}
	}
	image, own := imageFor(settings, agent)
	results = append(results, o.checkImage(ctx, agent, image, own))
	return append(results, o.checkCredentials(ctx, agent)...)
}

func setupFix(agent string) string {
	return "run 'dispatch sandbox setup openshell --agent " + agent + "'"
}

func (o *OpenShell) checkTool(ctx context.Context) CheckResult {
	const install = "install OpenShell " + openShellMinimum + " or newer: https://docs.nvidia.com/openshell"
	if _, err := o.tool.runner.LookPath(o.tool.name); err != nil {
		return failed("tool", "openshell is not installed", install)
	}
	out, err := o.tool.output(ctx, commandLimit, nil, "--version")
	if err != nil {
		return failed("tool", "openshell does not run: "+err.Error(), install)
	}
	version := versionNumber.FindString(string(out))
	if !atLeast(version, openShellMinimum) {
		return failed("tool", fmt.Sprintf("openshell %q is too old", version), install)
	}
	return passed("tool", "openshell "+version)
}

func (o *OpenShell) checkGateway(ctx context.Context) CheckResult {
	const fix = "start the OpenShell gateway and run 'openshell status'"
	var status struct {
		Status string `json:"status"`
		Server string `json:"server"`
	}
	out, err := o.tool.output(ctx, commandLimit, nil, "status", "-o", "json")
	if err == nil {
		err = json.Unmarshal(out, &status)
	}
	if err != nil {
		return failed("gateway", "the openshell gateway does not answer: "+err.Error(), fix)
	}
	if status.Status != "connected" {
		return failed("gateway", fmt.Sprintf("the openshell gateway is %q", status.Status), fix)
	}
	return passed("gateway", "gateway "+status.Server)
}

func (o *OpenShell) checkDriver(ctx context.Context) CheckResult {
	const fix = "set up a compute driver in the gateway's configuration"
	var info struct {
		Drivers []struct {
			Name string `json:"name"`
		} `json:"compute_drivers"`
	}
	out, err := o.tool.output(ctx, commandLimit, nil, "gateway", "info", "-o", "json")
	if err == nil {
		err = json.Unmarshal(out, &info)
	}
	if err != nil {
		return failed("driver", "the openshell gateway does not say how it runs sandboxes: "+err.Error(), fix)
	}
	names := []string{}
	for _, driver := range info.Drivers {
		if driver.Name != "" {
			names = append(names, driver.Name)
		}
	}
	if len(names) == 0 {
		return failed("driver", "the openshell gateway has no compute driver", fix)
	}
	return passed("driver", "runs sandboxes with "+strings.Join(names, ", "))
}

func (o *OpenShell) checkImage(ctx context.Context, agent, image string, own bool) CheckResult {
	if own {
		return passed("image", "your image "+image)
	}
	docker := tool{name: "docker", runner: o.tool.runner}
	_, err := docker.output(ctx, commandLimit, nil, "image", "inspect", "--format", "{{.Id}}", image)
	var exit *ExitError
	if errors.As(err, &exit) && strings.Contains(strings.ToLower(exit.Stderr), "no such") {
		return failed("image", "the sandbox image is missing or out of date", setupFix(agent))
	}
	if err != nil {
		return failed("image", "docker does not answer: "+err.Error(), "start Docker")
	}
	return passed("image", "image "+image)
}

func (o *OpenShell) checkCredentials(ctx context.Context, agent string) []CheckResult {
	have, err := openShellPages[openShellCredential](ctx, o.tool, "provider", "providers")
	results := []CheckResult{}
	for _, want := range []struct{ id, provider, label string }{
		{"github", githubProvider, "GitHub credential"},
		{"agent-credential", agentProviders[agent], agent + " credential"},
	} {
		found := slices.ContainsFunc(have, func(c openShellCredential) bool { return c.usable(want.provider) })
		switch {
		case err != nil:
			results = append(results, failed(want.id, "the "+want.label+" could not be checked: "+err.Error(), ""))
		case !found:
			results = append(results, failed(want.id, "there is no "+want.label+" for openshell sandboxes", setupFix(agent)))
		default:
			results = append(results, passed(want.id, want.label+" "+want.provider))
		}
	}
	return results
}
