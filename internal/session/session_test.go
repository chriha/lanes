package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/remote"
)

// fakeRun returns a Manager whose tmux calls are answered by fn and recorded in *calls.
func fakeRun(calls *[][]string, fn func(args []string) ([]byte, error)) *Manager {
	return &Manager{conf: "/conf",
		runTmux: func(args ...string) ([]byte, error) {
			if calls != nil {
				*calls = append(*calls, args)
			}
			return fn(args)
		},
		installed: func() ([]byte, error) { return fn([]string{"-V"}) },
	}
}

func stateEnv(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(app.StateDir(), "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LANES_STATE_DIR", app.StateDir())
}

func TestKeyName(t *testing.T) {
	tests := []struct{ id, key string }{
		{"123", "123"},
		{"group/proj#12", "group_proj_12"},
		{"a b.c:d", "a_b_c_d"},
		{"ok-id_1", "ok-id_1"},
	}
	for _, tt := range tests {
		if got := Key(tt.id); got != tt.key {
			t.Errorf("Key(%q) = %q, want %q", tt.id, got, tt.key)
		}
		name := Name("review", tt.id)
		action, key, ok := strings.Cut(name, "~")
		if !ok || action != "review" || key != tt.key {
			t.Errorf("Name round trip: %q -> %q %q %v", name, action, key, ok)
		}
	}
}

func TestShq(t *testing.T) {
	tests := []struct{ in, want string }{
		{"abc", `'abc'`},
		{"", `''`},
		{"a b", `'a b'`},
		{"it's", `'it'\''s'`},
		{"$(rm -rf /)", `'$(rm -rf /)'`},
	}
	for _, tt := range tests {
		if got := shq(tt.in); got != tt.want {
			t.Errorf("shq(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestBadge(t *testing.T) {
	tests := []struct {
		name       string
		in         Info
		text, kind string
	}{
		{"dead ok", Info{Action: "fix", Dead: true}, "✓ fix", "ok"},
		{"dead failed", Info{Action: "fix", Dead: true, Exit: 2}, "✗ fix (2)", "bad"},
		{"working", Info{Action: "fix", Claude: "working"}, "◐ fix: working", "info"},
		{"asking", Info{Action: "fix", Claude: "asking"}, "? fix: asking", "warn"},
		{"waiting", Info{Action: "fix", Claude: "waiting"}, "● fix: waiting", "warn"},
		{"background", Info{Action: "fix", Claude: "background"}, "◐ fix: background", "info"},
		{"running", Info{Action: "fix"}, "▶ fix", "info"},
		{"dead wins over claude", Info{Action: "fix", Dead: true, Claude: "working"}, "✓ fix", "ok"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.in.Badge(time.Time{}, 0)
			if b.Text != tt.text || b.Kind != tt.kind {
				t.Errorf("got %+v, want %q/%q", b, tt.text, tt.kind)
			}
		})
	}
}

func TestStuckBadge(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	tests := []struct {
		name  string
		in    Info
		after time.Duration
		text  string
		kind  string
	}{
		{"just under", Info{Action: "fix", Claude: "working", Since: ago(10*time.Minute - time.Second)}, 10 * time.Minute, "◐ fix: working", "info"},
		{"exactly at the threshold", Info{Action: "fix", Claude: "working", Since: ago(10 * time.Minute)}, 10 * time.Minute, "◐ fix: working", "info"},
		{"just over", Info{Action: "fix", Claude: "working", Since: ago(10*time.Minute + time.Second)}, 10 * time.Minute, "⚠ fix: stuck 10m", "warn"},
		{"long silence", Info{Action: "fix", Claude: "working", Since: ago(12 * time.Minute)}, 10 * time.Minute, "⚠ fix: stuck 12m", "warn"},
		{"per-action threshold", Info{Action: "fix", Claude: "working", Since: ago(3 * time.Minute)}, 2 * time.Minute, "⚠ fix: stuck 3m", "warn"},
		{"off", Info{Action: "fix", Claude: "working", Since: ago(5 * time.Hour)}, 0, "◐ fix: working", "info"},
		{"no timestamp", Info{Action: "fix", Claude: "working"}, time.Minute, "◐ fix: working", "info"},
		{"asking", Info{Action: "fix", Claude: "asking", Since: ago(time.Hour)}, time.Minute, "? fix: asking", "warn"},
		{"waiting", Info{Action: "fix", Claude: "waiting", Since: ago(time.Hour)}, time.Minute, "● fix: waiting", "warn"},
		{"background", Info{Action: "fix", Claude: "background", Since: ago(time.Hour)}, time.Minute, "◐ fix: background", "info"},
		{"not a Claude session", Info{Action: "fix", Since: ago(time.Hour)}, time.Minute, "▶ fix", "info"},
		{"dead", Info{Action: "fix", Dead: true, Claude: "working", Since: ago(time.Hour)}, time.Minute, "✓ fix", "ok"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.in.Badge(now, tt.after)
			if b.Text != tt.text || b.Kind != tt.kind {
				t.Errorf("got %+v, want %q/%q", b, tt.text, tt.kind)
			}
		})
	}
}

func TestJumpCmd(t *testing.T) {
	m := &Manager{conf: "/my conf"}
	tests := []struct {
		name     string
		tmuxEnv  string
		popup    bool
		wantArgs []string // prefix of Args
		inAttach string   // substring of the last arg, popup only
	}{
		{"outside tmux", "", false, []string{"tmux", "-L", app.Socket(), "-f", "/my conf", "attach", "-t", "=fix~1"}, ""},
		{"inside tmux", "/tmp/tmux-1/default,1,0", true, []string{"tmux", "display-popup", "-E"}, "env -u TMUX 'tmux' -L " + app.Socket() + " -f '/my conf' attach -t '=fix~1'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TMUX", tt.tmuxEnv)
			cmd, popup := m.JumpCmd("fix~1")
			if popup != tt.popup {
				t.Errorf("popup = %v, want %v", popup, tt.popup)
			}
			if !slices.Equal(cmd.Args[:len(tt.wantArgs)], tt.wantArgs) {
				t.Errorf("args = %q, want prefix %q", cmd.Args, tt.wantArgs)
			}
			if last := cmd.Args[len(cmd.Args)-1]; tt.inAttach != "" && last != tt.inAttach {
				t.Errorf("attach = %q, want %q", last, tt.inAttach)
			}
		})
	}
}

