package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/tools"
)

const (
	daemonUpdateCheckInterval = 24 * time.Hour
	daemonUpdateCheckTimeout  = 6 * time.Second
)

func (d *Daemon) startUpdateCheckLoop(ctx context.Context, wg *sync.WaitGroup) {
	if d.cfg == nil || !d.cfg.Updates.CheckEnabled() || isDaemonTestBinary() {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.updateCheckLoop(ctx)
	}()
}

func (d *Daemon) updateCheckLoop(ctx context.Context) {
	d.refreshUpdateCacheIfStale(ctx, tools.DefaultUpdateCheckTTL)
	ticker := time.NewTicker(daemonUpdateCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.refreshUpdateCacheIfStale(ctx, tools.DefaultUpdateCheckTTL)
		}
	}
}

func (d *Daemon) refreshUpdateCacheIfStale(ctx context.Context, ttl time.Duration) {
	if d.cfg == nil || !d.cfg.Updates.CheckEnabled() {
		return
	}
	cachePath := d.cfg.UpdateCheckPath()
	if !tools.IsUpdateCacheStale(cachePath, ttl) {
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, daemonUpdateCheckTimeout)
	defer cancel()
	mgr := tools.NewManager(d.runner)
	_ = mgr.CheckUpdateCached(checkCtx, cachePath, d.cfg.AppVersion, ttl, true)
}

func isDaemonTestBinary() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.HasSuffix(filepath.Base(exe), ".test")
}
