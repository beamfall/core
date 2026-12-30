package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestPrivateCollectionHiddenFromOtherProfiles pins CORE-2992: a private
// Collection is listed, read, resolved and edited only by its owner Profile.
// Every other viewer, including a filter with no viewer, gets the same answer
// as an unknown Collection.
func TestPrivateCollectionHiddenFromOtherProfiles(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	owner := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, ViewerProfileID: "profile-owner"}
	other := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, ViewerProfileID: "profile-other"}
	internal := LibraryFilter{AllLibraries: true}

	household, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Household"}, now)
	if err != nil {
		t.Fatalf("CreateCollection household: %v", err)
	}
	private, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Mine", OwnerProfileID: "profile-owner"}, now)
	if err != nil {
		t.Fatalf("CreateCollection private: %v", err)
	}
	if !private.Private() || private.OwnerProfileID != "profile-owner" || household.Private() {
		t.Fatalf("owner = %q/%q", private.OwnerProfileID, household.OwnerProfileID)
	}
	if _, err := st.AddCollectionMedia(ctx, private.ID, []MediaID{"media-alpha"}, owner, now); err != nil {
		t.Fatalf("owner AddCollectionMedia: %v", err)
	}

	listIDs := func(list []Collection) []CollectionID {
		ids := make([]CollectionID, len(list))
		for i, c := range list {
			ids[i] = c.ID
		}
		return ids
	}
	all, err := st.Collections(ctx, "library-local", true)
	if err != nil {
		t.Fatalf("Collections: %v", err)
	}
	if slices.Contains(listIDs(all), private.ID) || !slices.Contains(listIDs(all), household.ID) {
		t.Fatalf("Collections = %v, want household only", listIDs(all))
	}
	mine, err := st.CollectionsForViewer(ctx, "library-local", LibraryFilter{ViewerProfileID: "profile-owner"}, false)
	if err != nil {
		t.Fatalf("CollectionsForViewer owner: %v", err)
	}
	if !slices.Contains(listIDs(mine), private.ID) || !slices.Contains(listIDs(mine), household.ID) {
		t.Fatalf("owner list = %v, want both", listIDs(mine))
	}
	theirs, err := st.CollectionsForViewer(ctx, "library-local", LibraryFilter{ViewerProfileID: "profile-other"}, true)
	if err != nil {
		t.Fatalf("CollectionsForViewer other: %v", err)
	}
	if slices.Contains(listIDs(theirs), private.ID) {
		t.Fatalf("other Profile listed a private Collection: %v", listIDs(theirs))
	}

	if got, err := st.VisibleCollection(ctx, private.ID, false, owner); err != nil || got.ID != private.ID {
		t.Fatalf("owner VisibleCollection = %+v, %v", got, err)
	}
	for name, filter := range map[string]LibraryFilter{"other": other, "internal": internal} {
		if _, err := st.VisibleCollection(ctx, private.ID, true, filter); !errors.Is(err, ErrCollectionNotFound) {
			t.Fatalf("%s VisibleCollection err = %v, want ErrCollectionNotFound", name, err)
		}
		members, err := st.ResolveCollectionMembers(ctx, private.ID, filter)
		if err != nil || len(members) != 0 {
			t.Fatalf("%s members = %v, %v; want none", name, members, err)
		}
		items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "collection", Value: string(private.ID)})
		if err != nil || len(items) != 0 {
			t.Fatalf("%s source items = %v, %v; want none", name, items, err)
		}
		if _, err := st.AddCollectionMedia(ctx, private.ID, []MediaID{"media-alpha"}, filter, now); !errors.Is(err, ErrCollectionNotFound) {
			t.Fatalf("%s AddCollectionMedia err = %v", name, err)
		}
		if _, err := st.RemoveCollectionMedia(ctx, private.ID, []MediaID{"media-alpha"}, filter, now); !errors.Is(err, ErrCollectionNotFound) {
			t.Fatalf("%s RemoveCollectionMedia err = %v", name, err)
		}
		if _, err := st.ReorderCollectionMedia(ctx, private.ID, []MediaID{"media-alpha"}, filter, now); !errors.Is(err, ErrCollectionNotFound) {
			t.Fatalf("%s ReorderCollectionMedia err = %v", name, err)
		}
	}
	members, err := st.CollectionMemberMediaIDs(ctx, private.ID, owner)
	if err != nil || !slices.Equal(members, []MediaID{"media-alpha"}) {
		t.Fatalf("owner members = %v, %v", members, err)
	}

	// Trees never cross owners.
	if _, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Nested", ParentID: household.ID, OwnerProfileID: "profile-owner"}, now); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("private child of household err = %v", err)
	}
	if _, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Nested", ParentID: private.ID}, now); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("household child of private err = %v", err)
	}
	parent := private.ID
	if _, err := st.UpdateCollection(ctx, household.ID, CollectionPatch{ParentID: &parent}, now); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("move household under private err = %v", err)
	}
}

