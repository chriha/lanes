package ui

import (
	"errors"
	"os/exec"

	"github.com/chriha/lanes/internal/remote"
)

// errNoBrowser is what Open reports when the host cannot show a page itself (an SSH login without an opener).
var errNoBrowser = errors.New("no browser on this host")

// effects carries out what only the user's own machine can do: the clipboard, the browser and desktop
// notifications. The model asks; an implementation decides where it happens (here, or a laptop on the other end
// of an SSH link). Open takes URLs the model has already checked to be http(s).
type effects interface {
	Copy(text string) error
	Open(url string) error // errNoBrowser: nothing to open it with, the caller falls back
	Notify(title, body string) error
}

// localEffects does everything on this machine: the system clipboard and opener, a desktop notification, and the
// terminal escape sequences over SSH. The hooks are the model's test seams.
type localEffects struct {
	m *Model
}

// effects is the model's implementation of the effects, local unless one was installed in m.fx.
func (m *Model) effects() effects {
	if m.fx != nil {
		return m.fx
	}
	var local effects = localEffects{m}
	if m.localFx != nil {
		local = m.localFx
	}
	if m.socketUp() {
		return remoteEffects{remote.NewClient(m.sockPath), local}
	}
	return local
}

func (e localEffects) Copy(text string) error {
	m := e.m
	if m.clip != nil {
		return m.clip(text)
	}
	return copyText(goosName, OverSSH(m.env), exec.LookPath, runClipTool, m.termOut(), text)
}

func (e localEffects) Open(url string) error {
	m := e.m
	if m.open == nil && OverSSH(m.env) {
		return errNoBrowser
	}
	open := m.open
	if open == nil {
		open = openURL
	}
	return open(url)
}

func (e localEffects) Notify(title, body string) error {
	m := e.m
	out := m.notifyTo
	if out == nil {
		out = m.termOut()
	}
	sent, err := notifyRemote(m.env, out, title, body)
	if err == nil && !sent {
		notify(title, body)
	}
	return err
}
