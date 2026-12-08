package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePackageManifestRejectsDuplicateKeysAtEveryDepth(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("testdata", "package-integration.json")) // #nosec G304 -- fixed package test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	tests := []string{
		`{"schemaVersion":1,"schemaVersion":1}`,
		`{"outer":{"id":"one","id":"two"}}`,
		`{"outer":[{"kind":"one","kind":"two"}]}`,
	}
	for _, raw := range tests {
		_, err := ParsePackageManifest([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "duplicate object key") {
			t.Fatalf("ParsePackageManifest(%s) = %v, want duplicate-key refusal", raw, err)
		}
	}
	if _, err := ParsePackageManifest(base); err != nil {
		t.Fatalf("valid manifest rejected after duplicate-key scan: %v", err)
	}
}

func TestPackageFixturesValidateUnderSharedRules(t *testing.T) {
	for _, tier := range []string{TierDomain, TierWorkflow, TierIntegration} {
		t.Run(tier, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "package-"+tier+".json")) // #nosec G304 -- fixture path from the fixed tier list.
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := ParsePackageManifest(data)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Tier != tier {
				t.Fatalf("tier = %q, want %q", manifest.Tier, tier)
			}
		})
	}
}

func TestPackageWorkflowRejectsIntegrationAuthority(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "package-workflow.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ParsePackageManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Outbound = []string{"https://outside.example"}
	if err := ValidatePackageManifest(manifest); err == nil {
		t.Fatal("Workflow package accepted an outbound endpoint")
	}
}

func TestPackageRejectsWrongSchemaVersion(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "package-"+TierDomain+".json")) // #nosec G304 -- fixture path from a package constant.
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ParsePackageManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	manifest.SchemaVersion = PackageSchemaVersion + 1
	if err := ValidatePackageManifest(manifest); err == nil {
		t.Fatal("a package manifest with a foreign schemaVersion must be rejected")
	}
}

func TestPackageRejectsCoreOutboundPolicyConfigField(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "package-"+TierIntegration+".json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ParsePackageManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ConfigFields = append(manifest.ConfigFields, ConfigFieldSpec{
		Name:  ReservedOutboundPolicyConfigKey,
		Type:  "text",
		Label: L("Forged outbound policy"),
	})
	if err := ValidatePackageManifest(manifest); err == nil {
		t.Fatal("plugin package claimed Core's reserved outbound-policy config key")
	}
}

