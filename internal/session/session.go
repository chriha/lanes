// Package session runs actions in detached tmux sessions on a dedicated tmux server
// (tmux -L <app name>), so it never touches the user's own tmux.
package session

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/item"
	"github.com/chriha/lanes/internal/remote"
)

// Info is one tmux session started by an action. The session name encodes action and item: <action>~<item>.
type Info struct {
	Name    string
	Action  string
	ItemKey string // Key(item ID)
	Dead    bool
	Exit    int
	Created time.Time
	Claude  string    // working | asking | waiting | background, empty if the command does not report status
	Since   time.Time // when the hooks last updated Claude, zero when unknown
	PID     int       // the pane's process, 0 when unknown
}

var unsafe = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// Key is the tmux-safe form of an item ID.
func Key(itemID string) string { return unsafe.ReplaceAllString(itemID, "_") }

func Name(action, itemID string) string { return action + "~" + Key(itemID) }

type Manager struct {
	conf string
	// run executes tmux with args and returns stdout; on failure the returned bytes are tmux's stderr.
	// Tests replace it so no real tmux server is contacted.
	run func(args ...string) ([]byte, error)
	// ps lists every process as "pid ppid pgid" lines; signal sends sig to the process group pgid.
	// Tests replace both so no real process is looked up or signalled.
	ps     func() ([]byte, error)
	signal func(pgid int, sig syscall.Signal) error
}

func NewManager() (*Manager, error) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return nil, errors.New("tmux not found in PATH")
	}
	dir := app.StateDir()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), app.DirMode); err != nil {
		return nil, err
	}
	// exit-empty off keeps the server (and thus remain-on-exit) alive between sessions.
	conf := filepath.Join(dir, "tmux.conf")
	body := "set -g remain-on-exit on\nset -g exit-empty off\nset -g status-right ' detach: C-b d '\nset -g mouse on\n"
	if err := app.WriteFile(conf, []byte(body)); err != nil {
		return nil, err
	}
	m := &Manager{
		conf: conf,
		ps:   func() ([]byte, error) { return exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=").Output() },
		signal: func(pgid int, sig syscall.Signal) error {
			return syscall.Kill(-pgid, sig)
		},
	}
	m.run = func(args ...string) ([]byte, error) {
		out, err := m.tmux(args...).Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.Stderr, err
		}
		return out, err
	}
	return m, nil
}

func (m *Manager) tmux(args ...string) *exec.Cmd {
	return exec.Command("tmux", append([]string{"-L", app.Socket(), "-f", m.conf}, args...)...)
}

// List returns the sessions, newest first. No tmux server running means no sessions; any other failure of
// the listing is returned, so it is not mistaken for an empty list.
func (m *Manager) List() ([]Info, error) {
	return m.list()
}

func (m *Manager) list() ([]Info, error) {
	const sep = "\t"
	out, err := m.run("list-panes", "-a", "-F",
		strings.Join([]string{"#{session_name}", "#{pane_dead}", deadStatus, "#{session_created}", "#{pane_current_command}", "#{pane_pid}"}, sep))
	if err != nil {
		if noServer(out) {
			return nil, nil
		}
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return nil, fmt.Errorf("listing sessions: tmux: %s", msg)
		}
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	var infos []Info
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, sep)
		if len(f) != 6 {
			continue
		}
		action, key, ok := strings.Cut(f[0], "~")
		if !ok {
			continue
		}
		created, _ := strconv.ParseInt(f[3], 10, 64)
		exit := exitCode(f[2])
		in := Info{Name: f[0], Action: action, ItemKey: key, Dead: f[1] == "1", Exit: exit, Created: time.Unix(created, 0)}
		if pid, err := strconv.Atoi(f[5]); err == nil && pid > 0 {
			in.PID = pid
		}
		if !in.Dead && !isShell(f[4]) {
			in.Claude, in.Since = readState(in.Name)
		}
		infos = append(infos, in)
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Created.After(infos[j].Created) })
	return infos, nil
}

// deadStatus is a dead pane's exit status, or "sig<signal>" when a signal ended it (tmux leaves the status
// empty then).
const deadStatus = "#{?pane_dead_signal,sig#{pane_dead_signal},#{pane_dead_status}}"

