package sonicwasm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// pin is the record of the embedded analyser (pin.json). Release is empty
// while core carries an unreleased Oscillux build; Source then names its
// commit, and landing needs a repin to a release.
type pin struct {
	Release string `json:"release"`
	Rev     string `json:"rev"`
	License string `json:"license"`
	Source  string `json:"source"`
	Assets  map[string]struct {
		SHA256 string `json:"sha256"`
	} `json:"assets"`
}

// TestEmbeddedModuleMatchesItsPin proves the embedded module is the pinned
// Oscillux build, byte for byte.
func TestEmbeddedModuleMatchesItsPin(t *testing.T) {
	raw, err := os.ReadFile("pin.json")
	if err != nil {
		t.Fatal(err)
	}
	var p pin
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.License != "AGPL-3.0-only" || len(p.Rev) != 40 {
		t.Fatalf("pin.json does not name an Oscillux build: %+v", p)
	}
	want := "https://github.com/beamfall/oscillux/releases/tag/" + p.Release
	if p.Release == "" {
		want = "https://github.com/beamfall/oscillux/commit/" + p.Rev
	}
	if p.Source != want {
		t.Fatalf("pin.json source %q, want %q", p.Source, want)
	}
	asset, ok := p.Assets["oscillux-sonic.wasm"]
	if !ok {
		t.Fatal("pin.json has no oscillux-sonic.wasm asset")
	}
	sum := sha256.Sum256(module)
	if got := hex.EncodeToString(sum[:]); got != asset.SHA256 {
		t.Fatalf("embedded module sha256 %s, pinned %s", got, asset.SHA256)
	}
}
