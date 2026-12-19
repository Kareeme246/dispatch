package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyLinearTeamMigratesToSources(t *testing.T) {
	tmp := t.TempDir()
	statePath := filepath.Join(tmp, "state.json")
	legacy := `{"version":1,"projects":{"app":{"name":"app","owner":"acme","repo":"app","linear_team":"ENG"}},"runs":{},"artifacts":{}}`
	if err := os.WriteFile(statePath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(statePath, filepath.Join(tmp, "runs"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()

	proj, err := s.GetProject("app")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if proj.Sources["linear"] != "ENG" || proj.LegacyLinearTeam != "" {
		t.Fatalf("expected the legacy team to read back as a linear source, got %+v", proj)
	}
	if _, err := s.UpsertProject(proj); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "linear_team") || !strings.Contains(string(data), `"linear": "ENG"`) {
		t.Fatalf("expected the state file to be rewritten in the new shape:\n%s", data)
	}
}
