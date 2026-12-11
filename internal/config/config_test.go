package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// preview is the former name of details: still read, and a file setting both means details.
func TestDetailsSetting(t *testing.T) {
	tests := []struct {
		name, global, project string // [settings] lines; project "" = no project file
		want                  bool
	}{
		{"details", "details = true", "", true},
		{"former preview", "preview = true", "", true},
		{"details wins in one file", "preview = true\ndetails = false", "", false},
		{"project details over global preview", "preview = true", "details = false", false},
		{"project preview over global details", "details = true", "preview = false", false},
		{"project without it keeps global", "preview = true", "claude_dir = \"x\"", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			proj := filepath.Join(tmp, "proj")
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), "[settings]\n"+tt.global+"\n"+
				"[provider.gl]\ntype = \"gitlab\"\n[[view]]\nname = \"a\"\nprovider = \"gl\"\n")
			if tt.project != "" {
				write(t, filepath.Join(proj, ProjectFile), "[settings]\n"+tt.project+"\n")
			}
			if err := os.MkdirAll(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(proj); err != nil {
				t.Fatal(err)
			}
			c, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if c.Settings.Details != tt.want || c.Settings.Preview != nil {
				t.Errorf("details = %v, preview = %v; want %v, nil", c.Settings.Details, c.Settings.Preview, tt.want)
			}
		})
	}
}

func TestProjectOverlay(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	proj := filepath.Join(tmp, "proj", "sub")
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[settings]
poll_interval = "45s"
preview = true
claude_dir = "~/.claude"
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
filter = "true"
[[view]]
name = "b"
provider = "gl"
filter = "false"
[keymap]
r = "x"
s = "x"
[action.x]
run = "echo x"
[theme]
mode = "dark"
accent = "#111111"
ok = "#222222"
text = "#444444"
dim = "#555555"
[theme.light]
accent = "#aaaaaa"
ok = "#bbbbbb"
[theme.dark]
info = "#cccccc"
`)
	write(t, filepath.Join(tmp, "proj", ProjectFile), `
[settings]
preview = false
claude_dir = "~/.claude-personal"
no_update_check = true
[[view]]
name = "b"
provider = "gl"
filter = "draft"
[[view]]
name = "c"
provider = "gl"
[keymap]
s = "y"
[action.y]
run = "echo y"
[theme]
mode = "light"
ok = "#333333"
dim = "#666666"
selection = "#777777"
[theme.light]
ok = "#dddddd"
[theme.dark]
warn = "#eeeeee"
`)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Settings.PollInterval != "45s" || c.Settings.Details || c.Settings.ClaudeDir != "~/.claude-personal" || !c.Settings.NoUpdateCheck {
		t.Errorf("settings should merge per field: %+v", c.Settings)
	}
	if got := len(c.View); got != 3 || c.View[1].Filter != "draft" || c.View[2].Name != "c" {
		t.Errorf("views should merge by name: %+v", c.View)
	}
	if c.Keymap["r"] != "x" || c.Keymap["s"] != "y" {
		t.Errorf("keymap should merge per key: %+v", c.Keymap)
	}
	if len(c.Action) != 2 {
		t.Errorf("actions should merge by name: %+v", c.Action)
	}
	if c.Theme.Accent != "#111111" || c.Theme.OK != "#333333" ||
		c.Theme.Text != "#444444" || c.Theme.Dim != "#666666" || c.Theme.Selection != "#777777" {
		t.Errorf("theme should merge per field: %+v", c.Theme)
	}
	if c.Theme.Mode != "light" {
		t.Errorf("theme mode = %q, want the project's %q", c.Theme.Mode, "light")
	}
	if want := (Colors{Accent: "#aaaaaa", OK: "#dddddd"}); !reflect.DeepEqual(c.Theme.Light, want) {
		t.Errorf("[theme.light] should merge per field: %+v, want %+v", c.Theme.Light, want)
	}
	if want := (Colors{Info: "#cccccc", Warn: "#eeeeee"}); !reflect.DeepEqual(c.Theme.Dark, want) {
		t.Errorf("[theme.dark] should merge per field: %+v, want %+v", c.Theme.Dark, want)
	}
}

func TestSortValidation(t *testing.T) {
	tests := []struct {
		sort    string
		wantErr bool
	}{
		{"", false},
		{"-updated_at,title", false},
		{"unknown_field", false},
		{"a,,b", true},
		{"-", true},
	}
	for _, tt := range tests {
		t.Run(tt.sort, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
sort = "`+tt.sort+`"
`)
			c, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && c.View[0].Sort != tt.sort {
				t.Errorf("sort = %q, want %q", c.View[0].Sort, tt.sort)
			}
		})
	}
}

func TestFirstRunDefaultHasNoViews(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "no [[view]] defined") || !strings.Contains(err.Error(), ProjectFile) {
		t.Fatalf("err = %v, want no [[view]] defined with a hint", err)
	}
}

// uncommentedDefault is the default config with its example provider and views uncommented (one "# " stripped).
func uncommentedDefault(t *testing.T) string {
	t.Helper()
	start := strings.Index(Default, "# [provider.forge]")
	end := strings.Index(Default, "# Keys run an action")
	if start < 0 || end < start {
		t.Fatal("default config lost its commented provider block")
	}
	var b strings.Builder
	for _, l := range strings.Split(Default[start:end], "\n") {
		if strings.HasPrefix(l, "# [") || strings.HasPrefix(l, "# name") || strings.HasPrefix(l, "# provider") ||
			strings.HasPrefix(l, "# filter") || strings.HasPrefix(l, "# type") || strings.HasPrefix(l, "# # ") {
			l = strings.TrimPrefix(l, "# ")
		}
		b.WriteString(l + "\n")
	}
	return Default[:start] + b.String() + Default[end:]
}

