package graph

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestMediaFileInfoCarriesPartRole: a still's paired motion clip is marked
// "motion" on the wire and an ordinary Part omits partRole (CORE-4203).
func TestMediaFileInfoCarriesPartRole(t *testing.T) {
	t.Parallel()
	motion, err := json.Marshal(mediaFileInfo(store.MediaFile{PartOrdinal: 1, PartRole: "motion"}))
	if err != nil || !strings.Contains(string(motion), `"partRole":"motion"`) {
		t.Fatalf("motion Part = %s (%v), want partRole motion", motion, err)
	}
	ordinary, err := json.Marshal(mediaFileInfo(store.MediaFile{}))
	if err != nil || strings.Contains(string(ordinary), "partRole") {
		t.Fatalf("ordinary Part = %s (%v), want partRole omitted", ordinary, err)
	}
}
