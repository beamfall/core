package store

import (
	"context"
	"testing"
	"time"
)

// CORE-4554: a restricted profile's certification ceiling must hold on every
// store read a browse or playback path uses. Each subtest seeds an above-
// ceiling ("high") item with engagement state, reads it through the
// ceiling-bound filter, and requires the item to be absent or refused. A
// "low" item rides along so a read that returns nothing at all cannot pass.

func certificationPathSeed(t *testing.T) (*Store, LibraryID, map[string]MediaID) {
	t.Helper()
	st := openSeeded(t)
	ctx := context.Background()
	libraryID, ids := seedCertifiedLibrary(t, st, "filmtv", false, "low", "high")
	admin := LibraryFilter{AllLibraries: true, Revealed: true}
	video := ResumePolicy{Class: MediaClassVideo}
	for _, cert := range []string{"low", "high"} {
		id := ids[cert]
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: "profile-default", MediaID: id, PositionSeconds: 45, DurationSeconds: 120,
		}, false, video); err != nil {
			t.Fatal(err)
		}
		target := ItemTarget{MediaID: id}
		if err := st.SetItemFavorite(ctx, "profile-default", target, true, admin); err != nil {
			t.Fatal(err)
		}
		if err := st.SetItemWatchlisted(ctx, "profile-default", target, true, admin); err != nil {
			t.Fatal(err)
		}
	}
	return st, libraryID, ids
}

func containsSourceItem(items []SourceItem, id MediaID) bool {
	for _, item := range items {
		if MediaID(item.ID) == id {
			return true
		}
	}
	return false
}

