package model

type GoneRun struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type ChangeSet struct {
	Epoch string    `json:"epoch"`
	Rev   int64     `json:"rev"`
	Reset bool      `json:"reset,omitempty"`
	Runs  []Run     `json:"runs,omitempty"`
	Gone  []GoneRun `json:"gone,omitempty"`
}
