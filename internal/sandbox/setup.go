package sandbox

import (
	"context"
	"path/filepath"
	"slices"
)

type Step struct {
	ID    string
	Title string
	Argv  []string
}

func (o *OpenShell) Setup(ctx context.Context, agents []string, dir string) ([]Step, error) {
	for _, check := range []CheckResult{o.checkTool(ctx), o.checkGateway(ctx), o.checkDriver(ctx)} {
		if !check.OK {
			return nil, setupError{check.Problem()}
		}
	}
	files := []string{"install.sh", "Dockerfile", "profile.sh", "credential.sh"}
	providers := []string{githubProvider}
	for _, agent := range agents {
		if err := knownAgent(agent); err != nil {
			return nil, err
		}
		if provider := agentProviders[agent]; !slices.Contains(providers, provider) {
			providers = append(providers, provider)
		}
	}
	for _, provider := range providers {
		files = append(files, provider+".yaml")
	}
	if err := writeAssets(dir, files...); err != nil {
		return nil, err
	}
	settings, err := o.settings()
	if err != nil {
		return nil, err
	}
	steps := []Step{}
	for _, agent := range agents {
		image, own := imageFor(settings, agent)
		if own {
			continue
		}
		steps = append(steps, Step{ID: "image", Title: "Build the " + agent + " image", Argv: []string{
			"docker", "build", "--pull", "--no-cache", "--build-arg", "AGENT=" + agent, "-t", image, dir,
		}})
	}
	for _, provider := range providers {
		steps = append(steps, Step{ID: "profile", Title: "Set the network rules for " + provider, Argv: []string{
			"sh", filepath.Join(dir, "profile.sh"), provider, filepath.Join(dir, provider+".yaml"),
		}})
	}
	for _, provider := range providers {
		steps = append(steps, Step{ID: provider, Title: "Set the credential " + provider, Argv: []string{
			"sh", filepath.Join(dir, "credential.sh"), provider,
		}})
	}
	return steps, nil
}

type setupError struct{ problem string }

func (e setupError) Error() string { return e.problem }
