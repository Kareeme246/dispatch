package sandbox

import (
	"context"
	"path/filepath"
)

func (t *Tart) Setup(ctx context.Context, agents []string, dir string, opts SetupOptions) ([]Step, error) {
	if t.goos != "darwin" || t.goarch != "arm64" {
		return nil, setupError{"tart macOS VMs require Apple Silicon macOS"}
	}
	if check := t.checkTool(ctx); !check.OK {
		return nil, setupError{check.Problem()}
	}
	for _, agent := range agents {
		if err := knownAgent(agent); err != nil {
			return nil, err
		}
	}
	settings, err := t.settings()
	if err != nil {
		return nil, err
	}
	if err := writeAssets(dir, "tart-image.sh", "tart-credential.sh"); err != nil {
		return nil, err
	}
	script := func(name string, args ...string) []string {
		return append([]string{"sh", filepath.Join(dir, name)}, args...)
	}
	steps := []Step{}
	if softnetCheck := t.checkSoftnet(); !softnetCheck.OK {
		path, err := t.tool.runner.LookPath("softnet")
		if err != nil {
			return nil, setupError{softnetCheck.Problem()}
		}
		steps = append(steps, Step{
			ID:    "softnet",
			Title: "Configure softnet SUID for host-isolated VM networking",
			Argv:  []string{"sh", "-c", "sudo chown root:wheel " + ShellQuote(path) + " && sudo chmod u+s " + ShellQuote(path)},
		})
	}
	baseImage := settings.TartBase()
	for _, agent := range agents {
		image, own := tartImageFor(settings, agent)
		if own {
			continue
		}
		needed, err := buildNeeded(opts.RebuildImages, func() CheckResult { return t.checkImage(ctx, agent, image, own) })
		if err != nil {
			return nil, err
		}
		if needed {
			steps = append(steps, Step{
				ID:    "image",
				Title: "Build the " + agent + " macOS Tart template VM",
				Argv:  script("tart-image.sh", agent, baseImage, image),
			})
		}
	}
	secrets := []string{"github"}
	secrets = append(secrets, agents...)
	for _, secret := range secrets {
		if !opts.ReplaceCredentials {
			stored, err := t.hasSecret(ctx, tartSecretService(secret))
			if err != nil {
				return nil, setupError{"the " + secret + " credential could not be checked: " + err.Error()}
			}
			if stored {
				continue
			}
		}
		steps = append(steps, Step{
			ID:    secret,
			Title: "Store the " + secret + " credential in macOS Keychain for Tart VMs",
			Argv:  script("tart-credential.sh", secret),
		})
	}
	return steps, nil
}
