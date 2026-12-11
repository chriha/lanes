// Package config loads the TOML config, writing a default on first run.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template/parse"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/filter"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/keys"
)

type Settings struct {
	PollInterval string `toml:"poll_interval"`
	PollBlurred  string `toml:"poll_interval_blurred"` // poll interval while the terminal is unfocused
	Details      bool   `toml:"details"`               // show the details pane at startup (toggle with P)
	// Preview is the former name of Details, still read; foldPreview moves it into Details after each decode.
	Preview       *bool  `toml:"preview"`
	NoNotify      bool   `toml:"no_notify"`
	NoUpdateCheck bool   `toml:"no_update_check"` // never ask GitHub whether a newer lanes release exists
	ClaudeDir     string `toml:"claude_dir"`      // Claude config dir whose usage the footer shows, e.g. ~/.claude
	// MaxSessions caps the live sessions actions start before lanes asks to confirm; nil = unset (see SessionLimit).
	MaxSessions *int `toml:"max_claude_sessions"`
	// StuckAfter is how long a working Claude session may go without a hook event before it is flagged stuck, as a
	// duration string; empty = DefaultStuckAfter, "0" = off. An action's own stuck_after wins (see Config.StuckAfter).
	StuckAfter string `toml:"stuck_after"`
	// Leader is the key <leader> stands for in [keymap]: "space" (default) or one key in key notation, such as ",".
	Leader string `toml:"leader"`
}

// DefaultStuckAfter is the stuck threshold when neither the settings nor the action set one.
const DefaultStuckAfter = 10 * time.Minute

// SessionLimit is how many live action sessions lanes starts without asking: 3 when unset, 0 = no limit.
func (s Settings) SessionLimit() int {
	if s.MaxSessions == nil {
		return 3
	}
	return *s.MaxSessions
}

// Colors are hex colors like "#A78BFA" overriding the default adaptive palette.
type Colors struct {
	Accent string `toml:"accent"`
	OK     string `toml:"ok"`
	Warn   string `toml:"warn"`
	Bad    string `toml:"bad"`
	Info   string `toml:"info"`

	Text      string `toml:"text"`
	Dim       string `toml:"dim"`
	Selection string `toml:"selection"`

	Labels map[string]string `toml:"labels"` // label name (case-insensitive) -> hex color, for the details pane's labels line

	AgentView AgentView `toml:"agent_view"` // the agent view's colors, overriding its neon defaults
}

// AgentView holds the [theme.agent_view] table: hex colors overriding the agent view's neon defaults.
type AgentView struct {
	Text      string `toml:"text"`
	Dim       string `toml:"dim"`
	Accent    string `toml:"accent"`
	Track     string `toml:"track"`
	Opus      string `toml:"opus"`
	Sonnet    string `toml:"sonnet"`
	Haiku     string `toml:"haiku"`
	OK        string `toml:"ok"`
	Bad       string `toml:"bad"`
	Selection string `toml:"selection"`
}

// Theme holds the [theme] table: the flat color keys apply to both modes, [theme.light] / [theme.dark] to one.
type Theme struct {
	Colors
	Mode  string `toml:"mode"` // system (default, the terminal background) | light | dark
	Light Colors `toml:"light"`
	Dark  Colors `toml:"dark"`
}

var hexColor = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// validate rejects any non-empty color that is not #RGB or #RRGGBB, in the table and its labels and agent_view.
func (c Colors) validate(prefix string) error {
	if err := validateHexFields(c, prefix); err != nil {
		return err
	}
	if err := validateHexFields(c.AgentView, prefix+"agent_view."); err != nil {
		return err
	}
	return validateLabels(c.Labels, prefix+"labels.")
}

// validateHexFields rejects any non-empty string field of the struct colors that is not #RGB or #RRGGBB; it walks
// the string fields, so new keys are covered.
func validateHexFields(colors any, prefix string) error {
	v := reflect.ValueOf(colors)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Kind() != reflect.String {
			continue
		}
		if s := v.Field(i).String(); s != "" && !hexColor.MatchString(s) {
			return fmt.Errorf("%s%s %q: want #RGB or #RRGGBB", prefix, v.Type().Field(i).Tag.Get("toml"), s)
		}
	}
	return nil
}

