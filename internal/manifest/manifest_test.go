package manifest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestNilRegistryTreatsPluginBoundLibraryAsPluginless(t *testing.T) {
	st := storetest.Open(t)
	if _, err := st.CreateLibrary(context.Background(), "Imported", false, "missing-plugin", "profile-default"); err != nil {
		t.Fatal(err)
	}
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	document, err := NewService(st, nil, nil).Document(context.Background(), scope)
	if err != nil {
		t.Fatalf("nil registry document: %v", err)
	}
	for _, node := range document.Navigation {
		if node.LibraryID == document.Libraries[0].ID && node.LayoutID != "layout-home" {
			t.Fatalf("plugin-bound library layout = %q, want pluginless fallback", node.LayoutID)
		}
	}
	if len(document.Layouts) != 1 || document.Layouts[0].ID != "layout-home" {
		t.Fatalf("nil registry layouts = %+v, want only home", document.Layouts)
	}
}

func TestDocumentHidesRestrictedLibraries(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := libraryIDs(doc), []string{"library-local"}; !equalStrings(got, want) {
		t.Fatalf("libraries = %v, want %v", got, want)
	}
	if containsTitle(doc, "Archive") {
		t.Fatal("hidden manifest includes restricted Library title")
	}
	if doc.Revealed {
		t.Fatal("hidden manifest is stamped revealed")
	}
}

func TestDocumentIncludesRestrictedLibrariesWhenRevealed(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-revealed")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := libraryIDs(doc), []string{"library-local", "library-archive"}; !equalStrings(got, want) {
		t.Fatalf("libraries = %v, want %v", got, want)
	}
	if !containsTitle(doc, "Archive") {
		t.Fatal("revealed manifest is missing restricted Library title")
	}
	if !doc.Revealed {
		t.Fatal("revealed manifest is not stamped revealed")
	}
}

func TestDocumentHonorsManagedProfileAccess(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-managed")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	if doc.ProfileID != "profile-managed" {
		t.Fatalf("ProfileID = %q, want profile-managed", doc.ProfileID)
	}
	if got, want := libraryIDs(doc), []string{"library-local"}; !equalStrings(got, want) {
		t.Fatalf("libraries = %v, want %v", got, want)
	}
}

func TestHomeLayoutIncludesProfileScopedMostPlayedRail(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	home := layoutByID(doc, "layout-home")
	section := sectionByID(home, "your-most-played")
	if section.Title.Resolve("") != "Your Most-Played" || section.Source.Kind != "most-played" {
		t.Fatalf("most-played section = %#v", section)
	}
}

// Home follows ADR-0028 §9: Up Next sits right after Continue Watching
// (CORE-2822), so the next item after a finished one is one click away.
func TestHomeLayoutPutsUpNextAfterContinueWatching(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	home := layoutByID(doc, "layout-home")
	if len(home.Sections) < 2 {
		t.Fatalf("home sections = %#v", home.Sections)
	}
	if got := home.Sections[0].Source.Kind; got != "continue-watching" {
		t.Fatalf("first home source = %q, want continue-watching", got)
	}
	upNext := home.Sections[1]
	if upNext.ID != "next-up" || upNext.Kind != "shelf" || upNext.Source.Kind != "next-up" ||
		upNext.Title.Resolve("") != "Up Next" {
		t.Fatalf("second home section = %#v", upNext)
	}
}

func TestDocumentListsDemoSeedLibraries(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir(), store.Options{SeedProfile: store.SeedProfileDemo})
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer st.Close()
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil)
	authService := auth.NewService(st)

	hidden, err := authService.Scope(context.Background(), "session-demo-viewer")
	if err != nil {
		t.Fatal(err)
	}
	hiddenDoc, err := service.Document(context.Background(), hidden)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := libraryIDs(hiddenDoc), []string{"library-demo-open", "library-demo-archive"}; !equalStrings(got, want) {
		t.Fatalf("hidden demo libraries = %v, want %v", got, want)
	}

	revealed, err := authService.Scope(context.Background(), "session-demo-revealed")
	if err != nil {
		t.Fatal(err)
	}
	revealedDoc, err := service.Document(context.Background(), revealed)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := libraryIDs(revealedDoc), []string{"library-demo-open", "library-demo-archive", "library-demo-guarded"}; !equalStrings(got, want) {
		t.Fatalf("revealed demo libraries = %v, want %v", got, want)
	}
}

func TestDocumentAddsSmartCollectionsToHomeLayout(t *testing.T) {
	st := storetest.Open(t)
	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	collection, err := st.CreateSmartCollection(context.Background(), store.SmartCollection{
		LibraryID:  "library-local",
		Name:       "For This Profile",
		SourceExpr: `{"kind":"recently-added"}`,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil)
	authService := auth.NewService(st)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	home := doc.Layouts[0]
	section := home.Sections[len(home.Sections)-1]
	if section.ID != "smart-"+string(collection.ID) || section.Title.Resolve("") != "For This Profile" {
		t.Fatalf("smart collection section = %#v", section)
	}
	if section.Source.Kind != "smart-collection" || section.Source.Value != string(collection.ID) {
		t.Fatalf("smart collection source = %#v", section.Source)
	}
}

func newTestService(t *testing.T) (*Service, *auth.Service) {
	t.Helper()
	st := storetest.Open(t)
	return NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil), auth.NewService(st)
}

