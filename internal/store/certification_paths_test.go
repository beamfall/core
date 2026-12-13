package store

import (
	"context"
	"testing"
	"time"
)

// TestCertificationCeilingRefusesOverLimitOnEveryReadPath is the CORE-4554
// audit matrix: one over-limit ("high") and one in-limit ("low") title sit in
// a ceiling-bound Library, a Profile's engagement points at both, and every
// store read that can return a title or reach its bytes must return only the
// in-limit one under a ceiling filter (hide mode, and the byte gate for the
// locked mode). Engagement is seeded under an open filter, as it would exist
// from before the ceiling was tightened.
func TestCertificationCeilingRefusesOverLimitOnEveryReadPath(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	libraryID, ids := seedCertifiedLibrary(t, st, "filmtv", false, "low", "high")
	low, high := ids["low"], ids["high"]
	now := time.Now().UTC()
	profile := ProfileID("profile-default")
	open := LibraryFilter{AllLibraries: true, ViewerProfileID: profile}

	for _, id := range []MediaID{low, high} {
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: profile, MediaID: id, PositionSeconds: 60, DurationSeconds: 600, PlayCount: 1, UpdatedAt: now,
		}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFavorite(ctx, profile, id, true, open); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateBookmark(ctx, profile, id, 5, "mark", open, now); err != nil {
			t.Fatal(err)
		}
		if err := st.SetItemWatchlisted(ctx, profile, ItemTarget{MediaID: id}, true, open); err != nil {
			t.Fatal(err)
		}
		if err := st.SetItemRating(ctx, profile, ItemTarget{MediaID: id}, 5, open); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.QueueReplaceWithStation(ctx, profile, []MediaID{low, high}, true, open); err != nil {
		t.Fatal(err)
	}
	collection, err := st.CreateCollection(ctx, Collection{LibraryID: libraryID, Name: "Mixed"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddCollectionMedia(ctx, collection.ID, []MediaID{low, high}, open, now); err != nil {
		t.Fatal(err)
	}

	constraint := CertificationConstraint{PluginID: "filmtv", Allowed: []string{"low"}}
	hide := LibraryFilter{AllLibraries: true, ViewerProfileID: profile, Certification: []CertificationConstraint{constraint}}
	locked := constraint
	locked.Locked = true
	gate := LibraryFilter{
		AllLibraries: true, ViewerProfileID: profile, PlaybackGate: true,
		Certification: []CertificationConstraint{locked},
	}

	has := func(items []SourceItem, id MediaID) bool {
		for _, item := range items {
			if item.ID == id {
				return true
			}
		}
		return false
	}
	// Each path reports whether it surfaced the over-limit title.
	paths := map[string]func(LibraryFilter) (leaked bool, err error){}
	for _, kind := range []string{
		"all-items", "recently-added", "continue-watching", "resume-progress", "recently-played",
		"most-played", "favorites", "watchlist", "rated", "random", "queue", "availability",
		"watched-by-any-profile", "directory", "on-this-day",
	} {
		paths["source:"+kind] = func(f LibraryFilter) (bool, error) {
			items, err := st.SourceItems(ctx, f, SourceQuery{Kind: kind, ProfileID: profile, Limit: 50})
			return has(items, high), err
		}
	}
	paths["source:collection"] = func(f LibraryFilter) (bool, error) {
		items, err := st.SourceItems(ctx, f, SourceQuery{Kind: "collection", ProfileID: profile, Limit: 50, Value: string(collection.ID)})
		return has(items, high), err
	}
	paths["search"] = func(f LibraryFilter) (bool, error) {
		items, err := st.SearchMedia(ctx, f, "Item", 50)
		return has(items, high), err
	}
	paths["media"] = func(f LibraryFilter) (bool, error) {
		_, err := st.Media(ctx, high, f)
		return err == nil, nil
	}
	paths["mediaByIDs"] = func(f LibraryFilter) (bool, error) {
		m, err := st.MediaByIDs(ctx, []MediaID{high}, f)
		return len(m) > 0, err
	}
	paths["visibleMediaBatch"] = func(f LibraryFilter) (bool, error) {
		m, err := st.VisibleMediaBatch(ctx, []MediaID{high}, f)
		return len(m) > 0, err
	}
	paths["primaryMediaFile"] = func(f LibraryFilter) (bool, error) {
		_, err := st.PrimaryMediaFile(ctx, high, f)
		return err == nil, nil
	}
	paths["mediaFilesForMedia"] = func(f LibraryFilter) (bool, error) {
		files, err := st.MediaFilesForMedia(ctx, high, f)
		return len(files) > 0 && err == nil, nil
	}
	paths["mediaFields"] = func(f LibraryFilter) (bool, error) {
		fields, err := st.MediaFields(ctx, high, f)
		return len(fields) > 0 && err == nil, nil
	}
	paths["markers"] = func(f LibraryFilter) (bool, error) {
		_, err := st.MarkersForMedia(ctx, high, f)
		return err == nil, nil
	}
	paths["bookmarks"] = func(f LibraryFilter) (bool, error) {
		marks, _, err := st.Bookmarks(ctx, profile, "", f, 50, 0)
		for _, m := range marks {
			if m.MediaID == high {
				return true, err
			}
		}
		return false, err
	}
	paths["queue"] = func(f LibraryFilter) (bool, error) {
		q, err := st.PlayQueue(ctx, profile, f)
		for _, e := range q.Entries {
			if e.Item.ID == high {
				return true, err
			}
		}
		return false, err
	}
	paths["collectionMembers"] = func(f LibraryFilter) (bool, error) {
		ids, err := st.CollectionMemberMediaIDs(ctx, collection.ID, f)
		for _, id := range ids {
			if id == high {
				return true, err
			}
		}
		return false, err
	}
	paths["itemState"] = func(f LibraryFilter) (bool, error) {
		_, err := st.ItemStateFor(ctx, profile, ItemTarget{MediaID: high}, f)
		return err == nil, nil
	}
	paths["shareSource"] = func(f LibraryFilter) (bool, error) {
		_, err := st.MediaShareSource(ctx, high, f)
		return err == nil, nil
	}
	paths["libraryVisibleMedia"] = func(f LibraryFilter) (bool, error) {
		vm, err := st.LibraryVisibleMedia(ctx, f, libraryID)
		for _, v := range vm {
			if v.ID == high {
				return true, err
			}
		}
		return false, err
	}
	paths["playHistory"] = func(f LibraryFilter) (bool, error) {
		plays, err := st.PlayHistory(ctx, f, PlayHistoryQuery{PlayFilter: PlayFilter{ProfileID: profile, VisibleOnly: true}, Limit: 50})
		for _, p := range plays {
			if p.MediaID == high {
				return true, err
			}
		}
		return false, err
	}

	// Positive control: the engagement seeds really surface the in-limit title
	// under the same filter, so an empty result above is a refusal, not a miss.
	for _, kind := range []string{"continue-watching", "favorites", "watchlist", "queue", "recently-played"} {
		items, err := st.SourceItems(ctx, hide, SourceQuery{Kind: kind, ProfileID: profile, Limit: 50})
		if err != nil || !has(items, low) {
			t.Fatalf("control: %s did not surface the in-limit title (err %v, %d items)", kind, err, len(items))
		}
	}
	if marks, _, err := st.Bookmarks(ctx, profile, "", hide, 50, 0); err != nil || len(marks) != 1 {
		t.Fatalf("control: bookmarks = %d, err %v; want only the in-limit one", len(marks), err)
	}

	for name, read := range paths {
		for mode, filter := range map[string]LibraryFilter{"hide": hide, "byte-gate": gate} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				leaked, err := read(filter)
				if err != nil {
					t.Logf("read error (treated as refusal): %v", err)
				}
				if leaked {
					t.Fatalf("over-limit title reached through %s under %s", name, mode)
				}
			})
		}
	}
}
