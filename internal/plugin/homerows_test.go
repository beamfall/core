package plugin

import (
	"strings"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

func testHomeRowSpec(id string, suggested bool) HomeRowSpec {
	return HomeRowSpec{
		SectionSpec: SectionSpec{
			ID:          id,
			Kind:        "shelf",
			Title:       L("Row " + id),
			ArtworkSlot: "poster",
			Source:      SourceSpec{Kind: "recent"},
		},
		Suggested: suggested,
	}
}

func TestHomeRowCatalogStableKeysAndSuggestedLimit(t *testing.T) {
	b1 := inventoryBundle("music")
	b1.HomeRows = []HomeRowSpec{
		testHomeRowSpec("new-releases", true),
		testHomeRowSpec("top-albums", true),
		testHomeRowSpec("genres", false),
	}

	b2 := inventoryBundle("familyarchive") // legacy alias -> "archive"
	b2.HomeRows = []HomeRowSpec{
		testHomeRowSpec("recent-memories", true),
	}

	b3 := inventoryBundle("empty-plugin")

	got, err := HomeRowCatalog([]Bundle{b1, b2, b3})
	if err != nil {
		t.Fatalf("HomeRowCatalog: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("HomeRowCatalog len = %d, want 4", len(got))
	}

	want := []struct {
		key       string
		pluginID  ID
		rowID     string
		suggested bool
	}{
		{key: "plugin.music.new-releases", pluginID: "music", rowID: "new-releases", suggested: true},
		{key: "plugin.music.top-albums", pluginID: "music", rowID: "top-albums", suggested: true},
		{key: "plugin.music.genres", pluginID: "music", rowID: "genres", suggested: false},
		{key: "plugin.archive.recent-memories", pluginID: "archive", rowID: "recent-memories", suggested: true},
	}
	for i, w := range want {
		c := got[i]
		if c.Key != w.key || c.PluginID != w.pluginID || c.RowID != w.rowID || c.Suggested != w.suggested {
			t.Fatalf("candidate[%d] = %+v, want %+v", i, c, w)
		}
	}
}

func TestHomeRowCatalogValidationErrors(t *testing.T) {
	t.Run("more than 2 suggested rows", func(t *testing.T) {
		b := inventoryBundle("filmtv")
		b.HomeRows = []HomeRowSpec{
			testHomeRowSpec("row-1", true),
			testHomeRowSpec("row-2", true),
			testHomeRowSpec("row-3", true),
		}
		if _, err := HomeRowCatalog([]Bundle{b}); err == nil || !strings.Contains(err.Error(), "suggested") {
			t.Fatalf("HomeRowCatalog(>2 suggested) err = %v, want suggested limit error", err)
		}
	})

	t.Run("more than max 8 home rows", func(t *testing.T) {
		b := inventoryBundle("filmtv")
		for i := range sdk.MaxHomeRows + 1 {
			b.HomeRows = append(b.HomeRows, testHomeRowSpec("row-"+string(rune('a'+i)), false))
		}
		if _, err := HomeRowCatalog([]Bundle{b}); err == nil || !strings.Contains(err.Error(), "exceeds max") {
			t.Fatalf("HomeRowCatalog(>8 rows) err = %v, want max rows error", err)
		}
	})

	t.Run("duplicate row ID within plugin", func(t *testing.T) {
		b := inventoryBundle("filmtv")
		b.HomeRows = []HomeRowSpec{
			testHomeRowSpec("dup-row", true),
			testHomeRowSpec("dup-row", false),
		}
		if _, err := HomeRowCatalog([]Bundle{b}); err == nil || !strings.Contains(err.Error(), "duplicate home row ID") {
			t.Fatalf("HomeRowCatalog(dup row) err = %v, want duplicate row error", err)
		}
	})

	t.Run("duplicate plugin ID across bundles", func(t *testing.T) {
		b1 := inventoryBundle("music")
		b2 := inventoryBundle("music")
		if _, err := HomeRowCatalog([]Bundle{b1, b2}); err == nil || !strings.Contains(err.Error(), "duplicate plugin ID") {
			t.Fatalf("HomeRowCatalog(dup plugin) err = %v, want duplicate plugin error", err)
		}
	})

	t.Run("invalid row ID", func(t *testing.T) {
		b := inventoryBundle("music")
		b.HomeRows = []HomeRowSpec{testHomeRowSpec("Bad_Row", false)}
		if _, err := HomeRowCatalog([]Bundle{b}); err == nil || !strings.Contains(err.Error(), "invalid home row ID") {
			t.Fatalf("HomeRowCatalog(bad row ID) err = %v, want invalid row ID error", err)
		}
	})
}