func libraryIDs(doc Document) []string {
	ids := make([]string, len(doc.Libraries))
	for i, library := range doc.Libraries {
		ids[i] = library.ID
	}
	return ids
}

func containsTitle(doc Document, title string) bool {
	for _, library := range doc.Libraries {
		if library.Title == title {
			return true
		}
	}
	for _, node := range doc.Navigation {
		if node.Title.Resolve("") == title {
			return true
		}
	}
	return false
}

func layoutByID(doc Document, id string) Layout {
	for _, layout := range doc.Layouts {
		if layout.ID == id {
			return layout
		}
	}
	return Layout{}
}

func sectionByID(layout Layout, id string) Section {
	for _, section := range layout.Sections {
		if section.ID == id {
			return section
		}
	}
	return Section{}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPluginBoundLibraryGetsPluginLayout(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		EntityKinds: []plugin.EntityKind{
			{Name: "crew-member", Archetype: "person"},
		},
		Layouts: []plugin.LayoutSpec{
			{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
				{ID: "fresh", Kind: "shelf", Title: plugin.L("Fresh Entries"), ArtworkSlot: "poster", Source: plugin.SourceSpec{Kind: "recently-added"}},
				{ID: "everything", Kind: "grid", Title: plugin.L("All Entries"), Source: plugin.SourceSpec{Kind: "all-items"}},
				{ID: "discover", Kind: "shelf", Title: plugin.L("Directory Discover"), Source: plugin.SourceSpec{Kind: "directory", Value: "trending"}},
			}},
			{ID: "crew", Role: "detail", EntityKind: "crew-member", Sections: []plugin.SectionSpec{
				{ID: "roster", Kind: "list", Title: plugin.L("Roster"), Source: plugin.SourceSpec{Kind: "entity-media"}},
			}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	authService := auth.NewService(st)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	var node NavigationNode
	for _, n := range document.Navigation {
		if n.ID == "library-starlogs" {
			node = n
		}
	}
	if node.LayoutID != "layout-starlog" {
		t.Fatalf("plugin library layoutID = %q, want layout-starlog (nav: %#v)", node.LayoutID, document.Navigation)
	}
	var layout Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog" {
			layout = l
		}
	}
	if len(layout.Sections) != 3 || layout.Sections[0].Title.Resolve("") != "Fresh Entries" || layout.Sections[1].Source.Kind != "all-items" {
		t.Fatalf("plugin layout = %#v", layout)
	}
	if source := layout.Sections[2].Source; source.Kind != "directory" || source.Value != "trending" {
		t.Fatalf("directory discover source = %#v, want directory/trending", source)
	}
	// The generic home layout still exists and stays first.
	if document.Layouts[0].ID != "layout-home" {
		t.Fatalf("layout order = %#v, want layout-home first", document.Layouts)
	}
	// Additional (non-browse) Layouts are emitted under their stable
	// "layout-<plugin>-<layoutID>" wire IDs, unreferenced by navigation.
	var detail Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog-crew" {
			detail = l
		}
	}
	if len(detail.Sections) != 1 || detail.Sections[0].ID != "roster" {
		t.Fatalf("detail layout = %#v, want the crew roster section (layouts: %#v)", detail, document.Layouts)
	}
	// Detail Layouts carry their role + entity-kind binding so clients can
	// route an opened entity to the right Layout; the browse Layout keeps
	// its historical shape (both omitted).
	if detail.Role != "detail" || detail.EntityKind != "crew-member" {
		t.Fatalf("detail layout routing metadata = role %q, entityKind %q, want detail/crew-member", detail.Role, detail.EntityKind)
	}
	if layout.Role != "" || layout.EntityKind != "" {
		t.Fatalf("browse layout carries routing metadata: role %q, entityKind %q", layout.Role, layout.EntityKind)
	}
	// The entity-scoped Source travels as the bare kind — the context
	// entity comes from the request, never the manifest.
	if source := detail.Sections[0].Source; source.Kind != "entity-media" || source.EntityKind != "" || len(source.FieldFilters) != 0 {
		t.Fatalf("detail source = %#v, want bare entity-media", source)
	}
	for _, n := range document.Navigation {
		if n.LayoutID == "layout-starlog-crew" {
			t.Fatalf("navigation references the detail layout: %#v", n)
		}
	}
}

