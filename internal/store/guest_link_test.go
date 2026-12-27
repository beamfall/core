package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

const guestStorePassword = "correct horse"

func TestGuestItemsFollowNestedContainersInOrder(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	library, err := st.CreateLibrary(ctx, "Nested", false, "nest-kit", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "whole", Container: true}, {Kind: "part", Container: true}}); err != nil {
		t.Fatal(err)
	}
	media := func(name string) MediaID {
		return seedHealthMedia(t, st, library.ID, name, "/library/"+name+".mp4", "oshash-"+name)
	}
	loose, ten, nine, late, stray := media("loose"), media("Chapter 10"), media("Chapter 9"), media("late"), media("stray")
	for _, entity := range []Entity{
		{ID: "entity-whole", LibraryID: library.ID, Kind: "whole", Title: "Whole"},
		{ID: "entity-part-2", LibraryID: library.ID, Kind: "part", Title: "Part 2"},
		{ID: "entity-part-10", LibraryID: library.ID, Kind: "part", Title: "Part 10"},
		{ID: "entity-stray", LibraryID: library.ID, Kind: "part", Title: "Part 3"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range []EntityRelation{
		{FromEntityID: "entity-part-2", Name: "within", ToEntityID: "entity-whole"},
		{FromEntityID: "entity-part-10", Name: "within", ToEntityID: "entity-whole"},
		{FromEntityID: "entity-whole", Name: "contains", ToMediaID: loose},
		{FromEntityID: "entity-part-2", Name: "contains", ToMediaID: ten},
		{FromEntityID: "entity-part-2", Name: "contains", ToMediaID: nine},
		{FromEntityID: "entity-part-10", Name: "contains", ToMediaID: late},
		{FromEntityID: "entity-stray", Name: "contains", ToMediaID: stray},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	filter := LibraryFilter{AllowedIDs: []LibraryID{library.ID}}
	link, err := st.CreateGuestLink(ctx, GuestLinkInput{EntityID: "entity-whole", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: filter}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := link.ExpiresAt.Sub(link.CreatedAt); got != GuestLinkDefaultLifetime || link.MaxViewers != 1 {
		t.Fatalf("defaults: lifetime %s, viewers %d", got, link.MaxViewers)
	}
	st.SetGuestLinkNesting(nil, []ContainerNest{{PluginID: "nest-kit", ParentKind: "whole", ChildKind: "part", Relation: "within"}})
	target := st.GuestTarget(link)
	items, err := st.GuestItems(ctx, target, filter)
	if err != nil {
		t.Fatal(err)
	}
	var ids []MediaID
	var groups []string
	for _, item := range items {
		ids, groups = append(ids, item.Media.ID), append(groups, item.Group)
	}
	if !slices.Equal(ids, []MediaID{loose, nine, ten, late}) || !slices.Equal(groups, []string{"", "Part 2", "Part 2", "Part 10"}) {
		t.Fatalf("items = %v in %q", ids, groups)
	}
	for id, want := range map[MediaID]bool{loose: true, late: true, stray: false, "media-alpha": false, "": false} {
		if holds, err := st.GuestTargetHolds(ctx, target, id, filter); err != nil || holds != want {
			t.Errorf("GuestTargetHolds(%q) = %v, %v; want %v", id, holds, err, want)
		}
	}

	// Trashing a nested Entity ends playback of its Media alone.
	_, session, err := st.OpenGuestLink(ctx, "hash", guestStorePassword, "secret", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TrashEntity(ctx, "entity-part-10", filter, now); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[MediaID]error{late: ErrGuestItemGone, nine: nil} {
		if err := st.ClaimGuestPlace(ctx, session, id, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.TouchGuestPlace(ctx, session.ID, id, now); !errors.Is(err, want) {
			t.Errorf("TouchGuestPlace(%q) = %v; want %v", id, err, want)
		}
	}
}

func TestGuestSecretsAreStoredOnlyAsHashes(t *testing.T) {
	st := openSeeded(t)
	storeAlphaFile(t, st)
	ctx, now := context.Background(), time.Now().UTC()
	address, addressHash, err := NewGuestSecret("g")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateGuestLink(ctx, GuestLinkInput{MediaID: "media-alpha", TokenHash: addressHash, Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}, now); err != nil {
		t.Fatal(err)
	}
	secret, secretHash, err := NewGuestSecret(GuestCredentialPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.OpenGuestLink(ctx, addressHash, guestStorePassword, secretHash, now); err != nil {
		t.Fatal(err)
	}
	for table, columns := range map[string]string{
		"guest_link":    `id || token_hash || password_verifier || title || created_by_profile_id`,
		"guest_session": `id || link_id || secret_hash || hex(stream_generation)`,
	} {
		for name, value := range map[string]string{"password": guestStorePassword, "address": address, "credential": secret} {
			var held int
			if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE instr(`+columns+`, ?) > 0`, value).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if held != 0 {
				t.Errorf("%s stores the %s", table, name)
			}
		}
	}
}

func TestGuestLinkClosesWhenItsLibraryBecomesRestricted(t *testing.T) {
	st := openSeeded(t)
	storeAlphaFile(t, st)
	ctx, now := context.Background(), time.Now().UTC()
	created, err := st.CreateGuestLink(ctx, GuestLinkInput{MediaID: "media-alpha", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.OpenGuestLink(ctx, "hash", guestStorePassword, "secret", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET is_restricted = 1 WHERE id = 'library-local'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GuestSessionBySecret(ctx, "secret", now); !errors.Is(err, ErrGuestSessionEnded) {
		t.Fatalf("session into a restricted library: %v", err)
	}
	if _, _, err := st.OpenGuestLink(ctx, "hash", guestStorePassword, "other", now); !errors.Is(err, ErrGuestLinkRefused) {
		t.Fatalf("open into a restricted library: %v", err)
	}
	stopped, _, err := st.StopGuestLink(ctx, created.ID, itemOpenFilter, now)
	if err != nil || stopped.StoppedAt.IsZero() || stopped.Title != "" {
		t.Fatalf("stop into a restricted library = %+v, %v; want it stopped without its title", stopped, err)
	}
}

func TestGuestLinkNeedsAStoredFile(t *testing.T) {
	st := openSeeded(t)
	storeAlphaFile(t, st)
	ctx, now := context.Background(), time.Now().UTC()
	input := GuestLinkInput{MediaID: "media-alpha", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}
	target := ItemTarget{MediaID: "media-alpha"}
	if holds, err := st.GuestTargetHolds(ctx, target, "media-alpha", itemOpenFilter); err != nil || !holds {
		t.Fatalf("stored Media: %v, %v", holds, err)
	}
	if items, err := st.GuestItems(ctx, target, itemOpenFilter); err != nil || len(items) != 1 {
		t.Fatalf("stored Media items = %v, %v", items, err)
	}
	for _, statement := range []string{
		`UPDATE media_file SET missing_at_ms = 1 WHERE media_id = 'media-alpha'`,
		`UPDATE media_file SET missing_at_ms = NULL, content_fingerprint = 'provisional:' || content_fingerprint WHERE media_id = 'media-alpha'`,
		`DELETE FROM media_file WHERE media_id = 'media-alpha'`,
	} {
		if _, err := st.catalogW.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
		var validation ValidationError
		if _, err := st.CreateGuestLink(ctx, input, now); !errors.As(err, &validation) {
			t.Fatalf("create after %q = %v", statement, err)
		}
		if holds, err := st.GuestTargetHolds(ctx, target, "media-alpha", itemOpenFilter); err != nil || holds {
			t.Fatalf("holds after %q = %v, %v", statement, holds, err)
		}
		if items, err := st.GuestItems(ctx, target, itemOpenFilter); err != nil || len(items) != 0 {
			t.Fatalf("items after %q = %v, %v", statement, items, err)
		}
	}
}

func TestLateRequestCannotTakeBackAGuestPlace(t *testing.T) {
	st := openSeeded(t)
	storeAlphaFile(t, st)
	ctx, now := context.Background(), time.Now().UTC()
	if _, err := st.CreateGuestLink(ctx, GuestLinkInput{MediaID: "media-alpha", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}, now); err != nil {
		t.Fatal(err)
	}
	_, session, err := st.OpenGuestLink(ctx, "hash", guestStorePassword, "secret", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimGuestPlace(ctx, session, "media-next", now); err != nil {
		t.Fatal(err)
	}
	if err := st.takeGuestPlace(ctx, session, "media-alpha", now, true); !errors.Is(err, ErrGuestLinkInUse) {
		t.Fatalf("late renewal = %v", err)
	}
	if session, err = st.GuestSessionByID(ctx, session.ID, now); err != nil || session.CurrentMedia != "media-next" {
		t.Fatalf("current Media = %q, %v", session.CurrentMedia, err)
	}
	// A late release of the earlier item leaves the place held as well.
	for _, step := range []struct {
		release MediaID
		held    bool
	}{{"media-alpha", true}, {"media-next", false}} {
		if err := st.ReleaseGuestPlace(ctx, session.ID, step.release); err != nil {
			t.Fatal(err)
		}
		if held, err := st.guestPlaceHeld(ctx, session.ID, now); err != nil || held != step.held {
			t.Fatalf("held after releasing %s = %v, %v; want %v", step.release, held, err, step.held)
		}
	}
}

func TestRestoreRemovesGuestLinks(t *testing.T) {
	ctx, now, dest := t.Context(), time.Now().UTC(), t.TempDir()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{dest}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	storeAlphaFile(t, st)
	if _, err := st.CreateGuestLink(ctx, GuestLinkInput{MediaID: "media-alpha", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}, now); err != nil {
		t.Fatal(err)
	}
	set, err := st.backupPlaintextForTest(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := RestoreBackup(ctx, set.Manifest, root); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.VerifyRestoredAgainstBackup(ctx, set.Manifest); err != nil {
		t.Fatalf("restore drill with a guest link: %v", err)
	}
	for name, want := range map[string]struct {
		st   *Store
		live bool
	}{"live source": {st, true}, "restored copy": {restored, false}} {
		if issued, err := want.st.GuestLinkIssued(ctx, "hash"); err != nil || issued != want.live {
			t.Errorf("%s: issued = %v, %v", name, issued, err)
		}
	}
}

// storeAlphaFile gives the seeded Media a file, which a guest link needs.
func storeAlphaFile(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.catalogW.ExecContext(t.Context(), `INSERT INTO media_file(id, content_fingerprint, media_id, path)
		VALUES ('file-alpha', 'sha256:alpha', 'media-alpha', '/library/alpha.mp4')`); err != nil {
		t.Fatal(err)
	}
}
