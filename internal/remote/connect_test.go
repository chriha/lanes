package remote

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		name, out, want string
		wantErr         bool
	}{
		{"plain", "lanes v1.2.0\n", "v1.2.0", false},
		{"dev", "lanes dev\n", "dev", false},
		{"banner before and hint after", "Welcome to box\nlanes v1.2.0\nv1.3.0 available · brew upgrade lanes\n", "v1.2.0", false},
		{"other program", "tmux 3.4\n", "", true},
		{"empty", "", "", true},
		{"command not found", "bash: lanes: command not found\n", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseVersion(tt.out)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("ParseVersion(%q) = %q, %v; want %q, err %v", tt.out, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestCheckVersion(t *testing.T) {
	tests := []struct {
		name, local, remote string
		wantErr             bool
	}{
		{"same", "v1.2.0", "v1.2.0", false},
		{"patch differs", "v1.2.0", "v1.2.5", false},
		{"minor differs", "v1.2.0", "v1.3.0", true},
		{"major differs", "v1.2.0", "v2.2.0", true},
		{"prerelease of the same minor", "v1.2.0", "v1.2.1-rc.1", false},
		{"local dev", "dev", "v1.2.0", false},
		{"remote dev", "v1.2.0", "dev", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckVersion(tt.local, tt.remote, "box")
			if (err != nil) != tt.wantErr {
				t.Fatalf("CheckVersion(%q, %q) = %v, wantErr %v", tt.local, tt.remote, err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "lanes update` on box") {
				t.Errorf("error %q does not tell what to run", err)
			}
		})
	}
}

func TestCheckHost(t *testing.T) {
	tests := []struct {
		host    string
		wantErr bool
	}{
		{"devbox", false},
		{"me@dev.example.com", false},
		{"10.0.0.7", false},
		{"fe80::1%en0", false},
		{"", true},
		{"-oProxyCommand=evil", true},
		{"a b", true},
		{"a;b", true},
		{"a\nb", true},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			if err := CheckHost(tt.host); (err != nil) != tt.wantErr {
				t.Errorf("CheckHost(%q) = %v, wantErr %v", tt.host, err, tt.wantErr)
			}
		})
	}
}

func TestRemoteCommand(t *testing.T) {
	env := []string{EnvHost + "=box", "COLORTERM=truecolor"}
	tests := []struct {
		name, dir, want string
	}{
		{"login dir", "", "exec env " + EnvHost + "='box' COLORTERM='truecolor' lanes connect-host attach"},
		{"dir", "/srv/app", "cd '/srv/app' && exec env " + EnvHost + "='box' COLORTERM='truecolor' lanes connect-host attach"},
		{"home", "~", "cd ~ && exec env " + EnvHost + "='box' COLORTERM='truecolor' lanes connect-host attach"},
		{"under home", "~/my proj", "cd ~/'my proj' && exec env " + EnvHost + "='box' COLORTERM='truecolor' lanes connect-host attach"},
		{"quote in dir", "/a'b", `cd '/a'\''b' && exec env ` + EnvHost + "='box' COLORTERM='truecolor' lanes connect-host attach"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RemoteCommand(tt.dir, env); got != tt.want {
				t.Errorf("RemoteCommand(%q) =\n %s\nwant\n %s", tt.dir, got, tt.want)
			}
		})
	}
}

func TestSSHArgs(t *testing.T) {
	got := SSHArgs("box", "/state/effects.sock", "/tmp/l/e.sock", "cmd")
	want := []string{"-t", "-o", "ConnectTimeout=10", "-o", "StreamLocalBindUnlink=yes",
		"-R", "/state/effects.sock:/tmp/l/e.sock", "--", "box", "cmd"}
	if !slices.Equal(got, want) {
		t.Errorf("SSHArgs = %q, want %q", got, want)
	}
}

func TestForwardEnv(t *testing.T) {
	tests := []struct {
		name, bg, colorTerm string
		want                []string
	}{
		{"everything", "dark", "truecolor", []string{EnvHost + "=box", "BG=dark", "COLORTERM=truecolor"}},
		{"unknown background", "", "24bit", []string{EnvHost + "=box", "COLORTERM=24bit"}},
		{"nothing else", "", "", []string{EnvHost + "=box"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ForwardEnv("box", "BG", tt.bg, tt.colorTerm); !slices.Equal(got, tt.want) {
				t.Errorf("ForwardEnv = %q, want %q", got, tt.want)
			}
		})
	}
}

