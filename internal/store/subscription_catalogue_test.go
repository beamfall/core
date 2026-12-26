package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func catalogueFixture(t *testing.T) (*Store, Subscription, time.Time) {
	t.Helper()
	st := openSeeded(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	sub, err := st.AddSubscription(context.Background(), Subscription{
		LibraryID: "library-local",
		FeedURL:   "https://feeds.example.com/catalogue.xml?token=hush",
		Root:      "/media/local/incoming",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	return st, sub, now
}

func catalogueEntries(n int) []FeedCatalogEntry {
	entries := make([]FeedCatalogEntry, n)
	for i := range entries {
		entries[i] = FeedCatalogEntry{
			GUID:            fmt.Sprintf("guid-%02d", i),
			Title:           fmt.Sprintf("Entry %02d", i),
			Description:     "notes",
			PublishedAt:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n-i),
			DurationSeconds: 600,
			EnclosureURL:    fmt.Sprintf("https://cdn.example.com/%02d.m4a?sig=secret", i),
			EnclosureType:   "audio/x-m4a",
			EnclosureLength: 1000,
			Position:        i,
			FeedTitle:       "Catalogue Feed",
		}
	}
	return entries
}

func TestSubscriptionCatalogCommitsInitialSelectionWithRows(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := t.Context()
	earlierPoll := now.Add(time.Minute)
	if err := st.RecordSubscriptionPollSuccess(ctx, sub, "", "", earlierPoll, earlierPoll.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	entries := catalogueEntries(2)
	_, err := st.UpsertSubscriptionCatalogWithInitialDownloads(ctx, sub.ID, entries, now.Add(time.Hour), func() []string {
		return []string{entries[0].GUID}
	})
	if err != nil {
		t.Fatal(err)
	}
	// An interrupted poll only has the upsert transaction to recover from.
	stored, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil || len(stored) != 2 || stored[0].DownloadState != EntryDownloadQueued ||
		stored[1].DownloadState != EntryDownloadNone || !stored[1].FirstSeenAt.Equal(sub.AddedAt) {
		t.Fatalf("initial queue did not commit with its catalogue: %v", err)
	}
	_, err = st.UpsertSubscriptionCatalogWithInitialDownloads(ctx, sub.ID, entries, now.Add(2*time.Hour), func() []string {
		t.Fatal("initial selection was recomputed during retry")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestoreSubscriptionEntryInvalidatesDocumentValidators(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	entries, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(1), now)
	if err != nil || len(entries) != 1 {
		t.Fatalf("seed catalogue: %v, %v", entries, err)
	}
	mediaID := entries[0].MediaID
	if err := st.TrashMedia(ctx, mediaID, filter); err != nil {
		t.Fatal(err)
	}
	testRestoreSubscriptionDocumentValidators(t, st, sub, mediaID, now, func() error {
		return st.RestoreMedia(ctx, mediaID, filter)
	})
}

func TestMergeUndoInvalidatesSubscriptionDocumentValidators(t *testing.T) {
	for _, kind := range []string{opKindMerge, opKindMergeVersion} {
		t.Run(kind, func(t *testing.T) {
			st, sub, now := catalogueFixture(t)
			ctx := t.Context()
			filter := LibraryFilter{AllLibraries: true, Revealed: true}
			var drop MediaID
			var batchID string
			if kind == opKindMerge {
				root := t.TempDir()
				if err := st.SetLibraryRoots(ctx, sub.LibraryID, []string{root}); err != nil {
					t.Fatal(err)
				}
				const hash = "00000000cccc0001"
				keep := importFileOnDisk(t, st, sub.LibraryID, filepath.Join(root, "keep.mp4"), "Keep", hash)
				drop = importFileOnDisk(t, st, sub.LibraryID, filepath.Join(root, "drop.mp4"), "Drop", hash)
				batch, err := st.MergeApply(ctx, sub.LibraryID, keep, filter, now)
				if err != nil || batch.Affected != 1 {
					t.Fatalf("duplicate merge = %+v, %v", batch, err)
				}
				batchID = batch.ID
			} else {
				keep, loser, _, _ := splitTitle(t, st)
				result, err := st.MergeSplitVersions(ctx, sub.LibraryID, []MediaID{keep, loser}, now)
				if err != nil || !slices.Equal(result.Merged, []MediaID{loser}) {
					t.Fatalf("version merge = %+v, %v", result, err)
				}
				drop, batchID = loser, result.BatchID
			}
			if _, err := st.catalogW.ExecContext(ctx, `
				INSERT INTO subscription_entry(subscription_id, guid, media_id, first_seen_at_ms)
				VALUES (?, 'merged', ?, ?)`, sub.ID, drop, now.UnixMilli()); err != nil {
				t.Fatal(err)
			}
			testRestoreSubscriptionDocumentValidators(t, st, sub, drop, now, func() error {
				_, err := st.UndoBatch(ctx, batchID, filter, now.Add(time.Minute))
				return err
			})
		})
	}
}

func testRestoreSubscriptionDocumentValidators(t *testing.T, st *Store, sub Subscription, mediaID MediaID, now time.Time, restore func() error) {
	t.Helper()
	ctx := t.Context()
	if live, err := st.SubscriptionDocumentEntries(ctx, sub.ID); err != nil || len(live) != 0 {
		t.Fatalf("trashed item in the document pass: %v, %v", live, err)
	}
	const etag = `"unchanged"`
	const lastModified = "Mon, 02 Jan 2006 15:04:05 GMT"
	state := &SubscriptionPollState{DocumentsPublished: true}
	if err := st.RecordSubscriptionPollSuccessWithState(ctx, sub, etag, lastModified, state, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stale, err := st.Subscription(ctx, sub.ID)
	if err != nil || stale.ETag != etag || stale.LastModified != lastModified {
		t.Fatalf("seed validators = %q, %q, error %v", stale.ETag, stale.LastModified, err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if live, err := st.SubscriptionDocumentEntries(ctx, sub.ID); err != nil || len(live) != 1 || live[0].MediaID != mediaID {
		t.Fatalf("restored item missing from the document pass: %v, %v", live, err)
	}
	assertInvalidated := func() {
		t.Helper()
		current, err := st.Subscription(ctx, sub.ID)
		if err != nil || current.ETag != "" || current.LastModified != "" {
			t.Fatalf("validators after restore = %q, %q, error %v", current.ETag, current.LastModified, err)
		}
	}
	assertInvalidated()
	// An older pass that saw the item in trash cannot restore its validators.
	if err := st.RecordSubscriptionPollSuccessWithState(ctx, stale, etag, lastModified, state, now.Add(time.Minute), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertInvalidated()
}

func TestUpsertSubscriptionCatalogCreatesFileLessMediaIdempotently(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	entries := catalogueEntries(40)

	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("UpsertSubscriptionCatalog: %v", err)
	}
	if len(created) != 40 {
		t.Fatalf("created %d entries, want 40", len(created))
	}
	first := created[0]
	if want := SubscriptionEntryMediaID(sub.LibraryID, sub.ID, "guid-00"); first.MediaID != want {
		t.Fatalf("MediaID = %q, want %q", first.MediaID, want)
	}
	if !first.FirstSeenAt.Equal(sub.AddedAt) {
		t.Fatalf("back catalogue FirstSeenAt = %v, want AddedAt %v", first.FirstSeenAt, sub.AddedAt)
	}
	media, err := st.Media(ctx, first.MediaID, LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatalf("Media: %v", err)
	}
	if media.Title != "Entry 00" || media.Class != MediaClassAudio || media.Container != "m4a" || media.Codec != "aac" || media.DurationSeconds != 600 {
		t.Fatalf("media = %+v, want feed facts", media)
	}
	ids, err := st.MediaExternalIDs(ctx, first.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	gotSchemes := map[string]string{}
	for _, id := range ids {
		gotSchemes[id.Scheme] = id.Value
	}
	if gotSchemes[ProvisionalExternalIDScheme] != SubscriptionEntryStreamKey(sub.ID, "guid-00") || gotSchemes[subscriptionFeedGUIDScheme] != "guid-00" {
		t.Fatalf("external ids = %+v", ids)
	}

	st.mu.RLock()
	items, err := st.availabilitySQL(ctx, "not-downloaded", LibraryFilter{AllLibraries: true, Revealed: true}, 100, 0)
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	inBand := map[MediaID]bool{}
	for _, item := range items {
		inBand[item.ID] = true
	}
	for _, entry := range created {
		if !inBand[entry.MediaID] {
			t.Fatalf("entry %s not in not-downloaded band", entry.GUID)
		}
	}

	// A re-poll creates nothing and refreshes known entries.
	entries[0].Title = "Entry 00 (renamed)"
	entries[0].Position = 5
	again, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now.Add(time.Hour))
	if err != nil || len(again) != 0 {
		t.Fatalf("second upsert = %d created, %v; want 0, nil", len(again), err)
	}
	listed, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil || len(listed) != 40 {
		t.Fatalf("SubscriptionEntries = %d, %v", len(listed), err)
	}
	var renamed SubscriptionEntry
	for _, entry := range listed {
		if entry.GUID == "guid-00" {
			renamed = entry
		}
	}
	if renamed.Title != "Entry 00 (renamed)" || renamed.FeedPosition != 5 || renamed.Downloaded || renamed.DownloadState != EntryDownloadNone {
		t.Fatalf("refreshed entry = %+v", renamed)
	}

	// Later arrivals are stamped with the poll time, after AddedAt.
	later := append([]FeedCatalogEntry{{GUID: "guid-new", Title: "New", Position: 0}}, entries...)
	fresh, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, later, now.Add(2*time.Hour))
	if err != nil || len(fresh) != 1 || !fresh[0].FirstSeenAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("new arrival = %+v, %v", fresh, err)
	}
	got, err := st.Subscription(ctx, sub.ID)
	if err != nil || got.Title != "Catalogue Feed" {
		t.Fatalf("subscription title = %q, %v; want feed title", got.Title, err)
	}
}

func TestScanImportBindsDownloadToEntryMedia(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(2), now)
	if err != nil {
		t.Fatal(err)
	}
	target := "/media/local/incoming/entry-00.m4a"
	if err := st.SetSubscriptionEntryDownload(ctx, sub.ID, "guid-00", EntryDownloadQueued, target); err != nil {
		t.Fatalf("SetSubscriptionEntryDownload: %v", err)
	}
	media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          "library-local",
		Path:               target,
		Title:              "entry-00",
		Container:          "m4a",
		Codec:              "aac",
		Class:              MediaClassAudio,
		ContentFingerprint: "fp-catalogue-bind-0001",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	if media.ID != created[0].MediaID {
		t.Fatalf("imported media %q, want entry media %q", media.ID, created[0].MediaID)
	}
	if err := st.SetSubscriptionAuthRef(ctx, sub.ID, "feed-auth-ref"); err != nil {
		t.Fatal(err)
	}
	// Playback attaches the stream through these fields (pod/feed-play contract).
	entry, owner, ok, err := st.SubscriptionEntryForMedia(ctx, media.ID)
	if err != nil || !ok || owner.ID != sub.ID || owner.LibraryID != sub.LibraryID || owner.AuthRef != "feed-auth-ref" {
		t.Fatalf("SubscriptionEntryForMedia = %v %v %v", ok, owner.ID, err)
	}
	if entry.GUID != "guid-00" || entry.EnclosureURL != catalogueEntries(1)[0].EnclosureURL {
		t.Fatal("SubscriptionEntryForMedia lost the entry GUID or enclosure")
	}
	if !entry.Downloaded || entry.DownloadState != EntryDownloadDownloaded || entry.Title != "Entry 00" {
		t.Fatalf("bound entry = %+v, want downloaded with feed title", entry)
	}

	// A file at an unrecorded path still mints its own Media.
	other, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/media/local/incoming/other.mp3", Title: "other", Container: "mp3", Codec: "mp3",
		Class: MediaClassAudio, ContentFingerprint: "fp-catalogue-bind-0002",
	})
	if err != nil || other.ID == created[1].MediaID {
		t.Fatalf("unrelated import = %q, %v", other.ID, err)
	}
	if _, _, ok, err := st.SubscriptionEntryForMedia(ctx, other.ID); ok || err != nil {
		t.Fatalf("unrelated media is a feed entry: %v %v", ok, err)
	}
}

func TestSubscriptionCatalogueHashesURLGUIDsAndKeepsStreamIdentity(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := t.Context()
	const guid = "https://cdn.example.com/audio.mp3?signature=test-secret"
	rows := []FeedCatalogEntry{{GUID: guid, EnclosureURL: guid}}
	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, rows, now)
	if err != nil || len(created) != 1 {
		t.Fatalf("upsert: %d entries, %v", len(created), err)
	}
	id := created[0].MediaID
	if id != SubscriptionEntryMediaID(sub.LibraryID, sub.ID, guid) {
		t.Fatal("catalogue changed the stream identity")
	}
	media, err := st.Media(ctx, id, LibraryFilter{AllLibraries: true})
	if err != nil || media.Title != "Untitled" {
		t.Fatalf("untitled Media lookup failed or returned an unsafe title: %v", err)
	}
	ids, err := st.MediaExternalIDs(ctx, id)
	if err != nil || len(ids) != 3 {
		t.Fatalf("external IDs: count=%d err=%v", len(ids), err)
	}
	for _, external := range ids {
		wantPrefix := "urn:beamfall:feed-entry:"
		if external.Scheme == subscriptionFeedOriginScheme {
			wantPrefix = opaqueFeedOriginPrefix
		}
		if strings.Contains(external.Value, "://") || strings.Contains(external.Value, "test-secret") ||
			!strings.Contains(external.Value, wantPrefix) {
			t.Errorf("external-ID scheme %s did not use an opaque value", external.Scheme)
		}
	}
	path := "/media/local/incoming/play.partial"
	registered, _, err := st.RegisterProvisionalMedia(ctx, ProvisionalMedia{
		LibraryID: sub.LibraryID, GUID: SubscriptionEntryStreamKey(sub.ID, guid), Title: media.Title, TeePath: path,
	})
	if err != nil || registered != id {
		t.Fatalf("register = %q, %v, want existing Media", registered, err)
	}
	if err := st.MarkSubscriptionEntrySeen(ctx, sub.ID, guid, path, now); err != nil {
		t.Fatal(err)
	}
	if added, _, err := st.ReconcileSubscriptionSeenEntries(ctx); err != nil || added != 0 {
		t.Fatalf("reconcile added %d IDs, err=%v; expected existing opaque ID", added, err)
	}
	after, err := st.MediaExternalIDs(ctx, id)
	if err != nil || !slices.Equal(after, ids) {
		t.Fatal("registering and reconciling changed the stored external IDs")
	}

	// Simulate a historical file-less item no longer present in the feed.
	legacyGUID := guid + "-old"
	legacy, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, []FeedCatalogEntry{{GUID: legacyGUID}}, now)
	if err != nil || len(legacy) != 1 {
		t.Fatalf("seed legacy Media: %d entries, %v", len(legacy), err)
	}
	legacyID := legacy[0].MediaID
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET title = ? WHERE id = ?`, legacyGUID, legacyID); err != nil {
		t.Fatal(err)
	}
	for _, external := range []MediaExternalID{
		{Scheme: subscriptionFeedGUIDScheme, Value: legacyGUID},
		{Scheme: ProvisionalExternalIDScheme, Value: SubscriptionEntryStreamKey(sub.ID, legacyGUID)},
	} {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)`, legacyID, external.Scheme, external.Value); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.ReconcileSubscriptionSeenEntries(ctx); err != nil {
		t.Fatal(err)
	}
	media, err = st.Media(ctx, legacyID, LibraryFilter{AllLibraries: true})
	after, loadErr := st.MediaExternalIDs(ctx, legacyID)
	if err != nil || loadErr != nil || media.Title != "Untitled" || len(after) != 3 {
		t.Fatalf("legacy row remained unsanitized: media err=%v, IDs=%d err=%v", err, len(after), loadErr)
	}
	for _, external := range after {
		if strings.Contains(external.Value, "test-secret") {
			t.Fatal("legacy URL remained in stored external IDs")
		}
	}
}

