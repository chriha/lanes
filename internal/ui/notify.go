package ui

import (
	"io"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// notify raises a notification: an escape sequence to the local terminal over SSH, else a desktop
// notification. A write failure becomes an error notice.
func (m *Model) notify(title, body string) {
	out := m.notifyTo
	if out == nil {
		out = m.termOut()
	}
	sent, err := notifyRemote(m.env, out, title, body)
	switch {
	case err != nil:
		m.say(lvErr, "notify: "+err.Error())
	case !sent:
		notify(title, body)
	}
}

// notifyRemote writes the notification as an escape sequence to w (stdout when nil) when env describes an SSH
// login, and reports whether it did; without SSH it writes nothing.
func notifyRemote(env func(string) string, w io.Writer, title, body string) (bool, error) {
	if !OverSSH(env) {
		return false, nil
	}
	if w == nil {
		w = os.Stdout
	}
	_, err := w.Write([]byte(oscNotify(title, body, env("TMUX") != ""))) // not io.WriteString: SyncOut embeds a file whose WriteString would skip the lock
	return true, err
}

// notify raises a desktop notification; best effort, never blocks the UI.
func notify(title, body string) {
	switch runtime.GOOS {
	case "darwin":
		esc := func(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }
		_ = exec.Command("osascript", "-e",
			`display notification "`+esc(body)+`" with title "`+esc(title)+`"`).Start()
	default:
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(p, title, body).Start()
		}
	}
}

// openItemURL opens an item's URL with m.open (the system opener when unset), but only if it is an
// http(s) URL with a host: provider data must not reach the opener as file:, custom schemes or options.
func (m *Model) openItemURL(raw string) {
	u, err := url.Parse(raw)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Host == "" {
		m.say(lvWarn, "not opened: only http(s) URLs can be opened")
		return
	}
	if m.open == nil && OverSSH(m.env) {
		if err := m.copy(raw); err != nil {
			m.say(lvErr, "copy: "+err.Error())
			return
		}
		m.say(lvInfo, "no browser on this host: URL copied")
		return
	}
	open := m.open
	if open == nil {
		open = openURL
	}
	if err := open(raw); err != nil {
		m.say(lvErr, "open failed: "+err.Error())
	}
}

// openURL opens a URL in the default browser.
func openURL(u string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.Command(opener, u).Start()
}
