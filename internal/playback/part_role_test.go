package playback

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPartInfoCarriesPartRole: playback Part info marks a motion Part and
// omits partRole for a sequential one (CORE-4203).
func TestPartInfoCarriesPartRole(t *testing.T) {
	motion, err := json.Marshal(PartInfo{Ordinal: 1, PartRole: "motion"})
	if err != nil || !strings.Contains(string(motion), `"partRole":"motion"`) {
		t.Fatalf("motion Part = %s (%v), want partRole motion", motion, err)
	}
	sequential, err := json.Marshal(PartInfo{Ordinal: 0})
	if err != nil || strings.Contains(string(sequential), "partRole") {
		t.Fatalf("sequential Part = %s (%v), want partRole omitted", sequential, err)
	}
}
