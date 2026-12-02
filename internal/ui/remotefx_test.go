package ui

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/chriha/lanes/internal/remote"
	"github.com/chriha/lanes/internal/session"
)

func shortSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "e.sock")
}

// laptop serves h on a fresh socket and returns its path.
func laptop(t *testing.T, h remote.Handler) string {
	t.Helper()
	p := shortSock(t)
	l, err := remote.Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = remote.Serve(l, h); close(done) }()
	t.Cleanup(func() { _ = l.Close(); <-done })
	return p
}

// remoteModel is a model that sends its effects to the laptop socket p; local is what it runs itself.
func remoteModel(t *testing.T, p string, local *fakeEffects) *Model {
	t.Helper()
	m, _ := busyModel(t)
	m.fx = nil
	WithRemoteEffects(p)(m)
	m.localFx = local
	for i := range m.data["p"] {
		m.data["p"][i].URL = "https://example.com/x"
	}
	m.rebuild()
	return m
}

// effectsDone returns the effectDone messages among msgs.
func effectsDone(msgs []tea.Msg) []effectDone {
	var out []effectDone
	for _, msg := range msgs {
		if d, ok := msg.(effectDone); ok {
			out = append(out, d)
		}
	}
	return out
}

func TestRemoteEffectsUseTheLaptopWhenItAnswers(t *testing.T) {
	var got []string
	p := laptop(t, remote.Handler{
		Copy:   func(s string) error { got = append(got, "copy:"+s); return nil },
		Open:   func(s string) error { got = append(got, "open:"+s); return nil },
		Notify: func(a, b string) error { got = append(got, "notify:"+a+"|"+b); return nil },
	})
	local := &fakeEffects{}
	m := remoteModel(t, p, local)
	m.notice = ""

	for _, cmd := range []tea.Cmd{m.copyOut("c", "c", 1, "IDs"), m.openItemURL("https://example.com/x"), m.notify("T", "B")} {
		if cmd == nil {
			t.Fatal("a remote effect returned no cmd")
		}
		for _, d := range effectsDone(runAll(cmd)) {
			m.Update(d)
		}
	}

	if want := "copy:c,open:https://example.com/x,notify:T|B"; strings.Join(got, ",") != want {
		t.Errorf("laptop got %q, want %q", got, want)
	}
	if len(local.copied)+len(local.opened)+len(local.notified) != 0 {
		t.Errorf("local effects ran too: %+v", local)
	}
	if !strings.Contains(m.notice, "copied c") {
		t.Errorf("notice %q, want the copy confirmed once it happened", m.notice)
	}
}

func TestRemoteEffectsDoNotBlockTheUIWhenTheLaptopNeverAnswers(t *testing.T) {
	p := shortSock(t)
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c) // accepted, never answered
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
		for _, c := range conns {
			_ = c.Close()
		}
	})

	live := working("fix~1")
	dead := live
	dead.Dead = true
	tests := []struct {
		name string
		do   func(m *Model) tea.Cmd
	}{
		{"copy", func(m *Model) tea.Cmd { _, c := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}); return c }},
		{"open", func(m *Model) tea.Cmd { _, c := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")}); return c }},
		{"notify", func(m *Model) tea.Cmd {
			m.cfg.Settings.NoNotify = false
			m.sessions = []session.Info{live}
			return m.onSessions(sessionsMsg{infos: []session.Info{dead}})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := remoteModel(t, p, &fakeEffects{})
			start := time.Now()
			cmd := tt.do(m) // not run: it would wait for the client's timeout
			if d := time.Since(start); d > 200*time.Millisecond {
				t.Errorf("Update took %v with a laptop that never answers", d)
			}
			if cmd == nil {
				t.Error("no cmd: the remote call was not handed off")
			}
		})
	}
}

