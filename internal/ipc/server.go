package ipc

import "github.com/Kareeme246/dispatch/internal/model"

const (
	Protocol = 3

	CodeWrongMaster = "wrong_master"
	CodeNotServer   = "not_server"
	CodeNotAllowed  = "not_allowed"
	CodeNotFound    = "not_found"

	MaxFileChunk = 256 << 10
	MaxFileSize  = 20 << 20

	EventsLog      = "events.jsonl"
	DebugLog       = "debug.jsonl"
	LastOutput     = "last_output.txt"
	SandboxBlocked = "sandbox-blocked.txt"
	TaskPrompt     = "task_prompt.md"
	ArtifactDir    = "artifacts"
)

type ServerHello struct {
	Protocol int    `json:"protocol"`
	Version  string `json:"version"`
	Epoch    string `json:"epoch"`
}

type ServerState struct {
	MaxRuns    int      `json:"max_runs"`
	SlotsInUse int      `json:"slots_in_use"`
	QueuedRuns int      `json:"queued_runs"`
	Harnesses  []string `json:"harnesses"`

	Sandboxes       []model.SandboxStatus `json:"sandboxes,omitempty"`
	SandboxRequired bool                  `json:"sandbox_required,omitempty"`
}

type ServerChangesParams struct {
	Epoch  string `json:"epoch"`
	Since  int64  `json:"since"`
	WaitMS int    `json:"wait_ms"`
}

type ServerChanges struct {
	model.ChangeSet
	ServerState
}

type RunPapers struct {
	TaskPrompt string `json:"task_prompt"`
	Events     []byte `json:"events,omitempty"`
	Debug      []byte `json:"debug,omitempty"`
}

type ServerSubmitParams struct {
	Epoch           string    `json:"epoch"`
	Run             model.Run `json:"run"`
	Papers          RunPapers `json:"papers"`
	RequireSlot     bool      `json:"require_slot,omitempty"`
	RecoverExisting bool      `json:"recover_existing,omitempty"`
}

type ServerImportParams struct {
	Run    model.Run `json:"run"`
	Papers RunPapers `json:"papers"`
}

type ServerWithdrawResult struct {
	Run *model.Run `json:"run,omitempty"`
}

type ServerObserveParams struct {
	ID     string   `json:"id"`
	Closed []string `json:"closed"`
}

type ServerConfigureParams struct {
	MaxRuns *int `json:"max_runs"`
}

type ServerAliasParams struct {
	Alias string `json:"alias"`
	Force bool   `json:"force,omitempty"`
}

type ServerLimitParams struct {
	Alias   string `json:"alias"`
	MaxRuns *int   `json:"max_runs"`
}

type ServerImportResult struct {
	Imported []string        `json:"imported"`
	Failed   []ResumeFailure `json:"failed,omitempty"`
}

type RunFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

type RunFilesParams struct {
	ID      string `json:"id"`
	Refresh bool   `json:"refresh,omitempty"`
}

type RunFileParams struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
}

type RunFileChunk struct {
	Data []byte `json:"data"`
	Size int64  `json:"size"`
}