// validateLabels rejects a label color that is not #RGB or #RRGGBB, and two names that differ only in case.
func validateLabels(labels map[string]string, prefix string) error {
	names := make([]string, 0, len(labels))
	for name := range labels {
		names = append(names, name)
	}
	sort.Strings(names) // deterministic errors
	seen := map[string]string{}
	for _, name := range names {
		if s := labels[name]; !hexColor.MatchString(s) {
			return fmt.Errorf("%s%s %q: want #RGB or #RRGGBB", prefix, name, s)
		}
		lower := strings.ToLower(name)
		if prev, ok := seen[lower]; ok {
			return fmt.Errorf("%s%s: same label as %s%s (names match case-insensitively)", prefix, name, prefix, prev)
		}
		seen[lower] = name
	}
	return nil
}

// dropShadowedLabels removes the label keys of merged that a project label key overrides by differing only in case,
// so the project's spelling replaces the global one instead of both colliding in validateLabels.
func dropShadowedLabels(merged *Colors, project Colors) {
	for name := range merged.Labels {
		if _, ok := project.Labels[name]; ok {
			continue
		}
		for pname := range project.Labels {
			if strings.EqualFold(name, pname) {
				delete(merged.Labels, name)
				break
			}
		}
	}
}

func (t Theme) validate() error {
	switch t.Mode {
	case "", "system", "light", "dark":
	default:
		return fmt.Errorf("theme.mode %q: want system, light or dark", t.Mode)
	}
	if err := t.Colors.validate("theme."); err != nil {
		return err
	}
	if err := t.Light.validate("theme.light."); err != nil {
		return err
	}
	return t.Dark.validate("theme.dark.")
}

type Provider struct {
	Type     string `toml:"type"`      // gitlab | github | github-issues | linear | auto (github for a github.com origin, else gitlab) | command
	Project  string `toml:"project"`   // gitlab: group/project, github: owner/repo; empty = detect from git remote
	Command  string `toml:"command"`   // command: shell command printing a JSON array of items
	Team     string `toml:"team"`      // linear: team key, e.g. ENG (required)
	TokenEnv string `toml:"token_env"` // linear: env var holding the API key; empty = LINEAR_API_KEY
}

type View struct {
	Name     string  `toml:"name"`
	Provider string  `toml:"provider"`
	Filter   string  `toml:"filter"`
	Sort     string  `toml:"sort"`    // comma-separated fields, "-" prefix = descending; empty = provider order
	Groups   []Group `toml:"groups"`  // named filters; an item goes into the first group it matches, the rest stay ungrouped
	Divider  bool    `toml:"divider"` // draw a dim separator before this tab
	// OnEnter names an action started on items that newly appear in this view; empty = none.
	OnEnter string `toml:"on_enter"`
	// OnEnterRepeat lets an item that left and re-joined the view fire OnEnter again once its last auto-run is older
	// than this cooldown (a Go duration such as "24h"); nil = unset (see OnEnterCooldown).
	OnEnterRepeat *time.Duration `toml:"on_enter_repeat"`
}

// OnEnterCooldown is how long after its last auto-run an item that re-joined the view fires OnEnter again; 0 = never
// (on_enter_repeat unset: OnEnter fires once per item).
func (v View) OnEnterCooldown() time.Duration {
	if v.OnEnterRepeat == nil {
		return 0
	}
	return *v.OnEnterRepeat
}

// Group is a named filter inside a view.
type Group struct {
	Name   string `toml:"name"`
	Filter string `toml:"filter"`
}

type Action struct {
	Type    string         `toml:"type"`    // session (default): tmux session you can jump into | run: headless, result shown in the footer
	Run     string         `toml:"run"`     // templated shell command, e.g. claude --settings {{.settings}} "/x {{.iid}}"
	Resume  string         `toml:"resume"`  // optional; templated like run, plus {{.claude_session}}: resumes a finished Claude session (gr)
	Cwd     string         `toml:"cwd"`     // templated working dir; empty = current dir
	Confirm string         `toml:"confirm"` // none (default) | single; multi-item runs always confirm
	Vars    map[string]any `toml:"vars"`    // available in templates as {{.vars.name}}
	Refresh bool           `toml:"refresh"` // run type: refetch providers when finished
	When    string         `toml:"when"`    // expr against the item's fields; the action only runs on matching items (empty = all)
	Jump    bool           `toml:"jump"`    // session type: on a single item, attach to the session once started (or if running)
	// Follow-ups started on the same item when this action's session or run exits: 0 → OnSuccess, else OnFailure.
	OnSuccess string `toml:"on_success"`
	OnFailure string `toml:"on_failure"`

	StuckAfter string `toml:"stuck_after"` // duration after which a quiet working session is flagged stuck; "0" = off; empty = the [settings] value

	WhenFilter *filter.Filter `toml:"-"` // compiled When; filled by CompileWhen (config load), nil on a hand-built action
}

