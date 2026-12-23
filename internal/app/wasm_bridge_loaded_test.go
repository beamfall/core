package app

import (
	"testing"

	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestLoadedOnlyDropsModulesTheHostRefused(t *testing.T) {
	modules := []plugin.ActiveWASMModule{{Bundle: plugin.Bundle{ID: "kept"}}, {Bundle: plugin.Bundle{ID: "revoked"}}}
	got := loadedOnly(modules, []sdk.ID{"kept"})
	if len(got) != 1 || got[0].Bundle.ID != "kept" {
		t.Fatalf("loaded = %v", got)
	}
}
