package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestInspectPRChecksClassifiesRollup(t *testing.T) {
	proj := model.Project{Owner: "acme", Repo: "dispatch"}

	cases := []struct {
		name        string
		payload     string
		wantPending int
		wantPassed  int
		wantFailed  int
		wantBlocked bool
		wantSummary string
	}{
		{
			name:        "pending check run and status context",
			payload:     `{"state":"OPEN","mergeStateStatus":"UNKNOWN","statusCheckRollup":[{"name":"ci/test","status":"IN_PROGRESS","conclusion":""},{"context":"lint","state":"PENDING"},{"name":"build","status":"COMPLETED","conclusion":"SUCCESS"}]}`,
			wantPending: 2,
			wantPassed:  1,
			wantFailed:  0,
			wantBlocked: false,
			wantSummary: "1 passed, 2 pending",
		},
		{
			name:        "failing check run and status error",
			payload:     `{"state":"OPEN","mergeStateStatus":"UNSTABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE"},{"context":"sec","state":"ERROR"},{"name":"skip","status":"COMPLETED","conclusion":"SKIPPED"}]}`,
			wantPending: 0,
			wantPassed:  1,
			wantFailed:  2,
			wantBlocked: false,
			wantSummary: "1 passed, 2 failed",
		},
		{
			name:        "all passed but merge blocked",
			payload:     `{"state":"OPEN","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"},{"context":"review","state":"SUCCESS"}]}`,
			wantPending: 0,
			wantPassed:  2,
			wantFailed:  0,
			wantBlocked: true,
			wantSummary: "2 passed",
		},
		{
			name:        "no checks reported",
			payload:     `{"state":"OPEN","mergeStateStatus":"CLEAN","statusCheckRollup":[]}`,
			wantPending: 0,
			wantPassed:  0,
			wantFailed:  0,
			wantBlocked: false,
			wantSummary: "no checks (clean)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &scriptedRunner{out: map[string]string{"pr": tc.payload}}
			got, err := NewChecker(r).InspectPRChecks(context.Background(), proj, 42)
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
			if got.IsMergeBlocked() != tc.wantBlocked {
				t.Fatalf("IsMergeBlocked = %v, want %v", got.IsMergeBlocked(), tc.wantBlocked)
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
	if _, err := checker.InspectPRChecks(context.Background(), model.Project{}, 42); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	if _, err := checker.InspectPRChecks(context.Background(), model.Project{Owner: "a", Repo: "b"}, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for pr 0, got %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected no gh calls when unsupported, got %v", r.calls)
	}
	if !strings.Contains((PRChecks{FailedNames: []string{"lint"}}).Summary(), "no checks") {
		t.Fatalf("unexpected empty summary")
	}
}
