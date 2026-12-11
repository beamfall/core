package proxytee

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// CORE-3267. A catalogued feed entry owns a file-less Media before anyone
// plays it. Its first stream registration attaches a provisional file to that
// Media. When the Subscription is removed between that write and the
// post-registration Subscription check, the removal has already cascaded the
// subscription_entry row, so nothing in the catalog still says the Media was
// there first. Rolling the registration back must take away the provisional
// file only: the Media, its metadata and its Collection membership predate the
// registration and RemoveSubscription only moves them to the recoverable trash
// (CORE-3045).
func TestRegisterKeepsCataloguedMediaWhenRemovalWinsTheRace(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	const library store.LibraryID = "library-local"
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	svc, err := New(st, auth.NewService(st), tokens, &recordingOriginAuthOpener{}, t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: library,
		FeedURL:   "https://feeds.example.test/race.xml",
		Root:      t.TempDir(),
	}, now)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	const guid = "entry-1"
	entries, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, []store.FeedCatalogEntry{{
		GUID: guid, Title: "Catalogued Title", Description: "notes",
		PublishedAt: now, DurationSeconds: 600,
		EnclosureURL: "https://cdn.example.test/race.mp3", EnclosureType: "audio/mpeg",
		EnclosureLength: 1000, FeedTitle: "Race Feed",
	}}, now)
	if err != nil || len(entries) != 1 {
		t.Fatalf("UpsertSubscriptionCatalog = %d entries, %v; want 1", len(entries), err)
	}
	mediaID := entries[0].MediaID
	all := store.LibraryFilter{AllLibraries: true, Revealed: true}
	before, err := st.Media(ctx, mediaID, all)
	if err != nil {
		t.Fatalf("catalogued Media: %v", err)
	}
	externalBefore, err := st.MediaExternalIDs(ctx, mediaID)
	if err != nil || len(externalBefore) == 0 {
		t.Fatalf("catalogued external IDs = %v, %v", externalBefore, err)
	}
	collection, err := st.CreateCollection(ctx, store.Collection{LibraryID: library, Name: "Kept episodes"}, now)
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if _, err := st.AddCollectionMedia(ctx, collection.ID, []store.MediaID{mediaID}, all, now); err != nil {
		t.Fatalf("AddCollectionMedia: %v", err)
	}
	catalog := storetest.OpenDataDirDB(t, dataDir, "catalog.db")
	count := func(query string) int {
		t.Helper()
		var n int
		if err := catalog.QueryRowContext(ctx, query, mediaID).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	const (
		memberships = `SELECT COUNT(*) FROM collection_media WHERE media_id = ?`
		files       = `SELECT COUNT(*) FROM media_file WHERE media_id = ?`
		bindings    = `SELECT COUNT(*) FROM subscription_entry WHERE media_id = ?`
	)
	if got := count(memberships); got != 1 {
		t.Fatalf("Collection memberships before registration = %d, want 1", got)
	}

	// Drive the removal into the window: after the store attached the
	// provisional file, before Register rechecks the Subscription.
	registerProvisional := svc.registerProvisional
	attached := false
	svc.registerProvisional = func(ctx context.Context, p store.ProvisionalMedia) (store.MediaID, string, error) {
		id, previous, regErr := registerProvisional(ctx, p)
		attached = regErr == nil && count(files) == 1
		if _, rmErr := st.RemoveSubscription(ctx, sub.ID); rmErr != nil {
			t.Errorf("RemoveSubscription during registration: %v", rmErr)
		}
		return id, previous, regErr
	}
	t.Cleanup(func() { svc.registerProvisional = registerProvisional })

	_, err = svc.EnsureRegistered(ctx, Registration{
		LibraryID: library, GUID: store.SubscriptionEntryStreamKey(sub.ID, guid),
		Title: "Registration Title", Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio,
		OriginURL: "https://cdn.example.test/race.mp3",
		FeedURL:   "https://feeds.example.test/race.xml",
	})
	if !errors.Is(err, store.ErrSubscriptionNotFound) {
		t.Fatalf("EnsureRegistered with mid-flight removal = %v, want %v", err, store.ErrSubscriptionNotFound)
	}
	if !attached {
		t.Fatal("the registration never attached a provisional file, so the race was not driven")
	}
	if got := count(bindings); got != 0 {
		t.Fatalf("subscription entries after removal = %d, want the cascade to have removed them", got)
	}

	// Restoring the trashed Media shows the rollback left it whole.
	if err := st.RestoreMedia(ctx, mediaID, all); err != nil {
		t.Fatalf("pre-existing Media was deleted by the registration rollback: %v", err)
	}
	after, err := st.Media(ctx, mediaID, all)
	if err != nil {
		t.Fatalf("restored Media: %v", err)
	}
	if after.Title != before.Title || after.DurationSeconds != before.DurationSeconds ||
		after.Container != before.Container || after.Codec != before.Codec {
		t.Fatalf("Media after rollback = %+v, want unchanged %+v", after, before)
	}
	externalAfter, err := st.MediaExternalIDs(ctx, mediaID)
	if err != nil || len(externalAfter) != len(externalBefore) {
		t.Fatalf("external IDs after rollback = %v, %v; want %v", externalAfter, err, externalBefore)
	}
	if got := count(memberships); got != 1 {
		t.Fatalf("Collection memberships after rollback = %d, want 1", got)
	}
	if got := count(files); got != 0 {
		t.Fatalf("provisional files after rollback = %d, want the registration file removed", got)
	}
	if svc.Registered(mediaID) {
		t.Fatal("a stream stayed registered for the removed Subscription")
	}
}
