package ui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/item"
)

// newLinksModel has a ticket view over provider "tickets" and a PR view over provider "prs".
func newLinksModel(t *testing.T, filters ...string) *Model {
	t.Helper()
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "HOME"} {
		t.Setenv(k, t.TempDir())
	}
	f := []string{"true", "true"}
	copy(f, filters)
	m := New(&config.Config{
		Provider: map[string]config.Provider{
			"tickets": {Type: "command", Command: "true"},
			"prs":     {Type: "command", Command: "true"},
		},
		View: []config.View{
			{Name: "tickets", Provider: "tickets", Filter: f[0]},
			{Name: "prs", Provider: "prs", Filter: f[1]},
		},
	})
	m.width, m.height = 120, 40
	return m
}

func ticket(id string) item.Item {
	return item.Item{ID: id, Title: "ticket " + id, Fields: map[string]any{"kind": "ticket"}}
}

func pull(id, ci string, draft bool, closes ...string) item.Item {
	return item.Item{ID: id, Title: "pr " + id, Draft: draft, Fields: map[string]any{
		"kind": "pr", "ci": ci, "ticket": "ABC-1", "closes": closes,
	}}
}

func viewItem(t *testing.T, m *Model, view, id string) item.Item {
	t.Helper()
	for _, v := range m.views {
		if v.cfg.Name != view {
			continue
		}
		for _, it := range v.items {
			if it.ID == id {
				return it
			}
		}
	}
	t.Fatalf("no %s in view %s", id, view)
	return item.Item{}
}

func TestPairFields(t *testing.T) {
	tests := []struct {
		name      string
		tickets   []item.Item
		prs       []item.Item
		wantPR    map[string]string // ticket id -> id of its pr field, absent when not listed
		wantIssue map[string]string // pr id -> id of its issue field
	}{
		{
			name:      "pair both ways",
			tickets:   []item.Item{ticket("#5"), ticket("#6")},
			prs:       []item.Item{pull("#9", "failed", true, "#5")},
			wantPR:    map[string]string{"#5": "#9"},
			wantIssue: map[string]string{"#9": "#5"},
		},
		{
			name:      "highest-numbered PR wins",
			tickets:   []item.Item{ticket("#5")},
			prs:       []item.Item{pull("#9", "ok", false, "#5"), pull("#12", "ok", false, "#5"), pull("#10", "ok", false, "#5")},
			wantPR:    map[string]string{"#5": "#12"},
			wantIssue: map[string]string{"#9": "#5", "#10": "#5", "#12": "#5"},
		},
		{
			name:      "first closed ticket the provider lists",
			tickets:   []item.Item{ticket("#7")},
			prs:       []item.Item{pull("#9", "ok", false, "#4", "#7")},
			wantPR:    map[string]string{"#7": "#9"},
			wantIssue: map[string]string{"#9": "#7"},
		},
		{
			name:    "closed ticket not listed: no pair",
			tickets: []item.Item{ticket("#5")},
			prs:     []item.Item{pull("#9", "ok", false, "#8")},
		},
		{
			name:    "a PR does not pair with a PR of its own provider",
			tickets: nil,
			prs:     []item.Item{pull("#9", "ok", false, "#10"), pull("#10", "ok", false)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newLinksModel(t)
			m.data["tickets"], m.data["prs"] = tt.tickets, tt.prs
			m.rebuild()
			for _, tk := range tt.tickets {
				got := viewItem(t, m, "tickets", tk.ID)
				pr, has := got.Fields["pr"].(map[string]any)
				want, wantHas := tt.wantPR[tk.ID]
				if has != wantHas || (has && pr["id"] != want) {
					t.Errorf("ticket %s: pr = %v, want %q (paired %v)", tk.ID, got.Fields["pr"], want, wantHas)
				}
				if _, ok := got.Fields["issue"]; ok {
					t.Errorf("ticket %s has an issue field", tk.ID)
				}
			}
			for _, p := range tt.prs {
				got := viewItem(t, m, "prs", p.ID)
				is, has := got.Fields["issue"].(map[string]any)
				want, wantHas := tt.wantIssue[p.ID]
				if has != wantHas || (has && is["id"] != want) {
					t.Errorf("pr %s: issue = %v, want %q (paired %v)", p.ID, got.Fields["issue"], want, wantHas)
				}
				if got.Fields["ticket"] != "ABC-1" {
					t.Errorf("pr %s: the ticket field is %v, want it untouched", p.ID, got.Fields["ticket"])
				}
			}
		})
	}
}

func TestPairFieldsReachFilters(t *testing.T) {
	m := newLinksModel(t, `pr != nil && pr.draft && pr.ci == "failed" && pr.title == "pr #9"`, `issue != nil && issue.title == "ticket #5"`)
	m.data["tickets"] = []item.Item{ticket("#5"), ticket("#6")}
	m.data["prs"] = []item.Item{pull("#9", "failed", true, "#5"), pull("#10", "ok", false)}
	m.rebuild()
	if got := itemIDs(m.views[0].items); !reflect.DeepEqual(got, []string{"#5"}) {
		t.Errorf("ticket view = %v, want [#5]", got)
	}
	if got := itemIDs(m.views[1].items); !reflect.DeepEqual(got, []string{"#9"}) {
		t.Errorf("pr view = %v, want [#9]", got)
	}
}

