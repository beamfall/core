package store

import (
	"errors"
	"testing"
	"time"
)

// CORE-3620 (offline ownership C3, C9): a build carries its owner's pack
// generation, and a seal or restart under a generation that is no longer
// current writes nothing.

// A build whose Profile is deleted before it seals is listed for no Profile:
// the Profile's generation went with it, so the seal is refused.
func TestOfflinePackSealAfterTheProfileIsDeletedIsRefused(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	build := testOfflinePackBuild("pack-build-orphan")
	build.ProfileID = other.ID
	tracked, err := st.TrackOfflinePackBuild(ctx, build, now)
	if err != nil {
		t.Fatal(err)
	}
	if tracked.PackGeneration == "" || tracked.OwnerID == "" {
		t.Fatalf("tracked build = %+v, want its owner and generation", tracked)
	}
	if err := st.DeleteProfile(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateOfflinePack(ctx, OfflinePack{
		ID: tracked.PackID, ProfileID: other.ID, DeviceID: "device-mac", TargetKind: "media",
		TargetRef: "media-alpha", State: OfflinePackReady, PackGeneration: tracked.PackGeneration,
	}, []OfflinePackItem{{MediaID: "media-alpha", SortOrder: 1}}, now.Add(time.Second))
	if err == nil {
		t.Fatal("a build sealed after its Profile was deleted")
	}
	// The generation went with the Profile, so even a seal that reached the
	// owner check would be refused.
	var owned int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM offline_pack_owner_generation WHERE owner_id = ?`, tracked.OwnerID).Scan(&owned); err != nil {
		t.Fatal(err)
	}
	if owned != 0 {
		t.Fatalf("deleted owner %q still has %d pack generations", tracked.OwnerID, owned)
	}
	for _, profile := range []ProfileID{other.ID, "profile-default"} {
		packs, err := st.OfflinePacksForProfile(ctx, profile)
		if err != nil {
			t.Fatal(err)
		}
		if len(packs) != 0 {
			t.Fatalf("packs for %q = %+v, want none", profile, packs)
		}
	}
}

// A footprint deletion replaces the generation: the build admitted before it
// can neither seal nor restart, a track under the old generation is refused,
// and the same clientKey on the same Device joins one build.
func TestOfflinePackGenerationReplacedByDeletion(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	keyed := testOfflinePackBuild("pack-build-keyed")
	keyed.ClientKey = "key-one"
	first, err := st.TrackOfflinePackBuild(ctx, keyed, now)
	if err != nil {
		t.Fatal(err)
	}
	join := testOfflinePackBuild("pack-build-join")
	join.ClientKey = "key-one"
	joined, err := st.TrackOfflinePackBuild(ctx, join, now)
	if err != nil || joined.PackID != first.PackID {
		t.Fatalf("same clientKey track = %+v, %v, want the build %q", joined, err, first.PackID)
	}
	old := first.PackGeneration
	if err := st.FailOfflinePackBuild(ctx, first.PackID, "build", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := replacePackGenerationTx(ctx, tx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if current, err := st.CurrentPackGeneration(ctx, "profile-default"); err != nil || current == old {
		t.Fatalf("generation after the replace = %q, %v (old %q)", current, err, old)
	}
	if _, err := st.RestartOfflinePackBuild(ctx, first.PackID, "profile-default", keyed.Payload, now.Add(2*time.Second)); !errors.Is(err, ErrPackGenerationMismatch) {
		t.Fatalf("restart under the old generation error = %v, want a mismatch", err)
	}
	stale := testOfflinePackBuild("pack-build-stale")
	stale.PackGeneration = old
	if _, err := st.TrackOfflinePackBuild(ctx, stale, now); !errors.Is(err, ErrPackGenerationMismatch) {
		t.Fatalf("track under the old generation error = %v, want a mismatch", err)
	}
	_, err = st.CreateOfflinePack(ctx, OfflinePack{
		ID: first.PackID, ProfileID: "profile-default", DeviceID: "device-mac", TargetKind: "media",
		TargetRef: "media-alpha", State: OfflinePackReady, PackGeneration: old,
	}, []OfflinePackItem{{MediaID: "media-alpha", SortOrder: 1}}, now.Add(3*time.Second))
	if !errors.Is(err, ErrPackGenerationMismatch) {
		t.Fatalf("seal under the old generation error = %v, want a mismatch", err)
	}
}

// The pack list and its generation are one snapshot (CORE-3620, C9 and W3).
// A deletion started between the generation read and the row reads lands
// after the whole list, so the list never pairs the old generation with rows
// the deletion removed, nor the new generation with rows it kept.
func TestOfflinePackListAndGenerationAreOneSnapshot(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	sealed, err := st.TrackOfflinePackBuild(ctx, testOfflinePackBuild("pack-build-sealed"), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOfflinePack(ctx, OfflinePack{
		ID: sealed.PackID, ProfileID: "profile-default", DeviceID: "device-mac", TargetKind: "media",
		TargetRef: "media-alpha", State: OfflinePackReady,
	}, []OfflinePackItem{{MediaID: "media-alpha", SortOrder: 1}}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TrackOfflinePackBuild(ctx, testOfflinePackBuild("pack-build-pending"), now); err != nil {
		t.Fatal(err)
	}
	old := sealed.PackGeneration

	deleted := make(chan error, 1)
	finishedInside := false
	st.offlinePackListHook = func() {
		go func() {
			tx, err := st.catalogW.BeginTx(ctx, nil)
			if err != nil {
				deleted <- err
				return
			}
			defer tx.Rollback()
			if err := deleteMyCatalogFootprintTx(ctx, tx, "profile-default"); err != nil {
				deleted <- err
				return
			}
			deleted <- tx.Commit()
		}()
		// Give the deletion every chance to land between the reads.
		select {
		case err := <-deleted:
			finishedInside = true
			deleted <- err
		case <-time.After(300 * time.Millisecond):
		}
	}
	list, err := st.OfflinePackListForProfile(ctx, "profile-default")
	st.offlinePackListHook = nil
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if finishedInside {
		t.Fatal("the deletion committed between the generation read and the row reads")
	}
	if list.PackGeneration != old || len(list.Packs) != 1 || len(list.Builds) != 1 {
		t.Fatalf("list = generation %q, %d packs, %d builds; want %q with 1 pack and 1 build", list.PackGeneration, len(list.Packs), len(list.Builds), old)
	}

	after, err := st.OfflinePackListForProfile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if after.PackGeneration == "" || after.PackGeneration == old || len(after.Packs) != 0 || len(after.Builds) != 0 {
		t.Fatalf("list after the deletion = %+v, want a new generation and no rows (old %q)", after, old)
	}
	if current, err := st.CurrentPackGeneration(ctx, "profile-default"); err != nil || current != after.PackGeneration {
		t.Fatalf("current generation = %q, %v; want the listed %q", current, err, after.PackGeneration)
	}
}