// TestPrivateCollectionCover pins the cover rules: it must be a member,
// removing that member clears it, and a cover the viewer cannot see reads as
// empty.
func TestPrivateCollectionCover(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	owner := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, ViewerProfileID: "profile-owner"}

	ids := []MediaID{"media-alpha"}
	for i := 1; i <= 2; i++ {
		media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID:          "library-local",
			Path:               fmt.Sprintf("/media/local/private-cover-%d.jpg", i),
			Title:              fmt.Sprintf("Cover Candidate %d", i),
			Container:          "jpg",
			Codec:              "mjpeg",
			ContentFingerprint: fmt.Sprintf("private-cover-%d-fingerprint", i),
			OSHash:             fmt.Sprintf("%016x", i+2992),
		})
		if err != nil {
			t.Fatalf("seed member %d: %v", i, err)
		}
		ids = append(ids, media.ID)
	}
	col, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Trip", OwnerProfileID: "profile-owner"}, now)
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if _, err := st.AddCollectionMedia(ctx, col.ID, ids[:2], owner, now); err != nil {
		t.Fatalf("AddCollectionMedia: %v", err)
	}

	outsider := ids[2]
	if _, err := st.UpdateCollection(ctx, col.ID, CollectionPatch{CoverMediaID: &outsider}, now); err == nil {
		t.Fatal("cover accepted a non-member")
	}
	cover := ids[1]
	updated, err := st.UpdateCollection(ctx, col.ID, CollectionPatch{CoverMediaID: &cover}, now)
	if err != nil || updated.CoverMediaID != cover {
		t.Fatalf("set cover = %+v, %v", updated, err)
	}
	if got, err := st.VisibleCollectionCover(ctx, updated, owner); err != nil || got != cover {
		t.Fatalf("owner cover = %q, %v", got, err)
	}
	sealed := owner
	sealed.SealedIDs = []LibraryID{"library-local"}
	if got, err := st.VisibleCollectionCover(ctx, updated, sealed); err != nil || got != "" {
		t.Fatalf("sealed cover = %q, %v; want empty", got, err)
	}
	other := owner
	other.ViewerProfileID = "profile-other"
	if got, err := st.VisibleCollectionCover(ctx, updated, other); err != nil || got != "" {
		t.Fatalf("other Profile cover = %q, %v; want empty", got, err)
	}

	// Renaming keeps the cover; removing the cover member clears it.
	name := "Trip 2026"
	renamed, err := st.UpdateCollection(ctx, col.ID, CollectionPatch{Name: &name}, now)
	if err != nil || renamed.CoverMediaID != cover {
		t.Fatalf("rename cover = %+v, %v", renamed, err)
	}
	removed, err := st.RemoveCollectionMedia(ctx, col.ID, []MediaID{cover}, owner, now)
	if err != nil || removed.CoverMediaID != "" {
		t.Fatalf("remove cover member = %+v, %v", removed, err)
	}

	first := ids[0]
	if _, err := st.UpdateCollection(ctx, col.ID, CollectionPatch{CoverMediaID: &first}, now); err != nil {
		t.Fatalf("set cover again: %v", err)
	}
	kept, err := st.RemoveCollectionMedia(ctx, col.ID, []MediaID{outsider}, owner, now)
	if err != nil || kept.CoverMediaID != first {
		t.Fatalf("removing a non-cover kept cover = %+v, %v", kept, err)
	}
	cleared, err := st.UpdateCollection(ctx, col.ID, CollectionPatch{ClearCover: true}, now)
	if err != nil || cleared.CoverMediaID != "" {
		t.Fatalf("clear cover = %+v, %v", cleared, err)
	}
}
