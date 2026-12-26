package config

import "testing"

func TestUpdateKeepsSettingsChangedOnDiskSinceLoad(t *testing.T) {
	dir := t.TempDir()
	held, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if err := other.Update(func(c *Config) { c.Updates.Check = &off }); err != nil {
		t.Fatal(err)
	}
	if err := held.Update(func(c *Config) { c.UI.IssueMetaStyle = IssueMetaLabel }); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Updates.CheckEnabled() {
		t.Error("updates.check set elsewhere was overwritten")
	}
	if got.UI.IssueMetaStyle != IssueMetaLabel || held.UI.IssueMetaStyle != IssueMetaLabel {
		t.Errorf("issue_meta_style: disk %q, memory %q", got.UI.IssueMetaStyle, held.UI.IssueMetaStyle)
	}
}
