package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestRegroupTombstoneRefusesRestoreAndUndo (CORE-4249): a Media a Part
// regroup leaves empty goes to Trash journaled as a regroup tombstone. Restore
// refuses it while its file plays on the survivor, the regroup batch cannot be
// undone, and once a later scan gives the tombstone a live file again the
// guard lets it go.
func TestRegroupTombstoneRefusesRestoreAndUndo(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	lib, err := st.CreateLibrary(ctx, "Audio Parts", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{lib.ID}}
	file := func(path, fingerprint string) ImportMediaFile {
		return ImportMediaFile{
			LibraryID: lib.ID, Path: path, Title: "Book", Container: "mp3", Codec: "mp3",
			Class: MediaClassAudio, ContentFingerprint: fingerprint, DurationSecondsHint: 60,
		}
	}
	disc1 := file("/audio/Book/CD1/01.mp3", strings.Repeat("a", 64))
	disc2 := file("/audio/Book/CD2/01.mp3", strings.Repeat("b", 64))
	first, _, err := st.ImportMediaFileParts(ctx, []ImportMediaFilePart{{File: disc1, SourceOrdinal: 1}})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := st.ImportMediaFileParts(ctx, []ImportMediaFilePart{{File: disc2, SourceOrdinal: 1}})
	if err != nil {
		t.Fatal(err)
	}
	folded, _, err := st.ImportMediaFileParts(ctx, []ImportMediaFilePart{{File: disc1, SourceOrdinal: 1}, {File: disc2, SourceOrdinal: 2}})
	if err != nil || folded.ID != first.ID {
		t.Fatalf("fold = %q, %v; want %q", folded.ID, err, first.ID)
	}

	var trashedAt sql.NullInt64
	if err := st.catalogR.QueryRowContext(ctx, `SELECT trashed_at_ms FROM media WHERE id = ?`, second.ID).Scan(&trashedAt); err != nil || !trashedAt.Valid {
		t.Fatalf("emptied Media trashed_at = %v, %v; want trashed", trashedAt, err)
	}
	if err := st.RestoreMedia(ctx, second.ID, filter); !errors.Is(err, ErrRestoreMergedVersion) {
		t.Fatalf("restore regroup tombstone = %v, want ErrRestoreMergedVersion", err)
	}
	var batchID string
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT b.id FROM op_batch b JOIN op_batch_item i ON i.batch_id = b.id
		WHERE b.kind = ? AND i.media_id = ?`, opKindRegroupParts, second.ID).Scan(&batchID); err != nil {
		t.Fatalf("regroup journal: %v", err)
	}
	var invalid ValidationError
	if _, err := st.UndoBatch(ctx, batchID, filter, time.Now()); !errors.As(err, &invalid) {
		t.Fatalf("undo regroup batch = %v, want a ValidationError", err)
	}

	// A file landing on the tombstone again (a later split) makes it restorable.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET media_id = ?, part_ordinal = 0 WHERE content_fingerprint = ?`, second.ID, disc2.ContentFingerprint); err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreMedia(ctx, second.ID, filter); err != nil {
		t.Fatalf("restore after the file returned = %v, want nil", err)
	}
}
