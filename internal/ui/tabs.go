package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// tab is one rendered tab of the header.
type tab struct {
	text    string
	divider bool // a "¦" is drawn before it, unless it is the first one shown
	warn    bool // has items asking or waiting
}

// joinTabs draws tabs side by side with their dividers.
func joinTabs(tabs []tab) string {
	var b strings.Builder
	for i, t := range tabs {
		if i > 0 && t.divider {
			b.WriteString(sDim.Render("¦"))
		}
		b.WriteString(t.text)
	}
	return b.String()
}

// hiddenTabs is the marker for the tabs left out on one side: their count, in the warn color when one of them
// has items asking or waiting.
func hiddenTabs(tabs []tab, format string) string {
	if len(tabs) == 0 {
		return ""
	}
	st := sDim
	for _, t := range tabs {
		if t.warn {
			st = badgeStyle("warn")
		}
	}
	return st.Render(fmt.Sprintf(format, len(tabs)))
}

// scrollTabs draws the tabs that fit w columns, from *off on, with the number of hidden ones at each end. It moves
// *off as little as needed to keep the tab cur in view (-1: none has to be) and reports whether the result, with
// cur in it, fits.
func scrollTabs(tabs []tab, cur, w int, off *int) (string, bool) {
	draw := func(from, to int) string {
		return hiddenTabs(tabs[:from], "‹%d") + joinTabs(tabs[from:to]) + hiddenTabs(tabs[to:], "%d›")
	}
	fits := func(from, to int) bool { return lipgloss.Width(draw(from, to)) <= w }
	lastFrom := func(from int) int {
		// from the right: the marker goes with the last tab, so a longer range can fit where a shorter one doesn't
		for to := len(tabs); to > from; to-- {
			if fits(from, to) {
				return to
			}
		}
		return from
	}
	from := max(min(*off, len(tabs)), 0)
	if cur >= 0 {
		from = min(from, cur)
	}
	to := lastFrom(from)
	for from < cur && to <= cur {
		from++
		to = lastFrom(from)
	}
	for from > 0 && fits(from-1, to) { // no room left unused, e.g. after the terminal got wider
		from--
	}
	*off = from
	return draw(from, to), cur < to && fits(from, to)
}