func loadTestIntegrationManifest(t *testing.T) PackageManifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "package-"+TierIntegration+".json")) // #nosec G304 -- fixed test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ParsePackageManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestValidatePackageManifestExtensionsRules(t *testing.T) {
	baseSlot := ExtensionPointSpec{
		ID:                 "transcribe",
		Interface:          "beamfall.media.transcribe",
		APIFloor:           "1.0.0",
		APICeiling:         "2.0.0",
		DisplayName:        L("Transcription"),
		Description:        L("Speech to text"),
		InputFields:        []ConfigFieldSpec{{Name: "language", Type: "text", Label: L("Language")}},
		OutputFields:       []ConfigFieldSpec{{Name: "transcript", Type: "text", Label: L("Transcript")}},
		PermissionCeiling:  []string{"status-write"},
		MaxChildren:        4,
		MaxPayloadBytes:    32 << 10,
		CallTimeoutSeconds: 15,
		MaxConcurrentCalls: 2,
		ResourceCeiling: &ExtensionResourceSpec{
			CPUUnits: 2, MemoryBytes: 256 << 20, ScratchBytes: 64 << 20, WallTimeSeconds: 15, GPU: "optional",
		},
	}

	t.Run("valid extension points accepted", func(t *testing.T) {
		m := loadTestIntegrationManifest(t)
		m.ExtensionPoints = []ExtensionPointSpec{baseSlot}
		if err := ValidatePackageManifest(m); err != nil {
			t.Fatalf("valid parent manifest rejected: %v", err)
		}
	})

	t.Run("depth-1 forbids both extensionPoints and extends", func(t *testing.T) {
		m := loadTestIntegrationManifest(t)
		m.ExtensionPoints = []ExtensionPointSpec{baseSlot}
		m.Extends = []ExtensionBindingSpec{{
			ParentPluginID:   "other-plugin",
			ExtensionPointID: "transcribe",
			Interface:        "beamfall.media.transcribe",
			InterfaceVersion: "1.0.0",
		}}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("manifest declaring both extensionPoints and extends accepted")
		}
	})

	t.Run("workflow tier forbids extensions", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("testdata", "package-"+TierWorkflow+".json")) // #nosec G304 -- fixed test fixture path.
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParsePackageManifest(data)
		if err != nil {
			t.Fatal(err)
		}
		m.ExtensionPoints = []ExtensionPointSpec{baseSlot}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("workflow manifest with extensionPoints accepted")
		}
	})

	t.Run("self-extension rejected", func(t *testing.T) {
		m := loadTestIntegrationManifest(t)
		m.Extends = []ExtensionBindingSpec{{
			ParentPluginID:   m.ID,
			ExtensionPointID: "transcribe",
			Interface:        "beamfall.media.transcribe",
			InterfaceVersion: "1.0.0",
		}}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("self-extension accepted")
		}
	})

	t.Run("undeclared permissionCeiling and over-cap bounds rejected", func(t *testing.T) {
		m := loadTestIntegrationManifest(t)
		slot := baseSlot
		slot.PermissionCeiling = []string{"read-catalog"}
		m.ExtensionPoints = []ExtensionPointSpec{slot}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("undeclared permissionCeiling accepted")
		}

		slot = baseSlot
		slot.MaxChildren = MaxExtensionChildren + 1
		m.ExtensionPoints = []ExtensionPointSpec{slot}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("oversize maxChildren accepted")
		}

		slot = baseSlot
		slot.APIFloor = "2.1.0"
		m.ExtensionPoints = []ExtensionPointSpec{slot}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("inverted semver range accepted")
		}

		slot = baseSlot
		slot.Interface = "Bad Interface!"
		m.ExtensionPoints = []ExtensionPointSpec{slot}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("invalid interface accepted")
		}
	})
}

func TestValidatePackageExtensionsCrossManifest(t *testing.T) {
	parent := loadTestIntegrationManifest(t)
	parent.ID = "parent-worker"
	parent.ExtensionPoints = []ExtensionPointSpec{{
		ID:                 "enrich",
		Interface:          "beamfall.media.enrich",
		APIFloor:           "1.0.0",
		APICeiling:         "1.5.0",
		DisplayName:        L("Enrich"),
		PermissionCeiling:  []string{"status-write"},
		MaxChildren:        1,
		MaxPayloadBytes:    16 << 10,
		CallTimeoutSeconds: 10,
		MaxConcurrentCalls: 2,
		ResourceCeiling: &ExtensionResourceSpec{
			CPUUnits: 2, MemoryBytes: 128 << 20, ScratchBytes: 32 << 20, WallTimeSeconds: 10, GPU: "none",
		},
	}}

	makeChild := func(id string) PackageManifest {
		child := loadTestIntegrationManifest(t)
		child.ID = id
		child.Extends = []ExtensionBindingSpec{{
			ParentPluginID:       parent.ID,
			ExtensionPointID:     "enrich",
			Interface:            "beamfall.media.enrich",
			InterfaceVersion:     "1.2.0",
			RequestedPermissions: []string{"status-write"},
			RequiredResources: &ExtensionResourceSpec{
				CPUUnits: 1, MemoryBytes: 64 << 20, ScratchBytes: 8 << 20, WallTimeSeconds: 5, GPU: "none",
			},
		}}
		return child
	}

	if err := ValidatePackageExtensions([]PackageManifest{parent, makeChild("child-a")}); err != nil {
		t.Fatalf("valid parent+child rejected: %v", err)
	}

	// Out-of-range interface version
	badVer := makeChild("child-ver")
	badVer.Extends[0].InterfaceVersion = "2.0.0"
	if err := ValidatePackageExtensions([]PackageManifest{parent, badVer}); err == nil {
		t.Fatal("out-of-range interfaceVersion accepted")
	}

	// Permission escalation beyond parent ceiling
	badPerm := makeChild("child-perm")
	badPerm.Permissions = append(badPerm.Permissions, PermissionSpec{
		Kind: "read-catalog", Label: L("Read catalog"), Description: L("Read catalog"), HighRisk: true,
	})
	badPerm.Extends[0].RequestedPermissions = []string{"read-catalog"}
	if err := ValidatePackageExtensions([]PackageManifest{parent, badPerm}); err == nil {
		t.Fatal("permission escalation above permissionCeiling accepted")
	}

	// Exceeding resource ceiling (GPU)
	badRes := makeChild("child-res")
	badRes.Extends[0].RequiredResources.GPU = "required"
	if err := ValidatePackageExtensions([]PackageManifest{parent, badRes}); err == nil {
		t.Fatal("resource escalation above resourceCeiling accepted")
	}

	// Exceeding MaxChildren
	if err := ValidatePackageExtensions([]PackageManifest{parent, makeChild("child-a"), makeChild("child-b")}); err == nil {
		t.Fatal("children exceeding maxChildren accepted")
	}
}

