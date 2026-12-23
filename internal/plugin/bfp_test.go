package plugin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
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

func TestBuildBFPWithOptionsAndValidation(t *testing.T) {
	bundle := sampleBFPBundle()
	fakeWasm := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00, 0x01}

	expectedCaps := []string{
		"action",
		"event",
		"extension",
		"importer",
		"library-setup",
		"live-source",
		"metadata",
		"outbound",
		"parser",
		"plugin-secret",
		"read-catalog",
		"read-playback-state",
		"schedule",
		"scorer",
		"scrobble",
		"state",
		"subtitle",
		"surface",
		"webhook",
		"write-artwork",
		"write-collections",
		"write-markers",
		"write-metadata",
		"write-watch-state",
	}
	gotCaps := AllowedBFPCapabilities()
	if len(gotCaps) != len(expectedCaps) {
		t.Fatalf("AllowedBFPCapabilities = %v, want %v", gotCaps, expectedCaps)
	}
	for i := range expectedCaps {
		if gotCaps[i] != expectedCaps[i] {
			t.Fatalf("AllowedBFPCapabilities[%d] = %q, want %q", i, gotCaps[i], expectedCaps[i])
		}
	}

	parentOpts := BFPBuildOptions{
		ScorerThreshold: 0.72,
		ViewerSurfaces: []ViewerSurfaceSpec{
			{
				ID:                "catalog-panel",
				Placement:         ViewerSurfacePlacementSearch,
				Title:             L("Catalog Panel"),
				SearchPlaceholder: L("Filter items"),
				Searchable:        true,
			},
			{
				ID:        "detail-panel",
				Placement: ViewerSurfacePlacementEntityDetail,
				Title:     L("Detail Panel"),
			},
		},
		Outbound: []string{"https://API.Example.COM:443/", "https://cdn.example.com", "https://api.example.com"},
		ExtensionPoints: []ExtensionPointSpec{{
			ID:                 "enrich-hook",
			Interface:          "example.enrich.v1",
			APIFloor:           "1.0.0",
			APICeiling:         "2.0.0",
			DisplayName:        L("Enrich Hook"),
			PermissionCeiling:  []string{"read-catalog"},
			MaxChildren:        4,
			MaxPayloadBytes:    4096,
			CallTimeoutSeconds: 5,
			MaxConcurrentCalls: 2,
		}},
		Permissions: []PermissionSpec{
			{
				Kind:        "declared-outbound",
				Label:       L("Declared outbound access"),
				Description: L("Allows the plugin to send data to operator-approved network destinations."),
			},
			{
				Kind:        "read-catalog",
				Label:       L("Read catalog"),
				Description: L("Allows the plugin to read Reveal-filtered catalog metadata. Catalog reads require explicit approval and are audited."),
				HighRisk:    true,
			},
		},
		Schedules: []BFPManifestSchedule{
			{ID: "hourly-sync", DisplayName: "Hourly Sync", TriggerKind: "every", Interval: 60, Unit: "minutes"},
			{ID: "nightly-audit", DisplayName: "Nightly Audit", TriggerKind: "daily", Hour: 3, Minute: 15, DefaultDisabled: true},
			{ID: "weekly-roll", DisplayName: "Weekly Rollup", TriggerKind: "weekly", Weekday: 0, Hour: 4},
		},
		EventSubscriptions: []string{"playback.watched", "media.added", "playback.watched"},
		Skins: []BFPManifestSkin{{
			ID:   "midnight-slate",
			Name: "Midnight Slate",
			Mode: "dark",
			Tokens: map[string]string{
				"bgRoot":    "#0f1115",
				"bgSurface": "#181c24",
				"text":      "#f4f6fa",
				"accent":    "#5ea1ff",
			},
		}},
	}

	raw, err := BuildBFPWithOptions(bundle, fakeWasm, expectedCaps, parentOpts)
	if err != nil {
		t.Fatalf("BuildBFPWithOptions parent: %v", err)
	}
	pkg, err := ParseBFP(raw)
	if err != nil {
		t.Fatalf("ParseBFP parent: %v", err)
	}
	if len(pkg.Manifest.ViewerSurfaces) != 2 || pkg.Manifest.ViewerSurfaces[1].Placement != ViewerSurfacePlacementEntityDetail {
		t.Fatalf("ViewerSurfaces = %+v", pkg.Manifest.ViewerSurfaces)
	}
	if len(pkg.Manifest.Outbound) != 2 || pkg.Manifest.Outbound[0] != "https://api.example.com" || pkg.Manifest.Outbound[1] != "https://cdn.example.com" {
		t.Fatalf("Outbound = %v", pkg.Manifest.Outbound)
	}
	if len(pkg.Manifest.ExtensionPoints) != 1 || pkg.Manifest.ExtensionPoints[0].ID != "enrich-hook" {
		t.Fatalf("ExtensionPoints = %+v", pkg.Manifest.ExtensionPoints)
	}
	if len(pkg.Manifest.Permissions) != 2 {
		t.Fatalf("Permissions = %+v", pkg.Manifest.Permissions)
	}
	if len(pkg.Manifest.Schedules) != 3 || pkg.Manifest.Schedules[0].ID != "hourly-sync" {
		t.Fatalf("Schedules = %+v", pkg.Manifest.Schedules)
	}
	if len(pkg.Manifest.EventSubscriptions) != 2 || pkg.Manifest.EventSubscriptions[0] != "media.added" || pkg.Manifest.EventSubscriptions[1] != "playback.watched" {
		t.Fatalf("EventSubscriptions = %v", pkg.Manifest.EventSubscriptions)
	}
	if len(pkg.Manifest.Skins) != 1 || pkg.Manifest.Skins[0].ID != "midnight-slate" {
		t.Fatalf("Skins = %+v", pkg.Manifest.Skins)
	}

	// Child binding roundtrip.
	childBundle := inventoryBundle("child-addon")
	childBundle.Version = "1.0.0"
	childBundle.SDKFloor = sdk.Version
	childBundle.SDKCeiling = sdk.Version
	childRaw, err := BuildBFPWithOptions(childBundle, fakeWasm, []string{"extension", "read-catalog"}, BFPBuildOptions{
		Permissions: []PermissionSpec{{
			Kind:        "read-catalog",
			Label:       L("Read catalog"),
			Description: L("Allows the plugin to read Reveal-filtered catalog metadata. Catalog reads require explicit approval and are audited."),
			HighRisk:    true,
		}},
		Extends: []ExtensionBindingSpec{{
			ParentPluginID:       "demo-addon",
			ExtensionPointID:     "enrich-hook",
			Interface:            "example.enrich.v1",
			InterfaceVersion:     "1.2.0",
			RequestedPermissions: []string{"read-catalog"},
		}},
	})
	if err != nil {
		t.Fatalf("BuildBFPWithOptions child: %v", err)
	}
	childPkg, err := ParseBFP(childRaw)
	if err != nil {
		t.Fatalf("ParseBFP child: %v", err)
	}
	if len(childPkg.Manifest.Extends) != 1 || childPkg.Manifest.Extends[0].ParentPluginID != "demo-addon" {
		t.Fatalf("Extends = %+v", childPkg.Manifest.Extends)
	}

	// Capability requirement enforcement.
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"parser"}, BFPBuildOptions{
		ViewerSurfaces: parentOpts.ViewerSurfaces,
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for viewerSurfaces without surface cap, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"parser"}, BFPBuildOptions{
		Outbound: []string{"https://api.example.com"},
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for outbound without outbound cap, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"parser"}, BFPBuildOptions{
		ExtensionPoints: parentOpts.ExtensionPoints,
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for extensionPoints without extension cap, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"parser"}, BFPBuildOptions{
		Schedules: parentOpts.Schedules[:1],
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for schedules without schedule cap, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"parser"}, BFPBuildOptions{
		EventSubscriptions: []string{"media.added"},
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for eventSubscriptions without event cap, got %v", err)
	}

	// Depth-1 mutual exclusion.
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"extension", "read-catalog"}, BFPBuildOptions{
		ExtensionPoints: parentOpts.ExtensionPoints,
		Extends: []ExtensionBindingSpec{{
			ParentPluginID:   "other-addon",
			ExtensionPointID: "hook",
			Interface:        "example.hook.v1",
			InterfaceVersion: "1.0.0",
		}},
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for mutually exclusive extensionPoints and extends, got %v", err)
	}

	// Invalid outbound URLs.
	for _, badURL := range []string{"http://user:pass@example.com", "ftp://example.com", "https://example.com/with-path"} {
		if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"outbound"}, BFPBuildOptions{
			Outbound: []string{badURL},
		}); !errors.Is(err, ErrInvalidBFP) {
			t.Fatalf("expected ErrInvalidBFP for invalid outbound URL %q, got %v", badURL, err)
		}
	}

	// Declarative package cannot declare WASM-only extended options.
	if _, err := BuildBFPWithOptions(bundle, nil, nil, BFPBuildOptions{
		ViewerSurfaces: parentOpts.ViewerSurfaces,
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for declarative viewerSurfaces, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, nil, nil, BFPBuildOptions{
		Schedules: parentOpts.Schedules[:1],
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for declarative schedules, got %v", err)
	}
	if _, err := BuildBFPWithOptions(bundle, nil, nil, BFPBuildOptions{
		EventSubscriptions: []string{"media.added"},
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for declarative eventSubscriptions, got %v", err)
	}
}

func TestBFPManifestSkinsAndScheduleEventValidation(t *testing.T) {
	bundle := sampleBFPBundle()
	fakeWasm := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00, 0x01}

	// Declarative packages MAY ship WCAG-compliant skins.
	lightSkin := BFPManifestSkin{
		ID:   "paper-day",
		Name: "Paper Day",
		Mode: "light",
		Tokens: map[string]string{
			"bgRoot":    "#ffffff",
			"bgSurface": "#f4f5f7",
			"text":      "#111318",
			"accent":    "#1d4ed8",
		},
	}
	declRaw, err := BuildBFPWithOptions(bundle, nil, nil, BFPBuildOptions{
		Skins: []BFPManifestSkin{lightSkin},
	})
	if err != nil {
		t.Fatalf("BuildBFPWithOptions declarative skin: %v", err)
	}
	declPkg, err := ParseBFP(declRaw)
	if err != nil {
		t.Fatalf("ParseBFP declarative skin: %v", err)
	}
	if len(declPkg.Manifest.Skins) != 1 || declPkg.Manifest.Skins[0].ID != "paper-day" {
		t.Fatalf("declarative skins = %+v", declPkg.Manifest.Skins)
	}

	// WCAG contrast & hex validation failure cases.
	badSkins := []struct {
		name string
		skin BFPManifestSkin
	}{
		{
			name: "invalid hex",
			skin: BFPManifestSkin{
				ID: "bad-hex", Name: "Bad Hex", Mode: "dark",
				Tokens: map[string]string{"bgRoot": "not-a-color", "bgSurface": "#181c24", "text": "#ffffff", "accent": "#5ea1ff"},
			},
		},
		{
			name: "low text on bgRoot contrast",
			skin: BFPManifestSkin{
				ID: "low-root", Name: "Low Root", Mode: "dark",
				Tokens: map[string]string{"bgRoot": "#202020", "bgSurface": "#101010", "text": "#4a4a4a", "accent": "#5ea1ff"},
			},
		},
		{
			name: "low text on bgSurface contrast",
			skin: BFPManifestSkin{
				ID: "low-surf", Name: "Low Surf", Mode: "dark",
				Tokens: map[string]string{"bgRoot": "#000000", "bgSurface": "#dddddd", "text": "#ffffff", "accent": "#5ea1ff"},
			},
		},
		{
			name: "low accent on bgRoot contrast",
			skin: BFPManifestSkin{
				ID: "low-accent", Name: "Low Accent", Mode: "dark",
				Tokens: map[string]string{"bgRoot": "#121212", "bgSurface": "#1b1b1b", "text": "#f5f5f5", "accent": "#2a2a2a"},
			},
		},
		{
			name: "missing required role",
			skin: BFPManifestSkin{
				ID: "missing-role", Name: "Missing", Mode: "dark",
				Tokens: map[string]string{"bgRoot": "#000000", "text": "#ffffff", "accent": "#5ea1ff"},
			},
		},
		{
			name: "invalid mode",
			skin: BFPManifestSkin{
				ID: "bad-mode", Name: "Bad Mode", Mode: "sepia",
				Tokens: map[string]string{"bgRoot": "#000000", "bgSurface": "#101010", "text": "#ffffff", "accent": "#5ea1ff"},
			},
		},
	}
	for _, tc := range badSkins {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildBFPWithOptions(bundle, nil, nil, BFPBuildOptions{Skins: []BFPManifestSkin{tc.skin}}); !errors.Is(err, ErrInvalidBFP) {
				t.Fatalf("expected ErrInvalidBFP for %s, got %v", tc.name, err)
			}
		})
	}

	// Schedule validation failure cases.
	badSchedules := []BFPManifestSchedule{
		{ID: "Bad_ID", DisplayName: "Bad", TriggerKind: "every", Interval: 10, Unit: "minutes"},
		{ID: "zero-int", DisplayName: "Zero", TriggerKind: "every", Interval: 0, Unit: "minutes"},
		{ID: "bad-unit", DisplayName: "Unit", TriggerKind: "every", Interval: 5, Unit: "days"},
		{ID: "bad-hour", DisplayName: "Hour", TriggerKind: "daily", Hour: 24},
		{ID: "bad-day", DisplayName: "Day", TriggerKind: "weekly", Weekday: 7, Hour: 2},
		{ID: "bad-kind", DisplayName: "Kind", TriggerKind: "cron", Interval: 5},
		{ID: "markup", DisplayName: "<b>Bad</b>", TriggerKind: "every", Interval: 5, Unit: "minutes"},
	}
	for _, sched := range badSchedules {
		if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"schedule"}, BFPBuildOptions{Schedules: []BFPManifestSchedule{sched}}); !errors.Is(err, ErrInvalidBFP) {
			t.Fatalf("expected ErrInvalidBFP for schedule %+v, got %v", sched, err)
		}
	}

	// Event allowlist validation.
	if _, err := BuildBFPWithOptions(bundle, fakeWasm, []string{"event"}, BFPBuildOptions{
		EventSubscriptions: []string{"system.shutdown"},
	}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("expected ErrInvalidBFP for unknown event subscription, got %v", err)
	}
	if len(AllowedBFPEvents()) != 7 {
		t.Fatalf("AllowedBFPEvents len = %d, want 7", len(AllowedBFPEvents()))
	}
}