// CompileWhen compiles When into WhenFilter; an empty When yields a filter matching everything. Config load calls it
// for every action, so a hand-built action must too (a nil WhenFilter matches everything).
func (a *Action) CompileWhen() error {
	f, err := filter.Compile(a.When)
	if err != nil {
		return err
	}
	a.WhenFilter = f
	return nil
}

// ClaudeSessionField is the template field holding the Claude session id to resume; only resume templates define it.
const ClaudeSessionField = "claude_session"

// usesField reports whether template text refers to the top-level field name ({{.name}}, {{$.name}}). Inside
// with/range the dot is rebound, but a field of that name is still taken as a use. Text that does not parse reports
// false: doctor and running the action report the parse error with the template functions the UI defines.
func usesField(text, name string) bool {
	tree := parse.New("")
	tree.Mode = parse.SkipFuncCheck
	if _, err := tree.Parse(text, "", "", map[string]*parse.Tree{}); err != nil || tree.Root == nil {
		return false
	}
	return nodeUsesField(tree.Root, name)
}

func nodeUsesField(n parse.Node, name string) bool {
	switch n := n.(type) {
	case *parse.FieldNode:
		return len(n.Ident) > 0 && n.Ident[0] == name
	case *parse.VariableNode:
		return len(n.Ident) > 1 && n.Ident[0] == "$" && n.Ident[1] == name
	case *parse.ChainNode:
		return nodeUsesField(n.Node, name)
	case *parse.ListNode:
		for _, c := range n.Nodes {
			if nodeUsesField(c, name) {
				return true
			}
		}
	case *parse.ActionNode:
		return nodeUsesField(n.Pipe, name)
	case *parse.PipeNode:
		for _, c := range n.Cmds {
			if nodeUsesField(c, name) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, a := range n.Args {
			if nodeUsesField(a, name) {
				return true
			}
		}
	case *parse.IfNode:
		return branchUsesField(&n.BranchNode, name)
	case *parse.RangeNode:
		return branchUsesField(&n.BranchNode, name)
	case *parse.WithNode:
		return branchUsesField(&n.BranchNode, name)
	case *parse.TemplateNode:
		return n.Pipe != nil && nodeUsesField(n.Pipe, name)
	}
	return false
}

func branchUsesField(b *parse.BranchNode, name string) bool {
	return nodeUsesField(b.Pipe, name) ||
		(b.List != nil && nodeUsesField(b.List, name)) ||
		(b.ElseList != nil && nodeUsesField(b.ElseList, name))
}

// ShellAction is the name of the built-in shell session (key t); config actions cannot use it.
const ShellAction = "shell"

// QueueView is the name of the built-in queue view (key Q); configured views cannot use it.
const QueueView = "queue"

// SessionsView is the name of the built-in sessions view (key S); configured views cannot use it.
const SessionsView = "sessions"

// Marker is a short text (an emoji, "AI") shown after the name in a list row when the item carries any of Labels.
type Marker struct {
	Text   string   `toml:"text"`
	Labels []string `toml:"labels"` // matched against an item's labels, case-insensitively
	Color  string   `toml:"color"`  // #RGB or #RRGGBB; empty = the row's text color
}

type Config struct {
	Settings Settings            `toml:"settings"`
	Provider map[string]Provider `toml:"provider"`
	View     []View              `toml:"view"`
	Marker   []Marker            `toml:"marker"`
	Keymap   map[string]string   `toml:"keymap"`
	Action   map[string]Action   `toml:"action"`
	Theme    Theme               `toml:"theme"`
	// Profile holds the global config's named bundles of views, actions and keymap ([profile.<name>]).
	Profile map[string]Profile `toml:"profile"`
	// Profiles names the profiles the project file selects, applied in order over the global top-level config.
	Profiles []string `toml:"profiles"`
}

// Profile is a named set of views, actions and keymap entries in the global config that a project selects with
// profiles = [...]; it adds or replaces global top-level items by name, and the project's own items win over it.
type Profile struct {
	View   []View            `toml:"view"`
	Action map[string]Action `toml:"action"`
	Keymap map[string]string `toml:"keymap"`
}

// origins records which profile a view, action or keymap key came from, so validation errors can name it.
type origins struct{ view, action, key map[string]string }

// label is the error prefix for an item: p alone, or p followed by the profile it came from.
func label(p string, from map[string]string, name string) string {
	if prof, ok := from[name]; ok {
		return fmt.Sprintf("%s: profile %q", p, prof)
	}
	return p
}

// applyProfiles folds the named profiles of c, in order, over its top-level views, actions and keymap (later wins,
// by name as the project overlay does) and returns where each item came from. path is the file that selects them.
func applyProfiles(c *Config, names []string, path string) (origins, error) {
	o := origins{view: map[string]string{}, action: map[string]string{}, key: map[string]string{}}
	for _, name := range names {
		prof, ok := c.Profile[name]
		if !ok {
			defined := make([]string, 0, len(c.Profile))
			for d := range c.Profile {
				defined = append(defined, d)
			}
			sort.Strings(defined)
			list := strings.Join(defined, ", ")
			if list == "" {
				list = "none"
			}
			return o, fmt.Errorf("%s: unknown profile %q (defined: %s)", path, name, list)
		}
		c.View = mergeViews(c.View, prof.View)
		for _, v := range prof.View {
			o.view[v.Name] = name
		}
		if len(prof.Action) > 0 && c.Action == nil {
			c.Action = map[string]Action{}
		}
		for n, a := range prof.Action {
			c.Action[n], o.action[n] = a, name
		}
		if len(prof.Keymap) > 0 && c.Keymap == nil {
			c.Keymap = map[string]string{}
		}
		for k, a := range prof.Keymap {
			c.Keymap[k], o.key[k] = a, name
		}
	}
	return o, nil
}

// ProjectFile is the per-project config, found in the working directory or the nearest parent
// (the search stops at the home directory).
const ProjectFile = ".lanes.toml"

func Path() string { return filepath.Join(app.ConfigDir(), "config.toml") }

// ProjectPath returns the nearest project config, or "" when there is none.
func ProjectPath() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	home, _ := os.UserHomeDir()
	for {
		p := filepath.Join(dir, ProjectFile)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir || dir == home {
			return ""
		}
		dir = parent
	}
}

