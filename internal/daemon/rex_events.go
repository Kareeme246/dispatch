package daemon

import (
	"encoding/json"
	"strings"
)

type rexEventLine struct {
	Type    string `json:"type"`
	Payload struct {
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
	} `json:"payload"`
}

func changesRunState(line string) bool {
	var event rexEventLine
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		return true
	}
	return !strings.HasPrefix(event.Type, "client_") && !strings.HasPrefix(event.Payload.Event.Type, "client_")
}
