package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/chriha/lanes/internal/app"
)

// After a tmux upgrade the lanes tmux server keeps running the old binary, and the newly installed tmux may not
// reach it ("protocol version mismatch") or not attach to it ("open terminal failed: not a terminal"). lanes then
// talks to the server with the server's own executable while that is still on disk (Homebrew keeps old versions
// until its cleanup; Linux runs it through /proc/<pid>/exe even after it was deleted), so the sessions survive
// the upgrade. Only a server whose executable is gone has to be restarted.

// binary is the tmux lanes runs for its server: the installed one, or the server's own executable once pinned.
func (m *Manager) binary() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bin == "" {
		return "tmux"
	}
	return m.bin
}

// pinned reports whether lanes talks to the server with the server's own executable.
func (m *Manager) pinned() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bin != ""
}

func (m *Manager) setBinary(bin string) {
	m.mu.Lock()
	m.bin = bin
	m.mu.Unlock()
}

// pin switches to the executable of the running server, if it can be found; it reports whether it switched.
func (m *Manager) pin() bool {
	if m.serverExe == nil {
		return false
	}
	exe := m.serverExe()
	if exe == "" {
		return false
	}
	m.setBinary(exe)
	return true
}

// run runs tmux with args against the lanes server and returns stdout, or tmux's stderr on failure. When the
// installed tmux cannot talk to the server (protocol version mismatch) it switches to the server's executable and
// tries once more; when no server runs, or the pinned executable was removed, it goes back to the installed tmux,
// which starts the next server.
func (m *Manager) run(args ...string) ([]byte, error) {
	out, err := m.runTmux(args...)
	switch {
	case err == nil:
	case noServer(out):
		m.setBinary("")
	case m.pinned() && errors.Is(err, fs.ErrNotExist):
		m.setBinary("")
		return m.runTmux(args...)
	case protocolMismatch(out) && !m.pinned() && m.pin():
		return m.runTmux(args...)
	}
	return out, err
}

// protocolMismatch reports whether tmux's output says the client cannot talk to the server's version.
func protocolMismatch(out []byte) bool {
	return strings.Contains(string(out), "protocol version mismatch")
}

// MatchServer makes lanes talk to its running tmux server with a tmux of the server's version. client is the
// installed tmux's version, server the running server's ("" when unknown). When they differ lanes switches to
// the server's own executable; stuck reports that it is gone, so the installed tmux may not attach and only a
// restart of the server (RestartServer) helps. No server running is no mismatch. err is a failure to read the
// installed version.
func (m *Manager) MatchServer() (client, server string, stuck bool, err error) {
	out, err := m.installed()
	if err != nil {
		return "", "", false, fmt.Errorf("tmux -V: %s", strings.TrimSpace(string(out)))
	}
	client = strings.TrimPrefix(strings.TrimSpace(string(out)), "tmux ")
	out, err = m.run("display-message", "-p", "#{version}")
	if err != nil {
		// no server: nothing to attach to; a protocol mismatch run could not pin away: stuck
		return client, "", protocolMismatch(out), nil
	}
	server = strings.TrimSpace(string(out))
	switch {
	case server == client:
		m.setBinary("") // the server runs the installed version (again)
	case m.pinned():
		// talking to it with its own executable already
	case !m.pin():
		return client, server, true, nil
	}
	return client, server, false, nil
}

// findServerExe returns the executable of the running lanes tmux server, "" when it cannot be found or is no
// longer on disk. On Linux it is /proc/<pid>/exe, which runs even when the file was deleted; elsewhere lsof names
// the file.
func (m *Manager) findServerExe() string {
	pid := 0
	if out, err := m.runTmux("display-message", "-p", "#{pid}"); err == nil {
		pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	if pid <= 0 { // the client cannot talk to it: find the process holding the socket
		out, err := exec.Command("lsof", "-t", socketPath()).Output()
		if err != nil {
			return ""
		}
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if pid, _ = strconv.Atoi(first); pid <= 0 {
			return ""
		}
	}
	if runtime.GOOS == "linux" {
		exe := fmt.Sprintf("/proc/%d/exe", pid)
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
		return ""
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn").Output()
	if err != nil {
		return ""
	}
	return txtPath(string(out))
}

// txtPath picks the program file from lsof -d txt -Fn output (the first name line, the executable) and returns it
// when it still exists.
func txtPath(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(line, "n"); ok {
			if fi, err := os.Stat(name); err == nil && !fi.IsDir() {
				return name
			}
			return ""
		}
	}
	return ""
}

// socketPath is where tmux puts the socket of the lanes server: $TMUX_TMPDIR (or /tmp)/tmux-<uid>/<socket>.
func socketPath() string {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), app.Socket())
}