// foldPreview moves the former preview setting, decoded into s from the file md describes, into Details, unless
// that file sets details too: details wins.
func foldPreview(s *Settings, md toml.MetaData) {
	if s.Preview != nil && !md.IsDefined("settings", "details") {
		s.Details = *s.Preview
	}
	s.Preview = nil
}

// CheckFile parses the config file at path on its own, without merging it with another or validating the result.
func CheckFile(path string) error {
	var c Config
	if _, err := toml.DecodeFile(path, &c); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return rejectBareRepeat(path)
}

// UsesField reports whether template text refers to the top-level field name ({{.name}}).
func UsesField(text, name string) bool { return usesField(text, name) }

// Mtime is the newest modification time of the config files in use (0 if none exist).
func Mtime() time.Time {
	var t time.Time
	for _, p := range []string{Path(), ProjectPath()} {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(t) {
			t = st.ModTime()
		}
	}
	return t
}

func mergeViews(global, project []View) []View {
	out := append([]View{}, global...)
	for _, pv := range project {
		replaced := false
		for i := range out {
			if out[i].Name == pv.Name {
				out[i], replaced = pv, true
			}
		}
		if !replaced {
			out = append(out, pv)
		}
	}
	return out
}

// mergeMarkers lays the project's markers over the global ones: one with the same text replaces it in place, the
// others are appended.
func mergeMarkers(global, project []Marker) []Marker {
	var out []Marker
	out = append(out, global...)
	for _, pm := range project {
		replaced := false
		for i := range out {
			if out[i].Text == pm.Text {
				out[i], replaced = pm, true
			}
		}
		if !replaced {
			out = append(out, pm)
		}
	}
	return out
}

// validateMarkers checks the [[marker]] entries of one file: each needs text and labels, a valid color, and its
// text must be unique within the file. path names the file in the error.
func validateMarkers(markers []Marker, path string) error {
	seen := map[string]bool{}
	for i, m := range markers {
		if m.Text == "" {
			return fmt.Errorf("%s: marker %d: text must not be empty", path, i+1)
		}
		if len(m.Labels) == 0 {
			return fmt.Errorf("%s: marker %q: labels must list at least one label", path, m.Text)
		}
		if m.Color != "" && !hexColor.MatchString(m.Color) {
			return fmt.Errorf("%s: marker %q: color %q: want #RGB or #RRGGBB", path, m.Text, m.Color)
		}
		if seen[m.Text] {
			return fmt.Errorf("%s: marker %q: duplicate text", path, m.Text)
		}
		seen[m.Text] = true
	}
	return nil
}

