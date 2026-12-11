package ingest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// passthroughDBCipher leaves the test plane's database file as it is.
type passthroughDBCipher struct{}

func (passthroughDBCipher) UnsealDBFile(context.Context, store.LibraryID, string, string) error {
	return nil
}

func (passthroughDBCipher) SealDBFile(context.Context, store.LibraryID, string, string) error {
	return nil
}

// invertingEnclosureCipher stands in for libencrypt: its objects never hold
// the plaintext they were given.
type invertingEnclosureCipher struct{}

func invert(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = ^c
	}
	return out
}

func (invertingEnclosureCipher) EncryptObject(_ store.LibraryID, src io.Reader, ciphertextPath, _, _ string) error {
	plain, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	return os.WriteFile(ciphertextPath, invert(plain), 0o600)
}

func (invertingEnclosureCipher) OpenDecryptReader(_ store.LibraryID, ciphertextPath, _, _ string) (io.ReadSeekCloser, error) {
	raw, err := os.ReadFile(ciphertextPath) // #nosec G304 -- test-owned ciphertext path
	if err != nil {
		return nil, err
	}
	return readSeekNopCloser{bytes.NewReader(invert(raw))}, nil
}

type readSeekNopCloser struct{ *bytes.Reader }

func (readSeekNopCloser) Close() error { return nil }

// TestEncryptedSubscriptionPollDownloadsCiphertext polls an unsealed Encrypted
// Library's Subscription end to end: the enclosure is fetched once and kept
// only as ciphertext on the Library's plane (CORE-3811).
func TestEncryptedSubscriptionPollDownloadsCiphertext(t *testing.T) {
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
	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: feeds.server.URL + "/feed.xml"}, time.Now().UTC())
	if err != nil || !sub.Encrypted {
		t.Fatalf("AddSubscription = %+v, %v; want an encrypted Subscription", sub, err)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		t.Fatal(err)
	}
	const plaintext = "PLAINTEXT-ENCLOSURE-3811"
	feeds.enclosures["one.mp3"] = []byte(plaintext)
	feeds.setFeed(feeds.item("g1", "One", "one.mp3"))
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetEnclosureCipher(invertingEnclosureCipher{})
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatalf("pollSubscription: %v", err)
	}
	if feeds.hits("one.mp3") != 1 {
		t.Fatalf("enclosure hits = %d, want 1", feeds.hits("one.mp3"))
	}
	entries, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil || len(entries) != 1 || !entries[0].Downloaded {
		t.Fatalf("SubscriptionEntries = %+v, %v; want one downloaded entry", entries, err)
	}
	err = filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path) // #nosec G304 G122 -- walks a test-owned data dir
		if err == nil && bytes.Contains(raw, []byte(plaintext)) {
			t.Errorf("plaintext enclosure at rest in %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// A second poll downloads nothing again.
	if _, err := poller.pollSubscription(ctx, sub); err != nil || feeds.hits("one.mp3") != 1 {
		t.Fatalf("second poll = %v, enclosure hits %d", err, feeds.hits("one.mp3"))
	}
}

// TestEncryptedSubscriptionIDStaysOutOfPollCheckpoint proves the poll walk
// over Encrypted Library Subscriptions advances without ever writing their
// IDs into the shared job checkpoint (CORE-3811).
func TestEncryptedSubscriptionIDStaysOutOfPollCheckpoint(t *testing.T) {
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
	feeds.setFeed(feeds.item("g1", "One", "one.mp3"))
	var ids []store.SubscriptionID
	for _, suffix := range []string{"?a", "?b"} {
		sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: feeds.server.URL + "/feed.xml" + suffix}, time.Now().UTC())
		if err != nil || !sub.Encrypted {
			t.Fatalf("AddSubscription = %+v, %v; want an encrypted Subscription", sub, err)
		}
		ids = append(ids, sub.ID)
	}
	if _, err := st.RequestAllSubscriptionsRefresh(ctx, store.LibraryFilter{AllLibraries: true}, time.Now().UTC(), 0); err != nil {
		t.Fatal(err)
	}
	handler := Handler(NewPoller(st, scrape.New(scrape.WithInsecureLoopback())))
	newJob, err := NewPollJob(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.EnqueueJob(ctx, newJob)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.ClaimNextJob(ctx, "test-worker", nil, time.Now().UTC())
	if err != nil || job.ID != created.ID {
		t.Fatalf("ClaimNextJob = %s, %v; want the poll job %s", job.ID, err, created.ID)
	}
	for i := 0; ; i++ {
		if i > 10 {
			t.Fatal("poll walk did not finish after 10 claims")
		}
		result, err := handler(ctx, job)
		for _, id := range ids {
			if bytes.Contains(result.Checkpoint, []byte(id)) {
				t.Fatalf("checkpoint %s carries encrypted Subscription ID %s", result.Checkpoint, id)
			}
		}
		if !errors.Is(err, jobs.ErrYielded) {
			if err != nil {
				t.Fatalf("poll handler: %v", err)
			}
			break
		}
		job.Checkpoint = result.Checkpoint
	}
	feeds.mu.Lock()
	hits := feeds.feedHits
	feeds.mu.Unlock()
	if hits != len(ids) {
		t.Fatalf("feed hits = %d, want each encrypted Subscription polled once (%d)", hits, len(ids))
	}
}

// TestEncryptedSubscriptionNotModifiedSkipsSharedContainer re-polls an
// Encrypted Library's unchanged feed: the 304 path never asks the shared
// container publisher about the Subscription, so its validators survive and
// nothing names it outside the plane (CORE-3811).
func TestEncryptedSubscriptionNotModifiedSkipsSharedContainer(t *testing.T) {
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
	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: feeds.server.URL + "/feed.xml"}, time.Now().UTC())
	if err != nil || !sub.Encrypted {
		t.Fatalf("AddSubscription = %+v, %v; want an encrypted Subscription", sub, err)
	}
	feeds.setFeed(feeds.item("g1", "One", "one.mp3"))
	publisher := &fakeContainerPublisher{missing: true}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetContainerPublisher(publisher)
	for range 2 {
		if _, err := poller.pollSubscription(ctx, reloadSubscription(t, st, sub.ID)); err != nil {
			t.Fatalf("pollSubscription: %v", err)
		}
	}
	if publisher.missingCalls != 0 || publisher.publishCalls != 0 {
		t.Fatalf("shared container publisher saw the encrypted Subscription: %+v", publisher)
	}
	if got := reloadSubscription(t, st, sub.ID).ETag; got == "" {
		t.Fatal("304 poll dropped the encrypted Subscription's validators")
	}
}
