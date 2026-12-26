package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/issues"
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
	if _, err := NewChecker(r).Check(context.Background(), model.Project{Name: "local"}, model.Run{Source: "linear", IssueID: "ENG-1"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected an untracked source without a repo to be unsupported, got %v", err)
	}
	if _, err := NewChecker(r).Check(context.Background(), model.Project{Name: "local"}, model.Run{Source: "github"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected projects without a GitHub repo to be unsupported, got %v", err)
	}
}

type fakeTracker struct {
	closed bool
	err    error
	ids    []string
}

func (f *fakeTracker) IssueClosed(_ context.Context, _ model.Project, id string) (bool, error) {
	f.ids = append(f.ids, id)
	return f.closed, f.err
}

func TestTrackedSourcesUseTheirConnector(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{"pr": "[]"}}
	tracker := &fakeTracker{closed: true}
	c := NewChecker(r)
	c.Track("Linear", tracker)
	st, err := c.Check(context.Background(), project, model.Run{Source: "linear", IssueID: "ENG-1", Branch: "dispatch/eng-1-ab"})
	if err != nil || !st.Delivered() || st.Summary() != "issue closed" {
		t.Fatalf("expected a closed Linear issue with no PR to be delivered, got %+v err=%v", st, err)
	}
	if len(r.calls) != 1 || r.calls[0][1] != "pr" || len(tracker.ids) != 1 || tracker.ids[0] != "ENG-1" {
		t.Fatalf("expected one PR lookup then the tracker, got calls=%v ids=%v", r.calls, tracker.ids)
	}

	r = &scriptedRunner{out: map[string]string{"pr": `[{"number":4,"state":"OPEN","url":"u4"}]`}}
	c = NewChecker(r)
	c.Track("linear", tracker)
	st, err = c.Check(context.Background(), project, model.Run{Source: "linear", IssueID: "ENG-1", Branch: "b"})
	if err != nil || st.Delivered() || st.Summary() != "PR #4 open" {
		t.Fatalf("expected an open PR to keep a Linear run undelivered, got %+v err=%v", st, err)
	}

	local := model.Project{Name: "local"}
	st, err = c.Check(context.Background(), local, model.Run{Source: "linear", IssueID: "ENG-1", Branch: "b"})
	if err != nil || !st.Delivered() {
		t.Fatalf("expected issue tracking to work without a GitHub repo, got %+v err=%v", st, err)
	}

	c = NewChecker(&scriptedRunner{out: map[string]string{"pr": "[]"}})
	c.Track("tracker", &fakeTracker{err: issues.ErrUnsupported})
	st, err = c.Check(context.Background(), project, model.Run{Source: "tracker", IssueID: "T-1", Branch: "b"})
	if err != nil || st.Delivered() {
		t.Fatalf("expected a connector without state support to rely on the PR only, got %+v err=%v", st, err)
	}
}

func TestTrackerFailureKeepsThePRState(t *testing.T) {
	r := &scriptedRunner{out: map[string]string{"pr": `[{"number":4,"state":"OPEN","url":"u4"}]`}}
	c := NewChecker(r)
	c.Track("linear", &fakeTracker{err: errors.New("linear api: rate limited")})
	st, err := c.Check(context.Background(), project, model.Run{Source: "linear", IssueID: "ENG-1", Branch: "b"})
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("expected the tracker failure to be reported, got %v", err)
	}
	if st.PRNumber != 4 || st.PRState != PROpen || st.Delivered() {
		t.Fatalf("expected the open PR found before the tracker failed, got %+v", st)
	}
}

func TestGhFailureIsReported(t *testing.T) {
	r := &scriptedRunner{err: errors.New("exit 1")}
	if _, err := NewChecker(r).Check(context.Background(), project, model.Run{Source: "github", IssueID: "5", Branch: "b"}); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected gh's stderr in the error, got %v", err)
	}
}

type perIssueTracker struct {
	closedByID map[string]bool
	errByID    map[string]error
	seen       []string
}

func (f *perIssueTracker) IssueClosed(_ context.Context, _ model.Project, id string) (bool, error) {
	f.seen = append(f.seen, id)
	if err := f.errByID[id]; err != nil {
		return false, err
	}
	return f.closedByID[id], nil
}

func TestMultiIssueDeliveryRequiresAllTrackedIssuesClosedOrMergedPR(t *testing.T) {
	run := model.Run{
		Source:  "linear",
		IssueID: "OFF-19",
		Branch:  "dispatch/off-19-plus-1-ab12",
		Issues: []model.RunIssue{
			{Source: "linear", ID: "OFF-19"},
			{Source: "github", ID: "42"},
		},
	}

	mergedRunner := &scriptedRunner{out: map[string]string{
		"pr": `[{"number":12,"state":"MERGED","url":"u12","headRefOid":"abc"}]`,
	}}
	linearOpen := &perIssueTracker{closedByID: map[string]bool{"OFF-19": false}}
	c := NewChecker(mergedRunner)
	c.Track("linear", linearOpen)
	st, err := c.Check(context.Background(), project, run)
	if err != nil || !st.Delivered() || st.PRNumber != 12 {
		t.Fatalf("expected merged PR to deliver multi-issue run immediately, got %+v err=%v", st, err)
	}
	if len(linearOpen.seen) != 0 {
		t.Fatalf("expected merged PR to skip issue checks, got %v", linearOpen.seen)
	}

	partialRunner := &scriptedRunner{out: map[string]string{
		"pr":    "[]",
		"issue": `{"state":"OPEN"}`,
	}}
	linearClosed := &perIssueTracker{closedByID: map[string]bool{"OFF-19": true}}
	c = NewChecker(partialRunner)
	c.Track("linear", linearClosed)
	st, err = c.Check(context.Background(), project, run)
	if err != nil {
		t.Fatalf("partial check err: %v", err)
	}
	if st.Delivered() || st.IssueClosed {
		t.Fatalf("expected run not delivered when only one of two issues is closed, got %+v", st)
	}

	allClosedRunner := &scriptedRunner{out: map[string]string{
		"pr":    "[]",
		"issue": `{"state":"CLOSED"}`,
	}}
	c = NewChecker(allClosedRunner)
	c.Track("linear", &perIssueTracker{closedByID: map[string]bool{"OFF-19": true}})
	st, err = c.Check(context.Background(), project, run)
	if err != nil || !st.Delivered() || !st.IssueClosed {
		t.Fatalf("expected run delivered when all mixed-source issues are closed, got %+v err=%v", st, err)
	}

	unsupportedRun := model.Run{
		Source:  "linear",
		IssueID: "OFF-19",
		Branch:  "dispatch/off-19-plus-1-ab12",
		Issues: []model.RunIssue{
			{Source: "linear", ID: "OFF-19"},
			{Source: "tracker", ID: "T-1"},
		},
	}
	c = NewChecker(&scriptedRunner{out: map[string]string{"pr": "[]"}})
	c.Track("linear", &perIssueTracker{closedByID: map[string]bool{"OFF-19": true}})
	c.Track("tracker", &fakeTracker{err: issues.ErrUnsupported})
	st, err = c.Check(context.Background(), project, unsupportedRun)
	if err != nil || !st.Delivered() || !st.IssueClosed {
		t.Fatalf("expected delivery when all trackable issues are closed, got %+v err=%v", st, err)
	}
}
