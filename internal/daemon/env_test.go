package daemon

import (
	"path/filepath"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func setupTestEnv(t *testing.T, fn func(dir, name string, args []string) ([]byte, []byte, error)) (*config.Config, *store.Store, *fakeRunner, *Daemon) {
	t.Helper()
	dir := shortTempDir(t)
	cfg := config.DefaultConfig(dir)
	cfg.Scheduler.PollInterval = "1h"
	cfg.Scheduler.StatusPollInterval = "1h"
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("ensure dirs: %v", err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	_, err = st.UpsertProject(model.Project{
		Name:      "dispatch",
		LocalPath: filepath.Join(dir, "repo"),
		Owner:     "acme",
		Repo:      "dispatch",
		GitHost:   "github.com",
	})
	if err != nil {
		t.Fatalf("upsert project: %v", err)
	}
	runner := &fakeRunner{fn: fn}
	d := New(cfg, st, runner)
	d.sandboxSettings = func() (config.SandboxConfig, error) { return config.SandboxConfig{Provider: model.SandboxNone}, nil }
	return cfg, st, runner, d
}
