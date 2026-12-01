package ui

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func envMap(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestOverSSH(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"neither", nil, false},
		{"SSH_CONNECTION", map[string]string{"SSH_CONNECTION": "10.0.0.1 1 10.0.0.2 22"}, true},
		{"SSH_TTY", map[string]string{"SSH_TTY": "/dev/pts/3"}, true},
		{"both", map[string]string{"SSH_CONNECTION": "x", "SSH_TTY": "y"}, true},
		{"empty values", map[string]string{"SSH_CONNECTION": "", "SSH_TTY": ""}, false},
		{"unrelated", map[string]string{"TMUX": "x"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := OverSSH(envMap(tt.env)); got != tt.want {
				t.Errorf("OverSSH = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOSCNotify(t *testing.T) {
	tests := []struct {
		name, title, body string
		tmux              bool
		want              string
	}{
		{"plain", "lanes: claude finished", "!12 fix it", false,
			"\x1b]777;notify;lanes: claude finished;!12 fix it\a\x1b]9;lanes: claude finished: !12 fix it\a"},
		{"tmux wraps and doubles ESC", "t", "b", true,
			"\x1bPtmux;\x1b\x1b]777;notify;t;b\a\x1b\x1b]9;t: b\a\x1b\\"},
		{"semicolons are dropped", "a;b", "c;d;e", false,
			"\x1b]777;notify;ab;cde\a\x1b]9;ab: cde\a"},
		{"BEL, ESC, newlines and C1 are dropped", "ti\atle\x1b[31m", "bo\ndy\r\x07\u009b\x7f!", false,
			"\x1b]777;notify;title[31m;body!\a\x1b]9;title[31m: body!\a"},
		{"an injected terminator cannot end the sequence early", "x\x1b\\\x1b]0;pwned\a", "", true,
			"\x1bPtmux;\x1b\x1b]777;notify;x\\]0pwned;\a\x1b\x1b]9;x\\]0pwned: \a\x1b\\"},
		{"unicode survives", "größe ✓", "日本語", false,
			"\x1b]777;notify;größe ✓;日本語\a\x1b]9;größe ✓: 日本語\a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := oscNotify(tt.title, tt.body, tt.tmux); got != tt.want {
				t.Errorf("oscNotify = %q, want %q", got, tt.want)
			}
		})
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestNotifyRemote(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		wantSent bool
		wantOut  string
	}{
		{"local writes nothing", map[string]string{"TMUX": "x"}, false, ""},
		{"ssh", map[string]string{"SSH_TTY": "/dev/pts/1"}, true, oscNotify("T", "B", false)},
		{"ssh in tmux", map[string]string{"SSH_CONNECTION": "x", "TMUX": "/tmp/tmux-1/default,1,0"}, true, oscNotify("T", "B", true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sent, err := notifyRemote(envMap(tt.env), &out, "T", "B")
			if err != nil || sent != tt.wantSent || out.String() != tt.wantOut {
				t.Errorf("sent=%v err=%v out=%q, want sent=%v out=%q", sent, err, out.String(), tt.wantSent, tt.wantOut)
			}
		})
	}
	t.Run("write failure is returned", func(t *testing.T) {
		sent, err := notifyRemote(envMap(map[string]string{"SSH_TTY": "x"}), failWriter{}, "T", "B")
		if !sent || err == nil {
			t.Errorf("sent=%v err=%v, want sent and an error", sent, err)
		}
	})
}

func TestModelNotifyOverSSHWritesSequence(t *testing.T) {
	m, _ := busyModel(t)
	var out bytes.Buffer
	m.notifyTo = &out
	m.getenv = envMap(map[string]string{"SSH_CONNECTION": "x", "TMUX": "y"})
	m.notify("lanes: x finished", "item")
	if want := oscNotify("lanes: x finished", "item", true); out.String() != want {
		t.Errorf("wrote %q, want %q", out.String(), want)
	}
	m.notifyTo = failWriter{}
	m.notify("a", "b")
	if !strings.HasPrefix(m.notice, "notify: closed") {
		t.Errorf("notice %q, want the write error", m.notice)
	}
}

func TestOpenOverSSHCopiesTheURL(t *testing.T) {
	tests := []struct {
		name, url  string
		clipErr    error
		wantCopied []string
		wantNotice string
	}{
		{"https", "https://example.com/a?b=1", nil, []string{"https://example.com/a?b=1"}, "no browser on this host: URL copied"},
		{"the http(s) check still applies", "file:///etc/passwd", nil, nil, "not opened"},
		{"copy fails", "https://example.com", errors.New("closed"), []string{"https://example.com"}, "copy: closed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := busyModel(t)
			m.views[m.cur].items[0].URL = tt.url
			m.cursor = 0
			m.getenv = envMap(map[string]string{"SSH_CONNECTION": "x"})
			var copied []string
			m.clip = func(s string) error { copied = append(copied, s); return tt.clipErr }
			press(m, "o")
			if strings.Join(copied, "|") != strings.Join(tt.wantCopied, "|") {
				t.Errorf("copied %q, want %q", copied, tt.wantCopied)
			}
			if !strings.Contains(m.notice, tt.wantNotice) {
				t.Errorf("notice %q, want %q", m.notice, tt.wantNotice)
			}
		})
	}
}

func TestSSHSequencesGoThroughTheProgramOutput(t *testing.T) {
	m, _ := busyModel(t)
	var out bytes.Buffer
	m.syncOut = &SyncOut{dst: &out}
	m.getenv = envMap(map[string]string{"SSH_CONNECTION": "x"})
	m.notify("T", "B")
	if err := m.copy("hi"); err != nil {
		t.Fatal(err)
	}
	want := oscNotify("T", "B", false) + "\x1b]52;c;aGk=\a"
	if out.String() != want {
		t.Errorf("wrote %q, want %q", out.String(), want)
	}
}
