package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chriha/lanes/internal/remote"
)

// How often the connected lanes pings the laptop, and the round trips from which the header warns.
const (
	pingEvery   = 5 * time.Second
	latencyWarn = 150 * time.Millisecond
	latencyBad  = 400 * time.Millisecond
)

// pingMsg is the result of a ping over the laptop socket.
type pingMsg struct {
	d   time.Duration
	err error
}

// link is what the model knows of the connection to the laptop.
type link struct {
	host     string // the host `lanes connect` was started for; empty: not connected
	d        time.Duration
	answered bool      // a ping has come back
	down     bool      // the last ping failed
	last     time.Time // when the last ping started
	inflight bool
}

// WithRemoteHost marks this lanes as driven from a laptop through `lanes connect` for host, which shows the
// latency in the header. Without a host nothing is pinged or shown.
func WithRemoteHost(host string) Option {
	return func(m *Model) { m.link.host = host }
}

// latencyKind is the badge kind of a round trip: ok, warn or bad.
func latencyKind(d time.Duration) string {
	switch {
	case d >= latencyBad:
		return "bad"
	case d >= latencyWarn:
		return "warn"
	}
	return "ok"
}

// pingDue says whether the tick at now should ping the laptop: every pingEvery while focused, every blurredPoll
// otherwise, and never with a ping still in flight.
func (m *Model) pingDue(now time.Time) bool {
	if m.link.host == "" || m.link.inflight {
		return false
	}
	every := pingEvery
	if m.blurred {
		every = blurredPoll
	}
	return now.Sub(m.link.last) >= every-sessPollFast/2
}

// pollPing pings the laptop socket off the UI goroutine; the answer arrives as a pingMsg.
func (m *Model) pollPing(now time.Time) tea.Cmd {
	m.link.last, m.link.inflight = now, true
	c := remote.NewClient(m.sockPath)
	return func() tea.Msg {
		d, err := c.Ping()
		return pingMsg{d, err}
	}
}

func (m *Model) onPing(msg pingMsg) {
	m.link.inflight = false
	m.link.down = msg.err != nil
	if msg.err == nil {
		m.link.d, m.link.answered = msg.d, true
	}
}

// remoteBadge is the header's connection badge; empty for a plain lanes.
func (m *Model) remoteBadge() string {
	l := m.link
	if l.host == "" {
		return ""
	}
	text, kind := "⇄ "+l.host, "dim"
	switch {
	case l.down:
		text, kind = text+" ✗", "bad"
	case l.answered:
		text, kind = fmt.Sprintf("%s %dms", text, l.d.Milliseconds()), latencyKind(l.d)
	}
	return badgeStyle(kind).Render(text) + "   "
}
