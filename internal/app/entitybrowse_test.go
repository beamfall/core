package app

import (
	"reflect"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

func TestActiveEntityBrowseRulesKeepsOnlyDeclaredRules(t *testing.T) {
	t.Parallel()
	registry, err := plugin.NewRegistry([]plugin.Bundle{testHydrationBundle()})
	if err != nil {
		t.Fatal(err)
	}
	want := []EntityBrowseSource{
		{Relation: "album-artist", FromKind: "album"},
		{Relation: "appears-on", ExcludeMediaRelation: "album-track"},
	}
	rules := []EntityBrowseRule{
		{PluginID: "inactive", Kind: "artist", Sources: want},
		{PluginID: testHydrationPluginID, Kind: "artist", Sources: want},
		{PluginID: testHydrationPluginID, Kind: "artist", Sources: []EntityBrowseSource{
			{Relation: "appears-on", ExcludeMediaRelation: "album-artist"},
		}},
		// An attribute filter must name an attribute the relation declares.
		{PluginID: testHydrationPluginID, Kind: "artist", Sources: []EntityBrowseSource{
			{Relation: "appears-on", Attribute: "role", Value: "author"},
		}},
		{PluginID: testHydrationPluginID, Kind: "album", Sources: []EntityBrowseSource{
			{Relation: "album-artist", FromKind: "album"},
		}},
	}
	got := activeEntityBrowseRules(registry, rules, nil)
	if kinds := got[testHydrationPluginID]; len(got) != 1 || len(kinds) != 1 || !reflect.DeepEqual(kinds["artist"], want) {
		t.Fatalf("active browse rules = %+v, want only artist sources %+v", got, want)
	}
}

func TestDeclaredCreditFilterSupersedesLegacyBrowseRule(t *testing.T) {
	t.Parallel()
	bundle := testHydrationBundle()
	rule := EntityBrowseRule{PluginID: string(bundle.ID), Kind: "artist", Sources: []EntityBrowseSource{{Relation: "appears-on"}}}
	legacy, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	if got := activeEntityBrowseRules(legacy, []EntityBrowseRule{rule}, nil); !reflect.DeepEqual(got[bundle.ID][rule.Kind], rule.Sources) {
		t.Fatalf("legacy rule = %v, want %v", got, rule.Sources)
	}

	bundle.CreditRoles = []plugin.CreditRoleSpec{{ID: "primary", Label: plugin.L("Primary")}}
	bundle.Layouts[0].Sections = append(bundle.Layouts[0].Sections, plugin.SectionSpec{
		ID: "role-shelf", Kind: "shelf", Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: rule.Kind, CreditRole: "primary"},
	})
	declared, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	if got := activeEntityBrowseRules(declared, []EntityBrowseRule{rule}, nil); len(got) != 0 {
		t.Fatalf("legacy rule survived a declared credit filter: %v", got)
	}
}