// TestManifestTitleWireShape pins the ADR-0034 locale-map wire rule: an
// English-only title serializes as the plain-string shorthand (existing
// English clients keep their shape), while a title carrying translations
// serializes as the full locale map for client-side BCP-47 resolution.
func TestManifestTitleWireShape(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
			{ID: "fresh", Kind: "shelf",
				Title:       plugin.LocaleString{"en": "Fresh Entries", "fr": "Entrées fraîches"},
				ArtworkSlot: "poster", Source: plugin.SourceSpec{Kind: "recently-added"}},
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	authService := auth.NewService(st)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(data)
	// English-only entries keep the plain-string shorthand (Library titles
	// are user data and never gain translations; core-served titles like
	// "Home" are translated and ride the map form below).
	if !strings.Contains(wire, `"title":"Local Library"`) {
		t.Fatalf("English-only title lost its plain-string shorthand: %s", wire)
	}
	// Translated entries ship the full locale map.
	if !strings.Contains(wire, `"title":{"en":"Fresh Entries","fr":"Entrées fraîches"}`) {
		t.Fatalf("translated title did not serialize as a locale map: %s", wire)
	}
}

// TestManifestHasAmbientEntry pins the ADR-0035 §1 contribution: one top-level
// "Ambient" Navigation entry, present and well-formed, on every manifest
// (independent of plugins or libraries). It is a fixed-vocabulary posture named
// by shape (View "ambient") — generic, no domain vocab (invariant #1/#3) — and
// carries no LayoutID, since the ambient session assembles its Ambient Queue
// live from a Source rather than browsing a Layout.
func TestManifestHasAmbientEntry(t *testing.T) {
	service, authService := newTestService(t)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	var ambient *NavigationNode
	for i := range doc.Navigation {
		if doc.Navigation[i].ID == "ambient" {
			ambient = &doc.Navigation[i]
			break
		}
	}
	if ambient == nil {
		t.Fatalf("manifest has no top-level Ambient navigation entry: %+v", doc.Navigation)
	}
	if ambient.View != "ambient" {
		t.Fatalf("Ambient entry View = %q, want %q", ambient.View, "ambient")
	}
	if ambient.LayoutID != "" {
		t.Fatalf("Ambient entry carries LayoutID %q, want none (queue is live-assembled, not a Layout)", ambient.LayoutID)
	}
	if ambient.LibraryID != "" {
		t.Fatalf("Ambient entry carries LibraryID %q, want none (top-level posture)", ambient.LibraryID)
	}
	if got := ambient.Title.Resolve("en"); got != "Ambient" {
		t.Fatalf("Ambient entry English title = %q, want %q", got, "Ambient")
	}
}

