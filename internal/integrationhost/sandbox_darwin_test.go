//go:build darwin

package integrationhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinWorkerSandboxPinsExecPathAndDeniesCredentialTrees(t *testing.T) {
	if got := defaultWorkerSandboxPath(); got != "" && got != LocalInferenceSandboxExecPath {
		t.Fatalf("defaultWorkerSandboxPath() = %q, want %q or empty", got, LocalInferenceSandboxExecPath)
	}

	tmp := t.TempDir()
	sandbox := filepath.Join(tmp, "sandbox-exec")
	shim := filepath.Join(tmp, "shim")
	artifact := filepath.Join(tmp, "worker")
	runtimeDir := filepath.Join(tmp, "runtime")
	for _, file := range []string{sandbox, shim, artifact} {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- test stub executables in t.TempDir must be executable.
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cmd, err := sandboxedWorkerCommand(sandbox, shim, artifact, []string{"--check"}, runtimeDir, nil)
	if err != nil {
		t.Fatalf("sandboxedWorkerCommand: %v", err)
	}
	if cmd.Path != sandbox {
		t.Fatalf("cmd.Path = %q, want %q", cmd.Path, sandbox)
	}

	profileBytes, err := os.ReadFile(filepath.Join(runtimeDir, "worker.sb")) // #nosec G304 -- profile written by the code under test in t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	profile := string(profileBytes)
	sysIdx := strings.Index(profile, `(import "system.sb")`)
	denyIdx := strings.Index(profile, `(deny file-read*`)
	allowIdx := strings.Index(profile, `(allow file-read*`)
	if sysIdx < 0 || denyIdx <= sysIdx || allowIdx <= denyIdx {
		t.Fatalf("unexpected SBPL rule ordering:\n%s", profile)
	}
	for _, needle := range []string{`"/etc"`, `"/Users"`, `"/Library/Keychains"`} {
		if !strings.Contains(profile, needle) {
			t.Fatalf("SBPL profile missing credential tree denial %s:\n%s", needle, profile)
		}
	}
}