// exitCode turns a deadStatus value into an exit code; a signal counts as 128+number, like a shell does.
func exitCode(s string) int {
	sig, ok := strings.CutPrefix(s, "sig")
	if !ok {
		n, _ := strconv.Atoi(s)
		return n
	}
	if n, err := strconv.Atoi(sig); err == nil {
		return 128 + n
	}
	// ponytail: the signals that end commands in practice; any other still reads as failed (128)
	nums := map[string]int{"hup": 1, "int": 2, "quit": 3, "abrt": 6, "kill": 9, "segv": 11, "pipe": 13, "term": 15}
	return 128 + nums[strings.ToLower(sig)]
}

// isShell reports whether cmd (a pane's current command) is a shell, i.e. nothing but a shell is left in the
// pane: the basename of $SHELL, sh, bash, zsh or fish.
func isShell(cmd string) bool {
	switch cmd {
	case "sh", "bash", "zsh", "fish", filepath.Base(os.Getenv("SHELL")):
		return true
	}
	return false
}

// Start launches command in the user's shell inside a new detached session.
func (m *Manager) Start(name, cwd, command string) error {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	_ = os.Remove(statePath(name))
	ForgetClaude(name) // a restart under the same name must not inherit the ended session's ids
	script := fmt.Sprintf("export LANES_SESSION=%s LANES_STATE_DIR=%s; %s", shq(name), shq(app.StateDir()), command)
	args := []string{"new-session", "-d", "-s", name, "-x", "220", "-y", "55"}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	args = append(args, "--", shell, "-ic", script)
	if out, err := m.run(args...); err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.HasPrefix(msg, "duplicate session") {
			return duplicateError{msg}
		}
		return fmt.Errorf("tmux: %s", msg)
	}
	return nil
}

// ErrRunning is returned by Launch when a live session of that name exists already; Launch leaves it alone.
var ErrRunning = errors.New("already running")

// Launch starts the session name. With restart (the caller saw it ended) a fresh listing first decides: an ended
// session is killed, one that is alive now is left alone (ErrRunning), one that is gone is not killed. When
// tmux still reports a session of that name at start (the caller decided on a stale listing), a fresh listing
// decides again: a dead session is killed and the start retried once, a live one is left alone and ErrRunning
// returned.
// A failed kill is part of the error only when the start fails too.
func (m *Manager) Launch(name, cwd, command string, restart bool) error {
	var killErr error
	if restart {
		infos, lerr := m.list()
		if lerr != nil { // state unknown: kill like before, the start settles a live session by its own check
			killErr = m.Kill(name)
		}
		for _, s := range infos {
			if s.Name != name {
				continue
			}
			if !s.Dead {
				return ErrRunning
			}
			killErr = m.Kill(name)
		}
	}
	err := m.Start(name, cwd, command)
	if dup := (duplicateError{}); errors.As(err, &dup) {
		infos, lerr := m.List()
		if lerr != nil {
			return withKillErr(fmt.Errorf("%w (%v)", err, lerr), killErr)
		}
		found := false
		for _, s := range infos {
			if s.Name != name {
				continue
			}
			if !s.Dead {
				return ErrRunning
			}
			found = true
		}
		if !found { // not listed: it may still run, so it is not killed
			return withKillErr(err, killErr)
		}
		killErr = m.Kill(name)
		err = m.Start(name, cwd, command)
	}
	return withKillErr(err, killErr)
}

// withKillErr adds the error of the kill before a start to the start's error; a start that succeeded is no error.
func withKillErr(startErr, killErr error) error {
	if startErr == nil || killErr == nil {
		return startErr
	}
	return fmt.Errorf("%w (killing the ended session: %v)", startErr, killErr)
}

// duplicateError is Start's error when tmux has a session of that name already.
type duplicateError struct{ msg string }

func (e duplicateError) Error() string { return "tmux: " + e.msg }