// writeGlobal writes text as the global config (Path() under the test's XDG_CONFIG_HOME).
func writeGlobal(t *testing.T, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Uncommenting the default's provider and views gives the auto forge and its three views.
func TestDefaultUncommentedUsesAutoForge(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	writeGlobal(t, uncommentedDefault(t))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Provider["forge"].Type; got != "auto" {
		t.Errorf("provider forge type = %q, want auto (providers: %v)", got, c.Provider)
	}
	if len(c.View) != 3 {
		t.Errorf("%d views, want 3", len(c.View))
	}
	for _, v := range c.View {
		if v.Provider != "forge" {
			t.Errorf("view %q uses provider %q, want forge", v.Name, v.Provider)
		}
	}
}

func TestActionWhenValidation(t *testing.T) {
	tests := []struct {
		name    string
		when    string // TOML line for the action, empty = no when key
		wantErr bool
	}{
		{"absent", "", false},
		{"valid", `when = 'kind == "ticket" && !blocked'`, false},
		{"invalid", `when = 'kind ==='`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.work]
run = "echo work"
`+tt.when+`
`)
			c, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if !strings.Contains(err.Error(), `action "work"`) {
					t.Errorf("error %q does not name the action", err)
				}
				return
			}
			want := strings.TrimSuffix(strings.TrimPrefix(tt.when, "when = '"), "'")
			if got := c.Action["work"].When; got != want {
				t.Errorf("when = %q, want %q", got, want)
			}
			if c.Action["work"].WhenFilter == nil {
				t.Error("WhenFilter is nil after load, want the compiled when")
			}
		})
	}
}

func TestActionJumpValidation(t *testing.T) {
	tests := []struct {
		name    string
		action  string // TOML lines for the action
		wantErr bool
	}{
		{"session", "jump = true", false},
		{"explicit session", "type = \"session\"\njump = true", false},
		{"run", "type = \"run\"\njump = true", true},
		{"run without jump", "type = \"run\"", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.work]
run = "echo work"
`+tt.action+`
`)
			_, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && (!strings.Contains(err.Error(), `action "work"`) || !strings.Contains(err.Error(), "jump")) {
				t.Errorf("error %q does not name the action and jump", err)
			}
		})
	}
}

func TestActionResumeValidation(t *testing.T) {
	tests := []struct {
		name       string
		action     string // TOML lines for the action, after its run line
		run        string
		wantErr    string // substring of the error naming the offending option; "" = loads
		wantResume string
	}{
		{"resume uses claude_session", `resume = 'claude --resume {{.claude_session}}'`, "echo work", "", "claude --resume {{.claude_session}}"},
		{"resume without claude_session", `resume = 'claude --continue'`, "echo work", "", "claude --continue"},
		{"no resume", "", "echo work", "", ""},
		{"resume on a run action", "type = 'run'\nresume = 'claude --continue'", "echo work", "resume needs type session", ""},
		{"resume on a session action", "type = 'session'\nresume = 'claude --continue'", "echo work", "", "claude --continue"},
		{"run uses claude_session", "", "claude --resume {{.claude_session}}", "not in run", ""},
		{"run uses it through $", "", "claude --resume {{$.claude_session}}", "not in run", ""},
		{"run pipes it", "", "claude --resume {{.claude_session | raw}}", "not in run", ""},
		{"run uses it inside if", "", "claude {{if .claude_session}}--resume {{.claude_session}}{{end}}", "not in run", ""},
		{"cwd uses claude_session", "cwd = '/tmp/{{.claude_session}}'", "echo work", "not in cwd", ""},
		{"run uses a var of that name", "", "echo {{.vars.claude_session}}", "", ""},
		{"run mentions it as text", "", "echo claude_session", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.work]
run = '`+tt.run+`'
`+tt.action+`
`)
			c, err := Load()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), `action "work"`) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want one naming action \"work\" and %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if got := c.Action["work"].Resume; got != tt.wantResume {
				t.Errorf("Resume = %q, want %q", got, tt.wantResume)
			}
		})
	}
}

func TestActionChainValidation(t *testing.T) {
	tests := []struct {
		name    string
		actions string // TOML for the actions besides [action.work]'s run line, which comes first
		wantErr string // substring of the error; "" = loads
	}{
		{"none", "", ""},
		{"valid chain", "on_success = 'review'\non_failure = 'fix'\n[action.review]\nrun = 'echo r'\n[action.fix]\nrun = 'echo f'\ntype = 'run'", ""},
		{"diamond is no cycle", "on_success = 'a'\non_failure = 'b'\n[action.a]\nrun = 'echo a'\non_success = 'c'\n[action.b]\nrun = 'echo b'\non_success = 'c'\n[action.c]\nrun = 'echo c'", ""},
		{"unknown on_success", "on_success = 'nope'", `on_success: unknown action "nope"`},
		{"unknown on_failure", "on_failure = 'nope'", `on_failure: unknown action "nope"`},
		{"self cycle", "on_failure = 'work'", "cycle"},
		{"two-step cycle", "on_success = 'review'\n[action.review]\nrun = 'echo r'\non_failure = 'work'", "cycle"},
		{"target confirms single", "on_success = 'review'\n[action.review]\nrun = 'echo r'\nconfirm = 'single'", `"review" has confirm = "single"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.work]
run = "echo work"
`+tt.actions+`
`)
			c, err := Load()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if tt.name == "valid chain" && (c.Action["work"].OnSuccess != "review" || c.Action["work"].OnFailure != "fix") {
				t.Errorf("work = %+v, want on_success review, on_failure fix", c.Action["work"])
			}
		})
	}
}

func TestReservedShellAction(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.shell]
run = "echo shell"
`)
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), `action "shell"`) || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v, want it to say action \"shell\" is reserved", err)
	}
}

