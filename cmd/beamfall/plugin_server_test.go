package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/plugin-sdk/catalogindex"
)

func buildCLITestCatalog(t *testing.T, priv ed25519.PrivateKey, keyID string) []byte {
	t.Helper()
	_, reviewer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const license = "LicenseRef-Test-Fixture"
	const reviewerID = "Test fixture reviewer (not a real person)"
	policy, err := catalogindex.SignPolicy(catalogindex.Policy{
		PolicyID:              "TEST-FIXTURE-POLICY-not-for-production",
		IssuedAt:              time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		Licenses:              []catalogindex.PolicyLicense{{Expression: license}},
		Reviewers:             []catalogindex.PolicyReviewer{{KeyID: "reviewer", Identity: reviewerID, PublicKey: base64.RawURLEncoding.EncodeToString(reviewer.Public().(ed25519.PublicKey))}},
		AttestationMaxAgeDays: 365,
	}, keyID, priv)
	if err != nil {
		t.Fatal(err)
	}
	policyDigest, err := catalogindex.PolicyDigest(policy.Policy)
	if err != nil {
		t.Fatal(err)
	}
	entry := catalogindex.Entry{
		PluginID:       "music",
		Version:        "1.0.0",
		SDKFloor:       "0.4.0",
		SDKCeiling:     "0.5.1",
		ArtifactSHA256: strings.Repeat("a", 64),
		DeliveryRef:    "music-1.0.0.tar.gz",
		Legal: catalogindex.Legal{
			LicenseExpression: license,
			Notices:           []catalogindex.Notice{{Path: "LICENSE", SHA256: strings.Repeat("b", 64)}},
			SourceRepository:  "https://example.invalid/fixture/music",
			SourceCommit:      strings.Repeat("c", 40),
			SourceSHA256:      strings.Repeat("d", 64),
			ProvenanceSHA256:  strings.Repeat("e", 64),
			RightsAttestation: catalogindex.RightsAttestation{
				ReviewerKeyID:    "reviewer",
				ReviewerIdentity: reviewerID,
				ReviewedAt:       time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC),
				Disposition:      catalogindex.DispositionApproved,
			},
		},
	}
	entry.Legal.RightsAttestation, err = catalogindex.SignRightsAttestation(entry, policyDigest, reviewer)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := catalogindex.SignIndex(catalogindex.Index{
		SchemaVersion: catalogindex.SchemaVersion,
		Sequence:      1,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		Entries:       []catalogindex.Entry{entry},
	}, policy, keyID, priv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPluginServerCommandServesAndShutsDown(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	catalogBytes := buildCLITestCatalog(t, priv, "reg-cli")
	catalogPath := filepath.Join(t.TempDir(), "catalog-index.v2.json")
	if err := os.WriteFile(catalogPath, catalogBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addrCh := make(chan net.Addr, 1)
	errCh := make(chan error, 1)
	keyArg := "reg-cli=" + base64.RawURLEncoding.EncodeToString(pub)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		errCh <- runPluginServer(
			ctx,
			[]string{"--listen", "127.0.0.1:0", "--catalog", catalogPath, "--trusted-key", keyArg},
			func(string) string { return "" },
			io.Discard,
			logger,
			func(a net.Addr) { addrCh <- a },
		)
	}()

	var addr net.Addr
	select {
	case addr = <-addrCh:
	case err := <-errCh:
		t.Fatalf("runPluginServer exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for plugin-server to listen")
	}

	resp, err := http.Get("http://" + addr.String() + "/catalog-index.v2.json") // #nosec G107 -- local loopback test server
	if err != nil {
		t.Fatalf("GET catalog: %v", err)
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(body, catalogBytes) {
		t.Fatalf("GET catalog status=%d err=%v bytesMatch=%v", resp.StatusCode, readErr, bytes.Equal(body, catalogBytes))
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("runPluginServer shutdown error: %v", err)
	}
}

func TestPluginServerCommandHelpAndInvalidKey(t *testing.T) {
	var buf bytes.Buffer
	if err := runWithOutput(context.Background(), []string{"plugin-server", "--help"}, &buf); err != nil {
		t.Fatalf("plugin-server --help: %v", err)
	}
	if !strings.Contains(buf.String(), "--catalog") {
		t.Fatalf("help output missing --catalog: %q", buf.String())
	}
	err := runPluginServer(
		context.Background(),
		nil,
		func(k string) string {
			if k == "BEAMFALL_PLUGIN_SERVER_TRUSTED_KEYS" {
				return "bad-entry-without-equals"
			}
			return ""
		},
		io.Discard,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
	)
	if err == nil {
		t.Fatal("expected error for invalid BEAMFALL_PLUGIN_SERVER_TRUSTED_KEYS")
	}
}
