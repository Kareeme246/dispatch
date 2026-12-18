package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

type scriptedRunner struct {
	calls [][]string
	out   map[string]string
	err   error
}

func (r *scriptedRunner) Run(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	if r.err != nil {
		return nil, []byte("HTTP 502"), r.err
	}
	return []byte(r.out[args[0]]), nil, nil
}

func (r *scriptedRunner) LookPath(file string) (string, error) { return file, nil }

var project = model.Project{Name: "app", Owner: "acme", Repo: "app", GitHost: "github.com"}

func TestCheckPrefersMergedPRAndSkipsIssueLookup(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{
		"pr": `[{"number":7,"state":"CLOSED","url":"u7","headRefOid":"a"},{"number":9,"state":"MERGED","url":"u9","headRefOid":"b"},{"number":11,"state":"OPEN","url":"u11","headRefOid":"c"}]`,
	}}
	st, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "github", IssueID: "5", Branch: "dispatch/5-ab"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !st.Delivered() || st.PRNumber != 9 || st.PRHeadOID != "b" || st.Summary() != "PR #9 merged" {
		t.Fatalf("expected the merged PR to win, got %+v", st)
	}
	if len(r.calls) != 1 || strings.Join(r.calls[0], " ") != "gh pr list -R acme/app --head dispatch/5-ab --state all --limit 10 --json number,url,state,headRefOid" {
		t.Fatalf("expected a single gh pr list call, got %v", r.calls)
	}
}

func TestOpenPRBlocksIssueClosedDelivery(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{
		"pr":    `[{"number":3,"state":"OPEN","url":"u3"}]`,
		"issue": `{"state":"CLOSED"}`,
	}}
	st, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "github", IssueID: "#5", Branch: "b"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if st.Delivered() || !st.IssueClosed || st.Summary() != "PR #3 open" {
		t.Fatalf("expected an open PR to keep the run undelivered, got %+v", st)
	}
}

func TestClosedIssueWithoutPRIsDelivered(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{"pr": "[]", "issue": `{"state":"CLOSED"}`}}
	st, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "github", IssueID: "5", Branch: "b"})
	if err != nil || !st.Delivered() || st.Summary() != "issue closed" {
		t.Fatalf("expected a closed issue to count as delivered, got %+v err=%v", st, err)
	}
}

func TestEnterpriseHostAndUnsupportedRuns(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{"pr": "[]", "issue": `{"state":"OPEN"}`}}
	ghe := model.Project{Owner: "acme", Repo: "app", GitHost: "git.acme.dev"}
	if _, err := NewChecker(r).Check(context.Background(), ghe, model.Run{Source: "github", IssueID: "5", Branch: "b"}); err != nil {
		t.Fatalf("check: %v", err)
	}
	if r.calls[0][4] != "git.acme.dev/acme/app" {
		t.Fatalf("expected HOST/OWNER/REPO for an enterprise host, got %v", r.calls[0])
	}
	if _, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "linear", IssueID: "ENG-1"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected non-GitHub runs to be unsupported, got %v", err)
	}
	if _, err := NewChecker(r).Check(context.Background(), model.Project{Name: "local"}, model.Run{Source: "github"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected projects without a GitHub repo to be unsupported, got %v", err)
	}
}

func TestGhFailureIsReported(t *testing.T) {
	r := &scriptedRunner{err: errors.New("exit 1")}
	if _, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "github", IssueID: "5", Branch: "b"}); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected gh's stderr in the error, got %v", err)
	}
}
