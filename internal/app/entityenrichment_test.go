package app

import (
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
)

func testEntityEnrichment() EntityEnrichment {
	return EntityEnrichment{
		PluginID: testHydrationPluginID, Key: "classify", Kind: "album", MediaRelation: "album-track",
		ContextRelation: "album-artist", TargetKind: "genre", Relation: "classifies",
		Spec:  plugin.ScraperSpec{ID: "local", Endpoint: "https://provider.test/api"},
		Query: func(identify.EnrichmentSubject) string { return "q" },
		Pick:  func(identify.EnrichmentSubject, []scrape.Result) (string, bool) { return "", false },
		Names: func(scrape.Result) []string { return nil },
	}
}

// Only enrichments an activated bundle can back reach the job: their kinds and
// relations are declared, and they run on a declared scraper's endpoint.
func TestActiveEntityEnrichmentsKeepsOnlyDeclaredEnrichments(t *testing.T) {
	t.Parallel()
	bundle := testHydrationBundle()
	bundle.Scrapers = append(bundle.Scrapers, plugin.ScraperSpec{ID: "local", DisplayName: plugin.L("Local"), Kind: "http-json", Endpoint: "https://provider.test/api", SearchTemplate: "/search?q={query}", CandidatesPath: "hits", CandidateIDPath: "id", LookupTemplate: "/item/{id}"})
	registry, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	valid := testEntityEnrichment()
	broken := func(edit func(*EntityEnrichment)) EntityEnrichment {
		enrichment := testEntityEnrichment()
		edit(&enrichment)
		return enrichment
	}
	enrichments := []EntityEnrichment{
		valid,
		broken(func(e *EntityEnrichment) { e.PluginID = "not-activated" }),
		broken(func(e *EntityEnrichment) { e.Kind = "playlist" }),
		broken(func(e *EntityEnrichment) { e.TargetKind = "mood" }),
		broken(func(e *EntityEnrichment) { e.MediaRelation = "album-artist" }),
		broken(func(e *EntityEnrichment) { e.ContextRelation = "missing" }),
		broken(func(e *EntityEnrichment) { e.Relation = "appears-on" }),
		broken(func(e *EntityEnrichment) { e.Spec.ID = "remote" }),
		broken(func(e *EntityEnrichment) { e.Spec.Endpoint = "https://elsewhere.test" }),
		broken(func(e *EntityEnrichment) { e.Names = nil }),
	}

	got := activeEntityEnrichments(registry, enrichments, nil)

	if len(got) != 1 || got[0].Key != valid.Key || got[0].Spec.Endpoint != valid.Spec.Endpoint {
		t.Fatalf("active enrichments = %+v, want only the valid one", got)
	}
	if got := activeEntityEnrichments(nil, enrichments, nil); got != nil {
		t.Fatalf("enrichments without a registry = %+v, want none", got)
	}
}

// Only bundle scrapers that declare an EntityEnrichment become keyed
// enrichers, in declaration order and with the field types of the kind they
// enrich; one keyed on a field its kind does not declare never runs
// (CORE-4265).
func TestActiveKeyedEnrichersKeepsDeclaredEnrichers(t *testing.T) {
	t.Parallel()
	bundle := testHydrationBundle()
	bundle.EntityKinds[0].Fields = []plugin.FieldSpec{
		{Name: "musicbrainz-id", Type: "text", Label: plugin.L("MusicBrainz ID")},
		{Name: "country", Type: "text", Label: plugin.L("Country")},
	}
	enricher := func(id, key string, rank int) plugin.ScraperSpec {
		return plugin.ScraperSpec{
			ID: id, DisplayName: plugin.L("Images"), Kind: "http-json", Endpoint: "https://images.test/v3",
			LookupTemplate: "/music/{id}", Attribution: &plugin.Attribution{Text: plugin.L("Images from images.test"), URL: "https://images.test"},
			EntityEnrichment: &plugin.EntityEnrichmentSpec{
				Kind: "artist", KeyField: key, ArtworkMap: map[string]string{"logo": "logo"}, ArtworkPrecedence: rank,
			},
		}
	}
	bundle.Scrapers = append(bundle.Scrapers,
		plugin.ScraperSpec{ID: "search", DisplayName: plugin.L("Search"), Kind: "http-json", Endpoint: "https://provider.test/api",
			SearchTemplate: "/search?q={query}", CandidatesPath: "hits", CandidateIDPath: "id", LookupTemplate: "/item/{id}"},
		enricher("photos", "musicbrainz-id", 1),
		enricher("images", "musicbrainz-id", 0),
	)
	registry, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}

	got := activeKeyedEnrichers(registry)
	if len(got) != 2 || got[0].Spec.ID != "photos" || got[1].Spec.ID != "images" {
		t.Fatalf("keyed enrichers = %+v, want photos then images", got)
	}
	if got[0].PluginID != testHydrationPluginID || got[0].FieldTypes["musicbrainz-id"] != "text" || got[0].FieldTypes["country"] != "text" {
		t.Fatalf("keyed enricher = %+v, want the artist kind's field types", got[0])
	}
	if got := activeKeyedEnrichers(nil); got != nil {
		t.Fatalf("keyed enrichers without a registry = %+v, want none", got)
	}
}
