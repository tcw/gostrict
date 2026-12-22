//go:build unix

package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Cancelling a command must also end the processes it started, as go test
// starts test binaries.
func TestRunKillsChildren(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not installed")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, _, err := run(ctx, rootDir(dir), "sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $! >pid.tmp; mv pid.tmp pid; wait")
		done <- err
	}()
	pid := 0
	for deadline := time.Now().Add(10 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the child did not start")
		}
		if out, err := exec.CommandContext(t.Context(), "cat", dir+"/pid").Output(); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("run returned no error after cancellation")
	}
	// A killed child may stay a zombie until init reaps it.
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil && !zombie(t, pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child %d is still running", pid)
		}
	}
}

func zombie(t *testing.T, pid int) bool {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
