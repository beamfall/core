package config

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/privatetoken"
)

// A saved relay connection is three owner-only files in <DataDir>/secrets.
// relay-token is the file the relay client has always read. The connection file
// is written last and removed last: an interrupted save leaves no connection,
// and an interrupted removal leaves one that disconnect can still remove.
const (
	savedRelayFile      = "relay-connection.json"
	savedRelayCAFile    = "relay-ca.pem"
	savedRelayTokenFile = "relay-token"
	stagedRelayPrefix   = ".relay-"

	relayConnectionVersion    = 1
	relayConnectionCodePrefix = "beamfall-relay-1:"
	minRelaySecretBytes       = 32

	// MaxRelayConnectionBytes bounds the file or code an operator imports.
	MaxRelayConnectionBytes = 64 << 10
)

// ErrRelayConnectionExists reports that saving would replace another
// connection or a relay token written by hand.
var ErrRelayConnectionExists = errors.New("this server already has a different relay connection or relay token")

// RelayConnection is what the relay's setup tool hands to one home server.
type RelayConnection struct {
	Version  int    `json:"version"`
	Endpoint string `json:"endpoint"`
	Hostname string `json:"hostname"`
	CA       string `json:"ca"`
	Secret   string `json:"secret"`
}

// String keeps the secret out of logs and error messages.
func (c RelayConnection) String() string { return c.Hostname + " via " + c.Endpoint }

// GoString keeps the secret out of %#v output as well.
func (c RelayConnection) GoString() string { return c.String() }

// SavedRelay is the part of a saved connection that is not secret.
type SavedRelay struct {
	Version  int    `json:"version"`
	Endpoint string `json:"endpoint"`
	Hostname string `json:"hostname"`
}

// ParseRelayConnection reads a connection file or its one-line code. Its
// errors never quote the input, which holds a secret.
func ParseRelayConnection(raw []byte) (RelayConnection, error) {
	raw = bytes.TrimSpace(raw)
	if code, ok := bytes.CutPrefix(raw, []byte(relayConnectionCodePrefix)); ok {
		decoded, err := base64.RawURLEncoding.DecodeString(string(code))
		if err != nil {
			return RelayConnection{}, errors.New("the relay connection code is incomplete or damaged; copy it again")
		}
		raw = decoded
	}
	var c RelayConnection
	if err := decodeRelayJSON(raw, &c); err != nil {
		return RelayConnection{}, errors.New("this is not a relay connection; use the file or code from `beamfall-relay add-server`")
	}
	if err := (SavedRelay{c.Version, c.Endpoint, c.Hostname}).validate(); err != nil {
		return RelayConnection{}, err
	}
	if strings.TrimSpace(c.Secret) != c.Secret || len(c.Secret) < minRelaySecretBytes {
		return RelayConnection{}, fmt.Errorf("the relay connection secret must be at least %d bytes without surrounding spaces", minRelaySecretBytes)
	}
	if err := validateRelayCA([]byte(c.CA)); err != nil {
		return RelayConnection{}, err
	}
	return c, nil
}

func validateRelayCA(raw []byte) error {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return errors.New("the relay connection has no certificate authority")
	}
	if ca, err := x509.ParseCertificate(block.Bytes); err != nil || !ca.IsCA {
		return errors.New("the relay connection's certificate is not a certificate authority")
	}
	return nil
}

func decodeRelayJSON(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the connection")
	}
	return nil
}

func (s SavedRelay) validate() error {
	if s.Version != relayConnectionVersion {
		return fmt.Errorf("relay connection version %d is not supported; update Beamfall", s.Version)
	}
	host, port, err := net.SplitHostPort(s.Endpoint)
	if _, addrErr := netip.ParseAddr(host); err != nil || addrErr != nil && !validDNSLabels(strings.ToLower(host)) {
		return errors.New("the relay connection endpoint must be host:port, with a DNS name or IP address")
	}
	if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
		return errors.New("the relay connection endpoint must have a port from 1 to 65535")
	}
	if err := ValidateRelayHostname(s.Hostname); err != nil {
		return fmt.Errorf("the relay connection hostname %w", err)
	}
	return nil
}

