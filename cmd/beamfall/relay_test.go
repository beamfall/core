package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/remoteaccess"
	"github.com/beamfall/core/internal/store/storetest"
)

const testRelaySecret = "test-only-relay-secret-0123456789abcdef"

func relayConnectionFile(t *testing.T, endpoint, hostname string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(config.RelayConnection{ //nolint:gosec // fake secret in a test connection file
		Version: 1, Endpoint: endpoint, Hostname: hostname, Secret: testRelaySecret,
		CA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRelayCommand(t *testing.T) {
	t.Setenv("BEAMFALL_RELAY_ENDPOINT", "")
	dataDir := storetest.MigratedDataDir(t)
	secrets := filepath.Join(dataDir, "secrets")
	run := func(stdin string, args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		args = append([]string{args[0], "--data-dir", dataDir}, args[1:]...)
		err := relayCommand(context.Background(), args, strings.NewReader(stdin), &out)
		if strings.Contains(out.String(), testRelaySecret) || err != nil && strings.Contains(err.Error(), testRelaySecret) {
			t.Fatalf("%v shows the secret", args)
		}
		return out.String(), err
	}
	want := func(wantOut, wantErr, stdin string, args ...string) {
		t.Helper()
		out, err := run(stdin, args...)
		if wantErr == "" && err != nil || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Fatalf("%v error = %v, want %q", args, err, wantErr)
		}
		if !strings.Contains(out, wantOut) {
			t.Fatalf("%v output = %q, want %q", args, out, wantOut)
		}
	}

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := closed.Addr().String()
	_ = closed.Close()
	home := relayConnectionFile(t, endpoint, "home.example.com")
	other := relayConnectionFile(t, endpoint, "tv.example.com")

	want("No relay connection", "", "", "status")
	want("", "nothing was saved", home, "connect", "-")
	if entries, _ := os.ReadDir(secrets); len(entries) != 0 {
		t.Fatalf("a refused connection left %v", entries)
	}

	release, err := lockOfflineDataDir(dataDir, false)
	if err != nil {
		t.Fatal(err)
	}
	want("", errOfflineServerRunning.Error(), home, "connect", "--no-check", "-")
	release()

	file := filepath.Join(t.TempDir(), "home.json")
	if err := os.WriteFile(file, []byte(home), 0o600); err != nil {
		t.Fatal(err)
	}
	want("Saved.", "", "", "connect", "--no-check", file)
	want("Saved.", "", home, "connect", "--no-check", "-")
	want("home.example.com", "", "", "status")
	want("", "--replace", other, "connect", "--no-check", "-")
	want("home.example.com", "", "", "status")
	want("hostname changed from home.example.com", "", other, "connect", "--no-check", "--replace", "-")
	want("tv.example.com", "", "", "status")
	want("", "nothing was saved", home, "connect", "--replace", "-")
	want("tv.example.com", "", "", "status")

	want("", "no identity yet", "", "certificate-request")
	if _, err := remoteaccess.LoadOrCreateSelfSigned(filepath.Join(dataDir, "tls")); err != nil {
		t.Fatal(err)
	}
	want("BEGIN CERTIFICATE REQUEST", "", "", "certificate-request")
	want("", "--hostname must be", "", "certificate-request", "--hostname", "*.example.com")

	want("BEAMFALL_RELAY_TLS_BUNDLE", "", "", "disconnect")
	want("No relay connection", "", "", "disconnect")
	if entries, _ := os.ReadDir(secrets); len(entries) != 0 {
		t.Fatalf("disconnect left %v", entries)
	}

	want("", "command line", "", "connect", "beamfall-relay-1:"+testRelaySecret)
	want("", "command line", "", "connect", home)
	want("", "cannot open", "", "connect", testRelaySecret)
	want("", "takes no arguments", "", "status", testRelaySecret)
	want("", "unknown relay subcommand", "", testRelaySecret)
	for name, value := range map[string]string{"BEAMFALL_RELAY_CA": "ca.pem", "BEAMFALL_RELAY_PUBLIC_HOST": "tv.example.com"} {
		t.Setenv(name, value)
		want("", name, home, "connect", "--no-check", "-")
		t.Setenv(name, "")
	}
	t.Setenv("BEAMFALL_RELAY_ENDPOINT", "relay.example.org:9443")
	want("", "BEAMFALL_RELAY_ENDPOINT", home, "connect", "--no-check", "-")
	want("", "name the relay hostname", "", "certificate-request")
	t.Setenv("BEAMFALL_RELAY_PUBLIC_HOST", "configured.example.com")
	out, err := run("", "certificate-request")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(out))
	if request, err := x509.ParseCertificateRequest(block.Bytes); err != nil || len(request.DNSNames) != 1 || request.DNSNames[0] != "configured.example.com" {
		t.Fatalf("request = %+v, %v", request, err)
	}
	t.Setenv("BEAMFALL_RELAY_PUBLIC_HOST", "")

	dataDir = t.TempDir()
	t.Setenv("BEAMFALL_RELAY_ENDPOINT", "")
	if _, err := run(home, "connect", "--no-check", "-"); err == nil {
		t.Fatal("a directory without Beamfall data was accepted")
	}
	if entries, _ := os.ReadDir(dataDir); len(entries) != 0 {
		t.Fatalf("the refused directory now holds %v", entries)
	}
}
