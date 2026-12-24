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
	target := link.Target(nil, []ContainerNest{{PluginID: "nest-kit", ParentKind: "whole", ChildKind: "part", Relation: "within"}})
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
}

func TestGuestSecretsAreStoredOnlyAsHashes(t *testing.T) {
	st := openSeeded(t)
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
	ctx, now := context.Background(), time.Now().UTC()
	if _, err := st.CreateGuestLink(ctx, GuestLinkInput{MediaID: "media-alpha", TokenHash: "hash", Password: guestStorePassword, CreatedBy: "profile-default", Filter: itemOpenFilter}, now); err != nil {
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
}
