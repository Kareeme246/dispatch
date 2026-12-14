package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestStoreProjectsRunsQueueAndArtifacts(t *testing.T) {
	tmp := t.TempDir()
	s, err := Open(filepath.Join(tmp, "state.json"), filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = s.Close() }()

	proj, err := s.UpsertProject(model.Project{
		Name:      "dispatch",
		LocalPath: "/tmp/dispatch",
		RemoteURL: "git@github.com:acme/dispatch.git",
		GitHost:   "github.com",
		Owner:     "acme",
		Repo:      "dispatch",
		HostPaths: map[string]string{"worker1": "~/projects/dispatch"},
	})
	if err != nil {
		t.Fatalf("UpsertProject failed: %v", err)
	}
	gotProj, err := s.GetProject("dispatch")
	if err != nil {
		t.Fatalf("GetProject failed: %v", err)
	}
	if gotProj.HostPaths["worker1"] != "~/projects/dispatch" || proj.RepoSlug() != "acme/dispatch" {
		t.Fatalf("unexpected project: %+v", gotProj)
	}

	t1 := time.Now().UTC()
	rLow, err := s.CreateRun(model.Run{
		ID:             "run-low",
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "1",
		IssueTitle:     "Low priority",
		Task:           model.TaskImplement,
		Harness:        "claude",
		Model:          "opus",
		Effort:         "high",
		Subagents:      model.SubagentsNone,
		RequestedHost:  "auto",
		Priority:       model.PriorityLow,
		DeliveryMethod: "human-review",
		Status:         model.RunQueued,
		CreatedAt:      t1,
	})
	if err != nil {
		t.Fatalf("CreateRun low failed: %v", err)
	}
	_, err = s.CreateRun(model.Run{
		ID:             "run-crit",
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "2",
		IssueTitle:     "Critical",
		Task:           model.TaskDesign,
		DesignHook:     "lavish-axi",
		Harness:        "agy",
		Model:          "gemini-3-pro",
		Effort:         "high",
		Subagents:      model.SubagentsSmall,
		RequestedHost:  "auto",
		Priority:       model.PriorityCritical,
		DeliveryMethod: "lavish-axi",
		Status:         model.RunQueued,
		CreatedAt:      t1.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("CreateRun crit failed: %v", err)
	}

	queued, err := s.ListQueuedRuns()
	if err != nil {
		t.Fatalf("ListQueuedRuns failed: %v", err)
	}
	if len(queued) != 2 || queued[0].ID != "run-crit" || queued[1].ID != "run-low" {
		t.Fatalf("expected critical first in queue, got %+v", queued)
	}

	if err := s.AppendEvent(rLow.RunDir, model.RunEvent{
		RunID:   rLow.ID,
		Type:    "status",
		Status:  model.RunWorking,
		Message: "started",
		Source:  "osc7501",
	}); err != nil {
		t.Fatalf("AppendEvent failed: %v", err)
	}
	evs, err := s.ReadEvents(rLow.RunDir)
	if err != nil || len(evs) != 1 || evs[0].Status != model.RunWorking {
		t.Fatalf("unexpected events: %+v, err=%v", evs, err)
	}

	artPath := filepath.Join(rLow.ArtifactDir, "board.html")
	if err := os.WriteFile(artPath, []byte("<html></html>"), 0o644); err != nil {
		t.Fatalf("write artifact failed: %v", err)
	}
	arts, err := s.SyncRunArtifacts(rLow)
	if err != nil || len(arts) != 1 || arts[0].Kind != "lavish-html" {
		t.Fatalf("unexpected synced artifacts: %+v, err=%v", arts, err)
	}

	rawState, err := os.ReadFile(filepath.Join(tmp, "state.json"))
	if err != nil || len(rawState) == 0 {
		t.Fatalf("expected readable state.json, err=%v", err)
	}
	if err := os.Remove(filepath.Join(tmp, "state.json")); err != nil {
		t.Fatalf("remove state.json: %v", err)
	}
	rebuilt, err := Open(filepath.Join(tmp, "state.json"), filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	gotRun, err := rebuilt.GetRun("run-crit")
	if err != nil || gotRun.IssueTitle != "Critical" {
		t.Fatalf("expected run rebuilt from manifest.json, got %+v err=%v", gotRun, err)
	}
}

func TestSeenRunsPersistAcrossOpens(t *testing.T) {
	tmp := t.TempDir()
	statePath := filepath.Join(tmp, "state.json")
	s, err := Open(statePath, filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	seen, err := s.SeenRuns()
	if err != nil || len(seen) != 0 {
		t.Fatalf("expected no seen runs initially, got %v err=%v", seen, err)
	}
	if err := s.MarkRunSeen("run-1"); err != nil {
		t.Fatalf("MarkRunSeen failed: %v", err)
	}
	first, _ := s.SeenRuns()
	if err := s.MarkRunSeen("run-1"); err != nil {
		t.Fatalf("repeat MarkRunSeen failed: %v", err)
	}

	reopened, err := Open(statePath, filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	again, err := reopened.SeenRuns()
	if err != nil || len(again) != 1 || !again["run-1"].Equal(first["run-1"]) {
		t.Fatalf("expected run-1 seen once and kept across opens, got %v err=%v", again, err)
	}
}
