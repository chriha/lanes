package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/history"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/session"
)

func TestPreviewHidesIdentifier(t *testing.T) {
	tests := []struct {
		name   string
		fields map[string]any
	}{
		{"iid", map[string]any{"iid": "7", "labels": []string{"bug"}, "kind": "pr"}},
		{"number", map[string]any{"number": 12, "labels": []string{"bug"}, "kind": "pr"}},
		{"key", map[string]any{"key": "EQD-1010", "labels": []string{"bug"}, "kind": "ticket"}},
		{"no preferred field", map[string]any{"number": 12, "kind": "pr"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newNotesModel(t)
			m.data["p"] = []item.Item{{ID: "a", Fields: tt.fields}}
			m.rebuild()
			got := ansi.Strip(m.preview())
			for _, k := range []string{"iid ", "number ", "key "} {
				if strings.Contains(got, k) {
					t.Errorf("preview lists the identifier %q:\n%s", k, got)
				}
			}
			if _, ok := tt.fields["labels"]; ok && strings.Contains(got, "kind") {
				t.Errorf("preview lists a non-preferred field:\n%s", got)
			}
		})
	}
}

func TestPreviewShowsApprovers(t *testing.T) {
	m := newNotesModel(t)
	// enough fields to fill the pane: approved_by must still make the cut
	m.data["p"] = []item.Item{{ID: "a", Fields: map[string]any{
		"iid": "7", "branch": "feat/x", "target": "main", "labels": []string{"bug"}, "reviewers": []string{"kim", "alex"},
		"approved_by": []string{"kim", "alex"}, "assignees": []string{"me"}, "ci": "passed", "open_threads": 2,
	}}}
	m.rebuild()
	got := ansi.Strip(m.preview())
	if !strings.Contains(got, "approved_by kim, alex") {
		t.Errorf("preview lacks the approvers:\n%s", got)
	}
}

// fieldsModel has a command provider with fetched items, one never fetched, and a gitlab provider.
func fieldsModel(t *testing.T, width int) *Model {
	t.Helper()
	m := newNotesModel(t)
	m.cfg.Provider = map[string]config.Provider{
		"p":     {Type: "command", Command: "true"},
		"later": {Type: "command", Command: "true"},
		"gl":    {Type: "gitlab", Project: "g/p"},
	}
	m.data["p"] = []item.Item{
		{ID: "a", Fields: map[string]any{"foo": 1, "bar": "x"}},
		{ID: "b", Fields: map[string]any{"baz": true, "foo": 2}},
	}
	m.fetchedAt["p"] = time.Now()
	m.rebuild()
	m.width = width
	return m
}

// fieldsSection returns the help lines from the fields title on, ANSI stripped.
func fieldsSection(t *testing.T, m *Model) []string {
	t.Helper()
	lines := m.helpLines()
	for i, l := range lines {
		if f := strings.Fields(ansi.Strip(l)); len(f) > 0 && f[0] == "fields" {
			out := make([]string, 0, len(lines)-i)
			for _, l := range lines[i:] {
				out = append(out, ansi.Strip(l))
			}
			return out
		}
	}
	t.Fatalf("help has no fields section:\n%s", ansi.Strip(strings.Join(lines, "\n")))
	return nil
}

func TestHelpFieldsSection(t *testing.T) {
	m := fieldsModel(t, 200)
	sec := fieldsSection(t, m)
	text := strings.Join(sec, "\n")
	if strings.Contains(text, "state ") {
		t.Errorf("fields section is not at the bottom (the state path follows it):\n%s", text)
	}
	for _, want := range []struct{ label, keys string }{
		{"common", ".id .title .url .author .draft .note"},
		{"gitlab", ".approved .approved_by .approved_by_me .assignees .branch .ci .conflicts .diverged .iid .kind"},
		{"github", ".me .number .open_thread_by_me"},
		{"github-issues", ".assignees .blocked .blocked_by .blocking .closed_links"},
		{"linear", ".assignees .blocked .blocked_by .blocking .closed_links"},
		{"p (command)", ".bar .baz .foo"},
		{"later (command)", "fetch pending"},
		{"actions only", ".settings .session .action .vars"},
	} {
		found := false
		for _, l := range sec {
			if strings.HasPrefix(strings.TrimSpace(l), want.label+" ") && strings.Contains(l, want.keys) {
				found = true
			}
		}
		if !found {
			t.Errorf("fields section lacks a %q line with %q:\n%s", want.label, want.keys, text)
		}
	}
	if strings.Contains(text, "gl (command)") || strings.Contains(text, "auto") {
		t.Errorf("fields section lists a built-in provider as a command provider or auto:\n%s", text)
	}
	if last := sec[len(sec)-1]; !strings.Contains(last, "actions only") {
		t.Errorf("last help line = %q, want the actions only line", last)
	}
}

