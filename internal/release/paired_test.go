package release

import (
	"crypto/mldsa"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestPairedRelease(t *testing.T) {
	key, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	previous := pinnedMLDSA65B64
	t.Cleanup(func() { pinnedMLDSA65B64 = previous })
	pinnedMLDSA65B64 = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	pub, seed := mustKey(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, SumsFile), []byte(SHA256Hex(nil)+"  binary\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := AttestOptions{Dir: dir, Version: "v1", Channel: "stable", Commit: "abc", Timestamp: "2026-06-20T00:00:00Z", InvocationID: "build", SigningSeed: seed, MLDSASeed: key.Bytes()}
	if _, err := Attest(opts); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, m); err != nil {
		t.Fatal(err)
	}
	stripped := m
	stripped.SignatureExtension = nil
	if Verify(pub, stripped) == nil {
		t.Fatal("accepted stripped signature")
	}
	changed := m
	changed.Version = "v2"
	changed.Signature, err = Sign(seed, changed)
	if err != nil {
		t.Fatal(err)
	}
	if Verify(pub, changed) == nil {
		t.Fatal("accepted replay with fresh classical signature")
	}
	m.Signature = ""
	if Verify(pub, m) == nil {
		t.Fatal("accepted ML-DSA alone")
	}
	_, wrong := mustKey(t)
	for _, bad := range [][]byte{nil, seed, wrong} {
		opts.MLDSASeed = bad
		if _, err := Attest(opts); err == nil {
			t.Fatal("signed with missing or wrong companion seed")
		}
	}
}