// fakeSSH answers the probes of Connect like a host would.
type fakeSSH struct {
	version, sock string
	probeErr      error
	probes        [][]string
}

func (f *fakeSSH) probe(args []string) (string, error) {
	f.probes = append(f.probes, args)
	if f.probeErr != nil {
		return "", f.probeErr
	}
	if strings.HasSuffix(args[len(args)-1], " version") {
		return "lanes " + f.version + "\n", nil
	}
	return f.sock + "\n", nil
}

func TestConnect(t *testing.T) {
	t.Run("serves the effects socket while ssh runs and removes it after", func(t *testing.T) {
		f := &fakeSSH{version: "v1.2.1", sock: "/state/lanes/effects.sock"}
		var got []string
		var localSock string
		copied := ""
		err := Connect("box", "/srv/app", "v1.2.0", []string{EnvHost + "=box"}, Deps{
			Probe: f.probe,
			Interact: func(args []string) error {
				got = args
				localSock = strings.Split(args[slices.Index(args, "-R")+1], ":")[1]
				c := NewClient(localSock)
				if _, err := c.Ping(); err != nil {
					t.Errorf("ping through the forwarded socket: %v", err)
				}
				if err := c.Copy("hello"); err != nil {
					t.Errorf("copy through the forwarded socket: %v", err)
				}
				return nil
			},
			Handler: Handler{Copy: func(s string) error { copied = s; return nil }},
		})
		if err != nil {
			t.Fatal(err)
		}
		if copied != "hello" {
			t.Errorf("laptop handler got %q, want hello", copied)
		}
		if i := slices.Index(got, "-R"); got[i+1] != "/state/lanes/effects.sock:"+localSock {
			t.Errorf("forward = %q, want the host's socket to the local one %q", got[i+1], localSock)
		}
		if last := got[len(got)-1]; !strings.HasPrefix(last, "cd '/srv/app' && exec env ") {
			t.Errorf("remote command = %q", last)
		}
		if _, err := os.Stat(filepath.Dir(localSock)); !os.IsNotExist(err) {
			t.Errorf("socket dir %s still there after Connect (stat err %v)", filepath.Dir(localSock), err)
		}
		if len(f.probes) != 2 || f.probes[0][len(f.probes[0])-3] != "--" || f.probes[0][len(f.probes[0])-2] != "box" {
			t.Errorf("probes = %q: want two, each ending in -- box <cmd>", f.probes)
		}
	})

	failing := []struct {
		name, host string
		f          *fakeSSH
		wantErr    string
	}{
		{"version skew stops before ssh interacts", "box", &fakeSSH{version: "v1.3.0", sock: "/s/e.sock"}, "lanes update` on box"},
		{"host unreachable", "box", &fakeSSH{probeErr: errors.New("exit status 255: no route")}, "no route"},
		{"relative socket path", "box", &fakeSSH{version: "v1.2.0", sock: "e.sock"}, "unusable socket path"},
		{"socket path with colon", "box", &fakeSSH{version: "v1.2.0", sock: "/a:b/e.sock"}, "unusable socket path"},
		{"host that looks like an option", "-oProxyCommand=x", &fakeSSH{version: "v1.2.0", sock: "/s/e.sock"}, "not a valid host"},
	}
	for _, tt := range failing {
		t.Run(tt.name, func(t *testing.T) {
			interacted := false
			err := Connect(tt.host, "", "v1.2.0", nil, Deps{
				Probe:    tt.f.probe,
				Interact: func([]string) error { interacted = true; return nil },
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if interacted {
				t.Error("ssh was started")
			}
		})
	}

	t.Run("ssh failure is returned", func(t *testing.T) {
		want := errors.New("exit 255")
		err := Connect("box", "", "v1.2.0", nil, Deps{
			Probe:    (&fakeSSH{version: "v1.2.0", sock: "/s/e.sock"}).probe,
			Interact: func([]string) error { return want },
		})
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	})
}
