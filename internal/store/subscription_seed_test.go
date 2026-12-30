package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// TestSubscriptionSeedFolderOutcomes pins CORE-2964's outcome rules: an
// unchanged rerun writes nothing, a pending result never replaces an
// accepted one, and a skipped folder stays skipped.
func TestSubscriptionSeedFolderOutcomes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	lib := LibraryID("library-local")
	now := time.Now().UTC()
	pending := SeedFolder{LibraryID: lib, Folder: "/media/one", State: SeedFolderPending, FileCount: 4, MatchedCount: 2}
	if changed, err := st.RecordSubscriptionSeedFolder(ctx, pending, now); err != nil || !changed {
		t.Fatalf("first record = %v, %v; want written", changed, err)
	}
	if changed, err := st.RecordSubscriptionSeedFolder(ctx, pending, now.Add(time.Hour)); err != nil || changed {
		t.Fatalf("unchanged rerun = %v, %v; want no write", changed, err)
	}
	accepted := pending
	accepted.State, accepted.SubscriptionID = SeedFolderAccepted, "sub-1"
	if changed, err := st.RecordSubscriptionSeedFolder(ctx, accepted, now); err != nil || !changed {
		t.Fatalf("accept = %v, %v; want written", changed, err)
	}
	if changed, err := st.RecordSubscriptionSeedFolder(ctx, pending, now); err != nil || changed {
		t.Fatalf("pending over accepted = %v, %v; want no write", changed, err)
	}
	other := SeedFolder{LibraryID: lib, Folder: "/media/two", State: SeedFolderPending}
	if _, err := st.RecordSubscriptionSeedFolder(ctx, other, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SkipSubscriptionSeedFolder(ctx, lib, "/media/two", now); err != nil {
		t.Fatal(err)
	}
	if err := st.SkipSubscriptionSeedFolder(ctx, lib, "/media/one", now); err == nil {
		t.Fatal("skipping an accepted folder succeeded, want a ValidationError")
	}
	other.MatchedCount = 3
	if changed, err := st.RecordSubscriptionSeedFolder(ctx, other, now); err != nil || changed {
		t.Fatalf("record over skipped = %v, %v; want no write", changed, err)
	}
	rows, err := st.SubscriptionSeedFolders(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].State != SeedFolderAccepted || rows[0].SubscriptionID != "sub-1" ||
		rows[1].State != SeedFolderSkipped || rows[1].MatchedCount != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestSeedFolderFilesRefusesOutsideRootsAndEncrypted keeps the seed listing
// inside the Library's roots and off Encrypted Libraries.
func TestSeedFolderFilesRefusesOutsideRootsAndEncrypted(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	var validation ValidationError
	if _, err := st.SeedFolderFiles(ctx, "library-local", t.TempDir()); !errors.As(err, &validation) {
		t.Fatalf("folder outside roots = %v, want a ValidationError", err)
	}
	if _, err := st.SeedFolderFiles(ctx, "library-local", filepath.Join(root, "show")); err != nil {
		t.Fatalf("folder inside a root = %v", err)
	}

	encrypted, media := seededEncryptedMedia(t, "seed-refused")
	defer func() { _ = encrypted.Close() }()
	if _, err := encrypted.SeedFolderFiles(ctx, media.LibraryID, "/"); !errors.Is(err, ErrEncryptedLibrarySubscription) {
		t.Fatalf("encrypted seed = %v, want ErrEncryptedLibrarySubscription", err)
	}
}
