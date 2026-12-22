package remoteaccess

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// feature:client-cert-pinning
func TestRelayTLSBundle(t *testing.T) {
	const host = "relay.example.org"
	dir := t.TempDir()
	identity, err := LoadOrCreateSelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	path := filepath.Join(dir, "chain.pem")
	cfg := identity.relayTLSConfig(host, path, roots)
	if !cfg.SessionTicketsDisabled {
		t.Fatal("resumption could bypass certificate renewal")
	}
	publish := func(content []byte) {
		t.Helper()
		if err := os.WriteFile(path+".next", content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".next", path); err != nil {
			t.Fatal(err)
		}
	}
	template := x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{host}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	issue := func(leaf x509.Certificate, pub any) []byte {
		t.Helper()
		raw, err := x509.CreateCertificate(rand.Reader, &leaf, ca, pub, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	}
	reject := func(sni string, server *tls.Config) {
		t.Helper()
		if cert, err := server.GetCertificate(&tls.ClientHelloInfo{ServerName: sni}); cert != nil || err == nil {
			t.Fatal("unusable relay identity accepted")
		}
	}
	reject(host, cfg)
	valid := issue(template, identity.leaf.PublicKey)
	publish(valid)
	reject("other.example.org", cfg)
	reject("", cfg)
	reject(host, identity.RelayTLSConfig(host, path))
	for _, serial := range []int64{2, 3} {
		template.SerialNumber = big.NewInt(serial)
		publish(issue(template, identity.leaf.PublicKey))
		verifyRelayBundleHandshake(t, cfg, roots, host, serial)
	}
	if !bytes.Equal(identity.TLSConfig().Certificates[0].Certificate[0], identity.leaf.Raw) {
		t.Fatal("relay certificate leaked into LAN config")
	}
	expired := template
	expired.NotAfter = now.Add(-time.Minute)
	extra := template
	extra.IPAddresses = []net.IP{net.IPv4(192, 168, 1, 1)}
	wrong := template
	wrong.DNSNames = []string{"*.example.org"}
	for _, bad := range [][]byte{
		issue(template, &caKey.PublicKey), issue(expired, identity.leaf.PublicKey), issue(extra, identity.leaf.PublicKey), issue(wrong, identity.leaf.PublicKey),
		append(valid, []byte("unexpected data")...), nil, bytes.Repeat([]byte{' '}, 129<<10),
	} {
		publish(bad)
		reject(host, cfg)
	}
}

func verifyRelayBundleHandshake(t *testing.T, cfg *tls.Config, roots *x509.CertPool, host string, serial int64) {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	deadline := time.Now().Add(5 * time.Second)
	_ = a.SetDeadline(deadline)
	_ = b.SetDeadline(deadline)
	serverDone := make(chan error, 1)
	go func() { serverDone <- tls.Server(a, cfg).Handshake() }()
	client := tls.Client(b, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: host})
	if err := client.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if client.ConnectionState().PeerCertificates[0].SerialNumber.Int64() != serial {
		t.Fatal("stale chain")
	}
}
