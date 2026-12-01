package ui

import (
	"io"
	"os"
	"strings"
)

// OverSSH reports whether getenv describes an SSH login: lanes runs on a server, so the clipboard, the browser
// and the notifications that count are the local terminal's.
func OverSSH(getenv func(string) string) bool {
	return getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != ""
}

// env reads an environment variable: the m.getenv hook in tests, else the process environment.
func (m *Model) env(key string) string {
	if m.getenv != nil {
		return m.getenv(key)
	}
	return os.Getenv(key)
}

// termOut is where escape sequences for the terminal go: the program's output under its lock, so a sequence never
// lands inside a frame, else stdout.
func (m *Model) termOut() io.Writer {
	if m.syncOut != nil {
		return m.syncOut
	}
	return os.Stdout
}

// oscClean strips what could end or alter an escape sequence from provider-supplied text: control characters
// (BEL, ESC, newlines, C1) and the ';' that separates the fields.
func oscClean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == ';' {
			return -1
		}
		return r
	}, s)
}

// oscNotify is the escape sequence that raises a notification in the local terminal: OSC 777 (kitty-style
// terminals, VTE) followed by OSC 9 (iTerm2, Windows Terminal), wrapped for tmux's passthrough when inTmux.
func oscNotify(title, body string, inTmux bool) string {
	title, body = oscClean(title), oscClean(body)
	seq := "\x1b]777;notify;" + title + ";" + body + "\a" + "\x1b]9;" + title + ": " + body + "\a"
	if inTmux {
		return tmuxPassthrough(seq)
	}
	return seq
}

// tmuxPassthrough wraps seq in tmux's DCS passthrough, doubling its ESC bytes; tmux forwards it to the outer
// terminal when allow-passthrough is on.
func tmuxPassthrough(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}