func TestReservedViewNames(t *testing.T) {
	tests := []struct {
		name    string
		global  string // extra TOML appended to the global config
		project string // project .lanes.toml, empty = none
		wantErr string // the reserved view name the error must name, empty = no error
	}{
		{"global queue view", "[[view]]\nname = \"queue\"\nprovider = \"gl\"\n", "", "queue"},
		{"project queue view", "", "[[view]]\nname = \"queue\"\nprovider = \"gl\"\n", "queue"},
		{"similar name queue2", "[[view]]\nname = \"queue2\"\nprovider = \"gl\"\n", "", ""},
		{"names are case-sensitive", "[[view]]\nname = \"Queue\"\nprovider = \"gl\"\n", "", ""},
		{"project queue2", "", "[[view]]\nname = \"queue2\"\nprovider = \"gl\"\n", ""},
		{"global sessions view", "[[view]]\nname = \"sessions\"\nprovider = \"gl\"\n", "", "sessions"},
		{"project sessions view", "", "[[view]]\nname = \"sessions\"\nprovider = \"gl\"\n", "sessions"},
		{"similar name session", "[[view]]\nname = \"session\"\nprovider = \"gl\"\n", "", ""},
		{"sessions is case-sensitive", "[[view]]\nname = \"Sessions\"\nprovider = \"gl\"\n", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			proj := filepath.Join(tmp, "proj")
			if err := os.MkdirAll(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(proj); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`+tt.global)
			if tt.project != "" {
				write(t, filepath.Join(proj, ProjectFile), tt.project)
			}
			_, err := Load()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if want := `view "` + tt.wantErr + `"`; err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "reserved") {
				t.Fatalf("err = %v, want it to say %s is reserved", err, want)
			}
		})
	}
}

func TestViewGroupsValidation(t *testing.T) {
	tests := []struct {
		name    string
		global  string // TOML lines appended to view "a" of the global config
		project string // project .lanes.toml, empty = none
		want    []Group
		wantErr string // substring of the error, empty = no error
	}{
		{"absent", "", "", nil, ""},
		{
			"inline array",
			`groups = [{ name = "mine", filter = 'author == me' }, { name = "urgent", filter = '"urgent" in labels' }]`, "",
			[]Group{{"mine", "author == me"}, {"urgent", `"urgent" in labels`}}, "",
		},
		{
			"array of tables",
			"[[view.groups]]\nname = \"mine\"\nfilter = 'author == me'", "",
			[]Group{{"mine", "author == me"}}, "",
		},
		{"empty filter matches everything", `groups = [{ name = "all" }]`, "", []Group{{"all", ""}}, ""},
		{"missing name", `groups = [{ filter = 'draft' }]`, "", nil, `view "a": group 1 needs a name`},
		{"bad filter", `groups = [{ name = "ok" }, { name = "broken", filter = 'kind ===' }]`, "", nil, `view "a": group "broken"`},
		{
			"project view",
			"",
			"[[view]]\nname = \"a\"\nprovider = \"gl\"\ngroups = [{ name = \"mine\", filter = 'author == me' }]",
			[]Group{{"mine", "author == me"}}, "",
		},
		{
			"project bad filter",
			"",
			"[[view]]\nname = \"p\"\nprovider = \"gl\"\ngroups = [{ name = \"x\", filter = '(' }]",
			nil, `view "p": group "x"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			proj := filepath.Join(tmp, "proj")
			if err := os.MkdirAll(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(proj); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`+tt.global+"\n")
			if tt.project != "" {
				write(t, filepath.Join(proj, ProjectFile), tt.project+"\n")
			}
			c, err := Load()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.View[0].Groups; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("groups = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestThemeValidation(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{"short hex", "#abc", false},
		{"long hex", "#A78BFA", false},
		{"empty", "", false},
		{"no hash", "A78BFA", true},
		{"not hex digits", "#ZZZ", true},
		{"wrong length", "#12345", true},
		{"color name", "red", true},
		{"ansi number", "212", true},
	}
	fields := reflect.TypeOf(Colors{})
	for _, scope := range []string{"global", "project"} {
		for _, table := range []string{"theme", "theme.light", "theme.dark"} {
			for i := 0; i < fields.NumField(); i++ {
				if fields.Field(i).Type.Kind() != reflect.String {
					continue // the labels table has its own test
				}
				key := table + "." + fields.Field(i).Tag.Get("toml")
				for _, tt := range tests {
					t.Run(scope+"/"+key+"/"+tt.name, func(t *testing.T) {
						tmp := t.TempDir()
						t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
						t.Setenv("HOME", tmp)
						old, _ := os.Getwd()
						defer os.Chdir(old)
						if err := os.Chdir(tmp); err != nil {
							t.Fatal(err)
						}
						theme := "\n[" + table + "]\n" + fields.Field(i).Tag.Get("toml") + " = " + strconv.Quote(tt.value) + "\n"
						if scope == "global" {
							write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+theme)
						} else {
							write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base)
							write(t, filepath.Join(tmp, ".lanes.toml"), theme)
						}
						_, err := Load()
						if (err != nil) != tt.wantErr {
							t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
						}
						if err != nil && !strings.Contains(err.Error(), key+" "+strconv.Quote(tt.value)) {
							t.Errorf("error %q does not name the key and value", err)
						}
					})
				}
			}
		}
	}
}

func TestThemeModeValidation(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		mode    string
		wantErr bool
	}{
		{"", false},
		{"system", false},
		{"light", false},
		{"dark", false},
		{"Dark", true},
		{"auto", true},
		{"#000000", true},
	}
	for _, scope := range []string{"global", "project"} {
		for _, tt := range tests {
			t.Run(scope+"/"+tt.mode, func(t *testing.T) {
				tmp := t.TempDir()
				t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
				t.Setenv("HOME", tmp)
				old, _ := os.Getwd()
				defer os.Chdir(old)
				if err := os.Chdir(tmp); err != nil {
					t.Fatal(err)
				}
				theme := "\n[theme]\nmode = " + strconv.Quote(tt.mode) + "\n"
				if scope == "global" {
					write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+theme)
				} else {
					write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base)
					write(t, filepath.Join(tmp, ".lanes.toml"), theme)
				}
				c, err := Load()
				if (err != nil) != tt.wantErr {
					t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
				}
				if err != nil {
					if !strings.Contains(err.Error(), "theme.mode "+strconv.Quote(tt.mode)) {
						t.Errorf("error %q does not name the key and value", err)
					}
					return
				}
				if c.Theme.Mode != tt.mode {
					t.Errorf("mode = %q, want %q", c.Theme.Mode, tt.mode)
				}
			})
		}
	}
}

func TestPollBlurred(t *testing.T) {
	tests := []struct {
		name          string
		poll, blurred string
		want          time.Duration
	}{
		{"unset defaults to 5m", "", "", 5 * time.Minute},
		{"valid value is kept", "30s", "2m", 2 * time.Minute},
		{"unparseable falls back to 5m", "30s", "soon", 5 * time.Minute},
		{"below poll_interval is raised to it", "1m", "45s", time.Minute},
		{"zero is raised to poll_interval", "1m", "0s", time.Minute},
		{"equal to poll_interval is kept", "1m", "1m", time.Minute},
		{"default below a long poll_interval is raised to it", "10m", "", 10 * time.Minute},
		{"below the invalid-poll fallback is raised to 30s", "1s", "10s", 30 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Config{Settings: Settings{PollInterval: tt.poll, PollBlurred: tt.blurred}}
			if got := c.PollBlurred(); got != tt.want {
				t.Errorf("PollBlurred() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPollBlurredProjectOverlay(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[settings]
poll_interval = "45s"
poll_interval_blurred = "10m"
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`)
	write(t, filepath.Join(tmp, ".lanes.toml"), `
[settings]
poll_interval_blurred = "3m"
`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Poll(); got != 45*time.Second {
		t.Errorf("Poll() = %v, want 45s kept from the global config", got)
	}
	if got := c.PollBlurred(); got != 3*time.Minute {
		t.Errorf("PollBlurred() = %v, want 3m from the project config", got)
	}
}

func TestThemeLabelsValidation(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name    string
		labels  string // body of the labels table
		wantErr string // substring naming the key; empty = valid
	}{
		{"valid short and long hex", "bug = \"#F87171\"\nneeds-info = \"#abc\"\n", ""},
		{"quoted key with a space", "\"to be deployed\" = \"#4ADE80\"\n", ""},
		{"color name", "bug = \"red\"\n", `labels.bug "red": want #RGB or #RRGGBB`},
		{"no hash", "bug = \"F87171\"\n", `labels.bug "F87171": want #RGB or #RRGGBB`},
		{"empty value", "bug = \"\"\n", `labels.bug "": want #RGB or #RRGGBB`},
		{"keys differing only in case", "bug = \"#F87171\"\nBug = \"#4ADE80\"\n", "labels.bug: same label as"},
	}
	for _, scope := range []string{"global", "project"} {
		for _, table := range []string{"theme", "theme.light", "theme.dark"} {
			for _, tt := range tests {
				t.Run(scope+"/"+table+"/"+tt.name, func(t *testing.T) {
					tmp := t.TempDir()
					t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
					t.Setenv("HOME", tmp)
					old, _ := os.Getwd()
					defer os.Chdir(old)
					if err := os.Chdir(tmp); err != nil {
						t.Fatal(err)
					}
					theme := "\n[" + table + ".labels]\n" + tt.labels
					if scope == "global" {
						write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+theme)
					} else {
						write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base)
						write(t, filepath.Join(tmp, ".lanes.toml"), theme)
					}
					_, err := Load()
					if tt.wantErr == "" {
						if err != nil {
							t.Fatalf("err = %v, want none", err)
						}
						return
					}
					if err == nil {
						t.Fatal("err = nil, want a config error")
					}
					if want := table + "." + tt.wantErr; !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %q", err, want)
					}
				})
			}
		}
	}
}

