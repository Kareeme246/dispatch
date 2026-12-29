package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/approval"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	testBranch     = "dispatch/sandbox-test"
	testCloneLimit = 5 * time.Minute
	testAgentLimit = 3 * time.Minute
	maxTestAnswer  = 200
)

func (d *Daemon) sandboxHarnesses(ctx context.Context) []string {
	names := []string{}
	for _, info := range d.harnesses.DetectLocal(ctx) {
		if _, err := d.harnesses.SandboxAgent(info.Name); err == nil && info.Enabled {
			names = append(names, info.Name)
		}
	}
	return names
}

func (d *Daemon) tartVMLimit() int {
	settings, err := d.sandboxSettings()
	if err != nil {
		if d.cfg.IsServer() {
			return 2
		}
		return 1
	}
	return settings.TartMaxVMs(d.cfg.IsServer())
}

func (d *Daemon) sandboxStatus(ctx context.Context, provider model.SandboxProvider) model.SandboxStatus {
	harnesses := []model.SandboxHarness{}
	for _, name := range d.sandboxHarnesses(ctx) {
		harnesses = append(harnesses, model.SandboxHarness{Name: name, Problem: d.sandboxProblem(ctx, provider, name)})
	}
	status := model.NewSandboxStatus(provider, harnesses)
	if provider == model.SandboxTart {
		status.MaxActive = d.tartVMLimit()
	}
	return status
}

func (d *Daemon) describeSandboxes(ctx context.Context, hosts []model.HostMetrics) []model.HostMetrics {
	settings, err := d.sandboxSettings()
	if err != nil || settings.Provider == model.SandboxNone {
		return hosts
	}
	for i := range hosts {
		if hosts[i].IsLocal {
			hosts[i].Sandboxes = []model.SandboxStatus{d.sandboxStatus(ctx, settings.Provider)}
		}
	}
	return hosts
}

func (d *Daemon) sandboxToCheck(params ipc.SandboxParams) (model.SandboxProvider, error) {
	provider := params.Provider
	if provider == "" {
		settings, err := d.sandboxSettings()
		if err != nil {
			return "", err
		}
		provider = settings.Provider
	}
	if provider == model.SandboxNone {
		return "", errors.New("no sandbox is set; name one: docker, openshell or tart")
	}
	return model.ParseSandboxProvider(string(provider))
}

func (d *Daemon) sandboxReport(ctx context.Context, params ipc.SandboxParams) (ipc.SandboxReport, error) {
	provider, err := d.sandboxToCheck(params)
	if err != nil {
		return ipc.SandboxReport{}, err
	}
	report := ipc.SandboxReport{Provider: provider, Checks: []ipc.SandboxCheck{}}
	names := d.sandboxHarnesses(ctx)
	if params.Harness != "" {
		names = []string{params.Harness}
	}
	results := make([][]sandbox.CheckResult, len(names))
	var checks sync.WaitGroup
	for i, name := range names {
		checks.Go(func() { results[i] = d.refreshSandbox(ctx, provider, name) })
	}
	checks.Wait()
	for i, name := range names {
		report.Ready = report.Ready || sandbox.Problem(results[i]) == ""
		for _, result := range results[i] {
			report.Checks = append(report.Checks, ipc.SandboxCheck{
				Host: "local", Harness: name, ID: result.ID, OK: result.OK, Message: result.Message, Fix: result.Fix,
			})
		}
	}
	if d.cfg.IsServer() {
		return report, nil
	}
	for _, sl := range d.serverLinks() {
		for _, check := range serverChecks(sl.Status(), provider, params.Harness) {
			report.Ready = report.Ready || check.OK
			report.Checks = append(report.Checks, check)
		}
	}
	return report, nil
}

func serverChecks(status link.Status, provider model.SandboxProvider, harness string) []ipc.SandboxCheck {
	if status.State != link.Ready {
		return []ipc.SandboxCheck{{Host: status.Alias, Harness: harness, ID: "link", Message: "the server is " + string(status.State)}}
	}
	checks := []ipc.SandboxCheck{}
	for _, reported := range status.Server.Sandboxes {
		if reported.Provider != provider {
			continue
		}
		for _, h := range reported.Harnesses {
			if harness != "" && h.Name != harness {
				continue
			}
			check := ipc.SandboxCheck{Host: status.Alias, Harness: h.Name, ID: "ready", OK: h.Problem == "", Message: "ready", Fix: ""}
			if h.Problem != "" {
				check.Message = h.Problem
			}
			checks = append(checks, check)
		}
	}
	if len(checks) == 0 {
		return []ipc.SandboxCheck{{
			Host: status.Alias, Harness: harness, ID: "setup", Message: string(provider) + " sandboxes are not set up there",
			Fix: "run 'dispatch sandbox setup " + string(provider) + " --host " + status.Alias + "'",
		}}
	}
	return checks
}