func TestList(t *testing.T) {
	stateEnv(t)
	tests := []struct {
		name string
		out  string
		err  error
		want []Info
	}{
		{"no server", "no server running on /tmp/tmux-501/lanes\n", errors.New("exit status 1"), nil},
		{"socket gone", "error connecting to /tmp/tmux-501/lanes (No such file or directory)\n", errors.New("exit status 1"), nil},
		{"empty output", "", nil, nil},
		{"malformed lines skipped", "garbage\nfix~1\t0\t0\n\nnotab\t0\t0\t5\nfix~2\t0\t0\t5\tclaude\t0\n", nil,
			[]Info{{Name: "fix~2", Action: "fix", ItemKey: "2", Created: time.Unix(5, 0)}}},
		{"dead with exit status, newest first",
			"fix~1\t1\t3\t100\tzsh\t0\nreview~2\t0\t0\t200\tclaude\t0\n", nil,
			[]Info{{Name: "review~2", Action: "review", ItemKey: "2", Created: time.Unix(200, 0)},
				{Name: "fix~1", Action: "fix", ItemKey: "1", Dead: true, Exit: 3, Created: time.Unix(100, 0)}}},
		{"killed by a signal fails with 128+n",
			"fix~1\t1\tsigterm\t1\tzsh\t0\nfix~2\t1\tsig9\t2\tzsh\t0\nfix~3\t1\tsigusr1\t3\tzsh\t0\n", nil,
			[]Info{{Name: "fix~3", Action: "fix", ItemKey: "3", Dead: true, Exit: 128, Created: time.Unix(3, 0)},
				{Name: "fix~2", Action: "fix", ItemKey: "2", Dead: true, Exit: 137, Created: time.Unix(2, 0)},
				{Name: "fix~1", Action: "fix", ItemKey: "1", Dead: true, Exit: 143, Created: time.Unix(1, 0)}}},
		{"item key keeps later tildes", "fix~a~b\t0\t0\t1\tclaude\t0\n", nil,
			[]Info{{Name: "fix~a~b", Action: "fix", ItemKey: "a~b", Created: time.Unix(1, 0)}}},
		{"pane pid", "fix~1\t0\t0\t1\tclaude\t4242\n", nil,
			[]Info{{Name: "fix~1", Action: "fix", ItemKey: "1", Created: time.Unix(1, 0), PID: 4242}}},
		{"unreadable pane pid is unknown", "fix~1\t0\t0\t1\tclaude\tx\nfix~2\t0\t0\t2\tclaude\t-3\n", nil,
			[]Info{{Name: "fix~2", Action: "fix", ItemKey: "2", Created: time.Unix(2, 0)},
				{Name: "fix~1", Action: "fix", ItemKey: "1", Created: time.Unix(1, 0)}}},
		{"line without the pane pid skipped", "fix~1\t0\t0\t1\tclaude\n", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls [][]string
			m := fakeRun(&calls, func([]string) ([]byte, error) { return []byte(tt.out), tt.err })
			got, err := m.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
			for i := range got {
				w := tt.want[i]
				if got[i] != w {
					t.Errorf("[%d] got %+v, want %+v", i, got[i], w)
				}
			}
			if len(calls) != 1 || calls[0][0] != "list-panes" {
				t.Errorf("calls = %q, want one list-panes", calls)
			}
		})
	}
}

func TestStartKillArgs(t *testing.T) {
	stateEnv(t)
	t.Setenv("SHELL", "/bin/zsh")
	var calls [][]string
	m := fakeRun(&calls, func([]string) ([]byte, error) { return nil, nil })
	if err := m.Start("fix~1", "/work", "echo hi"); err != nil {
		t.Fatal(err)
	}
	if err := m.Kill("fix~1"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %q", calls)
	}
	start := calls[0]
	if !slices.Contains(start, "new-session") || !slices.Contains(start, "/work") || !slices.Contains(start, "/bin/zsh") {
		t.Errorf("start args = %q", start)
	}
	if script := start[len(start)-1]; !strings.Contains(script, "LANES_SESSION='fix~1'") || !strings.HasSuffix(script, "echo hi") {
		t.Errorf("script = %q", script)
	}
	if want := []string{"kill-session", "-t", "=fix~1"}; !slices.Equal(calls[1], want) {
		t.Errorf("kill args = %q, want %q", calls[1], want)
	}
}

func TestStartError(t *testing.T) {
	stateEnv(t)
	m := fakeRun(nil, func([]string) ([]byte, error) { return []byte("duplicate session\n"), errors.New("exit status 1") })
	err := m.Start("fix~1", "", "x")
	if err == nil || err.Error() != "tmux: duplicate session" {
		t.Errorf("err = %v", err)
	}
}

// feedStdin replaces os.Stdin with a pipe carrying s for the duration of the test.
func feedStdin(t *testing.T, s string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(s); err != nil {
		t.Fatal(err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })
}

func TestHookRoundTrip(t *testing.T) {
	tests := []struct {
		name, event, stdin, wantState, wantBadge string
	}{
		{"prompt", "UserPromptSubmit", "{}", "working", "◐ fix: working"},
		{"tool", "PreToolUse", "{}", "working", "◐ fix: working"},
		{"stop", "Stop", "", "waiting", "● fix: waiting"},
		{"notification asks", "Notification", `{"notification_type":"permission_prompt"}`, "asking", "? fix: asking"},
		{"idle notification waits", "Notification", `{"notification_type":"idle_prompt"}`, "waiting", "● fix: waiting"},
		{"unknown event ignored", "SessionStart", "{}", "", "▶ fix"},
		{"session end clears", "SessionEnd", "{}", "", "▶ fix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("LANES_SESSION", "fix~1")
			feedStdin(t, tt.stdin)
			RunHook(tt.event)

			m := fakeRun(nil, func([]string) ([]byte, error) {
				return []byte("fix~1\t0\t0\t10\tclaude\t0\n"), nil
			})
			got, err := m.List()
			if err != nil || len(got) != 1 {
				t.Fatalf("List = %+v, %v", got, err)
			}
			if got[0].Claude != tt.wantState {
				t.Errorf("Claude = %q, want %q", got[0].Claude, tt.wantState)
			}
			if b := got[0].Badge(time.Time{}, 0); b.Text != tt.wantBadge {
				t.Errorf("badge = %q, want %q", b.Text, tt.wantBadge)
			}
		})
	}
}

func TestHookNoSessionWritesNothing(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "")
	feedStdin(t, "{}")
	RunHook("Stop")
	files, _ := filepath.Glob(filepath.Join(app.StateDir(), "sessions", "*"))
	if len(files) != 0 {
		t.Errorf("unexpected state files: %q", files)
	}
}

func TestHookEmptyStateDirWritesNothing(t *testing.T) {
	for _, event := range []string{"Stop", "SessionEnd"} {
		t.Run(event, func(t *testing.T) {
			cwd := t.TempDir()
			old, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chdir(cwd); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chdir(old) })
			sessions := filepath.Join(cwd, "sessions")
			if err := os.Mkdir(sessions, 0o755); err != nil {
				t.Fatal(err)
			}
			stale := filepath.Join(sessions, "fix~1.json")
			if err := os.WriteFile(stale, []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("LANES_SESSION", "fix~1")
			t.Setenv("LANES_STATE_DIR", "")
			feedStdin(t, `{"session_id":"abc"}`)
			RunHook(event)
			got, _ := filepath.Glob(filepath.Join(sessions, "*"))
			if len(got) != 1 || got[0] != stale {
				t.Errorf("files in cwd sessions/: %q, want only the untouched %q", got, stale)
			}
			if b, _ := os.ReadFile(stale); string(b) != "{}" {
				t.Errorf("stale file changed: %q", b)
			}
		})
	}
}

