package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type updateCheckRunner struct {
	calls atomic.Int32
	tag   string
}

func (r *updateCheckRunner) Run(_ context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
	if name == "gh" {
		r.calls.Add(1)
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

func TestDaemonRefreshesDailyAndHonoursLiveOptOut(t *testing.T) {
	t.Setenv(config.NoUpdateCheckEnv, "")
	cfg := config.DefaultConfig(t.TempDir())
	cfg.AppVersion = "0.2.0"
	setCheck := func(enabled bool) {
		t.Helper()
		stored := config.DefaultConfig(cfg.BaseDir)
		stored.Updates.Check = &enabled
		if err := stored.Save(); err != nil {
			t.Fatal(err)
		}
	}
	runner := &updateCheckRunner{tag: "v0.6.0"}
	d := New(cfg, nil, runner)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var wg sync.WaitGroup
		d.startUpdateCheckLoop(ctx, &wg)
		expect := func(after time.Duration, calls int) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			if int(runner.calls.Load()) != calls {
				t.Fatalf("release lookups = %d, want %d", runner.calls.Load(), calls)
			}
		}
		expect(time.Minute, 1)
		expect(23*time.Hour, 1)
		expect(2*time.Hour, 2)
		setCheck(false)
		expect(72*time.Hour, 2)
		setCheck(true)
		expect(time.Hour, 3)
		cancel()
		wg.Wait()
	})

	cache, ok := tools.ReadUpdateCache(cfg.UpdateCheckPath())
	if !ok || cache.LatestVersion != "v0.6.0" {
		t.Fatalf("unexpected cached release: ok=%v cache=%+v", ok, cache)
	}
}

func TestDaemonSkipsUpdateLookupsForDevBuilds(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	cfg.AppVersion = "v0.4.0-3-gabc1234"
	runner := &updateCheckRunner{tag: "v0.6.0"}
	var wg sync.WaitGroup
	New(cfg, nil, runner).startUpdateCheckLoop(t.Context(), &wg)
	wg.Wait()
	if runner.calls.Load() != 0 {
		t.Fatalf("release lookups = %d, want 0", runner.calls.Load())
	}
}
