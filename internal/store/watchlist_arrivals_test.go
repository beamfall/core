package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

type arrivalFixture struct {
	t  *testing.T
	st *Store
}

func (f arrivalFixture) container(id string, library LibraryID, title string) {
	f.t.Helper()
	if err := f.st.UpsertEntity(f.t.Context(), Entity{ID: EntityID(id), LibraryID: library, Kind: "container", Title: title}); err != nil {
		f.t.Fatal(err)
	}
}

// child inserts a new Media into library and orders it under container.
func (f arrivalFixture) child(container string, media MediaID, library LibraryID, order int) {
	f.t.Helper()
	ctx := f.t.Context()
	if !strings.HasPrefix(string(media), "media-demo-") {
		if _, err := f.st.catalogW.ExecContext(ctx, `
			INSERT INTO media (id, library_id, title, duration_seconds, container, codec) VALUES (?, ?, ?, 60, 'mkv', 'h264')
		`, media, library, string(media)); err != nil {
			f.t.Fatal(err)
		}
	}
	if _, err := f.st.catalogW.ExecContext(ctx, `
		INSERT INTO entity_relation(from_entity_id, relation, to_media_id, sort_order) VALUES (?, 'contains', ?, ?)
	`, container, media, order); err != nil {
		f.t.Fatal(err)
	}
}

func (f arrivalFixture) watch(profile ProfileID, container string, addedMS int64) {
	f.t.Helper()
	if _, err := f.st.eventsW.ExecContext(f.t.Context(), `
		INSERT INTO watchlist_item(profile_id, target_kind, target_id, added_at_ms) VALUES (?, 'entity', ?, ?)
	`, profile, container, addedMS); err != nil {
		f.t.Fatal(err)
	}
}