// TestSourceFieldFiltersWireShape pins the filter serialization rule: a
// Section's declared FieldFilters travel on its wire SourceSpec (clients echo
// them back on sourceItems), and filterless Sources omit the key entirely so
// existing payload shapes stay byte-identical.
func TestSourceFieldFiltersWireShape(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		MediaFields: []plugin.FieldSpec{
			{Name: "phase", Type: "text"},
			{Name: "score", Type: "number"},
			{Name: "verified", Type: "flag"},
			{Name: "released", Type: "date"},
			{Name: "runtime", Type: "number"},
		},
		Layouts: []plugin.LayoutSpec{
			{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
				{ID: "everything", Kind: "grid", Title: plugin.L("All Entries"),
					Source: plugin.SourceSpec{Kind: "all-items"}},
				{ID: "flights", Kind: "grid", Title: plugin.L("Flights"),
					Source: plugin.SourceSpec{Kind: "all-items",
						FieldFilters: map[string]any{
							"phase":    "flight",
							"score":    8.5,
							"verified": true,
							"released": "2020-07-04T12:00:00Z",
							"runtime":  map[string]any{"gte": 90, "lte": 120},
						}}},
			}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	var layout Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog" {
			layout = l
		}
	}
	if len(layout.Sections) != 2 {
		t.Fatalf("layout = %#v, want both grids", layout)
	}
	if got := layout.Sections[1].Source.FieldFilters; got["phase"] != "flight" {
		t.Fatalf("filtered source = %#v, want phase=flight", layout.Sections[1].Source)
	}

	plain, err := json.Marshal(layout.Sections[0].Source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "fieldFilters") {
		t.Fatalf("filterless source serializes fieldFilters: %s", plain)
	}
	filtered, err := json.Marshal(layout.Sections[1].Source)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"fieldFilters":{"phase":"flight","released":"2020-07-04T12:00:00Z","runtime":{"gte":90,"lte":120},"score":8.5,"verified":true}`; !strings.Contains(string(filtered), want) {
		t.Fatalf("filtered source wire = %s, want %s", filtered, want)
	}

	var round plugin.SourceSpec
	if err := json.Unmarshal(filtered, &round); err != nil {
		t.Fatal(err)
	}
	if got := round.FieldFilters["phase"]; got != "flight" {
		t.Fatalf("phase filter = %#v, want flight", got)
	}
	if got := round.FieldFilters["score"]; got != float64(8.5) {
		t.Fatalf("score filter = %#v, want 8.5", got)
	}
	if got := round.FieldFilters["verified"]; got != true {
		t.Fatalf("verified filter = %#v, want true", got)
	}
	if got := round.FieldFilters["released"]; got != "2020-07-04T12:00:00Z" {
		t.Fatalf("released filter = %#v, want RFC3339 string", got)
	}
	rangeFilter, ok := round.FieldFilters["runtime"].(map[string]any)
	if !ok {
		t.Fatalf("runtime filter = %#v, want range object", round.FieldFilters["runtime"])
	}
	if rangeFilter["gte"] != float64(90) || rangeFilter["lte"] != float64(120) {
		t.Fatalf("runtime range = %#v, want gte/lte numbers", rangeFilter)
	}
}

// TestFilterBarAndAccentWireShape pins the BF-20 wire additions: a
// filter-bar Section's declared options travel as the `filters` array (and
// every other Section omits the key), and a bound plugin's accent rides the
// LibrarySummary as `accent` (omitted for plugin-less Libraries) — both
// additive, so existing payload shapes stay byte-identical.
func TestFilterBarAndAccentWireShape(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		Accent:       "#3FA6C9",
		MediaFields:  []plugin.FieldSpec{{Name: "phase", Type: "text"}},
		Layouts: []plugin.LayoutSpec{
			{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
				{ID: "refine", Kind: "filter-bar", Title: plugin.L("Refine"),
					Source: plugin.SourceSpec{Kind: "all-items"},
					FilterOptions: []plugin.FilterOption{
						{Field: "phase", Value: "flight",
							Label: plugin.LocaleString{"en": "Flights", "fr": "Vols"}},
					}},
				{ID: "everything", Kind: "grid", Title: plugin.L("All Entries"),
					Source: plugin.SourceSpec{Kind: "all-items"}},
			}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	var layout Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog" {
			layout = l
		}
	}
	if len(layout.Sections) != 2 {
		t.Fatalf("layout = %#v, want filter-bar plus grid", layout)
	}
	bar, err := json.Marshal(layout.Sections[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `"filters":[{"field":"phase","value":"flight","label":{"en":"Flights","fr":"Vols"}}]`; !strings.Contains(string(bar), want) {
		t.Fatalf("filter-bar wire = %s, want %s", bar, want)
	}
	grid, err := json.Marshal(layout.Sections[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(grid), "filters") {
		t.Fatalf("optionless section serializes filters: %s", grid)
	}

	plain, plugged := LibrarySummary{}, LibrarySummary{}
	for _, library := range document.Libraries {
		if library.PluginID != nil && *library.PluginID == "starlog" {
			plugged = library
		} else {
			plain = library
		}
	}
	if plugged.Accent != "#3FA6C9" {
		t.Fatalf("plugin-bound library accent = %q, want #3FA6C9", plugged.Accent)
	}
	plainWire, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainWire), "accent") {
		t.Fatalf("plugin-less library serializes accent: %s", plainWire)
	}
}

// TestSourceEntityFilterWireShape pins the entity-relation filter's wire rule,
// mirroring FieldFilters: a Section's declared EntityFilter travels on its
// wire SourceSpec as the entityFilter object (clients echo it back on
// sourceItems), and filterless Sources omit the key so existing payload
// shapes stay byte-identical.
func TestSourceEntityFilterWireShape(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		EntityKinds: []plugin.EntityKind{
			{Name: "maker", DisplayName: plugin.L("Maker"), Archetype: "category",
				Relations: []plugin.RelationSpec{{Name: "made", ToKind: plugin.MediaKindName}}},
		},
		Layouts: []plugin.LayoutSpec{
			{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
				{ID: "everything", Kind: "grid", Title: plugin.L("All Entries"),
					Source: plugin.SourceSpec{Kind: "all-items"}},
				{ID: "acme", Kind: "shelf", Title: plugin.L("From Acme"),
					Source: plugin.SourceSpec{Kind: "all-items",
						EntityFilter: &plugin.EntityFilter{Kind: "maker", Name: "Acme"}}},
			}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}

	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	var layout Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog" {
			layout = l
		}
	}
	if len(layout.Sections) != 2 {
		t.Fatalf("layout = %#v, want both sections", layout)
	}
	filter := layout.Sections[1].Source.EntityFilter
	if filter == nil || filter.Kind != "maker" || filter.Name != "Acme" {
		t.Fatalf("filtered source = %#v, want maker/Acme entity filter", layout.Sections[1].Source)
	}

	plain, err := json.Marshal(layout.Sections[0].Source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "entityFilter") {
		t.Fatalf("filterless source serializes entityFilter: %s", plain)
	}
	filtered, err := json.Marshal(layout.Sections[1].Source)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"entityFilter":{"kind":"maker","name":"Acme"}`; !strings.Contains(string(filtered), want) {
		t.Fatalf("filtered source wire = %s, want %s", filtered, want)
	}
}