func (m *Manager) Kill(name string) error {
	_ = os.Remove(statePath(name))
	ForgetClaude(name)
	if out, err := m.run("kill-session", "-t", "="+name); err != nil {
		return fmt.Errorf("tmux: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// Interrupt stops the command running in the session and keeps the session (remain-on-exit), so its output
// and exit status stay: SIGTERM, or SIGKILL with force. The pane runs an interactive shell, which ignores
// SIGTERM, so the signal goes to the process group of each of its children (with job control each job leads
// its own group). Without children the pane runs the command itself and its own group is signalled.
// A dead pane is not signalled and reports signalled false; a process that is gone by the time it is
// signalled is not an error.
func (m *Manager) Interrupt(name string, force bool) (signalled bool, err error) {
	out, err := m.run("display-message", "-p", "-t", "="+name+":", "#{pane_dead} #{pane_pid}")
	if err != nil {
		return false, fmt.Errorf("tmux: %s", strings.TrimSpace(string(out)))
	}
	dead, pidStr, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if dead == "1" {
		return false, nil
	}
	pane, err := strconv.Atoi(pidStr)
	if err != nil || pane <= 1 {
		return false, fmt.Errorf("tmux: bad pane pid %q", pidStr)
	}
	ps, err := m.ps()
	if err != nil {
		return false, fmt.Errorf("ps: %w", err)
	}
	var groups []int
	for _, line := range strings.Split(string(ps), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != strconv.Itoa(pane) {
			continue
		}
		if g, err := strconv.Atoi(f[2]); err == nil && g > 1 && !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		groups = []int{pane}
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	var first error
	for _, g := range groups {
		if err := m.signal(g, sig); err != nil && !errors.Is(err, syscall.ESRCH) && first == nil {
			first = fmt.Errorf("signal %d: %w", g, err)
		}
	}
	return first == nil, first
}

// Peek returns the session's working directory and the last n lines of its pane, trailing blank lines left out.
func (m *Manager) Peek(name string, n int) (dir string, out []string, err error) {
	target := "=" + name + ":"
	b, err := m.run("display-message", "-p", "-t", target, "#{pane_current_path}")
	if err != nil {
		return "", nil, fmt.Errorf("tmux: %s", strings.TrimSpace(string(b)))
	}
	dir = strings.TrimSpace(string(b))
	b, err = m.run("capture-pane", "-p", "-t", target)
	if err != nil {
		return "", nil, fmt.Errorf("tmux: %s", strings.TrimSpace(string(b)))
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return dir, lines[max(0, len(lines)-n):], nil
}

// Prune kills the dead sessions of a fresh listing (with failedOnly, only those with a non-zero exit) and
// never touches running ones. A failing kill does not stop the others: it returns the number of sessions
// killed and the first error.
func (m *Manager) Prune(failedOnly bool) (int, error) {
	infos, err := m.List()
	if err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, s := range infos {
		if !s.Dead || (failedOnly && s.Exit == 0) {
			continue
		}
		if err := m.Kill(s.Name); err != nil {
			if first == nil {
				first = fmt.Errorf("killing %s: %w", s.Name, err)
			}
			continue
		}
		n++
	}
	return n, first
}

// VersionMismatch compares the installed tmux (the client lanes runs) with the version of the running lanes
// tmux server. After a tmux upgrade the server started by the old binary keeps running, and attaching to it
// with the new client fails at once (tmux 3.5a server, 3.8 client: "open terminal failed: not a terminal")
// while the other commands still work. No server running is no mismatch; tmux's "protocol version mismatch"
// error is one, with the server version unknown.
func (m *Manager) VersionMismatch() (client, server string, mismatch bool, err error) {
	out, err := m.run("-V")
	if err != nil {
		return "", "", false, fmt.Errorf("tmux -V: %s", strings.TrimSpace(string(out)))
	}
	client = strings.TrimPrefix(strings.TrimSpace(string(out)), "tmux ")
	out, err = m.run("display-message", "-p", "#{version}")
	if err != nil {
		return client, "", strings.Contains(string(out), "protocol version mismatch"), nil
	}
	server = strings.TrimSpace(string(out))
	return client, server, client != server, nil
}

// RestartServer kills the lanes tmux server, and with it every session, and forgets the sessions' hook
// state. The next Start starts a new server with the installed tmux. No server running is the wanted state
// already, not an error.
func (m *Manager) RestartServer() error {
	infos, err := m.List()
	if err != nil {
		return err
	}
	if out, err := m.run("kill-server"); err != nil && !noServer(out) {
		return fmt.Errorf("tmux: %s", strings.TrimSpace(string(out)))
	}
	var errs []error
	for _, s := range infos {
		if err := os.Remove(statePath(s.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		ForgetClaude(s.Name)
	}
	return errors.Join(errs...)
}

// noServer reports whether tmux's output says there is no server to talk to: none running, or its socket
// is gone.
func noServer(out []byte) bool {
	msg := string(out)
	return strings.Contains(msg, "no server running") ||
		(strings.Contains(msg, "error connecting to") && strings.Contains(msg, "No such file or directory"))
}

// JumpCmd returns a command that attaches to the session: in a popup when the user is inside tmux,
// otherwise a plain attach (the caller suspends the TUI around it). When lanes runs in the UI session of
// `lanes connect` it already lives in this tmux server, so the client is switched to the session instead of nesting
// an attach (popup is true: there is nothing to suspend around it).
func (m *Manager) JumpCmd(name string) (cmd *exec.Cmd, popup bool) {
	if Connected() {
		return m.tmux("switch-client", "-t", "="+name), true
	}
	attach := fmt.Sprintf("env -u TMUX tmux -L %s -f %s attach -t %s", app.Socket(), shq(m.conf), shq("="+name))
	if os.Getenv("TMUX") != "" {
		return exec.Command("tmux", "display-popup", "-E", "-w", "92%", "-h", "92%", attach), true
	}
	return m.tmux("attach", "-t", "="+name), false
}

// Connected reports whether this lanes is the UI of `lanes connect`: started by it, inside the tmux server the
// sessions live in.
func Connected() bool {
	return os.Getenv(remote.EnvHost) != "" && os.Getenv("TMUX") != ""
}

// UIName is the tmux session `lanes connect` keeps the UI in for dir.
func UIName(dir string) string {
	sum := sha1.Sum([]byte(dir))
	return "ui-" + hex.EncodeToString(sum[:])[:8]
}

// UIAttachCmd returns the command that creates the UI session for dir running exe, or reattaches to it. env
// ("KEY=value") is set in a new session; exe is shell-quoted, as tmux runs it through sh; the status bar of the UI session is off. The host's own tmux (TMUX)
// is not inherited, and neither is the connect marker, so sessions started later do not take themselves for the UI.
func (m *Manager) UIAttachCmd(dir, exe string, env []string) *exec.Cmd {
	name := UIName(dir)
	args := []string{"new-session", "-A", "-s", name, "-c", dir}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	args = append(args, shq(exe), ";", "set-option", "-t", name, "status", "off")
	cmd := m.tmux(args...)
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "TMUX" && k != remote.EnvHost {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Stuck tells whether the session is working but its hooks have been silent for longer than after, measured at now.
// after <= 0 turns the check off; a session without a known hook time, a dead one and one that is not working are
// never stuck.
func (i Info) Stuck(now time.Time, after time.Duration) bool {
	return !i.Dead && i.Claude == "working" && after > 0 && !i.Since.IsZero() && now.Sub(i.Since) > after
}

// Age is a compact duration: 42s, 5m, 3h, 2d.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// Badge renders the session as a row badge. A session that is stuck at now (see Stuck) shows how long it has been
// silent instead of "working".
func (i Info) Badge(now time.Time, stuckAfter time.Duration) item.Badge {
	switch {
	case i.Stuck(now, stuckAfter):
		return item.Badge{Text: "⚠ " + i.Action + ": stuck " + Age(now.Sub(i.Since)), Kind: "warn"}
	case i.Dead && i.Exit == 0:
		return item.Badge{Text: "✓ " + i.Action, Kind: "ok"}
	case i.Dead:
		return item.Badge{Text: fmt.Sprintf("✗ %s (%d)", i.Action, i.Exit), Kind: "bad"}
	case i.Claude == "working":
		return item.Badge{Text: "◐ " + i.Action + ": working", Kind: "info"}
	case i.Claude == "background":
		return item.Badge{Text: "◐ " + i.Action + ": background", Kind: "info"}
	case i.Claude == "asking":
		return item.Badge{Text: "? " + i.Action + ": asking", Kind: "warn"}
	case i.Claude == "waiting":
		return item.Badge{Text: "● " + i.Action + ": waiting", Kind: "warn"}
	}
	return item.Badge{Text: "▶ " + i.Action, Kind: "info"}
}

// Count tallies the live sessions: running (no Claude status, or working), asking and waiting.
// Dead sessions are not counted.
func Count(infos []Info) (run, ask, wait int) {
	for _, s := range infos {
		switch {
		case s.Dead:
		case s.Claude == "asking":
			ask++
		case s.Claude == "waiting":
			wait++
		default:
			run++
		}
	}
	return run, ask, wait
}

// StatusLine is the `lanes status` output: "? <asking> ● <waiting>", zero parts omitted, empty when
// nothing needs input. No colour, so it fits tmux status bars and shell prompts.
func StatusLine(infos []Info) string {
	_, ask, wait := Count(infos)
	var parts []string
	if ask > 0 {
		parts = append(parts, fmt.Sprintf("? %d", ask))
	}
	if wait > 0 {
		parts = append(parts, fmt.Sprintf("● %d", wait))
	}
	return strings.Join(parts, " ")
}
