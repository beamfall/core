package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// xorEnclosureCipher stands in for libencrypt: its objects never hold the
// plaintext they were given, and it opens only the binding it sealed.
type xorEnclosureCipher struct{}

func xorBytes(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = c ^ 0x5a
	}
	return out
}

func (xorEnclosureCipher) EncryptObject(_ LibraryID, src io.Reader, ciphertextPath, class, objectID string) error {
	plain, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	header := class + "|" + objectID + "\n"
	return os.WriteFile(ciphertextPath, append([]byte(header), xorBytes(plain)...), 0o600)
}

func (xorEnclosureCipher) OpenDecryptReader(_ LibraryID, ciphertextPath, class, objectID string) (io.ReadSeekCloser, error) {
	raw, err := os.ReadFile(ciphertextPath) // #nosec G304 -- test-owned ciphertext path
	if err != nil {
		return nil, err
	}
	header := class + "|" + objectID + "\n"
	if !bytes.HasPrefix(raw, []byte(header)) {
		return nil, errors.New("ciphertext binding mismatch")
	}
	return nopSeekCloser{bytes.NewReader(xorBytes(raw[len(header):]))}, nil
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

const (
	planeFeedURL   = "https://feeds.example.com/private-feed-7c1f.xml"
	planeFeedTitle = "Private Feed Title 7c1f"
	planeGUID      = "guid-private-7c1f"
	planePlaintext = "PLAINTEXT-ENCLOSURE-7c1f"
)

// catalogLeaks counts catalog.db rows that name the private feed.
func catalogLeaks(t *testing.T, st *Store, id SubscriptionID) int {
	t.Helper()
	var n int
	if err := st.catalogR.QueryRowContext(context.Background(), `
		SELECT (SELECT COUNT(*) FROM subscription WHERE id = ? OR feed_url = ? OR title = ?)
		     + (SELECT COUNT(*) FROM subscription_seen_entry WHERE subscription_id = ? OR guid = ?)
		     + (SELECT COUNT(*) FROM subscription_entry WHERE subscription_id = ? OR guid = ?)
		     + (SELECT COUNT(*) FROM server_config WHERE key LIKE '%' || ? || '%')
		     + (SELECT COUNT(*) FROM media_external_id WHERE value = ?)
	`, id, planeFeedURL, planeFeedTitle, id, planeGUID, id, planeGUID, string(id), planeGUID).Scan(&n); err != nil {
		t.Fatalf("catalog leak query: %v", err)
	}
	return n
}

// storePlaneEnclosure downloads one entry through the encrypted path.
func storePlaneEnclosure(t *testing.T, st *Store, id SubscriptionID, guid string, position int, now time.Time) Media {
	t.Helper()
	media, err := st.StoreEncryptedSubscriptionEnclosure(context.Background(), EncryptedEnclosureDownload{
		SubscriptionID: id, GUID: guid, MIMEType: "audio/mpeg", Position: position, Now: now,
		Cipher: xorEnclosureCipher{},
		Download: func(w io.Writer) error {
			_, err := io.WriteString(w, planePlaintext+"-"+guid)
			return err
		},
	})
	if err != nil {
		t.Fatalf("StoreEncryptedSubscriptionEnclosure(%s): %v", guid, err)
	}
	return media
}

// assertNoPlaintextAtRest fails if any file under the data dir holds the
// enclosure plaintext.
func assertNoPlaintextAtRest(t *testing.T, st *Store) {
	t.Helper()
	err := filepath.WalkDir(st.dataDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path) // #nosec G304 G122 -- walks a test-owned data dir
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte(planePlaintext)) {
			t.Errorf("plaintext enclosure at rest in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk data dir: %v", err)
	}
}

