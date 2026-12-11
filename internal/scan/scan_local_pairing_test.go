package scan

import (
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestLocalPairingKeyBecomesMediaField: an extractor's opaque pairing_key
// lands on the Media field the motion pairing reads (ADR-0045 A.2).
func TestLocalPairingKeyBecomesMediaField(t *testing.T) {
	fields := mediaFieldsFromLocalMetadata(LocalMetadata{Fields: map[string]any{"pairing_key": " cid:ABC "}})
	for _, field := range fields {
		if field.Name == store.PairingKeyField {
			if field.Type != store.EntityFieldText || field.Text != "cid:ABC" {
				t.Fatalf("pairing field = %+v", field)
			}
			return
		}
	}
	t.Fatalf("fields = %+v, want %s", fields, store.PairingKeyField)
}