func TestThemeLabelsProjectMerge(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[theme.labels]
bug = "#111111"
docs = "#222222"
[theme.dark.labels]
bug = "#333333"
`)
	write(t, filepath.Join(tmp, ".lanes.toml"), `
[theme.labels]
bug = "#aaaaaa"
needs-info = "#bbbbbb"
[theme.light.labels]
docs = "#cccccc"
`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		table     string
		got, want map[string]string
	}{
		{"theme.labels", c.Theme.Labels, map[string]string{"bug": "#aaaaaa", "docs": "#222222", "needs-info": "#bbbbbb"}},
		{"theme.light.labels", c.Theme.Light.Labels, map[string]string{"docs": "#cccccc"}},
		{"theme.dark.labels", c.Theme.Dark.Labels, map[string]string{"bug": "#333333"}},
	}
	for _, tt := range tests {
		if !reflect.DeepEqual(tt.got, tt.want) {
			t.Errorf("[%s] = %v, want %v (merged per key)", tt.table, tt.got, tt.want)
		}
	}
}

func TestThemeLabelsProjectOverridesCaseVariant(t *testing.T) {
	const global = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[theme.labels]
bug = "#111111"
docs = "#222222"
[theme.dark.labels]
bug = "#333333"
[theme.light.labels]
bug = "#444444"
`
	tests := []struct {
		name    string
		project string
		want    map[string]string // theme.labels after loading
		wantDk  map[string]string // theme.dark.labels after loading
		wantErr string
	}{
		{"project key replaces global key differing in case", "[theme.labels]\nBug = \"#aaaaaa\"\n",
			map[string]string{"Bug": "#aaaaaa", "docs": "#222222"}, map[string]string{"bug": "#333333"}, ""},
		{"same for a mode table", "[theme.dark.labels]\nBUG = \"#aaaaaa\"\n",
			map[string]string{"bug": "#111111", "docs": "#222222"}, map[string]string{"BUG": "#aaaaaa"}, ""},
		{"light table", "[theme.light.labels]\nBug = \"#aaaaaa\"\n",
			map[string]string{"bug": "#111111", "docs": "#222222"}, map[string]string{"bug": "#333333"}, ""},
		{"exact match still overrides", "[theme.labels]\nbug = \"#aaaaaa\"\n",
			map[string]string{"bug": "#aaaaaa", "docs": "#222222"}, map[string]string{"bug": "#333333"}, ""},
		{"two keys in the project table still conflict", "[theme.labels]\nBug = \"#aaaaaa\"\nBUG = \"#bbbbbb\"\n",
			nil, nil, "labels.Bug: same label as theme.labels.BUG"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chdir(old) })
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), global)
			write(t, filepath.Join(tmp, ".lanes.toml"), tt.project)
			c, err := Load()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.Theme.Labels, tt.want) {
				t.Errorf("theme.labels = %v, want %v", c.Theme.Labels, tt.want)
			}
			if !reflect.DeepEqual(c.Theme.Dark.Labels, tt.wantDk) {
				t.Errorf("theme.dark.labels = %v, want %v", c.Theme.Dark.Labels, tt.wantDk)
			}
		})
	}
}

func TestActionWhenFilterSurvivesProjectOverlay(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[action.shared]
run = "echo shared"
when = 'kind == "ticket"'
[action.over]
run = "echo global"
when = 'kind == "ticket"'
`)
	write(t, filepath.Join(proj, ProjectFile), `
[action.over]
run = "echo project"
when = 'kind == "pr"'
`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		action string
		kind   string
		want   bool
	}{
		{"shared", "ticket", true},
		{"shared", "pr", false},
		{"over", "pr", true},
		{"over", "ticket", false},
	}
	for _, tt := range tests {
		t.Run(tt.action+"/"+tt.kind, func(t *testing.T) {
			f := c.Action[tt.action].WhenFilter
			if f == nil {
				t.Fatal("WhenFilter is nil")
			}
			got, err := f.Match(map[string]any{"kind": tt.kind})
			if err != nil || got != tt.want {
				t.Errorf("Match(kind=%s) = %v, %v; want %v", tt.kind, got, err, tt.want)
			}
		})
	}
}

func TestThemeAgentViewValidation(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{"short hex", "#abc", false},
		{"long hex", "#FF2BD6", false},
		{"empty", "", false},
		{"no hash", "FF2BD6", true},
		{"color name", "magenta", true},
	}
	fields := reflect.TypeOf(AgentView{})
	for _, scope := range []string{"global", "project"} {
		for _, table := range []string{"theme.agent_view", "theme.light.agent_view", "theme.dark.agent_view"} {
			for i := 0; i < fields.NumField(); i++ {
				field := fields.Field(i).Tag.Get("toml")
				key := table + "." + field
				for _, tt := range tests {
					t.Run(scope+"/"+key+"/"+tt.name, func(t *testing.T) {
						tmp := t.TempDir()
						t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
						t.Setenv("HOME", tmp)
						old, _ := os.Getwd()
						defer os.Chdir(old)
						if err := os.Chdir(tmp); err != nil {
							t.Fatal(err)
						}
						theme := "\n[" + table + "]\n" + field + " = " + strconv.Quote(tt.value) + "\n"
						if scope == "global" {
							write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+theme)
						} else {
							write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base)
							write(t, filepath.Join(tmp, ".lanes.toml"), theme)
						}
						_, err := Load()
						if (err != nil) != tt.wantErr {
							t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
						}
						if err != nil && !strings.Contains(err.Error(), key+" "+strconv.Quote(tt.value)) {
							t.Errorf("error %q does not name the key and value", err)
						}
					})
				}
			}
		}
	}
}

func TestThemeAgentViewProjectMerge(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[theme.agent_view]
opus = "#111111"
sonnet = "#222222"
[theme.dark.agent_view]
track = "#333333"
`)
	write(t, filepath.Join(tmp, ".lanes.toml"), `
[theme.agent_view]
sonnet = "#aaaaaa"
haiku = "#bbbbbb"
[theme.light.agent_view]
accent = "#cccccc"
`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		table     string
		got, want AgentView
	}{
		{"theme.agent_view", c.Theme.AgentView, AgentView{Opus: "#111111", Sonnet: "#aaaaaa", Haiku: "#bbbbbb"}},
		{"theme.light.agent_view", c.Theme.Light.AgentView, AgentView{Accent: "#cccccc"}},
		{"theme.dark.agent_view", c.Theme.Dark.AgentView, AgentView{Track: "#333333"}},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("[%s] = %+v, want %+v (merged per field)", tt.table, tt.got, tt.want)
		}
	}
}

