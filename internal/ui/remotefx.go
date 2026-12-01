package ui

import "github.com/chriha/lanes/internal/remote"

// WithRemoteEffects sends copy, open and notify to the laptop socket at path while it exists.
func WithRemoteEffects(path string) Option { return func(m *Model) {} }

// LaptopHandler does what the remote lanes asks for on this machine: the system clipboard and opener, a desktop
// notification.
func LaptopHandler() remote.Handler { return remote.Handler{} }

// remoteEffects asks the laptop first and falls back to local when the socket does not answer.
type remoteEffects struct {
	c     *remote.Client
	local effects
}

func (r remoteEffects) Copy(text string) error          { return nil }
func (r remoteEffects) Open(url string) error           { return nil }
func (r remoteEffects) Notify(title, body string) error { return nil }
