package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedRecoveryPaths(t *testing.T) {
	t.Parallel()
	s := &Store{dataDir: t.TempDir()}
	digest := strings.Repeat("ab", 32)
	fp := "sha256:" + digest
	id := LibraryID("one")
	want := s.backupIngestCiphertextPath(id, digest)
	old := (&Store{dataDir: "/gone"}).backupIngestCiphertextPath(id, digest)
	for _, path := range []string{old, want, strings.ReplaceAll(old, "/", `\`)} {
		if got, err := s.managedDestination(id, path, fp); err != nil || got != want {
			t.Fatalf("rebind: %s %v", got, err)
		}
	}
	other := (&Store{dataDir: "/gone"}).backupIngestCiphertextPath("other", digest)
	wrongShard := filepath.Join(filepath.Dir(filepath.Dir(old)), "cc", filepath.Base(old))
	for _, path := range []string{other, wrongShard, old + ".tmp"} {
		if _, err := s.managedDestination(id, path, fp); !errors.Is(err, errManagedReference) {
			t.Fatal("accepted mismatched path")
		}
	}
	if _, err := s.managedDestination(id, old, "sha256:../escape"); !errors.Is(err, errManagedReference) {
		t.Fatal("accepted invalid fingerprint")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(s.dataDir, "backups")); err != nil {
		t.Skip(err)
	}
	if _, err := s.managedDestination(id, want, fp); !errors.Is(err, errManagedReference) {
		t.Fatal("accepted link on same-path restore")
	}
	if _, err := s.managedDestination(id, old, fp); !errors.Is(err, errManagedReference) {
		t.Fatal("accepted link")
	}
}

func TestManagedRecoveryAtomic(t *testing.T) {
	t.Parallel()
	s := &Store{dataDir: t.TempDir()}
	db, err := openSQLiteWriter(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	if _, err = db.Exec(`CREATE TABLE media_file_copy(path TEXT PRIMARY KEY,content_fingerprint TEXT);
 CREATE TABLE media_file_copy_sidecar(path TEXT REFERENCES media_file_copy(path) ON DELETE CASCADE,rel_path TEXT);
 CREATE TABLE media_file(id TEXT PRIMARY KEY, path TEXT, content_fingerprint TEXT);
 INSERT INTO media_file VALUES ('z','/mnt/backups/ingest/archive.jpg','abc')`); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("cb", 32)
	old := (&Store{dataDir: "/gone"}).backupIngestCiphertextPath("one", digest)
	if _, err = db.Exec(`WITH RECURSIVE numbers(n) AS (VALUES (1) UNION ALL SELECT n+1 FROM numbers WHERE n<513)
 INSERT INTO media_file SELECT printf('%04d',n),?,CASE WHEN n=513 THEN 'broken' ELSE ? END FROM numbers`, old, "sha256:"+digest); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO media_file_copy VALUES (?,?)", old, "sha256:"+digest); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO media_file_copy_sidecar VALUES (?, 'sidecar.srt')", old); err != nil {
		t.Fatal(err)
	}
	check := func(path string) {
		var copies int
		if err := db.QueryRow("SELECT count(*) FROM media_file_copy JOIN media_file_copy_sidecar USING(path) WHERE path=? AND rel_path='sidecar.srt'", path).Scan(&copies); err != nil || copies != 1 {
			t.Fatalf("copy and sidecar %d: %v", copies, err)
		}

		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM media_file WHERE path=? OR (id='z' AND path='/mnt/backups/ingest/archive.jpg')", path).Scan(&n); err != nil || n != 514 {
			t.Fatalf("unexpected paths %d %v", n, err)
		}
	}
	if err := s.rebindManagedIngest(ctx, "one", db); !errors.Is(err, errManagedReference) {
		t.Fatal(err)
	}
	check(old)
	if _, err = db.Exec("UPDATE media_file SET content_fingerprint=? WHERE id='0513'", "sha256:"+digest); err != nil {
		t.Fatal(err)
	}
	if err := s.rebindManagedIngest(ctx, "one", db); err != nil {
		t.Fatal(err)
	}
	check(s.backupIngestCiphertextPath("one", digest))
}

func BenchmarkManagedRecoveryFirstUnlock(b *testing.B) {
	s := &Store{dataDir: b.TempDir()}
	db, err := openSQLiteWriter(filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	digest := strings.Repeat("a1", 32)
	path := s.backupIngestCiphertextPath("one", digest)
	if _, err = db.Exec(`CREATE TABLE media_file_copy(path TEXT PRIMARY KEY,content_fingerprint TEXT);
 CREATE TABLE media_file_copy_sidecar(path TEXT REFERENCES media_file_copy(path) ON DELETE CASCADE,rel_path TEXT);
 CREATE TABLE media_file(id TEXT PRIMARY KEY,path TEXT,content_fingerprint TEXT)`); err != nil {
		b.Fatal(err)
	}
	if _, err = db.Exec(`WITH RECURSIVE nums(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n<10000)
 INSERT INTO media_file SELECT printf('%06d',n),?,? FROM nums`, path, "sha256:"+digest); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if err := s.rebindManagedIngest(b.Context(), "one", db); err != nil {
			b.Fatal(err)
		}
	}
}

func TestManagedRecoverySurvivesSealAndRestart(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	backup := t.TempDir()
	root := t.TempDir()
	src, err := Open(ctx, root, Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true, AllowedRoots: []string{backup}})
	must(err)
	defer src.Close()
	const id LibraryID = "library-local"
	cipher := wrappingEncryptedLibraryDBCipher{}
	must(src.SetLibraryBacking(ctx, id, true, true))
	must(src.UnsealEncryptedLibraryDB(ctx, id, cipher))
	body := "synthetic managed object"
	filter := LibraryFilter{AllowedIDs: []LibraryID{id}, Revealed: true}
	item, err := src.BackupIngest(ctx, BackupIngestRequest{
		LibraryID: id, ProfileID: "profile-default", Title: "Example", Container: "jpg", Class: MediaClassImage,
		SizeBytes: int64(len(body)), Filter: filter, Encryptor: cipher, PlainReader: strings.NewReader(body),
	})
	must(err)
	// Objects remain managed even after the library stops accepting uploads.
	must(src.SetLibraryBacking(ctx, id, false, true))
	must(src.SealEncryptedLibraryDB(ctx, id, cipher))
	set, err := src.backupPlaintextWithOptions(ctx, backup, BackupOptions{EncryptedLibraryDBCipher: cipher})
	must(err)
	must(src.Close())
	dest := filepath.Join(t.TempDir(), "replacement")
	must(RestoreBackup(ctx, set.Manifest, dest))
	tree := filepath.Join("backups", "ingest", string(id))
	must(os.CopyFS(filepath.Join(dest, tree), os.DirFS(filepath.Join(root, tree))))
	must(os.Rename(root, filepath.Join(t.TempDir(), "offline")))
	for boot := 0; boot < 2; boot++ {
		receiver, err := Open(ctx, dest, Options{EnableEncryptedLibraryDBLifecycle: true})
		must(err)
		marker := receiver.encryptedLibraryDBPaths(id).ciphertext + managedRestoreSuffix
		checkMarker := func(want bool) {
			t.Helper()
			_, err := os.Lstat(marker)
			if want && err != nil || !want && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("boot %d, expected pending=%t, stat %v", boot, want, err)
			}
		}
		checkMarker(boot == 0)
		must(receiver.UnsealEncryptedLibraryDB(ctx, id, cipher))
		checkMarker(boot == 0)
		files, err := receiver.MediaFilesForMedia(ctx, item.Media.ID, filter)
		must(err)
		want := receiver.backupIngestCiphertextPath(id, strings.TrimPrefix(item.Fingerprint, "sha256:"))
		if len(files) != 1 || files[0].Path != want {
			t.Fatalf("boot %d: original not rebound", boot)
		}
		if _, err := os.Stat(want); err != nil {
			t.Fatal(err)
		}
		must(receiver.SealEncryptedLibraryDB(ctx, id, cipher))
		checkMarker(false)
		must(receiver.Close())
	}
}
