//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// killTree makes cancelling cmd kill the processes it started as well: go
// test runs test binaries, which would otherwise outlive it. The command
// gets a process group of its own, so Ctrl-C in a terminal no longer
// reaches it; main turns the signal into a cancellation instead.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return os.ErrProcessDone // the group is gone
		}
		return nil
	}
}
