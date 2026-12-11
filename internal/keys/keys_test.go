package keys

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in     string
		leader string
		want   []string
	}{
		{"r", " ", []string{"r"}},
		{"gg", " ", []string{"g", "g"}},
		{"<leader>id", " ", []string{" ", "i", "d"}},
		{"<Leader>z", ",", []string{",", "z"}},
		{"<c-r>", " ", []string{"ctrl+r"}},
		{"<C-d>", " ", []string{"ctrl+d"}},
		{"<space>x", " ", []string{" ", "x"}},
		{"<cr>", " ", []string{"enter"}},
		{"<s-tab>", " ", []string{"shift+tab"}},
		{"<esc>", " ", []string{"esc"}},
		{"<lt>", " ", []string{"<"}},
		{"<pgdown>", " ", []string{"pgdown"}},
		{"<ctrl+r>", " ", []string{"ctrl+r"}},
		{"<", " ", []string{"<"}},
		{"a<b", " ", []string{"a", "<", "b"}},
		{"V", " ", []string{"V"}},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := Parse(tt.in, tt.leader)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
	if _, err := Parse("", " "); err == nil {
		t.Error("Parse(\"\") succeeded, want an error")
	}
}

func TestParseLeader(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{"", " ", false},
		{"space", " ", false},
		{"Space", " ", false},
		{"<space>", " ", false},
		{",", ",", false},
		{"\\", "\\", false},
		{"ab", "", true},
		{"<leader>", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseLeader(tt.in)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("ParseLeader(%q) = %q, %v; want %q (error %v)", tt.in, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestDisplay(t *testing.T) {
	tests := []struct {
		seq  []string
		want string
	}{
		{[]string{"j"}, "j"},
		{[]string{" ", "i", "d"}, "<leader>id"},
		{[]string{"ctrl+d"}, "ctrl-d"},
		{[]string{"enter"}, "enter"},
		{[]string{"g", "ctrl+x"}, "g<ctrl-x>"},
	}
	for _, tt := range tests {
		if got := Display(tt.seq, " "); got != tt.want {
			t.Errorf("Display(%q) = %q, want %q", tt.seq, got, tt.want)
		}
	}
	if got := Display([]string{" "}, ","); got != "space" {
		t.Errorf("space with another leader = %q, want space", got)
	}
}

func isAction(names ...string) func(string) bool {
	return func(n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
}

func TestBuild(t *testing.T) {
	tests := []struct {
		name     string
		user     map[string]string
		leader   string
		seq      []string // looked up
		want     string   // target, "" = unbound
		action   bool
		wantMore bool
		wantErr  string
	}{
		{name: "default single key", seq: []string{"j"}, want: "down"},
		{name: "default leader sequence", seq: []string{" ", "i", "h"}, want: "item_history"},
		{name: "leader alone waits", seq: []string{" "}, wantMore: true},
		{name: "leader group waits", seq: []string{" ", "s"}, wantMore: true},
		{name: "g waits", seq: []string{"g"}, wantMore: true},
		{name: "space marks nothing", seq: []string{" ", "q"}},
		{name: "action on a free key", user: map[string]string{"r": "review"}, seq: []string{"r"}, want: "review", action: true},
		{name: "user wins over a built-in", user: map[string]string{"v": "review"}, seq: []string{"v"}, want: "review", action: true},
		{name: "built-in on another key", user: map[string]string{"<leader>d": "item_history"}, seq: []string{" ", "d"}, want: "item_history"},
		{name: "former name of a built-in", user: map[string]string{"<leader>d": "toggle_preview"}, seq: []string{" ", "d"}, want: "toggle_details"},
		{name: "the details screen became the pane", user: map[string]string{"<leader>d": "item_details"}, seq: []string{" ", "d"}, want: "toggle_details"},
		{name: "unbind", user: map[string]string{"<leader>iz": ""}, seq: []string{" ", "i", "z"}},
		{name: "other leader", leader: ",", seq: []string{",", "i", "h"}, want: "item_history"},
		{name: "other leader frees space", leader: ",", seq: []string{" "}},
		{name: "unknown target", user: map[string]string{"r": "nope"}, wantErr: `keymap "r": unknown action or built-in "nope"`},
		{name: "same keys twice", user: map[string]string{"<leader>r": "review", " r": "review"}, wantErr: "same keys"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			leader := tt.leader
			if leader == "" {
				leader = DefaultLeader
			}
			m, err := Build(tt.user, leader, isAction("review"))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, more := m.Lookup(tt.seq)
			if more != tt.wantMore {
				t.Fatalf("more = %v, want %v", more, tt.wantMore)
			}
			got, action := "", false
			if b != nil {
				got, action = b.Target, b.Action
			}
			if got != tt.want || action != tt.action {
				t.Errorf("target = %q (action %v), want %q (action %v)", got, action, tt.want, tt.action)
			}
		})
	}
}

func TestUnreachable(t *testing.T) {
	m, err := Build(map[string]string{"g": "review", "gx": "review", "<leader>r": "review", "<leader>rr": "review", "r": "review"}, " ", isAction("review"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range m.Bindings() {
		if b.User && m.Unreachable(b) {
			got = append(got, b.Raw)
		}
	}
	if want := []string{"<leader>r", "g"}; !reflect.DeepEqual(got, want) {
		t.Errorf("unreachable = %q, want %q", got, want)
	}
}

// TestUserBindingsBeatDefaults checks that a user binding colliding with a default by prefix, either way, wins.
func TestUserBindingsBeatDefaults(t *testing.T) {
	tests := []struct {
		name   string
		user   map[string]string
		seq    string // typed keys
		want   string // target bound to seq; "" = none
		more   bool   // seq waits for the next key
		gone   string // a default sequence that no longer binds anything
		shadow string // built-in that lost the default
	}{
		{name: "user sequence under a default", user: map[string]string{"<leader>isr": "review"}, seq: "<leader>isr", want: "review",
			gone: "<leader>is", shadow: "item_shell"},
		{name: "user key a default starts with", user: map[string]string{"g": "review"}, seq: "g", want: "review",
			gone: "gg", shadow: "top"},
		{name: "unrelated defaults stay", user: map[string]string{"<leader>isr": "review"}, seq: "<leader>i", more: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := Build(tt.user, " ", isAction("review"))
			if err != nil {
				t.Fatal(err)
			}
			seq, _ := Parse(tt.seq, " ")
			b, more := m.Lookup(seq)
			got := ""
			if b != nil {
				got = b.Target
			}
			if got != tt.want || more != tt.more {
				t.Errorf("Lookup(%s) = %q, more %v; want %q, more %v", tt.seq, got, more, tt.want, tt.more)
			}
			if tt.gone != "" {
				gone, _ := Parse(tt.gone, " ")
				if b, _ := m.Lookup(gone); b != nil && !b.User {
					t.Errorf("default %s still binds %q", tt.gone, b.Target)
				}
				if slices.Contains(m.Keys(tt.shadow), tt.gone) {
					t.Errorf("Keys(%s) = %q, still lists %s", tt.shadow, m.Keys(tt.shadow), tt.gone)
				}
			}
		})
	}
}

func TestKeys(t *testing.T) {
	m, err := Build(map[string]string{"<leader>d": "item_history", "<leader>is": "", "P": "review"}, " ", isAction("review"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.Keys("item_history"), []string{"<leader>ih", "<leader>d"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Keys(item_history) = %q, want %q", got, want)
	}
	if got := m.Key("item_shell"); got != "" {
		t.Errorf("unbound item_shell has key %q", got)
	}
	if got := m.Key("toggle_details"); got != "" {
		t.Errorf("toggle_details replaced by an action still has key %q", got)
	}
	if got, want := m.Keys("down"), []string{"j", "down"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Keys(down) = %q, want %q", got, want)
	}
}

func TestContinuations(t *testing.T) {
	m, err := Build(nil, " ", isAction())
	if err != nil {
		t.Fatal(err)
	}
	got := m.Continuations([]string{" "})
	want := []Next{{"i", "+4"}, {"s", "+3"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after <leader>: %v, want %v", got, want)
	}
	got = m.Continuations([]string{" ", "s"})
	want = []Next{{"c", "close sessions"}, {"i", "interrupt sessions"}, {"n", "next session asking"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after <leader>s: %v, want %v", got, want)
	}
}

// Every built-in has a unique name and default keys that parse, and no default is bound twice.
func TestBuiltinsConsistent(t *testing.T) {
	names, seqs := map[string]bool{}, map[string]string{}
	for _, b := range Builtins {
		if names[b.Name] {
			t.Errorf("built-in %q twice", b.Name)
		}
		names[b.Name] = true
		for _, d := range b.Defaults {
			seq, err := Parse(d, DefaultLeader)
			if err != nil {
				t.Errorf("%s: %q: %v", b.Name, d, err)
			}
			if other, dup := seqs[join(seq)]; dup {
				t.Errorf("%q bound to %s and %s", d, other, b.Name)
			}
			seqs[join(seq)] = b.Name
		}
	}
}