// TestEncryptedLibrarySubscriptionLivesOnItsPlane subscribes, polls,
// downloads, retains and unsubscribes an Encrypted Library Subscription and
// proves none of it reaches catalog.db or plaintext at rest (CORE-3811).
func TestEncryptedLibrarySubscriptionLivesOnItsPlane(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "encrypted-subscription")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC().Truncate(time.Millisecond)

	sub, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, now)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	if !sub.Encrypted || !strings.HasPrefix(sub.Root, filepath.Join(st.dataDir, "subscriptions")) {
		t.Fatalf("subscription = %+v, want an encrypted store-managed root", sub)
	}
	if _, created, err := st.GetOrCreateSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, now); err != nil || created {
		t.Fatalf("GetOrCreateSubscription created=%v err=%v, want the plane row", created, err)
	}
	if subs, err := st.Subscriptions(ctx, media.LibraryID); err != nil || len(subs) != 1 || subs[0].ID != sub.ID {
		t.Fatalf("Subscriptions = %+v, %v", subs, err)
	}
	if _, err := st.FillSubscriptionTitle(ctx, sub.ID, planeFeedTitle); err != nil {
		t.Fatalf("FillSubscriptionTitle: %v", err)
	}

	// Poll: the back catalogue and the poll state live on the plane.
	const olderGUID = "guid-older-7c1f"
	entries := []FeedCatalogEntry{
		{GUID: planeGUID, Title: "Newest private episode", EnclosureURL: "https://feeds.example.com/new.mp3", EnclosureType: "audio/mpeg", Position: 0, FeedTitle: planeFeedTitle},
		{GUID: olderGUID, Title: "Older private episode", EnclosureURL: "https://feeds.example.com/old.mp3", EnclosureType: "audio/mpeg", Position: 1, FeedTitle: planeFeedTitle},
	}
	if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, now); err != nil {
		t.Fatalf("UpsertSubscriptionCatalog: %v", err)
	}
	if got, err := st.SubscriptionEntries(ctx, sub.ID); err != nil || len(got) != 2 {
		t.Fatalf("SubscriptionEntries = %d, %v; want 2", len(got), err)
	}
	if err := st.SaveSubscriptionPollState(ctx, sub.ID, SubscriptionPollState{ETag: "etag-7c1f"}, now); err != nil {
		t.Fatalf("SaveSubscriptionPollState: %v", err)
	}
	if state, ok, err := st.SubscriptionPollState(ctx, sub.ID); err != nil || !ok || state.ETag != "etag-7c1f" {
		t.Fatalf("SubscriptionPollState = %+v, %v, %v", state, ok, err)
	}

	// Download: both enclosures are stored as ciphertext on the plane.
	older := storePlaneEnclosure(t, st, sub.ID, olderGUID, 1, now.Add(-time.Hour))
	newer := storePlaneEnclosure(t, st, sub.ID, planeGUID, 0, now)
	if older.LibraryID != media.LibraryID || newer.ID == older.ID {
		t.Fatalf("downloads = %+v / %+v", older, newer)
	}
	entry, owner, ok, err := st.SubscriptionEntryForMedia(ctx, newer.ID)
	if err != nil || !ok || owner.ID != sub.ID || entry.GUID != planeGUID || !owner.Encrypted {
		t.Fatalf("SubscriptionEntryForMedia = %+v, %+v, %v, %v", entry, owner, ok, err)
	}
	assertNoPlaintextAtRest(t, st)
	if n := catalogLeaks(t, st, sub.ID); n != 0 {
		t.Fatalf("catalog rows name the encrypted Subscription: %d", n)
	}
	plane := st.encryptedDBs[media.LibraryID].reader
	planeRows := func() int {
		t.Helper()
		var n int
		if err := plane.QueryRowContext(ctx, `
			SELECT (SELECT COUNT(*) FROM subscription WHERE id = ?)
			     + (SELECT COUNT(*) FROM subscription_seen_entry WHERE subscription_id = ?)
			     + (SELECT COUNT(*) FROM subscription_entry WHERE subscription_id = ?)
			     + (SELECT COUNT(*) FROM subscription_poll_state WHERE subscription_id = ?)
		`, sub.ID, sub.ID, sub.ID, sub.ID).Scan(&n); err != nil {
			t.Fatalf("plane rows: %v", err)
		}
		return n
	}
	if n := planeRows(); n != 1+2+2+1 {
		t.Fatalf("plane rows = %d, want subscription, two receipts, two entries and poll state", n)
	}

	// Retention: keep the newest download, retire the older ciphertext.
	one := 1
	if _, err := st.SetSubscriptionRetention(ctx, sub.ID, RetentionKeepLastN, &one); err != nil {
		t.Fatalf("SetSubscriptionRetention: %v", err)
	}
	retired, skipped, err := st.ApplySubscriptionRetentionPolicies(ctx)
	if err != nil || skipped || retired != 1 {
		t.Fatalf("ApplySubscriptionRetentionPolicies = %d, %v, %v; want one retired", retired, skipped, err)
	}
	objects, err := os.ReadDir(sub.Root)
	if err != nil || len(objects) != 1 || objects[0].Name() != encryptedEnclosureObjectName(planeGUID) {
		t.Fatalf("ciphertext objects after retention = %v, %v; want only the newest", objects, err)
	}
	var missing int
	if err := plane.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_file WHERE media_id = ? AND missing_at_ms IS NOT NULL`, older.ID).Scan(&missing); err != nil || missing != 1 {
		t.Fatalf("retired download file rows = %d, %v", missing, err)
	}

	// Unsubscribe cascades every plane row of the Subscription.
	if _, err := st.RemoveSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("RemoveSubscription: %v", err)
	}
	if n := planeRows(); n != 0 {
		t.Fatalf("plane rows after unsubscribe = %d, want 0", n)
	}
	if n := catalogLeaks(t, st, sub.ID); n != 0 {
		t.Fatalf("catalog rows name the encrypted Subscription: %d", n)
	}
}

// TestSealedEncryptedLibraryRefusesSubscriptions refuses every Subscription
// read and write while the Library's plane is sealed (CORE-3811).
func TestSealedEncryptedLibraryRefusesSubscriptions(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "sealed-subscription")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC()
	sub, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, now)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("SealEncryptedLibraryDB: %v", err)
	}
	if _, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: "https://feeds.example.com/other.xml"}, now); !errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		t.Fatalf("AddSubscription on a sealed Library = %v, want ErrEncryptedLibraryDBDisabled", err)
	}
	if subs, err := st.Subscriptions(ctx, media.LibraryID); !errors.Is(err, ErrEncryptedLibraryDBDisabled) || len(subs) != 0 {
		t.Fatalf("Subscriptions while sealed = %+v, %v; want ErrEncryptedLibraryDBDisabled", subs, err)
	}
	_, readErr := st.Subscription(ctx, sub.ID)
	_, entriesErr := st.SubscriptionEntries(ctx, sub.ID)
	_, policyErr := st.SubscriptionDownloadPolicy(ctx, sub.ID)
	_, titleErr := st.FillSubscriptionTitle(ctx, sub.ID, planeFeedTitle)
	_, upsertErr := st.UpsertSubscriptionCatalog(ctx, sub.ID, []FeedCatalogEntry{{GUID: planeGUID}}, now)
	_, removeErr := st.RemoveSubscription(ctx, sub.ID)
	_, downloadErr := st.StoreEncryptedSubscriptionEnclosure(ctx, EncryptedEnclosureDownload{
		SubscriptionID: sub.ID, GUID: planeGUID, Now: now, Cipher: xorEnclosureCipher{},
		Download: func(w io.Writer) error { _, err := io.WriteString(w, planePlaintext); return err },
	})
	checks := map[string]error{
		"Subscription": readErr, "SubscriptionEntries": entriesErr, "SubscriptionDownloadPolicy": policyErr,
		"FillSubscriptionTitle": titleErr, "UpsertSubscriptionCatalog": upsertErr, "RemoveSubscription": removeErr,
		"StoreEncryptedSubscriptionEnclosure": downloadErr,
		"MarkSubscriptionEntrySeen":           st.MarkSubscriptionEntrySeen(ctx, sub.ID, planeGUID, "/enc/a.mp3", now),
		"SaveSubscriptionPollState":           st.SaveSubscriptionPollState(ctx, sub.ID, SubscriptionPollState{ETag: "e"}, now),
	}
	for name, err := range checks {
		if err == nil {
			t.Errorf("%s succeeded on a sealed Encrypted Library", name)
		}
	}
	if !errors.Is(readErr, ErrSubscriptionNotFound) {
		t.Errorf("Subscription while sealed = %v, want ErrSubscriptionNotFound", readErr)
	}
	assertNoPlaintextAtRest(t, st)
	if n := catalogLeaks(t, st, sub.ID); n != 0 {
		t.Fatalf("catalog rows name the sealed Subscription: %d", n)
	}
}

// TestLegacyEncryptedCatalogSubscriptionIsInvisible keeps a Subscription an
// Encrypted Library left in catalog.db before CORE-3811 unreachable: no read
// or write of it touches the shared catalog.
func TestLegacyEncryptedCatalogSubscriptionIsInvisible(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "legacy-subscription")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC()
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO subscription(id, library_id, feed_url, root, added_at_ms) VALUES ('sub-legacy-enc', ?, 'https://legacy.example.com/f.xml', '/enc/feeds', 1)
	`, media.LibraryID); err != nil {
		t.Fatal(err)
	}
	id := SubscriptionID("sub-legacy-enc")
	_, assocErr := st.AssociateSubscriptionEntryMedia(ctx, id, planeGUID, media.ID, now)
	_, titleErr := st.FillSubscriptionTitle(ctx, id, planeFeedTitle)
	checks := map[string]error{
		"MarkSubscriptionEntrySeen":       st.MarkSubscriptionEntrySeen(ctx, id, planeGUID, "/enc/feeds/a.mp3", now),
		"MarkSubscriptionFeedEntrySeen":   st.MarkSubscriptionFeedEntrySeen(ctx, id, planeGUID, "/enc/feeds/a.mp3", now, 0),
		"AliasSubscriptionEntryGUID":      st.AliasSubscriptionEntryGUID(ctx, id, "guid-a", planeGUID),
		"AssociateSubscriptionEntryMedia": assocErr,
		"FillSubscriptionTitle":           titleErr,
		"PublishSubscriptionEntry": st.PublishSubscriptionEntry(ctx, id, planeGUID, func() (string, error) {
			return "/enc/feeds/a.mp3", nil
		}),
		"RecordItemStateImport": st.RecordItemStateImport(ctx, ItemStateImport{ProfileID: "profile-default", SubscriptionID: id, Source: "opml", ItemGUID: planeGUID, Played: true}, now),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("%s error = %v, want ErrSubscriptionNotFound", name, err)
		}
	}
	var leaked int
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM subscription_seen_entry WHERE subscription_id = ?)
		     + (SELECT COUNT(*) FROM subscription WHERE id = ? AND title <> '')
		     + (SELECT COUNT(*) FROM media_external_id WHERE value = ?)
		     + (SELECT COUNT(*) FROM item_state_import WHERE subscription_id = ?)
	`, id, id, planeGUID, id).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("catalog rows written for the legacy Subscription = %d, %v", leaked, err)
	}
}

// TestEncryptedLibrarySubscriptionCannotBeFollowed keeps an Encrypted Library
// Subscription's ID out of the shared events database: follow rows live
// there, so following one is refused (CORE-3811).
func TestEncryptedLibrarySubscriptionCannotBeFollowed(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "follow-refused")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC()
	sub, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, now)
	if err != nil || !sub.Encrypted {
		t.Fatalf("AddSubscription = %+v, %v; want an encrypted Subscription", sub, err)
	}
	var validation ValidationError
	if err := st.SetFollow(ctx, "profile-default", sub.ID, true, now); !errors.As(err, &validation) {
		t.Fatalf("SetFollow on an encrypted Subscription = %v, want a ValidationError", err)
	}
	if err := st.SetFollow(ctx, "profile-default", sub.ID, false, now); err != nil {
		t.Fatalf("unfollow of an encrypted Subscription = %v, want nil", err)
	}
	if err := st.SetFollowNewEntryRoute(ctx, "profile-default", sub.ID, NewEntryRouteQueueEnd); !errors.Is(err, ErrNotFollowing) {
		t.Fatalf("SetFollowNewEntryRoute = %v, want ErrNotFollowing", err)
	}
	if err := st.SetFollowNotifications(ctx, "profile-default", sub.ID, true); !errors.Is(err, ErrNotFollowing) {
		t.Fatalf("SetFollowNotifications = %v, want ErrNotFollowing", err)
	}
	var rows int
	if err := st.eventsR.QueryRowContext(ctx, `SELECT COUNT(*) FROM follow WHERE subscription_id = ?`, sub.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("follow rows naming the encrypted Subscription = %d, %v; want 0", rows, err)
	}
}

// TestEncryptedLibraryRefollowRebindsEntryMedia unfollows and re-follows an
// Encrypted Library feed: the plane has no trash, so the re-follow must rebind
// the Media the first follow left instead of minting duplicates, and their
// play state must survive (CORE-3045).
func TestEncryptedLibraryRefollowRebindsEntryMedia(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "encrypted-refollow")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC().Truncate(time.Millisecond)
	const olderGUID = "guid-older-7c1f"
	entries := []FeedCatalogEntry{
		{GUID: planeGUID, Title: "Newest private episode", EnclosureURL: "https://feeds.example.com/new.mp3", EnclosureType: "audio/mpeg", Position: 0, FeedTitle: planeFeedTitle},
		{GUID: olderGUID, Title: "Older private episode", EnclosureURL: "https://feeds.example.com/old.mp3", EnclosureType: "audio/mpeg", Position: 1, FeedTitle: planeFeedTitle},
	}
	follow := func(at time.Time) Subscription {
		t.Helper()
		sub, err := st.AddSubscription(ctx, Subscription{LibraryID: media.LibraryID, FeedURL: planeFeedURL}, at)
		if err != nil {
			t.Fatalf("AddSubscription: %v", err)
		}
		if _, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, entries, at); err != nil {
			t.Fatalf("UpsertSubscriptionCatalog: %v", err)
		}
		return sub
	}
	entryMedia := func(id SubscriptionID) map[string]SubscriptionEntry {
		t.Helper()
		got, err := st.SubscriptionEntries(ctx, id)
		if err != nil || len(got) != len(entries) {
			t.Fatalf("SubscriptionEntries = %+v, %v", got, err)
		}
		byGUID := map[string]SubscriptionEntry{}
		for _, entry := range got {
			byGUID[entry.GUID] = entry
		}
		return byGUID
	}
	plane := st.encryptedDBs[media.LibraryID].reader
	mediaPerEpisode := func() map[string]int {
		t.Helper()
		counts := map[string]int{}
		for _, entry := range entries {
			var n int
			if err := plane.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM media_external_id x JOIN media m ON m.id = x.media_id
				WHERE x.scheme = ? AND x.value = ? AND m.trashed_at_ms IS NULL
			`, subscriptionFeedGUIDScheme, feedGUIDExternalID(entry.GUID)).Scan(&n); err != nil {
				t.Fatalf("media per episode: %v", err)
			}
			counts[entry.GUID] = n
		}
		return counts
	}

	first := follow(now)
	downloaded := storePlaneEnclosure(t, st, first.ID, planeGUID, 0, now)
	before := entryMedia(first.ID)
	if before[planeGUID].MediaID != downloaded.ID || !before[planeGUID].Downloaded || before[olderGUID].Downloaded {
		t.Fatalf("first follow entries = %+v, download %s", before, downloaded.ID)
	}
	resume := true
	for _, entry := range before {
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: "profile-default", MediaID: entry.MediaID, PositionSeconds: 300, DurationSeconds: 600, EventTimeMS: timeToMillis(now),
		}, false, ResumePolicy{Class: MediaClassAudio, Override: &resume}); err != nil {
			t.Fatalf("UpsertPlaybackProgress(%s): %v", entry.GUID, err)
		}
		if progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", entry.MediaID); err != nil || !ok || progress.PositionSeconds != 300 {
			t.Fatalf("play state of %s = %+v, %v, %v; want position 300", entry.GUID, progress, ok, err)
		}
	}

	if _, err := st.RemoveSubscription(ctx, first.ID); err != nil {
		t.Fatalf("RemoveSubscription: %v", err)
	}
	second := follow(now.Add(time.Minute))
	if _, err := st.UpsertSubscriptionCatalog(ctx, second.ID, entries, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("second poll: %v", err)
	}

	for guid, n := range mediaPerEpisode() {
		if n != 1 {
			t.Errorf("episode %s has %d Media after re-follow, want 1", guid, n)
		}
	}
	after := entryMedia(second.ID)
	for guid, old := range before {
		got := after[guid]
		if got.MediaID != old.MediaID || got.Downloaded != old.Downloaded {
			t.Errorf("re-follow entry %s = %s downloaded=%v, want the first follow's %s downloaded=%v",
				guid, got.MediaID, got.Downloaded, old.MediaID, old.Downloaded)
		}
		progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", old.MediaID)
		if err != nil || !ok || progress.PositionSeconds != 300 {
			t.Errorf("play state of %s after re-follow = %+v, %v, %v; want position 300", guid, progress, ok, err)
		}
	}
	if got := after[planeGUID]; got.DownloadState != EntryDownloadDownloaded || got.DownloadPath == "" {
		t.Errorf("rebound download = %+v, want it recorded as downloaded", got)
	}
	if n := catalogLeaks(t, st, second.ID); n != 0 {
		t.Fatalf("catalog rows name the encrypted Subscription: %d", n)
	}
}
