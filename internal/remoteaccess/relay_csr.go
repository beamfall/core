package remoteaccess

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RelayCertificateRequest returns a PEM certificate signing request for host,
// signed by the identity key already in dir (typically <DataDir>/tls). It only
// reads: a certificate for a new key would be useless to paired clients, which
// pin the existing one.
func RelayCertificateRequest(dir, host string) ([]byte, error) {
	identity, err := loadSelfSigned(filepath.Join(dir, selfSignedCertFile), filepath.Join(dir, selfSignedKeyFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("this server has no identity yet; start it once, then run this command again")
	}
	if err != nil {
		return nil, fmt.Errorf("read the server identity: %w", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{host}}, identity.cert.PrivateKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}
