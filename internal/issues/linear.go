package issues

import (
	"context"
	"fmt"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const linearStatusNote = "Phase 2: Linear provider interface ready (configure linear.enabled in ~/.dispatch/config.yaml)"

type LinearProvider struct {
	cfg config.LinearConfig
}

func NewLinearProvider(cfg config.LinearConfig) *LinearProvider {
	return &LinearProvider{cfg: cfg}
}

func (l *LinearProvider) Name() string {
	return "linear"
}

func (l *LinearProvider) Available() bool {
	return l.cfg.Enabled
}

func (l *LinearProvider) StatusNote() string {
	return linearStatusNote
}

func (l *LinearProvider) List(_ context.Context, _ model.Project, _ string, _ int) ([]model.Issue, error) {
	return []model.Issue{}, nil
}

func (l *LinearProvider) Get(_ context.Context, _ model.Project, id string) (*model.IssueDetail, error) {
	return nil, fmt.Errorf("linear provider is not yet enabled for issue %q (%s)", id, linearStatusNote)
}
