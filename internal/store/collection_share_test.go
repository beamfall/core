package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// TestCollectionShareGrantsReadOnlyVisibility pins CORE-2988: a private
// Collection shared with a Profile is listed and read by that Profile on every
// read path, stays read-only for it, and stays invisible to a Profile without
// a share. A revoke takes effect on the very next read.
func TestCollectionShareGrantsReadOnlyVisibility(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	lib := []LibraryID{"library-local"}
	owner := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-owner"}
	shared := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-shared"}
	stranger := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-stranger"}

	album, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Holiday", OwnerProfileID: "profile-owner"}, now)
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if _, err := st.AddCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, owner, now); err != nil {
		t.Fatalf("AddCollectionMedia: %v", err)
	}
	cover := MediaID("media-alpha")
	album, err = st.UpdateCollection(ctx, album.ID, CollectionPatch{CoverMediaID: &cover}, now)
	if err != nil {
		t.Fatalf("UpdateCollection cover: %v", err)
	}

	got, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{ProfileIDs: []ProfileID{"profile-shared", "profile-shared", ""}}, owner, now)
	if err != nil {
		t.Fatalf("SetCollectionShares: %v", err)
	}
	if !slices.Equal(got.ProfileIDs, []ProfileID{"profile-shared"}) || got.Ambient {
		t.Fatalf("shares = %+v", got)
	}

	assertSees(t, st, album, shared, true)
	assertSees(t, st, album, stranger, false)

	// Shares grant reads only.
	if _, err := st.AddCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, shared, now); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("shared AddCollectionMedia err = %v, want read-only", err)
	}
	if _, err := st.RemoveCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, shared, now); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("shared RemoveCollectionMedia err = %v, want read-only", err)
	}
	if _, err := st.ReorderCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, shared, now); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("shared ReorderCollectionMedia err = %v, want read-only", err)
	}
	if _, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{ProfileIDs: []ProfileID{"profile-stranger"}}, shared, now); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("shared SetCollectionShares err = %v, want read-only", err)
	}
	if _, err := st.CollectionSharesFor(ctx, album.ID, shared); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("shared CollectionSharesFor err = %v, want read-only", err)
	}
	// A stranger learns nothing, not even that the Collection exists.
	if _, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{ProfileIDs: []ProfileID{"profile-stranger"}}, stranger, now); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("stranger SetCollectionShares err = %v, want not found", err)
	}
	if _, err := st.CollectionSharesFor(ctx, album.ID, stranger); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("stranger CollectionSharesFor err = %v, want not found", err)
	}
	if _, err := st.AddCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, stranger, now); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("stranger AddCollectionMedia err = %v, want not found", err)
	}

	// Revoke is immediate.
	if _, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{}, owner, now); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	assertSees(t, st, album, shared, false)
	assertSees(t, st, album, owner, true)
}

// TestCollectionShareSharedScreenNeedsAmbient pins that a shared screen sees
// a private Collection only through an Ambient share, never through the
// owner's or a Profile share.
func TestCollectionShareSharedScreenNeedsAmbient(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	lib := []LibraryID{"library-local"}
	owner := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-owner"}
	ownerScreen := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-owner", SharedScreen: true}
	sharedScreen := LibraryFilter{AllowedIDs: lib, ViewerProfileID: "profile-shared", SharedScreen: true}
	noViewerScreen := LibraryFilter{AllowedIDs: lib, SharedScreen: true}

	album, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Holiday", OwnerProfileID: "profile-owner"}, now)
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if _, err := st.AddCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, owner, now); err != nil {
		t.Fatalf("AddCollectionMedia: %v", err)
	}
	if _, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{ProfileIDs: []ProfileID{"profile-shared"}}, owner, now); err != nil {
		t.Fatalf("SetCollectionShares: %v", err)
	}
	assertSees(t, st, album, ownerScreen, false)
	assertSees(t, st, album, sharedScreen, false)

	shares, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{Ambient: true}, owner, now)
	if err != nil || !shares.Ambient || len(shares.ProfileIDs) != 0 {
		t.Fatalf("ambient shares = %+v, %v", shares, err)
	}
	assertSees(t, st, album, ownerScreen, true)
	assertSees(t, st, album, sharedScreen, true)
	assertSees(t, st, album, noViewerScreen, false)
	// A shared screen never edits, even as the owner.
	if _, err := st.AddCollectionMedia(ctx, album.ID, []MediaID{"media-alpha"}, ownerScreen, now); !errors.Is(err, ErrCollectionReadOnly) {
		t.Fatalf("screen AddCollectionMedia err = %v, want read-only", err)
	}
}

func TestCollectionShareRefusesHouseholdAndOwner(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	owner := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, ViewerProfileID: "profile-owner"}
	household, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Household"}, now)
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	var validation ValidationError
	if _, err := st.SetCollectionShares(ctx, household.ID, CollectionShares{Ambient: true}, owner, now); !errors.As(err, &validation) {
		t.Fatalf("household share err = %v, want validation", err)
	}
	album, err := st.CreateCollection(ctx, Collection{LibraryID: "library-local", Name: "Mine", OwnerProfileID: "profile-owner"}, now)
	if err != nil {
		t.Fatalf("CreateCollection private: %v", err)
	}
	if _, err := st.SetCollectionShares(ctx, album.ID, CollectionShares{ProfileIDs: []ProfileID{"profile-owner"}}, owner, now); !errors.As(err, &validation) {
		t.Fatalf("self share err = %v, want validation", err)
	}
}

// assertSees checks every filtered read path for one viewer: the list, the
// single read, member resolution, the collection Source and the cover.
func assertSees(t *testing.T, st *Store, c Collection, filter LibraryFilter, want bool) {
	t.Helper()
	ctx := t.Context()
	list, err := st.CollectionsForViewer(ctx, c.LibraryID, filter, true)
	if err != nil {
		t.Fatalf("CollectionsForViewer: %v", err)
	}
	listed := slices.ContainsFunc(list, func(x Collection) bool { return x.ID == c.ID })
	if listed != want {
		t.Fatalf("viewer %q screen=%v listed = %v, want %v", filter.ViewerProfileID, filter.SharedScreen, listed, want)
	}
	_, err = st.VisibleCollection(ctx, c.ID, true, filter)
	if want != (err == nil) {
		t.Fatalf("viewer %q VisibleCollection err = %v, want visible=%v", filter.ViewerProfileID, err, want)
	}
	if !want && !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("hidden VisibleCollection err = %v, want ErrCollectionNotFound", err)
	}
	members, err := st.ResolveCollectionMembers(ctx, c.ID, filter)
	if err != nil || (len(members) > 0) != want {
		t.Fatalf("viewer %q members = %v, %v; want visible=%v", filter.ViewerProfileID, members, err, want)
	}
	items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "collection", Value: string(c.ID)})
	if err != nil || (len(items) > 0) != want {
		t.Fatalf("viewer %q source items = %v, %v; want visible=%v", filter.ViewerProfileID, items, err, want)
	}
	if c.CoverMediaID != "" {
		cover, err := st.VisibleCollectionCover(ctx, c, filter)
		if err != nil || (cover != "") != want {
			t.Fatalf("viewer %q cover = %q, %v; want visible=%v", filter.ViewerProfileID, cover, err, want)
		}
	}
}
