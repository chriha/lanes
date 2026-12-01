// Package remote carries the effects only the user's own machine can do (clipboard, browser, notifications) from
// a lanes running on a server back to the laptop, over a unix socket that ssh forwards. Messages are JSON lines:
// one request, one reply per connection.
package remote

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chriha/lanes/internal/app"
)

// MaxLine bounds one request or reply line.
const MaxLine = 1 << 20

// Message kinds.
const (
	KindCopy   = "copy"
	KindOpen   = "open"
	KindNotify = "notify"
	KindPing   = "ping"
)

// Message is one request.
type Message struct {
	Kind  string `json:"kind"`
	Text  string `json:"text,omitempty"`  // copy
	URL   string `json:"url,omitempty"`   // open
	Title string `json:"title,omitempty"` // notify
	Body  string `json:"body,omitempty"`  // notify
}

// Reply answers a Message.
type Reply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Handler does the work of each kind on the laptop; a nil func answers "not supported".
type Handler struct {
	Copy   func(text string) error
	Open   func(url string) error
	Notify func(title, body string) error
}

// ErrUnavailable means the socket did not answer (missing, refused, too slow, garbled): the caller falls back to
// its own behaviour.
var ErrUnavailable = errors.New("effects socket unavailable")

// RejectedError is a reply from the laptop saying it did not do it.
type RejectedError struct{ Msg string }

func (e *RejectedError) Error() string { return e.Msg }

// CheckURL reports whether raw is an http(s) URL with a host, the only kind that may reach a browser.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Host == "" {
		return errors.New("only http(s) URLs can be opened")
	}
	return nil
}

// SocketPath is the fixed place of the forwarded socket on the host, shared by every project.
func SocketPath() string { return filepath.Join(app.StateRoot(), "effects.sock") }

// Listen creates the socket at path (parent dir 0700, socket 0600), replacing a stale socket but not one that
// still answers. Anything else at
// path is left alone and reported.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), app.DirMode); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%s is already served by another process", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, app.FileMode); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// Serve answers connections on l until it is closed.
func Serve(l net.Listener, h Handler) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go handle(c, h)
	}
}

const serveTimeout = 5 * time.Second

// handle answers one request on conn and closes it.
func handle(conn net.Conn, h Handler) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(serveTimeout))
	line, err := readLine(conn)
	if err != nil {
		reply(conn, err)
		return
	}
	var msg Message
	if err := json.Unmarshal(line, &msg); err != nil {
		reply(conn, fmt.Errorf("bad request: %v", err))
		return
	}
	reply(conn, dispatch(msg, h))
}

func dispatch(msg Message, h Handler) error {
	switch msg.Kind {
	case KindPing:
		return nil
	case KindCopy:
		if h.Copy == nil {
			return errNotSupported
		}
		return h.Copy(msg.Text)
	case KindOpen:
		if err := CheckURL(msg.URL); err != nil {
			return err
		}
		if h.Open == nil {
			return errNotSupported
		}
		return h.Open(msg.URL)
	case KindNotify:
		if h.Notify == nil {
			return errNotSupported
		}
		return h.Notify(msg.Title, msg.Body)
	}
	return fmt.Errorf("unknown kind %q", msg.Kind)
}

var errNotSupported = errors.New("not supported")

func reply(w io.Writer, err error) {
	r := Reply{OK: err == nil}
	if err != nil {
		r.Error = err.Error()
	}
	b, _ := json.Marshal(r) // a struct of a bool and a string cannot fail
	_, _ = w.Write(append(b, '\n'))
}

// readLine reads one newline-terminated line of at most MaxLine bytes.
func readLine(r io.Reader) ([]byte, error) {
	line, err := bufio.NewReader(io.LimitReader(r, MaxLine+1)).ReadBytes('\n')
	if len(line) > MaxLine {
		return nil, errors.New("request too long")
	}
	if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
		return nil, err
	}
	return line, nil
}

// Client talks to the socket at Path; each call is bounded by Timeout (2s when zero).
type Client struct {
	Path    string
	Timeout time.Duration
}

func NewClient(path string) *Client { return &Client{Path: path} }

func (c *Client) Copy(text string) error { return c.call(Message{Kind: KindCopy, Text: text}) }
func (c *Client) Open(url string) error  { return c.call(Message{Kind: KindOpen, URL: url}) }
func (c *Client) Notify(title, body string) error {
	return c.call(Message{Kind: KindNotify, Title: title, Body: body})
}

// Ping returns the round-trip time of an empty request.
func (c *Client) Ping() (time.Duration, error) {
	start := time.Now()
	err := c.call(Message{Kind: KindPing})
	return time.Since(start), err
}

// call sends msg and reads the reply: ErrUnavailable when the socket did not answer properly, *RejectedError
// when the laptop answered that it did not do it.
func (c *Client) call(msg Message) error {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.DialTimeout("unix", c.Path, timeout)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	line, err := readLine(conn)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var r Reply
	if err := json.Unmarshal(line, &r); err != nil {
		return fmt.Errorf("%w: bad reply: %v", ErrUnavailable, err)
	}
	if !r.OK {
		return &RejectedError{Msg: r.Error}
	}
	return nil
}
