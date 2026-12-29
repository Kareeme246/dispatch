package config

import (
	"os"
	"sync"
	"testing"
)

func TestMasterIDIsStableAndPrivate(t *testing.T) {
	cfg := DefaultConfig(t.TempDir())
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			id, err := cfg.MasterID()
			if err != nil {
				t.Errorf("master id: %v", err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	for _, id := range ids {
		if !ValidMasterID(id) || id != ids[0] {
			t.Fatalf("expected one valid ID, got %v", ids)
		}
	}
	info, err := os.Stat(cfg.MasterIDPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600, got %v err=%v", info, err)
	}
	if err := os.WriteFile(cfg.MasterIDPath(), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.MasterID(); err == nil {
		t.Fatal("a damaged ID must be reported, not replaced")
	}
}
