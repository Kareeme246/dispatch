package model

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

type TaskType string

const (
	TaskDesign          TaskType = "design"
	TaskImplement       TaskType = "implement"
	TaskDesignImplement TaskType = "design+implement"
)

func ValidTaskType(v TaskType) bool {
	switch v {
	case TaskDesign, TaskImplement, TaskDesignImplement:
		return true
	default:
		return false
	}
}

type Priority string

const (
	PriorityCritical Priority = "critical"
	PriorityHigh     Priority = "high"
	PriorityNormal   Priority = "normal"
	PriorityLow      Priority = "low"
)

func (p Priority) Rank() int {
	switch p {
	case PriorityCritical:
		return 0
	case PriorityHigh:
		return 1
	case PriorityNormal:
		return 2
	case PriorityLow:
		return 3
	default:
		return 2
	}
}

func (p Priority) Badge() string {
	switch p {
	case PriorityCritical:
		return "P0"
	case PriorityHigh:
		return "P1"
	case PriorityNormal:
		return "P2"
	case PriorityLow:
		return "P3"
	default:
		return "P2"
	}
}

func ValidPriority(v Priority) bool {
	switch v {
	case PriorityCritical, PriorityHigh, PriorityNormal, PriorityLow:
		return true
	default:
		return false
	}
}

type SubagentTier string

const (
	SubagentsNone   SubagentTier = "0"
	SubagentsSmall  SubagentTier = "2-5"
	SubagentsMedium SubagentTier = "5-10"
	SubagentsLarge  SubagentTier = "10+"
)

func ValidSubagentTier(v SubagentTier) bool {
	switch v {
	case SubagentsNone, SubagentsSmall, SubagentsMedium, SubagentsLarge:
		return true
	default:
		return false
	}
}

type RunStatus string

const (
	RunQueued        RunStatus = "queued"
	RunProvisioning  RunStatus = "provisioning"
	RunWorking       RunStatus = "working"
	RunBlocked       RunStatus = "blocked"
	RunIdle          RunStatus = "idle"
	RunDisconnected  RunStatus = "disconnected"
	RunParked        RunStatus = "parked"
	RunAwaitingMerge RunStatus = "awaiting-merge"
	RunFinished      RunStatus = "finished"
	RunFailed        RunStatus = "failed"
	RunCancelled     RunStatus = "cancelled"
)

const (
	StopReasonUserSuspend    = "user_suspend"
	StopReasonProcessCrashed = "process_crashed"
	StopReasonProcessExited  = "process_exited"
	StopReasonBlockVanished  = "block_vanished"
)

func (s RunStatus) IsTerminal() bool {
	switch s {
	case RunFinished, RunFailed, RunCancelled:
		return true
	default:
		return false
	}
}

func (s RunStatus) IsActive() bool {
	switch s {
	case RunProvisioning, RunWorking, RunBlocked, RunIdle, RunDisconnected:
		return true
	default:
		return false
	}
}

func (s RunStatus) Label() string {
	return strings.ReplaceAll(string(s), "-", " ")
}

func (s RunStatus) IsLive() bool {
	return s != "" && !s.IsTerminal()
}

func ValidRunStatus(s RunStatus) bool {
	switch s {
	case RunQueued, RunProvisioning, RunWorking, RunBlocked, RunIdle, RunDisconnected, RunParked, RunAwaitingMerge, RunFinished, RunFailed, RunCancelled:
		return true
	default:
		return false
	}
}

var AllRunStatuses = []RunStatus{RunQueued, RunProvisioning, RunWorking, RunBlocked, RunIdle, RunDisconnected, RunParked, RunAwaitingMerge, RunFinished, RunFailed, RunCancelled}