// ValidateRelayHostname accepts one exact lowercase DNS name, the only form
// the relay routes by.
func ValidateRelayHostname(name string) error {
	if _, err := netip.ParseAddr(name); err == nil || !strings.Contains(name, ".") {
		return errors.New("must be a full name such as home.example.com")
	}
	if !validDNSLabels(name) {
		return errors.New("must be a lowercase DNS name such as home.example.com")
	}
	return nil
}

func validDNSLabels(name string) bool {
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	return len(name) <= 253
}

// StagedRelay is a complete connection written beside its final place, so it
// can be tried before it replaces anything.
type StagedRelay struct {
	secretsDir string
	dir        string
	connection RelayConnection
}

// StageRelayConnection writes the connection's files in a private directory
// under <dataDir>/secrets. The caller holds the server lock and calls Discard.
func StageRelayConnection(dataDir string, c RelayConnection) (*StagedRelay, error) {
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil { // #nosec G703 -- operator-chosen data directory
		return nil, fmt.Errorf("create the secrets directory: %w", err)
	}
	if err := removeStagedRelays(secretsDir); err != nil {
		return nil, fmt.Errorf("remove an interrupted relay connection: %w", err)
	}
	dir, err := os.MkdirTemp(secretsDir, stagedRelayPrefix)
	if err != nil {
		return nil, fmt.Errorf("prepare the relay connection: %w", err)
	}
	staged := &StagedRelay{secretsDir: secretsDir, dir: dir, connection: c}
	saved, err := json.Marshal(SavedRelay{c.Version, c.Endpoint, c.Hostname})
	if err == nil {
		err = errors.Join(
			privatetoken.Write(filepath.Join(dir, savedRelayTokenFile), []byte(c.Secret)),
			writeOwnerOnly(filepath.Join(dir, savedRelayCAFile), []byte(c.CA)),
			writeOwnerOnly(filepath.Join(dir, savedRelayFile), append(saved, '\n')),
		)
	}
	if err != nil {
		staged.Discard()
		return nil, fmt.Errorf("prepare the relay connection: %w", err)
	}
	return staged, nil
}

// Config returns the relay settings and secret directory of the staged copy.
func (s *StagedRelay) Config() (RelayConfig, string) {
	return RelayConfig{
		Endpoint:   s.connection.Endpoint,
		PublicHost: s.connection.Hostname,
		CAFile:     filepath.Join(s.dir, savedRelayCAFile),
		Transport:  RelayTransportAuto,
	}, s.dir
}

// Commit moves the staged files into place, the connection file last. It
// removes a previous connection file first, so an interrupted replacement never
// pairs the new secret with the old relay.
func (s *StagedRelay) Commit() error {
	if err := os.Remove(filepath.Join(s.secretsDir, savedRelayFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("save the relay connection: %w", err)
	}
	syncDir(s.secretsDir)
	for _, name := range []string{savedRelayTokenFile, savedRelayCAFile, savedRelayFile} {
		if err := os.Rename(filepath.Join(s.dir, name), filepath.Join(s.secretsDir, name)); err != nil {
			return fmt.Errorf("save the relay connection: %w", err)
		}
		syncDir(s.secretsDir)
	}
	return nil
}

// Discard removes whatever is left of the staged copy.
func (s *StagedRelay) Discard() { _ = os.RemoveAll(s.dir) }

// removeStagedRelays removes the copies a killed connect left behind; they hold
// a secret. The caller holds the server lock, so none is in use.
func removeStagedRelays(secretsDir string) error {
	entries, err := os.ReadDir(secretsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), stagedRelayPrefix) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(secretsDir, entry.Name()))) // #nosec G703 -- own prefix in the operator's data directory
		}
	}
	return err
}