func (c Config) Poll() time.Duration {
	d, err := time.ParseDuration(c.Settings.PollInterval)
	if err != nil || d < 5*time.Second {
		return 30 * time.Second
	}
	return d
}

// StuckAfter is the stuck threshold for the named action's sessions: the action's stuck_after when set, else
// [settings] stuck_after, else DefaultStuckAfter; 0 = never flag.
func (c Config) StuckAfter(action string) time.Duration {
	if a, ok := c.Action[action]; ok && a.StuckAfter != "" {
		return parseStuckAfter(a.StuckAfter)
	}
	if c.Settings.StuckAfter != "" {
		return parseStuckAfter(c.Settings.StuckAfter)
	}
	return DefaultStuckAfter
}

// parseStuckAfter reads a validated stuck_after value; an invalid one reads as off (validateStuckAfter rejects it at load).
func parseStuckAfter(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

// validateStuckAfter rejects a stuck_after that is not a non-negative Go duration ("10m", "0").
func validateStuckAfter(s string) error {
	if s == "" {
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q: want a duration such as \"10m\", or \"0\" to turn it off", s)
	}
	if d < 0 {
		return fmt.Errorf("%q: must not be negative", s)
	}
	return nil
}

// PollBlurred is the poll interval while the terminal is unfocused: 5m when unset or invalid, never below Poll().
func (c Config) PollBlurred() time.Duration {
	d, err := time.ParseDuration(c.Settings.PollBlurred)
	if err != nil {
		d = 5 * time.Minute
	}
	return max(d, c.Poll())
}

// rejectBareRepeat fails when a view in the file at path sets on_enter_repeat to a bare integer: the TOML decoder
// reads it into a time.Duration as nanoseconds (5 = 5ns), which silently disables the cooldown.
func rejectBareRepeat(path string) error {
	type views []struct {
		Name          string `toml:"name"`
		OnEnterRepeat any    `toml:"on_enter_repeat"`
	}
	var raw struct {
		View    views `toml:"view"`
		Profile map[string]struct {
			View views `toml:"view"`
		} `toml:"profile"`
	}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	check := func(prefix string, vs views) error {
		for _, v := range vs {
			if n, ok := v.OnEnterRepeat.(int64); ok {
				return fmt.Errorf("%s: view %q: on_enter_repeat = %d: must be a duration string such as \"24h\", not a bare number", prefix, v.Name, n)
			}
		}
		return nil
	}
	if err := check(path, raw.View); err != nil {
		return err
	}
	names := make([]string, 0, len(raw.Profile))
	for name := range raw.Profile {
		names = append(names, name)
	}
	sort.Strings(names) // deterministic error
	for _, name := range names {
		if err := check(fmt.Sprintf("%s: profile %q", path, name), raw.Profile[name].View); err != nil {
			return err
		}
	}
	return nil
}