func TestListError(t *testing.T) {
	tests := []struct {
		name, out string
		want      string
	}{
		{"tmux stderr is named", "lost server\n", "listing sessions: tmux: lost server"},
		{"no stderr names the exit error", "", "listing sessions: exit status 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := fakeRun(nil, func([]string) ([]byte, error) { return []byte(tt.out), errors.New("exit status 1") })
			got, err := m.List()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
			if got != nil {
				t.Errorf("got %+v, want nil", got)
			}
		})
	}
}

func TestListIgnoresStateOfDeadSession(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "fix~1")
	feedStdin(t, "{}")
	RunHook("Stop")
	m := fakeRun(nil, func([]string) ([]byte, error) { return []byte("fix~1\t1\t0\t10\tzsh\t0\n"), nil })
	got, _ := m.List()
	if len(got) != 1 || got[0].Claude != "" {
		t.Errorf("got %+v", got)
	}
}

func TestListIgnoresStateWhileShell(t *testing.T) {
	tests := []struct {
		name, shellEnv, command, wantClaude string
	}{
		{"zsh", "/bin/zsh", "zsh", ""},
		{"bash", "", "bash", ""},
		{"sh", "", "sh", ""},
		{"fish", "", "fish", ""},
		{"login shell from SHELL", "/opt/homebrew/bin/nu", "nu", ""},
		{"claude", "/bin/zsh", "claude", "asking"},
		{"node", "/bin/zsh", "node", "asking"},
		{"other program", "/bin/zsh", "python3", "asking"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("SHELL", tt.shellEnv)
			t.Setenv("LANES_SESSION", "fix~1")
			feedStdin(t, `{"notification_type":"permission_prompt"}`)
			RunHook("Notification")
			m := fakeRun(nil, func([]string) ([]byte, error) { return []byte("fix~1\t0\t0\t10\t" + tt.command + "\t0\n"), nil })
			got, err := m.List()
			if err != nil || len(got) != 1 {
				t.Fatalf("List = %+v, %v", got, err)
			}
			if got[0].Claude != tt.wantClaude {
				t.Errorf("Claude = %q, want %q", got[0].Claude, tt.wantClaude)
			}
			run, ask, wait := Count(got)
			wantRun, wantAsk := 1, 0
			if tt.wantClaude == "asking" {
				wantRun, wantAsk = 0, 1
			}
			if run != wantRun || ask != wantAsk || wait != 0 {
				t.Errorf("Count = %d,%d,%d", run, ask, wait)
			}
		})
	}
}

