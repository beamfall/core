package contract

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/graphshape"
)

func TestValidateVersionTransition(t *testing.T) {
	previous := []byte(`{"contractVersion":"1.1.0","fields":[{"field":"media","effect":"read"}]}`)
	additive := Snapshot{ContractVersion: "1.2.0"}
	if err := unmarshalSnapshotForTest(previous, &additive); err != nil {
		t.Fatal(err)
	}
	additive.ContractVersion = "1.2.0"
	additive.Fields = append(additive.Fields, additive.Fields[0])
	additive.Fields[1].Field = "sessions"
	if err := ValidateVersionTransition(previous, additive); err != nil {
		t.Fatalf("additive minor change rejected: %v", err)
	}

	breaking := additive
	breaking.Fields = breaking.Fields[1:]
	if err := ValidateVersionTransition(previous, breaking); err == nil {
		t.Fatal("breaking minor change passed without a major bump")
	}
	breaking.ContractVersion = "2.0.0"
	if err := ValidateVersionTransition(previous, breaking); err != nil {
		t.Fatalf("breaking major change rejected: %v", err)
	}
}

func TestValidateAdditiveRefresh(t *testing.T) {
	current := Snapshot{
		ContractVersion: "1.8.0",
		Fields:          []graph.SchemaField{graphFieldForTest("media", "read")},
	}
	previous, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	previous = append(previous, '\n')
	if err := ValidateAdditiveRefresh(previous, current); err != nil {
		t.Fatalf("byte-identical same-version refresh rejected: %v", err)
	}

	additive := current
	additive.Fields = append(additive.Fields, graphFieldForTest("sessions", "read"))
	if err := ValidateAdditiveRefresh(previous, additive); err == nil || !strings.Contains(err.Error(), "version bump") {
		t.Fatalf("additive same-version content drift error = %v, want version-bump rejection", err)
	}

	breaking := additive
	breaking.Fields = breaking.Fields[1:]
	if err := ValidateAdditiveRefresh(previous, breaking); err == nil {
		t.Fatal("breaking same-version refresh passed")
	}
	additive.ContractVersion = "1.8.1"
	if err := ValidateAdditiveRefresh(previous, additive); err == nil {
		t.Fatal("version-changing refresh passed")
	}
}

func graphFieldForTest(field, effect string) graph.SchemaField {
	return graph.SchemaField{Field: field, Effect: effect}
}

func unmarshalSnapshotForTest(raw []byte, snapshot *Snapshot) error {
	return json.Unmarshal(raw, snapshot)
}

