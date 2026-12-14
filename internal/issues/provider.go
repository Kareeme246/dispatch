package issues

import (
	"context"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

type Provider interface {
	Name() string
	Available() bool
	StatusNote() string
	List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error)
	Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error)
}

type Registry struct {
	order     []string
	providers map[string]Provider
}

func NewRegistry(providers ...Provider) *Registry {
	r := &Registry{
		providers: make(map[string]Provider),
	}
	for _, p := range providers {
		r.Register(p)
	}
	return r
}

func NewDefaultRegistry(runner execx.Runner, cfg *config.Config) *Registry {
	var linearCfg config.LinearConfig
	if cfg != nil {
		linearCfg = cfg.Linear
	}
	return NewRegistry(
		NewGitHubProvider(runner),
		NewLinearProvider(linearCfg),
	)
}

func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(p.Name()))
	if key == "" {
		return
	}
	if _, exists := r.providers[key]; !exists {
		r.order = append(r.order, key)
	}
	r.providers[key] = p
}

func (r *Registry) Get(name string) (Provider, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	p, ok := r.providers[key]
	return p, ok
}

func (r *Registry) All() []Provider {
	out := make([]Provider, 0, len(r.order))
	for _, key := range r.order {
		if p, ok := r.providers[key]; ok {
			out = append(out, p)
		}
	}
	return out
}

func (r *Registry) List() []Provider {
	return r.All()
}
