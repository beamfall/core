package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestTouchMediaFilesLastSeenSkipsMediaAndOutboxWrites(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	lib, err := st.CreateLibrary(ctx, "Movies", false, "video", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	path := filepath.Join(t.TempDir(), "movie.mp4")
	m, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          lib.ID,
		Path:               path,
		Title:              "Movie",
		Container:          "mp4",
		Codec:              "h264",
		ContentFingerprint: "sha256:touch-test-1",
		SizeBytes:          1024,
		ModTime:            time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}

	var eventsBefore int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox`).Scan(&eventsBefore); err != nil {
		t.Fatalf("count outbox before: %v", err)
	}

	later := time.Now().UTC().Add(time.Hour).Truncate(time.Millisecond)
	if err := st.TouchMediaFilesLastSeen(ctx, lib.ID, []string{path}, later); err != nil {
		t.Fatalf("TouchMediaFilesLastSeen: %v", err)
	}

	var gotMS int64
	if err := st.catalogR.QueryRowContext(ctx, `SELECT last_seen_at_ms FROM media_file WHERE media_id = ?`, m.ID).Scan(&gotMS); err != nil {
		t.Fatalf("query last_seen_at_ms: %v", err)
	}
	if gotMS != later.UnixMilli() {
		t.Fatalf("last_seen_at_ms = %d, want %d", gotMS, later.UnixMilli())
	}

	var eventsAfter int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox`).Scan(&eventsAfter); err != nil {
		t.Fatalf("count outbox after: %v", err)
	}
	if eventsAfter != eventsBefore {
		t.Fatalf("activity_outbox grew from %d to %d on TouchMediaFilesLastSeen", eventsBefore, eventsAfter)
	}
}

func TestRecordFieldProvenanceClearsParserOwnedOnSameSource(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	lib, err := st.CreateLibrary(ctx, "Movies", false, "video", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	m, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          lib.ID,
		Path:               filepath.Join(t.TempDir(), "movie.mp4"),
		Title:              "Movie",
		Container:          "mp4",
		Codec:              "h264",
		ContentFingerprint: "sha256:prov-test-1",
		SizeBytes:          1024,
		ModTime:            time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}

	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_field_provenance(media_id, field, source, parser_owned)
		VALUES (?, 'class', ?, ?)
		ON CONFLICT(media_id, field) DO UPDATE SET source = excluded.source, parser_owned = excluded.parser_owned
	`, m.ID, string(MutationSourceScan), parserOwnedStable); err != nil {
		t.Fatalf("seed provenance: %v", err)
	}

	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()
	if err := recordFieldProvenanceTx(ctx, tx, m.ID, "class", MutationSourceScan); err != nil {
		t.Fatalf("recordFieldProvenanceTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	var parserOwned int
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT parser_owned FROM media_field_provenance WHERE media_id = ? AND field = 'class'
	`, m.ID).Scan(&parserOwned); err != nil {
		t.Fatalf("query parser_owned: %v", err)
	}
	// Tag hydration writes with the parser's own source; a later rescan must
	// not treat its value as the parser's to replace.
	if parserOwned != parserOwnedNone {
		t.Fatalf("parser_owned = %d, want %d (cleared on same-source write)", parserOwned, parserOwnedNone)
	}
}

func TestMediaFTSUpdateTriggerSkipsUnchangedTitle(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	var triggerSQL string
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'media_fts_update'
	`).Scan(&triggerSQL); err != nil {
		t.Fatalf("query media_fts_update trigger: %v", err)
	}
	if triggerSQL == "" || !containsFold(triggerSQL, "old.title <> new.title") {
		t.Fatalf("media_fts_update trigger = %q, want WHEN old.title <> new.title", triggerSQL)
	}
}

func containsFold(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexFold(s, sub) >= 0)
}

func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			a, b := s[i+j], sub[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
