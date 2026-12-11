package ingest

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestEncryptedSubscriptionPollWritesOnlyToItsPlane drives a scheduled poll
// job with downloads for an Encrypted Library Subscription and proves its feed
// and Subscription state land only on the Library's plane: the shared
// catalog and events databases and the shared temp directory never hold the
// feed URL, feed or entry title, GUID, Subscription ID or enclosure bytes
// (CORE-3811).
func TestEncryptedSubscriptionPollWritesOnlyToItsPlane(t *testing.T) {
	sharedTemp := t.TempDir()
	t.Setenv("TMPDIR", sharedTemp)
	ctx := t.Context()
	feeds := newFeedServer(t)
	dataDir := storetest.MigratedDataDir(t)
	st, err := store.Open(ctx, dataDir, store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const libraryID store.LibraryID = "library-local"
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, passthroughDBCipher{}); err != nil {
		t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}

	const (
		feedTitle  = "Private Feed Title 9d2e"
		entryTitle = "Private Episode 9d2e"
		guid       = "guid-private-9d2e"
		plaintext  = "PLAINTEXT-ENCLOSURE-9d2e"
	)
	feedURL := feeds.server.URL + "/feed.xml"
	feeds.enclosures["private-9d2e.mp3"] = []byte(plaintext)
	feeds.mu.Lock()
	feeds.feed = `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>` + feedTitle + `</title>` +
		feeds.item(guid, entryTitle, "private-9d2e.mp3") + `</channel></rss>`
	feeds.mu.Unlock()

	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: feedURL}, time.Now().UTC())
	if err != nil || !sub.Encrypted {
		t.Fatalf("AddSubscription = %+v, %v; want an encrypted Subscription", sub, err)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetEnclosureCipher(invertingEnclosureCipher{})
	runPoll(t, st, Handler(poller))

	// The poll reached the plane: the entry is catalogued and downloaded and
	// the feed's validators are kept.
	if feeds.hits("private-9d2e.mp3") != 1 {
		t.Fatalf("enclosure hits = %d, want 1", feeds.hits("private-9d2e.mp3"))
	}
	entries, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil || len(entries) != 1 || entries[0].GUID != guid || !entries[0].Downloaded {
		t.Fatalf("SubscriptionEntries = %+v, %v; want the downloaded private entry", entries, err)
	}
	if state, ok, err := st.SubscriptionPollState(ctx, sub.ID); err != nil || !ok || state.ETag == "" {
		t.Fatalf("SubscriptionPollState = %+v, %v, %v; want the feed's validators on the plane", state, ok, err)
	}

	// Nothing about the feed reaches the shared databases (WAL included).
	private := []string{feedURL, feedTitle, entryTitle, guid, string(sub.ID), plaintext}
	shared, err := filepath.Glob(filepath.Join(dataDir, "db", "catalog.db*"))
	if err != nil {
		t.Fatal(err)
	}
	events, err := filepath.Glob(filepath.Join(dataDir, "db", "events.db*"))
	if err != nil {
		t.Fatal(err)
	}
	shared = append(shared, events...)
	if len(shared) < 2 {
		t.Fatalf("shared database files = %v, want catalog.db and events.db", shared)
	}
	for _, path := range shared {
		assertFileOmits(t, path, private)
	}
	// The shared temp directory holds nothing private, and no file in the
	// data dir holds the enclosure plaintext.
	walkFiles(t, sharedTemp, func(path string) { assertFileOmits(t, path, private) })
	walkFiles(t, dataDir, func(path string) { assertFileOmits(t, path, []string{plaintext}) })
}

// walkFiles calls visit for every regular file under root.
func walkFiles(t *testing.T, root string, visit func(string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		visit(path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

// assertFileOmits fails for each value the file at path contains.
func assertFileOmits(t *testing.T, path string, values []string) {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- test-owned file
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, value := range values {
		if strings.TrimSpace(value) != "" && bytes.Contains(raw, []byte(value)) {
			t.Errorf("%s holds Encrypted Library value %q", path, value)
		}
	}
}
