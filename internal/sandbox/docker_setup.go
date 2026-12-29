package sandbox

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
)

var buildHosts = []string{
	"deb.debian.org", "security.debian.org", "dhi.io", "archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com",
	"github.com", "cli.github.com", "antigravity.google", "**.googleapis.com",
}

func (d *Docker) Setup(ctx context.Context, agents []string, dir string, replace bool) ([]Step, error) {
	if check := d.checkTool(ctx); !check.OK {
		return nil, setupError{check.Problem()}
	}
	for _, agent := range agents {
		if err := knownAgent(agent); err != nil {
			return nil, err
		}
	}
	settings, err := d.settings()
	if err != nil {
		return nil, err
	}
	if err := writeAssets(dir, "install.sh", "docker-image.sh", "docker-credential.sh", "docker-access.sh"); err != nil {
		return nil, err
	}
	script := func(name string, args ...string) []string {
		return append([]string{"sh", filepath.Join(dir, name)}, args...)
	}
	steps := []Step{}
	if !d.checkService(ctx).OK {
		steps = append(steps, Step{ID: "login", Title: "Sign in to Docker", Argv: []string{"sbx", "login"}})
	}
	if !d.checkNetwork(ctx).OK {
		steps = append(steps, Step{ID: "network", Title: "Check the network policy", Argv: script("docker-access.sh", "network")})
	}
	for _, agent := range agents {
		if image, own := imageFor(settings, agent); !own {
			hosts := strings.Join(append(slices.Clone(registryHosts), buildHosts...), ",")
			steps = append(steps, Step{ID: "image", Title: "Build the " + agent + " image", Argv: script("docker-image.sh", agent, dockerKits[agent], image, hosts, filepath.Join(dir, "install.sh"))})
		}
	}
	out, err := d.output(ctx, commandLimit, "secret", "ls", "--global", "--quiet")
	have := strings.Fields(string(out))
	secrets := []string{"github"}
	for _, agent := range agents {
		secrets = append(secrets, dockerSecrets[agent])
	}
	for _, secret := range secrets {
		if replace || err != nil || !slices.Contains(have, secret) {
			steps = append(steps, Step{ID: secret, Title: "Set the credential " + secret, Argv: script("docker-credential.sh", secret)})
		}
	}
	return append(steps, Step{ID: "access", Title: "Close what sandboxes can use on this machine", Argv: script("docker-access.sh", "settings")}), nil
}
