// Package remote carries the effects only the user's own machine can do (clipboard, browser, notifications) from
// a lanes running on a server back to the laptop, over a unix socket that ssh forwards. Messages are JSON lines:
// one request, one reply per connection.
package remote

import (
	"errors"
	"net"
	"time"
)

// Message kinds.
const (
	KindCopy   = "copy"
	KindOpen   = "open"
	KindNotify = "notify"
	KindPing   = "ping"
)

// MaxLine bounds one request line.
const MaxLine = 1 << 20

// handle answers one request on conn and closes it.
func handle(conn net.Conn, h Handler) { _ = conn.Close() }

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
func CheckURL(raw string) error { return nil }

// SocketPath is the fixed place of the forwarded socket on the host, shared by every project.
func SocketPath() string { return "" }

// Listen creates the socket at path (parent dir 0700, socket 0600), replacing a stale one.
func Listen(path string) (net.Listener, error) { return nil, errors.New("not implemented") }

// Serve answers connections on l until it is closed.
func Serve(l net.Listener, h Handler) error { return errors.New("not implemented") }

// Client talks to the socket at Path; each call is bounded by Timeout.
type Client struct {
	Path    string
	Timeout time.Duration
}

func NewClient(path string) *Client { return &Client{Path: path} }

func (c *Client) Copy(text string) error          { return errors.New("not implemented") }
func (c *Client) Open(url string) error           { return errors.New("not implemented") }
func (c *Client) Notify(title, body string) error { return errors.New("not implemented") }
func (c *Client) Ping() (time.Duration, error)    { return 0, errors.New("not implemented") }
