// Package signatureagility defines the versioned extension container used to
// introduce additional signatures without weakening an owning protocol's
// existing acceptance policy.
package signatureagility

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

const (
	Version1 = 1

	AlgorithmEd25519 = "Ed25519"
	AlgorithmMLDSA65 = "ML-DSA-65"

	DomainReleaseManifest           = "beamfall.release-manifest.v1"
	DomainPluginArtifact            = "beamfall.plugin-artifact.v1"
	DomainIntegrationWorkerArtifact = "beamfall.integration-worker-artifact.v1"

	MaxEntries     = 4
	MaxKeyIDBytes  = 128
	MaxEncodedSize = 24 << 10
)

const signingDomain = "beamfall-signature-agility-v1\x00"

var ErrInvalidContainer = errors.New("signature agility: invalid container")

// Entry is one detached signature. Signature is unpadded base64url.
type Entry struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"`
}

// Container is a canonical ordered set of signatures over one owning
// protocol's existing canonical payload.
type Container struct {
	Version    int     `json:"version"`
	Signatures []Entry `json:"signatures"`
}

// UnmarshalJSON makes an optional Container field a strict extension seam:
// present malformed extensions fail the owning document's decode.
func (c *Container) UnmarshalJSON(raw []byte) error {
	parsed, err := parse(raw, true)
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// MarshalJSON emits only the canonical representation.
func (c Container) MarshalJSON() ([]byte, error) {
	type plain Container
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(plain(c))
}

// Parse rejects non-canonical JSON, duplicate keys, unknown fields and invalid
// signature entries before any cryptographic work.
func Parse(raw []byte) (Container, error) {
	return parse(raw, true)
}

func parse(raw []byte, requireCanonical bool) (Container, error) {
	if len(raw) == 0 || len(raw) > MaxEncodedSize {
		return Container{}, invalid("encoded size")
	}
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return Container{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	type plain Container
	var decoded plain
	if err := decoder.Decode(&decoded); err != nil {
		return Container{}, invalid("JSON")
	}
	container := Container(decoded)
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Container{}, invalid("trailing JSON")
	}
	if err := container.Validate(); err != nil {
		return Container{}, err
	}
	if requireCanonical {
		canonical, err := container.MarshalCanonical()
		if err != nil || !bytes.Equal(raw, canonical) {
			return Container{}, invalid("non-canonical encoding")
		}
	}
	return container, nil
}

// MarshalCanonical validates and returns the one accepted JSON encoding.
func (c Container) MarshalCanonical() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	type plain Container
	raw, err := json.Marshal(plain(c))
	if err != nil {
		return nil, fmt.Errorf("%w: encode: %v", ErrInvalidContainer, err)
	}
	if len(raw) > MaxEncodedSize {
		return nil, invalid("encoded size")
	}
	return raw, nil
}

// Validate checks structural bounds, exact signature sizes and strict
// algorithm/key ordering. Callers must not sort attacker-controlled entries:
// rejecting reordering keeps the wire encoding non-malleable.
func (c Container) Validate() error {
	if c.Version != Version1 {
		return invalid("version")
	}
	if len(c.Signatures) == 0 || len(c.Signatures) > MaxEntries {
		return invalid("signature count")
	}
	previous := ""
	for _, entry := range c.Signatures {
		if entry.Algorithm != AlgorithmEd25519 && entry.Algorithm != AlgorithmMLDSA65 {
			return invalid("algorithm")
		}
		if !validKeyID(entry.KeyID) {
			return invalid("key id")
		}
		orderKey := entry.Algorithm + "\x00" + entry.KeyID
		if previous != "" && orderKey <= previous {
			return invalid("signature order")
		}
		previous = orderKey
		signature, err := base64.RawURLEncoding.DecodeString(entry.Signature)
		if err != nil || base64.RawURLEncoding.EncodeToString(signature) != entry.Signature {
			return invalid("signature encoding")
		}
		want := ed25519.SignatureSize
		if entry.Algorithm == AlgorithmMLDSA65 {
			want = mldsa.MLDSA65SignatureSize
		}
		if len(signature) != want {
			return invalid("signature size")
		}
	}
	return nil
}

// CanonicalEntries returns a defensive copy ordered for construction. It is
// intended for trusted writers; parsers reject rather than normalize order.
func CanonicalEntries(entries []Entry) []Entry {
	result := append([]Entry(nil), entries...)
	sort.Slice(result, func(i, j int) bool {
		if result[i].Algorithm != result[j].Algorithm {
			return result[i].Algorithm < result[j].Algorithm
		}
		return result[i].KeyID < result[j].KeyID
	})
	return result
}

// SigningInput domain-separates the extension from every owning protocol and
// binds the algorithm and key ID. Each variable field is length-prefixed.
func SigningInput(protocolDomain, algorithm, keyID string, payload []byte) ([]byte, error) {
	if !validProtocolDomain(protocolDomain) {
		return nil, invalid("protocol domain")
	}
	if signatureSize(algorithm) == 0 || !validKeyID(keyID) {
		return nil, invalid("signing identity")
	}
	var out bytes.Buffer
	out.WriteString(signingDomain)
	writeField(&out, []byte{Version1})
	writeField(&out, []byte(protocolDomain))
	writeField(&out, []byte(algorithm))
	writeField(&out, []byte(keyID))
	writeField(&out, payload)
	return out.Bytes(), nil
}