func TestKeymapUnknownActionHint(t *testing.T) {
	tests := []struct {
		name    string
		keymap  string
		want    []string // substrings of the error
		notWant string
	}{
		{"theme key", `mode = "system"`, []string{`keymap "mode"`, `"mode" looks like a [theme] key`, "commented out"}, ""},
		{"theme color key", `accent = "#ffffff"`, []string{`"accent" looks like a [theme] key`}, ""},
		{"settings key", `poll_interval = "30s"`, []string{`"poll_interval" looks like a [settings] key`}, ""},
		{"other unknown action", `x = "nope"`, []string{`keymap "x" -> unknown action or built-in "nope"`}, "looks like"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[keymap]
`+tt.keymap+"\n")
			_, err := Load()
			if err == nil {
				t.Fatal("want an error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to contain %q", err, w)
				}
			}
			if tt.notWant != "" && strings.Contains(err.Error(), tt.notWant) {
				t.Errorf("err = %q, must not contain %q", err, tt.notWant)
			}
		})
	}
}

func TestThemeLabelsGlobalCaseDuplicateWithProjectOverride(t *testing.T) {
	const global = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[theme.labels]
bug = "#F87171"
BUG = "#F87171"
`
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), global)
	write(t, filepath.Join(tmp, ".lanes.toml"), "[theme.labels]\nBug = \"#4ADE80\"\n")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "theme.labels.bug: same label as theme.labels.BUG") {
		t.Fatalf("err = %v, want a case-duplicate error naming the global key", err)
	}
}

func TestViewDivider(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[[view]]
name = "b"
provider = "gl"
divider = true
[[view]]
name = "c"
provider = "gl"
`)
	write(t, filepath.Join(proj, ProjectFile), `
[[view]]
name = "c"
provider = "gl"
divider = true
[[view]]
name = "b"
provider = "gl"
`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"a": false, "b": false, "c": true} // the project's b replaces the global one, flag included
	for _, v := range c.View {
		if v.Divider != want[v.Name] {
			t.Errorf("view %s: Divider = %v, want %v", v.Name, v.Divider, want[v.Name])
		}
	}
}

// [settings] max_claude_sessions: unset gives 3, 0 turns the limit off, a negative value is an error naming the
// key; the project overlay overrides the global value.
func TestMaxClaudeSessions(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name            string
		global, project string // [settings] lines; project "" = no .lanes.toml
		want            int
		wantErr         bool
	}{
		{name: "unset defaults to 3", want: 3},
		{name: "global value is kept", global: "max_claude_sessions = 5", want: 5},
		{name: "0 means no limit", global: "max_claude_sessions = 0", want: 0},
		{name: "negative global is an error", global: "max_claude_sessions = -1", wantErr: true},
		{name: "project overrides global", global: "max_claude_sessions = 5", project: "max_claude_sessions = 1", want: 1},
		{name: "project 0 turns the global limit off", global: "max_claude_sessions = 5", project: "max_claude_sessions = 0", want: 0},
		{name: "project without the key keeps global", global: "max_claude_sessions = 5", project: `poll_interval = "1m"`, want: 5},
		{name: "negative project is an error", project: "max_claude_sessions = -2", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+"[settings]\n"+tt.global+"\n")
			if tt.project != "" {
				write(t, filepath.Join(tmp, ".lanes.toml"), "[settings]\n"+tt.project+"\n")
			}
			c, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if !strings.Contains(err.Error(), "max_claude_sessions") {
					t.Errorf("error %q does not name the key", err)
				}
				return
			}
			if got := c.Settings.SessionLimit(); got != tt.want {
				t.Errorf("SessionLimit() = %d, want %d", got, tt.want)
			}
		})
	}
}

// [[view]] on_enter names an existing action; on_enter_repeat is a positive Go duration and needs on_enter.
func TestViewOnEnter(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[action.review]
run = "echo {{.iid}}"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name       string
		view       string // extra lines of view "a"
		project    string // .lanes.toml body; "" = none
		wantAction string
		wantRepeat time.Duration
		wantErr    []string // substrings the error must contain; nil = no error
	}{
		{name: "no keys", wantAction: "", wantRepeat: 0},
		{name: "on_enter only", view: `on_enter = "review"`, wantAction: "review"},
		{name: "on_enter with repeat", view: "on_enter = \"review\"\non_enter_repeat = \"24h\"", wantAction: "review", wantRepeat: 24 * time.Hour},
		{name: "unknown action", view: `on_enter = "nope"`, wantErr: []string{`view "a"`, "on_enter", `"nope"`}},
		{name: "built-in shell is not an action", view: `on_enter = "shell"`, wantErr: []string{"on_enter", `"shell"`}},
		{name: "invalid duration", view: "on_enter = \"review\"\non_enter_repeat = \"soon\"", wantErr: []string{"on_enter_repeat"}},
		{name: "zero duration", view: "on_enter = \"review\"\non_enter_repeat = \"0s\"", wantErr: []string{`view "a"`, "on_enter_repeat"}},
		{name: "negative duration", view: "on_enter = \"review\"\non_enter_repeat = \"-1h\"", wantErr: []string{`view "a"`, "on_enter_repeat"}},
		{name: "bare integer duration", view: "on_enter = \"review\"\non_enter_repeat = 5", wantErr: []string{`view "a"`, "on_enter_repeat", `"24h"`}},
		{name: "bare integer duration in a project view", project: "[[view]]\nname = \"b\"\nprovider = \"gl\"\non_enter = \"review\"\non_enter_repeat = 24\n",
			wantErr: []string{`view "b"`, "on_enter_repeat", `"24h"`}},
		{name: "repeat without on_enter", view: `on_enter_repeat = "24h"`, wantErr: []string{`view "a"`, "on_enter_repeat", "on_enter"}},
		{name: "project view naming a global action", project: "[[view]]\nname = \"b\"\nprovider = \"gl\"\non_enter = \"review\"\non_enter_repeat = \"2h\"\n",
			wantAction: "review", wantRepeat: 2 * time.Hour},
		{name: "project view naming an unknown action", project: "[[view]]\nname = \"b\"\nprovider = \"gl\"\non_enter = \"gone\"\n",
			wantErr: []string{`view "b"`, "on_enter", `"gone"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), base+tt.view+"\n")
			if tt.project != "" {
				write(t, filepath.Join(tmp, ProjectFile), tt.project)
			}
			c, err := Load()
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("Load() succeeded, want an error")
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			v := c.View[len(c.View)-1] // the view under test: a, or the project's b appended after it
			if v.OnEnter != tt.wantAction || v.OnEnterCooldown() != tt.wantRepeat {
				t.Errorf("view %s: OnEnter = %q, OnEnterCooldown() = %v; want %q, %v", v.Name, v.OnEnter, v.OnEnterCooldown(), tt.wantAction, tt.wantRepeat)
			}
		})
	}
}

