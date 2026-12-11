// Package keys resolves the key bindings of the list views: the built-in commands with their default key sequences,
// overlaid by the [keymap] of the config, which binds vim-style sequences such as "<leader>r" to an action or to a
// built-in command by name. The user's binding of a sequence replaces the default one.
package keys

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// DefaultLeader is the leader key when [settings] leader is not set: space.
const DefaultLeader = " "

// Builtin is a built-in command of the list views that [keymap] can bind by Name.
type Builtin struct {
	Name     string
	Defaults []string // default sequences in key notation
	Help     string   // short label for the which-key hint
}

// Builtins are the bindable built-in commands with their default keys, in help order.
var Builtins = []Builtin{
	{"down", []string{"j", "<down>"}, "down"},
	{"up", []string{"k", "<up>"}, "up"},
	{"top", []string{"gg"}, "top"},
	{"bottom", []string{"G"}, "bottom"},
	{"half_down", []string{"<c-d>"}, "half page down"},
	{"half_up", []string{"<c-u>"}, "half page up"},
	{"next_view", []string{"l", "<tab>", "<right>"}, "next view"},
	{"prev_view", []string{"h", "<s-tab>", "<left>"}, "previous view"},
	{"queue_view", []string{"Q"}, "queue view"},
	{"sessions_view", []string{"S"}, "sessions view"},
	{"mark", []string{"v"}, "mark"},
	{"mark_all", []string{"V"}, "mark all"},
	{"toggle_unread", []string{"u"}, "unread / read"},
	{"clear", []string{"<esc>"}, "clear marks and search"},
	{"search", []string{"/"}, "search"},
	{"command_line", []string{":"}, "command line"},
	{"edit_filter", []string{"F"}, "edit filter"},
	{"jump", []string{"<cr>"}, "jump in"},
	{"close_sessions", []string{"<leader>sc"}, "close sessions"},
	{"interrupt_sessions", []string{"<leader>si"}, "interrupt sessions"},
	{"item_shell", []string{"<leader>is"}, "shell"},
	{"jump_pair", []string{"gp"}, "jump to pair"},
	{"resume_claude", []string{"gr"}, "resume Claude session"},
	{"item_history", []string{"<leader>ih"}, "history"},
	{"item_note", []string{"<leader>in"}, "note"},
	{"snooze", []string{"<leader>iz"}, "snooze"},
	{"next_asking", []string{"<leader>sn"}, "next session asking"},
	{"agent_view", []string{"A"}, "agent view"},
	{"toggle_details", []string{"P"}, "details"},
	{"details_down", []string{"<pgdown>"}, "scroll details down"},
	{"details_up", []string{"<pgup>"}, "scroll details up"},
	{"open_url", []string{"o"}, "open in browser"},
	{"copy_id", []string{"y"}, "copy ID"},
	{"copy_url", []string{"Y"}, "copy URL"},
	{"refresh", []string{"R"}, "refresh"},
	{"reload_config", []string{"<c-r>"}, "reload config"},
	{"help", []string{"?"}, "help"},
	{"quit", []string{"q"}, "quit"},
}

// aliases are the former names of built-in commands, still accepted in [keymap]: the preview pane became the
// details pane, which also replaced the details screen.
var aliases = map[string]string{
	"toggle_preview": "toggle_details",
	"preview_down":   "details_down",
	"preview_up":     "details_up",
	"item_details":   "toggle_details",
}

// Canonical is the current name of the built-in command name, which may be a former one (see aliases).
func Canonical(name string) string {
	if n, ok := aliases[name]; ok {
		return n
	}
	return name
}

// IsBuiltin says whether name is a built-in command, by its current or a former name.
func IsBuiltin(name string) bool {
	_, ok := builtin(Canonical(name))
	return ok
}

func builtin(name string) (Builtin, bool) {
	for _, b := range Builtins {
		if b.Name == name {
			return b, true
		}
	}
	return Builtin{}, false
}

// named are the <name> spellings that differ from bubbletea's key names.
var named = map[string]string{
	"space": " ", "spc": " ", "tab": "tab", "s-tab": "shift+tab", "cr": "enter", "enter": "enter", "return": "enter",
	"esc": "esc", "bs": "backspace", "del": "delete", "lt": "<", "bslash": "\\",
}