func (f arrivalFixture) pass(at int64) []Notification {
	f.t.Helper()
	pushes, err := f.st.RecordWatchlistArrivals(f.t.Context(), time.UnixMilli(at), nil, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return pushes
}

func (f arrivalFixture) arrivals(profile ProfileID) []Notification {
	f.t.Helper()
	rows, err := f.st.catalogR.QueryContext(f.t.Context(), `
		SELECT id, recipient_profile_id, kind, title, body, library_id, ref, created_at_ms, read_at_ms, media_count
		FROM notification WHERE recipient_profile_id = ? AND kind = 'watchlist-arrival' ORDER BY created_at_ms`, profile)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestWatchlistArrivalsNotifyOnceAcrossRestart(t *testing.T) {
	ctx := t.Context()
	dir := migratedDataDir(t)
	open := func() *Store {
		st, err := Open(ctx, dir, Options{SeedProfile: SeedProfileDemo})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	const viewer = ProfileID("profile-demo-default")
	const open_ = LibraryID("library-demo-open")
	f := arrivalFixture{t: t, st: open()}
	f.container("entity-arrival-show", open_, "Arrival Show")
	f.child("entity-arrival-show", "media-demo-sintel", open_, 1)
	f.watch(viewer, "entity-arrival-show", 1_000)

	// The first pass records what is already there.
	if pushes := f.pass(10_000); len(pushes) != 0 || len(f.arrivals(viewer)) != 0 {
		t.Fatalf("baseline pass pushed %+v", pushes)
	}
	f.child("entity-arrival-show", "media-arrival-1", open_, 2)
	f.child("entity-arrival-show", "media-arrival-2", open_, 3)
	pushes := f.pass(20_000)
	got := f.arrivals(viewer)
	if len(pushes) != 1 || len(got) != 1 || pushes[0].ID != got[0].ID {
		t.Fatalf("arrival pass pushes=%+v, inbox=%+v", pushes, got)
	}
	if n := got[0]; n.MediaCount != 2 || n.Ref != "media-arrival-2" || n.LibraryID != open_ || n.Body != "Arrival Show" {
		t.Fatalf("arrival notification %+v", n)
	}
	visible := LibraryFilter{AllowedIDs: []LibraryID{open_}}
	if _, ok, err := f.st.NotificationByID(ctx, got[0].ID, viewer, visible); !ok || err != nil {
		t.Fatalf("arrival hidden from its recipient: ok=%v, err=%v", ok, err)
	}

	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	f.st = open()
	if pushes := f.pass(30_000); len(pushes) != 0 || len(f.arrivals(viewer)) != 1 {
		t.Fatalf("pass after restart pushed %+v", pushes)
	}

	if err := f.st.TrashMedia(ctx, "media-arrival-2", visible); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := f.st.NotificationByID(ctx, got[0].ID, viewer, visible); ok || err != nil {
		t.Fatalf("arrival for trashed Media visible: ok=%v, err=%v", ok, err)
	}
}

func TestWatchlistArrivalsRespectWatchTimeRevealAndPreferences(t *testing.T) {
	st := openDemoSeeded(t)
	ctx := t.Context()
	f := arrivalFixture{t: t, st: st}
	const viewer, managed = ProfileID("profile-demo-default"), ProfileID("profile-demo-managed")
	const open_, guarded = LibraryID("library-demo-open"), LibraryID("library-demo-guarded")
	f.container("entity-arrival-late", open_, "Late")
	f.container("entity-arrival-guarded", guarded, "Guarded")
	f.container("entity-arrival-ceiling", open_, "Ceiling")
	f.container("entity-arrival-quiet", open_, "Quiet")
	f.child("entity-arrival-late", "media-demo-sintel", open_, 1)
	f.child("entity-arrival-guarded", "media-demo-guarded-1", guarded, 1)
	f.child("entity-arrival-ceiling", "media-demo-sintel", open_, 1)
	f.child("entity-arrival-quiet", "media-demo-sintel", open_, 1)
	f.watch(viewer, "entity-arrival-guarded", 1_000)
	f.watch(viewer, "entity-arrival-quiet", 1_000)
	f.watch(managed, "entity-arrival-ceiling", 1_000)
	f.pass(10_000)

	// Watchlisted after the last pass saw the container: the new child may
	// predate the watchlist, so it does not notify.
	f.watch(viewer, "entity-arrival-late", 15_000)
	if _, err := st.SetProfileCertificationCeiling(ctx, managed, ProfileCertificationCeiling{PluginID: "film", Ceiling: "PG"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNotificationPreference(ctx, viewer, NotificationPreference{Kind: NotificationWatchlistArrival, Inbox: true, Push: false}); err != nil {
		t.Fatal(err)
	}
	f.child("entity-arrival-late", "media-arrival-late", open_, 2)
	f.child("entity-arrival-guarded", "media-arrival-guarded", guarded, 2)
	f.child("entity-arrival-ceiling", "media-arrival-ceiling", open_, 2)
	f.child("entity-arrival-quiet", "media-arrival-quiet", open_, 2)
	pushes := f.pass(20_000)
	if len(pushes) != 0 {
		t.Fatalf("pushes=%+v, want none (push off, ceiling without a resolver)", pushes)
	}
	got := f.arrivals(viewer)
	if len(got) != 1 || got[0].Ref != "media-arrival-quiet" {
		t.Fatalf("viewer arrivals=%+v, want only the quiet container's", got)
	}
	if managedGot := f.arrivals(managed); len(managedGot) != 0 {
		t.Fatalf("managed arrivals=%+v, want none above its ceiling", managedGot)
	}

	// Inbox off writes nothing; unwatchlisting forgets the baseline.
	if err := st.SetNotificationPreference(ctx, viewer, NotificationPreference{Kind: NotificationWatchlistArrival}); err != nil {
		t.Fatal(err)
	}
	f.child("entity-arrival-quiet", "media-arrival-quiet-2", open_, 3)
	f.pass(30_000)
	if got := f.arrivals(viewer); len(got) != 1 {
		t.Fatalf("inbox-off arrivals=%+v", got)
	}
	if _, err := st.eventsW.ExecContext(context.Background(), `DELETE FROM watchlist_item WHERE target_id = 'entity-arrival-quiet'`); err != nil {
		t.Fatal(err)
	}
	f.pass(40_000)
	var kept int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_arrival_seen WHERE container_id = 'entity-arrival-quiet'`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("unwatchlisted container kept %d seen rows, err=%v", kept, err)
	}
}
