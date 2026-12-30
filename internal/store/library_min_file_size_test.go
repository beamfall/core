package store

import (
	"context"
	"testing"
)

// CORE-0619: the minimum file size defaults to 0 (no minimum) and round-trips
// through SetLibraryMinFileSize, the Libraries load and LibraryMinFileSize.
func TestLibraryMinFileSizeRoundTrips(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer st.Close()
	lib, err := st.CreateLibrary(ctx, "Films", false, "", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	if lib.MinFileSize != 0 {
		t.Fatalf("new Library MinFileSize = %d, want 0", lib.MinFileSize)
	}
	if err := st.SetLibraryMinFileSize(ctx, lib.ID, 4096); err != nil {
		t.Fatalf("SetLibraryMinFileSize: %v", err)
	}
	if got, err := st.LibraryMinFileSize(ctx, lib.ID); err != nil || got != 4096 {
		t.Fatalf("LibraryMinFileSize = %d, %v; want 4096", got, err)
	}
	libraries, err := st.Libraries(ctx, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatalf("Libraries: %v", err)
	}
	for _, l := range libraries {
		want := int64(0)
		if l.ID == lib.ID {
			want = 4096
		}
		if l.MinFileSize != want {
			t.Fatalf("library %q MinFileSize = %d, want %d", l.ID, l.MinFileSize, want)
		}
	}
	if err := st.SetLibraryMinFileSize(ctx, lib.ID, -1); err == nil {
		t.Fatal("negative minimum accepted")
	}
	if err := st.SetLibraryMinFileSize(ctx, "missing", 1); err == nil {
		t.Fatal("unknown library accepted")
	}
}
