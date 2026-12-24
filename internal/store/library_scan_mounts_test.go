package store

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"
)

func TestLibraryScanMounts(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, st *Store, id LibraryID) {
		t.Helper()
		if got, err := st.LibraryScanMounts(ctx, id); err != nil || !got.Since.IsZero() || len(got.Mounts) != 0 {
			t.Fatalf("before any scan = %+v, %v; want none", got, err)
		}
		first := time.UnixMilli(1_000).UTC()
		if got, err := st.UpdateLibraryScanMounts(ctx, id, first, func(map[string]string) {}); err != nil || !got.Since.Equal(first) {
			t.Fatalf("first update = %+v, %v; want since %v", got, err, first)
		}
		for mount, filesystem := range map[string]string{"/media/nas": "6969", "/media/usb": "ef53:0a"} {
			if _, err := st.UpdateLibraryScanMounts(ctx, id, first.Add(time.Hour), func(mounts map[string]string) {
				mounts[mount] = filesystem
			}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.UpdateLibraryScanMounts(ctx, id, first.Add(2*time.Hour), func(mounts map[string]string) {
			delete(mounts, "/media/usb")
		})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := st.LibraryScanMounts(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"/media/nas": "6969"}
		for _, mounts := range []ScanMounts{got, stored} {
			if !mounts.Since.Equal(first) || !maps.Equal(mounts.Mounts, want) {
				t.Fatalf("mounts = %+v, want %v since %v", mounts, want, first)
			}
		}
	}
	configRows := func(t *testing.T, st *Store) int {
		t.Helper()
		var rows int
		if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*) FROM server_config WHERE key LIKE ? || '%'`, libraryScanMountsConfigPrefix).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}

	t.Run("plaintext Library", func(t *testing.T) {
		st := openSeeded(t)
		check(t, st, "library-local")
		if rows := configRows(t, st); rows != 1 {
			t.Fatalf("server_config rows = %d, want 1", rows)
		}
	})
	// Mount points name private folders, so they stay on the private plane.
	t.Run("Encrypted Library", func(t *testing.T) {
		st, media := seededEncryptedMedia(t, "encrypted-scan-mounts")
		defer st.Close()
		check(t, st, media.LibraryID)
		if rows := configRows(t, st); rows != 0 {
			t.Fatalf("server_config rows = %d, want none", rows)
		}
	})
	t.Run("unknown Library", func(t *testing.T) {
		if _, err := openSeeded(t).UpdateLibraryScanMounts(ctx, "library-none", time.Now(), func(map[string]string) {}); err == nil || errors.Is(err, ErrClosed) {
			t.Fatalf("error = %v, want library not found", err)
		}
	})
}

func TestLibraryFilePathsUnder(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	for _, file := range []struct{ media, path, fingerprint string }{
		{"media-a", "/m/nas/a.mp4", "fp-a"},
		{"media-b", "/m/nas/b.mp4", "fp-b"},
		{"media-c", "/m/nas2/c.mp4", "fp-c"},
		{"media-d", "/m/d.mp4", "fp-d"},
	} {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES (?, 'library-local', ?, 1, 'mp4', 'h264')`, file.media, file.media); err != nil {
			t.Fatal(err)
		}
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO media_file(id, content_fingerprint, media_id, path, last_seen_at_ms) VALUES (?, ?, ?, ?, 1)`, file.fingerprint, file.fingerprint, file.media, file.path); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{
		`UPDATE media SET trashed_at_ms = 1 WHERE id = 'media-b'`,
		`INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms) VALUES ('/m/nas/copy of d.mp4', 'fp-d', 1)`,
	} {
		if _, err := st.catalogW.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.LibraryFilePathsUnder(ctx, "library-local", "/m/nas")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "/m/nas/a.mp4" || got[1] != "/m/nas/copy of d.mp4" {
		t.Fatalf("paths = %q, want the live file and the copy under /m/nas", got)
	}
}