// Load reads the global config (writing a default on first run) and overlays the project config:
// settings and theme merge per field, keymap per key, providers/actions/views per name.
func Load() (*Config, error) {
	p := Path()
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(p), app.DirMode); err != nil {
			return nil, err
		}
		if err := app.WriteFile(p, []byte(Default)); err != nil {
			return nil, err
		}
	}
	var c Config
	md, err := toml.DecodeFile(p, &c)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	foldPreview(&c.Settings, md)
	if err := rejectBareRepeat(p); err != nil {
		return nil, err
	}
	if err := validateMarkers(c.Marker, p); err != nil {
		return nil, err
	}
	if len(c.Profiles) > 0 {
		return nil, fmt.Errorf("%s: profiles: select profiles in a project's %s, not in the global config", p, ProjectFile)
	}
	var from origins
	if pp := ProjectPath(); pp != "" {
		var pc Config
		if _, err := toml.DecodeFile(pp, &pc); err != nil {
			return nil, fmt.Errorf("%s: %w", pp, err)
		}
		if err := rejectBareRepeat(pp); err != nil {
			return nil, err
		}
		if err := validateMarkers(pc.Marker, pp); err != nil {
			return nil, err
		}
		if len(pc.Profile) > 0 {
			return nil, fmt.Errorf("%s: [profile.*]: profiles are defined in the global config only (%s)", pp, p)
		}
		// the global tables must not collide on their own, even when a project key is about to shadow them
		for prefix, labels := range map[string]map[string]string{
			"theme.labels.": c.Theme.Labels, "theme.light.labels.": c.Theme.Light.Labels, "theme.dark.labels.": c.Theme.Dark.Labels,
		} {
			if err := validateLabels(labels, prefix); err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
		}
		var err error
		if from, err = applyProfiles(&c, pc.Profiles, pp); err != nil {
			return nil, err
		}
		// deep copy: decoding below reuses the slices' backing arrays, labels included
		globalMarkers := make([]Marker, len(c.Marker))
		for i, m := range c.Marker {
			globalMarkers[i] = m
			globalMarkers[i].Labels = append([]string(nil), m.Labels...)
		}
		global := append([]View(nil), c.View...) // copy: decoding below reuses the backing array
		// decoding over c only touches the keys the file defines; slices are replaced, so views merge by hand
		md, err := toml.DecodeFile(pp, &c)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pp, err)
		}
		foldPreview(&c.Settings, md)
		c.View = mergeViews(global, pc.View)
		c.Marker = mergeMarkers(globalMarkers, pc.Marker)
		// the project's own items win over the profiles, so their errors name the project file alone
		for _, v := range pc.View {
			delete(from.view, v.Name)
		}
		for name := range pc.Action {
			delete(from.action, name)
		}
		for key := range pc.Keymap {
			delete(from.key, key)
		}
		dropShadowedLabels(&c.Theme.Colors, pc.Theme.Colors)
		dropShadowedLabels(&c.Theme.Light, pc.Theme.Light)
		dropShadowedLabels(&c.Theme.Dark, pc.Theme.Dark)
		p = pp + " (project) over " + p
	}
	if c.Settings.MaxSessions != nil && *c.Settings.MaxSessions < 0 {
		return nil, fmt.Errorf("%s: settings.max_claude_sessions = %d: must be 0 (no limit) or more", p, *c.Settings.MaxSessions)
	}
	if err := validateStuckAfter(c.Settings.StuckAfter); err != nil {
		return nil, fmt.Errorf("%s: settings.stuck_after = %w", p, err)
	}
	if len(c.View) == 0 {
		return nil, fmt.Errorf("%s: no [[view]] defined: uncomment the example provider and views in %s or add them to the project's %s", p, Path(), ProjectFile)
	}
	for _, v := range c.View {
		p := label(p, from.view, v.Name)
		if v.Name == QueueView {
			return nil, fmt.Errorf("%s: view %q: the name is reserved for the built-in queue view (Q); rename the view", p, v.Name)
		}
		if v.Name == SessionsView {
			return nil, fmt.Errorf("%s: view %q: the name is reserved for the built-in sessions view (S); rename the view", p, v.Name)
		}
		if _, ok := c.Provider[v.Provider]; !ok {
			return nil, fmt.Errorf("%s: view %q uses unknown provider %q", p, v.Name, v.Provider)
		}
		if _, err := item.ParseSort(v.Sort); err != nil {
			return nil, fmt.Errorf("%s: view %q: %w", p, v.Name, err)
		}
		for i, g := range v.Groups {
			if g.Name == "" {
				return nil, fmt.Errorf("%s: view %q: group %d needs a name", p, v.Name, i+1)
			}
			if _, err := filter.Compile(g.Filter); err != nil {
				return nil, fmt.Errorf("%s: view %q: group %q: %w", p, v.Name, g.Name, err)
			}
		}
		if _, ok := c.Action[v.OnEnter]; v.OnEnter != "" && !ok {
			return nil, fmt.Errorf("%s: view %q: on_enter: unknown action %q", p, v.Name, v.OnEnter)
		}
		if v.OnEnterRepeat != nil {
			if v.OnEnter == "" {
				return nil, fmt.Errorf("%s: view %q: on_enter_repeat needs on_enter", p, v.Name)
			}
			if *v.OnEnterRepeat <= 0 {
				return nil, fmt.Errorf("%s: view %q: on_enter_repeat = %s: must be a positive duration such as \"24h\"", p, v.Name, *v.OnEnterRepeat)
			}
		}
	}
	for name, a := range c.Action {
		p := label(p, from.action, name)
		if strings.Contains(name, "~") || a.Run == "" || (a.Type != "" && a.Type != "session" && a.Type != "run") {
			return nil, fmt.Errorf("%s: action %q needs a run command, type session|run, and no ~ in its name", p, name)
		}
		if keys.IsBuiltin(name) {
			return nil, fmt.Errorf("%s: action %q: the name is a built-in command [keymap] binds; rename the action", p, name)
		}
		if name == ShellAction {
			return nil, fmt.Errorf("%s: action %q: the name is reserved for the built-in shell (t); rename the action", p, name)
		}
		if err := validateStuckAfter(a.StuckAfter); err != nil {
			return nil, fmt.Errorf("%s: action %q: stuck_after = %w", p, name, err)
		}
		if a.Jump && a.Type == "run" {
			return nil, fmt.Errorf("%s: action %q: jump needs type session", p, name)
		}
		if a.Resume != "" && a.Type == "run" {
			return nil, fmt.Errorf("%s: action %q: resume needs type session", p, name)
		}
		for _, o := range []struct{ field, text string }{{"run", a.Run}, {"cwd", a.Cwd}} {
			if usesField(o.text, ClaudeSessionField) {
				return nil, fmt.Errorf("%s: action %q: {{.%s}} is only defined in resume, not in %s", p, name, ClaudeSessionField, o.field)
			}
		}
		if err := a.CompileWhen(); err != nil {
			return nil, fmt.Errorf("%s: action %q: when: %w", p, name, err)
		}
		c.Action[name] = a // a is a copy: store the compiled filter
	}
	if name, err := validateChains(c.Action); err != nil {
		return nil, fmt.Errorf("%s: %w", label(p, from.action, name), err)
	}
	if err := c.Theme.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if _, err := c.Keys(); err != nil {
		var ke *keys.KeyError
		if errors.As(err, &ke) {
			if ke.Unknown != "" {
				return nil, fmt.Errorf("%s: keymap %q -> unknown action or built-in %q%s", label(p, from.key, ke.Key), ke.Key, ke.Unknown, misplacedKeyHint(ke.Key))
			}
			return nil, fmt.Errorf("%s: %w", label(p, from.key, ke.Key), err)
		}
		return nil, fmt.Errorf("%s: settings.%w", p, err)
	}
	return &c, nil
}

