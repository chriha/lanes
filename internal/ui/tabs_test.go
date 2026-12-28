package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/session"
)

func tabsModel(width int) *Model {
	m := &Model{title: "lanes", width: width, fetchedAt: map[string]time.Time{}}
	for _, n := range []string{"review", "waiting", "mine", "approved", "todo", "plan", "blocked", "comments", "auto",
		"triage", "sync", "draft", "auto-review"} {
		m.views = append(m.views, &view{cfg: config.View{Name: n, Divider: n == "mine" || n == "todo" || n == "comments"}})
	}
	m.views = append(m.views, newQueueView(), newSessionsView())
	return m
}

// tabLabel is the text of a tab without items.
func tabLabel(v *view) string {
	if v.queue {
		return v.cfg.Name
	}
	return v.cfg.Name + " 0"
}

func TestHeaderKeepsTheCurrentTabInView(t *testing.T) {
	for _, width := range []int{30, 40, 50, 65, 66, 80, 122, 188, 250} {
		m := tabsModel(width)
		step := func(i int) {
			t.Helper()
			m.cur = i
			h := ansi.Strip(ansi.Truncate(m.header(), width, "")) // the terminal cuts the rest off
			if !strings.Contains(h, " "+tabLabel(m.views[i])+" ") {
				t.Errorf("width %d, tab %s is not in view: %q", width, m.views[i].cfg.Name, h)
			}
		}
		for i := range m.views {
			step(i)
		}
		for i := len(m.views) - 1; i >= 0; i-- {
			step(i)
		}
	}
}

func TestHeaderScrollsTheViewTabs(t *testing.T) {
	tests := []struct {
		name  string
		width int
		cur   []string // views visited in order
		want  string
		not   string
	}{
		{"all fit: no markers", 250, []string{"review"}, "review 0 waiting 0 ¦ mine 0", "›"},
		{"at the start only the right side is cut", 80, []string{"review"}, "lanes review 0", "‹"},
		{"at the end only the left side is cut", 80, []string{"auto-review"}, "auto-review 0 ¦ queue sessions 0", "›"},
		{"the built-in tabs stay", 80, []string{"todo"}, "¦ queue sessions 0", ""},
		{"a built-in tab keeps the scroll position", 80, []string{"auto-review", "sessions"}, "auto-review 0 ¦ queue sessions 0", "›"},
		{"on a phone the built-in tabs scroll too", 45, []string{"review"}, "lanes review 0 waiting 0 ¦ mine 0 12›", "sessions"},
		{"on a phone the last tab is reachable", 45, []string{"sessions"}, "queue sessions 0", "›"},
		{"back at the start", 80, []string{"auto-review", "review"}, "lanes review 0", "‹"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tabsModel(tt.width)
			var h string
			for _, name := range tt.cur {
				m.cur = m.viewIndex(func(v *view) bool { return v.cfg.Name == name })
				h = strings.Join(strings.Fields(ansi.Strip(m.header())), " ")
			}
			if !strings.Contains(h, tt.want) {
				t.Errorf("header %q lacks %q", h, tt.want)
			}
			if tt.not != "" && strings.Contains(h, tt.not) {
				t.Errorf("header %q has %q", h, tt.not)
			}
		})
	}
}

func TestHeaderRedrawKeepsTheTabsInPlace(t *testing.T) {
	for width := 30; width <= 130; width++ {
		m := tabsModel(width)
		for i := range 2 * len(m.views) { // to the last tab and back
			m.cur = min(i, 2*len(m.views)-1-i)
			first := m.header()
			if again := m.header(); again != first {
				t.Errorf("width %d, tab %s: %q became %q", width, m.views[m.cur].cfg.Name, ansi.Strip(first), ansi.Strip(again))
			}
		}
	}
}

func TestHeaderOnAPhoneShowsTabsBeforeTheStatus(t *testing.T) {
	m := tabsModel(45)
	m.newer = "v9.9.9" // part of the right side
	if h := ansi.Strip(m.header()); strings.Contains(h, "v9") || !strings.Contains(h, "mine 0 12›") {
		t.Errorf("header %q, want the tabs to take the room of the right side", h)
	}
}

func TestHeaderUsesTheRoomOfAWiderTerminal(t *testing.T) {
	m := tabsModel(80)
	m.cur = 12
	m.header()
	m.width = 250
	if h := ansi.Strip(m.header()); strings.Contains(h, "‹") || !strings.Contains(h, "review 0") {
		t.Errorf("header %q still hides tabs", h)
	}
}

func TestHiddenTabsMarker(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0) // termenv.TrueColor: render the colors the test compares
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	m := tabsModel(80)
	m.views[12].items = []item.Item{{ID: "a"}}
	m.sessByItem = map[string][]session.Info{"a": {{Claude: "asking"}}}
	hidden := 0
	h := m.header()
	for i := range m.views[:13] {
		if !strings.Contains(ansi.Strip(h), " "+m.views[i].cfg.Name+" ") {
			hidden++
		}
	}
	if want := badgeStyle("warn").Render(fmt.Sprintf("%d›", hidden)); hidden == 0 || !strings.Contains(h, want) {
		t.Errorf("header %q lacks the marker %q", h, want)
	}
	if got := hiddenTabs([]tab{{text: "x"}}, "%d›"); got != sDim.Render("1›") {
		t.Errorf("marker without attention %q, want it dim", got)
	}
}
