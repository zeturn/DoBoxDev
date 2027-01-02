//go:build linux

package fileops

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func RunCommand(root *os.Root, input io.Reader) (CommandResult, error) {
	reader := bufio.NewReader(io.LimitReader(input, 4<<20))
	line, err := reader.ReadBytes('\n')
	var request Command
	if err != nil || json.Unmarshal(line, &request) != nil || len(request.Command) == 0 || !ValidPath(request.Cwd) {
		return CommandResult{}, userError("Enter a command and a directory inside the workspace.")
	}
	dir, err := root.Open(request.Cwd)
	if err != nil {
		return CommandResult{}, userError("The command directory is unavailable.")
	}
	defer dir.Close()
	if stat, err := dir.Stat(); err != nil || !stat.IsDir() {
		return CommandResult{}, userError("The command directory is unavailable.")
	}
	if request.Timeout <= 0 {
		request.Timeout = 120
	}
	if request.Limit <= 0 {
		request.Limit = 1000000
	}
	result := CommandResult{}
	output := headTail{limit: min(request.Limit, 1000000)}
	r, w, err := os.Pipe()
	if err != nil {
		return result, err
	}
	defer r.Close()
	cmd := exec.Command(request.Command[0], request.Command[1:]...)
	cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
	cmd.Env = append(os.Environ(), "PWD="+filepath.Join(root.Name(), request.Cwd))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = w, w
	var stderrR, stderrW *os.File
	stderr := headTail{limit: output.limit}
	if request.Separate {
		stderrR, stderrW, err = os.Pipe()
		if err != nil {
			_ = w.Close()
			return result, err
		}
		defer stderrR.Close()
		cmd.Stderr = stderrW
	}
	err = cmd.Start()
	w.Close()
	if stderrW != nil {
		_ = stderrW.Close()
	}
	if err != nil {
		result.Output, result.ExitCode = "The command could not start.", 127
		return result, nil
	}
	done := make(chan error, 1)
	drained := make(chan struct{})
	eof := make(chan struct{})
	go func() { done <- cmd.Wait() }()
	go func() { _, _ = io.Copy(&output, r); close(drained) }()
	stderrDrained := make(chan struct{})
	if stderrR != nil {
		go func() { _, _ = io.Copy(&stderr, stderrR); close(stderrDrained) }()
	}
	go func() { _, _ = io.Copy(io.Discard, reader); close(eof) }()
	timer := time.NewTimer(time.Duration(min(request.Timeout, 300)) * time.Second)
	defer timer.Stop()
	waited := false
	select {
	case <-done:
		waited = true
	case <-timer.C:
		result.TimedOut = true
	case <-eof:
	}
	group := -cmd.Process.Pid
	if syscall.Kill(group, syscall.SIGTERM) == nil {
		deadline := time.NewTimer(2 * time.Second)
		poll := time.NewTicker(25 * time.Millisecond)
	cleanup:
		for {
			select {
			case <-deadline.C:
				_ = syscall.Kill(group, syscall.SIGKILL)
				break cleanup
			case <-poll.C:
				if syscall.Kill(group, 0) != nil {
					break cleanup
				}
			}
		}
		deadline.Stop()
		poll.Stop()
	}
	if !waited {
		<-done
	}
	select {
	case <-drained:
	case <-time.After(200 * time.Millisecond):
		_ = r.Close()
		<-drained
	}
	if stderrR != nil {
		select {
		case <-stderrDrained:
		case <-time.After(200 * time.Millisecond):
			_ = stderrR.Close()
			<-stderrDrained
		}
		result.Stderr = stderr.output()
	}
	result.Output, result.Truncated = output.output(), output.count > output.limit || stderr.count > stderr.limit
	result.ExitCode = cmd.ProcessState.ExitCode()
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		result.ExitCode = 128 + int(status.Signal())
	}
	if result.TimedOut {
		result.ExitCode = 124
	}
	return result, nil
}