// Keys resolves the key bindings: the built-in defaults overlaid by [keymap] with [settings] leader.
func (c *Config) Keys() (*keys.Map, error) {
	leader, err := keys.ParseLeader(c.Settings.Leader)
	if err != nil {
		return nil, err
	}
	return keys.Build(c.Keymap, leader, func(name string) bool { _, ok := c.Action[name]; return ok })
}

// validateChains checks on_success / on_failure: each names an existing action that does not ask for confirmation
// (a follow-up starts unattended), and following them never leads back to an action already on the path. On failure
// it also returns the name of the action the error starts at.
func validateChains(actions map[string]Action) (string, error) {
	names := make([]string, 0, len(actions))
	for name := range actions {
		names = append(names, name)
	}
	sort.Strings(names) // deterministic error for configs with several problems
	for _, name := range names {
		a := actions[name]
		for _, o := range []struct{ field, target string }{{"on_success", a.OnSuccess}, {"on_failure", a.OnFailure}} {
			if o.target == "" {
				continue
			}
			t, ok := actions[o.target]
			if !ok {
				return name, fmt.Errorf("action %q: %s: unknown action %q", name, o.field, o.target)
			}
			if t.Confirm == "single" {
				return name, fmt.Errorf("action %q: %s: %q has confirm = \"single\", but a follow-up starts without asking", name, o.field, o.target)
			}
		}
	}
	done := map[string]bool{} // fully explored, no cycle through it
	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		if slices.Contains(path, name) {
			return fmt.Errorf("action %q: on_success/on_failure cycle: %s", path[0], strings.Join(append(path, name), " → "))
		}
		if name == "" || done[name] {
			return nil
		}
		path = append(path, name)
		a := actions[name]
		for _, next := range []string{a.OnSuccess, a.OnFailure} {
			if err := visit(next, path); err != nil {
				return err
			}
		}
		done[name] = true
		return nil
	}
	for _, name := range names {
		if err := visit(name, nil); err != nil {
			return name, err
		}
	}
	return "", nil
}