func TestRemoveSubscriptionStampsFeedOriginForPreexistingDownloads(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := t.Context()
	entry := FeedCatalogEntry{
		GUID: "preexisting-guid", Title: "Preexisting Download",
		EnclosureURL: "https://feeds.example.com/preexisting.mp3", EnclosureType: "audio/mpeg",
	}
	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, []FeedCatalogEntry{entry}, now)
	if err != nil || len(created) != 1 {
		t.Fatalf("UpsertSubscriptionCatalog = %+v, %v", created, err)
	}
	filePath := sub.Root + "/preexisting.mp3"
	if err := st.MarkSubscriptionEntrySeen(ctx, sub.ID, entry.GUID, filePath, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSubscriptionEntryDownload(ctx, sub.ID, entry.GUID, EntryDownloadDownloaded, filePath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: sub.LibraryID, Path: filePath, Title: entry.Title,
		Container: "mp3", Codec: "mp3", Class: MediaClassAudio,
		ContentFingerprint: "sha256:preexisting-1", SizeBytes: 12, ModTime: now,
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate a download recorded before feed-origin existed.
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM media_external_id WHERE media_id = ? AND scheme = ?`, created[0].MediaID, subscriptionFeedOriginScheme); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RemoveSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("RemoveSubscription: %v", err)
	}
	// Re-following the same feed adopts the retained download.
	sub2, err := st.AddSubscription(ctx, Subscription{LibraryID: sub.LibraryID, FeedURL: sub.FeedURL, Root: sub.Root}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("AddSubscription 2: %v", err)
	}
	created2, err := st.UpsertSubscriptionCatalog(ctx, sub2.ID, []FeedCatalogEntry{entry}, now.Add(time.Minute))
	if err != nil || len(created2) != 1 {
		t.Fatalf("UpsertSubscriptionCatalog 2 = %+v, %v", created2, err)
	}
	if created2[0].MediaID != created[0].MediaID || !created2[0].Downloaded {
		t.Fatalf("re-followed entry = %+v, want adopted MediaID %s", created2[0], created[0].MediaID)
	}
}

func TestUpsertSubscriptionCatalogBindsPreCatalogueDownload(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	path := "/media/local/incoming/old.mp3"
	old, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "old", Container: "mp3", Codec: "mp3", Class: MediaClassAudio,
		ContentFingerprint: "fp-catalogue-legacy-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSubscriptionEntrySeen(ctx, sub.ID, "guid-00", path, now); err != nil {
		t.Fatal(err)
	}
	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(1), now)
	if err != nil || len(created) != 1 {
		t.Fatalf("upsert = %d, %v", len(created), err)
	}
	if created[0].MediaID != old.ID || !created[0].Downloaded || created[0].DownloadPath != path {
		t.Fatalf("legacy entry = %+v, want bound to %q", created[0], old.ID)
	}
}

func TestSubscriptionRefreshWindowAndDueState(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	const minGap = 5 * time.Minute
	if err := st.RecordSubscriptionPollSuccess(ctx, sub, "stale-etag", "stale-date", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	stored, err := st.Subscription(ctx, sub.ID)
	if err != nil || stored.Health.Due(now) {
		t.Fatalf("subscription due before refresh or read failed: %v", err)
	}
	refreshed, err := st.RequestSubscriptionRefresh(ctx, sub.ID, now, minGap)
	if err != nil || !refreshed.Health.Due(now) || refreshed.ETag != "" || refreshed.LastModified != "" {
		t.Fatalf("refresh did not make the feed due for a full fetch: %v", err)
	}
	if _, err := st.RequestSubscriptionRefresh(ctx, sub.ID, now.Add(4*time.Minute), minGap); !errors.Is(err, ErrSubscriptionRefreshRateLimited) {
		t.Fatalf("refresh within window = %v, want ErrSubscriptionRefreshRateLimited", err)
	}
	if _, err := st.RequestSubscriptionRefresh(ctx, sub.ID, now.Add(minGap), minGap); err != nil {
		t.Fatalf("refresh after window: %v", err)
	}
	if _, err := st.RequestSubscriptionRefresh(ctx, "subscription-missing", now, minGap); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Fatalf("missing refresh = %v", err)
	}
}

func TestSubscriptionPollCompletionPreservesNewerRefresh(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(*Store, Subscription, time.Time) error{
		"success": func(st *Store, sub Subscription, now time.Time) error {
			return st.RecordSubscriptionPollSuccess(ctx, sub, "obsolete-etag", "obsolete-date", now, now.Add(time.Hour))
		},
		"failure": func(st *Store, sub Subscription, now time.Time) error {
			return st.RecordSubscriptionPollFailure(ctx, sub, FeedErrorNetwork, now, now.Add(time.Hour))
		},
		"gone": func(st *Store, sub Subscription, now time.Time) error {
			return st.RecordSubscriptionRetired(ctx, sub, now)
		},
		"gone after refresh between snapshot and poll start": func(st *Store, sub Subscription, now time.Time) error {
			return st.RecordSubscriptionRetired(ctx, sub, now.Add(time.Millisecond))
		},
	}
	for name, finish := range cases {
		t.Run(name, func(t *testing.T) {
			st, snapshot, now := catalogueFixture(t)
			if err := st.MarkSubscriptionPolled(ctx, snapshot.ID, "old-etag", "old-date", now.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			// The poll takes its snapshot before the refresh. Both can
			// start in the same millisecond.
			refreshed, err := st.RequestSubscriptionRefresh(ctx, snapshot.ID, now, 5*time.Minute)
			if err != nil || !refreshed.Health.Due(now) {
				t.Fatalf("refresh did not make feed due: %v", err)
			}
			if err := finish(st, snapshot, now); err != nil {
				t.Fatal(err)
			}
			pending, err := st.Subscription(ctx, snapshot.ID)
			if err != nil || !pending.Health.Due(now) || pending.ETag != "" || pending.LastModified != "" {
				t.Fatalf("in-flight poll consumed the newer refresh: due=%v, validators set=%v, err=%v",
					pending.Health.Due(now), pending.ETag != "" || pending.LastModified != "", err)
			}
			if err := st.RecordSubscriptionPollSuccess(ctx, pending, "fresh-etag", "", now, now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			completed, err := st.Subscription(ctx, snapshot.ID)
			if err != nil || completed.Health.Due(now) || completed.ETag != "fresh-etag" {
				t.Fatalf("refreshed poll was not recorded: due=%v, err=%v", completed.Health.Due(now), err)
			}
		})
	}
}

func TestSubscriptionDownloadPolicyRoundTrip(t *testing.T) {
	st, sub, _ := catalogueFixture(t)
	ctx := context.Background()
	policy, err := st.SubscriptionDownloadPolicy(ctx, sub.ID)
	if err != nil || policy.Policy != DownloadPolicyNewOnly || policy.LatestN != DefaultDownloadLatestN {
		t.Fatalf("default policy = %+v, %v", policy, err)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, SubscriptionPolicy{Policy: DownloadPolicyLatest, LatestN: 5}); err != nil {
		t.Fatal(err)
	}
	policy, _ = st.SubscriptionDownloadPolicy(ctx, sub.ID)
	if policy.Policy != DownloadPolicyLatest || policy.LatestN != 5 {
		t.Fatalf("policy = %+v", policy)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, SubscriptionPolicy{Policy: DownloadPolicyStreamOnly}); err != nil {
		t.Fatal(err)
	}
	policy, _ = st.SubscriptionDownloadPolicy(ctx, sub.ID)
	if policy.Policy != DownloadPolicyStreamOnly || policy.LatestN != DefaultDownloadLatestN {
		t.Fatalf("policy = %+v", policy)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, SubscriptionPolicy{Policy: "sometimes"}); err == nil {
		t.Fatal("invalid policy accepted")
	}
}

func TestRecordSubscriptionMoveObservation(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	moved := "https://feeds.example.com/moved.xml?token=hush"
	other := "https://feeds.example.com/other.xml"

	observe := func(url string) bool {
		t.Helper()
		ok, err := st.RecordSubscriptionMoveObservation(ctx, sub.ID, url, now)
		if err != nil {
			t.Fatalf("RecordSubscriptionMoveObservation: %v", err)
		}
		return ok
	}
	feedURL := func() string {
		t.Helper()
		got, err := st.Subscription(ctx, sub.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.FeedURL
	}

	if observe(moved) || feedURL() != sub.FeedURL {
		t.Fatal("one observation rewrote the feed URL")
	}
	if observe(other) || observe(moved) || observe("") || observe(moved) {
		t.Fatal("alternating observations rewrote the feed URL")
	}
	if !observe(moved) || feedURL() != moved {
		t.Fatalf("two consistent observations: feed URL = %q", feedURL())
	}

	// A move onto a URL another Subscription follows keeps the old URL.
	if _, err := st.AddSubscription(ctx, Subscription{LibraryID: "library-local", FeedURL: other, Root: "/media/local/incoming"}, now); err != nil {
		t.Fatal(err)
	}
	first, second := observe(other), observe(other)
	if first || second || feedURL() != moved {
		t.Fatalf("colliding move rewrote the feed URL to %q", feedURL())
	}
}

func TestUpsertSubscriptionCatalogInsertsNewestLast(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	entries := catalogueEntries(5) // guid-00 is the newest
	if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var newest, oldest int64
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rowid FROM media WHERE id = ?`, SubscriptionEntryMediaID(sub.LibraryID, sub.ID, "guid-00")).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rowid FROM media WHERE id = ?`, SubscriptionEntryMediaID(sub.LibraryID, sub.ID, "guid-04")).Scan(&oldest); err != nil {
		t.Fatal(err)
	}
	if newest <= oldest {
		t.Fatalf("newest rowid %d <= oldest rowid %d; recently-added would list oldest first", newest, oldest)
	}
}

func TestRecentlyAddedOrdersFeedMediaByPublicationTime(t *testing.T) {
	st, subA, now := catalogueFixture(t)
	ctx := context.Background()
	subB, err := st.AddSubscription(ctx, Subscription{
		LibraryID: "library-local",
		FeedURL:   "https://feeds.example.com/other.xml",
		Root:      "/media/local/incoming",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	entry := func(guid string, published time.Time) FeedCatalogEntry {
		return FeedCatalogEntry{GUID: guid, Title: guid, PublishedAt: published, DurationSeconds: 60,
			EnclosureURL: "https://cdn.example.com/" + guid + ".mp3", EnclosureType: "audio/mpeg", FeedTitle: "Feed"}
	}
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	// Feed A is ingested first and holds the newest episode; feed B is ingested
	// later but only holds older ones, so rowid order and publication order differ.
	if _, err := st.UpsertSubscriptionCatalog(ctx, subA.ID, []FeedCatalogEntry{entry("a-old", day(2)), entry("a-new", day(20))}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSubscriptionCatalog(ctx, subB.ID, []FeedCatalogEntry{entry("b-mid", day(10)), entry("b-old", day(1))}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	items, err := st.SourceItems(ctx, LibraryFilter{Revealed: true, AllowedIDs: []LibraryID{"library-local"}}, SourceQuery{Kind: "recently-added", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range items {
		got = append(got, item.Title)
	}
	want := []string{"a-new", "b-mid", "a-old", "b-old"}
	// Seeded Media without a subscription entry follows the feed Media.
	if len(got) < len(want) || fmt.Sprint(got[:len(want)]) != fmt.Sprint(want) {
		t.Fatalf("recently-added order = %v, want %v", got, want)
	}
}

func TestOpaqueFeedGUIDLookupUsesIndexAndFindsLegacyURLs(t *testing.T) {
	st, _, _ := catalogueFixture(t)
	ctx := context.Background()
	conn, err := st.catalogW.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	legacyGUIDs := []string{"https://example.test/ep/1", "HTTP://Example.test/ep/2"}
	for i := range 200 {
		id := MediaID(fmt.Sprintf("media-opaque-%03d", i))
		if _, err := conn.ExecContext(ctx, `INSERT INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)`,
			id, subscriptionFeedGUIDScheme, feedGUIDExternalID(fmt.Sprintf("https://example.test/other/%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	for i, guid := range legacyGUIDs {
		if _, err := conn.ExecContext(ctx, `INSERT INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)`,
			fmt.Sprintf("media-legacy-%d", i), subscriptionFeedGUIDScheme, guid); err != nil {
			t.Fatal(err)
		}
		got, err := st.MediaIDsByExternalID(ctx, subscriptionFeedGUIDScheme, feedGUIDExternalID(guid))
		if err != nil || len(got) != 1 || got[0] != MediaID(fmt.Sprintf("media-legacy-%d", i)) {
			t.Fatalf("legacy %q lookup = %v, %v", guid, got, err)
		}
	}
	query, args := legacyFeedLookupQuery(subscriptionFeedGUIDScheme, feedGUIDExternalID(legacyGUIDs[0]))
	rows, err := st.catalogR.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(detail, "SCAN") {
			t.Fatalf("lookup scans the table: %s", detail)
		}
		if strings.HasPrefix(detail, "SEARCH") && !strings.Contains(detail, "scheme=? AND value") {
			t.Fatalf("lookup does not bound value on the (scheme, value) index: %s", detail)
		}
	}
}

func TestSubscriptionSummariesRespectFileStateAndLibrary(t *testing.T) {
	ctx := t.Context()
	st, sub, now := catalogueFixture(t)
	empty, err := st.AddSubscription(ctx, Subscription{
		LibraryID: sub.LibraryID, FeedURL: "https://feeds.example.com/empty", Root: "/media/empty",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateLibrary(ctx, "Other feeds", false, "example-feeds", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSubscription(ctx, Subscription{
		LibraryID: other.ID, FeedURL: "https://feeds.example.com/other", Root: "/media/other",
	}, now); err != nil {
		t.Fatal(err)
	}
	created, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(4), now)
	if err != nil || len(created) != 4 {
		t.Fatalf("seed entries: %d, %v", len(created), err)
	}
	// Two live versions of one item count once. Missing and provisional files do not count.
	for i, row := range []struct {
		entry       int
		missing     any
		provisional bool
	}{
		{0, nil, false}, {0, nil, false}, {1, now.UnixMilli(), false}, {2, nil, true},
	} {
		id := fmt.Sprintf("summary-file-%d", i)
		if _, err := st.catalogW.ExecContext(ctx, `
			INSERT INTO media_file(id,content_fingerprint,media_id,path,version_label,missing_at_ms,provisional)
			VALUES(?,?,?,?,?,?,?)`, id, id, created[row.entry].MediaID, "/media/"+id, id, row.missing, row.provisional); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE subscription SET download_policy = 'latest', download_latest_n = 0 WHERE id = ?`, empty.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET trashed_at_ms = ? WHERE id = ?`, now.UnixMilli(), created[3].MediaID); err != nil {
		t.Fatal(err)
	}
	// Match the existing int64 accumulation, including a carry across the sign bit.
	var wantBytes int64
	for i, length := range []int64{1<<63 - 1, 0, -11, 42} {
		if _, err := st.catalogW.ExecContext(ctx, `UPDATE subscription_entry SET enclosure_length = ? WHERE media_id = ?`, length, created[i].MediaID); err != nil {
			t.Fatal(err)
		}
		if length > 0 {
			wantBytes += length
		}
	}
	got, err := st.SubscriptionSummaries(ctx, sub.LibraryID)
	if err != nil {
		t.Fatal(err)
	}
	want := SubscriptionSummary{Policy: SubscriptionPolicy{Policy: DownloadPolicyNewOnly, LatestN: DefaultDownloadLatestN}, EntryCount: 4, DownloadedCount: 1, CatalogBytes: wantBytes}
	wantEmpty := SubscriptionSummary{Policy: SubscriptionPolicy{Policy: DownloadPolicyLatest, LatestN: DefaultDownloadLatestN}}
	if len(got) != 2 || got[sub.ID] != want || got[empty.ID] != wantEmpty {
		t.Fatalf("summaries = %+v, want %+v and %+v", got, want, wantEmpty)
	}
}

func TestSubscriptionSummariesUseEncryptedPlane(t *testing.T) {
	ctx := t.Context()
	st, media := seededEncryptedMedia(t, "subscription-summaries")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC()
	sub, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(2), now); err != nil {
		t.Fatal(err)
	}
	got, err := st.SubscriptionSummaries(ctx, media.LibraryID)
	if err != nil || len(got) != 1 || got[sub.ID].EntryCount != 2 || got[sub.ID].CatalogBytes != 2000 {
		t.Fatalf("protected counts = %+v, %v", got, err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.SubscriptionSummaries(ctx, media.LibraryID); !errors.Is(err, ErrEncryptedLibraryDBDisabled) || len(got) != 0 {
		t.Fatalf("sealed summaries = %+v, %v", got, err)
	}
}
