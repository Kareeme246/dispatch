package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestDeleteRunsRemovesRunsAndArtifactsOnlyForTargets(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "state.json"), filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-keep", Project: "app", Status: model.RunWorking}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-drop", Project: "app", Status: model.RunFinished}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtifact(model.Artifact{ID: "art-keep", RunID: "run-keep", Project: "app", Path: "/tmp/a"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtifact(model.Artifact{ID: "art-drop", RunID: "run-drop", Project: "app", Path: "/tmp/b"}); err != nil {
		t.Fatal(err)
	}

	if err := st.DeleteRuns([]string{"run-drop"}); err != nil {
		t.Fatalf("DeleteRuns: %v", err)
	}
	if _, err := st.GetRun("run-drop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected run-drop deleted, got err=%v", err)
	}
	if _, err := st.GetRun("run-keep"); err != nil {
		t.Fatalf("expected run-keep preserved, got err=%v", err)
	}
	arts, err := st.ListArtifacts("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 || arts[0].ID != "art-keep" {
		t.Fatalf("expected only art-keep preserved, got %+v", arts)
	}
}

func TestRemoveRunDirGuardsAgainstPathsOutsideRunsDir(t *testing.T) {
	dir := t.TempDir()
	runsDir := filepath.Join(dir, "runs")
	st, err := Open(filepath.Join(dir, "state.json"), runsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	outsideDir := filepath.Join(dir, "keep-me")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "important.txt")
	if err := os.WriteFile(outsideFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := st.RemoveRunDir(outsideDir)
	if err != nil || removed != 0 {
		t.Fatalf("expected outside dir refused cleanly, removed=%d err=%v", removed, err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file should still exist: %v", err)
	}

	validDir := filepath.Join(runsDir, "app", "run-old")
	if err := os.MkdirAll(validDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("0123456789abcdef")
	if err := os.WriteFile(filepath.Join(validDir, "prompt.md"), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err = st.RemoveRunDir(validDir)
	if err != nil {
		t.Fatalf("RemoveRunDir valid: %v", err)
	}
	if removed != int64(len(payload)) {
		t.Fatalf("expected %d bytes removed, got %d", len(payload), removed)
	}
	if _, err := os.Stat(validDir); !os.IsNotExist(err) {
		t.Fatalf("expected validDir deleted, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(runsDir, "app")); !os.IsNotExist(err) {
		t.Fatalf("expected empty project dir removed, stat err=%v", err)
	}
}

func TestListOrphanRunDirsRespectsTrackedRunsProjectAndGrace(t *testing.T) {
	dir := t.TempDir()
	runsDir := filepath.Join(dir, "runs")
	st, err := Open(filepath.Join(dir, "state.json"), runsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-tracked", Project: "app", Status: model.RunFinished}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	oldTime := now.Add(-48 * time.Hour)

	oldOrphan := filepath.Join(runsDir, "app", "run-orphan-old")
	if err := os.MkdirAll(oldOrphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldOrphan, "debug.jsonl"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldOrphan, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	freshOrphan := filepath.Join(runsDir, "app", "run-orphan-fresh")
	if err := os.MkdirAll(freshOrphan, 0o755); err != nil {
		t.Fatal(err)
	}

	otherProjOrphan := filepath.Join(runsDir, "other", "run-other-old")
	if err := os.MkdirAll(otherProjOrphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherProjOrphan, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	list, err := st.ListOrphanRunDirs("app", 24*time.Hour, now)
	if err != nil {
		t.Fatalf("ListOrphanRunDirs: %v", err)
	}
	if len(list) != 1 || list[0].RunID != "run-orphan-old" || list[0].Bytes != 5 {
		t.Fatalf("expected only run-orphan-old (5 bytes), got %+v", list)
	}
}