func TestJSONSubsetTreatsEnumValuesAsASet(t *testing.T) {
	decode := func(raw string) any {
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	previous := decode(`{"name":"sort","enum":["added","duration","title"]}`)
	if !jsonSubset(previous, decode(`{"name":"sort","enum":["added","audience-score","duration","plays","title"]}`)) {
		t.Fatal("a sorted enum gaining values was reported as breaking")
	}
	if jsonSubset(previous, decode(`{"name":"sort","enum":["added","title"]}`)) {
		t.Fatal("an enum losing a value passed as additive")
	}
	if jsonSubset(previous, decode(`{"name":"sort","enum":["added","length","title"]}`)) {
		t.Fatal("an enum renaming a value passed as additive")
	}
}

// TestAdditiveRefreshAllowsOnlyAProtocolIncrease pins CORE-3619's one scalar
// exception: deviceSession.protocol levels are cumulative, so a higher level
// is additive, a lower one is breaking, and every other scalar change still
// needs a major bump.
func TestAdditiveRefreshAllowsOnlyAProtocolIncrease(t *testing.T) {
	base := Snapshot{ContractVersion: "3.11.0", DeviceSession: DeviceSessionContract{Method: "POST", Protocol: 1}}
	previous, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	bumped := base
	bumped.ContractVersion = "3.12.0"
	bumped.DeviceSession.Protocol = 2
	if err := ValidateVersionTransition(previous, bumped); err != nil {
		t.Fatalf("protocol increase rejected as breaking: %v", err)
	}

	higher, err := json.Marshal(bumped)
	if err != nil {
		t.Fatal(err)
	}
	lowered := base
	lowered.ContractVersion = "3.13.0"
	if err := ValidateVersionTransition(higher, lowered); err == nil || !strings.Contains(err.Error(), "lowers deviceSession.protocol") {
		t.Fatalf("protocol decrease passed as additive: %v", err)
	}

	otherScalar := bumped
	otherScalar.DeviceSession.Method = "PUT"
	if err := ValidateVersionTransition(previous, otherScalar); err == nil {
		t.Fatal("a changed deviceSession.method passed as additive alongside the protocol increase")
	}
}

func TestGeneratorDeterminism(t *testing.T) {
	marshal := func(v any) []byte {
		t.Helper()
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return append(raw, '\n')
	}

	if a, b := marshal(Build("")), marshal(Build("")); !bytes.Equal(a, b) {
		t.Fatal("Build(\"\") is not byte-identical across runs")
	}
	if a, b := marshal(Build("3.50.0")), marshal(Build("3.50.0")); !bytes.Equal(a, b) {
		t.Fatal("Build(\"3.50.0\") is not byte-identical across runs")
	}
	if a, b := marshal(BuildFieldInventory()), marshal(BuildFieldInventory()); !bytes.Equal(a, b) {
		t.Fatal("BuildFieldInventory() is not byte-identical across runs")
	}
}

func TestCompatibilityMatrixNestedAndRecursiveMetadata(t *testing.T) {
	base := Snapshot{
		ContractVersion: "3.49.0",
		Fields: []graph.SchemaField{
			{Field: "plugins", Effect: "read", Tier: "session"},
			{Field: "savehomeconfig", Effect: "write", Tier: "session"},
			{Field: "searchresult", Effect: "read", Tier: "session"},
		},
		Nested: []graph.NestedSchemaField{
			{
				Field: "plugins",
				Kind:  "object",
				Children: []graph.NestedField{
					{Name: "id", Kind: "scalar"},
					{Name: "mediaClassLabels", Kind: "map", Optional: true, Nullable: true, Elem: &graphshape.Field{
						Kind: "map",
						Elem: &graphshape.Field{Kind: "scalar"},
					}},
				},
			},
			{
				Field: "savehomeconfig",
				Kind:  "object",
				Children: []graph.NestedField{
					{Name: "customized", Kind: "scalar"},
				},
			},
			{
				Field: "searchresult",
				Kind:  "object",
				Children: []graph.NestedField{
					{
						Name: "items",
						Kind: "list",
						Elem: &graphshape.Field{
							Kind: "object",
							Children: []graph.NestedField{
								{Name: "id", Kind: "scalar"},
								{Name: "year", Kind: "scalar", Optional: true},
								{Name: "year", Kind: "scalar", Optional: true},
							},
						},
					},
				},
			},
		},
	}
	previous, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}

	// Additive minor transition (3.49.0 -> 3.50.0):
	// - WireShaper adds plugins.libraryDefaults
	// - nilable map elem gains nullable: true
	// - embedded duplicate year is deduplicated while preserving the field
	// - savehomeconfig gains recursive SmartRuleGroup arguments
	additive := base
	additive.ContractVersion = "3.50.0"
	additive.Nested = []graph.NestedSchemaField{
		{
			Field: "plugins",
			Kind:  "object",
			Children: []graph.NestedField{
				{Name: "id", Kind: "scalar"},
				{
					Name:     "libraryDefaults",
					Kind:     "object",
					Optional: true,
					Nullable: true,
					Children: []graph.NestedField{
						{Name: "Icon", Kind: "scalar"},
						{Name: "Restricted", Kind: "scalar"},
					},
				},
				{Name: "mediaClassLabels", Kind: "map", Optional: true, Nullable: true, Elem: &graphshape.Field{
					Kind:     "map",
					Nullable: true,
					Elem:     &graphshape.Field{Kind: "scalar"},
				}},
			},
		},
		{
			Field: "savehomeconfig",
			Kind:  "object",
			Arguments: []graph.NestedArgument{
				{
					Name: "config",
					Kind: "object",
					Fields: []graph.NestedArgument{
						{
							Name: "conditions",
							Kind: "list",
							Elem: &graph.NestedArgument{
								Kind: "object",
								Fields: []graph.NestedArgument{
									{Name: "group", Kind: "object", Optional: true, Recursive: true},
								},
							},
						},
						{Name: "match", Kind: "string", Enum: []string{"all", "any", "none"}},
					},
				},
			},
			Children: []graph.NestedField{
				{Name: "customized", Kind: "scalar"},
			},
		},
		{
			Field: "searchresult",
			Kind:  "object",
			Children: []graph.NestedField{
				{
					Name: "items",
					Kind: "list",
					Elem: &graphshape.Field{
						Kind: "object",
						Children: []graph.NestedField{
							{Name: "id", Kind: "scalar"},
							{Name: "year", Kind: "scalar", Optional: true},
						},
					},
				},
			},
		},
	}
	if err := ValidateVersionTransition(previous, additive); err != nil {
		t.Fatalf("additive nested/recursive transition rejected: %v", err)
	}

	// Matrix of breaking transitions that must fail minor (3.50.0) and pass major (4.0.0).
	additiveBytes, err := json.Marshal(additive)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Snapshot)
	}{
		{
			name: "change nested kind map to object",
			mutate: func(s *Snapshot) {
				s.Nested[0].Children[2].Kind = "object"
			},
		},
		{
			name: "remove recursive marker on input node",
			mutate: func(s *Snapshot) {
				s.Nested[1].Arguments[0].Fields[0].Elem.Fields[0].Recursive = false
			},
		},
		{
			name: "remove child field",
			mutate: func(s *Snapshot) {
				s.Nested[2].Children[0].Elem.Children = s.Nested[2].Children[0].Elem.Children[:1]
			},
		},
		{
			name: "remove argument enum value",
			mutate: func(s *Snapshot) {
				s.Nested[1].Arguments[0].Fields[1].Enum = []string{"all", "any"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var broken Snapshot
			if err := json.Unmarshal(additiveBytes, &broken); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&broken)
			broken.ContractVersion = "3.51.0"
			if err := ValidateVersionTransition(additiveBytes, broken); err == nil {
				t.Fatalf("%s passed minor bump without major version increment", tc.name)
			}
			broken.ContractVersion = "4.0.0"
			if err := ValidateVersionTransition(additiveBytes, broken); err != nil {
				t.Fatalf("%s rejected even on major bump: %v", tc.name, err)
			}
		})
	}
}