// Parse turns key notation into the keys of the sequence as bubbletea names them (tea.KeyMsg.String()): every
// character outside <> is one key; <leader> is the leader, <space>, <tab>, <s-tab>, <cr>, <esc>, <bs>, <lt> the
// obvious keys, <c-x> is ctrl+x and any other <name> is passed through (<up>, <pgdown>, <ctrl+r>, <f1>).
func Parse(notation, leader string) ([]string, error) {
	var seq []string
	for s := notation; s != ""; {
		if s[0] == '<' {
			if end := strings.IndexByte(s, '>'); end > 1 {
				name := strings.ToLower(s[1:end])
				s = s[end+1:]
				switch {
				case name == "leader":
					seq = append(seq, leader)
				case named[name] != "":
					seq = append(seq, named[name])
				case strings.HasPrefix(name, "c-") && len(name) > 2:
					seq = append(seq, "ctrl+"+name[2:])
				default:
					seq = append(seq, name)
				}
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(s)
		seq = append(seq, string(r))
		s = s[n:]
	}
	if len(seq) == 0 {
		return nil, fmt.Errorf("empty key")
	}
	return seq, nil
}

// ParseLeader parses the [settings] leader value: empty = DefaultLeader, "space" or a single key in key notation.
func ParseLeader(s string) (string, error) {
	switch strings.ToLower(s) {
	case "":
		return DefaultLeader, nil
	case "space":
		return " ", nil
	}
	seq, err := Parse(s, "")
	if err != nil || len(seq) != 1 || seq[0] == "" {
		return "", fmt.Errorf("leader %q: want a single key such as \"space\", \",\" or \"\\\\\"", s)
	}
	return seq[0], nil
}

// Display renders a key sequence for the help and the which-key hint: the leader as <leader>, space as <space>,
// ctrl+x as ctrl-x; a sequence of one special key without brackets ("ctrl-d", "enter").
func Display(seq []string, leader string) string {
	var b strings.Builder
	for _, k := range seq {
		switch {
		case k == leader:
			b.WriteString("<leader>")
		case k == " ":
			b.WriteString("<space>")
		case utf8.RuneCountInString(k) == 1:
			b.WriteString(k)
		default:
			b.WriteString("<" + strings.ReplaceAll(k, "ctrl+", "ctrl-") + ">")
		}
	}
	s := b.String()
	if len(seq) == 1 && seq[0] != leader && strings.HasPrefix(s, "<") && strings.Count(s, "<") == 1 {
		return strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">")
	}
	return s
}

// Binding binds a key sequence to a built-in command or an action.
type Binding struct {
	Seq    []string
	Target string // built-in name or action name
	Action bool   // Target is an action
	User   bool   // from [keymap], not a default
	Raw    string // the notation as written ([keymap] key or default)
}

// Map is the resolved bindings.
type Map struct {
	Leader string
	bind   map[string]*Binding // by joined sequence
	prefix map[string]bool     // joined proper prefixes of bound sequences
}

func join(seq []string) string { return strings.Join(seq, "\x00") }

// Build resolves the default bindings overlaid by user ([keymap]: notation → action or built-in name, "" unbinds the
// sequence). isAction reports whether a name is an action. An error names the first bad [keymap] key, in sorted order.
func Build(user map[string]string, leader string, isAction func(string) bool) (*Map, error) {
	m := &Map{Leader: leader, bind: map[string]*Binding{}, prefix: map[string]bool{}}
	for _, b := range Builtins {
		for _, d := range b.Defaults {
			seq, _ := Parse(d, leader)
			m.bind[join(seq)] = &Binding{Seq: seq, Target: b.Name, Raw: d}
		}
	}
	raws := make([]string, 0, len(user))
	for k := range user {
		raws = append(raws, k)
	}
	sort.Strings(raws)
	seen := map[string]string{}
	for _, raw := range raws {
		seq, err := Parse(raw, leader)
		if err != nil {
			return nil, &KeyError{Key: raw, Err: err}
		}
		j := join(seq)
		if other, dup := seen[j]; dup {
			return nil, &KeyError{Key: raw, Err: fmt.Errorf("same keys as %q", other)}
		}
		seen[j] = raw
		target := user[raw]
		switch {
		case target == "":
			delete(m.bind, j)
		case isAction(target):
			m.bind[j] = &Binding{Seq: seq, Target: target, Action: true, User: true, Raw: raw}
		case IsBuiltin(target):
			m.bind[j] = &Binding{Seq: seq, Target: Canonical(target), User: true, Raw: raw}
		default:
			return nil, &KeyError{Key: raw, Err: fmt.Errorf("unknown action or built-in %q", target), Unknown: target}
		}
	}
	m.dropShadowedDefaults()
	for _, b := range m.bind {
		for i := 1; i < len(b.Seq); i++ {
			m.prefix[join(b.Seq[:i])] = true
		}
	}
	return m, nil
}

// dropShadowedDefaults removes the default bindings that collide with a user binding by prefix, so the user's keys
// always fire: a default that starts with a user sequence ("gg" under a user "g") would make the user's wait for
// the next key, and a default that a user sequence starts with ("<leader>is" under a user "<leader>isr") could never
// fire anyway. The built-in stays on its other keys, if any.
func (m *Map) dropShadowedDefaults() {
	user := map[string]bool{}
	for j, b := range m.bind {
		if b.User {
			user[j] = true
		}
	}
	for j, b := range m.bind {
		if b.User {
			continue
		}
		for u := range user {
			if strings.HasPrefix(u, j+"\x00") || strings.HasPrefix(j, u+"\x00") {
				delete(m.bind, j)
				break
			}
		}
	}
}

// KeyError is a [keymap] entry that does not resolve. Unknown is the target name when that is the problem.
type KeyError struct {
	Key     string
	Unknown string
	Err     error
}

func (e *KeyError) Error() string { return fmt.Sprintf("keymap %q: %v", e.Key, e.Err) }

// Lookup resolves the keys typed so far: the binding when seq is bound and no longer binding starts with it, more
// when seq is the start of a longer binding (wait for the next key); neither when seq leads nowhere.
func (m *Map) Lookup(seq []string) (b *Binding, more bool) {
	j := join(seq)
	if m.prefix[j] {
		return nil, true
	}
	return m.bind[j], false
}

// Unreachable says whether b never fires because a longer binding starts with its keys.
func (m *Map) Unreachable(b *Binding) bool { return m.prefix[join(b.Seq)] }

// Bindings are all bindings, sorted by their display.
func (m *Map) Bindings() []*Binding {
	out := make([]*Binding, 0, len(m.bind))
	for _, b := range m.bind {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return m.Display(out[i].Seq) < m.Display(out[j].Seq) })
	return out
}