// CheckRelayConnectionReplace returns ErrRelayConnectionExists when saving c
// would replace a different connection, a damaged one or a hand-written token.
func CheckRelayConnectionReplace(dataDir string, c RelayConnection) error {
	saved, found, err := LoadSavedRelay(dataDir)
	if err != nil || found && (saved.Endpoint != c.Endpoint || saved.Hostname != c.Hostname) {
		return ErrRelayConnectionExists
	}
	for name, want := range map[string]string{savedRelayTokenFile: c.Secret, savedRelayCAFile: c.CA} {
		read := os.ReadFile
		if name == savedRelayTokenFile {
			read = privatetoken.ReadSaved
		}
		current, err := read(filepath.Join(dataDir, "secrets", name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if errors.Is(err, privatetoken.ErrPrivateToken) {
			return ErrRelayConnectionExists
		}
		if err != nil {
			return err
		}
		if string(bytes.TrimSpace(current)) != strings.TrimSpace(want) {
			return ErrRelayConnectionExists
		}
	}
	return nil
}

// LoadSavedRelay checks the whole saved connection and returns the part that is
// not secret. found is false when there is none.
func LoadSavedRelay(dataDir string) (saved SavedRelay, found bool, err error) {
	secretsDir := filepath.Join(dataDir, "secrets")
	raw, err := os.ReadFile(filepath.Join(secretsDir, savedRelayFile)) // #nosec G304 G703 -- fixed name in the operator's data directory
	if errors.Is(err, os.ErrNotExist) {
		return SavedRelay{}, false, nil
	}
	if err == nil {
		if err = decodeRelayJSON(raw, &saved); err == nil {
			err = errors.Join(saved.validate(), checkSavedRelaySecrets(secretsDir))
		}
	}
	if err != nil {
		return SavedRelay{}, true, fmt.Errorf("the saved relay connection cannot be used (%w); remove it with `beamfall relay disconnect`", err)
	}
	return saved, true, nil
}

func checkSavedRelaySecrets(secretsDir string) error {
	ca, err := os.ReadFile(filepath.Join(secretsDir, savedRelayCAFile)) // #nosec G304 G703 -- fixed name in the operator's data directory
	if err == nil {
		err = validateRelayCA(ca)
	}
	secret, secretErr := privatetoken.ReadSaved(filepath.Join(secretsDir, savedRelayTokenFile))
	if secretErr == nil && len(bytes.TrimSpace(secret)) < minRelaySecretBytes {
		secretErr = errors.New("the relay secret is incomplete")
	}
	return errors.Join(err, secretErr)
}

// RemoveSavedRelay removes the saved connection, damaged or not, with its
// secret and certificate authority. It reports false, and leaves a
// hand-written relay token alone, when no connection is saved.
func RemoveSavedRelay(dataDir string) (bool, error) {
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := removeStagedRelays(secretsDir); err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(secretsDir, savedRelayFile)); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, name := range []string{savedRelayTokenFile, savedRelayCAFile, savedRelayFile} {
		if err := os.Remove(filepath.Join(secretsDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		syncDir(secretsDir)
	}
	return true, nil
}

// useSavedRelay fills the relay settings from the saved connection when no
// endpoint is configured. The secret belongs to the saved hostname, so the
// endpoint, hostname and certificate authority are used together.
func (cfg *Config) useSavedRelay() error {
	relay := &cfg.RemoteAccess.Relay
	if relay.Endpoint == "" {
		saved, found, err := LoadSavedRelay(cfg.DataDir)
		if err != nil {
			return err
		}
		if found {
			if relay.PublicHost != "" && !strings.EqualFold(relay.PublicHost, saved.Hostname) {
				return fmt.Errorf("the relay public host %q differs from the saved relay connection for %s; remove BEAMFALL_RELAY_PUBLIC_HOST or --relay-public-host", relay.PublicHost, saved.Hostname)
			}
			if relay.CAFile != "" {
				return errors.New("the saved relay connection has its own certificate authority; remove BEAMFALL_RELAY_CA or --relay-ca")
			}
			relay.Endpoint = saved.Endpoint
			relay.PublicHost = saved.Hostname
			relay.CAFile = filepath.Join(cfg.DataDir, "secrets", savedRelayCAFile)
		}
	}
	return relay.validateTLSBundle()
}

func (r RelayConfig) validateTLSBundle() error {
	if r.TLSBundle != "" && (r.PublicHost == "" || r.Endpoint == "") {
		return errors.New("relay TLS bundle requires a relay endpoint and relay public host; connect with `beamfall relay connect`, or remove BEAMFALL_RELAY_TLS_BUNDLE or --relay-tls-bundle")
	}
	return nil
}

func writeOwnerOnly(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 G703 -- fixed name in a new private directory
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}
