package remoteaccess

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRelayCertificateRequestIssuesUsableBundle(t *testing.T) {
	const host = "home.example.com"
	dir := t.TempDir()
	if _, err := RelayCertificateRequest(dir, host); err == nil {
		t.Fatal("a request without an identity was accepted")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the refused request created %v", entries)
	}
	identity, err := LoadOrCreateSelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, selfSignedKeyFile)
	before, err := os.ReadFile(keyPath) //nolint:gosec // path inside the test directory
	if err != nil {
		t.Fatal(err)
	}
	raw, err := RelayCertificateRequest(dir, host)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(keyPath); !bytes.Equal(before, after) || bytes.Contains(raw, []byte("PRIVATE")) { //nolint:gosec // path inside the test directory
		t.Fatal("the request changed or exposed the identity key")
	}
	block, _ := pem.Decode(raw)
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || request.CheckSignature() != nil || len(request.DNSNames) != 1 || request.DNSNames[0] != host {
		t.Fatalf("request = %+v, %v", request, err)
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: request.DNSNames, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, request.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if ca, err = x509.ParseCertificate(caDER); err != nil {
		t.Fatal(err)
	}
	roots.AddCert(ca)
	path := filepath.Join(dir, "chain.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	verifyRelayBundleHandshake(t, identity.relayTLSConfig(host, path, roots), roots, host, 2)
}
