package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chriha/lanes/internal/remote"
)

func shortSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "e.sock")
}

// laptop serves h on a fresh socket and returns its path.
func laptop(t *testing.T, h remote.Handler) string {
	t.Helper()
	p := shortSock(t)
	l, err := remote.Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = remote.Serve(l, h); close(done) }()
	t.Cleanup(func() { _ = l.Close(); <-done })
	return p
}

func TestRemoteEffectsUseTheLaptopWhenItAnswers(t *testing.T) {
	var got []string
	p := laptop(t, remote.Handler{
		Copy:   func(s string) error { got = append(got, "copy:"+s); return nil },
		Open:   func(s string) error { got = append(got, "open:"+s); return nil },
		Notify: func(a, b string) error { got = append(got, "notify:"+a+"|"+b); return nil },
	})
	local := &fakeEffects{}
	m, _ := busyModel(t)
	m.fx = nil
	WithRemoteEffects(p)(m)
	m.localFx = local

	_ = m.copy("c")
	m.openItemURL("https://example.com/x")
	m.notify("T", "B")

	if want := "copy:c,open:https://example.com/x,notify:T|B"; strings.Join(got, ",") != want {
		t.Errorf("laptop got %q, want %q", got, want)
	}
	if len(local.copied)+len(local.opened)+len(local.notified) != 0 {
		t.Errorf("local effects ran too: %+v", local)
	}
}

func TestRemoteEffectsFallBackToLocal(t *testing.T) {
	tests := []struct {
		name string
		sock func(t *testing.T) string
	}{
		{"no socket configured", func(*testing.T) string { return "" }},
		{"socket file missing", shortSock},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := &fakeEffects{}
			m, _ := busyModel(t)
			m.fx = nil
			WithRemoteEffects(tt.sock(t))(m)
			m.localFx = local
			_ = m.copy("c")
			m.openItemURL("https://example.com/x")
			m.notify("T", "B")
			if len(local.copied) != 1 || len(local.opened) != 1 || len(local.notified) != 1 {
				t.Errorf("local got copy %v open %v notify %v", local.copied, local.opened, local.notified)
			}
		})
	}
}

func TestRemoteEffectsFallBackWhenTheSocketIsDead(t *testing.T) {
	p := laptop(t, remote.Handler{})
	// a dead socket: the file stays, nobody listens
	dead := shortSock(t)
	if err := os.Symlink(p, dead); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil { // dangling
		t.Fatal(err)
	}
	local := &fakeEffects{}
	r := remoteEffects{c: &remote.Client{Path: dead, Timeout: time.Second}, local: local}
	if err := r.Copy("x"); err != nil {
		t.Fatal(err)
	}
	if err := r.Open("https://example.com"); err != nil {
		t.Fatal(err)
	}
	if err := r.Notify("a", "b"); err != nil {
		t.Fatal(err)
	}
	if len(local.copied) != 1 || len(local.opened) != 1 || len(local.notified) != 1 {
		t.Errorf("local got copy %v open %v notify %v", local.copied, local.opened, local.notified)
	}
}

func TestRemoteEffectsReportALaptopFailureWithoutFallingBack(t *testing.T) {
	p := laptop(t, remote.Handler{Copy: func(string) error { return errors.New("no clipboard tool") }})
	local := &fakeEffects{}
	r := remoteEffects{c: &remote.Client{Path: p, Timeout: time.Second}, local: local}
	err := r.Copy("x")
	if err == nil || !strings.Contains(err.Error(), "no clipboard tool") {
		t.Errorf("got %v, want the laptop's error", err)
	}
	if len(local.copied) != 0 {
		t.Error("fell back to local after the laptop answered")
	}
}

func TestLaptopHandlerChecksURLsBeforeOpening(t *testing.T) {
	p := laptop(t, LaptopHandler())
	c := &remote.Client{Path: p, Timeout: time.Second}
	if err := c.Open("file:///etc/passwd"); err == nil {
		t.Error("opened a file: URL")
	}
}
