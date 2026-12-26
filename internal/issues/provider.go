package issues

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

var (
	ErrUnsupported   = errors.New("not supported by this connector")
	ErrUnknownSource = errors.New("unknown issue source")
	ErrAmbiguousID   = errors.New("issue ID matches more than one source")
	ErrUnresolvedID  = errors.New("no issue source recognizes this ID")
	connectorName    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
)

type ScopeOption struct {
	Scope string
	Label string
	Kind  string
}

type ScopeLister interface {
	ListScopes(ctx context.Context) ([]ScopeOption, error)
}

func ListProviderScopes(ctx context.Context, p Provider) ([]ScopeOption, error) {
	if p == nil {
		return nil, ErrUnsupported
	}
	lister, ok := Unwrap(p).(ScopeLister)
	if !ok {
		return nil, ErrUnsupported
	}
	raw, err := lister.ListScopes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ScopeOption, 0, len(raw))
	for _, opt := range raw {
		scope := strings.TrimSpace(opt.Scope)
		if !ValidScope(scope) {
			continue
		}
		label := SanitizeLine(opt.Label)
		if label == "" {
			label = scope
		}
		out = append(out, ScopeOption{
			Scope: scope,
			Label: label,
			Kind:  SanitizeLine(opt.Kind),
		})
	}
	return out, nil
}

type Provider interface {
	Name() string
	DisplayName() string
	Available() bool
	StatusNote() string
	Enabled(project model.Project) bool
	MatchesID(id string) bool
	List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error)
	Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error)
	IssueClosed(ctx context.Context, project model.Project, id string) (bool, error)
	ValidateScope(ctx context.Context, scope string) (string, error)
}

func ValidConnectorName(name string) bool {
	return connectorName.MatchString(name)
}

func IsBuiltin(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case model.SourceGitHub, model.SourceLinear, model.SourceDispatch:
		return true
	default:
		return false
	}
}

type Registry struct {
	order     []string
	providers map[string]Provider
	problems  []string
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

func NewDefaultRegistry(runner execx.Runner, cfg *config.Config, st IssueStore) *Registry {
	r := NewRegistry(
		NewGitHubProvider(runner),
		NewLinearProvider(cfg),
		NewDispatchProvider(st),
	)
	if cfg == nil {
		return r
	}
	for _, name := range sortedConnectorNames(cfg.Connectors) {
		ext, err := NewExternalProvider(name, cfg.Connectors[name])
		if err != nil {
			r.problems = append(r.problems, fmt.Sprintf("connector %q skipped: %v", name, err))
			continue
		}
		r.Register(ext)
	}
	return r
}

func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(p.Name()))
	if !ValidConnectorName(key) {
		r.problems = append(r.problems, fmt.Sprintf("connector %q skipped: invalid name", p.Name()))
		return
	}
	if _, exists := r.providers[key]; exists {
		r.problems = append(r.problems, fmt.Sprintf("connector %q skipped: name already registered", key))
		return
	}
	r.order = append(r.order, key)
	r.providers[key] = guard(p)
}

func (r *Registry) Problems() []string {
	return append([]string(nil), r.problems...)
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

func (r *Registry) Connectors() []Provider {
	return ConfigurableOnly(r.All())
}

func ConfigurableOnly(providers []Provider) []Provider {
	out := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if !IsInternal(p.Name()) {
			out = append(out, p)
		}
	}
	return out
}

func InternalLast(providers []Provider) []Provider {
	out := ConfigurableOnly(providers)
	for _, p := range providers {
		if IsInternal(p.Name()) {
			out = append(out, p)
		}
	}
	return out
}

func (r *Registry) ForProject(project model.Project) []Provider {
	out := make([]Provider, 0, len(r.order))
	for _, p := range r.All() {
		if p.Available() && p.Enabled(project) {
			out = append(out, p)
		}
	}
	return out
}

func (r *Registry) Names() []string {
	return append([]string(nil), r.order...)
}

func (r *Registry) Resolve(project model.Project, source, id string) (Provider, error) {
	if key := strings.ToLower(strings.TrimSpace(source)); key != "" {
		p, ok := r.Get(key)
		if !ok {
			return nil, fmt.Errorf("%w %q (valid: %s)", ErrUnknownSource, source, strings.Join(r.order, ", "))
		}
		return p, nil
	}
	var enabled, unused []Provider
	for _, p := range r.All() {
		if !p.Enabled(project) {
			unused = append(unused, p)
			continue
		}
		if p.MatchesID(id) {
			enabled = append(enabled, p)
		}
	}
	if len(enabled) > 1 {
		if p := ownerMatch(project, enabled, id); p != nil {
			return p, nil
		}
		if p := scopePrefixMatch(project, enabled, id); p != nil {
			return p, nil
		}
	}
	switch {
	case len(enabled) == 1:
		return enabled[0], nil
	case len(enabled) > 1:
		return nil, fmt.Errorf("%w %q (%s); pass --source", ErrAmbiguousID, id, providerNames(enabled))
	}
	var matching []Provider
	for _, p := range unused {
		if p.MatchesID(id) {
			matching = append(matching, p)
		}
	}
	switch {
	case len(matching) == 1:
		return matching[0], nil
	case len(matching) > 1:
		return nil, fmt.Errorf("%w %q (%s); pass --source", ErrAmbiguousID, id, providerNames(matching))
	default:
		return nil, fmt.Errorf("%w %q; pass --source", ErrUnresolvedID, id)
	}
}

type idOwner interface {
	OwnsID(project model.Project, id string) bool
}

func ownerMatch(project model.Project, candidates []Provider, id string) Provider {
	var found Provider
	for _, p := range candidates {
		owner, ok := Unwrap(p).(idOwner)
		if !ok || !owner.OwnsID(project, strings.TrimSpace(id)) {
			continue
		}
		if found != nil {
			return nil
		}
		found = p
	}
	return found
}

func scopePrefixMatch(project model.Project, candidates []Provider, id string) Provider {
	var found Provider
	for _, p := range candidates {
		scope, _ := project.SourceScope(p.Name())
		if prefix, _, ok := strings.Cut(scope, "/"); ok {
			scope = strings.TrimSpace(prefix)
		}
		if scope == "" || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(id)), strings.ToUpper(scope)+"-") {
			continue
		}
		if found != nil {
			return nil
		}
		found = p
	}
	return found
}

func providerNames(ps []Provider) string {
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, p.Name())
	}
	return strings.Join(names, ", ")
}
