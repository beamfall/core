package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedRecoveryPaths(t *testing.T) {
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
