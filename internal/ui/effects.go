package ui

import (
	"errors"
	"fmt"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"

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

// effects is the model's implementation of the effects on this machine, or the one installed in m.fx.
func (m *Model) effects() effects {
	if m.fx != nil {
		return m.fx
	}
	var local effects = localEffects{m}
	if m.localFx != nil {
		local = m.localFx
	}
	return local
}

type fxKind int

const (
	fxCopy fxKind = iota
	fxOpen
	fxNotify
)

// pendingFx is one effect to carry out: a and b are its arguments (text; url; title and body), the rest is what the
// copy notice says.
type pendingFx struct {
	kind  fxKind
	a, b  string
	first string
	n     int
	noun  string
}

// effectDone is the laptop's answer to a pendingFx sent from a tea.Cmd.
type effectDone struct {
	fx  pendingFx
	err error
}

// do carries out fx. With the laptop socket up (and no m.fx override) only the remote call is returned as a Cmd, so
// a socket that never answers cannot block Update; its effectDone sets the notice or falls back to local. Otherwise
// it happens here and now and the Cmd is nil.
func (m *Model) do(fx pendingFx) tea.Cmd {
	if m.fx != nil || !m.socketUp() {
		m.runLocal(fx)
		return nil
	}
	c := remote.NewClient(m.sockPath) // plain values only: the Cmd runs off the Update goroutine
	return func() tea.Msg {
		var err error
		switch fx.kind {
		case fxCopy:
			err = c.Copy(fx.a)
		case fxOpen:
			err = c.Open(fx.a)
		default:
			err = c.Notify(fx.a, fx.b)
		}
		return effectDone{fx, err}
	}
}

// onEffectDone handles the laptop's answer: no answer at all runs the effect here, anything else is the result.
func (m *Model) onEffectDone(d effectDone) {
	if errors.Is(d.err, remote.ErrUnavailable) {
		m.runLocal(d.fx)
		return
	}
	m.report(d.fx, d.err)
}

// runLocal carries out fx on this machine (or through m.fx) and reports it.
func (m *Model) runLocal(fx pendingFx) {
	var err error
	switch fx.kind {
	case fxCopy:
		err = m.effects().Copy(fx.a)
	case fxOpen:
		err = m.effects().Open(fx.a)
	default:
		err = m.effects().Notify(fx.a, fx.b)
	}
	m.report(fx, err)
}

// report turns the outcome of fx into notices. An open with no browser on this host copies the URL instead.
func (m *Model) report(fx pendingFx, err error) {
	switch fx.kind {
	case fxCopy:
		if err != nil {
			m.say(lvErr, "copy: "+err.Error())
			return
		}
		m.say(lvInfo, "copied "+fx.first)
		if fx.n > 1 {
			m.say(lvInfo, fmt.Sprintf("copied %d %s", fx.n, fx.noun))
		}
	case fxOpen:
		if errors.Is(err, errNoBrowser) {
			if err := m.copy(fx.a); err != nil {
				m.say(lvErr, "copy: "+err.Error())
				return
			}
			m.say(lvInfo, "no browser on this host: URL copied")
			return
		}
		if err != nil {
			m.say(lvErr, "open failed: "+err.Error())
		}
	default:
		if err != nil {
			m.say(lvErr, "notify: "+err.Error())
		}
	}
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
