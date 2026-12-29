package daemon

import (
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func newDeliveryChecker(cfg *config.Config, runner execx.Runner, reg *issues.Registry) *delivery.Checker {
	if cfg.IsServer() {
		return delivery.NewReportedChecker(runner)
	}
	checker := delivery.NewChecker(runner)
	for _, p := range reg.All() {
		if p.Name() != model.SourceGitHub {
			checker.Track(p.Name(), p)
		}
	}
	return checker
}
