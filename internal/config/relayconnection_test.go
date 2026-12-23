package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testRelayConnection(t *testing.T) RelayConnection {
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
	return RelayConnection{
		Version: 1, Endpoint: "relay.example.com:9443", Hostname: "home.example.com",
		CA:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		Secret: "test-only-relay-secret-0123456789abcdef",
	}
}

func saveRelay(t *testing.T, dataDir string, c RelayConnection) {
	t.Helper()
	staged, err := StageRelayConnection(dataDir, c)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Discard()
	if err := staged.Commit(); err != nil {
		t.Fatal(err)
	}
}

func noEnv(string) (string, bool) { return "", false }

func TestParseRelayConnection(t *testing.T) {
	good := testRelayConnection(t)
	encode := func(change func(*RelayConnection)) []byte {
		c := good
		change(&c)
		raw, err := json.Marshal(c) //nolint:gosec // fake test secret
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	file := encode(func(*RelayConnection) {})
	code := []byte("\n" + relayConnectionCodePrefix + base64.RawURLEncoding.EncodeToString(file) + "\n")
	for name, raw := range map[string][]byte{"file": file, "code": code} {
		if got, err := ParseRelayConnection(raw); err != nil || got != good {
			t.Fatalf("%s: %v, %v", name, got, err)
		}
	}
	for name, raw := range map[string][]byte{
		"empty":          nil,
		"truncated code": code[:len(code)/2],
		"trailing data":  append(append([]byte{}, file...), "{}"...),
		"unknown field":  []byte(strings.Replace(string(file), "{", `{"extra":1,`, 1)),
		"version":        encode(func(c *RelayConnection) { c.Version = 2 }),
		"endpoint":       encode(func(c *RelayConnection) { c.Endpoint = "relay.example.com" }),
		"endpoint host":  encode(func(c *RelayConnection) { c.Endpoint = "not a host!:9443" }),
		"spaced host":    encode(func(c *RelayConnection) { c.Endpoint = " relay.example.com:9443" }),
		"port":           encode(func(c *RelayConnection) { c.Endpoint = "relay.example.com:0" }),
		"hostname":       encode(func(c *RelayConnection) { c.Hostname = "*.example.com" }),
		"address":        encode(func(c *RelayConnection) { c.Hostname = "192.0.2.1" }),
		"short secret":   encode(func(c *RelayConnection) { c.Secret = "short-secret" }),
		"ca":             encode(func(c *RelayConnection) { c.CA = "none" }),
	} {
		_, err := ParseRelayConnection(raw)
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else if strings.Contains(err.Error(), good.Secret) || strings.Contains(err.Error(), "short-secret") {
			t.Errorf("%s: the error quotes the secret", name)
		}
	}
	for _, endpoint := range []string{"Relay.example.com:9443", "relay:9443", "192.0.2.1:9443", "[2001:db8::1]:9443"} {
		if _, err := ParseRelayConnection(encode(func(c *RelayConnection) { c.Endpoint = endpoint })); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	if shown := fmt.Sprintf("%v %+v %#v", good, good, good); strings.Contains(shown, good.Secret) {
		t.Fatal("formatting shows the secret")
	}
}

func TestSavedRelayConnectionAtStartup(t *testing.T) {
	dir, c := t.TempDir(), testRelayConnection(t)
	saveRelay(t, dir, c)
	secrets := filepath.Join(dir, "secrets")
	entries, err := os.ReadDir(secrets)
	if err != nil || len(entries) != 3 {
		t.Fatalf("secrets = %v, %v", entries, err)
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v, %v", entry.Name(), info.Mode(), err)
		}
	}

	cfg, err := Load([]string{"--data-dir", dir, "--relay-tls-bundle", "chain.pem"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	relay := cfg.RemoteAccess.Relay
	if relay.Endpoint != c.Endpoint || relay.PublicHost != c.Hostname || relay.CAFile != filepath.Join(secrets, savedRelayCAFile) || relay.TLSBundle != "chain.pem" {
		t.Fatalf("relay = %+v", relay)
	}

	// The public domain is a different, direct hostname; the saved one wins.
	cfg, err = Load([]string{"--data-dir", dir, "--public-domain", "media.example.org"}, noEnv)
	if err != nil || cfg.RemoteAccess.Relay.PublicHost != c.Hostname {
		t.Fatalf("relay = %+v, %v", cfg.RemoteAccess.Relay, err)
	}

	// An explicit endpoint ignores the whole saved connection.
	cfg, err = Load([]string{"--data-dir", dir, "--relay-endpoint", "other.example.org:9443", "--relay-public-host", "tv.example.org"}, noEnv)
	if err != nil || cfg.RemoteAccess.Relay.Endpoint != "other.example.org:9443" || cfg.RemoteAccess.Relay.PublicHost != "tv.example.org" || cfg.RemoteAccess.Relay.CAFile != "" {
		t.Fatalf("relay = %+v, %v", cfg.RemoteAccess.Relay, err)
	}

	for _, args := range [][]string{{"--relay-public-host", "tv.example.org"}, {"--relay-ca", "ca.pem"}} {
		if _, err := Load(append([]string{"--data-dir", dir}, args...), noEnv); err == nil || !strings.Contains(err.Error(), args[0]) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, name := range []string{savedRelayTokenFile, savedRelayCAFile, savedRelayFile} {
		path := filepath.Join(secrets, name)
		good, err := os.ReadFile(path) //nolint:gosec // path inside the test directory
		if err != nil {
			t.Fatal(err)
		}
		refused := func(state string) {
			t.Helper()
			if _, err := Load([]string{"--data-dir", dir}, noEnv); err == nil || !strings.Contains(err.Error(), "relay disconnect") || strings.Contains(err.Error(), c.Secret) {
				t.Fatalf("%s %s: %v", state, name, err)
			}
		}
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused("damaged")
		if name != savedRelayFile {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			refused("missing")
		}
		if name != savedRelayFile { // left damaged for the removal below
			if err := os.WriteFile(path, good, 0o600); err != nil { //nolint:gosec // path inside the test directory
				t.Fatal(err)
			}
		}
	}
	// A killed connect leaves its private copy behind.
	if err := os.Mkdir(filepath.Join(secrets, stagedRelayPrefix+"stale"), 0o700); err != nil {
		t.Fatal(err)
	}
	if removed, err := RemoveSavedRelay(dir); !removed || err != nil {
		t.Fatalf("remove = %v, %v", removed, err)
	}
	if entries, _ := os.ReadDir(secrets); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
	if cfg, err = Load([]string{"--data-dir", dir}, noEnv); err != nil || cfg.RemoteAccess.RelayConfigured() {
		t.Fatalf("after removal: %+v, %v", cfg.RemoteAccess.Relay, err)
	}
	if _, err := Load([]string{"--data-dir", dir, "--relay-tls-bundle", "chain.pem"}, noEnv); err == nil || !strings.Contains(err.Error(), "remove BEAMFALL_RELAY_TLS_BUNDLE or --relay-tls-bundle") {
		t.Fatalf("a relay certificate without a relay: %v", err)
	}
}

func TestRelayConnectionReplaceNeedsConsent(t *testing.T) {
	dir, c := t.TempDir(), testRelayConnection(t)
	if err := CheckRelayConnectionReplace(dir, c); err != nil {
		t.Fatal(err)
	}
	secrets := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(secrets, savedRelayTokenFile)
	if err := os.WriteFile(token, []byte("written-by-hand"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckRelayConnectionReplace(dir, c); !errors.Is(err, ErrRelayConnectionExists) {
		t.Fatalf("hand-written token: %v", err)
	}
	if removed, err := RemoveSavedRelay(dir); removed || err != nil {
		t.Fatalf("remove = %v, %v", removed, err)
	}
	if raw, err := os.ReadFile(token); err != nil || string(raw) != "written-by-hand" { //nolint:gosec // path inside the test directory
		t.Fatalf("hand-written token = %q, %v", raw, err)
	}

	saveRelay(t, dir, c)
	if err := CheckRelayConnectionReplace(dir, c); err != nil {
		t.Fatalf("same connection: %v", err)
	}
	for _, change := range []func(*RelayConnection){
		func(c *RelayConnection) { c.Endpoint = "other.example.org:9443" },
		func(c *RelayConnection) { c.Hostname = "tv.example.com" },
		func(c *RelayConnection) { c.Secret += "x" },
		func(c *RelayConnection) { c.CA += "x" },
	} {
		other := c
		change(&other)
		if err := CheckRelayConnectionReplace(dir, other); !errors.Is(err, ErrRelayConnectionExists) {
			t.Errorf("%v: %v", other, err)
		}
	}
}

// The data directory's name is not a pattern: cleanup touches only that directory.
func TestStagedRelayCleanupTakesTheDirectoryLiterally(t *testing.T) {
	parent := t.TempDir()
	stale := func(name string) string {
		dir := filepath.Join(parent, name, stagedRelayPrefix+"stale")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	other := stale("media1")
	for _, name := range []string{"media[1]", "media["} {
		own := stale(name)
		if err := removeStagedRelays(filepath.Join(parent, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(own); !os.IsNotExist(err) {
			t.Fatalf("%s: the stale copy is still there: %v", name, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("another data directory lost its copy: %v", err)
	}
	if err := removeStagedRelays(filepath.Join(parent, "missing")); err != nil {
		t.Fatal(err)
	}
}