func TestHelpFieldsWrap(t *testing.T) {
	const width = 60
	m := fieldsModel(t, width)
	sec := fieldsSection(t, m)
	indent := -1
	for i, l := range sec {
		if w := lipgloss.Width(l); w > width {
			t.Errorf("line %d is %d wide, terminal is %d: %q", i, w, width, l)
		}
		if strings.HasPrefix(strings.TrimSpace(l), "gitlab ") {
			indent = strings.Index(l, ".approved")
			// the gitlab keys do not fit in 60 columns: the next line continues them, indented under the keys
			if i+1 >= len(sec) {
				t.Fatalf("no line after the gitlab line")
			}
			next := sec[i+1]
			if !strings.HasPrefix(next, strings.Repeat(" ", indent)+".") {
				t.Errorf("continuation %q is not indented to column %d", next, indent)
			}
		}
	}
	if indent < 0 {
		t.Fatalf("no gitlab line:\n%s", strings.Join(sec, "\n"))
	}
	joined := strings.Join(strings.Fields(strings.Join(sec, " ")), " ")
	if !strings.Contains(joined, ".target .ticket") || strings.Contains(joined, "…") {
		t.Errorf("wrapped keys are lost or truncated:\n%s", strings.Join(sec, "\n"))
	}
}

func TestPreviewShowsRelations(t *testing.T) {
	tests := []struct {
		name   string
		fields map[string]any
		want   []string
		absent []string
	}{
		{"open and closed", map[string]any{
			"number": 7, "labels": []string{"bug"}, "assignees": []string{"me"},
			"blocked_by": []string{"#7", "#8"}, "blocking": []string{}, "related": []string{"#1"},
			"closed_links": []string{"blocked_by:#9", "related:#12", "related:#13"},
		}, []string{"blocked_by  #7, #8, #9 ✓", "related     #1, #12 ✓, #13 ✓"}, []string{"blocking", "closed_links"}},
		{"only closed, decoded from JSON", map[string]any{
			"number": 7, "labels": []string{"bug"},
			"blocked_by": []any{}, "blocking": []any{}, "related": []any{},
			"closed_links": []any{"blocking:#3"},
		}, []string{"blocking    #3 ✓"}, []string{"blocked_by", "related", "closed_links"}},
		{"none", map[string]any{
			"number": 7, "labels": []string{"bug"},
			"blocked_by": []string{}, "blocking": []string{}, "related": []string{}, "closed_links": []string{},
		}, nil, []string{"blocked_by", "blocking", "related", "closed_links"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newNotesModel(t)
			m.data["p"] = []item.Item{{ID: "a", Fields: tt.fields}}
			m.rebuild()
			got := ansi.Strip(m.preview())
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("preview lacks %q:\n%s", w, got)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(got, a) {
					t.Errorf("preview has %q:\n%s", a, got)
				}
			}
		})
	}
}

func TestPreviewKeepsSessionAndLastRunLines(t *testing.T) {
	full := map[string]any{
		"number": 7, "branch": "feat/x", "labels": []string{"bug"}, "reviewers": []string{"r"}, "assignees": []string{"me"},
		"blocked_by": []string{"#1"}, "blocking": []string{"#2"}, "related": []string{"#3"},
	}
	tests := []struct {
		name    string
		fields  map[string]any
		session bool
		run     bool
		want    []string
	}{
		{"all relations, session and run", full, true, true, []string{"session", "last run"}},
		{"all relations, session only", full, true, false, []string{"session"}},
		{"all relations, run only", full, false, true, []string{"last run"}},
		{"few fields", map[string]any{"number": 7}, true, true, []string{"session", "last run"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newNotesModel(t)
			m.data["p"] = []item.Item{{ID: "a", Fields: tt.fields}}
			m.rebuild()
			if tt.session {
				m.sessByItem[session.Key("a")] = []session.Info{{Name: "s", ItemKey: session.Key("a"), Created: time.Now()}}
			}
			if tt.run {
				history.Append(history.Event{Item: session.Key("a"), Action: "work", Event: "finished"})
			}
			got := ansi.Strip(m.preview())
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("preview lacks %q:\n%s", w, got)
				}
			}
			if n := strings.Count(got, "\n"); n != previewH {
				t.Errorf("preview has %d rows, want %d:\n%s", n, previewH, got)
			}
		})
	}
}

