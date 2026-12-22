package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type updateCheckRunner struct {
	calls int
	tag   string
}

func (r *updateCheckRunner) Run(_ context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
	if name == "gh" {
		r.calls++
		return []byte(r.tag + "\n"), nil, nil
	}
	return nil, nil, errors.New("unexpected")
}

func (r *updateCheckRunner) LookPath(file string) (string, error) {
	if file == "gh" {
		return "/usr/local/bin/gh", nil
	}
	return "", errors.New("not found")
}

func TestDaemonRefreshUpdateCacheIfStale(t *testing.T) {
	t.Setenv(config.NoUpdateCheckEnv, "")
	cfg := config.DefaultConfig(t.TempDir())
	cfg.AppVersion = "0.2.0"
	runner := &updateCheckRunner{tag: "v0.6.0"}
	d := New(cfg, nil, runner)

	d.refreshUpdateCacheIfStale(context.Background(), time.Hour)
	if runner.calls != 1 {
		t.Fatalf("expected 1 release fetch when cache stale, got %d", runner.calls)
	}
	cache, ok := tools.ReadUpdateCache(cfg.UpdateCheckPath())
	if !ok || cache.LatestVersion != "v0.6.0" {
		t.Fatalf("unexpected cached release: ok=%v cache=%+v", ok, cache)
	}

	d.refreshUpdateCacheIfStale(context.Background(), time.Hour)
	if runner.calls != 1 {
		t.Fatalf("expected fresh cache skipped, got calls=%d", runner.calls)
	}

	disabled := false
	cfg.Updates.Check = &disabled
	d.refreshUpdateCacheIfStale(context.Background(), 0)
	if runner.calls != 1 {
		t.Fatalf("expected disabled updates.check skipped, got calls=%d", runner.calls)
	}
}
