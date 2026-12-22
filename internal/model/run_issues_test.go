package model

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRunAllIssuesBackwardCompatible(t *testing.T) {
	legacy := Run{
		Source:     "github",
		IssueID:    "#42",
		IssueTitle: "Legacy single issue",
	}
	got := legacy.AllIssues()
	want := []RunIssue{{Source: "github", ID: "42", Title: "Legacy single issue"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllIssues() = %+v, want %+v", got, want)
	}
	if legacy.IsMultiIssue() {
		t.Fatalf("expected legacy run not to be multi-issue")
	}
	if legacy.AdditionalIssueCount() != 0 {
		t.Fatalf("expected AdditionalIssueCount 0, got %d", legacy.AdditionalIssueCount())
	}
	if legacy.IssueBadge() != "#42" {
		t.Fatalf("IssueBadge() = %q, want #42", legacy.IssueBadge())
	}
	if !reflect.DeepEqual(legacy.IssueRefs(), []string{"#42"}) {
		t.Fatalf("IssueRefs() = %+v, want [#42]", legacy.IssueRefs())
	}

	empty := Run{}
	if len(empty.AllIssues()) != 0 || empty.IsMultiIssue() || empty.AdditionalIssueCount() != 0 || empty.IssueBadge() != "" || len(empty.IssueRefs()) != 0 {
		t.Fatalf("expected empty run helpers to return zero values")
	}
}

func TestRunMultiIssueHelpersAndJSONRoundTrip(t *testing.T) {
	run := Run{
		ID:         "run-multi",
		Project:    "dispatch",
		Source:     "linear",
		IssueID:    "OFF-19",
		IssueTitle: "Multi-issue dispatch",
		Issues: []RunIssue{
			{Source: "Linear", ID: "OFF-19", Title: "Multi-issue dispatch", URL: "https://linear.app/off/issue/OFF-19"},
			{Source: "linear", ID: "OFF-20", Title: "Split view"},
			{Source: "github", ID: "#42", Title: "GitHub follow-up"},
			{Source: "linear", ID: "off-19", Title: "duplicate should be ignored"},
		},
	}

	raw, err := json.Marshal(run)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Run
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	all := decoded.AllIssues()
	if len(all) != 3 {
		t.Fatalf("expected 3 deduplicated issues, got %+v", all)
	}
	if !decoded.IsMultiIssue() {
		t.Fatalf("expected IsMultiIssue true")
	}
	if decoded.AdditionalIssueCount() != 2 {
		t.Fatalf("expected AdditionalIssueCount 2, got %d", decoded.AdditionalIssueCount())
	}
	if decoded.IssueBadge() != "OFF-19 +2" {
		t.Fatalf("IssueBadge() = %q, want OFF-19 +2", decoded.IssueBadge())
	}
	wantRefs := []string{"OFF-19", "OFF-20", "#42"}
	if !reflect.DeepEqual(decoded.IssueRefs(), wantRefs) {
		t.Fatalf("IssueRefs() = %+v, want %+v", decoded.IssueRefs(), wantRefs)
	}
}

func TestNormalizeDispatchIssues(t *testing.T) {
	single := NormalizeDispatchIssues(DispatchRequest{
		Source:     "GitHub",
		IssueID:    " #7 ",
		IssueTitle: " Fix bug ",
	})
	wantSingle := []RunIssue{{Source: "github", ID: "7", Title: "Fix bug"}}
	if !reflect.DeepEqual(single, wantSingle) {
		t.Fatalf("single normalize = %+v, want %+v", single, wantSingle)
	}

	multi := NormalizeDispatchIssues(DispatchRequest{
		Source:     "linear",
		IssueID:    "OFF-19",
		IssueTitle: "Primary title",
		Issues: []RunIssue{
			{Source: "LINEAR", ID: "OFF-19"},
			{Source: "linear", ID: "OFF-20", Title: "Second"},
			{Source: "linear", ID: "off-20", URL: "https://linear.app/off/issue/OFF-20"},
			{Source: "github", ID: "#99", Title: "GH issue"},
			{Source: "", ID: "   "},
		},
	})
	wantMulti := []RunIssue{
		{Source: "linear", ID: "OFF-19", Title: "Primary title"},
		{Source: "linear", ID: "OFF-20", Title: "Second", URL: "https://linear.app/off/issue/OFF-20"},
		{Source: "github", ID: "99", Title: "GH issue"},
	}
	if !reflect.DeepEqual(multi, wantMulti) {
		t.Fatalf("multi normalize = %+v, want %+v", multi, wantMulti)
	}

	sharedDefault := NormalizeDispatchIssues(DispatchRequest{
		Source: "linear",
		Issues: []RunIssue{
			{ID: "OFF-1"},
			{ID: "OFF-2"},
		},
	})
	wantShared := []RunIssue{
		{Source: "linear", ID: "OFF-1"},
		{Source: "linear", ID: "OFF-2"},
	}
	if !reflect.DeepEqual(sharedDefault, wantShared) {
		t.Fatalf("shared default normalize = %+v, want %+v", sharedDefault, wantShared)
	}

	prependedPrimary := NormalizeDispatchIssues(DispatchRequest{
		Source:     "github",
		IssueID:    "1",
		IssueTitle: "First",
		Issues: []RunIssue{
			{Source: "github", ID: "2", Title: "Second"},
		},
	})
	wantPrepended := []RunIssue{
		{Source: "github", ID: "1", Title: "First"},
		{Source: "github", ID: "2", Title: "Second"},
	}
	if !reflect.DeepEqual(prependedPrimary, wantPrepended) {
		t.Fatalf("prepended primary normalize = %+v, want %+v", prependedPrimary, wantPrepended)
	}
}
