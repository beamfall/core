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
		if got, err := st.LibraryScanMounts(ctx, id); err != nil || got != nil {
			t.Fatalf("before any scan = %v, %v; want nil", got, err)
		}
		// A Library on no drive is still told from one never scanned.
		if _, err := st.UpdateLibraryScanMounts(ctx, id, func(map[string]ScanMount) {}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.LibraryScanMounts(ctx, id); err != nil || got == nil || len(got) != 0 {
			t.Fatalf("after a scan without mounts = %v, %v; want empty", got, err)
		}
		nas := ScanMount{Filesystem: "6969", Devices: []int64{41, 42}, Scanned: true, Held: []byte("\x00\xffpaths"), Others: []ScanMount{{Filesystem: "ef53:0b", Held: []byte("other")}}}
		usb, unknown := ScanMount{Filesystem: "ef53:0a"}, ScanMount{Held: []byte("path")}
		for mount, record := range map[string]ScanMount{"/media/nas": nas, "/media/usb": usb, "/media/gone": unknown} {
			if _, err := st.UpdateLibraryScanMounts(ctx, id, func(mounts map[string]ScanMount) {
				mounts[mount] = record
			}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.UpdateLibraryScanMounts(ctx, id, func(mounts map[string]ScanMount) {
			delete(mounts, "/media/usb")
		})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := st.LibraryScanMounts(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]ScanMount{"/media/nas": nas, "/media/gone": unknown}
		for _, mounts := range []map[string]ScanMount{got, stored} {
			if !maps.EqualFunc(mounts, want, ScanMount.Equal) {
				t.Fatalf("mounts = %v, want %v", mounts, want)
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
		if _, err := openSeeded(t).UpdateLibraryScanMounts(ctx, "library-none", func(map[string]ScanMount) {}); err == nil || errors.Is(err, ErrClosed) {
			t.Fatalf("error = %v, want library not found", err)
		}
	})
}

func TestForEachMediaFileCopyForLibrary(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	for _, file := range []struct{ media, path, fingerprint string }{
		{"media-a", "/m/a.mp4", "fp-a"},
		{"media-b", "/m/b.mp4", "fp-b"},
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
		`INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms) VALUES ('/m/copy of a.mp4', 'fp-a', 5)`,
		`INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms) VALUES ('/m/copy of b.mp4', 'fp-b', 5)`,
	} {
		if _, err := st.catalogW.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]int64{}
	if err := st.ForEachMediaFileCopyForLibrary(ctx, "library-local", func(path string, lastSeen time.Time) error {
		got[path] = lastSeen.UnixMilli()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{"/m/copy of a.mp4": 5}; !maps.Equal(got, want) {
		t.Fatalf("copies = %v, want %v", got, want)
	}
}
