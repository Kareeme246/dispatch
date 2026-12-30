package harness

var promptReporters = map[string]bool{"claude": true, "codex": true, "agy": true}

func (r *Registry) ReportsPrompts(harnessName string) bool {
	return promptReporters[r.AdapterFor(harnessName)]
}
