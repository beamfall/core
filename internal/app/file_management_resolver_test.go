package app

import (
	"testing"

	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	sdk "github.com/beamfall/plugin-sdk"
)

type scopeParser struct{ scope string }

func (*scopeParser) Parse(string, scanpkg.ParseProbe) (scanpkg.ParsedMedia, bool) {
	return scanpkg.ParsedMedia{}, false
}

func (p *scopeParser) ParseWithContext(_ string, _ scanpkg.ParseProbe, c scanpkg.ParseContext) (scanpkg.ParsedMedia, bool) {
	p.scope = c.FamilyScope
	return scanpkg.ParsedMedia{Title: "read"}, true
}

// The Store calls the lookup with its lock held (CORE-5042): a sandboxed
// parser, whose host calls may reach the Store, is never offered.
func TestFileManagementResolver(t *testing.T) {
	registry, err := plugin.NewRegistry([]plugin.Bundle{{
		ID: "examplefiles", Version: "0.1.0", SDKFloor: "0.1.0", SDKCeiling: "0.99.0",
		DisplayName: plugin.L("Files"), MediaLabel: plugin.L("Item"),
		Layouts:        []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		FileManagement: &sdk.FileManagementSpec{StorageBacked: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	parser := &scopeParser{}
	owner := fileManagementResolver(registry, map[string]scanpkg.FilenameParser{"examplefiles": parser})("examplefiles")
	if owner.Spec == nil || !owner.Spec.StorageBacked || owner.ParsePath == nil {
		t.Fatalf("owner = %+v, want the plugin's spec and parser", owner)
	}
	if parsed, ok := owner.ParsePath("/x", "scope"); !ok || parsed.Title != "read" || parser.scope != "scope" {
		t.Errorf("ParsePath = %+v, %v with scope %q", parsed, ok, parser.scope)
	}
	sandboxed := fileManagementResolver(registry, map[string]scanpkg.FilenameParser{"examplefiles": &wasmScanParser{}})("examplefiles")
	if sandboxed.Spec == nil || sandboxed.ParsePath != nil {
		t.Errorf("sandboxed owner = %+v, want a spec and no parser", sandboxed)
	}
	if unbound := fileManagementResolver(registry, nil)(""); unbound.Spec != nil || unbound.ParsePath != nil {
		t.Errorf("unbound owner = %+v, want nothing", unbound)
	}
}
