//go:build linux

package fileops

import (
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"
)

func TestWorkspaceCommand(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir+"/outside"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, script, cwd                    string
		limit, timeout, exit                 int
		output                               string
		truncated, timedOut, cancel, invalid bool
	}{
		{name: "output", script: "test -d ../sub && printf 1234567890 && printf ABC >&2; exit 7", cwd: "sub", limit: 6, exit: 7, output: "123ABC", truncated: true},
		{name: "background", script: "sleep 30 & printf ok", cwd: ".", output: "ok"},
		{name: "timeout", script: "sleep 30", cwd: ".", timeout: 1, exit: 124, timedOut: true},
		{name: "cancel", script: "sleep 30", cwd: ".", exit: 143, cancel: true},
		{name: "outside", script: "pwd", cwd: "outside", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, w := io.Pipe()
			defer w.Close()
			defer r.Close()
			go func() {
				_ = json.NewEncoder(w).Encode(Command{Command: []string{"sh", "-c", tc.script}, Cwd: tc.cwd, Timeout: tc.timeout, Limit: tc.limit})
				if tc.cancel {
					_ = w.Close()
				}
			}()
			start := time.Now()
			got, err := RunCommand(root, r)
			if tc.invalid {
				if err == nil {
					t.Fatal("allowed escaping cwd")
				}
				return
			}
			if err != nil || got != (CommandResult{Output: tc.output, ExitCode: tc.exit, Truncated: tc.truncated, TimedOut: tc.timedOut}) || time.Since(start) > 5*time.Second {
				t.Fatalf("command: %+v, %v", got, err)
			}
		})
	}
}

func TestRunCommandSeparateOutput(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	input, writer := io.Pipe()
	defer input.Close()
	defer writer.Close()
	go func() {
		_, _ = io.WriteString(writer, `{"command":["sh","-c","printf normal; printf error >&2; exit 7"],"cwd":".","timeout_sec":2,"output_limit":6,"separate_output":true}`+"\n")
	}()
	result, err := RunCommand(root, input)
	if err != nil || result.Output != "normal" || result.Stderr != "error" || result.ExitCode != 7 || result.TimedOut {
		t.Fatal(result, err)
	}
}
