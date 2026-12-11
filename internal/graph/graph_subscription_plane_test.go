package graph

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

// TestEncryptedLibrarySubscriptionsThroughGraph subscribes, lists and
// unsubscribes an unsealed Encrypted Library's feed through the graph, then
// proves a sealed plane refuses the list (CORE-3811).
func TestEncryptedLibrarySubscriptionsThroughGraph(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir(), store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	handler := newTestHandlerWithStore(st)
	mgr := libencrypt.NewManagerWithParams(newMemSecretStore(), libencrypt.TestArgon2Params)
	handler.SetLibEncrypt(mgr)
	libraryID := newEncryptedLibrary(t, st)
	if _, err := mgr.Provision(libraryID, libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, store.LibraryID(libraryID), handler.libEncryptDBCipher()); err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"library": libraryID}
	var added SubscriptionInfo
	execGraph(t, handler, authorizeManager,
		`mutation Add($library: String!) { addSubscription(libraryID: $library, feedURL: "https://feeds.example.com/private") { id libraryID } }`,
		vars, "addSubscription", &added)
	if added.ID == "" || added.LibraryID != libraryID {
		t.Fatalf("addSubscription = %+v", added)
	}
	var listed []SubscriptionInfo
	list := `query List($library: String!) { subscriptions(libraryID: $library) { id } }`
	execGraph(t, handler, authorizeManager, list, vars, "subscriptions", &listed)
	if len(listed) != 1 || listed[0].ID != added.ID {
		t.Fatalf("subscriptions = %+v, want [%s]", listed, added.ID)
	}
	var shared []SubscriptionInfo
	execGraph(t, handler, authorizeManager, `query { subscriptions(libraryID: "library-local") { id } }`, nil, "subscriptions", &shared)
	for _, sub := range shared {
		if sub.ID == added.ID {
			t.Fatalf("encrypted Subscription listed under the shared Library: %+v", shared)
		}
	}
	follow := postGraphJSON(t, handler, authorizeManager,
		`mutation Follow($id: String!) { setFollow(subscriptionID: $id, on: true) { id followed } }`,
		map[string]any{"id": added.ID})
	if len(follow.Errors) == 0 || follow.Errors[0].Message != "subscriptions in an encrypted library cannot be followed" {
		t.Fatalf("setFollow on an encrypted Subscription = %+v, want a refusal", follow.Errors)
	}
	var removed SubscriptionInfo
	execGraph(t, handler, authorizeManager,
		`mutation Remove($id: String!) { removeSubscription(id: $id) { id } }`,
		map[string]any{"id": added.ID}, "removeSubscription", &removed)
	if _, err := st.Subscription(ctx, store.SubscriptionID(added.ID)); !errors.Is(err, store.ErrSubscriptionNotFound) {
		t.Fatalf("Subscription after removeSubscription = %v, want ErrSubscriptionNotFound", err)
	}

	execGraph(t, handler, authorizeManager,
		`mutation Add($library: String!) { addSubscription(libraryID: $library, feedURL: "https://feeds.example.com/private") { id } }`,
		vars, "addSubscription", &added)
	if err := st.SealEncryptedLibraryDB(ctx, store.LibraryID(libraryID), handler.libEncryptDBCipher()); err != nil {
		t.Fatal(err)
	}
	if resp := postGraphJSON(t, handler, authorizeManager, list, vars); len(resp.Errors) == 0 {
		t.Fatal("subscriptions of a sealed plane succeeded, want a refusal")
	}
}

// TestEncryptedLibrarySubscriptionActivityOmitsItsID changes an Encrypted
// Library Subscription's retention and download policy through the graph and
// proves both mutations are audited against the Library alone: the shared
// events DB never holds the Subscription ID (CORE-3811).
func TestEncryptedLibrarySubscriptionActivityOmitsItsID(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	st, err := store.Open(ctx, dataDir, store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	handler := newTestHandlerWithStore(st)
	mgr := libencrypt.NewManagerWithParams(newMemSecretStore(), libencrypt.TestArgon2Params)
	handler.SetLibEncrypt(mgr)
	libraryID := newEncryptedLibrary(t, st)
	if _, err := mgr.Provision(libraryID, libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, store.LibraryID(libraryID), handler.libEncryptDBCipher()); err != nil {
		t.Fatal(err)
	}
	var added SubscriptionInfo
	execGraph(t, handler, authorizeManager,
		`mutation Add($library: String!) { addSubscription(libraryID: $library, feedURL: "https://feeds.example.com/private") { id } }`,
		map[string]any{"library": libraryID}, "addSubscription", &added)
	var updated SubscriptionInfo
	execGraph(t, handler, authorizeManager,
		`mutation Retention($id: String!) { setSubscriptionRetention(id: $id, kind: "keep-last-n", n: 2) { id } }`,
		map[string]any{"id": added.ID}, "setSubscriptionRetention", &updated)
	execGraph(t, handler, authorizeManager,
		`mutation Policy($id: String!) { setSubscriptionDownloadPolicy(id: $id, downloadPolicy: "new-only") { id } }`,
		map[string]any{"id": added.ID}, "setSubscriptionDownloadPolicy", &updated)

	entries, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true, Revealed: true}, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	audited := map[string]bool{}
	for _, entry := range entries {
		if entry.TargetType == "subscription" && entry.LibraryID == store.LibraryID(libraryID) {
			audited[entry.Action] = true
		}
	}
	if !audited[store.ActivitySubscriptionRetention] || !audited[activitySubscriptionDownloadPolicy] {
		t.Fatalf("activity entries = %+v, want retention and download-policy entries for the Library", entries)
	}
	events, err := filepath.Glob(filepath.Join(dataDir, "db", "events.db*"))
	if err != nil || len(events) == 0 {
		t.Fatalf("events DB files = %v, %v", events, err)
	}
	for _, path := range events {
		raw, err := os.ReadFile(path) // #nosec G304 -- test-owned file
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(added.ID)) {
			t.Errorf("%s holds the Encrypted Library Subscription ID %q", path, added.ID)
		}
	}
}
