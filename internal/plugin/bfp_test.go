package plugin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

func sampleBFPBundle() Bundle {
	b := inventoryBundle("demo-addon")
	b.Version = "1.2.3"
	b.SDKFloor = sdk.Version
	b.SDKCeiling = sdk.Version
	return b
}

func TestBFPRoundtripDeclarativeAndWASM(t *testing.T) {
	bundle := sampleBFPBundle()

	declBytes, err := BuildBFP(bundle, nil, nil)
	if err != nil {
		t.Fatalf("BuildBFP declarative: %v", err)
	}
	if !IsBFP(declBytes) {
		t.Fatal("expected IsBFP=true")
	}
	declPkg, err := ParseBFP(declBytes)
	if err != nil {
		t.Fatalf("ParseBFP declarative: %v", err)
	}
	if declPkg.Manifest.Runtime != BFPRuntimeDeclarative || len(declPkg.WasmBytes) != 0 || declPkg.Bundle.ID != bundle.ID {
		t.Fatalf("unexpected declarative pkg: %+v", declPkg.Manifest)
	}

	fakeWasm := append([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}, []byte("module-bytes")...)
	wasmArchive, err := BuildBFP(bundle, fakeWasm, []string{"webhook", "parser", "parser"})
	if err != nil {
		t.Fatalf("BuildBFP wasm: %v", err)
	}
	wasmPkg, err := ParseBFP(wasmArchive)
	if err != nil {
		t.Fatalf("ParseBFP wasm: %v", err)
	}
	if wasmPkg.Manifest.Runtime != BFPRuntimeWasmWASIV1 || wasmPkg.Manifest.ABIVersion != BFPABIVersion {
		t.Fatalf("unexpected wasm manifest: %+v", wasmPkg.Manifest)
	}
	if len(wasmPkg.Manifest.Capabilities) != 2 || wasmPkg.Manifest.Capabilities[0] != "parser" || wasmPkg.Manifest.Capabilities[1] != "webhook" {
		t.Fatalf("capabilities = %#v, want [parser webhook]", wasmPkg.Manifest.Capabilities)
	}
	if !bytes.Equal(wasmPkg.WasmBytes, fakeWasm) {
		t.Fatal("decoded wasm bytes differ from input")
	}
}

