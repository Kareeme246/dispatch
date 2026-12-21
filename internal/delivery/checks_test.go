package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestInspectPRChecksClassifiesRollup(t *testing.T) {
	repo := RepoArg(model.Project{Owner: "acme", Repo: "dispatch"})

	cases := []struct {
		name        string
		payload     string
		wantPending int
		wantPassed  int
		wantFailed  int
		wantSummary string
	}{
		{
			name:        "pending check run and status context",
			payload:     `{"state":"OPEN","mergeStateStatus":"UNKNOWN","statusCheckRollup":[{"name":"ci/test","status":"IN_PROGRESS","conclusion":""},{"context":"lint","state":"PENDING"},{"name":"build","status":"COMPLETED","conclusion":"SUCCESS"}]}`,
			wantPending: 2,
			wantPassed:  1,
			wantFailed:  0,
			wantSummary: "1 passed, 2 pending",
		},
		{
			name:        "failing check run and status error",
			payload:     `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE"},{"context":"sec","state":"ERROR"},{"name":"skip","status":"COMPLETED","conclusion":"SKIPPED"}]}`,
			wantPending: 0,
			wantPassed:  1,
			wantFailed:  2,
			wantSummary: "1 passed, 2 failed",
		},
		{
			name:        "all passed but merge blocked",
			payload:     `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"},{"context":"review","state":"SUCCESS"}]}`,
			wantPending: 0,
			wantPassed:  2,
			wantFailed:  0,
			wantSummary: "2 passed",
		},
		{
			name:        "no checks reported",
			payload:     `{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[]}`,
			wantPending: 0,
			wantPassed:  0,
			wantFailed:  0,
			wantSummary: "no checks (clean)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &scriptedRunner{out: map[string]string{"pr": tc.payload}}
			got, err := NewChecker(r).InspectPRChecks(context.Background(), repo, 42)
			if err != nil {
				t.Fatalf("InspectPRChecks: %v", err)
			}
			if len(r.calls) != 1 || strings.Join(r.calls[0], " ") != "gh pr view 42 -R acme/dispatch --json state,mergeStateStatus,statusCheckRollup" {
				t.Fatalf("unexpected gh call: %v", r.calls)
			}
			if got.Pending != tc.wantPending || got.Passed != tc.wantPassed || got.Failed != tc.wantFailed {
				t.Fatalf("counts = (pass:%d pend:%d fail:%d), want (%d %d %d)",
					got.Passed, got.Pending, got.Failed, tc.wantPassed, tc.wantPending, tc.wantFailed)
			}
			if got.Summary() != tc.wantSummary {
				t.Fatalf("Summary = %q, want %q", got.Summary(), tc.wantSummary)
			}
		})
	}
}

func TestInspectPRChecksUnsupported(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{}}
	checker := NewChecker(r)
	if _, err := checker.InspectPRChecks(context.Background(), "a/b", 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for pr 0, got %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected no gh calls when unsupported, got %v", r.calls)
	}
	if !strings.Contains((PRChecks{FailedNames: []string{"lint"}}).Summary(), "no checks") {
		t.Fatalf("unexpected empty summary")
	}
}

func TestEvaluateOpenPRWaitsUntilMergedOrFailing(t *testing.T) {
	cases := []struct {
		name        string
		payload     string
		wantMerged  bool
		wantWaiting bool
		wantReason  string
	}{
		{"merged after list said open", `{"state":"MERGED","mergeStateStatus":"UNKNOWN","statusCheckRollup":[]}`, true, false, "merged"},
		{"failing check fails fast", `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE"}]}`, false, false, "failing CI checks: unit"},
		{"merge conflict fails fast", `{"state":"OPEN","mergeStateStatus":"DIRTY","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"}]}`, false, false, "merge conflicts"},
		{"pending checks wait", `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"ci","status":"QUEUED"}]}`, false, true, "CI checks still running"},
		{"no checks yet wait", `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[]}`, false, true, "no checks reported yet"},
		{"green but unmerged waits for auto-merge", `{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"}]}`, false, true, "waiting for it to merge"},
		{"closed fails", `{"state":"CLOSED","mergeStateStatus":"UNKNOWN","statusCheckRollup":[]}`, false, false, "closed without merging"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checks, err := ParsePRChecks([]byte(tc.payload))
			if err != nil {
				t.Fatal(err)
			}
			merged, waiting, reason := EvaluateOpenPR(7, checks)
			if merged != tc.wantMerged || waiting != tc.wantWaiting || !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("EvaluateOpenPR = (%v, %v, %q), want (%v, %v, ...%q)", merged, waiting, reason, tc.wantMerged, tc.wantWaiting, tc.wantReason)
			}
		})
	}
}
