package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"

	"github.com/chriha/lanes/internal/app"
	"github.com/chriha/lanes/internal/remote"
	"github.com/chriha/lanes/internal/session"
	"github.com/chriha/lanes/internal/termbg"
	"github.com/chriha/lanes/internal/ui"
)

// runConnect drives the lanes of host from this terminal: the effects (clipboard, browser, notifications) happen
// here, the sessions stay there.
func runConnect(host, dir string) int {
	bg := ""
	if dark, ok := termbg.Detect(); ok {
		bg = "light"
		if dark {
			bg = "dark"
		}
	}
	env := remote.ForwardEnv(host, termbg.EnvBackground, bg, os.Getenv("COLORTERM"))
	err := remote.Connect(host, dir, resolveVersion(version, debug.ReadBuildInfo), env, remote.Deps{
		Probe: func(args []string) (string, error) {
			var out, errOut bytes.Buffer
			c := exec.Command("ssh", args...)
			c.Stdout, c.Stderr = &out, &errOut
			if err := c.Run(); err != nil {
				return "", fmt.Errorf("%w: %s", err, firstLine(errOut.String(), err))
			}
			return out.String(), nil
		},
		Interact: func(args []string) error {
			c := exec.Command("ssh", args...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		},
		Handler: ui.LaptopHandler(),
	})
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) { // ssh ran and the remote side ended with a status: pass it on
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	return 0
}

// runAttach, on the host, creates the UI session of the current project or reattaches to it.
func runAttach() int {
	m, err := session.NewManager()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", app.Name, err)
		return 1
	}
	var env []string
	for _, k := range []string{remote.EnvHost, termbg.EnvBackground, "COLORTERM"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	c := m.UIAttachCmd(wd, exe, env)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: tmux: %v\n", app.Name, err)
		return 1
	}
	return 0
}
