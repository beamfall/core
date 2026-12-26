package graph

import (
	"testing"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const partyEligiblePluginID = "party-demo"

// newPartyEligibleHandler binds the seeded Libraries to a plugin that declares
// the party feature, which partyStart now requires (ADR-0237, CORE-3488).
func newPartyEligibleHandler(t *testing.T, st *store.Store, dataDir string) *Handler {
	t.Helper()
	return newPartyHandlerWithArchivePlugin(t, st, dataDir, partyEligiblePluginID)
}

// newPartyHandlerWithArchivePlugin is newPartyEligibleHandler with the plugin of
// library-archive chosen by the caller, so a test can leave it ineligible.
func newPartyHandlerWithArchivePlugin(t *testing.T, st *store.Store, dataDir, archivePlugin string) *Handler {
	t.Helper()
	storetest.SetLibraryPlugin(t, dataDir, "library-local", partyEligiblePluginID)
	storetest.SetLibraryPlugin(t, dataDir, "library-archive", archivePlugin)
	h := newTestHandlerWithStore(st)
	bundle := func(id string) plugin.Bundle {
		return plugin.Bundle{
			ID: plugin.ID(id), Version: "0.1.0", DisplayName: plugin.L(id), MediaLabel: plugin.L("Item"),
			Layouts:            []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
			FeatureEligibility: []string{plugin.FeatureParty},
		}
	}
	// "demo" is the plugin the certification-scale fixtures create Libraries under.
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle(partyEligiblePluginID), bundle("demo")})
	if err != nil {
		t.Fatalf("party plugin registry: %v", err)
	}
	h.plugins = registry
	return h
}

// TestPartyStartRefusesIneligibleLibrary proves partyStart is refused over a
// Library whose plugin does not declare the party feature, and accepted once it
// does (CORE-3488, ADR-0237).
func TestPartyStartRefusesIneligibleLibrary(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	h := newPartyHandlerWithArchivePlugin(t, st, dataDir, "plain-plugin")
	ineligibleLib, err := st.CreateLibrary(t.Context(), "Ineligible", false, "plain-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	refused := postGraphJSON(t, h, authorizeRevealed, `mutation { partyStart(libraryIDs: ["library-local", "`+string(ineligibleLib.ID)+`"]) { id } }`, nil)
	if len(refused.Errors) == 0 {
		t.Fatal("partyStart over an ineligible Library succeeded, want refusal")
	}
	ok := postGraphJSON(t, h, authorizeRevealed, `mutation { partyStart(libraryIDs: ["library-local"]) { id } }`, nil)
	if len(ok.Errors) != 0 {
		t.Fatalf("partyStart over an eligible Library refused: %v", ok.Errors)
	}
}
