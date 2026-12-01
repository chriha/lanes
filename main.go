package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/cache"
	"github.com/chriha/lanes/internal/config"
	"github.com/chriha/lanes/internal/provider"
	"github.com/chriha/lanes/internal/quietterm"
	"github.com/chriha/lanes/internal/remote"
	"github.com/chriha/lanes/internal/session"
	"github.com/chriha/lanes/internal/termbg"
	"github.com/chriha/lanes/internal/trust"
	"github.com/chriha/lanes/internal/ui"
	"github.com/chriha/lanes/internal/update"
)

// version is set at build time: -ldflags "-X main.version=v1.0.0".
var version = "dev"

// resolveVersion is the version lanes reports: the ldflags value, else the release `go install …@vX` stamped into the
// build info.
func resolveVersion(ldflags string, buildInfo func() (*debug.BuildInfo, bool)) string {
	if ldflags != "dev" {
		return ldflags
	}
	bi, ok := buildInfo()
	if !ok || !releaseVersion.MatchString(bi.Main.Version) {
		return ldflags // "(devel)", or the pseudo-version go build stamps from the checkout
	}
	return bi.Main.Version
}

// releaseVersion matches a release tag such as v1.2.3 or v1.2.3-rc.1, not a pseudo-version or a +dirty build.
var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

func main() {
	quietterm.Restore() // undo the TERM=dumb that kept bubbletea's init from querying the terminal
	if msg := usageError(os.Args[1:]); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(2)
	}
	wd, _ := os.Getwd()
	os.Exit(run(os.Args[1:], env{
		wd: wd, isTTY: stdinIsTerminal(), stdout: os.Stdout, stderr: os.Stderr,
		version:   resolveVersion(version, debug.ReadBuildInfo),
		fetch:     update.GitHub(),
		upgrade:   upgradeCommand,
		runCmd:    execCmd,
		updateOff: updateOff,
		ask: func(root string) (bool, bool, error) {
			termbg.Settle()
			return ui.AskTrust(root)
		},
		initApp: app.Init,
		hook:    session.RunHook,
		status:  runStatus,
		doctor:  func(host string) int { return runDoctor(os.Stdout, realDoctorEnv(host)) },
		connect: runConnect,
		attach:  runAttach,
		init: func() int {
			return runInit(os.Stdin, stdinIsTerminal(), os.Stdout, os.Stderr, wd, provider.OriginForge)
		},
		filterTest: func(expr, view string) int {
			return runFilterTest(os.Stdout, os.Stderr, config.Load, cache.Load, expr, view)
		},
		tui: runTUI,
	}))
}

// runTUI runs the TUI behind its startup trust gate: ready (initApp) and the config load run only once root is trusted.
func runTUI(root string, ready func() (update.Checker, string)) int {
	termbg.Settle()
	out := ui.NewSyncOut(os.Stdout) // frames and the background query share its lock
	s := ui.NewStartup(root, func() (*ui.Model, error) {
		updates, upgrade := ready()
		cfg, err := config.Load()
		if err != nil {
			return nil, err
		}
		last := filepath.Join(app.StateRoot(), "last_version")
		return ui.New(cfg, ui.WithUpdateCheck(updates, upgrade), ui.WithChangelog(update.GitHubNotes(), updates.Current, last), ui.WithSyncOut(out), ui.WithRemoteEffects(remote.SocketPath()), ui.WithRemoteHost(os.Getenv(remote.EnvHost))), nil
	})
	defer s.Close() // cancels the fetches still running, which stops their provider subprocesses
	_, err := tea.NewProgram(s, tea.WithOutput(out), tea.WithAltScreen(), tea.WithReportFocus()).Run()
	if err == nil {
		err = s.Err()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	return 0
}

// upgradeCommand is the upgrade command for how the running binary was installed.
func upgradeCommand() string {
	exe, err := os.Executable()
	if err != nil {
		exe = "" // Hint falls back to the build info and then the releases page
	} else if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved // a Homebrew binary is a symlink into its Cellar
	}
	bi, _ := debug.ReadBuildInfo() // nil without build info
	return update.Hint(exe, bi)
}

// updateOff reports whether the config turns the release check off; a config that doesn't load turns it off too,
// so `lanes version` stays quiet about it.
func updateOff() bool {
	cfg, err := config.Load()
	return err != nil || cfg.Settings.NoUpdateCheck
}