func TestPreviewColorsLabels(t *testing.T) {
	fg := func(hex string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(hex)) }
	sep := func() string { return sText.Render(", ") }
	tests := []struct {
		name   string
		theme  config.Theme
		labels any
		want   func() string // the labels line after the key column, rendered with the active styles
	}{
		{"flat entry, case-insensitive, others in text color",
			config.Theme{Mode: "dark", Colors: config.Colors{Labels: map[string]string{"bug": "#F87171"}}},
			[]string{"Bug", "docs"},
			func() string { return fg("#F87171").Render("Bug") + sep() + sText.Render("docs") }},
		{"upper-case key matches a lower-case label, decoded from JSON",
			config.Theme{Mode: "dark", Colors: config.Colors{Labels: map[string]string{"BUG": "#F87171"}}},
			[]any{"docs", "bug"},
			func() string { return sText.Render("docs") + sep() + fg("#F87171").Render("bug") }},
		{"active mode's table wins over flat",
			config.Theme{Mode: "light",
				Colors: config.Colors{Labels: map[string]string{"bug": "#F87171"}},
				Light:  config.Colors{Labels: map[string]string{"bug": "#C53030"}},
				Dark:   config.Colors{Labels: map[string]string{"docs": "#60A5FA"}}},
			[]string{"bug", "docs"},
			func() string { return fg("#C53030").Render("bug") + sep() + sText.Render("docs") }},
		{"no labels table", config.Theme{Mode: "dark"}, []string{"bug", "docs"},
			func() string { return sText.Render("bug") + sep() + sText.Render("docs") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newNotesModel(t)
			trueColorTheme(t)
			cfg := *m.cfg
			cfg.Theme = tt.theme
			m.applyConfig(&cfg)
			m.data["p"] = []item.Item{{ID: "a", Fields: map[string]any{"number": 7, "labels": tt.labels}}}
			m.rebuild()
			want := " " + sDim.Render(fmt.Sprintf("%-12s", "labels")) + tt.want()
			if got := m.preview(); !strings.Contains(got, want+"\n") {
				t.Errorf("preview lacks the labels line %q:\n%q", want, got)
			}
		})
	}
}

func TestPreviewLabelColorsFollowReload(t *testing.T) {
	m := newNotesModel(t)
	trueColorTheme(t)
	m.data["p"] = []item.Item{{ID: "a", Fields: map[string]any{"number": 7, "labels": []string{"bug"}}}}
	m.rebuild()
	for _, tt := range []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"colored", map[string]string{"bug": "#F87171"}, "248;113;113"},
		{"recolored", map[string]string{"bug": "#4ADE80"}, "73;222;128"},
		{"entry removed", nil, "230;232;238"}, // the dark text color
	} {
		cfg := *m.cfg
		cfg.Theme = config.Theme{Mode: "dark", Colors: config.Colors{Labels: tt.labels}}
		m.applyConfig(&cfg)
		var line string
		for _, l := range strings.Split(m.preview(), "\n") {
			if strings.Contains(ansi.Strip(l), "labels") {
				line = l
			}
		}
		if !strings.Contains(line, tt.want+"mbug") {
			t.Errorf("%s: labels line %q, want bug in %s", tt.name, line, tt.want)
		}
	}
}

func TestPreviewTruncatesColoredLabels(t *testing.T) {
	m := newNotesModel(t)
	trueColorTheme(t)
	cfg := *m.cfg
	cfg.Theme = config.Theme{Mode: "dark", Colors: config.Colors{Labels: map[string]string{"bug": "#F87171", "docs": "#4ADE80"}}}
	m.applyConfig(&cfg)
	labels := []string{}
	for range 10 {
		labels = append(labels, "bug", "docs")
	}
	m.data["p"] = []item.Item{{ID: "a", Fields: map[string]any{"number": 7, "labels": labels}}}
	m.rebuild()
	m.width = 40
	for _, l := range strings.Split(m.preview(), "\n") {
		if w := ansi.StringWidth(l); w > m.width {
			t.Errorf("line is %d wide, want at most %d: %q", w, m.width, l)
		}
		if s := ansi.Strip(l); strings.HasPrefix(s, " labels") && !strings.HasSuffix(s, "…") {
			t.Errorf("long labels line is not truncated with …: %q", s)
		}
	}
}

func TestHelpDetailRowListsThreadKeys(t *testing.T) {
	m := fieldsModel(t, 200)
	help := ansi.Strip(strings.Join(m.helpLines(), "\n"))
	for _, want := range []string{"n/N next/prev open thread", "o open in browser"} {
		if !strings.Contains(help, want) {
			t.Errorf("details help row lacks %q", want)
		}
	}
}
