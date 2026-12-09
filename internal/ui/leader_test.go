package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/session"
)

func TestLeaderKeys(t *testing.T) {
	tests := []struct {
		name       string
		leader     string
		keymap     map[string]string
		keys       []string
		wantCursor int
		wantMarks  int
		wantMode   mode
		wantPend   int // keys still pending
	}{
		{name: "V marks and moves down", keys: []string{"V"}, wantCursor: 1, wantMarks: 1},
		{name: "<leader>ma marks all", keys: []string{" ", "m", "a"}, wantMarks: 5},
		{name: "<leader>ma twice unmarks all", keys: []string{" ", "m", "a", " ", "m", "a"}},
		{name: "space alone waits", keys: []string{" "}, wantPend: 1},
		{name: "space no longer marks", keys: []string{" ", "m"}, wantPend: 2},
		{name: "esc cancels without clearing marks", keys: []string{"V", " ", "esc"}, wantCursor: 1, wantMarks: 1},
		{name: "a key continuing nothing acts on its own", keys: []string{" ", "j"}, wantCursor: 1},
		{name: "<leader>vp is no binding: p is free", keys: []string{" ", "v", "j"}, wantCursor: 1},
		{name: "? opens the help", keys: []string{"?"}, wantMode: modeHelp},
		{name: "other leader", leader: ",", keys: []string{",", "m", "a"}, wantMarks: 5},
		{name: "other leader: space does nothing", leader: ",", keys: []string{" ", "j"}, wantCursor: 1},
		{name: "built-in bound to another key", keymap: map[string]string{"M": "mark_all"}, keys: []string{"M"}, wantMarks: 5},
		{name: "unbound built-in", keymap: map[string]string{"V": ""}, keys: []string{"V"}},
		{name: "user sequence", keymap: map[string]string{"<leader>j": "bottom"}, keys: []string{" ", "j"}, wantCursor: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newBackoffModel(t)
			m.Update(fetchedMsg{name: "p", items: mkItems("a", "b", "c", "d", "e")})
			cfg := *m.cfg
			cfg.Settings.Leader, cfg.Keymap = tt.leader, tt.keymap
			m.cfg = &cfg
			nav(m, tt.keys...)
			if m.cursor != tt.wantCursor || len(m.marks) != tt.wantMarks || m.mode != tt.wantMode || len(m.pending) != tt.wantPend {
				t.Errorf("cursor %d, marks %d, mode %d, pending %q; want %d, %d, %d, %d keys",
					m.cursor, len(m.marks), m.mode, m.pending, tt.wantCursor, tt.wantMarks, tt.wantMode, tt.wantPend)
			}
		})
	}
}

func TestWhichKeyFooter(t *testing.T) {
	m := newBackoffModel(t)
	m.Update(fetchedMsg{name: "p", items: mkItems("a")})
	m.width = 200
	nav(m, " ")
	f := ansi.Strip(m.footer())
	for _, want := range []string{"<leader> →", "i +3", "m +2", "t shell", "z snooze", "esc cancel"} {
		if !strings.Contains(f, want) {
			t.Errorf("footer %q lacks %q", f, want)
		}
	}
	nav(m, "i")
	f = ansi.Strip(m.footer())
	for _, want := range []string{"<leader>i →", "d details", "h history", "n note"} {
		if !strings.Contains(f, want) {
			t.Errorf("footer %q lacks %q", f, want)
		}
	}
	nav(m, "d")
	if m.mode != modeDetail {
		t.Errorf("<leader>id: mode %d, want the details", m.mode)
	}
}

func TestHelpShowsBoundKeys(t *testing.T) {
	m := newBackoffModel(t)
	cfg := *m.cfg
	cfg.Keymap = map[string]string{"<leader>d": "item_details", "<leader>z": ""}
	m.cfg = &cfg
	help := ansi.Strip(strings.Join(m.helpLines(), "\n"))
	for _, want := range []string{"(leader: space)", "<leader>id, <leader>d", "<leader>ma", "item_details"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	for _, l := range strings.Split(help, "\n") {
		if strings.Contains(l, "snooze item(s)") && !strings.HasPrefix(strings.TrimSpace(l), "-") {
			t.Errorf("unbound snooze shows a key: %q", l)
		}
	}
}

func TestSessionsViewUsesBindings(t *testing.T) {
	alive := func(n string) session.Info { return session.Info{Name: n, ItemKey: n, Created: time.Unix(100, 0)} }
	m := sessModel(t, alive("a"), alive("b"))
	cfg := *m.cfg
	cfg.Keymap = map[string]string{"M": "mark"}
	cfg.Action = map[string]config.Action{}
	m.cfg = &cfg
	press(m, "S", "M", "V")
	if len(m.sessMarks) != 2 {
		t.Errorf("%d sessions marked, want 2 (M bound to mark, V by default)", len(m.sessMarks))
	}
}

// TestFooterGrows checks that a footer too wide for the screen wraps onto more lines instead of losing hints, and that
// the screen still fills exactly the terminal's height.
func TestFooterGrows(t *testing.T) {
	tests := []struct {
		name  string
		keys  []string
		want  []string
		width int
		multi bool // the footer takes more than one line
	}{
		{name: "hint fits", width: 200, want: []string{"j move", "? help"}},
		{name: "hint wraps", width: 40, multi: true, want: []string{"j move", "l view", "V mark", "enter jump", "? help"}},
		{name: "which-key fits in columns", width: 200, keys: []string{" "}, multi: true, want: []string{"<leader> →", "i +3", "m +2", "t shell", "z snooze", "esc cancel"}},
		{name: "which-key narrow", width: 30, keys: []string{" "}, multi: true, want: []string{"<leader> →", "i +3", "m +2", "t shell", "z snooze"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newBackoffModel(t)
			m.Update(fetchedMsg{name: "p", items: mkItems("a", "b", "c")})
			m.width, m.height = tt.width, 20
			nav(m, tt.keys...)
			lines := m.footerLines()
			f := ansi.Strip(strings.Join(lines, "\n"))
			for _, want := range tt.want {
				if !strings.Contains(f, want) {
					t.Errorf("footer lacks %q:\n%s", want, f)
				}
			}
			if (len(lines) > 1) != tt.multi {
				t.Errorf("footer has %d lines, want more than one: %v\n%s", len(lines), tt.multi, f)
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > tt.width {
					t.Errorf("footer line is %d wide, screen %d: %q", w, tt.width, ansi.Strip(l))
				}
			}
			if got := strings.Count(m.View(), "\n") + 1; got != m.height {
				t.Errorf("screen has %d lines, want the terminal's %d", got, m.height)
			}
		})
	}
}
