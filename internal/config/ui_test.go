package config

import "testing"

func TestThemeAndIssueStyleSurviveReload(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Theme = "nord"
	cfg.UI.IssueMetaStyle = IssueMetaLabel
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Theme != "nord" || loaded.UI.IssueMetaStyle != IssueMetaLabel {
		t.Fatalf("expected theme and issue style to persist, got %q %q", loaded.Theme, loaded.UI.IssueMetaStyle)
	}
}
