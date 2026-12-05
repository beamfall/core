//go:build ignore

// generate_mldsa65 deterministically regenerates the cross-language ML-DSA-65
// vector. Run it from the repository root and redirect stdout to
// contracts/signature-agility/v1/mldsa65-vector.json.
package main

import (
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"

	"github.com/beamfall/core/internal/signatureagility"
)

const payload = `{"version":"1.2.3","channel":"stable","artifacts":[]}`

func main() {
	seed := make([]byte, mldsa.PrivateKeySize)
	for index := range seed {
		seed[index] = byte(index)
	}
	private, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil {
		panic(err)
	}
	input, err := signatureagility.SigningInput(
		signatureagility.DomainIntegrationWorkerArtifact,
		signatureagility.AlgorithmMLDSA65,
		"worker-mldsa65-2026",
		[]byte(payload),
	)
	if err != nil {
		panic(err)
	}
	signature, err := private.SignDeterministic(input, nil)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(input)
	vector := struct {
		Version        int    `json:"version"`
		ProtocolDomain string `json:"protocolDomain"`
		Algorithm      string `json:"algorithm"`
		KeyID          string `json:"keyID"`
		PayloadUTF8    string `json:"payloadUTF8"`
		SeedHex        string `json:"seedHex"`
		PublicKey      string `json:"publicKeyBase64URL"`
		Signature      string `json:"signatureBase64URL"`
		InputSHA256    string `json:"inputSHA256"`
	}{
		Version:        signatureagility.Version1,
		ProtocolDomain: signatureagility.DomainIntegrationWorkerArtifact,
		Algorithm:      signatureagility.AlgorithmMLDSA65,
		KeyID:          "worker-mldsa65-2026",
		PayloadUTF8:    payload,
		SeedHex:        hex.EncodeToString(seed),
		PublicKey:      base64.RawURLEncoding.EncodeToString(private.PublicKey().Bytes()),
		Signature:      base64.RawURLEncoding.EncodeToString(signature),
		InputSHA256:    hex.EncodeToString(digest[:]),
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(vector); err != nil {
		panic(err)
	}
}