type Project struct {
	Name             string            `json:"name"`
	LocalPath        string            `json:"local_path"`
	RemoteURL        string            `json:"remote_url"`
	GitHost          string            `json:"git_host"`
	Owner            string            `json:"owner"`
	Repo             string            `json:"repo"`
	HostPaths        map[string]string `json:"host_paths,omitempty"`
	Sources          map[string]string `json:"sources,omitempty"`
	SandboxProvider  SandboxProvider   `json:"sandbox_provider,omitempty"`
	LegacyLinearTeam string            `json:"linear_team,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (p Project) Normalized() Project {
	if team := strings.TrimSpace(p.LegacyLinearTeam); team != "" {
		if _, set := p.Sources[SourceLinear]; !set {
			p = p.WithSource(SourceLinear, team)
		}
	}
	p.LegacyLinearTeam = ""
	return p
}

func (p Project) SourceScope(source string) (string, bool) {
	scope, ok := p.Sources[strings.ToLower(strings.TrimSpace(source))]
	return strings.TrimSpace(scope), ok
}

func (p Project) WithSource(source, scope string) Project {
	sources := make(map[string]string, len(p.Sources)+1)
	for k, v := range p.Sources {
		sources[k] = v
	}
	sources[strings.ToLower(strings.TrimSpace(source))] = strings.TrimSpace(scope)
	p.Sources = sources
	return p
}

func (p Project) WithoutSource(source string) Project {
	sources := make(map[string]string, len(p.Sources))
	for k, v := range p.Sources {
		if k != strings.ToLower(strings.TrimSpace(source)) {
			sources[k] = v
		}
	}
	if len(sources) == 0 {
		sources = nil
	}
	p.Sources = sources
	return p
}

func (p Project) SourceSummary() string {
	names := make([]string, 0, len(p.Sources))
	for name := range p.Sources {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		if scope := strings.TrimSpace(p.Sources[name]); scope != "" {
			parts = append(parts, name+"="+scope)
		} else {
			parts = append(parts, name)
		}
	}
	return strings.Join(parts, " ")
}

func (p Project) RepoSlug() string {
	if p.Owner != "" && p.Repo != "" {
		return p.Owner + "/" + p.Repo
	}
	return p.Name
}

const (
	SourceGitHub   = "github"
	SourceLinear   = "linear"
	SourceDispatch = "dispatch"
)

const (
	IssueStateOpen   = "open"
	IssueStateClosed = "closed"
)

type IssueDraft struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
}

type InternalIssue struct {
	Project   string     `json:"project"`
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Body      string     `json:"body,omitempty"`
	State     string     `json:"state"`
	Author    string     `json:"author,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
}

func (i InternalIssue) Closed() bool {
	return i.State == IssueStateClosed
}