func TestValidatePackageManifestViewerSurfaces(t *testing.T) {
	t.Run("valid search and workflow surfaces accepted", func(t *testing.T) {
		m := loadTestIntegrationManifest(t)
		m.ViewerSurfaces = []ViewerSurfaceSpec{
			{
				ID:                "search",
				Placement:         ViewerSurfacePlacementSearch,
				Title:             L("External Discovery"),
				Description:       L("Query connected third-party providers"),
				SearchPlaceholder: L("Search external catalogs"),
				Searchable:        true,
			},
			{
				ID:        "queue",
				Placement: ViewerSurfacePlacementWorkflow,
				Title:     L("Activity Queue"),
				NavLabel:  L("Queue"),
			},
		}
		if err := ValidatePackageManifest(m); err != nil {
			t.Fatalf("valid viewerSurfaces manifest rejected: %v", err)
		}
	})

	t.Run("workflow tier rejected", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("testdata", "package-"+TierWorkflow+".json")) // #nosec G304 -- fixed test fixture path.
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParsePackageManifest(data)
		if err != nil {
			t.Fatal(err)
		}
		m.ViewerSurfaces = []ViewerSurfaceSpec{{ID: "search", Placement: ViewerSurfacePlacementSearch, Title: L("Search")}}
		if err := ValidatePackageManifest(m); err == nil {
			t.Fatal("workflow manifest with viewerSurfaces accepted")
		}
	})

	t.Run("invalid placement duplicate empty title and markup rejected", func(t *testing.T) {
		cases := []struct {
			name string
			mod  func(*PackageManifest)
		}{
			{
				name: "invalid placement",
				mod: func(m *PackageManifest) {
					m.ViewerSurfaces = []ViewerSurfaceSpec{{ID: "s1", Placement: "sidebar", Title: L("X")}}
				},
			},
			{
				name: "duplicate id",
				mod: func(m *PackageManifest) {
					m.ViewerSurfaces = []ViewerSurfaceSpec{
						{ID: "dup", Placement: ViewerSurfacePlacementSearch, Title: L("A")},
						{ID: "dup", Placement: ViewerSurfacePlacementWorkflow, Title: L("B")},
					}
				},
			},
			{
				name: "blank title",
				mod: func(m *PackageManifest) {
					m.ViewerSurfaces = []ViewerSurfaceSpec{{ID: "s1", Placement: ViewerSurfacePlacementSearch}}
				},
			},
			{
				name: "raw HTML in description",
				mod: func(m *PackageManifest) {
					m.ViewerSurfaces = []ViewerSurfaceSpec{{
						ID:          "s1",
						Placement:   ViewerSurfacePlacementWorkflow,
						Title:       L("Clean"),
						Description: L("<script>alert(1)</script>"),
					}}
				},
			},
			{
				name: "too many surfaces",
				mod: func(m *PackageManifest) {
					var list []ViewerSurfaceSpec
					for i := range MaxViewerSurfaces + 1 {
						list = append(list, ViewerSurfaceSpec{
							ID:        "s" + string(rune('a'+i)),
							Placement: ViewerSurfacePlacementWorkflow,
							Title:     L("Item"),
						})
					}
					m.ViewerSurfaces = list
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := loadTestIntegrationManifest(t)
				tc.mod(&m)
				if err := ValidatePackageManifest(m); err == nil {
					t.Fatalf("case %q unexpectedly accepted", tc.name)
				}
			})
		}
	})
}
