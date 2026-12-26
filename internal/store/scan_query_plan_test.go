package store

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

// fileOrMediaScan matches a plan step that reads all of media or media_file, or
// all of one Library's Media.
var fileOrMediaScan = regexp.MustCompile(`SCAN |library_id=`)

// openWithEncryptedLibrary opens a store whose seeded Library is encrypted and
// unsealed, and returns that Library's plane.
func openWithEncryptedLibrary(t *testing.T) (*Store, catalogPlane) {
	t.Helper()
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const libraryID LibraryID = "library-local"
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	plane, err := st.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	if !plane.encrypted {
		t.Fatal("the seeded Library's plane is not encrypted")
	}
	return st, plane
}

// TestPerFileScanQueriesNeverListTheLibrary: a scan runs each of these for
// every file, so one that lists the Library's Media makes the whole scan
// quadratic in Library size.
func TestPerFileScanQueriesNeverListTheLibrary(t *testing.T) {
	ctx := context.Background()
	st, encrypted := openWithEncryptedLibrary(t)
	queries := map[string]struct {
		sql  string
		want string
	}{
		"identity":     {recordMediaFileIdentitySQL, "SEARCH media_file USING INDEX sqlite_autoindex_media_file_"},
		"missing":      {markMediaFileMissingSQL, "SEARCH media_file USING INDEX media_file_available_path_uq (path=?)"},
		"relink":       {relinkMovedMediaFileSQL, "SEARCH media_file USING INDEX sqlite_autoindex_media_file_"},
		"copy sidecar": {deletePathCopySidecarsSQL, "SEARCH c USING"},
		"copy":         {deletePathCopySQL, "SEARCH media_file_copy USING"},
		"promotion":    {mediaFileCopyPromotionSQL("f.path = ?"), "SEARCH f USING INDEX media_file_available_path_uq (path=?)"},
		"keep":         {keepMediaFilesPresentSQL, "SEARCH media_file USING INDEX media_file_available_path_uq (path>? AND path<?)"},
		"keep copies":  {keepMediaFileCopiesPresentSQL, "SEARCH media_file_copy USING INDEX sqlite_autoindex_media_file_copy_1 (path>? AND path<?)"},
		"backfill":     {mediaFileBackfillSQL, "SEARCH f USING INDEX media_file_available_path_uq (path=?)"},
		"hydration":    {mediaLacksFieldSQL, "SEARCH m USING INDEX sqlite_autoindex_media_1 (id=?)"},
		"reservations": {missingLegacyVersionFingerprintsSQL, "SEARCH f USING INDEX sqlite_autoindex_media_file_"},
	}
	for name, plane := range map[string]catalogPlane{"catalog": {reader: st.catalogR}, "encrypted": encrypted} {
		for query, tc := range queries {
			t.Run(name+"/"+query, func(t *testing.T) {
				args := make([]any, strings.Count(tc.sql, "?"))
				for i := range args {
					args[i] = "x"
				}
				rows, err := plane.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+tc.sql, args...)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var steps []string
				for rows.Next() {
					var id, parent, unused int
					var detail string
					if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					steps = append(steps, detail)
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				plan := strings.Join(steps, "; ")
				if !strings.Contains(plan, tc.want) || fileOrMediaScan.MatchString(plan) {
					t.Errorf("plan = %q, want %q and no Library-wide step", plan, tc.want)
				}
			})
		}
	}
}
