//go:build !unix

package main

import "os/exec"

// killTree does nothing here: only Unix has process groups to kill, so
// cancelling cmd kills cmd alone.
func killTree(*exec.Cmd) {}
