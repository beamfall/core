package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestEncryptingLibraryDiscardsSubscriptionStaging stages plaintext feed
// downloads in a plaintext Library's Subscription root, turns the Library
// Encrypted and requires every one of them gone, while staging the Library's
// Subscriptions do not own stays (CORE-3811). The sweep then removes staging a
// download finished after the change.
func TestEncryptingLibraryDiscardsSubscriptionStaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	root := t.TempDir()
	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: "library-local", FeedURL: "https://feeds.example.test/show.xml", Root: root}, time.Now().UTC())
	if err != nil || sub.Encrypted {
		t.Fatalf("AddSubscription = %+v, %v; want a plaintext Subscription", sub, err)
	}
	stage := func(id store.SubscriptionID, guid, suffix string) string {
		t.Helper()
		path := filepath.Join(root, store.SubscriptionStageName(store.SubscriptionStageKey(id, guid), "episode.mp3", suffix))
		if err := os.WriteFile(path, plaintextMarker, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	owned := []string{
		stage(sub.ID, "g1", store.SubscriptionStagePartialSuffix),
		stage(sub.ID, "g2", store.SubscriptionStageSuffix),
	}
	foreign := stage("subscription-elsewhere", "g1", store.SubscriptionStageSuffix)
	if !dirHoldsMarker(t, root) {
		t.Fatal("precondition: staged downloads should be plaintext")
	}

	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	for _, path := range owned {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived the Library turning Encrypted: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Lstat(foreign); err != nil {
		t.Fatalf("staging another Subscription owns was removed: %v", err)
	}

	// A download that finished after the change stages again; the sweep
	// removes it.
	late := stage(sub.ID, "g3", store.SubscriptionStageSuffix)
	if err := st.SweepEncryptedLibrarySubscriptionStaging(ctx); err != nil {
		t.Fatalf("SweepEncryptedLibrarySubscriptionStaging: %v", err)
	}
	if _, err := os.Lstat(late); !os.IsNotExist(err) {
		t.Fatalf("sweep left late staging: %v", err)
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	if dirHoldsMarker(t, root) {
		t.Fatal("plaintext feed staging remains for an Encrypted Library")
	}
}

// TestSweepKeepsPlaintextLibrarySubscriptionStaging proves the sweep leaves a
// plaintext Library's staging for its poller to resume.
func TestSweepKeepsPlaintextLibrarySubscriptionStaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.OpenAt(t, storetest.MigratedDataDir(t))
	root := t.TempDir()
	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: "library-local", FeedURL: "https://feeds.example.test/show.xml", Root: root}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, store.SubscriptionStageName(store.SubscriptionStageKey(sub.ID, "g1"), "episode.mp3", store.SubscriptionStageSuffix))
	if err := os.WriteFile(path, plaintextMarker, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SweepEncryptedLibrarySubscriptionStaging(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("sweep removed a plaintext Library's staging: %v", err)
	}
}