func TestPairKeepsFingerprint(t *testing.T) {
	m := newLinksModel(t)
	m.data["tickets"], m.data["prs"] = []item.Item{ticket("#5")}, []item.Item{pull("#9", "ok", false, "#5")}
	m.rebuild()
	paired := viewItem(t, m, "tickets", "#5")
	pairedPR := viewItem(t, m, "prs", "#9")
	if _, ok := paired.Fields["pr"]; !ok {
		t.Fatal("ticket not paired")
	}
	if got, want := paired.Fingerprint(), m.data["tickets"][0].Fingerprint(); got != want {
		t.Errorf("ticket fingerprint changed by the pair: %s vs %s", got, want)
	}
	if got, want := pairedPR.Fingerprint(), m.data["prs"][0].Fingerprint(); got != want {
		t.Errorf("pr fingerprint changed by the pair: %s vs %s", got, want)
	}
}

func TestPairRowMarkers(t *testing.T) {
	m := newLinksModel(t)
	m.data["tickets"] = []item.Item{ticket("#5"), ticket("#6")}
	m.data["prs"] = []item.Item{pull("#182", "failed", true, "#5")}
	m.rebuild()
	row := func(view, id string) string {
		it := viewItem(t, m, view, id)
		return ansi.Strip(m.row(it, false, idColWidth([]item.Item{it})))
	}
	tests := []struct {
		name, view, id string
		want, not      []string
	}{
		{"ticket shows the PR with its draft and CI badges", "tickets", "#5", []string{"→ !182", "draft", "✗ ci"}, nil},
		{"unpaired ticket", "tickets", "#6", nil, []string{"→", "ci"}},
		{"PR shows the ticket after the title", "prs", "#182", []string{"pr #182 #5"}, []string{"→"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := row(tt.view, tt.id)
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("row %q lacks %q", got, w)
				}
			}
			for _, n := range tt.not {
				if strings.Contains(got, n) {
					t.Errorf("row %q has %q", got, n)
				}
			}
		})
	}
}

// A higher-numbered PR of the ticket's own provider must not shadow the PR of another provider.
func TestPairIgnoresPRsOfTheTicketsProvider(t *testing.T) {
	m := newLinksModel(t)
	m.data["tickets"] = []item.Item{ticket("#5"), pull("#20", "ok", false, "#5")}
	m.data["prs"] = []item.Item{pull("#9", "ok", false, "#5")}
	m.rebuild()
	pr, ok := viewItem(t, m, "tickets", "#5").Fields["pr"].(map[string]any)
	if !ok || pr["id"] != "#9" {
		t.Errorf("pr = %v, want #9", pr)
	}
}

// gp jumps from an item to the other half of its pair, in the first view that lists it.
func TestJumpToPair(t *testing.T) {
	tests := []struct {
		name       string
		filters    []string // per view: tickets, prs
		keymap     map[string]string
		start      string // view the cursor starts in
		startID    string
		wantView   string
		wantID     string
		wantNotice string
	}{
		{name: "ticket jumps to its PR", start: "tickets", startID: "#5", wantView: "prs", wantID: "#182"},
		{name: "PR jumps to its ticket", start: "prs", startID: "#182", wantView: "tickets", wantID: "#5"},
		{name: "pair listed by no view", filters: []string{"true", "id == '#nope'"}, start: "tickets", startID: "#5",
			wantView: "tickets", wantID: "#5", wantNotice: "not listed in any view"},
		{name: "no pair", start: "tickets", startID: "#6", wantView: "tickets", wantID: "#6", wantNotice: "no pair"},
		{name: "g prefix wins over a keymap binding for p", keymap: map[string]string{"p": "x"}, start: "tickets", startID: "#5",
			wantView: "prs", wantID: "#182"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newLinksModel(t, tt.filters...)
			m.cfg.Keymap = tt.keymap
			m.cfg.Action = map[string]config.Action{"x": {Run: "false"}}
			m.level = lvErr // a stale level must not leak into the notice
			m.data["tickets"] = []item.Item{ticket("#4"), ticket("#5"), ticket("#6")}
			m.data["prs"] = []item.Item{pull("#7", "ok", false), pull("#182", "ok", false, "#5")}
			m.rebuild()
			for i, v := range m.views {
				if v.cfg.Name == tt.start {
					m.switchView(i)
				}
			}
			m.restoreCursor(tt.startID)
			settle(m, press(m, "g", "p"))
			if got := m.views[m.cur].cfg.Name; got != tt.wantView {
				t.Errorf("view = %q, want %q", got, tt.wantView)
			}
			if got := m.selectedID(); got != tt.wantID {
				t.Errorf("cursor item = %q, want %q", got, tt.wantID)
			}
			if !strings.Contains(m.notice, tt.wantNotice) {
				t.Errorf("notice = %q, want it to contain %q", m.notice, tt.wantNotice)
			}
			if tt.wantNotice != "" && m.level != lvWarn {
				t.Errorf("notice level = %v, want warn", m.level)
			}
			if tt.wantNotice == "" && m.notice != "" {
				t.Errorf("notice = %q, want none", m.notice)
			}
		})
	}
}

// With two views listing the PR, gp lands in the earlier tab.
func TestJumpToPairFirstView(t *testing.T) {
	m := newLinksModel(t)
	cfg := *m.cfg
	cfg.View = append(slices.Clone(cfg.View), config.View{Name: "prs2", Provider: "prs", Filter: "true"})
	m.applyConfig(&cfg)
	m.data["tickets"] = []item.Item{ticket("#5")}
	m.data["prs"] = []item.Item{pull("#182", "ok", false, "#5")}
	m.rebuild()
	settle(m, press(m, "g", "p"))
	if got := m.views[m.cur].cfg.Name; got != "prs" {
		t.Errorf("view = %q, want prs", got)
	}
}
