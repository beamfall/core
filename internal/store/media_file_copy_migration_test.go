package store

import (
	"context"
	"io/fs"
	"log/slog"
	"path/filepath"
	"testing"
)

// TestMediaFileCopyMigrationKeepsExistingFiles: catalog 0190 and
// encrypted-library 0036 add media_file_copy without touching what is there.
// Every seeded file keeps its row and path, and its streams, fonts and sidecar
// captions stay reachable by fingerprint (CORE-2775).
func TestMediaFileCopyMigrationKeepsExistingFiles(t *testing.T) {
	t.Parallel()
	for _, plane := range []struct {
		name       string
		migrations fs.FS
		ordinal    string
		// The planes name these columns apart.
		streamType, fontColumns, fontValues string
	}{
		{"catalog", catalogMigrations, "0190", "stream_type", "content_fingerprint, filename", "'sha256:b', 'font.ttf'"},
		{"encrypted_library", encryptedLibraryMigrations, "0036", "type", "content_fingerprint, stream_index, filename", "'sha256:b', 1, 'font.ttf'"},
	} {
		t.Run(plane.name, func(t *testing.T) {
			ctx := context.Background()
			dbPath := filepath.Join(t.TempDir(), "catalog.db")
			backupDir := t.TempDir()
			db, err := openSQLite(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			dir := "migrate/" + plane.name
			before := migrationsBefore(t, plane.migrations, dir, plane.ordinal)
			if err := migrate(ctx, slog.Default(), db, dbPath, plane.name, before, dir, backupDir); err != nil {
				t.Fatal(err)
			}
			if plane.name == "catalog" {
				if _, err := db.ExecContext(ctx, `INSERT INTO library(id, title) VALUES ('library-test', 'Test')`); err != nil {
					t.Fatal(err)
				}
			}
			//nolint:gosec // G202: the column lists are fixed per-plane test constants.
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES
				  ('media-a', 'library-test', 'Song', 200, 'mp4', 'aac'),
				  ('media-b', 'library-test', 'Film', 6000, 'mkv', 'h264');
				INSERT INTO media_file(id, content_fingerprint, media_id, path, size_bytes, mtime_ms) VALUES
				  ('sha256:a', 'sha256:a', 'media-a', '/music/Adele/21/song.mp4', 10, 20),
				  ('sha256:b', 'sha256:b', 'media-b', '/films/film.mkv', 30, 40);
				INSERT INTO media_file_stream(content_fingerprint, stream_index, `+plane.streamType+`, codec) VALUES
				  ('sha256:a', 0, 'audio', 'aac'),
				  ('sha256:b', 0, 'video', 'h264'),
				  ('sha256:b', 1, 'subtitle', 'ass');
				INSERT INTO media_file_font_attachment(`+plane.fontColumns+`) VALUES (`+plane.fontValues+`);
				INSERT INTO media_file_sidecar_caption(content_fingerprint, rel_path, format) VALUES ('sha256:b', 'film.en.srt', 'srt');
			`); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, slog.Default(), db, dbPath, plane.name, plane.migrations, dir, backupDir); err != nil {
				t.Fatal(err)
			}

			for fingerprint, want := range map[string]string{
				"sha256:a": "media-a|/music/Adele/21/song.mp4|10|20|1|0|0",
				"sha256:b": "media-b|/films/film.mkv|30|40|2|1|1",
			} {
				var got string
				if err := db.QueryRowContext(ctx, `
					SELECT f.media_id || '|' || f.path || '|' || f.size_bytes || '|' || f.mtime_ms
					  || '|' || (SELECT count(*) FROM media_file_stream s WHERE s.content_fingerprint = f.content_fingerprint)
					  || '|' || (SELECT count(*) FROM media_file_font_attachment a WHERE a.content_fingerprint = f.content_fingerprint)
					  || '|' || (SELECT count(*) FROM media_file_sidecar_caption c WHERE c.content_fingerprint = f.content_fingerprint)
					FROM media_file f WHERE f.content_fingerprint = ? AND f.missing_at_ms IS NULL
				`, fingerprint).Scan(&got); err != nil || got != want {
					t.Fatalf("%s after migration = %q, %v; want %q", fingerprint, got, err, want)
				}
			}

			// A copy hangs off its file's fingerprint, one row per path, and
			// goes with the file.
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms)
				VALUES ('/music/Various Artists/Liked songs/song.mp4', 'sha256:a', 1)
			`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms)
				VALUES ('/music/Various Artists/Liked songs/song.mp4', 'sha256:b', 1)
			`); err == nil {
				t.Fatal("a second copy row at one path was accepted")
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms)
				VALUES ('/elsewhere/song.mp4', 'sha256:unknown', 1)
			`); err == nil {
				t.Fatal("a copy of an unrecorded fingerprint was accepted")
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM media_file WHERE content_fingerprint = 'sha256:a'`); err != nil {
				t.Fatal(err)
			}
			var copies int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM media_file_copy`).Scan(&copies); err != nil || copies != 0 {
				t.Fatalf("copies after their file was dropped = %d, %v", copies, err)
			}
		})
	}
}

