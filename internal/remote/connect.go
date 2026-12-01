package remote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/chriha/lanes/internal/app"
)

// EnvHost names, in the remote lanes' environment, the host `lanes connect` was started for: its presence means the
// UI is driven from a laptop. The value is the host as the laptop addresses it.
var EnvHost = strings.ToUpper(app.Name) + "_REMOTE_HOST"

// validHost admits what ssh takes as a destination ([user@]host, an ssh config alias) and nothing that could be
// read as an option or split into several arguments.
var validHost = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:%\[\]-]*$`)

// CheckHost reports whether host is a plausible ssh destination.
func CheckHost(host string) error {
	if !validHost.MatchString(host) {
		return fmt.Errorf("%q is not a valid host", host)
	}
	return nil
}

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.\d+`)

// ParseVersion reads the release out of `lanes version` output ("lanes v1.2.0"): the first line of that shape, since
// a login shell may print banners before it and the update hint after it.
func ParseVersion(out string) (string, error) {
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == app.Name {
			return f[1], nil
		}
	}
	return "", fmt.Errorf("no %s version in the output of %s version: %q", app.Name, app.Name, strings.TrimSpace(out))
}

// CheckVersion refuses a remote whose major or minor release differs from the local one, since the two ends talk
// a protocol that may change between them. A build without a release number (dev) is not checked.
func CheckVersion(local, remote, host string) error {
	l, r := versionRe.FindStringSubmatch(local), versionRe.FindStringSubmatch(remote)
	if l == nil || r == nil {
		return nil
	}
	if l[1] == r[1] && l[2] == r[2] {
		return nil
	}
	return fmt.Errorf("%s on %s is %s but this is %s: run `%s update` on %s", app.Name, host, remote, local, app.Name, host)
}

// sshOpts are the options of every ssh call, so a dead host fails in seconds instead of minutes.
var sshOpts = []string{"-o", "ConnectTimeout=10"}

// ProbeArgs is the ssh command line that runs cmd on host without a terminal.
func ProbeArgs(host, cmd string) []string {
	return append(append([]string{}, sshOpts...), "--", host, cmd)
}

// Quote single-quotes s for the host's shell.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// RemoteCommand is what the host runs: it changes into dir (the login directory when empty; a leading ~ is left to
// the host's shell), then replaces itself with the attach step, whose environment carries env ("KEY=value").
func RemoteCommand(dir string, env []string) string {
	var b strings.Builder
	if dir != "" {
		b.WriteString("cd " + quoteDir(dir) + " && ")
	}
	b.WriteString("exec env")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		b.WriteString(" " + k + "=" + Quote(v))
	}
	b.WriteString(" " + app.Name + " " + HostCommand + " attach")
	return b.String()
}

func quoteDir(dir string) string {
	if dir == "~" {
		return "~"
	}
	if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		return "~/" + Quote(rest)
	}
	return Quote(dir)
}

// HostCommand is the internal subcommand the laptop runs on the host.
const HostCommand = "connect-host"

// SSHArgs is the interactive ssh command line: a terminal, and the host's fixed socket path forwarded to the
// laptop's listener (replacing a stale one an ungraceful disconnect left behind).
func SSHArgs(host, remoteSock, localSock, remoteCmd string) []string {
	return append(append([]string{"-t"}, sshOpts...),
		"-o", "StreamLocalBindUnlink=yes", "-R", remoteSock+":"+localSock, "--", host, remoteCmd)
}

// checkSocketPath admits a path ssh can take in -R: absolute, no ':' (the field separator) and no control characters.
func checkSocketPath(p string) error {
	if !filepath.IsAbs(p) || strings.ContainsAny(p, ":\n\r\x00") {
		return fmt.Errorf("unusable socket path from the host: %q", p)
	}
	return nil
}

// Deps are the effects of Connect, so tests run it with no ssh, no terminal and no tmux.
type Deps struct {
	Probe    func(args []string) (string, error) // runs ssh with args, no terminal, and returns its stdout
	Interact func(args []string) error           // runs ssh with args on the user's terminal
	Handler  Handler                             // what the laptop does for the host's requests
}

// Connect attaches the terminal to the host's lanes UI: it checks the host and its version, serves the effects
// socket on a private local path, and runs ssh until the user detaches or quits. env ("KEY=value") reaches the
// remote lanes; local is this lanes' version.
func Connect(host, dir, local string, env []string, d Deps) error {
	if err := CheckHost(host); err != nil {
		return err
	}
	out, err := d.Probe(ProbeArgs(host, app.Name+" version"))
	if err != nil {
		return fmt.Errorf("cannot run %s on %s: %v (is it installed and on the PATH of a non-interactive login?)", app.Name, host, err)
	}
	remote, err := ParseVersion(out)
	if err != nil {
		return err
	}
	if err := CheckVersion(local, remote, host); err != nil {
		return err
	}
	out, err = d.Probe(ProbeArgs(host, app.Name+" "+HostCommand+" info"))
	if err != nil {
		return fmt.Errorf("%s %s info on %s: %v", app.Name, HostCommand, host, err)
	}
	remoteSock, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if err := checkSocketPath(remoteSock); err != nil {
		return err
	}

	dirPath, err := os.MkdirTemp("", app.Name+"-") // 0700; short, as unix socket paths are
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dirPath) }()
	localSock := filepath.Join(dirPath, "e.sock")
	l, err := Listen(localSock)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = Serve(l, d.Handler) }()
	defer func() { _ = l.Close(); <-done }()

	return d.Interact(SSHArgs(host, remoteSock, localSock, RemoteCommand(dir, env)))
}

// ErrNoHost is what `connect` without a host reports.
var ErrNoHost = errors.New("usage: " + app.Name + " connect <host> [dir]")

// ForwardEnv builds the "KEY=value" pairs the laptop passes to the remote lanes: the host, the terminal background
// ("dark" or "light", empty when unknown) under bgVar, and COLORTERM when set.
func ForwardEnv(host, bgVar, bg, colorTerm string) []string {
	env := []string{EnvHost + "=" + host}
	if bg != "" {
		env = append(env, bgVar+"="+bg)
	}
	if colorTerm != "" {
		env = append(env, "COLORTERM="+colorTerm)
	}
	return env
}