func TestParseBFPRejectsTamperingAndUnsafeArchives(t *testing.T) {
	bundle := sampleBFPBundle()
	fakeWasm := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00, 0x01}

	if _, err := BuildBFP(bundle, nil, []string{"parser"}); err == nil {
		t.Fatal("expected error declaring capabilities without wasm binary")
	}
	if _, err := BuildBFP(bundle, fakeWasm, []string{"root-shell"}); !errors.Is(err, ErrInvalidBFPCap) {
		t.Fatalf("unexpected capability error: %v", err)
	}
	if _, err := BuildBFP(bundle, []byte("not-wasm"), []string{"parser"}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected magic error, got %v", err)
	}

	validArchive, err := BuildBFP(bundle, fakeWasm, []string{"parser"})
	if err != nil {
		t.Fatal(err)
	}

	// Tamper with plugin.wasm inside the ZIP without updating manifest digest.
	tampered := rewriteZIPForTest(t, validArchive, func(name string, data []byte) (string, []byte) {
		if name == BFPWasmPath {
			dup := append([]byte(nil), data...)
			dup[len(dup)-1] ^= 0xFF
			return name, dup
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(tampered); !errors.Is(err, ErrTamperedBFP) {
		t.Fatalf("expected ErrTamperedBFP on modified wasm, got %v", err)
	}

	// Unexpected entry.
	extraEntry := rewriteZIPForTest(t, validArchive, nil, "extra.txt", []byte("hi"))
	if _, err := ParseBFP(extraEntry); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP on extra entry, got %v", err)
	}

	// Path traversal entry.
	traversal := rewriteZIPForTest(t, validArchive, nil, "../escape", []byte("x"))
	if _, err := ParseBFP(traversal); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP on path traversal, got %v", err)
	}

	// Mismatched manifest vs bundle metadata.
	mismatch := rewriteZIPForTest(t, validArchive, func(name string, data []byte) (string, []byte) {
		if name == BFPManifestPath {
			var m BFPManifest
			_ = json.Unmarshal(data, &m)
			m.Version = "9.9.9"
			out, _ := json.Marshal(m)
			return name, out
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(mismatch); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP on version mismatch, got %v", err)
	}

	// Zip bomb exceeding MaxBFPManifestBytes.
	oversizedManifest := make([]byte, MaxBFPManifestBytes+16)
	bomb := rewriteZIPForTest(t, validArchive, func(name string, data []byte) (string, []byte) {
		if name == BFPManifestPath {
			return name, oversizedManifest
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(bomb); !errors.Is(err, ErrOversizedBFP) {
		t.Fatalf("expected ErrOversizedBFP, got %v", err)
	}
}

func rewriteZIPForTest(t *testing.T, raw []byte, xform func(string, []byte) (string, []byte), extraName string, extraBody []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(rc)
		_ = rc.Close()
		name := f.Name
		data := b.Bytes()
		if xform != nil {
			name, data = xform(name, data)
		}
		_ = writeDeterministicZIPEntry(zw, name, data)
	}
	if extraName != "" {
		_ = writeDeterministicZIPEntry(zw, extraName, extraBody)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestBFPManifestScorerThresholdValidation(t *testing.T) {
	base := BFPManifest{
		FormatVersion: BFPFormatVersion,
		PluginID:      "demo-addon",
		Version:       "1.2.3",
		Runtime:       BFPRuntimeWasmWASIV1,
		WasmEntry:     BFPWasmPath,
		ABIVersion:    BFPABIVersion,
		Capabilities:  []string{"scorer"},
	}
	for _, valid := range []float64{0, 0.01, 0.75, 1.0} {
		m := base
		m.ScorerThreshold = valid
		if err := m.Validate(); err != nil {
			t.Fatalf("Validate(threshold=%v) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []float64{-0.01, -1, 1.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		m := base
		m.ScorerThreshold = invalid
		if err := m.Validate(); !errors.Is(err, ErrInvalidBFP) {
			t.Fatalf("Validate(threshold=%v) = %v, want ErrInvalidBFP", invalid, err)
		}
	}
	decl := BFPManifest{
		FormatVersion:   BFPFormatVersion,
		PluginID:        "demo-addon",
		Version:         "1.2.3",
		Runtime:         BFPRuntimeDeclarative,
		ScorerThreshold: 0.75,
	}
	if err := decl.Validate(); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("Validate(declarative with scorer_threshold) = %v, want ErrInvalidBFP", err)
	}

	// Verify ParseBFP round-trips valid scorer_threshold and rejects out-of-range values.
	bundle := sampleBFPBundle()
	fakeWasm := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}
	archive, err := BuildBFP(bundle, fakeWasm, []string{"scorer"})
	if err != nil {
		t.Fatal(err)
	}
	withThreshold := rewriteZIPForTest(t, archive, func(name string, data []byte) (string, []byte) {
		if name == BFPManifestPath {
			var m BFPManifest
			_ = json.Unmarshal(data, &m)
			m.ScorerThreshold = 0.65
			out, _ := json.Marshal(m)
			return name, out
		}
		return name, data
	}, "", nil)
	pkg, err := ParseBFP(withThreshold)
	if err != nil {
		t.Fatalf("ParseBFP(valid scorer_threshold): %v", err)
	}
	if pkg.Manifest.ScorerThreshold != 0.65 {
		t.Fatalf("ScorerThreshold = %v, want 0.65", pkg.Manifest.ScorerThreshold)
	}

	badArchive := rewriteZIPForTest(t, archive, func(name string, data []byte) (string, []byte) {
		if name == BFPManifestPath {
			var m BFPManifest
			_ = json.Unmarshal(data, &m)
			m.ScorerThreshold = 1.5
			out, _ := json.Marshal(m)
			return name, out
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(badArchive); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("ParseBFP(scorer_threshold=1.5) = %v, want ErrInvalidBFP", err)
	}
}

func TestParseBFPRejectsDuplicateJSONKeys(t *testing.T) {
	bundle := sampleBFPBundle()
	archive, err := BuildBFP(bundle, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	dupManifest := rewriteZIPForTest(t, archive, func(name string, data []byte) (string, []byte) {
		if name == BFPManifestPath {
			return name, []byte(`{"formatVersion":1,"formatVersion":1,"pluginID":"demo-addon","version":"1.2.3","runtime":"declarative"}`)
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(dupManifest); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("ParseBFP(duplicate manifest key) = %v, want ErrInvalidBFP", err)
	}

	dupBundle := rewriteZIPForTest(t, archive, func(name string, data []byte) (string, []byte) {
		if name == BFPBundlePath {
			return name, []byte(`{"ID":"demo-addon","ID":"demo-addon","Version":"1.2.3"}`)
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(dupBundle); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("ParseBFP(duplicate bundle key) = %v, want ErrInvalidBFP", err)
	}
}