// env holds what run touches, so tests can see that nothing reads the project before it is trusted.
type env struct {
	wd             string
	isTTY          bool
	stdout, stderr io.Writer
	version        string                                                         // the running release, e.g. "v1.2.0"; "dev" never checks
	fetch          func(ctx context.Context) (string, error)                      // asks GitHub for the newest release tag
	upgrade        func() string                                                  // the upgrade command for how lanes was installed
	runCmd         func(out, errOut io.Writer, name string, args ...string) error // runs a command (brew) for `lanes update`
	updateOff      func() bool                                                    // settings.no_update_check (loads the config)
	ask            func(root string) (yes, always bool, err error)                // the trust dialog
	initApp        func(dir string)                                               // app.Init: runs git in the project
	hook           func(event string)
	status         func()
	doctor         func(host string) int                                        // host is "" or the host `lanes doctor <host>` also checks
	connect        func(host, dir string) int                                   // `lanes connect`: drives the host's lanes from here
	attach         func() int                                                   // `lanes connect-host attach`, on the host: the UI session
	init           func() int                                                   // writes .lanes.toml
	filterTest     func(expr, view string) int                                  // evaluates expr against a view's cached items
	tui            func(root string, ready func() (update.Checker, string)) int // checks trust, then ready, loads the config and runs the TUI
}

// ready runs once the project is trusted: initApp, then the project's release checker and the upgrade command.
func (e env) ready() (update.Checker, string) {
	e.initApp(e.wd)
	return e.updates(), e.upgrade()
}

// updates is the release checker of the current project; call it after initApp, which scopes the cache dir.
func (e env) updates() update.Checker {
	return update.Checker{
		Current:   e.version,
		Fetch:     e.fetch,
		Now:       time.Now,
		CachePath: filepath.Join(app.CacheDir(), "update.json"),
	}
}

// run dispatches args (os.Args[1:], already checked by usageError) and returns the exit code.
func run(args []string, e env) int {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd == "--untrust" { // lowering trust is safe: no terminal needed, and nothing of the project runs
		return untrust(e)
	}
	if cmd == "update" { // reads nothing from the project, so no trust is needed
		return runUpdate(e)
	}
	if cmd == "connect" { // runs ssh only: nothing of this project is read
		dir := ""
		if len(args) > 2 {
			dir = args[2]
		}
		return e.connect(args[1], dir)
	}
	if cmd == remote.HostCommand && args[1] == "info" { // the host side of connect: where the effects socket goes
		fmt.Fprintln(e.stdout, remote.SocketPath())
		return 0
	}
	// Nothing below may run git, load the config or start a provider before the project is trusted.
	root := trust.Root(e.wd)
	if cmd == "" && e.isTTY { // the TUI checks trust behind its first frame: the walk can take seconds
		return e.tui(root, e.ready)
	}
	if cmd == "hook" && session.InSession() {
		// A session lanes started has its project's trust already, though its cwd (a git worktree) is a root of its own:
		// no trust check, so no walk of the project tree on every Claude hook call.
		e.hook(args[1])
		return 0
	}
	trusted, hash, err := trust.Check(root)
	switch cmd {
	case "version", "--version", "-v": // never prompts; the update hint reads the project's cache, so only when trusted
		fmt.Fprintln(e.stdout, app.Name, e.version)
		if trusted {
			e.initApp(e.wd)
			printUpdateHint(e)
		}
		return 0
	case "hook": // called by Claude: never prompts, does nothing untrusted (sessions lanes started were handled above)
		if trusted {
			e.hook(args[1])
		}
		return 0
	case "status": // tmux status bar: never prompts, prints nothing untrusted
		if trusted {
			e.initApp(e.wd)
			e.status()
		}
		return 0
	}
	if err != nil {
		fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err) // a corrupt trust.json trusts nothing
	}
	if !trusted {
		if !e.isTTY {
			fmt.Fprintf(e.stderr, "%s is not trusted; run %s in a terminal to trust it\n", root, app.Name)
			return 1
		}
		yes, always, err := e.ask(root)
		if err != nil {
			fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err)
			return 1
		}
		if !yes {
			fmt.Fprintf(e.stderr, "%s: not trusted\n", app.Name)
			return 1
		}
		if always {
			err = trust.TrustAlways(root)
		} else {
			err = trust.Trust(root, hash)
		}
		if err != nil {
			fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err)
			return 1
		}
	}
	switch cmd {
	case "doctor":
		host := ""
		if len(args) > 1 {
			host = args[1]
		}
		e.initApp(e.wd)
		return e.doctor(host)
	case remote.HostCommand: // attach: the project is trusted by now, and the UI session needs its scope
		e.initApp(e.wd)
		return e.attach()
	case "init":
		e.initApp(e.wd)
		code := e.init()
		// the user wrote .lanes.toml through lanes: trust its new content
		if hash, err := trust.HashRoot(root); err != nil {
			fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err)
		} else if err := trust.Trust(root, hash); err != nil {
			fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err)
		}
		return code
	case "filter": // reads the config and the cache: only once trusted; never fetches
		expr, view, _ := parseFilterTest(args[1:]) // usageError checked them
		e.initApp(e.wd)
		return e.filterTest(expr, view)
	}
	// ponytail: no terminal but trusted: the TUI's gate checks (walks) again; one walk if non-TTY starts ever matter
	return e.tui(root, e.ready)
}

