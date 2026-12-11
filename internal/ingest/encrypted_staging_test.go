package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// stagingMarker is a byte run no catalog page or sidecar would contain.
var stagingMarker = []byte("CORE-3811-FEED-PLAINTEXT-7c1e")

// requireNoStagingMarker fails when any regular file under dir holds the
// marker.
func requireNoStagingMarker(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(path) // #nosec G304 G122 -- walks a test-owned dir
		if err == nil && bytes.Contains(raw, stagingMarker) {
			t.Errorf("plaintext feed bytes at rest in %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// remoteItem is a feed item whose enclosure lives at url.
func remoteItem(guid, title, url string) string {
	return fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><enclosure url="%s" type="audio/mpeg"/></item>`, title, guid, url)
}

// TestLibraryTurningEncryptedMidDownloadDiscardsStaging turns a plaintext
// Library Encrypted while one of its Subscription's enclosures is half
// downloaded. The partial is discarded, the download stops, and no plaintext
// byte of the enclosure remains on disk (CORE-3811).
func TestLibraryTurningEncryptedMidDownloadDiscardsStaging(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	root := t.TempDir()
	chunk := bytes.Repeat(stagingMarker, (2<<20)/len(stagingMarker))
	halfSent := make(chan struct{})
	resume := make(chan struct{})
	enclosure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(4*len(chunk)))
		_, _ = w.Write(chunk)
		w.(http.Flusher).Flush()
		close(halfSent)
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		for range 3 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	t.Cleanup(enclosure.Close)
	feeds := newFeedServer(t)
	feeds.setFeed(remoteItem("g1", "One", enclosure.URL+"/one.mp3"))
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{LibraryID: "library-local", FeedURL: feeds.server.URL + "/feed.xml", Root: root}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	polled := make(chan error, 1)
	go func() {
		_, err := poller.pollSubscription(ctx, sub)
		polled <- err
	}()

	<-halfSent
	deadline := time.Now().Add(10 * time.Second)
	for !rootHasPartial(t, root, len(chunk)/2) {
		if time.Now().After(deadline) {
			close(resume)
			t.Fatal("the enclosure never reached its partial file")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		close(resume)
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	close(resume)
	if err := <-polled; err == nil {
		t.Fatal("poll reported success for a download whose Library turned Encrypted")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Errorf("root still holds %s", entry.Name())
	}
	requireNoStagingMarker(t, root)
	requireNoStagingMarker(t, dataDir)
}

// rootHasPartial reports whether root holds a partial download of at least
// size bytes.
func rootHasPartial(t *testing.T, root string, size int) bool {
	t.Helper()
	names, err := listStageArtifacts(root, partialSuffix)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(root, name))
		if err == nil && info.Size() >= int64(size) {
			return true
		}
	}
	return false
}

// TestDownloadFinishingAfterLibraryTurnsEncryptedDiscardsStage lands a
// download that a poll started for a plaintext Library after the Library
// turned Encrypted and the store's discard already ran. The receipt is
// refused, and the staged payload goes with it (CORE-3811).
func TestDownloadFinishingAfterLibraryTurnsEncryptedDiscardsStage(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	feeds := newFeedServer(t)
	feeds.enclosures["one.mp3"] = stagingMarker
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{LibraryID: "library-local", FeedURL: feeds.server.URL + "/feed.xml", Root: root}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	entry := scrape.FeedEntry{GUID: "g1", Title: "One", EnclosureURL: feeds.server.URL + "/files/one.mp3", EnclosureType: "audio/mpeg"}
	_, err = poller.ingestEntry(ctx, sub, entry, "", false, time.Now().UTC(), 0)
	if !errors.Is(err, store.ErrSubscriptionNotFound) {
		t.Fatalf("ingestEntry = %v, want ErrSubscriptionNotFound", err)
	}
	if feeds.hits("one.mp3") != 1 {
		t.Fatalf("enclosure hits = %d, want the download to have run", feeds.hits("one.mp3"))
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Errorf("root still holds %s", entry.Name())
	}
	requireNoStagingMarker(t, root)
}

// TestEncryptedPollDiscardsRootStaging polls a Subscription that moved into
// its Library's encrypted plane when the Library turned Encrypted, keeping
// the Library folder it staged downloads in. Plaintext staging found there
// is removed before the poll fetches anything, and staging the Subscription
// does not own stays (CORE-3811).
func TestEncryptedPollDiscardsRootStaging(t *testing.T) {
	ctx := t.Context()
	feeds := newFeedServer(t)
	dataDir := storetest.MigratedDataDir(t)
	st, err := store.Open(ctx, dataDir, store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const libraryID store.LibraryID = "library-local"
	root := t.TempDir()
	added, err := st.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: feeds.server.URL + "/feed.xml", Root: root}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, passthroughDBCipher{}); err != nil {
		t.Fatal(err)
	}
	sub, err := st.Subscription(ctx, added.ID)
	if err != nil || !sub.Encrypted || sub.Root != root {
		t.Fatalf("Subscription = %+v, %v; want an evacuated encrypted Subscription keeping its root", sub, err)
	}
	owned := []string{
		filepath.Join(root, stageArtifactName(stageKey(sub.ID, "g1"), "one.mp3", partialSuffix)),
		filepath.Join(root, stageArtifactName(stageKey(sub.ID, "g2"), "two.mp3", stagedSuffix)),
	}
	foreign := filepath.Join(root, stageArtifactName(stageKey("subscription-elsewhere", "g1"), "one.mp3", stagedSuffix))
	for _, path := range append(owned, foreign) {
		if err := os.WriteFile(path, stagingMarker, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	feeds.setFeed("")
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetEnclosureCipher(invertingEnclosureCipher{})
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatalf("pollSubscription: %v", err)
	}
	for _, path := range owned {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived an Encrypted poll: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Lstat(foreign); err != nil {
		t.Fatalf("staging another Subscription owns was removed: %v", err)
	}
}
