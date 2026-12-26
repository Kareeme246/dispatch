package daemon

import "testing"

func TestClientTrafficDoesNotTriggerPolls(t *testing.T) {
	for line, want := range map[string]bool{
		`{"type":"client_joined","payload":{"client":{"client_id":"client:1"}}}`:                                                           false,
		`{"type":"client_left","payload":{"client_id":"client:1"}}`:                                                                        false,
		`{"type":"session_event","payload":{"session_id":"s","event":{"type":"client_connected","payload":{"client_id":"client:1"}}}}`:     false,
		`{"type":"session_event","payload":{"session_id":"s","event":{"type":"client_disconnected","payload":{"client_id":"client:1"}}}}`:  false,
		`{"type":"session_event","payload":{"session_id":"s","event":{"type":"block_event","payload":{"name":"program_status_changed"}}}}`: true,
		`{"type":"session_removed","payload":{}}`:                                                                                          true,
		"not json": true,
	} {
		if got := changesRunState(line); got != want {
			t.Errorf("changesRunState(%s) = %v, want %v", line, got, want)
		}
	}
}
