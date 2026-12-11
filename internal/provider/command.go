package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/chriha/lanes/internal/item"
)

// Command runs a shell command that prints a JSON array of items.
type Command struct{ Cmd string }

func (c *Command) Fetch(ctx context.Context) ([]item.Item, error) {
	out, err := runShell(ctx, c.Cmd)
	if err != nil {
		return nil, err
	}
	var items []item.Item
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("command provider: bad JSON: %w", err)
	}
	return items, nil
}

// runShell runs cmd through $SHELL -c (/bin/sh when unset) with env added to the environment and returns its stdout;
// a failure carries its stderr.
func runShell(ctx context.Context, cmd string, env ...string) ([]byte, error) {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	x := exec.CommandContext(ctx, sh, "-c", cmd)
	if len(env) > 0 {
		x.Env = append(os.Environ(), env...)
	}
	out, err := x.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("command provider: %w: %s", err, bytes.TrimSpace(ee.Stderr))
		}
		return nil, fmt.Errorf("command provider: %w", err)
	}
	return out, nil
}
