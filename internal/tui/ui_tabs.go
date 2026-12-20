package tui

import (
	"strings"
)

type tabItem struct {
	label  string
	active bool
	badge  bool
}

func renderOverlayTabBar(st styles, items []tabItem) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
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

func renderPaneTabBar(st styles, items []tabItem, paneFocused bool) string {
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
