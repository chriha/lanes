package remote

import (
	"errors"
	"strings"

	"github.com/chriha/lanes/internal/app"
)

var EnvHost = strings.ToUpper(app.Name) + "_REMOTE_HOST"

const HostCommand = "connect-host"

var ErrNoHost = errors.New("usage: " + app.Name + " connect <host> [dir]")

var errTodo = errors.New("not implemented")

func CheckHost(host string) error                                    { return nil }
func ParseVersion(out string) (string, error)                        { return "", errTodo }
func CheckVersion(local, remote, host string) error                  { return nil }
func ProbeArgs(host, cmd string) []string                            { return nil }
func Quote(s string) string                                          { return s }
func RemoteCommand(dir string, env []string) string                  { return "" }
func SSHArgs(host, remoteSock, localSock, remoteCmd string) []string { return nil }
func ForwardEnv(host, bgVar, bg, colorTerm string) []string          { return nil }

type Deps struct {
	Probe    func(args []string) (string, error)
	Interact func(args []string) error
	Handler  Handler
}

func Connect(host, dir, local string, env []string, d Deps) error { return errTodo }
