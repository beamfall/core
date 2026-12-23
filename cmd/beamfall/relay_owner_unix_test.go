//go:build unix

package main

import (
	"os"
	"strings"
	"testing"
)

func TestRelayRefusesRootOnForeignDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns the test directory")
	}
	dir := t.TempDir()
	if err := refuseRootOnForeignDir(0, dir); err == nil || !strings.Contains(err.Error(), "sudo -u") {
		t.Fatalf("root on another user's directory: %v", err)
	}
	if err := refuseRootOnForeignDir(os.Geteuid(), dir); err != nil {
		t.Fatal(err)
	}
}
