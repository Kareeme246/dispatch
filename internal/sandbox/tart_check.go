package sandbox

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
)

func setupTartFix(agent string) string {
	return "run 'dispatch sandbox setup tart --agent " + agent + "'"
}

func (t *Tart) Check(ctx context.Context, agent string) []CheckResult {
	if err := knownAgent(agent); err != nil {
		return []CheckResult{failed("agent", err.Error(), "")}
	}
	settings, err := t.settings()
	if err != nil {
		return []CheckResult{failed("settings", err.Error(), "correct config.yaml")}
	}
	if t.goos != "darwin" || t.goarch != "arm64" {
		return []CheckResult{failed("platform", fmt.Sprintf("tart macOS VMs require Apple Silicon macOS (running %s/%s)", t.goos, t.goarch), "use docker or openshell on this host, or place Mac/iOS runs on an Apple Silicon Mac")}
	}
	results := []CheckResult{passed("platform", "Apple Silicon macOS")}
	toolRes := t.checkTool(ctx)
	results = append(results, toolRes)
	if !toolRes.OK {
		return results
	}
	results = append(results, t.checkSoftnet())
	image, own := tartImageFor(settings, agent)
	results = append(results, t.checkImage(ctx, agent, image, own))
	return append(results, t.checkCredentials(ctx, agent)...)
}

func (t *Tart) checkTool(ctx context.Context) CheckResult {
	const install = "install Tart " + tartMinimum + " or newer: brew install cirruslabs/cli/tart"
	if _, err := t.tool.runner.LookPath(t.tool.name); err != nil {
		return failed("tool", "tart is not installed", install)
	}
	out, err := t.tool.output(ctx, commandLimit, nil, "--version")
	if err != nil {
		return failed("tool", "tart does not run: "+err.Error(), install)
	}
	version := versionNumber.FindString(string(out))
	if version == "" || !atLeast(version, tartMinimum) {
		return failed("tool", fmt.Sprintf("tart %q is too old (need %s+)", strings.TrimSpace(string(out)), tartMinimum), "run 'brew upgrade cirruslabs/cli/tart'")
	}
	return passed("tool", "tart "+version)
}

func (t *Tart) checkSoftnet() CheckResult {
	const install = "install softnet and configure SUID: brew install cirruslabs/cli/softnet && sudo chown root:wheel $(which softnet) && sudo chmod u+s $(which softnet)"
	path, err := t.tool.runner.LookPath("softnet")
	if err != nil {
		return failed("network", "softnet is not installed (required for --net-softnet host isolation)", install)
	}
	info, err := t.statFile(path)
	if err != nil {
		return failed("network", "cannot inspect softnet binary: "+err.Error(), install)
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSetuid == 0 || !ok || sys.Uid != 0 {
		return failed("network", "softnet must be owned by root with the SUID bit needed for unattended --net-softnet", "run 'sudo chown root:wheel "+path+" && sudo chmod u+s "+path+"'")
	}
	return passed("network", "softnet isolates VMs from the host and LAN")
}

func (t *Tart) checkImage(ctx context.Context, agent, image string, own bool) CheckResult {
	all, err := t.list(ctx)
	if err != nil {
		return failed("image", "the tart VM templates could not be listed: "+err.Error(), "")
	}
	if !slices.ContainsFunc(all, func(vm tartVM) bool { return vm.Name == image }) {
		if own {
			return failed("image", "custom tart VM image "+image+" is missing", "create or pull '"+image+"' with tart")
		}
		return missing("image", "the tart VM template "+image+" is missing or out of date", setupTartFix(agent))
	}
	return passed("image", "template "+image)
}

func (t *Tart) checkCredentials(ctx context.Context, agent string) []CheckResult {
	results := []CheckResult{}
	for _, want := range []struct{ id, secret, label string }{
		{"github", "github", "GitHub credential"},
		{"agent-credential", agent, agent + " credential"},
	} {
		ok, err := t.hasSecret(ctx, tartSecretService(want.secret))
		switch {
		case err != nil:
			results = append(results, failed(want.id, "the "+want.label+" could not be checked: "+err.Error(), ""))
		case !ok:
			results = append(results, failed(want.id, "there is no "+want.label+" in macOS Keychain for tart VMs", setupTartFix(agent)))
		default:
			results = append(results, passed(want.id, want.label+" in Keychain"))
		}
	}
	return results
}