func TestEffectDoneReportsTheOutcome(t *testing.T) {
	tests := []struct {
		name       string
		fx         pendingFx
		err        error
		local      *fakeEffects
		wantNote   string
		wantCopied int
		wantOpened int
		wantNotif  int
	}{
		{"copy ok", pendingFx{kind: fxCopy, a: "x", first: "x", n: 1}, nil, &fakeEffects{}, "copied x", 0, 0, 0},
		{"several copied", pendingFx{kind: fxCopy, a: "x y", first: "x", n: 2, noun: "IDs"}, nil, &fakeEffects{}, "copied 2 IDs", 0, 0, 0},
		{"open ok", pendingFx{kind: fxOpen, a: "https://example.com"}, nil, &fakeEffects{}, "", 0, 0, 0},
		{"laptop rejects", pendingFx{kind: fxCopy, a: "x", first: "x", n: 1}, &remote.RejectedError{}, &fakeEffects{}, "copy:", 0, 0, 0},
		{"open rejected", pendingFx{kind: fxOpen, a: "https://example.com"}, &remote.RejectedError{}, &fakeEffects{}, "open failed:", 0, 0, 0},
		{"notify rejected", pendingFx{kind: fxNotify, a: "T", b: "B"}, &remote.RejectedError{}, &fakeEffects{}, "notify:", 0, 0, 0},
		{"copy unavailable runs local", pendingFx{kind: fxCopy, a: "x", first: "x", n: 1}, remote.ErrUnavailable, &fakeEffects{}, "copied x", 1, 0, 0},
		{"notify unavailable runs local", pendingFx{kind: fxNotify, a: "T", b: "B"}, remote.ErrUnavailable, &fakeEffects{}, "", 0, 0, 1},
		{"open unavailable runs local", pendingFx{kind: fxOpen, a: "https://example.com"}, remote.ErrUnavailable, &fakeEffects{}, "", 0, 1, 0},
		{"unavailable local error", pendingFx{kind: fxCopy, a: "x", first: "x", n: 1}, remote.ErrUnavailable, &fakeEffects{copyErr: errors.New("boom")}, "copy: boom", 1, 0, 0},
		{"unavailable and no browser copies the URL", pendingFx{kind: fxOpen, a: "https://example.com"}, remote.ErrUnavailable, &fakeEffects{openErr: errNoBrowser}, "no browser on this host: URL copied", 1, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := remoteModel(t, shortSock(t), tt.local)
			m.notice = ""
			m.Update(effectDone{fx: tt.fx, err: tt.err})
			if tt.wantNote == "" && m.notice != "" {
				t.Errorf("notice %q, want none", m.notice)
			}
			if !strings.Contains(m.notice, tt.wantNote) {
				t.Errorf("notice %q, want %q", m.notice, tt.wantNote)
			}
			if len(tt.local.copied) != tt.wantCopied || len(tt.local.opened) != tt.wantOpened || len(tt.local.notified) != tt.wantNotif {
				t.Errorf("local got copy %v open %v notify %v", tt.local.copied, tt.local.opened, tt.local.notified)
			}
		})
	}
}

func TestEffectsStaySynchronousWithoutTheLaptop(t *testing.T) {
	tests := []struct {
		name string
		sock func(t *testing.T) string
	}{
		{"no socket configured", func(*testing.T) string { return "" }},
		{"socket file missing", shortSock},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := &fakeEffects{}
			m := remoteModel(t, tt.sock(t), local)
			for _, cmd := range []tea.Cmd{m.copyOut("c", "c", 1, "IDs"), m.openItemURL("https://example.com/x"), m.notify("T", "B")} {
				if cmd != nil {
					t.Error("got a cmd, want the effect done in place")
				}
			}
			if len(local.copied) != 1 || len(local.opened) != 1 || len(local.notified) != 1 {
				t.Errorf("local got copy %v open %v notify %v", local.copied, local.opened, local.notified)
			}
		})
	}
}

func TestEachFinishingSessionNotifiesTheLaptop(t *testing.T) {
	var mu sync.Mutex
	var got []string
	p := laptop(t, remote.Handler{Notify: func(a, b string) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, a)
		return nil
	}})
	a, b := working("fix~1"), working("fix~2")
	m := remoteModel(t, p, &fakeEffects{})
	m.cfg.Settings.NoNotify = false
	m.sessions = []session.Info{a, b}
	a.Dead, b.Dead = true, true
	msgs := runAll(m.onSessions(sessionsMsg{infos: []session.Info{a, b}}))
	if n := len(effectsDone(msgs)); n != 2 {
		t.Errorf("%d notifications sent, want 2", n)
	}
	if len(got) != 2 {
		t.Errorf("laptop got %q, want two notifications", got)
	}
}

func TestLaptopHandlerChecksURLsBeforeOpening(t *testing.T) {
	p := laptop(t, LaptopHandler())
	c := &remote.Client{Path: p, Timeout: time.Second}
	if err := c.Open("file:///etc/passwd"); err == nil {
		t.Error("opened a file: URL")
	}
}