func TestBFPWorkerRuntime(t *testing.T) {
	bundle := sampleBFPBundle()
	workers := map[string][]byte{
		"workers/darwin-arm64/worker": []byte("#!/bin/sh\necho darwin-worker\n"),
		"workers/linux-amd64/worker":  []byte("#!/bin/sh\necho linux-worker\n"),
	}
	raw, err := BuildBFPWorker(bundle, workers, []string{"outbound", "read-catalog"}, BFPBuildOptions{
		Outbound: []string{"https://api.example.com"},
	})
	if err != nil {
		t.Fatalf("BuildBFPWorker: %v", err)
	}
	pkg, err := ParseBFP(raw)
	if err != nil {
		t.Fatalf("ParseBFP(worker): %v", err)
	}
	if pkg.Manifest.Runtime != BFPRuntimeWorker {
		t.Fatalf("Manifest.Runtime = %q, want %q", pkg.Manifest.Runtime, BFPRuntimeWorker)
	}
	if pkg.Manifest.ABIVersion != BFPABIVersion {
		t.Fatalf("Manifest.ABIVersion = %d, want %d", pkg.Manifest.ABIVersion, BFPABIVersion)
	}
	if len(pkg.WasmBytes) != 0 {
		t.Fatalf("WasmBytes len = %d, want 0", len(pkg.WasmBytes))
	}
	if len(pkg.WorkerBytes) != 2 {
		t.Fatalf("WorkerBytes len = %d, want 2", len(pkg.WorkerBytes))
	}
	for path, want := range workers {
		if got := pkg.WorkerBytes[path]; !bytes.Equal(got, want) {
			t.Fatalf("WorkerBytes[%q] = %q, want %q", path, got, want)
		}
	}

	// Reject invalid worker entry paths.
	for _, badPath := range []string{
		"workers/bad/worker",
		"workers/linux-amd64/other",
		"workers/linux-amd64/worker.exe",
		"workers/../worker",
	} {
		if _, err := BuildBFPWorker(bundle, map[string][]byte{badPath: []byte("bin")}, nil, BFPBuildOptions{}); !errors.Is(err, ErrInvalidBFP) {
			t.Fatalf("BuildBFPWorker(%q) err = %v, want ErrInvalidBFP", badPath, err)
		}
	}

	// Reject empty worker binary.
	if _, err := BuildBFPWorker(bundle, map[string][]byte{"workers/linux-amd64/worker": {}}, nil, BFPBuildOptions{}); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("BuildBFPWorker(empty) err = %v, want ErrInvalidBFP", err)
	}

	// Reject worker manifest missing workers/<goos>-<goarch>/worker entry.
	noWorkerZip := rewriteZIPForTest(t, raw, func(name string, data []byte) (string, []byte) {
		if strings.HasPrefix(name, "workers/") {
			return "", nil
		}
		return name, data
	}, "", nil)
	if _, err := ParseBFP(noWorkerZip); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("ParseBFP(worker without binary) err = %v, want ErrInvalidBFP", err)
	}

	// Reject worker manifest declaring WASM fields.
	badManifest := BFPManifest{
		FormatVersion: BFPFormatVersion,
		PluginID:      string(bundle.ID),
		Version:       bundle.Version,
		SDKFloor:      bundle.SDKFloor,
		SDKCeiling:    bundle.SDKCeiling,
		Runtime:       BFPRuntimeWorker,
		ABIVersion:    BFPABIVersion,
		WasmEntry:     BFPWasmPath,
	}
	if err := badManifest.Validate(); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("worker manifest with wasmEntry Validate() = %v, want ErrInvalidBFP", err)
	}

	// Reject declarative archive carrying a worker entry.
	declRaw, err := BuildBFP(bundle, nil, nil)
	if err != nil {
		t.Fatalf("BuildBFP(declarative): %v", err)
	}
	declWithWorker := rewriteZIPForTest(t, declRaw, nil, "workers/linux-amd64/worker", []byte("bin"))
	if _, err := ParseBFP(declWithWorker); !errors.Is(err, ErrInvalidBFP) {
		t.Fatalf("ParseBFP(declarative with worker) err = %v, want ErrInvalidBFP", err)
	}

	// Reject worker archives exceeding MaxBFPWorkerEntries.
	tooManyWorkers := make(map[string][]byte, MaxBFPWorkerEntries+1)
	for i := 0; i <= MaxBFPWorkerEntries; i++ {
		tooManyWorkers[fmt.Sprintf("workers/os%d-arch/worker", i)] = []byte("x")
	}
	if _, err := BuildBFPWorker(bundle, tooManyWorkers, nil, BFPBuildOptions{}); !errors.Is(err, ErrOversizedBFP) {
		t.Fatalf("BuildBFPWorker(too many entries) err = %v, want ErrOversizedBFP", err)
	}

	// Reject crafted worker archive exceeding MaxBFPWorkerTotalBytes across entries.
	// Use 3 highly-compressible 17 MiB entries (51 MiB > 48 MiB total, but < 24 MiB each and < 32 MiB ZIP).
	bigChunk := bytes.Repeat([]byte("A"), 17<<20)
	oversizedTotal := rewriteZIPForTest(t, raw, func(name string, data []byte) (string, []byte) {
		if strings.HasPrefix(name, "workers/") {
			return name, bigChunk
		}
		return name, data
	}, "workers/linux-arm64/worker", bigChunk)
	if _, err := ParseBFP(oversizedTotal); !errors.Is(err, ErrOversizedBFP) {
		t.Fatalf("ParseBFP(combined worker size > MaxBFPWorkerTotalBytes) err = %v, want ErrOversizedBFP", err)
	}
}
