package app

import (
	"context"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/plugin"
)

type stubLibrarySetupValidator struct{}

func (stubLibrarySetupValidator) ValidateLibrarySetup(context.Context, string, sdk.LibrarySetupInput) []sdk.LibrarySetupRefusal {
	return nil
}

func TestActiveLibrarySetupHooksKeepsActiveSetupHooksOnly(t *testing.T) {
	t.Parallel()
	registry, err := plugin.NewRegistry([]plugin.Bundle{testPathBundle()})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	got := activeLibrarySetupHooks(registry, map[string]any{
		testPathPluginID:  stubLibrarySetupValidator{},
		testQueuePluginID: stubLibrarySetupValidator{},
	})
	if len(got) != 1 {
		t.Fatalf("active hooks = %v, want only %s", got, testPathPluginID)
	}
	if _, ok := got[testPathPluginID].(sdk.LibrarySetupValidator); !ok {
		t.Fatalf("active hooks = %v, want %s's validator", got, testPathPluginID)
	}
	if got := activeLibrarySetupHooks(registry, map[string]any{testPathPluginID: struct{}{}}); len(got) != 0 {
		t.Fatalf("a value with no setup hook was kept: %v", got)
	}
}
