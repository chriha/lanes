package ui

import (
	"os/exec"
	"testing"
	"time"
)

func TestStartReapedReapsChild(t *testing.T) {
	tests := []struct {
		name    string
		cmd     string
		args    []string
		wantErr bool
	}{
		{"exits zero", "true", nil, false},
		{"exits non-zero", "false", nil, false},
		{"missing binary", "lanes-no-such-binary", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(tt.cmd, tt.args...)
			done, err := startReaped(cmd)
			if (err != nil) != tt.wantErr {
				t.Fatalf("startReaped err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("child was not reaped in time")
			}
			if cmd.ProcessState == nil {
				t.Fatal("Wait was never called: the child stays a zombie")
			}
		})
	}
}
