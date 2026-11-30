package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/graph"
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