func TestCheckFile(t *testing.T) {
	tests := []struct {
		name, body string
		wantErr    string // substring; "" = no error
	}{
		{"valid", "[[view]]\nname = \"a\"\nprovider = \"p\"\n", ""},
		{"valid without views: only the merged config checks that", "[settings]\npoll_interval = \"45s\"\n", ""},
		{"bad toml", "[[view]\n", "config.toml"},
		{"bare on_enter_repeat", "[[view]]\nname = \"a\"\non_enter_repeat = 5\n", "on_enter_repeat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.toml")
			write(t, p, tt.body)
			err := CheckFile(p)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("CheckFile = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("CheckFile = %v, want an error with %q", err, tt.wantErr)
			}
		})
	}
	if err := CheckFile(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("CheckFile of a missing file = nil, want an error")
	}
}

func TestUsesFieldExported(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"claude --settings {{.settings}}", true},
		{"echo {{.iid | q}}", false},
		{"{{if .x}}{{$.settings}}{{end}}", true},
		{"{{.settings", false},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			if got := UsesField(tt.text, "settings"); got != tt.want {
				t.Errorf("UsesField(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

func TestProfiles(t *testing.T) {
	const global = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
filter = "global"
[[view]]
name = "b"
provider = "gl"
filter = "global"
[action.x]
run = "echo global"
[keymap]
r = "x"
s = "x"
[profile.p1]
[[profile.p1.view]]
name = "b"
provider = "gl"
filter = "p1"
[[profile.p1.view]]
name = "c"
provider = "gl"
filter = "p1"
[profile.p1.action.x]
run = "echo p1"
[profile.p1.action.y]
run = "echo p1"
[profile.p1.keymap]
s = "y"
t = "y"
[profile.p2]
[[profile.p2.view]]
name = "c"
provider = "gl"
filter = "p2"
[profile.p2.action.y]
type = "run"
run = "echo p2"
[profile.p2.keymap]
t = "x"
`
	type view struct{ name, filter string }
	tests := []struct {
		name        string
		global      string // config.toml body; "" = global above
		project     string // .lanes.toml body; "" = none
		wantViews   []view
		wantActions map[string]string // name -> run
		wantKeymap  map[string]string
		wantErr     []string // substrings the error must contain; nil = no error
	}{
		{name: "no project ignores profiles",
			wantViews:   []view{{"a", "global"}, {"b", "global"}},
			wantActions: map[string]string{"x": "echo global"},
			wantKeymap:  map[string]string{"r": "x", "s": "x"}},
		{name: "project without profiles", project: "[[view]]\nname = \"d\"\nprovider = \"gl\"\nfilter = \"project\"\n",
			wantViews:   []view{{"a", "global"}, {"b", "global"}, {"d", "project"}},
			wantActions: map[string]string{"x": "echo global"},
			wantKeymap:  map[string]string{"r": "x", "s": "x"}},
		{name: "one profile over global", project: `profiles = ["p1"]`,
			wantViews:   []view{{"a", "global"}, {"b", "p1"}, {"c", "p1"}},
			wantActions: map[string]string{"x": "echo p1", "y": "echo p1"},
			wantKeymap:  map[string]string{"r": "x", "s": "y", "t": "y"}},
		{name: "later profile wins", project: `profiles = ["p1", "p2"]`,
			wantViews:   []view{{"a", "global"}, {"b", "p1"}, {"c", "p2"}},
			wantActions: map[string]string{"x": "echo p1", "y": "echo p2"},
			wantKeymap:  map[string]string{"r": "x", "s": "y", "t": "x"}},
		{name: "order of profiles matters", project: `profiles = ["p2", "p1"]`,
			wantViews:   []view{{"a", "global"}, {"b", "p1"}, {"c", "p1"}},
			wantActions: map[string]string{"x": "echo p1", "y": "echo p1"},
			wantKeymap:  map[string]string{"r": "x", "s": "y", "t": "y"}},
		{name: "project wins over profiles", project: `profiles = ["p1", "p2"]
[[view]]
name = "c"
provider = "gl"
filter = "project"
[action.y]
run = "echo project"
[keymap]
t = "y"
`,
			wantViews:   []view{{"a", "global"}, {"b", "p1"}, {"c", "project"}},
			wantActions: map[string]string{"x": "echo p1", "y": "echo project"},
			wantKeymap:  map[string]string{"r": "x", "s": "y", "t": "y"}},
		{name: "profile view uses a project provider", project: `profiles = ["p"]
[provider.proj]
type = "gitlab"
`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[[profile.p.view]]
name = "b"
provider = "proj"
filter = "p"
`,
			wantViews:   []view{{"a", ""}, {"b", "p"}},
			wantActions: map[string]string{},
			wantKeymap:  map[string]string{}},
		{name: "profile view with an unknown provider", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[[profile.p.view]]
name = "b"
provider = "nope"
`, wantErr: []string{`profile "p"`, `view "b"`, `unknown provider "nope"`}},
		{name: "unknown profile", project: `profiles = ["p1", "zz"]`,
			wantErr: []string{ProjectFile, `unknown profile "zz"`, "defined: p1, p2"}},
		{name: "unknown profile without any defined", project: `profiles = ["zz"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`, wantErr: []string{ProjectFile, `unknown profile "zz"`, "defined: none"}},
		{name: "profile defined in the project", project: "[profile.mine]\n[[profile.mine.view]]\nname = \"z\"\nprovider = \"gl\"\n",
			wantErr: []string{ProjectFile, "profile", "global config only"}},
		{name: "profiles selected in the global config", global: "profiles = [\"p1\"]\n" + global,
			wantErr: []string{"profiles", ProjectFile}},
		{name: "profile action without run", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.bad]
type = "run"
`, wantErr: []string{`profile "p"`, `action "bad"`, "run command"}},
		{name: "profile action with a bad when", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.bad]
run = "echo"
when = "(("
`, wantErr: []string{`profile "p"`, `action "bad"`, "when"}},
		{name: "profile action with a reserved name", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.shell]
run = "echo"
`, wantErr: []string{`profile "p"`, `action "shell"`, "reserved"}},
		{name: "profile view with a reserved name", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[[profile.p.view]]
name = "queue"
provider = "gl"
`, wantErr: []string{`profile "p"`, `view "queue"`, "reserved"}},
		{name: "profile view with an unknown on_enter", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[[profile.p.view]]
name = "b"
provider = "gl"
on_enter = "nope"
`, wantErr: []string{`profile "p"`, `view "b"`, "on_enter", `"nope"`}},
		{name: "profile view with a bare integer repeat", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.x]
run = "echo"
[[profile.p.view]]
name = "b"
provider = "gl"
on_enter = "x"
on_enter_repeat = 5
`, wantErr: []string{`profile "p"`, `view "b"`, "on_enter_repeat", `"24h"`}},
		{name: "profile action chain to an unknown action", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.x]
run = "echo"
on_success = "nope"
`, wantErr: []string{`profile "p"`, `action "x"`, "on_success", `"nope"`}},
		{name: "profile keymap to an unknown action", project: `profiles = ["p"]`, global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.keymap]
k = "nope"
`, wantErr: []string{`profile "p"`, `keymap "k"`, `"nope"`}},
		{name: "project replaces an invalid profile action", project: "profiles = [\"p\"]\n[action.bad]\nrun = \"echo project\"\n", global: `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
[profile.p.action.bad]
type = "run"
`,
			wantViews:   []view{{"a", ""}},
			wantActions: map[string]string{"bad": "echo project"},
			wantKeymap:  map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			body := tt.global
			if body == "" {
				body = global
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), body)
			if tt.project != "" {
				write(t, filepath.Join(tmp, ProjectFile), tt.project+"\n")
			}
			c, err := Load()
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("Load() succeeded, want an error")
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var views []view
			for _, v := range c.View {
				views = append(views, view{v.Name, v.Filter})
			}
			if !reflect.DeepEqual(views, tt.wantViews) {
				t.Errorf("views = %v, want %v", views, tt.wantViews)
			}
			actions := map[string]string{}
			for name, a := range c.Action {
				actions[name] = a.Run
			}
			if !reflect.DeepEqual(actions, tt.wantActions) {
				t.Errorf("actions = %v, want %v", actions, tt.wantActions)
			}
			keymap := map[string]string{}
			for k, v := range c.Keymap {
				keymap[k] = v
			}
			if !reflect.DeepEqual(keymap, tt.wantKeymap) {
				t.Errorf("keymap = %v, want %v", keymap, tt.wantKeymap)
			}
		})
	}
}

func TestProfilesReload(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(tmp, "cfg", "lanes", "config.toml")
	globalWith := func(run string) string {
		return "[provider.gl]\ntype = \"gitlab\"\n[[view]]\nname = \"a\"\nprovider = \"gl\"\n" +
			"[profile.p.action.x]\nrun = \"" + run + "\"\n[profile.q.action.x]\nrun = \"echo q\"\n"
	}
	steps := []struct {
		name, global, project, wantRun string
	}{
		{name: "initial", global: globalWith("echo 1"), project: `profiles = ["p"]`, wantRun: "echo 1"},
		{name: "global profile edited", global: globalWith("echo 2"), project: `profiles = ["p"]`, wantRun: "echo 2"},
		{name: "project selects another profile", global: globalWith("echo 2"), project: `profiles = ["q"]`, wantRun: "echo q"},
	}
	for _, s := range steps {
		write(t, globalPath, s.global)
		write(t, filepath.Join(tmp, ProjectFile), s.project+"\n")
		c, err := Load()
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := c.Action["x"].Run; got != s.wantRun {
			t.Errorf("%s: action x runs %q, want %q", s.name, got, s.wantRun)
		}
	}
}

func TestMarkers(t *testing.T) {
	const global = `
[provider.gl]
type = "gitlab"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name    string
		global  string // appended to the global config
		project string // body of .lanes.toml; empty = no project file
		want    []Marker
		wantErr []string // substrings the error must contain; nil = valid
	}{
		{name: "none", want: nil},
		{
			name:   "global parses text, labels and color",
			global: "[[marker]]\ntext = \"🤖\"\nlabels = [\"review::ai\", \"bot\"]\ncolor = \"#4ADE80\"\n[[marker]]\ntext = \"AI\"\nlabels = [\"x\"]\n",
			want: []Marker{
				{Text: "🤖", Labels: []string{"review::ai", "bot"}, Color: "#4ADE80"},
				{Text: "AI", Labels: []string{"x"}},
			},
		},
		{
			name:    "project only",
			project: "[[marker]]\ntext = \"🧑\"\nlabels = [\"review::human\"]\n",
			want:    []Marker{{Text: "🧑", Labels: []string{"review::human"}}},
		},
		{
			name:    "project replaces by text in place and appends new ones",
			global:  "[[marker]]\ntext = \"A\"\nlabels = [\"a\"]\n[[marker]]\ntext = \"B\"\nlabels = [\"b\"]\n[[marker]]\ntext = \"C\"\nlabels = [\"c\"]\n",
			project: "[[marker]]\ntext = \"D\"\nlabels = [\"d\"]\n[[marker]]\ntext = \"B\"\nlabels = [\"b2\"]\ncolor = \"#fff\"\n",
			want: []Marker{
				{Text: "A", Labels: []string{"a"}},
				{Text: "B", Labels: []string{"b2"}, Color: "#fff"},
				{Text: "C", Labels: []string{"c"}},
				{Text: "D", Labels: []string{"d"}},
			},
		},
		{
			name:    "empty text",
			global:  "[[marker]]\ntext = \"\"\nlabels = [\"a\"]\n",
			wantErr: []string{"config.toml", "marker 1", "text"},
		},
		{
			name:    "empty labels",
			global:  "[[marker]]\ntext = \"A\"\n",
			wantErr: []string{"config.toml", `marker "A"`, "labels"},
		},
		{
			name:    "empty labels list",
			global:  "[[marker]]\ntext = \"A\"\nlabels = []\n",
			wantErr: []string{`marker "A"`, "labels"},
		},
		{
			name:    "duplicate text in the global file",
			global:  "[[marker]]\ntext = \"A\"\nlabels = [\"a\"]\n[[marker]]\ntext = \"A\"\nlabels = [\"b\"]\n",
			wantErr: []string{"config.toml", `marker "A"`, "duplicate"},
		},
		{
			name:    "duplicate text in the project file",
			project: "[[marker]]\ntext = \"A\"\nlabels = [\"a\"]\n[[marker]]\ntext = \"A\"\nlabels = [\"b\"]\n",
			wantErr: []string{".lanes.toml", `marker "A"`, "duplicate"},
		},
		{
			name:    "invalid color",
			global:  "[[marker]]\ntext = \"A\"\nlabels = [\"a\"]\ncolor = \"red\"\n",
			wantErr: []string{"config.toml", `marker "A"`, "color", "#RGB or #RRGGBB"},
		},
		{
			name:    "invalid color in the project file",
			project: "[[marker]]\ntext = \"A\"\nlabels = [\"a\"]\ncolor = \"#12\"\n",
			wantErr: []string{".lanes.toml", `marker "A"`, "color"},
		},
		{
			name:    "empty text in the project file",
			project: "[[marker]]\ntext = \"\"\nlabels = [\"a\"]\n",
			wantErr: []string{".lanes.toml", "marker 1", "text"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), global+tt.global)
			if tt.project != "" {
				write(t, filepath.Join(tmp, ".lanes.toml"), tt.project)
			}
			c, err := Load()
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("err = nil, want a config error")
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.Marker, tt.want) {
				t.Errorf("Marker = %+v, want %+v", c.Marker, tt.want)
			}
		})
	}
}

