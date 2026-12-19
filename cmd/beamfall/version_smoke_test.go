package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
)

// TestReleaseArtifactVersionSmoke proves that a single linked ReleaseVersion
// drives the CLI (`beamfall version`), Graph (`serverInfo.version`), and the
// update-check baseline (`updateStatus.currentVersion`) on the built binary
// (CORE-0702, CORE-4216).
func TestReleaseArtifactVersionSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping release artifact smoke in short mode")
	}

	const wantVersion = "v9.8.7-smoke"
	binary := filepath.Join(t.TempDir(), "beamfall")
	// #nosec G204 -- go is fixed; ldflag and output path are controlled by this test.
	build := exec.Command(
		"go", "build",
		"-ldflags=-X github.com/beamfall/core/internal/capabilities.ReleaseVersion="+wantVersion,
		"-o", binary,
		".",
	)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build stamped beamfall binary: %v\n%s", err, out)
	}

	// 1. CLI version output.
	// #nosec G204 -- binary was built by this test into its own temporary directory.
	versionOut, err := exec.Command(binary, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("beamfall version: %v\n%s", err, versionOut)
	}
	var cliVersion struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionOut, &cliVersion); err != nil {
		t.Fatalf("decode beamfall version: %v\n%s", err, versionOut)
	}
	if cliVersion.Version != wantVersion {
		t.Fatalf("CLI version = %q, want %q", cliVersion.Version, wantVersion)
	}

	// 2. Start the stamped binary and wait for readiness.
	addr := reserveServeSignalTestAddr(t)
	// #nosec G204 -- binary was built by this test into its own temporary directory.
	process := exec.Command(binary, "serve")
	process.Env = append(os.Environ(),
		"BEAMFALL_ADDR="+addr,
		"BEAMFALL_DATA_DIR="+t.TempDir(),
		"BEAMFALL_DISCOVERY_ENABLED=false",
	)
	process.Stdout = io.Discard
	process.Stderr = io.Discard
	if err := process.Start(); err != nil {
		t.Fatalf("start stamped beamfall serve: %v", err)
	}
	t.Cleanup(func() {
		if process.ProcessState != nil {
			return
		}
		_ = process.Process.Kill()
		_ = process.Wait()
	})
	waitForServeSignalTestListener(t, addr)

	// 3. Bootstrap a MANAGER session on loopback (LAN claim) so we can read both
	// public serverInfo and admin-gated updateStatus.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	client := &http.Client{Timeout: 10 * time.Second, Jar: jar}
	setupReq, err := http.NewRequest(
		http.MethodPost,
		"http://"+addr+"/api/setup",
		bytes.NewBufferString(`{"deviceName":"version-smoke","profileName":"Smoke","adminPassword":"SmokePassword123!"}`),
	)
	if err != nil {
		t.Fatalf("new setup request: %v", err)
	}
	setupReq.Header.Set("Content-Type", "application/json")
	setupReq.Header.Set(auth.CSRFHeader, "1")
	setupResp, err := client.Do(setupReq)
	if err != nil {
		t.Fatalf("POST /api/setup: %v", err)
	}
	setupBody, _ := io.ReadAll(setupResp.Body)
	_ = setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/setup status = %d, body = %s", setupResp.StatusCode, setupBody)
	}

	// 4. Query Graph serverInfo.version and updateStatus.currentVersion.
	gqlReq, err := http.NewRequest(
		http.MethodPost,
		"http://"+addr+"/api/graphql",
		bytes.NewBufferString(`{"query":"{ serverInfo { version } updateStatus { currentVersion } }"}`),
	)
	if err != nil {
		t.Fatalf("new graphql request: %v", err)
	}
	gqlReq.Header.Set("Content-Type", "application/json")
	gqlReq.Header.Set(auth.CSRFHeader, "1")
	gqlResp, err := client.Do(gqlReq)
	if err != nil {
		t.Fatalf("POST /api/graphql: %v", err)
	}
	gqlBody, _ := io.ReadAll(gqlResp.Body)
	_ = gqlResp.Body.Close()
	if gqlResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/graphql status = %d, body = %s", gqlResp.StatusCode, gqlBody)
	}

	var gql struct {
		Data struct {
			ServerInfo struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
			UpdateStatus struct {
				CurrentVersion string `json:"currentVersion"`
			} `json:"updateStatus"`
		} `json:"data"`
		Errors []map[string]any `json:"errors"`
	}
	if err := json.Unmarshal(gqlBody, &gql); err != nil {
		t.Fatalf("decode graphql response: %v\n%s", err, gqlBody)
	}
	if len(gql.Errors) > 0 {
		t.Fatalf("graphql errors: %+v", gql.Errors)
	}
	if gql.Data.ServerInfo.Version != wantVersion {
		t.Fatalf("Graph serverInfo.version = %q, want %q", gql.Data.ServerInfo.Version, wantVersion)
	}
	if gql.Data.UpdateStatus.CurrentVersion != wantVersion {
		t.Fatalf("Graph updateStatus.currentVersion = %q, want %q", gql.Data.UpdateStatus.CurrentVersion, wantVersion)
	}
	if cliVersion.Version != gql.Data.ServerInfo.Version || cliVersion.Version != gql.Data.UpdateStatus.CurrentVersion {
		t.Fatalf("version mismatch: CLI=%q Graph=%q update=%q",
			cliVersion.Version, gql.Data.ServerInfo.Version, gql.Data.UpdateStatus.CurrentVersion)
	}
}
