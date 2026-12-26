package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	updateCheckPollInterval = time.Hour
	updateCheckTimeout      = 6 * time.Second
)

func (d *Daemon) startUpdateCheckLoop(ctx context.Context, wg *sync.WaitGroup) {
	if tools.IsDevVersion(d.cfg.AppVersion) {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.updateCheckLoop(ctx)
	}()
}

func (d *Daemon) updateCheckLoop(ctx context.Context) {
	ticker := time.NewTicker(updateCheckPollInterval)
	defer ticker.Stop()
	for {
		d.refreshUpdateCacheIfStale(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Daemon) refreshUpdateCacheIfStale(ctx context.Context) {
	if !config.UpdateChecksEnabled(d.cfg.BaseDir) {
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	_ = tools.NewManager(d.runner).CheckUpdateCached(checkCtx, d.cfg.UpdateCheckPath(), d.cfg.AppVersion, tools.DefaultUpdateCheckTTL, false)
}
