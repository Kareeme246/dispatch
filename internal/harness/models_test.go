package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

func TestModelCacheSurvivesRestartsAndFailedDiscovery(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	stdout, runErr := "model-a\nmodel-b\n", error(nil)
	runner := &fakeRunner{
		lookPath: map[string]string{"agy": "/bin/agy"},
		runFunc: func(context.Context, string, string, ...string) ([]byte, []byte, error) {
			return []byte(stdout), nil, runErr
		},
	}
	discover := func() []string { return NewRegistry(cfg, runner).DiscoverModels(context.Background(), "agy") }
	cached := func() []string { return NewRegistry(cfg, runner).CachedModels("agy") }

	if got := cached(); len(got) != 0 {
		t.Fatalf("expected no models before the first discovery, got %v", got)
	}
	want := []string{"model-a", "model-b"}
	if got := discover(); !slices.Equal(got, want) || !slices.Equal(cached(), want) {
		t.Fatalf("discovered %v, cached %v, want %v", got, cached(), want)
	}

	runErr = errors.New("offline")
	if got := discover(); !slices.Equal(got, want) {
		t.Fatalf("failed discovery returned %v, want cached %v", got, want)
	}
	stdout, runErr = "No models available\n", nil
	if got := discover(); !slices.Equal(got, want) {
		t.Fatalf("empty discovery returned %v, want cached %v", got, want)
	}

	stdout = "model-c\n"
	if got := discover(); !slices.Equal(got, []string{"model-c"}) || !slices.Equal(cached(), got) {
		t.Fatalf("expected the new list to replace the old one, got %v cached %v", got, cached())
	}
	leftovers, err := filepath.Glob(filepath.Join(cfg.BaseDir, "cache", "*.tmp"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v %v", leftovers, err)
	}

	if err := os.WriteFile(cfg.ModelCachePath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := cached(); len(got) != 0 {
		t.Fatalf("corrupt cache returned %v", got)
	}
	if got := discover(); !slices.Equal(got, []string{"model-c"}) || !slices.Equal(cached(), got) {
		t.Fatalf("corrupt cache was not replaced: %v cached %v", got, cached())
	}
}
