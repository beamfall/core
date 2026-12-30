package store

import (
	"context"
	"testing"
	"time"
)

func TestEntitiesSharingNeighbors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	upsert := func(id EntityID, kind, title string) {
		t.Helper()
		if err := st.UpsertEntity(ctx, Entity{ID: id, LibraryID: "library-local", Kind: kind, Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	relate := func(from EntityID, name string, to EntityID) {
		t.Helper()
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: from, Name: name, ToEntityID: to}); err != nil {
			t.Fatal(err)
		}
	}
	upsert("anchor", "widget", "Anchor")
	upsert("two-shared", "widget", "Beta")
	upsert("one-shared", "widget", "Alpha")
	upsert("followed", "widget", "Followed")
	upsert("other-kind", "gadget", "Gadget")
	upsert("unrelated", "widget", "Unrelated")
	upsert("neighbor-a", "tag", "Ada")
	upsert("neighbor-b", "tag", "Bob")
	relate("anchor", "rel-a", "neighbor-a")
	relate("anchor", "rel-b", "neighbor-b")
	relate("two-shared", "rel-a", "neighbor-a")
	relate("two-shared", "rel-x", "neighbor-b")
	relate("one-shared", "rel-b", "neighbor-b")
	relate("followed", "rel-a", "neighbor-a")
	relate("other-kind", "rel-a", "neighbor-a")

	filter := LibraryFilter{AllLibraries: true}
	got, err := st.EntitiesSharingNeighbors(ctx, "library-local", []EntityID{"anchor"}, map[EntityID]bool{"followed": true}, filter, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("matches = %#v, want two", got)
	}
	if got[0].Candidate.ID != "two-shared" || len(got[0].Via) != 2 || got[0].Via[0].Title != "Ada" || got[0].Candidate.Kind != "widget" {
		t.Fatalf("first match = %#v, want two-shared via Ada and Bob", got[0])
	}
	if got[1].Candidate.ID != "one-shared" || len(got[1].Via) != 1 || got[1].Via[0].ID != "neighbor-b" || got[1].Anchor != "anchor" {
		t.Fatalf("second match = %#v, want one-shared via Bob", got[1])
	}

	limited, err := st.EntitiesSharingNeighbors(ctx, "library-local", []EntityID{"anchor"}, nil, filter, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || limited[0].Candidate.ID != "two-shared" {
		t.Fatalf("limited = %#v, want only two-shared", limited)
	}

	// A hidden Library reads as not found.
	if _, err := st.EntitiesSharingNeighbors(ctx, "library-archive", []EntityID{"anchor"}, nil, filter, 0); err == nil {
		t.Fatal("restricted library readable without reveal")
	}
}

func TestFollowedSubscriptionsOldestFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var ids []SubscriptionID
	for i, feed := range []string{"https://feeds.example.com/b.xml", "https://feeds.example.com/a.xml"} {
		sub, err := st.AddSubscription(ctx, Subscription{LibraryID: "library-local", FeedURL: feed, Root: "/media/local/incoming"}, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetFollow(ctx, "profile-default", sub.ID, true, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sub.ID)
	}
	got, err := st.FollowedSubscriptions(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("followed = %v, want %v", got, ids)
	}
}