// stuck_after: [settings] sets the global threshold (default 10m), an action's own value wins, "0" turns it off, and
// an unparsable or negative value fails the load naming the key.
func TestStuckAfter(t *testing.T) {
	const base = `
[provider.gl]
type = "gitlab"
[action.review]
run = "echo {{.iid}}"
%s
[action.plain]
run = "echo {{.iid}}"
[[view]]
name = "a"
provider = "gl"
`
	tests := []struct {
		name            string
		settings        string // [settings] lines
		action          string // extra lines of [action.review]
		project         string // [settings] lines of .lanes.toml; "" = no project file
		wantReview      time.Duration
		wantPlain       time.Duration
		wantErr         bool
		wantErrContains string
	}{
		{name: "unset defaults to 10m", wantReview: 10 * time.Minute, wantPlain: 10 * time.Minute},
		{name: "global value", settings: `stuck_after = "25m"`, wantReview: 25 * time.Minute, wantPlain: 25 * time.Minute},
		{name: "action overrides global", settings: `stuck_after = "25m"`, action: `stuck_after = "1h"`, wantReview: time.Hour, wantPlain: 25 * time.Minute},
		{name: "action 0 turns it off", action: `stuck_after = "0"`, wantReview: 0, wantPlain: 10 * time.Minute},
		{name: "global 0 turns it off", settings: `stuck_after = "0"`, wantReview: 0, wantPlain: 0},
		{name: "action sets it when global is off", settings: `stuck_after = "0"`, action: `stuck_after = "5m"`, wantReview: 5 * time.Minute, wantPlain: 0},
		{name: "project overrides global", settings: `stuck_after = "25m"`, project: `stuck_after = "3m"`, wantReview: 3 * time.Minute, wantPlain: 3 * time.Minute},
		{name: "invalid global", settings: `stuck_after = "soon"`, wantErr: true, wantErrContains: "settings.stuck_after"},
		{name: "negative global", settings: `stuck_after = "-5m"`, wantErr: true, wantErrContains: "settings.stuck_after"},
		{name: "bare number global", settings: `stuck_after = "10"`, wantErr: true, wantErrContains: "settings.stuck_after"},
		{name: "invalid action", action: `stuck_after = "x"`, wantErr: true, wantErrContains: `action "review": stuck_after`},
		{name: "negative action", action: `stuck_after = "-1m"`, wantErr: true, wantErrContains: `action "review": stuck_after`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(tmp, "cfg", "lanes", "config.toml"), fmt.Sprintf(base, tt.action)+"[settings]\n"+tt.settings+"\n")
			if tt.project != "" {
				write(t, filepath.Join(tmp, ".lanes.toml"), "[settings]\n"+tt.project+"\n")
			}
			c, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if !strings.Contains(err.Error(), tt.wantErrContains) {
					t.Errorf("error %q does not contain %q", err, tt.wantErrContains)
				}
				return
			}
			if got := c.StuckAfter("review"); got != tt.wantReview {
				t.Errorf("StuckAfter(review) = %v, want %v", got, tt.wantReview)
			}
			if got := c.StuckAfter("plain"); got != tt.wantPlain {
				t.Errorf("StuckAfter(plain) = %v, want %v", got, tt.wantPlain)
			}
		})
	}
}