// TestMediaFileCopySidecarMigrationKeepsExistingFiles: catalog 0191 and
// encrypted-library 0037 add media_file_copy_sidecar without touching existing
// media_file, media_file_copy or media_file_sidecar_caption rows (CORE-4299).
func TestMediaFileCopySidecarMigrationKeepsExistingFiles(t *testing.T) {
	t.Parallel()
	for _, plane := range []struct {
		name       string
		migrations fs.FS
		ordinal    string
	}{
		{"catalog", catalogMigrations, "0191"},
		{"encrypted_library", encryptedLibraryMigrations, "0037"},
	} {
		t.Run(plane.name, func(t *testing.T) {
			ctx := context.Background()
			dbPath := filepath.Join(t.TempDir(), "catalog.db")
			backupDir := t.TempDir()
			db, err := openSQLite(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			dir := "migrate/" + plane.name
			before := migrationsBefore(t, plane.migrations, dir, plane.ordinal)
			if err := migrate(ctx, slog.Default(), db, dbPath, plane.name, before, dir, backupDir); err != nil {
				t.Fatal(err)
			}
			if plane.name == "catalog" {
				if _, err := db.ExecContext(ctx, `INSERT INTO library(id, title) VALUES ('library-test', 'Test')`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES
				  ('media-a', 'library-test', 'Song', 200, 'mp4', 'aac');
				INSERT INTO media_file(id, content_fingerprint, media_id, path, size_bytes, mtime_ms) VALUES
				  ('sha256:a', 'sha256:a', 'media-a', '/music/A/song.mp4', 10, 20);
				INSERT INTO media_file_sidecar_caption(content_fingerprint, rel_path, format, language) VALUES
				  ('sha256:a', 'song.en.srt', 'srt', 'en');
				INSERT INTO media_file_copy(path, content_fingerprint, size_bytes, mtime_ms, last_seen_at_ms) VALUES
				  ('/music/B/song.mp4', 'sha256:a', 10, 20, 1);
			`); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, slog.Default(), db, dbPath, plane.name, plane.migrations, dir, backupDir); err != nil {
				t.Fatal(err)
			}

			var summary string
			if err := db.QueryRowContext(ctx, `
				SELECT f.path
				  || '|' || (SELECT count(*) FROM media_file_sidecar_caption s WHERE s.content_fingerprint = f.content_fingerprint)
				  || '|' || (SELECT count(*) FROM media_file_copy c WHERE c.content_fingerprint = f.content_fingerprint)
				FROM media_file f WHERE f.content_fingerprint = 'sha256:a' AND f.missing_at_ms IS NULL
			`).Scan(&summary); err != nil || summary != "/music/A/song.mp4|1|1" {
				t.Fatalf("after migration = %q, %v; want %q", summary, err, "/music/A/song.mp4|1|1")
			}

			// A copy sidecar hangs off its copy path, one row per (path, rel_path),
			// and cascades away with the copy row.
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy_sidecar(path, rel_path, format, language)
				VALUES ('/music/B/song.mp4', 'song.fr.srt', 'srt', 'fr')
			`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy_sidecar(path, rel_path, format, language)
				VALUES ('/music/B/song.mp4', 'song.fr.srt', 'srt', 'fr')
			`); err == nil {
				t.Fatal("a duplicate copy sidecar row was accepted")
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO media_file_copy_sidecar(path, rel_path, format, language)
				VALUES ('/music/C/missing.mp4', 'song.de.srt', 'srt', 'de')
			`); err == nil {
				t.Fatal("a sidecar for an unrecorded copy path was accepted")
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM media_file_copy WHERE path = '/music/B/song.mp4'`); err != nil {
				t.Fatal(err)
			}
			var copySidecars int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM media_file_copy_sidecar`).Scan(&copySidecars); err != nil || copySidecars != 0 {
				t.Fatalf("copy sidecars after their copy was dropped = %d, %v", copySidecars, err)
			}
		})
	}
}