var issueIDPattern = regexp.MustCompile(`^#?[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func ValidIssueID(id string) bool {
	return issueIDPattern.MatchString(strings.TrimSpace(id))
}

func IssueRef(source, id string) string {
	id = strings.TrimSpace(id)
	src := strings.ToLower(strings.TrimSpace(source))
	if id == "" || src != SourceGitHub {
		return id
	}
	return "#" + strings.TrimPrefix(id, "#")
}

type Issue struct {
	Source  string   `json:"source"`
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	State   string   `json:"state"`
	Author  string   `json:"author"`
	Created string   `json:"created"`
	Labels  []string `json:"labels,omitempty"`
	URL     string   `json:"url,omitempty"`
	Project string   `json:"project,omitempty"`

	Assignee      string            `json:"assignee,omitempty"`
	Priority      int               `json:"priority,omitempty"`
	PriorityLabel string            `json:"priority_label,omitempty"`
	StateType     string            `json:"state_type,omitempty"`
	LabelColors   map[string]string `json:"label_colors,omitempty"`
}

type IssueComment struct {
	Author  string `json:"author"`
	Created string `json:"created"`
	Body    string `json:"body"`
}

type IssueDetail struct {
	Issue
	Type     string         `json:"type,omitempty"`
	Body     string         `json:"body"`
	Comments []IssueComment `json:"comments,omitempty"`
}

type HostMetrics struct {
	Host        string  `json:"host"`
	Alias       string  `json:"alias"`
	IsLocal     bool    `json:"is_local"`
	Verdict     string  `json:"verdict"`
	CPUPct      float64 `json:"cpuPct"`
	MemPct      float64 `json:"memPct"`
	MemPressure string  `json:"memPressure"`
	GPUPct      float64 `json:"gpuPct"`
	Load1       float64 `json:"load1"`
	Load5       float64 `json:"load5"`
	Cores       int     `json:"cores"`
	DiskFreeGB  float64 `json:"diskFreeGB"`
	SimsFree    int     `json:"simsFree"`
	Reason      string  `json:"reason"`
	RexHost     string  `json:"rex_host,omitempty"`
	ActiveRuns  int     `json:"active_runs"`
	Link        string  `json:"link,omitempty"`
	LinkDetail  string  `json:"link_detail,omitempty"`
	Version     string  `json:"version,omitempty"`
	MaxRuns     int     `json:"max_runs,omitempty"`
	QueuedRuns  int     `json:"queued_runs,omitempty"`

	Harnesses []string `json:"harnesses,omitempty"`

	Sandboxes       []SandboxStatus `json:"sandboxes,omitempty"`
	SandboxRequired bool            `json:"sandbox_required,omitempty"`
}

const LinkNotSetUp = "not set up"

func (h HostMetrics) State() string {
	switch {
	case h.Link != "" && h.Link != "ready":
		return h.Link
	case h.Verdict != "" && h.Verdict != "unknown":
		return h.Verdict
	case h.Link != "":
		return h.Link
	default:
		return "unknown"
	}
}

func (h HostMetrics) RunsLabel() string {
	if h.Link == "ready" {
		label := fmt.Sprintf("%d/%d runs", h.ActiveRuns, h.MaxRuns)
		if h.QueuedRuns > 0 {
			label += fmt.Sprintf(" +%d queued", h.QueuedRuns)
		}
		return label
	}
	if h.ActiveRuns == 1 {
		return "1 run"
	}
	return fmt.Sprintf("%d runs", h.ActiveRuns)
}

type ResourceSnapshot struct {
	Header      string        `json:"header"`
	GeneratedAt string        `json:"generatedAt"`
	Local       *HostMetrics  `json:"local,omitempty"`
	Hosts       []HostMetrics `json:"hosts"`
	Summary     string        `json:"summary"`
}

func (s *ResourceSnapshot) AllHosts() []HostMetrics {
	if s == nil {
		return nil
	}
	out := make([]HostMetrics, 0, len(s.Hosts)+1)
	if s.Local != nil {
		localCopy := *s.Local
		localCopy.IsLocal = true
		if localCopy.Alias == "" {
			localCopy.Alias = "local"
		}
		out = append(out, localCopy)
	}
	for _, h := range s.Hosts {
		if h.Alias == "" {
			h.Alias = h.Host
		}
		out = append(out, h)
	}
	return out
}

type RunIssue struct {
	Source string `json:"source"`
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
}

type DispatchRequest struct {
	Project          string       `json:"project"`
	Source           string       `json:"source"`
	IssueID          string       `json:"issue_id"`
	IssueTitle       string       `json:"issue_title,omitempty"`
	Issues           []RunIssue   `json:"issues,omitempty"`
	NewIssue         *IssueDraft  `json:"new_issue,omitempty"`
	Task             TaskType     `json:"task"`
	DesignHook       string       `json:"design_hook,omitempty"`
	Harness          string       `json:"harness"`
	Model            string       `json:"model"`
	Effort           string       `json:"effort"`
	Subagents        SubagentTier `json:"subagents"`
	SubagentsNote    string       `json:"subagents_note,omitempty"`
	Context          string       `json:"context,omitempty"`
	TargetHost       string       `json:"target_host"`
	Priority         Priority     `json:"priority"`
	DeliveryMethod   string       `json:"delivery_method"`
	ReviewMethod     string       `json:"review_method,omitempty"`
	MergePolicy      MergePolicy  `json:"merge_policy,omitempty"`
	SplitReviewBlock *bool        `json:"split_review_block,omitempty"`
	IdempotencyKey   string       `json:"idempotency_key,omitempty"`
	Force            bool         `json:"force,omitempty"`
}

type Run struct {
	ID                  string       `json:"id"`
	MasterID            string       `json:"master_id,omitempty"`
	Owner               string       `json:"owner,omitempty"`
	Handoff             HandoffState `json:"handoff,omitempty"`
	HandoffEpoch        string       `json:"handoff_epoch,omitempty"`
	HandoffRecover      bool         `json:"handoff_recover,omitempty"`
	Rev                 int64        `json:"rev,omitempty"`
	Repo                RunRepo      `json:"repo,omitzero"`
	HookPrompts         HookPrompts  `json:"hook_prompts,omitzero"`
	ObservedClosed      []string     `json:"observed_closed,omitempty"`
	Force               bool         `json:"force,omitempty"`
	IdempotencyKey      string       `json:"idempotency_key,omitempty"`
	Project             string       `json:"project"`
	Source              string       `json:"source"`
	IssueID             string       `json:"issue_id"`
	IssueTitle          string       `json:"issue_title"`
	Issues              []RunIssue   `json:"issues,omitempty"`
	Task                TaskType     `json:"task"`
	DesignHook          string       `json:"design_hook,omitempty"`
	Harness             string       `json:"harness"`
	HarnessSessionID    string       `json:"harness_session_id,omitempty"`
	SessionRecheckFrom  *time.Time   `json:"session_recheck_from,omitempty"`
	Model               string       `json:"model"`
	Effort              string       `json:"effort"`
	Subagents           SubagentTier `json:"subagents"`
	SubagentsNote       string       `json:"subagents_note,omitempty"`
	Context             string       `json:"context,omitempty"`
	RequestedHost       string       `json:"requested_host"`
	AssignedHost        string       `json:"assigned_host,omitempty"`
	AvoidHosts          []string     `json:"avoid_hosts,omitempty"`
	Priority            Priority     `json:"priority"`
	DeliveryMethod      string       `json:"delivery_method"`
	ReviewMethod        string       `json:"review_method,omitempty"`
	MergePolicy         MergePolicy  `json:"merge_policy,omitempty"`
	SplitReviewBlock    bool         `json:"split_review_block,omitempty"`
	Status              RunStatus    `json:"status"`
	StatusMsg           string       `json:"status_msg,omitempty"`
	ErrorMsg            string       `json:"error_msg,omitempty"`
	StopReason          string       `json:"stop_reason,omitempty"`
	ExitCode            *int         `json:"exit_code,omitempty"`
	LastOutputTail      string       `json:"last_output_tail,omitempty"`
	BlockedOn           string       `json:"blocked_on,omitempty"`
	SendRefusal         string       `json:"send_refusal,omitempty"`
	Actions             []RunAction  `json:"actions,omitempty"`
	DisconnectedAt      *time.Time   `json:"disconnected_at,omitempty"`
	LastSeenAt          *time.Time   `json:"last_seen_at,omitempty"`
	PreDisconnectStatus RunStatus    `json:"pre_disconnect_status,omitempty"`
	DisconnectEscalated bool         `json:"disconnect_escalated,omitempty"`
	ProvisionAttempts   int          `json:"provision_attempts,omitempty"`
	NextRetryAt         *time.Time   `json:"next_retry_at,omitempty"`
	Branch              string       `json:"branch,omitempty"`
	SavedBranch         string       `json:"saved_branch,omitempty"`
	PRNumber            int          `json:"pr_number,omitempty"`
	PRURL               string       `json:"pr_url,omitempty"`
	PRState             string       `json:"pr_state,omitempty"`
	PRProblem           string       `json:"pr_problem,omitempty"`
	WorktreePath        string       `json:"worktree_path,omitempty"`
	WorktreeAcquiredAt  *time.Time   `json:"worktree_acquired_at,omitempty"`
	Sandbox             RunSandbox   `json:"sandbox,omitzero"`
	RexHost             string       `json:"rex_host,omitempty"`
	RexSessionID        string       `json:"rex_session_id,omitempty"`
	RexWindowID         string       `json:"rex_window_id,omitempty"`
	RexBlockID          string       `json:"rex_block_id,omitempty"`
	Launches            int          `json:"launches,omitempty"`
	ReviewBlockID       string       `json:"review_block_id,omitempty"`
	RunDir              string       `json:"run_dir,omitempty"`
	ArtifactDir         string       `json:"artifact_dir,omitempty"`
	CreatedAt           time.Time    `json:"created_at"`
	StartedAt           *time.Time   `json:"started_at,omitempty"`
	FinishedAt          *time.Time   `json:"finished_at,omitempty"`
	UpdatedAt           time.Time    `json:"updated_at"`
}

func (r Run) WasInterrupted() bool {
	if r.Status != RunParked {
		return false
	}
	switch r.StopReason {
	case StopReasonProcessCrashed, StopReasonBlockVanished:
		return true
	case StopReasonUserSuspend, StopReasonProcessExited:
		return false
	default:
		return strings.TrimSpace(r.ErrorMsg) != ""
	}
}

func (r Run) NeedsAttention() bool {
	switch r.Status {
	case RunBlocked, RunIdle, RunParked, RunAwaitingMerge:
		return true
	case RunDisconnected:
		return r.DisconnectEscalated
	default:
		return r.Status.IsTerminal()
	}
}

func (r Run) HoldsHostSlot() bool {
	if !r.Status.IsActive() {
		return false
	}
	return r.Status != RunDisconnected || !r.DisconnectEscalated
}

type RunEvent struct {
	Timestamp time.Time `json:"timestamp"`
	RunID     string    `json:"run_id"`
	Type      string    `json:"type"`
	Status    RunStatus `json:"status,omitempty"`
	Message   string    `json:"message,omitempty"`
	Source    string    `json:"source,omitempty"`
}

type Artifact struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	Project   string    `json:"project"`
	Kind      string    `json:"kind"`
	Path      string    `json:"path"`
	Title     string    `json:"title,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type DaemonStatus struct {
	Running     bool      `json:"running"`
	PID         int       `json:"pid"`
	SocketPath  string    `json:"socket_path"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	ActiveRuns  int       `json:"active_runs"`
	QueuedRuns  int       `json:"queued_runs"`
	LastPollAt  time.Time `json:"last_poll_at,omitempty"`
	ResourceErr string    `json:"resource_err,omitempty"`
}
