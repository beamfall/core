package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// openEncryptedPackLibrary returns a store whose library-local is an unsealed
// Encrypted Library holding one parent Entity, one child Entity that points
// at it, and one Media item the child contains, all in the Library's own
// database.
func openEncryptedPackLibrary(t *testing.T) (*Store, LibraryID, Entity, Entity, MediaID) {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	library := LibraryID("library-local")
	if err := st.SetLibraryBacking(ctx, library, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, encryptedImport(library, "sha256:enc-pack-item", "/enc/pack-item.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	parent := Entity{ID: "entity-enc-parent", LibraryID: library, Kind: "group-kind", Title: "Group"}
	child := Entity{ID: "entity-enc-child", LibraryID: library, Kind: "member-kind", Title: "Member"}
	for _, entity := range []Entity{parent, child} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	writer := st.encryptedDBs[library].writer
	if _, err := writer.ExecContext(ctx, `INSERT INTO entity_relation (from_entity_id, relation, to_entity_id) VALUES (?, 'part-of', ?)`, child.ID, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, `INSERT INTO entity_relation (from_entity_id, relation, to_media_id, sort_order) VALUES (?, 'contains', ?, 1)`, child.ID, media.ID); err != nil {
		t.Fatal(err)
	}
	return st, library, parent, child, media.ID
}

// TestEncryptedLibraryPackTargetsResolveLikePublicOnes pins CORE-1742: the
// reads a grouped pack target resolves through (the children pointing at a
// parent, then each child's Media) run on the Entity's own plane, so an
// unsealed Encrypted Library answers as a public one does, and a pack may
// freeze its Media.
func TestEncryptedLibraryPackTargetsResolveLikePublicOnes(t *testing.T) {
	st, library, parent, child, media := openEncryptedPackLibrary(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}

	related, err := st.EntitiesRelatingTo(ctx, parent.ID, child.Kind, "part-of", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 1 || related[0] != child.ID {
		t.Fatalf("EntitiesRelatingTo = %v, want [%s]", related, child.ID)
	}
	items, err := st.MediaForEntity(ctx, child.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != media {
		t.Fatalf("MediaForEntity = %+v, want [%s]", items, media)
	}

	publication := OfflinePackPublication{Guard: func(commit func() error) error { return commit() }}
	pack, err := st.CreateAuthorizedOfflinePack(ctx, OfflinePack{
		ProfileID: "profile-default", TargetKind: "media", TargetRef: string(media), State: OfflinePackReady,
		LibraryIDs: []LibraryID{library},
	}, []OfflinePackItem{{MediaID: media, PlaintextSize: 7, SHA256: "digest"}}, time.Now().UTC(), publication, func() (string, time.Time, error) {
		return "test manifest", time.Time{}, nil
	})
	if err != nil {
		t.Fatalf("CreateAuthorizedOfflinePack with encrypted Media: %v", err)
	}
	frozen, err := st.OfflinePackItems(ctx, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(frozen) != 1 || frozen[0].MediaID != media {
		t.Fatalf("OfflinePackItems = %+v, want the encrypted Media", frozen)
	}
}

// TestSealedEncryptedLibraryPackTargetsRefuse pins that sealing the Library
// takes its Entities, Media and pack membership out of reach again.
func TestSealedEncryptedLibraryPackTargetsRefuse(t *testing.T) {
	st, library, parent, child, media := openEncryptedPackLibrary(t)
	ctx := context.Background()
	if err := st.SealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}

	related, err := st.EntitiesRelatingTo(ctx, parent.ID, child.Kind, "part-of", 0, 10)
	if err != nil || len(related) != 0 {
		t.Fatalf("sealed EntitiesRelatingTo = %v, %v; want nothing", related, err)
	}
	if items, err := st.MediaForEntity(ctx, child.ID, LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatalf("sealed MediaForEntity = %+v, want an error", items)
	}
	if _, err := st.CreateOfflinePack(ctx, OfflinePack{
		ProfileID: "profile-default", TargetKind: "media", TargetRef: string(media),
	}, []OfflinePackItem{{MediaID: media}}, time.Now().UTC()); err == nil {
		t.Fatal("CreateOfflinePack froze Media of a sealed Library")
	}
	if got := countCatalogRows(t, st, `SELECT COUNT(*) FROM offline_pack`); got != 0 {
		t.Fatalf("packs after refused create = %d, want 0", got)
	}
}

// TestOfflinePackItemsNeedReadableMedia pins the check that replaced the
// catalog media foreign key: an item naming Media on no readable plane is
// refused, and deleting catalog Media still removes its pack items.
func TestOfflinePackItemsNeedReadableMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	if _, err := st.CreateOfflinePack(ctx, OfflinePack{ProfileID: "profile-default", TargetKind: "media"},
		[]OfflinePackItem{{MediaID: "media-missing"}}, time.Now().UTC()); err == nil {
		t.Fatal("CreateOfflinePack with missing item media must error")
	}
	pack, err := st.CreateOfflinePack(ctx, OfflinePack{ProfileID: "profile-default", TargetKind: "media"},
		[]OfflinePackItem{{MediaID: "media-alpha"}}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM media WHERE id = 'media-alpha'`); err != nil {
		t.Fatal(err)
	}
	items, err := st.OfflinePackItems(ctx, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("pack items after catalog Media delete = %+v, want none", items)
	}
}

// otherBuildProgress tracks another pack's build and returns a write of its
// progress: a catalog write that touches no fact a pack is authorized by.
func otherBuildProgress(t *testing.T, st *Store) func() {
	t.Helper()
	ctx := context.Background()
	other := testOfflinePackBuild("pack-other-build")
	if _, err := st.TrackOfflinePackBuild(ctx, other, time.Now()); err != nil {
		t.Fatal(err)
	}
	progress := 0.0
	return func() {
		progress += 0.1
		if err := st.SetOfflinePackBuildProgress(ctx, other.PackID, progress, time.Now()); err != nil {
			t.Errorf("other build progress: %v", err)
		}
	}
}

// TestAuthorizedOfflinePackSurvivesAnUnrelatedBuildProgressWrite pins
// CORE-3735: another build's progress write between authorization and commit
// re-runs the authorization on a fresh snapshot instead of discarding the pack.
func TestAuthorizedOfflinePackSurvivesAnUnrelatedBuildProgressWrite(t *testing.T) {
	st, library, _, _, media := openEncryptedPackLibrary(t)
	ctx := context.Background()
	write := otherBuildProgress(t, st)
	revealUntil := time.Now().Add(time.Hour)
	publication := OfflinePackPublication{Guard: func(commit func() error) error { return commit() }}
	calls := 0
	pack, err := st.CreateAuthorizedOfflinePack(ctx, OfflinePack{
		ProfileID: "profile-default", TargetKind: "media", TargetRef: string(media), State: OfflinePackReady,
		LibraryIDs: []LibraryID{library},
	}, []OfflinePackItem{{MediaID: media, PlaintextSize: 7, SHA256: "digest"}}, time.Now().UTC(), publication, func() (string, time.Time, error) {
		calls++
		if calls == 1 {
			write()
		}
		return "test manifest", revealUntil, nil
	})
	if err != nil {
		t.Fatalf("CreateAuthorizedOfflinePack after an unrelated write: %v", err)
	}
	if calls != 2 || pack.ID == "" {
		t.Fatalf("authorize calls = %d, pack = %+v; want one retry and a published pack", calls, pack)
	}
}

// TestAuthorizedOfflinePackRetryFailsClosed pins that a retry after an
// unrelated write repeats the whole final check: a Reveal that expires, moves
// or is withdrawn in the retry window refuses with
// ErrOfflinePackAuthorizationChanged and publishes nothing, as does a catalog
// that never settles.
func TestAuthorizedOfflinePackRetryFailsClosed(t *testing.T) {
	withdrawn := errors.New("media is no longer visible")
	for _, test := range []struct {
		name string
		// retry is the second authorization; at is the commit clock's offset
		// from the first Reveal expiry once the retry ran.
		retry     func(revealUntil time.Time) (time.Time, error)
		at        time.Duration
		alwaysErr bool
		wantCalls int
	}{
		{"Reveal expires before the retried commit", func(until time.Time) (time.Time, error) { return until, nil }, 0, false, 2},
		{"Reveal is withdrawn", func(time.Time) (time.Time, error) { return time.Time{}, nil }, -time.Minute, false, 2},
		{"Reveal expiry moves", func(until time.Time) (time.Time, error) { return until.Add(time.Hour), nil }, -time.Minute, false, 2},
		{"authorization is revoked", func(time.Time) (time.Time, error) { return time.Time{}, withdrawn }, -time.Minute, false, 2},
		{"catalog never settles", func(until time.Time) (time.Time, error) { return until, nil }, -time.Minute, true, offlinePackAuthorizationAttempts},
	} {
		t.Run(test.name, func(t *testing.T) {
			st, library, _, _, media := openEncryptedPackLibrary(t)
			ctx := context.Background()
			write := otherBuildProgress(t, st)
			revealUntil := time.Now().Add(time.Hour)
			at := revealUntil.Add(-2 * time.Minute)
			publication := OfflinePackPublication{
				Now:   func() time.Time { return at },
				Guard: func(commit func() error) error { return commit() },
			}
			calls := 0
			_, err := st.CreateAuthorizedOfflinePack(ctx, OfflinePack{
				ProfileID: "profile-default", TargetKind: "media", TargetRef: string(media), State: OfflinePackReady,
				LibraryIDs: []LibraryID{library},
			}, []OfflinePackItem{{MediaID: media, PlaintextSize: 7, SHA256: "digest"}}, time.Now().UTC(), publication, func() (string, time.Time, error) {
				calls++
				if calls == 1 || test.alwaysErr {
					write()
				}
				if calls == 1 {
					return "test manifest", revealUntil, nil
				}
				at = revealUntil.Add(test.at)
				until, err := test.retry(revealUntil)
				return "test manifest", until, err
			})
			if !errors.Is(err, ErrOfflinePackAuthorizationChanged) {
				t.Fatalf("CreateAuthorizedOfflinePack err = %v, want authorization changed", err)
			}
			if test.name == "authorization is revoked" && !errors.Is(err, withdrawn) {
				t.Fatalf("CreateAuthorizedOfflinePack err = %v, want the retry's refusal kept", err)
			}
			if calls != test.wantCalls {
				t.Fatalf("authorize calls = %d, want %d", calls, test.wantCalls)
			}
			packs, err := st.OfflinePacksForProfile(ctx, "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			if len(packs) != 0 {
				t.Fatalf("published packs = %+v, want none", packs)
			}
		})
	}
}

func TestAuthorizedOfflinePackProgressCannotMaskReplacedPlane(t *testing.T) {
	st, library, _, _, media := openEncryptedPackLibrary(t)
	ctx := context.Background()
	write := otherBuildProgress(t, st)
	expiry := time.Now().Add(time.Hour)
	publication := OfflinePackPublication{Guard: func(commit func() error) error { return commit() }}
	calls := 0
	_, err := st.CreateAuthorizedOfflinePack(ctx, OfflinePack{
		ProfileID: "profile-default", TargetKind: "media", TargetRef: string(media), State: OfflinePackReady,
		LibraryIDs: []LibraryID{library},
	}, []OfflinePackItem{{MediaID: media, PlaintextSize: 7, SHA256: "digest"}}, time.Now().UTC(), publication, func() (string, time.Time, error) {
		calls++
		if calls == 1 {
			write()
			if err := st.SealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
				t.Fatal(err)
			}
			if err := st.UnsealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
				t.Fatal(err)
			}
		}
		return "test manifest", expiry, nil
	})
	if calls != 1 || !errors.Is(err, ErrOfflinePackAuthorizationChanged) {
		t.Errorf("authorize calls = %d, error = %v, want refusal without retry", calls, err)
	}
	packs, err := st.OfflinePacksForProfile(ctx, "profile-default")
	if err != nil || len(packs) != 0 {
		t.Fatalf("published %d packs, error = %v, want none", len(packs), err)
	}
}