func (d *Daemon) testSandbox(ctx context.Context, params ipc.SandboxParams) (ipc.SandboxTest, error) {
	provider, err := d.sandboxToCheck(params)
	if err != nil {
		return ipc.SandboxTest{}, err
	}
	test := ipc.SandboxTest{Provider: provider, Harness: params.Harness}
	if test.Harness == "" {
		names := d.sandboxHarnesses(ctx)
		if len(names) == 0 {
			return test, errors.New("no enabled harness can run in a sandbox")
		}
		test.Harness = names[0]
	}
	if problem := sandbox.Problem(d.refreshSandbox(ctx, provider, test.Harness)); problem != "" {
		return test, errors.New(problem)
	}
	project, err := d.sandboxTestProject(params.Project)
	if err != nil {
		return test, err
	}
	test.Repo = project.Owner + "/" + project.Repo
	if err := sandbox.NoteUsed(d.cfg.BaseDir, provider); err != nil {
		return test, err
	}
	test.Answer, err = d.askInSandbox(ctx, provider, test.Harness, project)
	return test, err
}

func (d *Daemon) sandboxTestProject(name string) (model.Project, error) {
	projects, err := d.store.ListProjects()
	if err != nil {
		return model.Project{}, err
	}
	for _, project := range projects {
		if name != "" && !strings.EqualFold(project.Name, name) {
			continue
		}
		if _, err := cloneURL(project); err == nil || name != "" {
			return project, err
		}
	}
	if name != "" {
		return model.Project{}, fmt.Errorf("project %q is not registered", name)
	}
	return model.Project{}, errors.New("no registered project is on github.com; add one with `dispatch project add`")
}

func (d *Daemon) askInSandbox(ctx context.Context, provider model.SandboxProvider, harness string, project model.Project) (answer string, err error) {
	tool, err := d.sandboxes.open(provider)
	if err != nil {
		return "", err
	}
	agent, err := d.harnesses.SandboxAgent(harness)
	if err != nil {
		return "", err
	}
	registry, err := d.harnesses.ForSandbox(harness)
	if err != nil {
		return "", err
	}
	url, err := cloneURL(project)
	if err != nil {
		return "", err
	}
	id := newStartID()
	name := sandbox.Name(d.cfg.BaseDir, "test-"+id)
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shellStopLimit)
		defer cancel()
		if rerr := tool.Remove(ctx, name); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove the test sandbox %s: %w", name, rerr))
		}
	}()
	if err := tool.Restart(ctx, sandbox.Spec{Name: name, RunID: "sandbox-test", Agent: agent}); err != nil {
		return "", fmt.Errorf("start the sandbox: %w", err)
	}
	run := func(limit time.Duration, argv ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		out, _, err := tool.Exec(ctx, name, nil, argv...)
		return out, err
	}
	out, err := run(testCloneLimit, "sh", "-c", prepareBoxScript, "prepare", url, testBranch, "", "", "new")
	if err != nil {
		return "", fmt.Errorf("clone %s/%s: %w", project.Owner, project.Repo, err)
	}
	home := strings.TrimSpace(string(out))
	if !boxHome.MatchString(home) {
		return "", fmt.Errorf("the sandbox reported an unusable home directory %.80q", home)
	}
	files := map[string]sandbox.File{boxRunDir + "launch.sh": {Data: []byte(boxLaunchScript(id, registry.OneAnswerCommand(harness, "Reply with the single word: ready"))), Mode: 0o755}}
	if err := addFirstRun(files, provider, agent, home); err != nil {
		return "", err
	}
	packed, err := sandbox.Pack(files)
	if err != nil {
		return "", err
	}
	if _, _, err := tool.Exec(ctx, name, packed, "sh", "-c", unpackBoxScript, "unpack", "new"); err != nil {
		return "", fmt.Errorf("copy files into the sandbox: %w", err)
	}
	out, err = run(testAgentLimit, "sh", home+"/"+boxRunDir+"launch.sh", id)
	answer = strings.Join(strings.Fields(approval.Sanitize(string(out))), " ")
	if len(answer) > maxTestAnswer {
		answer = strings.ToValidUTF8(answer[:maxTestAnswer], "")
	}
	if err != nil {
		return answer, fmt.Errorf("%s did not answer: %w", harness, errors.Join(err, notEmpty(answer)))
	}
	if answer == "" {
		return "", fmt.Errorf("%s answered nothing", harness)
	}
	return answer, nil
}

func notEmpty(text string) error {
	if text == "" {
		return nil
	}
	return errors.New(text)
}
