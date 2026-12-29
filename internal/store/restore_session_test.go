package store

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoreExpiresTemporaryAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dest := t.TempDir()
	s, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{dest}})
	must(err)
	defer s.Close()
	must(s.SetSessionAdminUntil(ctx, "session-manager", time.Now().Add(time.Hour)))
	must(s.SetSessionRevealed(ctx, "session-manager", true))
	gen := func(st *Store, id SessionID) []byte {
		var b []byte
		must(st.catalogR.QueryRowContext(ctx, "SELECT reveal_generation FROM auth_session WHERE id=?", id).Scan(&b))
		return b
	}
	before := map[SessionID][]byte{"session-manager": gen(s, "session-manager"), "session-default": gen(s, "session-default")}
	active, err := s.Session(ctx, "session-manager")
	must(err)
	if !active.Revealed || !active.AdminUntil.After(time.Now()) {
		t.Fatal("fixture lacks temporary authority")
	}
	set, err := s.backupPlaintextForTest(ctx, dest)
	must(err)
	root := t.TempDir()
	must(RestoreBackup(ctx, set.Manifest, root))
	for range 2 {
		st, err := Open(ctx, root, Options{})
		must(err)
		for id, old := range before {
			session, err := st.Session(ctx, id)
			must(err)
			if session.Revealed || !session.AdminUntil.IsZero() || session.ProfileID != "profile-default" || bytes.Equal(old, gen(st, id)) {
				t.Fatalf("unsafe restored session %s", id)
			}
		}
		must(st.Close())
	}
	after, err := s.Session(ctx, "session-manager")
	must(err)
	if !after.Revealed || !after.AdminUntil.Equal(active.AdminUntil) {
		t.Fatal("restore changed the live source")
	}
}

func TestRestoreExpiresLegacyReveal(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := openSQLiteWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE auth_session(revealed INTEGER); INSERT INTO auth_session VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	if err = clearRestoredTemporaryAccess(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	var flag int
	if err = db.QueryRow("SELECT revealed FROM auth_session").Scan(&flag); err != nil || flag != 0 {
		t.Fatalf("legacy reveal %d: %v", flag, err)
	}
}

func TestRestoreDrillDetectsSessionDrift(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dest := t.TempDir()
	s := seedBackupStore(t, dest)
	set, err := s.backupPlaintextForTest(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = RestoreBackup(ctx, set.Manifest, root); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ctx, root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = r.VerifyRestoredAgainstBackup(ctx, set.Manifest); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"UPDATE auth_session SET revealed=1 WHERE id='session-manager'",
		"UPDATE auth_session SET revealed=0, admin_until_ms=1000000 WHERE id='session-manager'",
		"UPDATE auth_session SET admin_until_ms=NULL,profile_fixed=1-profile_fixed WHERE id='session-manager'",
	} {
		result, err := r.catalogW.ExecContext(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("session drift fixture: %d rows %v", n, err)
		}
		if _, err = r.VerifyRestoredAgainstBackup(ctx, set.Manifest); err == nil || !strings.Contains(err.Error(), "auth_session") {
			t.Fatalf("drill missed session drift: %v", err)
		}
	}
}
