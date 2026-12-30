package sandbox

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"gopkg.in/yaml.v3"
)

const LoginStep = "login"

type Step struct {
	ID    string
	Title string
	Argv  []string
}

type SetupOptions struct {
	RebuildImages      bool
	ReplaceCredentials bool
	AfterLogin         bool
}

type installer interface {
	Setup(ctx context.Context, agents []string, dir string, opts SetupOptions) ([]Step, error)
}

func SetupSteps(ctx context.Context, provider model.SandboxProvider, settings func() (config.SandboxConfig, error), agents []string, dir string, opts SetupOptions) ([]Step, error) {
	tool, err := New(provider, OSRunner{}, settings)
	if err != nil {
		return nil, err
	}
	setup, ok := tool.(installer)
	if !ok {
		return nil, fmt.Errorf("%s sandboxes cannot be set up", provider)
	}
	return setup.Setup(ctx, agents, dir, opts)
}

func buildNeeded(rebuild bool, check func() CheckResult) (bool, error) {
	if rebuild {
		return true, nil
	}
	result := check()
	if result.OK || result.Missing {
		return result.Missing, nil
	}
	return false, setupError{result.Problem()}
}

func (o *OpenShell) Setup(ctx context.Context, agents []string, dir string, opts SetupOptions) ([]Step, error) {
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
		needed, err := buildNeeded(opts.RebuildImages, func() CheckResult { return o.checkImage(ctx, agent, image, own) })
		if err != nil {
			return nil, err
		}
		if needed {
			steps = append(steps, Step{ID: "image", Title: "Build the " + agent + " image", Argv: []string{
				"docker", "build", "--pull", "--no-cache", "--build-arg", "AGENT=" + agent, "-t", image, dir,
			}})
		}
	}
	for _, provider := range providers {
		if o.profileIsSet(ctx, provider) {
			continue
		}
		steps = append(steps, Step{ID: "profile", Title: "Set the network rules for " + provider, Argv: []string{
			"sh", filepath.Join(dir, "profile.sh"), provider, filepath.Join(dir, provider+".yaml"),
		}})
	}
	have, err := openShellPages[openShellCredential](ctx, o.tool, "provider", "providers")
	if err != nil {
		return nil, err
	}
	for _, provider := range providers {
		if !opts.ReplaceCredentials && slices.ContainsFunc(have, func(c openShellCredential) bool { return c.usable(provider) }) {
			continue
		}
		steps = append(steps, Step{ID: provider, Title: "Set the credential " + provider, Argv: []string{
			"sh", filepath.Join(dir, "credential.sh"), provider,
		}})
	}
	return steps, nil
}

func (o *OpenShell) profileIsSet(ctx context.Context, provider string) bool {
	exported, err := o.tool.output(ctx, commandLimit, nil, "provider", "profile", "export", provider)
	if err != nil {
		return false
	}
	have, haveErr := profileRules(exported)
	want, wantErr := profileRules(asset(provider + ".yaml"))
	return haveErr == nil && wantErr == nil && reflect.DeepEqual(have, want)
}

func profileRules(data []byte) (any, error) {
	var profile map[string]any
	if err := yaml.Unmarshal(data, &profile); err != nil {
		return nil, err
	}
	for _, gatewayKey := range []string{"resource_version", "source", "scope", "annotations"} {
		delete(profile, gatewayKey)
	}
	return withoutDefaults(profile), nil
}

func withoutDefaults(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, field := range value {
			if field = withoutDefaults(field); isDefault(field) {
				delete(value, key)
			} else {
				value[key] = field
			}
		}
	case []any:
		for i := range value {
			value[i] = withoutDefaults(value[i])
		}
	}
	return value
}

func isDefault(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case map[string]any:
		return len(value) == 0
	case []any:
		return len(value) == 0
	default:
		return reflect.ValueOf(value).IsZero()
	}
}

type setupError struct{ problem string }

func (e setupError) Error() string { return e.problem }
