package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestDispatchPicksUpARemoteAddedAfterRegistration(t *testing.T) {
	remote := ""
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		switch {
		case name != "git":
			return nil, nil, nil
		case slices.Contains(args, "--show-toplevel"):
			return []byte(dir + "\n"), nil, nil
		case slices.Contains(args, "get-url") && remote == "":
			return nil, []byte("error: No such remote 'origin'"), errors.New("exit status 2")
		case slices.Contains(args, "get-url"):
			return []byte(remote + "\n"), nil, nil
		}
		return nil, nil, nil
	})
	if _, err := st.UpsertProject(model.Project{Name: "game", LocalPath: "/repo/game", Sources: map[string]string{"linear": "OFF"}}); err != nil {
		t.Fatal(err)
	}
	start := func(id string) model.Run {
		t.Helper()
		run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "game", Source: "github", IssueID: id, Task: model.TaskImplement, Harness: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	if run := start("1"); run.Repo.RemoteURL != "" {
		t.Fatalf("got remote %q", run.Repo.RemoteURL)
	}
	remote = "git@github.com:acme/chicken.git"
	if run := start("2"); run.Repo.RemoteURL != remote || run.Repo.Owner != "acme" || run.Repo.Repo != "chicken" {
		t.Fatalf("got repo %+v", run.Repo)
	}
	saved, err := st.GetProject("game")
	if err != nil || saved.RemoteURL != remote || saved.GitHost != "github.com" || saved.Sources["linear"] != "OFF" || saved.LocalPath != "/repo/game" {
		t.Fatalf("saved %+v, %v", saved, err)
	}
}

func TestAProjectWithoutARemoteStaysOffServers(t *testing.T) {
	f := newRealm(t, 1)
	if _, err := f.master.st.UpsertProject(model.Project{Name: "bare", LocalPath: "/repo/bare"}); err != nil {
		t.Fatal(err)
	}
	req := model.DispatchRequest{Project: "bare", Source: "github", IssueID: "1", Task: model.TaskImplement, Harness: "claude", TargetHost: "server1"}
	_, err := f.client.StartRun(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "bare has no git remote, so server1 cannot clone it") || !strings.Contains(err.Error(), "--host local") {
		t.Fatalf("got %v", err)
	}
	if runs, _ := f.master.st.ListRuns(storeAll); len(runs) != 0 {
		t.Fatalf("a refused dispatch left %+v", runs)
	}
	req.TargetHost = "auto"
	run, err := f.client.StartRun(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	f.waitRun(run.ID, "kept off the server", func(r model.Run) bool {
		return r.Owner == "" && (r.AssignedHost == "local" || strings.Contains(r.StatusMsg, "cannot clone it"))
	})
}