// printUpdateHint prints the newer release the last check found, from the cache only: it never asks the network.
func printUpdateHint(e env) {
	if e.updateOff() {
		return
	}
	if tag, newer := e.updates().Cached(); newer {
		fmt.Fprintf(e.stdout, "%s available · %s\n", tag, e.upgrade())
	}
}

// execCmd runs name with args, streaming into out and errOut.
func execCmd(out, errOut io.Writer, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, out, errOut
	return c.Run()
}

// runUpdate upgrades a Homebrew install. A stale tap makes `brew upgrade` report "already installed" though GitHub
// has a newer release, so when the installed version still lags the fresh latest it runs `brew update` and upgrades
// once more; if it still lags, it gives up. Other installs and dev builds only get the hint.
func runUpdate(e env) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(e.stderr, app.Name+": "+format+"\n", a...)
		return 1
	}
	if !update.Valid(e.version) {
		return fail("a %s build can't be updated", e.version)
	}
	if hint := e.upgrade(); hint != update.Brew {
		fmt.Fprintln(e.stderr, hint)
		return 1
	}
	brew := func(args ...string) error { return e.runCmd(e.stdout, e.stderr, "brew", args...) }
	upgrade := strings.Fields(update.Brew)[1:]
	// lag returns the installed and the newest version, and whether the install is older.
	lag := func() (installed, latest string, stale bool, err error) {
		var out strings.Builder
		if err = e.runCmd(&out, e.stderr, "brew", "list", "--versions", app.Name); err != nil {
			return
		}
		if f := strings.Fields(out.String()); len(f) > 1 {
			installed = "v" + strings.TrimPrefix(f[len(f)-1], "v") // brew prints "lanes 1.2.0"
		}
		ctx, cancel := context.WithTimeout(context.Background(), update.Timeout)
		defer cancel()
		if latest, err = e.fetch(ctx); err != nil {
			return
		}
		return installed, latest, update.Newer(latest, installed), nil
	}
	for attempt := 0; ; attempt++ {
		if attempt == 1 { // the first upgrade left a stale install: refresh the tap and try once more
			if err := brew("update"); err != nil {
				return fail("brew update: %v", err)
			}
		}
		if err := brew(upgrade...); err != nil {
			return fail("brew upgrade: %v", err)
		}
		installed, latest, stale, err := lag()
		switch {
		case err != nil:
			return fail("%v", err)
		case !stale:
			fmt.Fprintf(e.stdout, "%s %s is up to date\n", app.Name, installed)
			return 0
		case attempt == 1:
			return fail("still on %s after brew update; the newest release is %s", installed, latest)
		}
	}
}

// untrust removes the cwd root's trust entry, hash or always, so the next start asks again.
func untrust(e env) int {
	root := trust.Root(e.wd)
	removed, err := trust.Untrust(root)
	if err != nil {
		fmt.Fprintf(e.stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	if removed {
		fmt.Fprintf(e.stdout, "%s is no longer trusted\n", root)
	} else {
		fmt.Fprintf(e.stdout, "%s was not trusted\n", root)
	}
	return 0
}

// runStatus prints the cwd project's sessions that need input, for tmux status bars and shell prompts.
// Errors (tmux missing, no server, state dir not writable) print nothing: a status bar must not show them.
func runStatus() {
	m, err := session.NewManager()
	if err != nil {
		return
	}
	infos, err := m.List()
	if err != nil {
		return
	}
	if line := session.StatusLine(infos); line != "" {
		fmt.Println(line)
	}
}

// stdinIsTerminal reports whether stdin is an interactive terminal (no new dependency: a character device).
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null) // /dev/null is a character device but not a terminal
}

// usageError returns a usage message when args (os.Args[1:]) misuse a subcommand, or "" when they are fine.
func usageError(args []string) string {
	if len(args) == 0 {
		return ""
	}
	switch args[0] {
	case "connect":
		if len(args) < 2 || len(args) > 3 {
			return remote.ErrNoHost.Error()
		}
		return ""
	case remote.HostCommand:
		if len(args) != 2 || (args[1] != "info" && args[1] != "attach") {
			return "usage: " + app.Name + " " + remote.HostCommand + " info|attach"
		}
		return ""
	case "doctor":
		if len(args) > 2 {
			return "usage: " + app.Name + " doctor [host]"
		}
		return ""
	}
	want := map[string]int{"hook": 1, "init": 0, "status": 0, "version": 0, "--version": 0, "-v": 0, "--untrust": 0, "update": 0}
	if args[0] == "filter" {
		if _, _, ok := parseFilterTest(args[1:]); !ok {
			return filterUsage
		}
		return ""
	}
	n, ok := want[args[0]]
	if !ok || len(args)-1 == n {
		return ""
	}
	if args[0] == "hook" {
		return "usage: " + app.Name + " hook <event>"
	}
	return "usage: " + app.Name + " " + args[0]
}