func TestKeymapAndLeader(t *testing.T) {
	tests := []struct {
		name    string
		extra   string // TOML after the view
		wantErr string // substring; "" = loads
	}{
		{"built-in by name", "[keymap]\n\"<leader>d\" = \"item_details\"\n", ""},
		{"unbind a built-in", "[keymap]\nx = \"\"\n", ""},
		{"action on a sequence", "[action.review]\nrun = \"true\"\n[keymap]\n\"<leader>rr\" = \"review\"\n", ""},
		{"other leader", "[settings]\nleader = \",\"\n", ""},
		{"bad leader", "[settings]\nleader = \"ab\"\n", "settings.leader"},
		{"action named like a built-in", "[action.snooze]\nrun = \"true\"\n", `action "snooze": the name is a built-in`},
		{"same keys twice", "[action.review]\nrun = \"true\"\n[keymap]\n\"<leader>r\" = \"review\"\n\"<space>r\" = \"review\"\n", "same keys"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
			t.Setenv("HOME", tmp)
			old, _ := os.Getwd()
			defer os.Chdir(old)
			if err := os.Chdir(tmp); err != nil {
				t.Fatal(err)
			}
			writeGlobal(t, "[provider.gl]\ntype = \"gitlab\"\n[[view]]\nname = \"a\"\nprovider = \"gl\"\n"+tt.extra)
			_, err := Load()
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