func TestSessionEndRemovesState(t *testing.T) {
	tests := []struct {
		name, stdin string
		wantGone    bool
	}{
		{"no reason", "{}", true},
		{"exit", `{"reason":"prompt_input_exit"}`, true},
		{"logout", `{"reason":"logout"}`, true},
		{"clear keeps state", `{"reason":"clear"}`, false},
		{"resume keeps state", `{"reason":"resume"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("LANES_SESSION", "fix~1")
			feedStdin(t, "{}")
			RunHook("Stop")
			if _, err := os.Stat(statePath("fix~1")); err != nil {
				t.Fatalf("state not written: %v", err)
			}
			feedStdin(t, tt.stdin)
			RunHook("SessionEnd")
			_, err := os.Stat(statePath("fix~1"))
			if gone := os.IsNotExist(err); gone != tt.wantGone {
				t.Errorf("state removed = %v, want %v (err %v)", gone, tt.wantGone, err)
			}
		})
	}
}

func TestSettingsFileRegistersSessionEnd(t *testing.T) {
	stateEnv(t)
	p, err := SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	h := s.Hooks["SessionEnd"]
	if len(h) != 1 || len(h[0].Hooks) != 1 || !strings.HasSuffix(h[0].Hooks[0].Command, " hook SessionEnd") {
		t.Errorf("SessionEnd hook = %+v", h)
	}
}

func TestKillRemovesState(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "fix~1")
	feedStdin(t, "{}")
	RunHook("Stop")
	if got, _ := readState("fix~1"); got != "waiting" {
		t.Fatal("state not written")
	}
	m := fakeRun(nil, func([]string) ([]byte, error) { return nil, nil })
	if err := m.Kill("fix~1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := readState("fix~1"); got != "" {
		t.Errorf("state after kill = %q", got)
	}
}

func TestCount(t *testing.T) {
	tests := []struct {
		name           string
		in             []Info
		run, ask, wait int
	}{
		{"none", nil, 0, 0, 0},
		{"dead not counted", []Info{{Dead: true}, {Dead: true, Exit: 1, Claude: "asking"}}, 0, 0, 0},
		{"no claude status is running", []Info{{}}, 1, 0, 0},
		{"working is running", []Info{{Claude: "working"}}, 1, 0, 0},
		{"asking", []Info{{Claude: "asking"}, {Claude: "asking"}}, 0, 2, 0},
		{"waiting", []Info{{Claude: "waiting"}}, 0, 0, 1},
		{"background is not asking or waiting", []Info{{Claude: "background"}}, 1, 0, 0},
		{"mixed", []Info{{Claude: "working"}, {Claude: "asking"}, {Claude: "waiting"}, {Claude: "waiting"}, {Dead: true}}, 1, 1, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run, ask, wait := Count(tt.in)
			if run != tt.run || ask != tt.ask || wait != tt.wait {
				t.Errorf("Count = %d %d %d, want %d %d %d", run, ask, wait, tt.run, tt.ask, tt.wait)
			}
		})
	}
}

// TestStatusLine goes through List with the fake runner, so the line reflects what tmux and the hook state report.
func TestStatusLine(t *testing.T) {
	tests := []struct {
		name   string
		out    string
		err    error
		states map[string]string
		want   string
	}{
		{"no server", "no server running on /tmp/tmux-501/lanes\n", errors.New("exit status 1"), nil, ""},
		{"only running", "fix~1\t0\t0\t1\tclaude\t0\n", nil, map[string]string{"fix~1": "working"}, ""},
		{"dead asking ignored", "fix~1\t1\t0\t1\tclaude\t0\n", nil, map[string]string{"fix~1": "asking"}, ""},
		{"asking only", "fix~1\t0\t0\t1\tclaude\t0\n", nil, map[string]string{"fix~1": "asking"}, "? 1"},
		{"waiting only", "fix~1\t0\t0\t1\tclaude\t0\n", nil, map[string]string{"fix~1": "waiting"}, "● 1"},
		{"background ignored", "fix~1\t0\t0\t1\tclaude\t0\n", nil, map[string]string{"fix~1": "background"}, ""},
		{"both", "fix~1\t0\t0\t1\tclaude\t0\nfix~2\t0\t0\t2\tclaude\t0\nfix~3\t0\t0\t3\tclaude\t0\nfix~4\t0\t0\t4\tclaude\t0\n", nil,
			map[string]string{"fix~1": "asking", "fix~2": "waiting", "fix~3": "waiting", "fix~4": "working"}, "? 1 ● 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			for name, state := range tt.states {
				if err := os.WriteFile(statePath(name), []byte(`{"state":"`+state+`"}`), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			m := fakeRun(nil, func([]string) ([]byte, error) { return []byte(tt.out), tt.err })
			infos, err := m.List()
			if err != nil {
				t.Fatal(err)
			}
			if got := StatusLine(infos); got != tt.want {
				t.Errorf("StatusLine = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrune(t *testing.T) {
	// fix~1 running, fix~2 dead ok, fix~3 dead failed, review~4 dead failed.
	const panes = "fix~1\t0\t0\t1\tclaude\t0\nfix~2\t1\t0\t2\tclaude\t0\nfix~3\t1\t2\t3\tclaude\t0\nreview~4\t1\t1\t4\tclaude\t0\n"
	tests := []struct {
		name       string
		out        string
		listErr    error
		failedOnly bool
		failKill   string // session whose kill-session fails
		wantKills  []string
		wantN      int
		wantErr    bool
	}{
		{"all dead, no running", panes, nil, false, "", []string{"review~4", "fix~3", "fix~2"}, 3, false},
		{"failed only", panes, nil, true, "", []string{"review~4", "fix~3"}, 2, false},
		{"failing kill does not stop the others", panes, nil, false, "fix~3", []string{"review~4", "fix~3", "fix~2"}, 2, true},
		{"only running", "fix~1\t0\t0\t1\tclaude\t0\n", nil, false, "", nil, 0, false},
		{"no server", "no server running on /tmp/tmux-501/lanes\n", errors.New("exit status 1"), false, "", nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			var kills []string
			m := fakeRun(nil, func(args []string) ([]byte, error) {
				switch args[0] {
				case "list-panes":
					return []byte(tt.out), tt.listErr
				case "kill-session":
					name := strings.TrimPrefix(args[2], "=")
					kills = append(kills, name)
					if name == tt.failKill {
						return []byte("can't kill"), errors.New("exit status 1")
					}
					return nil, nil
				}
				t.Fatalf("unexpected tmux call %q", args)
				return nil, nil
			})
			n, err := m.Prune(tt.failedOnly)
			if n != tt.wantN || (err != nil) != tt.wantErr {
				t.Errorf("Prune = %d, %v; want %d, error %v", n, err, tt.wantN, tt.wantErr)
			}
			if !slices.Equal(kills, tt.wantKills) {
				t.Errorf("killed %q, want %q", kills, tt.wantKills)
			}
		})
	}
}

func TestMatchServer(t *testing.T) {
	mismatch := errors.New("exit status 1")
	tests := []struct {
		name       string
		clientOut  string
		clientErr  error
		serverOut  string
		serverErr  error
		exe        string // the server's executable serverExe finds, "" none
		pinnedOut  string // the server's version through exe
		wantServer string
		wantStuck  bool
		wantBin    string
		wantErr    bool
	}{
		{name: "equal", clientOut: "tmux 3.8\n", serverOut: "3.8\n", wantServer: "3.8", wantBin: "tmux"},
		{name: "differing uses the server's executable", clientOut: "tmux 3.8\n", serverOut: "3.5a\n",
			exe: "/old/tmux", wantServer: "3.5a", wantBin: "/old/tmux"},
		{name: "differing without the server's executable is stuck", clientOut: "tmux 3.8\n", serverOut: "3.5a\n",
			wantServer: "3.5a", wantStuck: true, wantBin: "tmux"},
		{name: "no server running", clientOut: "tmux 3.8\n", serverOut: "no server running on /tmp/tmux-501/lanes\n",
			serverErr: mismatch, wantBin: "tmux"},
		{name: "protocol mismatch uses the server's executable", clientOut: "tmux 3.8\n",
			serverOut: "protocol version mismatch (client 8, server 7)\n", serverErr: mismatch,
			exe: "/old/tmux", pinnedOut: "3.0\n", wantServer: "3.0", wantBin: "/old/tmux"},
		{name: "protocol mismatch without the server's executable is stuck", clientOut: "tmux 3.8\n",
			serverOut: "protocol version mismatch (client 8, server 7)\n", serverErr: mismatch, wantStuck: true, wantBin: "tmux"},
		{name: "client version fails", clientErr: errors.New("exec: tmux not found"), wantBin: "tmux", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := fakeRun(nil, nil)
			m.installed = func() ([]byte, error) { return []byte(tt.clientOut), tt.clientErr }
			m.serverExe = func() string { return tt.exe }
			m.runTmux = func(args ...string) ([]byte, error) {
				if !slices.Equal(args, []string{"display-message", "-p", "#{version}"}) {
					t.Fatalf("unexpected tmux call %q", args)
				}
				if m.binary() != "tmux" {
					return []byte(tt.pinnedOut), nil
				}
				return []byte(tt.serverOut), tt.serverErr
			}
			_, server, stuck, err := m.MatchServer()
			if server != tt.wantServer || stuck != tt.wantStuck || (err != nil) != tt.wantErr {
				t.Errorf("MatchServer = %q, %v, %v; want %q, %v, error %v", server, stuck, err, tt.wantServer, tt.wantStuck, tt.wantErr)
			}
			if got := m.binary(); got != tt.wantBin {
				t.Errorf("binary = %q, want %q", got, tt.wantBin)
			}
		})
	}
}

func TestRunFallsBack(t *testing.T) {
	tests := []struct {
		name    string
		pinned  string
		out     string
		err     error
		wantBin string
		retried bool
	}{
		{name: "no server goes back to the installed tmux", pinned: "/old/tmux", out: "no server running on /tmp/x",
			err: errors.New("exit status 1"), wantBin: "tmux"},
		{name: "removed executable goes back to the installed tmux", pinned: "/old/tmux", err: fs.ErrNotExist,
			wantBin: "tmux", retried: true},
		{name: "other failure keeps the pin", pinned: "/old/tmux", out: "can't find session", err: errors.New("exit status 1"),
			wantBin: "/old/tmux"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			m := fakeRun(nil, nil)
			m.bin = tt.pinned
			m.runTmux = func(args ...string) ([]byte, error) {
				calls++
				if calls == 1 {
					return []byte(tt.out), tt.err
				}
				return nil, nil
			}
			_, _ = m.run("list-sessions")
			if got := m.binary(); got != tt.wantBin {
				t.Errorf("binary = %q, want %q", got, tt.wantBin)
			}
			if (calls == 2) != tt.retried {
				t.Errorf("tmux ran %d times, want retried %v", calls, tt.retried)
			}
		})
	}
}

func TestTxtPath(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, out, want string }{
		{"first name line", "p42\nftxt\nn" + exe + "\nftxt\nn/usr/lib/dyld\n", exe},
		{"deleted executable", "p42\nftxt\nn/gone/tmux\n", ""},
		{"no name", "p42\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := txtPath(tt.out); got != tt.want {
				t.Errorf("txtPath = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRestartServer(t *testing.T) {
	tests := []struct {
		name     string
		killErr  error
		killOut  string
		wantErr  bool
		wantGone bool // the sessions' state files are removed
	}{
		{"kills the server and forgets its sessions", nil, "", false, true},
		{"failing kill-server keeps the state", errors.New("exit status 1"), "server busy", true, false},
		{"no server running is already restarted", errors.New("exit status 1"),
			"no server running on /tmp/tmux-501/lanes", false, true},
		{"missing socket is already restarted", errors.New("exit status 1"),
			"error connecting to /tmp/tmux-501/lanes (No such file or directory)", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			for _, name := range []string{"fix~1", "fix~2"} {
				if err := os.WriteFile(statePath(name), []byte(`{"state":"waiting"}`), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(claudePath(name), []byte(`{}`), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var killed bool
			m := fakeRun(nil, func(args []string) ([]byte, error) {
				switch args[0] {
				case "list-panes":
					return []byte("fix~1\t0\t0\t1\tclaude\t0\nfix~2\t1\t0\t2\tclaude\t0\n"), nil
				case "kill-server":
					killed = true
					if tt.killErr != nil {
						return []byte(tt.killOut), tt.killErr
					}
					return nil, nil
				}
				t.Fatalf("unexpected tmux call %q", args)
				return nil, nil
			})
			err := m.RestartServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("RestartServer error = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantErr && !strings.Contains(err.Error(), tt.killOut) {
				t.Errorf("error %q does not carry tmux's message", err)
			}
			if !killed {
				t.Error("kill-server was not called")
			}
			for _, name := range []string{"fix~1", "fix~2"} {
				for _, p := range []string{statePath(name), claudePath(name)} {
					_, statErr := os.Stat(p)
					if gone := errors.Is(statErr, os.ErrNotExist); gone != tt.wantGone {
						t.Errorf("%s removed = %v, want %v", filepath.Base(p), gone, tt.wantGone)
					}
				}
			}
		})
	}
}

func TestUsage(t *testing.T) {
	tests := []struct {
		name, dir, file, want string
		wantAt                int64
	}{
		{"no dir configured", "", `{"text":"5h 23%","at":100}`, "", 0},
		{"reads text and time", "DIR", `{"text":"5h 23% · wk 30%","at":100}`, "5h 23% · wk 30%", 100},
		{"tilde is the home dir", "~/.claude-personal", `{"text":"5h 1%","at":5}`, "5h 1%", 5},
		{"missing file", "DIR", "", "", 0},
		{"empty text", "DIR", `{"text":null,"at":100}`, "", 0},
		{"broken json", "DIR", `{`, "", 0},
		{"a bad session value spares the text", "DIR", `{"text":"5h 1%","session":"x","at":5}`, "5h 1%", 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir, real := tt.dir, filepath.Join(home, ".claude")
			if dir == "DIR" {
				dir = real
			} else if rest, ok := strings.CutPrefix(dir, "~"); ok {
				real = home + rest
			}
			if tt.file != "" {
				if err := os.MkdirAll(real, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(real, UsageFile), []byte(tt.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			text, at := Usage(dir)
			if text != tt.want {
				t.Errorf("text = %q, want %q", text, tt.want)
			}
			if tt.want != "" && at.Unix() != tt.wantAt {
				t.Errorf("at = %d, want %d", at.Unix(), tt.wantAt)
			}
		})
	}
}

func TestInterrupt(t *testing.T) {
	// pane shell 100; its children 200 (own group) and 300+301 (one group 300); 400 is unrelated
	const ps = "  1     0     1\n100     1   100\n200   100   200\n300   100   300\n301   100   300\n400     1   400\n"
	type sent struct {
		pgid int
		sig  syscall.Signal
	}
	tests := []struct {
		name     string
		pane     string // display-message output: "<dead> <pid>"
		tmuxErr  error
		ps       string
		psErr    error
		sigErr   error
		force    bool
		wantSent []sent
		wantErr  bool
		wantSig  bool // reported as signalled
	}{
		{"terms each child's group once", "0 100", nil, ps, nil, nil, false, []sent{{200, syscall.SIGTERM}, {300, syscall.SIGTERM}}, false, true},
		{"force kills", "0 100", nil, ps, nil, nil, true, []sent{{200, syscall.SIGKILL}, {300, syscall.SIGKILL}}, false, true},
		{"no children: the pane runs the command itself", "0 400", nil, ps, nil, nil, false, []sent{{400, syscall.SIGTERM}}, false, true},
		{"dead pane is left alone", "1 100", nil, ps, nil, nil, false, nil, false, false},
		{"tmux error surfaced", "", errors.New("no such session"), ps, nil, nil, false, nil, true, false},
		{"bad pane pid", "0 abc", nil, ps, nil, nil, false, nil, true, false},
		{"ps error surfaced", "0 100", nil, "", errors.New("ps failed"), nil, false, nil, true, false},
		{"signal error surfaced", "0 100", nil, ps, nil, syscall.EPERM, false, []sent{{200, syscall.SIGTERM}, {300, syscall.SIGTERM}}, true, false},
		{"already gone is no error", "0 100", nil, ps, nil, syscall.ESRCH, false, []sent{{200, syscall.SIGTERM}, {300, syscall.SIGTERM}}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls [][]string
			m := fakeRun(&calls, func([]string) ([]byte, error) { return []byte(tt.pane + "\n"), tt.tmuxErr })
			m.ps = func() ([]byte, error) { return []byte(tt.ps), tt.psErr }
			var got []sent
			m.signal = func(pgid int, sig syscall.Signal) error {
				got = append(got, sent{pgid, sig})
				return tt.sigErr
			}
			sig, err := m.Interrupt("fix~1", tt.force)
			if (err != nil) != tt.wantErr || sig != tt.wantSig {
				t.Errorf("signalled %v, err %v; want signalled %v, error %v", sig, err, tt.wantSig, tt.wantErr)
			}
			if !slices.Equal(got, tt.wantSent) {
				t.Errorf("signals = %v, want %v", got, tt.wantSent)
			}
			if len(calls) != 1 || !slices.Equal(calls[0], []string{"display-message", "-p", "-t", "=fix~1:", "#{pane_dead} #{pane_pid}"}) {
				t.Errorf("tmux calls = %q", calls)
			}
		})
	}
}

func TestSettingsFileIsPrivate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p, err := SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Dir(p)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("state dir = %v, %v; want 0700", fi, err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SettingsFile(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("settings = %v, %v; want 0600", fi, err)
	}
}

func TestHookCommandQuotesExecutablePath(t *testing.T) {
	for _, exe := range []string{"/usr/bin/lanes", "/opt/my dir/it's $HOME `x`/lanes"} {
		out, err := exec.Command("sh", "-c", "printf '%s\\n' "+hookCommand(exe, "Stop")).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(out), exe+"\nhook\nStop\n"; got != want {
			t.Errorf("exe %q: words = %q, want %q", exe, got, want)
		}
	}
}

func TestHookRecordsClaudeSession(t *testing.T) {
	const payload = `{"session_id":"abc","transcript_path":"/t/abc.jsonl","reason":"prompt_input_exit"}`
	tests := []struct {
		name, event string
	}{
		{"prompt", "UserPromptSubmit"},
		{"tool", "PreToolUse"},
		{"stop", "Stop"},
		{"notification", "Notification"},
		{"session end keeps it", "SessionEnd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("LANES_SESSION", "fix~1")
			feedStdin(t, payload)
			RunHook(tt.event)
			if got := ClaudeSession("fix~1"); got != "abc" {
				t.Errorf("ClaudeSession = %q, want abc", got)
			}
			p := filepath.Join(app.StateDir(), "sessions", "fix~1.claude.json")
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("sidecar = %v, %v; want a 0600 file", fi, err)
			}
			b, _ := os.ReadFile(p)
			var got struct {
				SessionID      string `json:"session_id"`
				TranscriptPath string `json:"transcript_path"`
			}
			if err := json.Unmarshal(b, &got); err != nil || got.SessionID != "abc" || got.TranscriptPath != "/t/abc.jsonl" {
				t.Errorf("sidecar = %s (%v), want session_id and transcript_path", b, err)
			}
		})
	}
}

func TestHookClaudeSessionNewestWins(t *testing.T) {
	tests := []struct {
		name   string
		stdins []string
		want   string
	}{
		{"later id replaces", []string{`{"session_id":"a"}`, `{"session_id":"b"}`}, "b"},
		{"payload without id keeps it", []string{`{"session_id":"a"}`, `{}`}, "a"},
		{"corrupt payload keeps it", []string{`{"session_id":"a"}`, `not json`}, "a"},
		{"no id ever", []string{`{}`}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("LANES_SESSION", "fix~1")
			for _, in := range tt.stdins {
				feedStdin(t, in)
				RunHook("Stop")
			}
			if got := ClaudeSession("fix~1"); got != tt.want {
				t.Errorf("ClaudeSession = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHookClaudeSessionNeedsSession(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "")
	feedStdin(t, `{"session_id":"abc"}`)
	RunHook("Stop")
	files, _ := filepath.Glob(filepath.Join(app.StateDir(), "sessions", "*"))
	if len(files) != 0 {
		t.Errorf("unexpected files without a lanes session: %q", files)
	}
}

func TestHookClaudeSessionUnwritableIsQuiet(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "fix~1")
	t.Setenv("LANES_STATE_DIR", filepath.Join(t.TempDir(), "missing"))
	feedStdin(t, `{"session_id":"abc"}`)
	RunHook("Stop") // must neither panic nor create the dir
	if _, err := os.Stat(os.Getenv("LANES_STATE_DIR")); !os.IsNotExist(err) {
		t.Errorf("state dir created: %v", err)
	}
}

func TestForgetClaude(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "fix~1")
	feedStdin(t, `{"session_id":"abc"}`)
	RunHook("Stop")
	feedStdin(t, `{"session_id":"other"}`)
	t.Setenv("LANES_SESSION", "fix~2")
	RunHook("Stop")
	ForgetClaude("fix~1")
	if got := ClaudeSession("fix~1"); got != "" {
		t.Errorf("ClaudeSession after forget = %q, want empty", got)
	}
	if got := ClaudeSession("fix~2"); got != "other" {
		t.Errorf("other session's id = %q, want it kept", got)
	}
	if got, _ := readState("fix~1"); got != "waiting" {
		t.Errorf("hook state = %q, want it untouched by ForgetClaude", got)
	}
}

func TestClaudeSessionUnreadable(t *testing.T) {
	stateEnv(t)
	if got := ClaudeSession("none"); got != "" {
		t.Errorf("missing sidecar = %q", got)
	}
	p := filepath.Join(app.StateDir(), "sessions", "bad.claude.json")
	if err := os.WriteFile(p, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ClaudeSession("bad"); got != "" {
		t.Errorf("corrupt sidecar = %q", got)
	}
}

func TestUsage5h(t *testing.T) {
	now := time.Unix(10_000, 0)
	fresh, stale := now.Add(-UsageStale).Unix(), now.Add(-UsageStale-time.Second).Unix()
	tests := []struct {
		name   string
		noDir  bool
		file   string
		want   int
		wantOK bool
	}{
		{"reads the session percent", false, fmt.Sprintf(`{"text":"5h 23%%","session":23,"at":%d}`, fresh), 23, true},
		{"zero is known", false, fmt.Sprintf(`{"session":0,"at":%d}`, now.Unix()), 0, true},
		{"a fraction is rounded", false, fmt.Sprintf(`{"session":7.6,"at":%d}`, now.Unix()), 8, true},
		{"no dir configured", true, fmt.Sprintf(`{"session":23,"at":%d}`, now.Unix()), 0, false},
		{"missing file", false, "", 0, false},
		{"broken json", false, `{"session":`, 0, false},
		{"no session value", false, fmt.Sprintf(`{"text":"5h 23%%","at":%d}`, now.Unix()), 0, false},
		{"session value not a number", false, fmt.Sprintf(`{"session":"23","at":%d}`, now.Unix()), 0, false},
		{"null session value", false, fmt.Sprintf(`{"session":null,"at":%d}`, now.Unix()), 0, false},
		{"older than UsageStale", false, fmt.Sprintf(`{"session":23,"at":%d}`, stale), 0, false},
		{"no time", false, `{"session":23}`, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.file != "" {
				if err := os.WriteFile(filepath.Join(dir, UsageFile), []byte(tt.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tt.noDir {
				dir = ""
			}
			got, ok := Usage5h(dir, now)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Usage5h = %d, %v; want %d, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// writeUsage writes the usage file with the given mtime and returns the dir.
func writeUsage(t *testing.T, dir, content string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(dir, UsageFile)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestUsageCachedByMtime(t *testing.T) {
	now := time.Unix(10_000, 0)
	at := now.Unix()
	mtime := time.Unix(5_000, 0)
	dir := t.TempDir()
	writeUsage(t, dir, fmt.Sprintf(`{"text":"aaaa","session":11,"at":%d}`, at), mtime)

	if got, _ := Usage(dir); got != "aaaa" {
		t.Fatalf("Usage = %q, want aaaa", got)
	}

	// Same size and mtime: the file counts as unchanged, so the cached parse is served, not a re-read.
	writeUsage(t, dir, fmt.Sprintf(`{"text":"bbbb","session":22,"at":%d}`, at), mtime)
	if got, _ := Usage(dir); got != "aaaa" {
		t.Errorf("Usage after unchanged mtime = %q, want the cached aaaa", got)
	}
	if got, ok := Usage5h(dir, now); got != 11 || !ok {
		t.Errorf("Usage5h after unchanged mtime = %d, %v; want the cached 11, true", got, ok)
	}

	// A new mtime is re-read, by both readers.
	writeUsage(t, dir, fmt.Sprintf(`{"text":"bbbb","session":22,"at":%d}`, at), mtime.Add(time.Second))
	if got, _ := Usage(dir); got != "bbbb" {
		t.Errorf("Usage after new mtime = %q, want bbbb", got)
	}
	if got, ok := Usage5h(dir, now); got != 22 || !ok {
		t.Errorf("Usage5h after new mtime = %d, %v; want 22, true", got, ok)
	}

	// A new size is re-read even at the same mtime.
	writeUsage(t, dir, fmt.Sprintf(`{"text":"cccccc","session":33,"at":%d}`, at), mtime.Add(time.Second))
	if got, _ := Usage(dir); got != "cccccc" {
		t.Errorf("Usage after new size = %q, want cccccc", got)
	}

	// The staleness rule applies to the cached value too.
	if got, ok := Usage5h(dir, now.Add(UsageStale+time.Minute)); ok {
		t.Errorf("Usage5h of a cached stale file = %d, true; want false", got)
	}

	// A removed file is no longer served from the cache.
	if err := os.Remove(filepath.Join(dir, UsageFile)); err != nil {
		t.Fatal(err)
	}
	if got, _ := Usage(dir); got != "" {
		t.Errorf("Usage of a removed file = %q, want empty", got)
	}
	if _, ok := Usage5h(dir, now); ok {
		t.Error("Usage5h of a removed file is ok")
	}
}

func TestPeek(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		pathErr error
		pane    string
		paneErr error
		n       int
		wantDir string
		wantOut []string
		wantErr bool
	}{
		{"last lines, trailing blanks dropped", "/work/x\n", nil, "a\nb\n\nc\n\n\n", nil, 2, "/work/x", []string{"", "c"}, false},
		{"fewer lines than asked", "/w\n", nil, "only\n", nil, 5, "/w", []string{"only"}, false},
		{"empty pane", "/w\n", nil, "\n\n", nil, 3, "/w", nil, false},
		{"gone session", "can't find session\n", errors.New("exit status 1"), "", nil, 3, "", nil, true},
		{"capture fails", "/w\n", nil, "no pane\n", errors.New("exit status 1"), 3, "", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls [][]string
			m := fakeRun(&calls, func(args []string) ([]byte, error) {
				if args[0] == "capture-pane" {
					return []byte(tt.pane), tt.paneErr
				}
				return []byte(tt.path), tt.pathErr
			})
			dir, out, err := m.Peek("fix~1", tt.n)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if dir != tt.wantDir || !slices.Equal(out, tt.wantOut) {
				t.Errorf("got %q %q, want %q %q", dir, out, tt.wantDir, tt.wantOut)
			}
			for _, c := range calls {
				if !slices.Contains(c, "=fix~1:") {
					t.Errorf("call %q does not target the session exactly", c)
				}
			}
			if !tt.wantErr && (len(calls) != 2 || calls[0][0] != "display-message" || calls[1][0] != "capture-pane") {
				t.Errorf("calls = %q, want display-message then capture-pane", calls)
			}
		})
	}
}

// Launch starts a session; a duplicate-session error from tmux (a stale listing in the caller) is settled by a
// fresh listing: a dead session is killed and the start retried once, a live one is left alone (ErrRunning).
func TestLaunch(t *testing.T) {
	tests := []struct {
		name     string
		existing string // "" none, "dead" or "alive": the session tmux has before the launch
		restart  bool   // the caller saw the session dead; the session may have changed since
		failKill bool   // kill-session fails
		listErr  bool   // list-panes fails
		wantErr  error  // errors.Is target; nil = success
		wantMsg  []string
		want     []string // tmux commands, in order
	}{
		{name: "no session starts", want: []string{"new-session"}},
		{name: "seen dead: kill then start", existing: "dead", restart: true,
			want: []string{"list-panes", "kill-session", "new-session"}},
		{name: "seen dead, since alive: not killed", existing: "alive", restart: true, wantErr: ErrRunning,
			want: []string{"list-panes"}},
		{name: "seen dead, since gone: start without kill", restart: true,
			want: []string{"list-panes", "new-session"}},
		{name: "stale listing, dead: kill and retry once", existing: "dead",
			want: []string{"new-session", "list-panes", "kill-session", "new-session"}},
		{name: "stale listing, alive: left running", existing: "alive", wantErr: ErrRunning,
			want: []string{"new-session", "list-panes"}},
		{name: "seen dead, listing fails: killed anyway", existing: "dead", restart: true, listErr: true,
			want: []string{"list-panes", "kill-session", "new-session"}},
		{name: "kill fails: start error carries the kill error", existing: "dead", restart: true, failKill: true,
			wantMsg: []string{"tmux: duplicate session: fix~1", "tmux: can't kill fix~1"},
			want:    []string{"list-panes", "kill-session", "new-session", "list-panes", "kill-session", "new-session"}},
		{name: "not listed: no kill, the start error stands", existing: "alive", listErr: true,
			wantMsg: []string{"tmux: duplicate session: fix~1", "listing sessions: tmux: lost server"},
			want:    []string{"new-session", "list-panes"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			state := tt.existing
			var calls [][]string
			m := fakeRun(&calls, func(args []string) ([]byte, error) {
				switch args[0] {
				case "new-session":
					if state != "" {
						return []byte("duplicate session: fix~1\n"), errors.New("exit status 1")
					}
					state = "alive"
				case "kill-session":
					if tt.failKill {
						return []byte("can't kill fix~1\n"), errors.New("exit status 1")
					}
					state = ""
				case "list-panes":
					if tt.listErr {
						return []byte("lost server"), errors.New("exit status 1")
					}
					if state == "" {
						return nil, nil
					}
					dead := map[string]string{"dead": "1", "alive": "0"}[state]
					return []byte("fix~1\t" + dead + "\t0\t1\tclaude\t0\n"), nil
				}
				return nil, nil
			})
			err := m.Launch("fix~1", "", "x", tt.restart)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("err = %v, want %v", err, tt.wantErr)
				}
			case tt.wantMsg != nil:
				if err == nil {
					t.Fatal("err = nil, want an error")
				}
				for _, w := range tt.wantMsg {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("err = %q, want it to contain %q", err, w)
					}
				}
			case err != nil:
				t.Errorf("err = %v, want nil", err)
			}
			var got []string
			for _, c := range calls {
				got = append(got, c[0])
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("tmux calls = %q, want %q", got, tt.want)
			}
		})
	}
}

// hookRun feeds payload to RunHook(event) and returns the state file the hook left.
func hookRun(t *testing.T, event, payload string) (st struct {
	State      string
	Background bool
}) {
	t.Helper()
	feedStdin(t, payload)
	RunHook(event)
	if b, err := os.ReadFile(statePath("fix~1")); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func TestHookBackgroundMarker(t *testing.T) {
	const bg = `{"tool_name":"Bash","tool_input":{"command":"sleep 9","run_in_background":true}}`
	tests := []struct {
		name   string
		events [][2]string // event, stdin
		want   string
		wantBg bool
	}{
		{"stop without launch waits", [][2]string{{"PreToolUse", "{}"}, {"Stop", "{}"}}, "waiting", false},
		{"stop after bash launch is background", [][2]string{{"PreToolUse", bg}, {"Stop", "{}"}}, "background", true},
		{"agent launch counts", [][2]string{{"PreToolUse", `{"tool_name":"Agent","tool_input":{"run_in_background":true}}`}, {"Stop", "{}"}}, "background", true},
		{"foreground bash does not", [][2]string{{"PreToolUse", `{"tool_name":"Bash","tool_input":{"run_in_background":false}}`}, {"Stop", "{}"}}, "waiting", false},
		{"launch marks working until stop", [][2]string{{"PreToolUse", bg}}, "working", true},
		{"prompt clears", [][2]string{{"PreToolUse", bg}, {"UserPromptSubmit", "{}"}, {"Stop", "{}"}}, "waiting", false},
		{"later tool keeps", [][2]string{{"PreToolUse", bg}, {"PreToolUse", `{"tool_input":{"command":"ls"}}`}, {"Stop", "{}"}}, "background", true},
		{"subagent stop clears and keeps state", [][2]string{{"PreToolUse", bg}, {"SubagentStop", "{}"}}, "working", false},
		{"idle notification keeps background", [][2]string{{"PreToolUse", bg}, {"Notification", `{"notification_type":"idle_prompt"}`}}, "background", true},
		{"permission prompt asks", [][2]string{{"PreToolUse", bg}, {"Notification", `{"notification_type":"permission_prompt"}`}}, "asking", true},
		{"subagent stop ends background", [][2]string{{"PreToolUse", bg}, {"Stop", "{}"}, {"SubagentStop", "{}"}}, "waiting", false},
		{"subagent stop alone writes nothing", [][2]string{{"SubagentStop", "{}"}}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			t.Setenv("LANES_SESSION", "fix~1")
			var got struct {
				State      string
				Background bool
			}
			for _, e := range tt.events {
				got = hookRun(t, e[0], e[1])
			}
			if got.State != tt.want || got.Background != tt.wantBg {
				t.Errorf("state = %q background = %v, want %q %v", got.State, got.Background, tt.want, tt.wantBg)
			}
		})
	}
}

func TestHookSessionEndRemovesBackgroundMarker(t *testing.T) {
	stateEnv(t)
	t.Setenv("LANES_SESSION", "fix~1")
	hookRun(t, "PreToolUse", `{"tool_input":{"run_in_background":true}}`)
	hookRun(t, "SessionEnd", "{}")
	if _, err := os.Stat(statePath("fix~1")); !os.IsNotExist(err) {
		t.Errorf("state file left behind: %v", err)
	}
}

func TestSettingsFileRegistersSubagentStop(t *testing.T) {
	stateEnv(t)
	p, err := SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), " hook SubagentStop") {
		t.Errorf("settings lack the SubagentStop hook: %s", b)
	}
}

func TestReadStateTimestamp(t *testing.T) {
	tests := []struct {
		name      string
		content   string // "" = no file
		wantState string
		wantAt    time.Time
	}{
		{"with at", `{"state":"working","at":1700000000}`, "working", time.Unix(1700000000, 0)},
		{"without at", `{"state":"working"}`, "working", time.Time{}},
		{"zero at", `{"state":"waiting","at":0}`, "waiting", time.Time{}},
		{"corrupt", `{not json`, "", time.Time{}},
		{"missing file", "", "", time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateEnv(t)
			if tt.content != "" {
				if err := os.WriteFile(statePath("fix~1"), []byte(tt.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			state, at := readState("fix~1")
			if state != tt.wantState || !at.Equal(tt.wantAt) {
				t.Errorf("readState = %q, %v; want %q, %v", state, at, tt.wantState, tt.wantAt)
			}
		})
	}
}

func TestJumpCmdConnected(t *testing.T) {
	m := &Manager{conf: "/my conf"}
	tests := []struct {
		name, host, tmuxEnv string
		wantPopup           bool
	}{
		{"connected UI session", "box", "/tmp/tmux-1/lanes,1,0", true},
		{"host set but outside tmux", "box", "", false},
		{"inside tmux, not connected", "", "/tmp/tmux-1/lanes,1,0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(remote.EnvHost, tt.host)
			t.Setenv("TMUX", tt.tmuxEnv)
			cmd, popup := m.JumpCmd("fix~1")
			if slices.Contains(cmd.Args, "switch-client") {
				t.Errorf("args = %q, must never switch the client", cmd.Args)
			}
			if popup != tt.wantPopup {
				t.Errorf("popup = %v, want %v", popup, tt.wantPopup)
			}
			if got := slices.Contains(cmd.Args, "display-popup"); got != tt.wantPopup {
				t.Errorf("args = %q, display-popup = %v, want %v", cmd.Args, got, tt.wantPopup)
			}
		})
	}
}

func TestUIName(t *testing.T) {
	a, b := UIName("/srv/a"), UIName("/srv/b")
	if a == b || a != UIName("/srv/a") || !strings.HasPrefix(a, "ui-") || len(a) != len("ui-")+8 {
		t.Errorf("UIName: %q, %q", a, b)
	}
}

func TestUIAttachCmd(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	t.Setenv(remote.EnvHost, "box")
	t.Setenv("KEEP_ME", "1")
	m := &Manager{conf: "/conf"}
	name := UIName("/srv/app")
	cmd := m.UIAttachCmd("/srv/app", "/bin/lanes", []string{remote.EnvHost + "=box", "COLORTERM=truecolor"})
	want := []string{"tmux", "-L", app.Socket(), "-f", "/conf",
		"new-session", "-A", "-s", name, "-c", "/srv/app", "-e", remote.EnvHost + "=box", "-e", "COLORTERM=truecolor", "'/bin/lanes'",
		";", "set-option", "-t", name, "status", "off"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("args =\n %q\nwant\n %q", cmd.Args, want)
	}
	for _, kv := range cmd.Env {
		if k, _, _ := strings.Cut(kv, "="); k == "TMUX" || k == remote.EnvHost {
			t.Errorf("env keeps %s", kv)
		}
	}
	if !slices.Contains(cmd.Env, "KEEP_ME=1") {
		t.Error("env lost the rest of the environment")
	}
}