// TestPlaybackAffordancesSectionReachesDetailLayout proves the manifest
// mechanically passes a playback-affordances Section — the Resume CTA plus
// direct-play/AirPlay chips of the approved iOS detail mockup — through to the
// compiled detail Layout (RECON-IOS-DETAIL). The wire kind and its affordances
// come from the plugin's ADR-0014 Section declaration; core only forwards them.
func TestPlaybackAffordancesSectionReachesDetailLayout(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{{
		ID:           "starlog",
		DisplayName:  plugin.L("Starlog"),
		MediaLabel:   plugin.L("Entry"),
		MediaClasses: []string{"video"},
		Layouts: []plugin.LayoutSpec{
			{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
				{ID: "everything", Kind: "grid", Title: plugin.L("All Entries"), Source: plugin.SourceSpec{Kind: "all-items"}},
			}},
			{ID: "entry", Role: "detail", Sections: []plugin.SectionSpec{
				{
					ID:                  "playback",
					Kind:                "playback-affordances",
					Title:               plugin.L("Play"),
					Source:              plugin.SourceSpec{Kind: "entity-media"},
					PlaybackAffordances: []string{"resume", "direct-play", "airplay"},
				},
			}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(context.Background(), "Starlogs", false, "starlog", "profile-default"); err != nil {
		t.Fatal(err)
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	authService := auth.NewService(st)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}

	var detail Layout
	for _, l := range document.Layouts {
		if l.ID == "layout-starlog-entry" {
			detail = l
		}
	}
	if len(detail.Sections) != 1 || detail.Sections[0].Kind != "playback-affordances" {
		t.Fatalf("detail layout = %#v, want one playback-affordances section", detail)
	}
	if got := detail.Sections[0].PlaybackAffordances; len(got) != 3 ||
		got[0] != "resume" || got[1] != "direct-play" || got[2] != "airplay" {
		t.Fatalf("playback affordances = %#v, want [resume direct-play airplay]", got)
	}

	// The affordances travel on the wire under a stable "playbackAffordances"
	// key so every renderer (starting with the iOS detail screen) inherits the
	// Resume CTA and direct-play/AirPlay chips.
	wire, err := json.Marshal(detail.Sections[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `"playbackAffordances":["resume","direct-play","airplay"]`; !strings.Contains(string(wire), want) {
		t.Fatalf("playback-affordances section wire = %s, want %s", wire, want)
	}

	// A Section without playback affordances keeps its historical wire shape —
	// the new key is omitted rather than emitted empty.
	browse := document.Layouts[0]
	plain, err := json.Marshal(browse.Sections[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "playbackAffordances") {
		t.Fatalf("non-playback section wire carries the key: %s", plain)
	}
}

// TestThemeAccentDefaultsAtReadTimeAndKeepsExplicitChoice pins CORE-1174: a
// server whose owner never set an accent serves the brand default, and an
// explicit owner choice — including the retired #2F7DFF default — is kept.
func TestThemeAccentDefaultsAtReadTimeAndKeepsExplicitChoice(t *testing.T) {
	service, authService := newTestService(t)
	ctx := context.Background()
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Theme.AccentColor != DefaultAccentColor {
		t.Fatalf("never-set accent = %q, want %q", doc.Theme.AccentColor, DefaultAccentColor)
	}

	for _, explicit := range []string{"#2F7DFF", "#7A3CF0"} {
		override := store.NavOverrideData{ThemeAccentColor: explicit}
		if err := service.store.SetNavOverride(ctx, "server", nil, override, time.Unix(1, 0).UTC()); err != nil {
			t.Fatal(err)
		}
		doc, err := service.Document(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		if doc.Theme.AccentColor != explicit {
			t.Fatalf("explicit accent = %q, want %q", doc.Theme.AccentColor, explicit)
		}
	}
}

// TestLibrarySummaryIcon pins CORE-1200: every Library carries an icon from
// the fixed vocabulary. The default comes from the bound plugin's media
// classes, a plugin-less Library gets the generic one, and the owner's choice
// wins over both.
func TestLibrarySummaryIcon(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	bundle := func(id string, classes ...string) plugin.Bundle {
		return plugin.Bundle{
			ID:           plugin.ID(id),
			DisplayName:  plugin.L(id),
			MediaLabel:   plugin.L("Entry"),
			MediaClasses: classes,
			Layouts: []plugin.LayoutSpec{
				{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
					{ID: "everything", Kind: "grid", Title: plugin.L("All"),
						Source: plugin.SourceSpec{Kind: "all-items"}},
				}},
			},
		}
	}
	registry, err := plugintest.Registry([]plugin.Bundle{
		bundle("reels", "video"),
		bundle("tapes", "audio"),
		bundle("prints", "image"),
		bundle("attic", "video", "audio", "image"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]store.LibraryID{}
	for title, pluginID := range map[string]string{
		"Reels": "reels", "Tapes": "tapes", "Prints": "prints", "Attic": "attic", "Chosen": "tapes",
	} {
		library, err := st.CreateLibrary(ctx, title, false, pluginID, "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		ids[title] = library.ID
	}
	if err := st.SetLibraryIcon(ctx, ids["Chosen"], store.LibraryIconHeadphones, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}

	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	document, err := service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		string(ids["Reels"]):  store.LibraryIconFilm,
		string(ids["Tapes"]):  store.LibraryIconNote,
		string(ids["Prints"]): store.LibraryIconImage,
		string(ids["Attic"]):  store.LibraryIconLayers,
		string(ids["Chosen"]): store.LibraryIconHeadphones,
	}
	seen := 0
	for _, library := range document.Libraries {
		if !store.IsLibraryIcon(library.Icon) {
			t.Errorf("library %s icon = %q, not in the vocabulary", library.ID, library.Icon)
		}
		if library.PluginID == nil {
			if library.Icon != store.LibraryIconFolder {
				t.Errorf("plugin-less library %s icon = %q, want %q", library.ID, library.Icon, store.LibraryIconFolder)
			}
			continue
		}
		expected, ok := want[library.ID]
		if !ok {
			continue
		}
		seen++
		if library.Icon != expected {
			t.Errorf("library %s icon = %q, want %q", library.ID, library.Icon, expected)
		}
	}
	if seen != len(want) {
		t.Fatalf("checked %d created libraries, want %d", seen, len(want))
	}

	// Additive on the wire: the key is "icon", and a summary without one
	// (an older server's payload) serializes without the key.
	wire, err := json.Marshal(LibrarySummary{ID: "l", Title: "L", Icon: store.LibraryIconFilm})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"icon":"film"`) {
		t.Fatalf("summary wire = %s, want icon key", wire)
	}
	bare, err := json.Marshal(LibrarySummary{ID: "l", Title: "L"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bare), "icon") {
		t.Fatalf("summary without an icon serializes the key: %s", bare)
	}
}

// TestLibraryNodeIDsCarryThePrefixOnceAndLegacyIDsResolve pins CORE-2343. A
// Library's node ID is its Library ID, which already starts "library-", and a
// stored override that names a node by its old doubled ID still applies.
func TestLibraryNodeIDsCarryThePrefixOnceAndLegacyIDsResolve(t *testing.T) {
	service, authService := newTestService(t)
	ctx := context.Background()
	for _, title := range []string{"Films", "Shows", "Library Films", "Order"} {
		if _, err := service.store.CreateLibrary(ctx, title, false, "", "profile-default"); err != nil {
			t.Fatal(err)
		}
	}
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}

	doc, err := service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[string]NavigationNode{}
	for _, n := range doc.Navigation {
		if n.LibraryID == "" {
			continue
		}
		if n.ID != n.LibraryID {
			t.Errorf("Library %s node ID = %q, want the Library ID", n.LibraryID, n.ID)
		}
		nodes[n.ID] = n
	}
	for _, id := range []string{"library-films", "library-shows", "library-library-films"} {
		if _, ok := nodes[id]; !ok {
			t.Fatalf("no node %q in %#v", id, doc.Navigation)
		}
	}

	override := store.NavOverrideData{
		// Saved before CORE-2343: the doubled IDs of the local and Shows nodes.
		HiddenNodeIDs: []string{"library-library-local"},
		NodeOrder:     []string{"library-library-shows", "home", "library-shows", "library-library-order"},
		NodeLabelOverrides: map[string]map[string]string{
			// A live node's own ID, not an alias for Films.
			"library-library-films": {"en": "Cinema"},
			// Named both ways: the current ID wins.
			"library-library-shows": {"en": "Series"},
			"library-shows":         {"en": "TV"},
		},
	}
	if err := service.store.SetNavOverride(ctx, "server", nil, override, time.Unix(1, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	doc, err = service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, n := range doc.Navigation {
		titles[n.ID] = n.Title.Resolve("")
	}
	if _, shown := titles["library-local"]; shown {
		t.Errorf("legacy hidden ID did not hide the local Library's node: %v", titles)
	}
	if got := titles["library-library-films"]; got != "Cinema" {
		t.Errorf("Library Films node title = %q, want Cinema", got)
	}
	if got := titles["library-films"]; got != "Films" {
		t.Errorf("Films node title = %q, want Films (the label belongs to another node)", got)
	}
	if got := titles["library-shows"]; got != "TV" {
		t.Errorf("Shows node title = %q, want TV", got)
	}
	if len(doc.Navigation) < 3 || doc.Navigation[0].ID != "home" ||
		doc.Navigation[1].ID != "library-shows" || doc.Navigation[2].ID != "library-order" {
		t.Errorf("current and legacy IDs ordered incorrectly: %v", doc.Navigation)
	}
}

func TestLibraryNodeIDsReserveRestrictedAndTrashedIDs(t *testing.T) {
	service, authService := newTestService(t)
	ctx := context.Background()
	library, err := service.store.CreateLibrary(ctx, "Library Local", true, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	override := store.NavOverrideData{
		NodeLabelOverrides: map[string]map[string]string{
			string(library.ID): {"en": "Private label"},
		},
	}
	if err := service.store.SetNavOverride(ctx, "server", nil, override, time.Unix(1, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		doc, err := service.Document(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		if containsTitle(doc, "Private label") {
			t.Fatal("an override for a hidden Library was applied to the visible Library")
		}
	}
	check()
	if err := service.store.DeleteLibrary(ctx, library.ID); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestLibrarySummaryPluginStandingAndMobileOfficialFlag(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()

	mkBundle := func(id string) plugin.Bundle {
		return plugintest.Compatible(plugin.Bundle{
			ID:           plugin.ID(id),
			Version:      "1.0.0",
			DisplayName:  plugin.L(id),
			MediaLabel:   plugin.L("Entry"),
			MediaClasses: []string{"video"},
			Layouts: []plugin.LayoutSpec{
				{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
					{ID: "everything", Kind: "grid", Title: plugin.L("All"), Source: plugin.SourceSpec{Kind: "all-items"}},
				}},
			},
		})
	}

	builtin := mkBundle("filmtv")
	dynOfficial := mkBundle("music")
	commSigned := mkBundle("community-comics")
	unsSideload := mkBundle("local-zine")

	registry, err := plugin.NewInventoryRegistry(
		[]plugin.Bundle{builtin, dynOfficial, commSigned, unsSideload},
		map[plugin.ID]bool{builtin.ID: true},
		map[plugin.ID]plugin.PluginStanding{
			dynOfficial.ID: {Provenance: plugin.ProvenanceFirstParty, TrustState: plugin.PluginTrusted},
			commSigned.ID:  {Provenance: plugin.ProvenanceThirdParty, TrustState: plugin.PluginTrusted},
			unsSideload.ID: {Provenance: plugin.ProvenanceSideloaded, TrustState: plugin.PluginUnsigned},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.CreateLibrary(ctx, "BuiltIn", false, string(builtin.ID), "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(ctx, "DynOfficial", false, string(dynOfficial.ID), "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(ctx, "CommSigned", false, string(commSigned.ID), "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(ctx, "UnsSideload", false, string(unsSideload.ID), "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLibrary(ctx, "Unbound", false, "", "profile-default"); err != nil {
		t.Fatal(err)
	}

	scope, err := auth.NewService(st).Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry).Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}

	byTitle := map[string]LibrarySummary{}
	for _, lib := range doc.Libraries {
		byTitle[lib.Title] = lib
	}

	checkBound := func(title string, wantProv, wantTrust string, wantOfficial bool) {
		t.Helper()
		lib, ok := byTitle[title]
		if !ok {
			t.Fatalf("missing library %q", title)
		}
		if lib.PluginProvenance != wantProv || lib.PluginTrustState != wantTrust {
			t.Fatalf("%s standing = (%q, %q), want (%q, %q)", title, lib.PluginProvenance, lib.PluginTrustState, wantProv, wantTrust)
		}
		if lib.OfficialSigned == nil || *lib.OfficialSigned != wantOfficial {
			t.Fatalf("%s OfficialSigned = %v, want %v", title, lib.OfficialSigned, wantOfficial)
		}
	}

	checkBound("BuiltIn", string(plugin.ProvenanceFirstParty), string(plugin.PluginTrusted), true)
	checkBound("DynOfficial", string(plugin.ProvenanceFirstParty), string(plugin.PluginTrusted), true)
	checkBound("CommSigned", string(plugin.ProvenanceThirdParty), string(plugin.PluginTrusted), false)
	checkBound("UnsSideload", string(plugin.ProvenanceSideloaded), string(plugin.PluginUnsigned), false)

	unbound := byTitle["Unbound"]
	if unbound.PluginProvenance != "" || unbound.PluginTrustState != "" || unbound.OfficialSigned != nil {
		t.Fatalf("unbound library carried standing fields: %+v", unbound)
	}
	wireUnbound, err := json.Marshal(unbound)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wireUnbound), "officialSigned") || strings.Contains(string(wireUnbound), "pluginProvenance") {
		t.Fatalf("unbound library serialized standing keys: %s", wireUnbound)
	}
}

func TestDefaultTitlesCarryEveryShippedLocale(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil)
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	document, err := service.Document(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, title plugin.LocaleString) {
		t.Helper()
		for _, locale := range l10n.Shipped() {
			if strings.TrimSpace(title[locale]) == "" {
				t.Errorf("%s has no %s text: %v", what, locale, title)
			}
		}
		if title["de"] == title["en"] {
			t.Errorf("%s de text is untranslated: %v", what, title)
		}
	}
	for _, node := range document.Navigation {
		if strings.HasPrefix(node.ID, "library-") {
			continue // library titles are user data
		}
		check("navigation "+node.ID, node.Title)
	}
	for _, layout := range document.Layouts {
		for _, section := range layout.Sections {
			if layout.ID == "layout-home" {
				check("section "+section.ID, section.Title)
			}
		}
	}
}

func TestLibrarySummaryCalendarDeclaration(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{
		{
			ID:           "calon",
			DisplayName:  plugin.L("Cal On"),
			MediaLabel:   plugin.L("Episode"),
			MediaClasses: []string{"video"},
			Calendar: &plugin.CalendarSpec{
				Enabled:          true,
				DateFields:       []string{"air-date"},
				DefaultSelected:  true,
				GroupByContainer: true,
				ArtworkSlot:      "poster",
				CardStyle:        "episode",
				Label:            plugin.LocaleString{"en": "Airings", "fr": "Diffusions"},
				Projection: &plugin.CalendarProjectionSpec{
					StatusField:    "status",
					ActiveStatuses: []string{"Active"},
					DateField:      "air-date",
					ExpectedLabel:  plugin.LocaleString{"en": "Expected", "fr": "Prévu"},
				},
			},
			Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           "caloff",
			DisplayName:  plugin.L("Cal Off"),
			MediaLabel:   plugin.L("Item"),
			MediaClasses: []string{"image"},
			Calendar:     &plugin.CalendarSpec{Enabled: false},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           "calnil",
			DisplayName:  plugin.L("Cal Nil"),
			MediaLabel:   plugin.L("Item"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, entry := range []struct {
		title  string
		plugin string
	}{
		{"Shows", "calon"},
		{"Photos", "caloff"},
		{"Audio", "calnil"},
	} {
		if _, err := st.CreateLibrary(ctx, entry.title, false, entry.plugin, "profile-default"); err != nil {
			t.Fatal(err)
		}
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]LibrarySummary{}
	for _, lib := range doc.Libraries {
		byTitle[lib.Title] = lib
	}
	on := byTitle["Shows"]
	if on.Calendar == nil || !on.Calendar.Enabled || !on.Calendar.DefaultSelected || !on.Calendar.GroupByContainer {
		t.Fatalf("Shows Calendar = %+v, want enabled/defaultSelected/groupByContainer", on.Calendar)
	}
	if on.Calendar.ArtworkSlot != "poster" || on.Calendar.CardStyle != "episode" {
		t.Fatalf("Shows Calendar slot/style = %+v", on.Calendar)
	}
	if on.Calendar.Label.Resolve("fr") != "Diffusions" || on.Calendar.ExpectedLabel.Resolve("fr") != "Prévu" {
		t.Fatalf("Shows Calendar labels = %+v", on.Calendar)
	}
	if off := byTitle["Photos"]; off.Calendar != nil {
		t.Fatalf("Photos Calendar = %+v, want nil when Enabled=false", off.Calendar)
	}
	if absent := byTitle["Audio"]; absent.Calendar != nil {
		t.Fatalf("Audio Calendar = %+v, want nil when Bundle.Calendar=nil", absent.Calendar)
	}
	wireOff, err := json.Marshal(byTitle["Photos"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wireOff), `"calendar"`) {
		t.Fatalf("disabled calendar library serialized calendar key: %s", wireOff)
	}
}

func TestLibrarySummarySupportsPreviewClipsAndClamp(t *testing.T) {
	st := storetest.Open(t)
	registry, err := plugintest.Registry([]plugin.Bundle{
		{
			ID:                   "filmtv",
			DisplayName:          plugin.L("Film & TV"),
			MediaLabel:           plugin.L("Video"),
			MediaClasses:         []string{"video"},
			SupportsPreviewClips: true,
			Layouts:              []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:                   "archive",
			DisplayName:          plugin.L("Archive"),
			MediaLabel:           plugin.L("Video"),
			MediaClasses:         []string{"video", "image"},
			SupportsPreviewClips: true,
			Layouts:              []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           "karaoke",
			DisplayName:  plugin.L("Karaoke"),
			MediaLabel:   plugin.L("Song"),
			MediaClasses: []string{"video"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           "audiobook",
			DisplayName:  plugin.L("Audiobooks"),
			MediaLabel:   plugin.L("Book"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           "music",
			DisplayName:  plugin.L("Music"),
			MediaLabel:   plugin.L("Track"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, entry := range []struct {
		title  string
		plugin string
	}{
		{"Films", "filmtv"},
		{"Archive", "archive"},
		{"Karaoke", "karaoke"},
		{"Audiobooks", "audiobook"},
		{"Music", "music"},
		{"Unbound", ""},
	} {
		lib, err := st.CreateLibrary(ctx, entry.title, false, entry.plugin, "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetLibraryPreviewClips(ctx, lib.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	service := NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry)
	scope, err := auth.NewService(st).Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := service.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]LibrarySummary{}
	for _, lib := range doc.Libraries {
		byTitle[lib.Title] = lib
	}
	for _, title := range []string{"Films", "Archive"} {
		lib := byTitle[title]
		if lib.SupportsPreviewClips == nil || !*lib.SupportsPreviewClips {
			t.Fatalf("%s SupportsPreviewClips = %v, want true", title, lib.SupportsPreviewClips)
		}
		if !lib.PreviewClips {
			t.Fatalf("%s PreviewClips = false, want true", title)
		}
	}
	for _, title := range []string{"Karaoke", "Audiobooks", "Music"} {
		lib := byTitle[title]
		if lib.SupportsPreviewClips == nil || *lib.SupportsPreviewClips {
			t.Fatalf("%s SupportsPreviewClips = %v, want false", title, lib.SupportsPreviewClips)
		}
		if lib.PreviewClips {
			t.Fatalf("%s PreviewClips = true, want clamped false", title)
		}
	}
	unbound := byTitle["Unbound"]
	if unbound.SupportsPreviewClips != nil {
		t.Fatalf("Unbound SupportsPreviewClips = %v, want nil", unbound.SupportsPreviewClips)
	}
	if !unbound.PreviewClips {
		t.Fatalf("Unbound PreviewClips = false, want fallback true")
	}
	wireUnbound, err := json.Marshal(unbound)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wireUnbound), `"supportsPreviewClips"`) {
		t.Fatalf("unbound library serialized supportsPreviewClips key: %s", wireUnbound)
	}
}