// Display renders seq with the map's leader.
func (m *Map) Display(seq []string) string { return Display(seq, m.Leader) }

// Keys are the displays of the reachable sequences bound to built-in name, defaults first.
func (m *Map) Keys(name string) []string {
	var out []string
	if b, ok := builtin(name); ok {
		for _, d := range b.Defaults {
			seq, _ := Parse(d, m.Leader)
			if got := m.bind[join(seq)]; got != nil && got.Target == name && !got.Action && !m.Unreachable(got) {
				out = append(out, m.Display(seq))
			}
		}
	}
	for _, b := range m.Bindings() {
		if b.User && !b.Action && b.Target == name && !m.Unreachable(b) && !contains(out, m.Display(b.Seq)) {
			out = append(out, m.Display(b.Seq))
		}
	}
	return out
}

// Key is the first of Keys(name), "" when the command is unbound.
func (m *Map) Key(name string) string {
	if k := m.Keys(name); len(k) > 0 {
		return k[0]
	}
	return ""
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Next is a continuation of a pending sequence for the which-key hint.
type Next struct {
	Key   string // the next key, displayed
	Label string // the command's help or the action's name; "+N" for N longer bindings behind the key
}

// Continuations lists what may follow the pending keys, sorted by key.
func (m *Map) Continuations(pending []string) []Next {
	byKey := map[string]*Next{}
	groups := map[string]int{}
	for _, b := range m.bind {
		if len(b.Seq) <= len(pending) || join(b.Seq[:len(pending)]) != join(pending) {
			continue
		}
		k := Display(b.Seq[len(pending):len(pending)+1], "\x00") // the leader is a plain key here
		if len(b.Seq) == len(pending)+1 {
			label := b.Target
			if bi, ok := builtin(b.Target); ok && !b.Action {
				label = bi.Help
			}
			byKey[k] = &Next{Key: k, Label: label}
		} else {
			groups[k]++
		}
	}
	for k, n := range groups {
		if byKey[k] == nil {
			byKey[k] = &Next{Key: k, Label: fmt.Sprintf("+%d", n)}
		}
	}
	out := make([]Next, 0, len(byKey))
	for _, n := range byKey {
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
