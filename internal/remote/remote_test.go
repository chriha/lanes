package remote

import (
	"bufio"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sockPath is a short path for a socket: unix socket paths are limited to ~100 bytes, t.TempDir() can exceed it.
func sockPath(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "rm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "e.sock")
}

type recorder struct{ got []string }

func (r *recorder) handler() Handler {
	return Handler{
		Copy:   func(s string) error { r.got = append(r.got, "copy:"+s); return nil },
		Open:   func(s string) error { r.got = append(r.got, "open:"+s); return nil },
		Notify: func(t, b string) error { r.got = append(r.got, "notify:"+t+"|"+b); return nil },
	}
}

func serve(t *testing.T, h Handler) *Client {
	t.Helper()
	p := sockPath(t)
	l, err := Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = Serve(l, h); close(done) }()
	t.Cleanup(func() { _ = l.Close(); <-done })
	return &Client{Path: p, Timeout: 2 * time.Second}
}

func TestEachMessageReachesTheHandler(t *testing.T) {
	r := &recorder{}
	c := serve(t, r.handler())
	if err := c.Copy("hello"); err != nil {
		t.Fatal(err)
	}
	if err := c.Open("https://example.com/a"); err != nil {
		t.Fatal(err)
	}
	if err := c.Notify("T", "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Ping(); err != nil {
		t.Fatal(err)
	}
	want := "copy:hello,open:https://example.com/a,notify:T|B"
	if got := strings.Join(r.got, ","); got != want {
		t.Errorf("handled %q, want %q", got, want)
	}
}

func TestHandlerErrorsAndRejections(t *testing.T) {
	r := &recorder{}
	h := r.handler()
	h.Copy = func(string) error { return errors.New("no tool") }
	h.Notify = nil
	c := serve(t, h)

	tests := []struct {
		name string
		do   func() error
		want string
	}{
		{"handler error", func() error { return c.Copy("x") }, "no tool"},
		{"unsupported kind handler", func() error { return c.Notify("a", "b") }, "not supported"},
		{"file url", func() error { return c.Open("file:///etc/passwd") }, "http(s)"},
		{"custom scheme", func() error { return c.Open("x-evil://a") }, "http(s)"},
		{"no host", func() error { return c.Open("https://") }, "http(s)"},
		{"option-like", func() error { return c.Open("--help") }, "http(s)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.do()
			var rej *RejectedError
			if !errors.As(got, &rej) || !strings.Contains(got.Error(), tt.want) {
				t.Fatalf("got %v, want a rejection containing %q", got, tt.want)
			}
			if errors.Is(got, ErrUnavailable) {
				t.Error("a rejection must not look like an unavailable socket")
			}
		})
	}
	for _, g := range r.got {
		if strings.HasPrefix(g, "open:") {
			t.Errorf("rejected URL reached the handler: %s", g)
		}
	}
}

func TestServeAnswersMalformedInput(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"not json", "garbage\n", `"ok":false`},
		{"unknown kind", `{"kind":"rm"}` + "\n", "unknown kind"},
		{"empty kind", `{}` + "\n", "unknown kind"},
		{"too long", strings.Repeat("a", MaxLine+10) + "\n", "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &recorder{}
			a, b := net.Pipe()
			defer func() { _ = a.Close() }()
			go handle(b, r.handler())
			go func() { _, _ = a.Write([]byte(tt.in)) }()
			line, err := bufio.NewReader(a).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(line, tt.want) {
				t.Errorf("reply %q, want it to contain %q", line, tt.want)
			}
			if len(r.got) != 0 {
				t.Errorf("handler ran: %v", r.got)
			}
		})
	}
}

func TestClientIsUnavailableWithoutAnAnsweringSocket(t *testing.T) {
	missing := &Client{Path: sockPath(t), Timeout: time.Second}

	// a socket that accepts and never answers
	p := sockPath(t)
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	slow := &Client{Path: p, Timeout: 100 * time.Millisecond}

	// a socket that answers garbage
	p2 := sockPath(t)
	l2, err := net.Listen("unix", p2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l2.Close() }()
	go func() {
		for {
			c, err := l2.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("not json\n"))
			_ = c.Close()
		}
	}()
	garbled := &Client{Path: p2, Timeout: time.Second}

	for name, c := range map[string]*Client{"missing": missing, "silent": slow, "garbled": garbled} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			err := c.Copy("x")
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("got %v, want ErrUnavailable", err)
			}
			if time.Since(start) > 3*time.Second {
				t.Error("took longer than its timeout")
			}
			if _, err := c.Ping(); !errors.Is(err, ErrUnavailable) {
				t.Errorf("ping: got %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestListenReplacesAStaleSocketAndLocksItDown(t *testing.T) {
	p := sockPath(t)
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close() // leaves the file behind, like an ungraceful disconnect
	if _, err := os.Stat(p); err != nil {
		t.Fatal("stale socket should exist: ", err)
	}
	l2, err := Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l2.Close() }()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v, want 0600", fi.Mode().Perm())
	}
}

func TestListenRefusesToReplaceAPlainFile(t *testing.T) {
	p := sockPath(t)
	if err := os.WriteFile(p, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(p); err == nil {
		t.Fatal("Listen replaced a regular file")
	}
	if b, _ := os.ReadFile(p); string(b) != "keep" {
		t.Errorf("file changed: %q", b)
	}
}

func TestListenCreatesTheDirPrivate(t *testing.T) {
	d, err := os.MkdirTemp("", "rm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	l, err := Listen(filepath.Join(d, "sub", "e.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	fi, err := os.Stat(filepath.Join(d, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", fi.Mode().Perm())
	}
}

func TestCheckURL(t *testing.T) {
	tests := []struct {
		raw string
		ok  bool
	}{
		{"https://example.com", true},
		{"HTTP://example.com/a?b=c", true},
		{"file:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"https://", false},
		{"", false},
		{"-a", false},
		{"https://exa mple.com/\n", false},
	}
	for _, tt := range tests {
		if got := CheckURL(tt.raw) == nil; got != tt.ok {
			t.Errorf("CheckURL(%q) ok=%v, want %v", tt.raw, got, tt.ok)
		}
	}
}

func TestSocketPathIsFixedUnderTheStateRoot(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/s")
	if got, want := SocketPath(), "/s/lanes/effects.sock"; got != want {
		t.Errorf("SocketPath() = %q, want %q", got, want)
	}
}

func TestListenRefusesToTakeOverALiveSocket(t *testing.T) {
	c := serve(t, Handler{})
	if _, err := Listen(c.Path); err == nil {
		t.Fatal("Listen replaced a socket another process is serving")
	}
	if _, err := c.Ping(); err != nil {
		t.Errorf("the live socket stopped answering: %v", err)
	}
}
