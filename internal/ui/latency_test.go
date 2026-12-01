package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/chriha/lanes/internal/remote"
)

func TestLatencyKind(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{0, "ok"},
		{149 * time.Millisecond, "ok"},
		{150 * time.Millisecond, "warn"},
		{399 * time.Millisecond, "warn"},
		{400 * time.Millisecond, "bad"},
		{3 * time.Second, "bad"},
	}
	for _, tt := range tests {
		if got := latencyKind(tt.d); got != tt.want {
			t.Errorf("latencyKind(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func connected(t *testing.T) *Model {
	t.Helper()
	m, _ := busyModel(t)
	WithRemoteHost("devbox")(m)
	return m
}

func TestRemoteBadge(t *testing.T) {
	tests := []struct {
		name string
		msgs []pingMsg
		want string
	}{
		{"before the first answer", nil, "⇄ devbox"},
		{"fast", []pingMsg{{d: 38 * time.Millisecond}}, "⇄ devbox 38ms"},
		{"slow", []pingMsg{{d: 250 * time.Millisecond}}, "⇄ devbox 250ms"},
		{"failing", []pingMsg{{d: time.Millisecond}, {err: remote.ErrUnavailable}}, "⇄ devbox ✗"},
		{"recovered", []pingMsg{{err: errors.New("x")}, {d: 12 * time.Millisecond}}, "⇄ devbox 12ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := connected(t)
			for _, msg := range tt.msgs {
				m.onPing(msg)
			}
			if got := ansi.Strip(m.remoteBadge()); strings.TrimSpace(got) != tt.want {
				t.Errorf("badge = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlainLanesShowsAndPingsNothing(t *testing.T) {
	m, _ := busyModel(t)
	if got := m.remoteBadge(); got != "" {
		t.Errorf("badge = %q, want none", got)
	}
	if m.pingDue(time.Now()) {
		t.Error("a plain lanes pings")
	}
	if strings.Contains(ansi.Strip(m.header()), "⇄") {
		t.Error("header shows the connection")
	}
}

func TestHeaderCarriesTheBadge(t *testing.T) {
	m := connected(t)
	m.width = 120
	m.onPing(pingMsg{d: 38 * time.Millisecond})
	if h := ansi.Strip(m.header()); !strings.Contains(h, "⇄ devbox 38ms") {
		t.Errorf("header = %q", h)
	}
}

func TestPingDue(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name  string
		setup func(m *Model)
		at    time.Duration // since the last ping started
		want  bool
	}{
		{"never pinged", func(m *Model) {}, 0, true},
		{"too soon", func(m *Model) { m.link.last = now }, 3 * time.Second, false},
		{"due", func(m *Model) { m.link.last = now }, 5 * time.Second, true},
		{"unfocused waits longer", func(m *Model) { m.link.last = now; m.blurred = true }, 6 * time.Second, false},
		{"unfocused due", func(m *Model) { m.link.last = now; m.blurred = true }, 10 * time.Second, true},
		{"one in flight", func(m *Model) { m.link.last = now; m.link.inflight = true }, time.Minute, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := connected(t)
			tt.setup(m)
			if got := m.pingDue(now.Add(tt.at)); got != tt.want {
				t.Errorf("pingDue = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPollPingMeasuresThroughTheSocket(t *testing.T) {
	m := connected(t)
	WithRemoteEffects(laptop(t, remote.Handler{}))(m)
	cmd := m.pollPing(time.Now())
	if cmd == nil {
		t.Fatal("no ping started")
	}
	if !m.link.inflight {
		t.Error("ping not marked in flight")
	}
	msg, ok := cmd().(pingMsg)
	if !ok || msg.err != nil {
		t.Fatalf("msg = %#v", msg)
	}
	m.onPing(msg)
	if m.link.inflight || m.link.down || !m.link.answered {
		t.Errorf("link = %+v", m.link)
	}
}

func TestPollPingReportsAMissingSocket(t *testing.T) {
	m := connected(t)
	WithRemoteEffects(shortSock(t))(m) // nothing listens
	msg := m.pollPing(time.Now())().(pingMsg)
	if !errors.Is(msg.err, remote.ErrUnavailable) {
		t.Fatalf("err = %v", msg.err)
	}
	m.onPing(msg)
	if !m.link.down {
		t.Error("link not down")
	}
}

func TestTickPingsOnlyWhenDue(t *testing.T) {
	m := connected(t)
	WithRemoteEffects(shortSock(t))(m)
	now := time.Now()
	if m.onTickPolls(now) == nil || !m.link.inflight {
		t.Fatal("first tick did not start a ping")
	}
	m.link.inflight = false
	m.onTickPolls(now.Add(time.Second))
	if m.link.inflight {
		t.Error("pinged again one second later")
	}
}
