package tui

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/store"
)

func (m *Model) loadProjectsFromStore() {
	if m.store == nil {
		return
	}
	projs, err := m.store.ListProjects()
	if err != nil {
		m.reportStoreReadError("projects", err, &m.storeProjectsErr)
		return
	}
	m.storeProjectsErr = ""
	m.projects = projs
	if len(m.projects) == 0 {
		m.selectedProjectName = ""
		m.projectCursor = 0
		m.clampProjectCursor()
		return
	}
	if m.selectedProjectName == "" {
		if m.projectCursor == 0 {
			m.projectCursor = 1
		}
		m.clampProjectCursor()
		return
	}
	found := false
	for i, p := range m.projects {
		if p.Name == m.selectedProjectName {
			found = true
			if m.projectCursor > len(m.projects)+1 {
				m.projectCursor = i + 2
			}
			break
		}
	}
	if !found {
		m.selectedProjectName = ""
	}
	m.clampProjectCursor()
}

func (m *Model) loadRunsFromStore() {
	if m.store == nil {
		return
	}
	runs, err := m.store.ListRuns(store.RunFilter{})
	if err != nil {
		m.reportStoreReadError("runs", err, &m.storeRunsErr)
		return
	}
	m.storeRunsErr = ""
	m.runs = runs
	m.syncRunDetail()
	m.clampAgentCursor()
}

func (m *Model) reportStoreReadError(kind string, err error, last *string) {
	msg := strings.TrimSpace(err.Error())
	if msg == "" || *last == msg {
		return
	}
	*last = msg
	m.setToast(fmt.Sprintf("Could not read %s from store: %s", kind, msg), true)
}
