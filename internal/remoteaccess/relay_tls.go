package remoteaccess

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"strings"
)

var errRelayChain = errors.New("relay TLS certificate chain unavailable or invalid")

// RelayTLSConfig serves only the registered hostname on the relay backend.
// The issuer publishes certificates only. The local private key never moves.
// Disable resumption so a replaced or retired chain takes effect on each dial.
func (s *SelfSignedIdentity) RelayTLSConfig(host, path string) *tls.Config {
	return s.relayTLSConfig(host, path, nil)
}

func (s *SelfSignedIdentity) relayTLSConfig(host, path string, roots *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS12,
		NextProtos:             []string{"h2", "http/1.1"},
		SessionTicketsDisabled: true,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if host == "" || !strings.EqualFold(host, hello.ServerName) || strings.Contains(host, "*") {
				return nil, errRelayChain
			}
			certs, err := readRelayChain(path)
			if err != nil {
				return nil, errRelayChain
			}
			leaf := certs[0]
			if !bytes.Equal(leaf.RawSubjectPublicKeyInfo, s.leaf.RawSubjectPublicKeyInfo) ||
				!onlyRelayName(leaf, host) {
				return nil, errRelayChain
			}
			pool := x509.NewCertPool()
			for _, ca := range certs[1:] {
				pool.AddCert(ca)
			}
			chains, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: pool})
			if err != nil {
				return nil, errRelayChain
			}
			// Send only the selected verified path, excluding its trust anchor.
			// Unrelated certificates in a file must never reach remote clients.
			pair := &tls.Certificate{Leaf: leaf, PrivateKey: s.cert.PrivateKey, Certificate: [][]byte{leaf.Raw}}
			for i := 1; i < len(chains[0])-1; i++ {
				pair.Certificate = append(pair.Certificate, chains[0][i].Raw)
			}
			return pair, nil
		},
	}
}

// Check the raw SAN as well. x509.Certificate omits unsupported GeneralName
// types, which could otherwise reveal a second identity to a relay viewer.
func onlyRelayName(leaf *x509.Certificate, host string) bool {
	if leaf.IsCA || len(leaf.DNSNames) != 1 || !strings.EqualFold(leaf.DNSNames[0], host) ||
		(leaf.Subject.CommonName != "" && !strings.EqualFold(leaf.Subject.CommonName, host)) {
		return false
	}
	expected, err := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 2, Bytes: []byte(leaf.DNSNames[0])}})
	if err != nil {
		return false
	}
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 17}) {
			return bytes.Equal(expected, ext.Value)
		}
	}
	return false
}

func readRelayChain(path string) ([]*x509.Certificate, error) {
	raw, err := readRelayFile(path, nil)
	if err != nil {
		return nil, errRelayChain
	}
	return parseRelayChain(raw)
}

func readRelayFile(path string, beforeOpen func()) ([]byte, error) {
	// Renewal atomically replaces the file. Retry a changed inode once,
	// repeating all path checks before trusting the new descriptor.
	for range 2 {
		const limit = 128 << 10
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return nil, errRelayChain
		}
		if beforeOpen != nil {
			beforeOpen()
		}
		f, err := os.Open(path) // #nosec G304 -- operator-configured certificate path, checked against the descriptor below.
		if err != nil {
			return nil, errRelayChain
		}

		current, err := f.Stat()
		if err != nil || !current.Mode().IsRegular() {
			_ = f.Close()
			return nil, errRelayChain
		}
		if !os.SameFile(info, current) {
			if f.Close() != nil {
				return nil, errRelayChain
			}
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(f, limit+1))
		if closeErr := f.Close(); closeErr != nil || err != nil || len(raw) > limit {
			return nil, errRelayChain
		}
		return raw, nil
	}
	return nil, errRelayChain
}

func parseRelayChain(raw []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for raw = bytes.TrimSpace(raw); len(raw) > 0; raw = bytes.TrimSpace(raw) {
		if len(certs) >= 10 || !bytes.HasPrefix(raw, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, errRelayChain
		}
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || bytes.Count(raw[:len(raw)-len(rest)], []byte("-----BEGIN ")) != 1 {
			return nil, errRelayChain
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errRelayChain
		}
		certs = append(certs, cert)
		raw = rest
	}
	if len(certs) == 0 {
		return nil, errRelayChain
	}
	return certs, nil
}
