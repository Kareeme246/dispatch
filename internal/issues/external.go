package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	ConnectorProtocol  = 1
	maxConnectorStdout = 8 << 20
	maxConnectorStderr = 64 << 10
)

const (
	CapabilityList         = "list"
	CapabilityGet          = "get"
	CapabilityState        = "state"
	CapabilityScope        = "scope"
	CapabilityCreate       = "create"
	CapabilityCreateSchema = "create_schema"
)

var baseConnectorEnv = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TZ",
	"LANG", "LC_ALL", "LC_CTYPE", "LC_MESSAGES",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy",
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type ConnectorProject struct {
	Name      string `json:"name"`
	Scope     string `json:"scope,omitempty"`
	Repo      string `json:"repo,omitempty"`
	GitHost   string `json:"git_host,omitempty"`
	RemoteURL string `json:"remote_url,omitempty"`
}

type ConnectorCreatePayload struct {
	Title     string            `json:"title"`
	Body      string            `json:"body,omitempty"`
	Labels    []string          `json:"labels,omitempty"`
	Priority  string            `json:"priority,omitempty"`
	Assignees []string          `json:"assignees,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
}

type ConnectorRequest struct {
	Protocol  int                     `json:"protocol"`
	Operation string                  `json:"operation"`
	Project   *ConnectorProject       `json:"project,omitempty"`
	State     string                  `json:"state,omitempty"`
	Limit     int                     `json:"limit,omitempty"`
	ID        string                  `json:"id,omitempty"`
	Scope     string                  `json:"scope,omitempty"`
	Issue     *ConnectorCreatePayload `json:"issue,omitempty"`
}

type ConnectorDescription struct {
	Protocol     int      `json:"protocol"`
	Name         string   `json:"name"`
	DisplayName  string   `json:"display_name"`
	IDPattern    string   `json:"id_pattern"`
	Capabilities []string `json:"capabilities"`
}

func (d ConnectorDescription) Supports(capability string) bool {
	return slices.Contains(d.Capabilities, capability)
}

type ExternalProvider struct {
	name    string
	path    string
	pathErr error
	args    []string
	env     map[string]string
	passEnv []string
	timeout time.Duration

	mu        sync.Mutex
	described *ConnectorDescription
	idPattern *regexp.Regexp
}

func NewExternalProvider(name string, spec config.ConnectorConfig) (*ExternalProvider, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !ValidConnectorName(name) {
		return nil, fmt.Errorf("invalid connector name %q: use 2-32 lowercase letters, digits or dashes", name)
	}
	if IsBuiltin(name) {
		return nil, fmt.Errorf("%q is a built-in connector name", name)
	}
	command := strings.TrimSpace(spec.Command)
	if command == "" {
		return nil, errors.New("command is required")
	}
	if !filepath.IsAbs(command) {
		return nil, fmt.Errorf("command %q must be an absolute path; run 'dispatch connector add' to resolve and pin it", command)
	}
	for k := range spec.Env {
		if !envName.MatchString(k) {
			return nil, fmt.Errorf("invalid env name %q", k)
		}
	}
	for _, k := range spec.PassEnv {
		if !envName.MatchString(k) {
			return nil, fmt.Errorf("invalid pass_env name %q", k)
		}
	}
	p := &ExternalProvider{
		name:    name,
		path:    filepath.Clean(command),
		args:    append([]string(nil), spec.Args...),
		env:     spec.Env,
		passEnv: append([]string(nil), spec.PassEnv...),
		timeout: spec.TimeoutDuration(),
	}
	p.pathErr = checkExecutable(p.path)
	return p, nil
}

func ResolveConnectorCommand(command string) (string, error) {
	command = strings.TrimSpace(command)
	if strings.HasPrefix(command, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		command = filepath.Join(home, command[2:])
	}
	var path string
	switch {
	case filepath.IsAbs(command):
		path = filepath.Clean(command)
	case strings.ContainsRune(command, filepath.Separator):
		return "", fmt.Errorf("connector command %q must be an absolute path or a name on PATH", command)
	default:
		found, err := exec.LookPath(command)
		if err != nil {
			return "", fmt.Errorf("connector command %q not found in PATH", command)
		}
		abs, err := filepath.Abs(found)
		if err != nil {
			return "", err
		}
		path = abs
	}
	return path, checkExecutable(path)
}

func checkExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("connector command %s: %w", path, err)
	}
	mode := info.Mode()
	switch {
	case !mode.IsRegular():
		return fmt.Errorf("connector command %s is not a regular file", path)
	case mode.Perm()&0o002 != 0:
		return fmt.Errorf("connector command %s is world-writable; run 'chmod o-w %s'", path, path)
	case mode.Perm()&0o111 == 0:
		return fmt.Errorf("connector command %s is not executable", path)
	}
	return nil
}

func (e *ExternalProvider) Name() string { return e.name }

func (e *ExternalProvider) DisplayName() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.described != nil && strings.TrimSpace(e.described.DisplayName) != "" {
		return e.described.DisplayName
	}
	return e.name
}

func (e *ExternalProvider) Available() bool {
	return e.pathErr == nil && checkExecutable(e.path) == nil
}

func (e *ExternalProvider) StatusNote() string {
	if e.pathErr != nil {
		return e.pathErr.Error()
	}
	if err := checkExecutable(e.path); err != nil {
		return err.Error()
	}
	return "external connector " + e.path
}

func (e *ExternalProvider) Enabled(project model.Project) bool {
	_, ok := project.SourceScope(e.name)
	return ok
}

func (e *ExternalProvider) MatchesID(id string) bool {
	if _, err := e.Describe(context.Background()); err != nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.idPattern != nil && e.idPattern.MatchString(id)
}

func (e *ExternalProvider) Describe(ctx context.Context) (ConnectorDescription, error) {
	e.mu.Lock()
	if e.described != nil {
		d := *e.described
		e.mu.Unlock()
		return d, nil
	}
	e.mu.Unlock()
	var desc ConnectorDescription
	if err := e.call(ctx, "describe", ConnectorRequest{}, &desc); err != nil {
		return ConnectorDescription{}, err
	}
	if desc.Protocol != ConnectorProtocol {
		return ConnectorDescription{}, fmt.Errorf("connector %s speaks protocol %d, dispatch supports %d", e.name, desc.Protocol, ConnectorProtocol)
	}
	if !desc.Supports(CapabilityList) || !desc.Supports(CapabilityGet) {
		return ConnectorDescription{}, fmt.Errorf("connector %s must support the %q and %q operations", e.name, CapabilityList, CapabilityGet)
	}
	desc.DisplayName = SanitizeLine(desc.DisplayName)
	var pattern *regexp.Regexp
	if strings.TrimSpace(desc.IDPattern) != "" {
		compiled, err := regexp.Compile(`^(?:` + desc.IDPattern + `)$`)
		if err != nil {
			return ConnectorDescription{}, fmt.Errorf("connector %s has an invalid id_pattern: %w", e.name, err)
		}
		pattern = compiled
	}
	e.mu.Lock()
	e.described = &desc
	e.idPattern = pattern
	e.mu.Unlock()
	return desc, nil
}

func (e *ExternalProvider) List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	if _, err := e.Describe(ctx); err != nil {
		return nil, err
	}
	var resp struct {
		Issues []model.Issue `json:"issues"`
	}
	req := ConnectorRequest{Project: e.project(project), State: state, Limit: limit}
	if err := e.call(ctx, "list", req, &resp); err != nil {
		return nil, err
	}
	return resp.Issues, nil
}

func (e *ExternalProvider) Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error) {
	if _, err := e.Describe(ctx); err != nil {
		return nil, err
	}
	var resp struct {
		Issue *model.IssueDetail `json:"issue"`
	}
	if err := e.call(ctx, "get", ConnectorRequest{Project: e.project(project), ID: id}, &resp); err != nil {
		return nil, err
	}
	return resp.Issue, nil
}

func (e *ExternalProvider) IssueClosed(ctx context.Context, project model.Project, id string) (bool, error) {
	desc, err := e.Describe(ctx)
	if err != nil {
		return false, err
	}
	if !desc.Supports(CapabilityState) {
		return false, ErrUnsupported
	}
	var resp struct {
		Closed bool `json:"closed"`
	}
	if err := e.call(ctx, "state", ConnectorRequest{Project: e.project(project), ID: id}, &resp); err != nil {
		return false, err
	}
	return resp.Closed, nil
}

func (e *ExternalProvider) ValidateScope(ctx context.Context, scope string) (string, error) {
	desc, err := e.Describe(ctx)
	if err != nil {
		return "", err
	}
	if !desc.Supports(CapabilityScope) {
		return scope, nil
	}
	var resp struct {
		Scope string `json:"scope"`
	}
	if err := e.call(ctx, "scope", ConnectorRequest{Scope: scope}, &resp); err != nil {
		return "", err
	}
	return resp.Scope, nil
}

func (e *ExternalProvider) SupportsCreate(ctx context.Context) bool {
	desc, err := e.Describe(ctx)
	return err == nil && desc.Supports(CapabilityCreate)
}

func (e *ExternalProvider) CreateSchema(ctx context.Context, project model.Project) (CreateSchema, error) {
	desc, err := e.Describe(ctx)
	if err != nil {
		return CreateSchema{}, err
	}
	if !desc.Supports(CapabilityCreate) {
		return CreateSchema{}, ErrUnsupported
	}
	if !desc.Supports(CapabilityCreateSchema) {
		return CreateSchema{
			SchemaVersion: CreateSchemaVersion,
			Source:        e.name,
			DisplayName:   e.DisplayName(),
		}, nil
	}
	var schema CreateSchema
	if err := e.call(ctx, "create_schema", ConnectorRequest{Project: e.project(project)}, &schema); err != nil {
		return CreateSchema{}, err
	}
	if schema.SchemaVersion != CreateSchemaVersion {
		return CreateSchema{}, fmt.Errorf("connector %s returned create schema version %d, dispatch supports %d", e.name, schema.SchemaVersion, CreateSchemaVersion)
	}
	return schema, nil
}

func (e *ExternalProvider) Create(ctx context.Context, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	desc, err := e.Describe(ctx)
	if err != nil {
		return nil, err
	}
	if !desc.Supports(CapabilityCreate) {
		return nil, ErrUnsupported
	}
	var resp struct {
		Issue *model.IssueDetail `json:"issue"`
	}
	payload := &ConnectorCreatePayload{
		Title:     req.Title,
		Body:      req.Body,
		Labels:    req.Labels,
		Priority:  req.Priority,
		Assignees: req.Assignees,
		Fields:    req.Fields,
	}
	if err := e.call(ctx, "create", ConnectorRequest{Project: e.project(project), Issue: payload}, &resp); err != nil {
		return nil, err
	}
	if resp.Issue == nil {
		return nil, fmt.Errorf("connector %s create did not return an issue", e.name)
	}
	return resp.Issue, nil
}

func (e *ExternalProvider) project(p model.Project) *ConnectorProject {
	scope, _ := p.SourceScope(e.name)
	cp := &ConnectorProject{Name: p.Name, Scope: scope, GitHost: p.GitHost, RemoteURL: p.RemoteURL}
	if p.Owner != "" && p.Repo != "" {
		cp.Repo = p.Owner + "/" + p.Repo
	}
	return cp
}

func (e *ExternalProvider) environ() []string {
	keep := append(append([]string(nil), baseConnectorEnv...), e.passEnv...)
	env := make([]string, 0, len(keep)+len(e.env)+2)
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(e.env))
	for k := range e.env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+e.env[k])
	}
	return append(env,
		fmt.Sprintf("DISPATCH_CONNECTOR_PROTOCOL=%d", ConnectorProtocol),
		"DISPATCH_CONNECTOR_NAME="+e.name,
	)
}

func (e *ExternalProvider) call(ctx context.Context, op string, req ConnectorRequest, out any) error {
	if e.pathErr != nil {
		return e.pathErr
	}
	if err := checkExecutable(e.path); err != nil {
		return err
	}
	req.Protocol = ConnectorProtocol
	req.Operation = op
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", op, err)
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	args := append(append([]string(nil), e.args...), op)
	cmd := exec.CommandContext(ctx, e.path, args...)
	cmd.Env = e.environ()
	if home, herr := os.UserHomeDir(); herr == nil {
		cmd.Dir = home
	}
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &cappedBuffer{limit: maxConnectorStdout}
	stderr := &cappedBuffer{limit: maxConnectorStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second

	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("connector %s %s timed out after %s", e.name, op, e.timeout)
	}
	if stdout.overflow {
		return fmt.Errorf("connector %s %s: output exceeded %d bytes", e.name, op, maxConnectorStdout)
	}
	var envelope struct {
		Error string `json:"error"`
	}
	decodeErr := json.Unmarshal(stdout.Bytes(), &envelope)
	if msg := strings.TrimSpace(envelope.Error); decodeErr == nil && msg != "" {
		return fmt.Errorf("connector %s %s: %s", e.name, op, SanitizeLine(msg))
	}
	if runErr != nil {
		if msg := lastLine(stderr.String()); msg != "" {
			return fmt.Errorf("connector %s %s failed: %s", e.name, op, SanitizeLine(msg))
		}
		return fmt.Errorf("connector %s %s failed: %w", e.name, op, runErr)
	}
	if decodeErr != nil {
		return fmt.Errorf("connector %s %s: invalid JSON response: %w", e.name, op, decodeErr)
	}
	if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
		return fmt.Errorf("connector %s %s: unexpected response: %w", e.name, op, err)
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if len(p) > room {
		b.overflow = true
		if room > 0 {
			_, _ = b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }

func (b *cappedBuffer) String() string { return b.buf.String() }

func sortedConnectorNames(m map[string]config.ConnectorConfig) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
