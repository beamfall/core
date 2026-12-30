package app

import (
	"context"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// additiveRehydratingTestMapper is rehydratingTestMapper opted in to an
// additive replace (HydrationAdditiveMapper): a re-tagged file replaces only
// the rows hydration wrote.
type additiveRehydratingTestMapper struct{ rehydratingTestMapper }

func (additiveRehydratingTestMapper) KeepsWrittenRelations() {}

// CORE-3021, audiobooks design §3.2 and §9 decision 7: a re-tagged book
// re-hydrates, replacing the credits its old tags wrote, while a credit a
// scraper wrote survives, including one the tags named for a while.
func TestRehydrateAdditiveReplaceKeepsScraperCredits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lib, err := st.CreateLibrary(ctx, "Books", false, testHydrationPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Path: "/books/one.m4b", Title: "One", Container: "m4b", Codec: "aac",
		Class: store.MediaClassAudio, ContentFingerprint: "fp-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := plugin.NewRegistry([]plugin.Bundle{rehydrationBundle()})
	if err != nil {
		t.Fatal(err)
	}
	mapper := additiveRehydratingTestMapper{}
	adapter := newHydrationAdapters(registry, st, map[string]HydrationMapper{testHydrationPluginID: mapper})[testHydrationPluginID]
	hydrate := func(fingerprint, contributors string) {
		t.Helper()
		if err := adapter.HydrateMetadata(ctx, scanpkg.MetadataHydrationInput{
			MediaID: media.ID, LibraryID: lib.ID, Class: store.MediaClassAudio, Path: "/books/one.m4b",
			Metadata: map[string]string{"contributors": contributors}, ContentFingerprint: fingerprint,
		}); err != nil {
			t.Fatalf("HydrateMetadata(%s): %v", fingerprint, err)
		}
	}
	credits := func() []string {
		t.Helper()
		related, err := st.EntitiesForMedia(ctx, media.ID, "appears-on", store.LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		titles := []string{}
		for _, entity := range related {
			titles = append(titles, entity.Entity.Title)
		}
		slices.Sort(titles)
		return titles
	}

	hydrate("fp-1", "Tag One")
	scraped := identify.EntityIDForName(lib.ID, "artist", "Scraped Credit")
	if err := st.UpsertEntity(ctx, store.Entity{ID: scraped, LibraryID: lib.ID, Kind: "artist", Title: "Scraped Credit"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertHydratedEntityRelation(ctx, store.EntityRelation{
		FromEntityID: scraped, Name: "appears-on", ToMediaID: media.ID, Writer: "scraper:test/book",
	}); err != nil {
		t.Fatal(err)
	}

	hydrate("fp-2", "Tag Two")
	if got, want := credits(), []string{"Scraped Credit", "Tag Two"}; !slices.Equal(got, want) {
		t.Fatalf("after re-tag credits = %v, want %v: the old tag credit replaced, the scraper's kept", got, want)
	}

	// The tags name the scraper's credit, then drop it: the row stays the
	// scraper's, so the second re-tag keeps it.
	hydrate("fp-3", "Tag Two,Scraped Credit")
	hydrate("fp-4", "Tag Three")
	if got, want := credits(), []string{"Scraped Credit", "Tag Three"}; !slices.Equal(got, want) {
		t.Fatalf("after the tags named and dropped the scraped credit = %v, want %v", got, want)
	}
}