func TestCertificationCeilingHoldsOnEveryStoreRead(t *testing.T) {
	t.Parallel()
	st, libraryID, ids := certificationPathSeed(t)
	ctx := context.Background()
	low, high := ids["low"], ids["high"]

	// Hide mode (browse) and locked mode under the byte gate must both keep
	// above-ceiling items out of every read; locked-mode browse is checked
	// separately because it keeps the item visible by design.
	filters := map[string]LibraryFilter{
		"hide-browse": {AllLibraries: true, Certification: []CertificationConstraint{hideConstraint()}},
		"locked-gate": {AllLibraries: true, PlaybackGate: true, Certification: []CertificationConstraint{lockedConstraint()}},
		"hide-gate":   {AllLibraries: true, PlaybackGate: true, Certification: []CertificationConstraint{hideConstraint()}},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			if _, err := st.Media(ctx, low, filter); err != nil {
				t.Fatalf("in-ceiling media refused: %v", err)
			}
			if _, err := st.Media(ctx, high, filter); err == nil {
				t.Fatal("Media served an above-ceiling item")
			}

			byIDs, err := st.MediaByIDs(ctx, []MediaID{low, high}, filter)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := byIDs[high]; ok || len(byIDs) != 1 {
				t.Fatalf("MediaByIDs leaked: %v", byIDs)
			}
			visible, err := st.VisibleMediaBatch(ctx, []MediaID{low, high}, filter)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := visible[high]; ok {
				t.Fatal("VisibleMediaBatch (offline pack members) leaked")
			}
			libVisible, err := st.LibraryVisibleMediaItems(ctx, filter, libraryID, []MediaID{low, high})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := libVisible[high]; ok {
				t.Fatal("LibraryVisibleMediaItems leaked")
			}
			files, err := st.MediaVersionFilesBatch(ctx, []MediaID{low, high}, filter)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := files[high]; ok {
				t.Fatal("MediaVersionFilesBatch (stream/file lookup) leaked")
			}
			if _, err := st.MediaFields(ctx, high, filter); err == nil {
				t.Fatal("MediaFields served an above-ceiling item")
			}
			if _, err := st.MarkersForMedia(ctx, high, filter); err == nil {
				t.Fatal("MarkersForMedia served an above-ceiling item")
			}
			if _, _, err := st.MediaDocumentFor(ctx, high, "lyrics", filter); err == nil {
				t.Fatal("MediaDocumentFor served an above-ceiling item")
			}
			if cands, err := st.ArtworkCandidates(ctx, high, "poster", filter); err == nil && len(cands) > 0 {
				t.Fatal("ArtworkCandidates served an above-ceiling item")
			}

			// Browse sources, including continue watching and recently added.
			for _, kind := range []string{
				"recently-added", "all-items", "random", "continue-watching", "resume-progress",
				"next-up", "recently-played", "most-played", "favorites", "watchlist", "rated",
				"on-this-day", "watched-by-any-profile", "directory", "availability",
			} {
				items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: kind, Limit: 50, ProfileID: "profile-default"})
				if err != nil {
					t.Fatalf("source %s: %v", kind, err)
				}
				if containsSourceItem(items, high) {
					t.Fatalf("source %s leaked an above-ceiling item", kind)
				}
			}
			search, err := st.SearchMedia(ctx, filter, "Item", 50)
			if err != nil {
				t.Fatal(err)
			}
			if containsSourceItem(search, high) {
				t.Fatal("SearchMedia leaked")
			}
			browse, err := st.LibraryBrowse(ctx, filter, LibraryBrowseQuery{LibraryID: libraryID, ProfileID: "profile-default", Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range browse.Items {
				if MediaID(item.ID) == high {
					t.Fatal("LibraryBrowse leaked")
				}
			}
			history, err := st.PlayHistory(ctx, filter, PlayHistoryQuery{PlayFilter: PlayFilter{ProfileID: "profile-default", VisibleOnly: true}, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			for _, play := range history {
				if play.MediaID == high {
					t.Fatal("PlayHistory leaked")
				}
			}
		})
	}

	t.Run("locked-browse-keeps-visible-but-flagged", func(t *testing.T) {
		filter := LibraryFilter{AllLibraries: true, Certification: []CertificationConstraint{lockedConstraint()}}
		items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "continue-watching", Limit: 50, ProfileID: "profile-default"})
		if err != nil {
			t.Fatal(err)
		}
		if !lockedSet(items)[high] {
			t.Fatal("locked-mode continue watching must flag the above-ceiling item Locked")
		}
	})

	t.Run("collections-and-semantic", func(t *testing.T) {
		now := time.Now().UTC()
		collection, err := st.CreateCollection(ctx, Collection{ID: "collection-cert-paths", LibraryID: libraryID, Name: "Mixed"}, now)
		if err != nil {
			t.Fatal(err)
		}
		admin := LibraryFilter{AllLibraries: true, Revealed: true}
		if _, err := st.AddCollectionMedia(ctx, collection.ID, []MediaID{low, high}, admin, now); err != nil {
			t.Fatal(err)
		}
		for name, filter := range filters {
			members, err := st.CollectionMemberMediaIDs(ctx, collection.ID, filter)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if len(members) != 1 || members[0] != low {
				t.Fatalf("%s: collection members = %v, want only the in-ceiling item", name, members)
			}
		}
		for fingerprint, id := range map[string]MediaID{"filmtv-fp-lowa": low, "filmtv-fp-highb": high} {
			_ = id
			if err := st.UpsertEmbedding(ctx, fingerprint, EmbeddingKind("semantic"), []float32{1, 0}); err != nil {
				t.Fatal(err)
			}
		}
		for name, filter := range filters {
			results, err := st.SemanticSearch(ctx, filter, EmbeddingKind("semantic"), []float32{1, 0}, 10)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, result := range results {
				if result.MediaID == high {
					t.Fatalf("%s: SemanticSearch leaked an above-ceiling item", name)
				}
			}
			recs, err := st.RecommendFromEngagement(ctx, "profile-default", filter, EmbeddingKind("semantic"), 10)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, result := range recs {
				if result.MediaID == high {
					t.Fatalf("%s: RecommendFromEngagement leaked an above-ceiling item", name)
				}
			}
		}
	})
}
