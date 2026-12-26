package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func wizardLayoutModel(t *testing.T, width, height int) *Model {
	t.Helper()
	m, _, _, _ := newTestHarnessModel(t)
	m.width = width
	m.height = height
	proj, _ := m.selectedProject()
	m.wizard = newDispatchWizard(m.cfg, proj, model.Issue{
		Source: model.SourceGitHub,
		ID:     "42",
		Title:  "Guard wizard layout",
		URL:    "https://github.com/acme/alpha/issues/42",
	}, m.harnesses, m.hosts, m.harnessReg)
	m.wizard.stepIdx = slices.Index(m.wizard.steps, stepTask)
	m.wizard.syncCursorForCurrentStep()
	return m
}

func TestWizardAt60ColumnsUsesRealPaneWidthAndShowsAllTaskOptions(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{60, 20}, {80, 24}} {
		m := wizardLayoutModel(t, sz.w, sz.h)
		plain := xansi.Strip(m.render())
		lines := strings.Split(plain, "\n")
		lay := m.computeLayout()
		for i, line := range lines {
			if lipgloss.Width(line) > sz.w {
				t.Fatalf("%dx%d: line %d width %d > %d: %q", sz.w, sz.h, i, lipgloss.Width(line), sz.w, line)
			}
		}
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "─" {
				t.Fatalf("%dx%d: divider wrapped to a lone dash:\n%s", sz.w, sz.h, plain)
			}
			if strings.Contains(line, strings.Repeat("─", lay.mainInnerW+1)) {
				t.Fatalf("%dx%d: main divider wider than pane %d:\n%s", sz.w, sz.h, lay.mainInnerW, plain)
			}
		}
		for _, want := range []string{"[1] Plan", "[2] Implement", "[3] Plan + Implement"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("%dx%d: missing task option %q:\n%s", sz.w, sz.h, want, plain)
			}
		}
	}
}

func TestWizardFooterHintIsLayoutAware(t *testing.T) {
	narrow := wizardLayoutModel(t, 80, 24)
	narrowHints := narrow.footerHints()
	if strings.Contains(narrowHints, "scroll issue") || strings.Contains(narrowHints, "open link") {
		t.Fatalf("80x24 hides context pane but footer advertises hidden controls: %q", narrowHints)
	}
	narrow.wizard.stepIdx = slices.Index(narrow.wizard.steps, stepContext)
	narrow.wizard.syncCursorForCurrentStep()
	contextHints := narrow.footerHints()
	if strings.Contains(contextHints, "PgUp/PgDn issue") {
		t.Fatalf("80x24 hides context pane but context footer advertises issue scroll: %q", contextHints)
	}
	if !strings.Contains(contextHints, "Enter continue") {
		t.Fatalf("expected context continue hint, got %q", contextHints)
	}

	wide := wizardLayoutModel(t, 140, 40)
	wideHints := wide.footerHints()
	if !strings.Contains(wideHints, "scroll issue") || !strings.Contains(wideHints, "open link") {
		t.Fatalf("140x40 shows context pane and should advertise scroll/open: %q", wideHints)
	}
	wide.wizard.stepIdx = slices.Index(wide.wizard.steps, stepContext)
	wide.wizard.syncCursorForCurrentStep()
	if got := wide.footerHints(); !strings.Contains(got, "PgUp/PgDn issue") {
		t.Fatalf("wide context footer should mention issue scroll: %q", got)
	}
}

func TestWizardContextStepFitsAtMinimumWidths(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{60, 20}, {80, 24}} {
		m := wizardLayoutModel(t, sz.w, sz.h)
		m.wizard.stepIdx = slices.Index(m.wizard.steps, stepContext)
		m.wizard.syncCursorForCurrentStep()
		lay := m.computeLayout()
		wizardLines := m.wizard.renderMainWorkspace(m.styles, lay.mainInnerW, lay.paneInnerH, "", "")
		plain := xansi.Strip(strings.Join(wizardLines, "\n"))
		collapsed := strings.Join(strings.Fields(plain), " ")
		if !strings.Contains(collapsed, "would you like to add additional context?") {
			t.Fatalf("%dx%d: context question missing/clipped:\n%s", sz.w, sz.h, plain)
		}
		full := xansi.Strip(m.render())
		for i, line := range strings.Split(full, "\n") {
			if lipgloss.Width(line) > sz.w {
				t.Fatalf("%dx%d: line %d overflowed (%d > %d): %q", sz.w, sz.h, i, lipgloss.Width(line), sz.w, line)
			}
		}
	}
}

