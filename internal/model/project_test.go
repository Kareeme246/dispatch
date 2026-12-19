package model

import "testing"

func TestProjectSources(t *testing.T) {
	legacy := Project{Name: "app", LegacyLinearTeam: "ENG"}.Normalized()
	if scope, ok := legacy.SourceScope("Linear"); !ok || scope != "ENG" || legacy.LegacyLinearTeam != "" {
		t.Fatalf("expected linear_team to migrate into sources, got %+v", legacy)
	}
	kept := Project{Name: "app", LegacyLinearTeam: "OLD", Sources: map[string]string{"linear": "NEW"}}.Normalized()
	if kept.Sources["linear"] != "NEW" {
		t.Fatalf("expected an explicit source to win over the legacy field, got %+v", kept)
	}

	base := Project{Name: "app"}
	withJira := base.WithSource("Jira", " PROJ ").WithSource("gitlab", "")
	if base.Sources != nil || withJira.SourceSummary() != "gitlab jira=PROJ" {
		t.Fatalf("expected WithSource to copy and normalize, got base=%+v summary=%q", base, withJira.SourceSummary())
	}
	without := withJira.WithoutSource("jira").WithoutSource("gitlab")
	if without.Sources != nil || withJira.Sources["jira"] != "PROJ" {
		t.Fatalf("expected WithoutSource to copy and drop empty maps, got %+v / %+v", without, withJira)
	}
}

func TestIssueRef(t *testing.T) {
	for _, tc := range []struct{ source, id, want string }{
		{"github", "42", "#42"},
		{"github", "#42", "#42"},
		{"", "7", "#7"},
		{"linear", "ENG-1", "ENG-1"},
		{"jira", "PROJ-9", "PROJ-9"},
		{"github", "", ""},
	} {
		if got := IssueRef(tc.source, tc.id); got != tc.want {
			t.Errorf("IssueRef(%q, %q) = %q, want %q", tc.source, tc.id, got, tc.want)
		}
	}
}
