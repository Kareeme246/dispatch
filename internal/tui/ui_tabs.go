package tui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
)

type tabItem struct {
	label  string
	active bool
	badge  bool
}

func renderOverlayTabBar(st styles, items []tabItem, maxWidths ...int) string {
	maxWidth := 0
	if len(maxWidths) > 0 {
		maxWidth = maxWidths[0]
	}
	build := func(compact bool) string {
		parts := make([]string, 0, len(items))
		for _, item := range items {
			label := item.label
			if compact {
				if item.badge {
					label = "● " + label
				}
				if item.active {
					parts = append(parts, st.overlayTabAct.Render(label))
				} else {
					parts = append(parts, st.overlayTabInact.Render(label))
				}
				continue
			}
			if item.active {
				lbl := " " + item.label + " "
				if item.badge {
					lbl = " ● " + item.label + " "
				}
				parts = append(parts, st.overlayTabAct.Render(lbl))
				continue
			}
			if item.badge {
				parts = append(parts, st.overlayLine.Render(" ")+st.overlayTabBadge.Render("●")+st.overlayLine.Render(" ")+st.overlayTabInact.Render(item.label+" "))
			} else {
				parts = append(parts, st.overlayTabInact.Render(" "+item.label+" "))
			}
		}
		return strings.Join(parts, st.overlayLine.Render(" "))
	}
	bar := build(false)
	if maxWidth > 0 && lipgloss.Width(bar) > maxWidth {
		bar = build(true)
	}
	if maxWidth > 0 && lipgloss.Width(bar) > maxWidth {
		var cut string
		items, cut = dropLeadingTabs(items, maxWidth, 0)
		bar = xansi.Truncate(st.overlayLine.Render(cut)+build(true), maxWidth, "…")
	}
	return bar
}

func dropLeadingTabs(items []tabItem, maxWidth, padding int) ([]tabItem, string) {
	active := slices.IndexFunc(items, func(item tabItem) bool { return item.active })
	cut := ""
	for active > 0 && lipgloss.Width(cut+tabsThrough(items, active))+padding*(active+1) > maxWidth-2 {
		items, active, cut = items[1:], active-1, "… "
	}
	return items, cut
}

func tabsThrough(items []tabItem, last int) string {
	labels := make([]string, 0, last+1)
	for _, item := range items[:last+1] {
		if item.badge {
			labels = append(labels, "● "+item.label)
			continue
		}
		labels = append(labels, item.label)
	}
	return strings.Join(labels, " ")
}

func renderPaneTabBar(st styles, items []tabItem, paneFocused bool, maxWidth int) string {
	bar := joinPaneTabs(st, items, paneFocused)
	if maxWidth <= 0 || lipgloss.Width(bar) <= maxWidth {
		return bar
	}
	items, cut := dropLeadingTabs(items, maxWidth, st.tabActive.GetHorizontalPadding())
	return xansi.Truncate(st.rowMuted.Render(cut)+joinPaneTabs(st, items, paneFocused), maxWidth, "…")
}

func joinPaneTabs(st styles, items []tabItem, paneFocused bool) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		label := item.label
		if item.badge {
			label = "● " + label
		}
		if item.active {
			if paneFocused {
				parts = append(parts, st.tabActive.Render(label))
			} else {
				parts = append(parts, st.tabActiveDim.Render(label))
			}
			continue
		}
		parts = append(parts, st.tabInactive.Render(label))
	}
	return strings.Join(parts, " ")
}
