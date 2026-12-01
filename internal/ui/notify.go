package ui

import (
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// notify raises a notification through the effects. A failure becomes an error notice.
func (m *Model) notify(title, body string) {
	if err := m.effects().Notify(title, body); err != nil {
		m.say(lvErr, "notify: "+err.Error())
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
		_, _ = startReaped(exec.Command("osascript", "-e",
			`display notification "`+esc(body)+`" with title "`+esc(title)+`"`))
	default:
		if p, err := exec.LookPath("notify-send"); err == nil {
			_, _ = startReaped(exec.Command(p, title, body))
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
	err = m.effects().Open(raw)
	if errors.Is(err, errNoBrowser) {
		if err := m.copy(raw); err != nil {
			m.say(lvErr, "copy: "+err.Error())
			return
		}
		m.say(lvInfo, "no browser on this host: URL copied")
		return
	}
	if err != nil {
		m.say(lvErr, "open failed: "+err.Error())
	}
}

// openURL opens a URL in the default browser.
func openURL(u string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	_, err := startReaped(exec.Command(opener, u))
	return err
}

// startReaped starts cmd and waits for it in the background so the finished child does not stay a zombie. The
// returned channel closes once the child has been reaped; callers that do not care may ignore it.
func startReaped(cmd *exec.Cmd) (<-chan struct{}, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait() // only reaps: the exit status of a best-effort helper is not reported
	}()
	return done, nil
}
