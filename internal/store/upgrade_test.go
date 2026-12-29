package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

const oldState = `{"version":1,"epoch":"e1","rev":3,"projects":{},"runs":{"old":{"id":"old","project":"app","status":"parked","worktree_path":"/wt/1"}},"artifacts":{}}`

func TestOldRunsGetNoSandboxOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(oldState), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.GetRun("old")
	if err != nil || old.Sandbox.Provider != model.SandboxNone {
		t.Fatalf("expected none, got %+v, %v", old.Sandbox, err)
	}
	if epoch, _ := s.Epoch(); epoch != "e1" {
		t.Fatalf("the upgrade changed the epoch to %s", epoch)
	}
	err = s.update(func(st *persistedState) error {
		st.Runs["later"] = model.Run{ID: "later"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if later, _ := s.GetRun("later"); later.Sandbox.Provider != "" {
		t.Fatalf("a run saved after the upgrade must not become a host run by itself, got %+v", later.Sandbox)
	}
}

func TestRunsWithoutAProviderAreNotTakenIn(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "state.json"), filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	epoch, _ := s.Epoch()
	prepare := func(model.Run) error { return nil }
	for _, provider := range []model.SandboxProvider{"", "podman"} {
		run := model.Run{ID: "r", Project: "app", MasterID: testMaster, Sandbox: model.RunSandbox{Provider: provider}}
		if _, _, created, err := s.Submit(Submission{Run: run, Epoch: epoch, MaxRuns: 1, HasHarness: true, Prepare: prepare}); err == nil || created {
			t.Fatalf("submit took a run with provider %q", provider)
		}
		if _, created, err := s.Import(run, prepare); err == nil || created {
			t.Fatalf("import took a run with provider %q", provider)
		}
	}
}
