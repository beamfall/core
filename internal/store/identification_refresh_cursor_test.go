package store

import (
	"context"
	"errors"
	"testing"
)

// CORE-0706: a Library-wide job's Media-ID cursor for an Encrypted Library
// lives on that Library's plane and is unreadable once the plane is sealed.
func TestLibraryJobCursorLivesOnEncryptedPlane(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "encrypted-refresh-cursor")
	defer st.Close()
	libraryID := media.LibraryID

	cursor, private, err := st.LibraryJobCursor(ctx, libraryID, "job-refresh")
	if err != nil || !private || cursor != "" {
		t.Fatalf("LibraryJobCursor = %q, %v, %v; want empty private cursor", cursor, private, err)
	}
	if err := st.SetLibraryJobCursor(ctx, libraryID, "job-refresh", media.ID); err != nil {
		t.Fatalf("SetLibraryJobCursor: %v", err)
	}
	if cursor, _, err := st.LibraryJobCursor(ctx, libraryID, "job-refresh"); err != nil || cursor != media.ID {
		t.Fatalf("LibraryJobCursor = %q, %v; want %q", cursor, err, media.ID)
	}
	if cursor, _, _ := st.LibraryJobCursor(ctx, libraryID, "job-other"); cursor != "" {
		t.Fatalf("another job's cursor = %q", cursor)
	}
	var onPlane string
	plane := st.encryptedDBs[libraryID].reader
	if err := plane.QueryRowContext(ctx, `SELECT value FROM encrypted_library_metadata WHERE key = ?`,
		libraryJobCursorKeyPrefix+"job-refresh").Scan(&onPlane); err != nil || onPlane != string(media.ID) {
		t.Fatalf("plane cursor row = %q, %v", onPlane, err)
	}
	if err := st.SetLibraryJobCursor(ctx, libraryID, "job-refresh", ""); err != nil {
		t.Fatalf("clear SetLibraryJobCursor: %v", err)
	}
	if cursor, _, err := st.LibraryJobCursor(ctx, libraryID, "job-refresh"); err != nil || cursor != "" {
		t.Fatalf("cleared cursor = %q, %v", cursor, err)
	}

	if err := st.SealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("SealEncryptedLibraryDB: %v", err)
	}
	if _, _, err := st.LibraryJobCursor(ctx, libraryID, "job-refresh"); !errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		t.Fatalf("sealed LibraryJobCursor = %v, want ErrEncryptedLibraryDBDisabled", err)
	}
	if err := st.SetLibraryJobCursor(ctx, libraryID, "job-refresh", media.ID); !errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		t.Fatalf("sealed SetLibraryJobCursor = %v, want ErrEncryptedLibraryDBDisabled", err)
	}
}

// A plaintext Library has no private plane: its jobs keep their cursor in
// the checkpoint, and a plane cursor write is refused.
func TestLibraryJobCursorPlaintextLibraryIsShared(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	cursor, private, err := st.LibraryJobCursor(ctx, "library-local", "job-refresh")
	if err != nil || private || cursor != "" {
		t.Fatalf("LibraryJobCursor = %q, %v, %v; want shared", cursor, private, err)
	}
	if err := st.SetLibraryJobCursor(ctx, "library-local", "job-refresh", "media-a"); !errors.Is(err, ErrLibraryJobCursorShared) {
		t.Fatalf("SetLibraryJobCursor = %v, want ErrLibraryJobCursorShared", err)
	}
	if _, _, err := st.LibraryJobCursor(ctx, "", "job-refresh"); err == nil {
		t.Fatal("LibraryJobCursor without a Library succeeded")
	}
}