// misplacedKeyHint names the likely cause when a [keymap] key is a [theme] or [settings] key, which happens when
// that table's header is commented out and its keys fall under the table above. "" for any other key.
func misplacedKeyHint(key string) string {
	for _, t := range []struct {
		table string
		v     any
	}{{"theme", Theme{}}, {"settings", Settings{}}} {
		if hasTomlKey(reflect.TypeOf(t.v), key) {
			return fmt.Sprintf("; %q looks like a [%s] key, is its table header commented out?", key, t.table)
		}
	}
	return ""
}

// hasTomlKey reports whether the struct has a scalar field with that toml name, looking into embedded structs.
func hasTomlKey(rt reflect.Type, key string) bool {
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		switch {
		case f.Anonymous && f.Type.Kind() == reflect.Struct:
			if hasTomlKey(f.Type, key) {
				return true
			}
		case f.Type.Kind() == reflect.Struct || f.Type.Kind() == reflect.Map:
			// a sub-table such as [theme.light] or labels, not a key
		case f.Tag.Get("toml") == key:
			return true
		}
	}
	return false
}

const Default = `# lanes — global config. A ".lanes.toml" in a project overlays this file (see docs/configuration.md).

[settings]
poll_interval = "30s"
# poll_interval_blurred = "5m"  # how often lists refresh while the terminal is unfocused (never below poll_interval)
# details = true      # show the details pane at startup (toggle with P)
# no_notify = true    # disable desktop notifications
# no_update_check = true  # never check GitHub (once a day) for a newer lanes release
# claude_dir = "~/.claude"  # show this Claude profile's usage in the footer (written by a Claude Code mod)
# max_claude_sessions = 3  # live action sessions (waiting Claude sessions excluded) before starting more asks to confirm (0 = no limit)
# stuck_after = "10m"      # flag a working Claude session as stuck after this long without a hook event ("0" = off)
# leader = "space"         # the key <leader> stands for in [keymap]: "space" or one key such as ","

# No provider or view is active: uncomment the block below (or define providers and views in a project's
# .lanes.toml, see "lanes init") — lanes needs at least one [[view]] to start.
#
# type "auto" picks github for a github.com origin and gitlab otherwise, per project
# (GitHub Enterprise: set type = "github"). project is detected from the git remote of the
# current directory when empty.
# [provider.forge]
# type = "auto"
# # project = "group/project"

# Filter fields (gitlab, github): author, draft, approved, approved_by_me, open_threads,
# open_thread_by_me, ci, conflicts, diverged, labels, reviewers, assignees, branch, target, ticket, me
# [[view]]
# name = "review"
# provider = "forge"
# filter = '!draft && !approved_by_me && !open_thread_by_me && author != me'

# [[view]]
# name = "mine"
# provider = "forge"
# filter = 'author == me && !draft'

# [[view]]
# name = "drafts"
# provider = "forge"
# filter = 'author == me && draft'

# Keys run an action on the marked items (or the item under the cursor), or a built-in command by name.
# Vim notation: "<leader>r", "gx", "<c-o>"; your binding replaces a built-in one on the same keys, "" unbinds.
# ? lists every binding. The leader is [settings] leader (default space).
# Template fields: id, title, url, author, plus provider fields (gitlab: iid, github: number,
# branch, ticket, ...).
# Values are shell-quoted for you; {{.settings}} lets claude report its status to lanes.
[keymap]
m = "ready"

# type = "run" executes headless (no tmux session) and reports the result in the footer.
# GitLab only; on GitHub use run = 'gh pr ready {{.number}}'.
[action.ready]
type = "run"
refresh = true
run = 'glab mr update {{.iid}} --ready'

# A Claude Code session you can jump into (enter) and that reports working / asking / waiting:
# [keymap]
# r = "review"
# [action.review]
# run = 'claude --settings {{.settings}} "/review {{.url}}"'

# [theme]
# mode = "system"      # system (default): follow the terminal background | light | dark
# accent = "#A78BFA"   # both modes; also: ok, warn, bad, info, text, dim, selection
# [theme.light]        # same color keys, light mode only; they win over the flat [theme] keys
# accent = "#6C3FD1"
# [theme.dark]         # same color keys, dark mode only
# accent = "#A78BFA"
# [theme.labels]       # details pane label colors by name, case-insensitive; also [theme.light.labels] / [theme.dark.labels]
# bug = "#F87171"
# needs-info = "#FBBF24"
# [theme.agent_view]   # the agent view's neon colors; also [theme.light.agent_view] / [theme.dark.agent_view]
# opus = "#FF4FE3"     # also: sonnet, haiku, text, dim, accent, track, ok, bad, selection
`
