//go:build !unix

package main

import "os/exec"

// stopProcessGroup leaves the default: the context kills git itself, and
// WaitDelay bounds the wait for pipes a child still holds.
func stopProcessGroup(*exec.Cmd) {}
