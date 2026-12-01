package ui

import (
	"errors"
	"os"
	"os/exec"

	"github.com/chriha/lanes/internal/remote"
)

// WithRemoteEffects sends copy, open and notify to the laptop socket at path while that file exists; without it
// they happen here as always.
func WithRemoteEffects(path string) Option {
	return func(m *Model) { m.sockPath = path }
}

var errNoClipboard = errors.New("no clipboard tool on this machine")

// noOSC refuses the OSC 52 fallback: a laptop that cannot reach its clipboard says so instead of writing into the
// listener's terminal.
type noOSC struct{}

func (noOSC) Write([]byte) (int, error) { return 0, errNoClipboard }

// LaptopHandler does what the remote lanes asks for on this machine: the system clipboard and opener, a desktop
// notification.
func LaptopHandler() remote.Handler {
	return remote.Handler{
		Copy:   func(text string) error { return copyText(goosName, false, exec.LookPath, runClipTool, noOSC{}, text) },
		Open:   openURL,
		Notify: func(title, body string) error { notify(title, body); return nil },
	}
}

// remoteEffects asks the laptop first and falls back to local when the socket does not answer. A laptop that
// answers "no" is reported, not retried here.
type remoteEffects struct {
	c     *remote.Client
	local effects
}

func (r remoteEffects) Copy(text string) error {
	return fallback(r.c.Copy(text), func() error { return r.local.Copy(text) })
}

func (r remoteEffects) Open(url string) error {
	return fallback(r.c.Open(url), func() error { return r.local.Open(url) })
}

func (r remoteEffects) Notify(title, body string) error {
	return fallback(r.c.Notify(title, body), func() error { return r.local.Notify(title, body) })
}

func fallback(err error, local func() error) error {
	if errors.Is(err, remote.ErrUnavailable) {
		return local()
	}
	return err
}

// socketUp reports whether the laptop socket file exists.
func (m *Model) socketUp() bool {
	if m.sockPath == "" {
		return false
	}
	_, err := os.Stat(m.sockPath)
	return err == nil
}
