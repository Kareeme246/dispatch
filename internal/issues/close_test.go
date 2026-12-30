package issues

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func workflowReply(current string, states string) string {
	return `{"data":{"issue":{"id":"uuid-12","state":{"type":"` + current + `"},"team":{"states":{"nodes":[` + states + `]}}}}}`
}

const teamStates = `{"id":"s-released","type":"completed","position":5},{"id":"s-todo","type":"unstarted","position":1},
	{"id":"s-done","type":"completed","position":3},{"id":"s-canceled","type":"canceled","position":2}`

func TestLinearCloseIssue(t *testing.T) {
	cases := map[string]struct {
		read, write string
		wantState   string
		wantErr     string
	}{
		"moves to the first completed state": {read: workflowReply("started", teamStates), write: `{"data":{"issueUpdate":{"success":true}}}`, wantState: "s-done"},
		"leaves a done issue alone":          {read: workflowReply("completed", teamStates)},
		"leaves a canceled issue alone":      {read: workflowReply("canceled", teamStates)},
		"no completed state":                 {read: workflowReply("started", `{"id":"s-todo","type":"unstarted","position":1}`), wantErr: "no completed state"},
		"refused by Linear":                  {read: workflowReply("started", teamStates), write: `{"data":{"issueUpdate":{"success":false}}}`, wantState: "s-done", wantErr: "did not update ENG-12"},
		"missing issue":                      {read: `{"data":{"issue":null}}`, wantErr: "ENG-12 not found"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p, fake := newLinearForTest(t, "lin_api_secret", func(query string, _ map[string]any) (int, string) {
				if strings.HasPrefix(query, "mutation") {
					return http.StatusOK, tc.write
				}
				return http.StatusOK, tc.read
			})
			err := CloseIssue(context.Background(), guard(p), " eng-12 ")
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("got %v, want %q", err, tc.wantErr)
			}
			if fake.calls[0].variables["id"] != "ENG-12" {
				t.Fatalf("asked for %v", fake.calls[0].variables)
			}
			if tc.wantState == "" {
				if len(fake.calls) != 1 {
					t.Fatalf("expected no change, got %+v", fake.calls[1:])
				}
				return
			}
			if len(fake.calls) != 2 || fake.calls[1].variables["id"] != "uuid-12" || fake.calls[1].variables["state"] != tc.wantState {
				t.Fatalf("got calls %+v", fake.calls)
			}
		})
	}
}

func TestCloseIssueNeedsAConnectorThatCan(t *testing.T) {
	if err := CloseIssue(context.Background(), guard(NewGitHubProvider(nil)), "12"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
	p, fake := newLinearForTest(t, "lin_api_secret", func(string, map[string]any) (int, string) { return http.StatusOK, "{}" })
	if err := CloseIssue(context.Background(), guard(p), "bad id\n"); err == nil || len(fake.calls) != 0 {
		t.Fatalf("got %v after %d calls", err, len(fake.calls))
	}
}
