package issues

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type routedRunner struct {
	fakeRunner
	outputs map[string]string
}

func (r *routedRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	_, _, _ = r.fakeRunner.Run(ctx, dir, name, args...)
	return []byte(r.outputs[name]), nil, nil
}

func TestGitHubListAndViewCarryAssigneeStateAndLabelColours(t *testing.T) {
	gh := `{"number":7,"state":"OPEN","assignees":[{"login":"ana"}],"labels":[{"name":"bug","color":"D73A4A"}]}`
	runner := &routedRunner{
		fakeRunner: fakeRunner{lookPath: map[string]string{"gh": "/bin/gh"}},
		outputs: map[string]string{
			"gh-axi": "issues[1]{number,title,state,author,created}:\n  7,Broken,open,dev,1h ago\n",
			"gh":     "[" + gh + "]",
		},
	}
	p := NewGitHubProvider(runner)
	project := model.Project{Name: "app", Owner: "org", Repo: "app", GitHost: "git.example.com"}

	found, err := p.List(context.Background(), project, "open", 5)
	if err != nil || len(found) != 1 {
		t.Fatalf("list failed: %v %+v", err, found)
	}
	got := found[0]
	if got.Assignee != "ana" || got.StateType != "open" || got.LabelColors["bug"] != "#d73a4a" || got.Labels[0] != "bug" {
		t.Fatalf("expected enriched issue, got %+v", got)
	}
	last := runner.calls[len(runner.calls)-1]
	if last.name != "gh" || !strings.Contains(strings.Join(last.args, " "), "-R git.example.com/org/app") {
		t.Fatalf("unexpected enrichment call %+v", last)
	}

	runner.outputs = map[string]string{"gh-axi": "issue:\n  number: 7\n  title: Broken\n  state: open\n", "gh": gh}
	detail, err := p.Get(context.Background(), project, "7")
	if err != nil || detail.Assignee != "ana" || detail.LabelColors["bug"] == "" {
		t.Fatalf("expected enriched detail, got %v %+v", err, detail)
	}

	runner.outputs["gh"] = "not json"
	detail, err = p.Get(context.Background(), project, "7")
	if err != nil || detail.Assignee != "" || detail.Title != "Broken" {
		t.Fatalf("expected the plain detail when gh fails, got %v %+v", err, detail)
	}
}

func TestLinearIssueCarriesAssigneePriorityStateTypeAndColours(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"issues":{"nodes":[{"identifier":"ENG-1","title":"T","state":{"name":"In Review","type":"started"},"assignee":{"displayName":"ana"},"priority":2,"priorityLabel":"High","labels":{"nodes":[{"name":"Bug","color":"#EB5757"}]}}]}}}`))
	}))
	defer server.Close()
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Linear.APIKey = "k"
	cfg.Linear.APIURL = server.URL
	p := NewLinearProvider(cfg)
	found, err := p.List(context.Background(), model.Project{Name: "app", Sources: map[string]string{"linear": "ENG"}}, "open", 5)
	if err != nil || len(found) != 1 {
		t.Fatalf("list failed: %v %+v", err, found)
	}
	got := found[0]
	if got.Assignee != "ana" || got.Priority != 2 || got.PriorityLabel != "High" || got.StateType != "started" || got.LabelColors["Bug"] != "#eb5757" {
		t.Fatalf("unexpected linear metadata %+v", got)
	}
}

func TestConnectorMetadataIsSanitized(t *testing.T) {
	var out model.Issue
	cleanIssueMeta(&out, model.Issue{
		Assignee:    "\x1b[31mana\x1b[0m\n",
		StateType:   "Started\x07",
		Priority:    9,
		LabelColors: map[string]string{"a": "red", "b": "00ff00", "\x1b]0;x\x07c": "#112233"},
	})
	if out.Assignee != "ana" || out.StateType != "started" || out.Priority != 0 {
		t.Fatalf("unexpected clean metadata %+v", out)
	}
	if len(out.LabelColors) != 2 || out.LabelColors["b"] != "#00ff00" || out.LabelColors["c"] != "#112233" {
		t.Fatalf("unexpected label colours %+v", out.LabelColors)
	}
}