func TestWizardShowsMoreIndicatorWhenOptionsOverflow(t *testing.T) {
	harnesses := []harness.HarnessInfo{
		{Name: "a", Installed: true, Enabled: true},
		{Name: "b", Installed: true, Enabled: true},
		{Name: "c", Installed: true, Enabled: true},
		{Name: "d", Installed: true, Enabled: true},
		{Name: "e", Installed: true, Enabled: true},
		{Name: "f", Installed: true, Enabled: true},
	}
	w := newOptionsWizard(t, harnesses...)
	w.req.Task = model.TaskImplement
	w.steps = stepsForTask(model.TaskImplement)
	w.stepIdx = slices.Index(w.steps, stepHarness)
	w.syncCursorForCurrentStep()
	lines := w.renderVerticalAccordion(defaultStyles(), 35, 9, "")
	plain := xansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "more") || !strings.Contains(plain, "of 6 options") {
		t.Fatalf("expected more-options indicator when harness options overflow:\n%s", plain)
	}
	for i, line := range lines {
		if lipgloss.Width(line) > 35 {
			t.Fatalf("line %d width %d > 35: %q", i, lipgloss.Width(line), xansi.Strip(line))
		}
	}
}

func TestWizardAt60x14KeepsActiveStepAndOptionsVisibleAcrossAllSteps(t *testing.T) {
	m := wizardLayoutModel(t, 60, 14)
	w := m.wizard
	w.req.Task = model.TaskDesignImplement
	w.req.Harness = "claude"
	w.modelOptions = []string{"opus", "sonnet", "haiku"}
	w.steps = []wizardStep{
		stepTask,
		stepDesignHook,
		stepContext,
		stepHarness,
		stepModel,
		stepEffort,
		stepSubagents,
		stepTargetHost,
		stepPriority,
		stepReview,
		stepMerge,
		stepConfirm,
	}

	check := func(label string) string {
		t.Helper()
		plain := xansi.Strip(m.render())
		lines := strings.Split(plain, "\n")
		if len(lines) != 14 {
			t.Fatalf("%s: expected 14 lines, got %d:\n%s", label, len(lines), plain)
		}
		for i, line := range lines {
			if lipgloss.Width(line) > 60 {
				t.Fatalf("%s: line %d width %d > 60: %q", label, i, lipgloss.Width(line), line)
			}
		}
		curTitle := "▾  " + w.stepTitle(w.currentStep())
		if !strings.Contains(plain, curTitle) {
			t.Fatalf("%s: active step header %q missing at 60x14:\n%s", label, curTitle, plain)
		}
		if strings.Contains(plain, "1-0 of") {
			t.Fatalf("%s: inverted option range rendered:\n%s", label, plain)
		}
		return plain
	}

	for idx, step := range w.steps {
		w.stepIdx = idx
		w.editingCustomModel = false
		w.customModelErr = ""
		w.syncCursorForCurrentStep()
		opts := w.optionsForStep(step)
		plain := check(w.stepTitle(step))
		if len(opts) > 0 && !strings.Contains(plain, "▸ [") {
			t.Fatalf("%s: selected option missing at 60x14:\n%s", w.stepTitle(step), plain)
		}
		if step == stepContext {
			lay := m.computeLayout()
			wizardPlain := xansi.Strip(strings.Join(w.renderMainWorkspace(m.styles, lay.mainInnerW, lay.paneInnerH, "", ""), "\n"))
			collapsed := strings.Join(strings.Fields(wizardPlain), " ")
			if !strings.Contains(collapsed, "would you like to add additional context?") {
				t.Fatalf("context question missing at 60x14:\n%s", wizardPlain)
			}
		}
		if step == stepConfirm && !strings.Contains(plain, "Start an agent on") {
			t.Fatalf("confirm prompt missing at 60x14:\n%s", plain)
		}
	}

	w.stepIdx = slices.Index(w.steps, stepModel)
	w.syncCursorForCurrentStep()
	w.editingCustomModel = true
	w.customModelErr = "enter a model id"
	plain := check("model-custom")
	if !strings.Contains(plain, "▸ [") || !strings.Contains(plain, "custom model id") || !strings.Contains(plain, "enter a model id") {
		t.Fatalf("model custom input or option clipped at 60x14:\n%s", plain)
	}
}