func validProtocolDomain(value string) bool {
	switch value {
	case DomainReleaseManifest, DomainPluginArtifact, DomainIntegrationWorkerArtifact:
		return true
	default:
		return false
	}
}

func validKeyID(value string) bool {
	if value == "" || len(value) > MaxKeyIDBytes {
		return false
	}
	for i := range len(value) {
		character := value[i]
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') {
			continue
		}
		switch character {
		case '-', '.', '_', ':', '/', '@':
			continue
		default:
			return false
		}
	}
	return true
}

// VerifyEd25519 verifies one extension entry. It does not change any owning
// protocol's acceptance policy.
func VerifyEd25519(protocolDomain string, payload []byte, entry Entry, key ed25519.PublicKey) error {
	if entry.Algorithm != AlgorithmEd25519 || len(key) != ed25519.PublicKeySize {
		return invalid("Ed25519 verification identity")
	}
	if err := (Container{Version: Version1, Signatures: []Entry{entry}}).Validate(); err != nil {
		return err
	}
	signature, err := base64.RawURLEncoding.DecodeString(entry.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return invalid("Ed25519 signature")
	}
	input, err := SigningInput(protocolDomain, entry.Algorithm, entry.KeyID, payload)
	if err != nil {
		return err
	}
	if !ed25519.Verify(key, input, signature) {
		return invalid("Ed25519 verification")
	}
	return nil
}

// VerifyMLDSA65 verifies one optional extension entry without making it an
// acceptance requirement for any owning protocol.
func VerifyMLDSA65(protocolDomain string, payload []byte, entry Entry, key *mldsa.PublicKey) error {
	if entry.Algorithm != AlgorithmMLDSA65 || key == nil {
		return invalid("ML-DSA-65 verification identity")
	}
	if err := (Container{Version: Version1, Signatures: []Entry{entry}}).Validate(); err != nil {
		return err
	}
	signature, err := base64.RawURLEncoding.DecodeString(entry.Signature)
	if err != nil || len(signature) != mldsa.MLDSA65SignatureSize {
		return invalid("ML-DSA-65 signature")
	}
	input, err := SigningInput(protocolDomain, entry.Algorithm, entry.KeyID, payload)
	if err != nil {
		return err
	}
	if err := mldsa.Verify(key, input, signature, nil); err != nil {
		return invalid("ML-DSA-65 verification")
	}
	return nil
}

func signatureSize(algorithm string) int {
	switch algorithm {
	case AlgorithmEd25519:
		return ed25519.SignatureSize
	case AlgorithmMLDSA65:
		return mldsa.MLDSA65SignatureSize
	default:
		return 0
	}
}

func writeField(out *bytes.Buffer, value []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	out.Write(size[:])
	out.Write(value)
}

func invalid(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidContainer, reason)
}

func rejectDuplicateJSONKeys(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := scanJSONValue(decoder); err != nil {
		return invalid("duplicate or malformed JSON")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return invalid("trailing JSON")
	}
	return nil
}

// RejectDuplicateJSONKeys rejects duplicate object members at every nesting
// level. Owning protocols use it before decoding an optional Container field
// so two JSON implementations cannot disagree about which extension value was
// presented.
func RejectDuplicateJSONKeys(raw []byte) error {
	return rejectDuplicateJSONKeys(raw)
}

func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("non-string object key")
			}
			if _, duplicate := seen[key]; duplicate {
				return errors.New("duplicate object key")
			}
			seen[key] = struct{}{}
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}

// SignMLDSA65 signs the same framed input as VerifyMLDSA65.
func SignMLDSA65(domain, id string, payload []byte, key *mldsa.PrivateKey) (Entry, error) {
	input, err := SigningInput(domain, AlgorithmMLDSA65, id, payload)
	if err != nil {
		return Entry{}, err
	}
	sig, err := key.Sign(nil, input, nil)
	if err != nil {
		return Entry{}, err
	}
	if len(sig) != mldsa.MLDSA65SignatureSize {
		return Entry{}, invalid("expected ML-DSA-65 key")
	}
	return Entry{Algorithm: AlgorithmMLDSA65, KeyID: id, Signature: base64.RawURLEncoding.EncodeToString(sig)}, nil
}

// RequireMLDSA65 looks up a trusted identity, never a key supplied by the signer.
func (c *Container) RequireMLDSA65(domain, id string, payload []byte, key *mldsa.PublicKey) error {
	if c != nil {
		if err := c.Validate(); err != nil {
			return err
		}
		for _, entry := range c.Signatures {
			if entry.Algorithm == AlgorithmMLDSA65 && entry.KeyID == id {
				return VerifyMLDSA65(domain, payload, entry, key)
			}
		}
	}
	return invalid("missing required ML-DSA-65 signature")
}
