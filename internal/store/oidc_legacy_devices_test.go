package store

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUpgradeRevokesUnattributedOIDCDevicesOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db", "catalog.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	before := migrationsBefore(t, catalogMigrations, "migrate/catalog", "0198")
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", before, "migrate/catalog", filepath.Join(dir, "backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO profile(id, name, kind) VALUES ('p', 'P', 'adult');
		INSERT INTO device(id, name, role, secret_hash) VALUES
		  ('dev-oidc-legacy', 'Web (idp)', 'viewer', 'hash'),
		  ('dev-paired', 'Web (idp)', 'viewer', 'hash');
		INSERT INTO auth_session(id, device_id, profile_id, revealed) VALUES
		  ('sess-legacy', 'dev-oidc-legacy', 'p', 0),
		  ('sess-paired', 'dev-paired', 'p', 0);`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	check := func(device DeviceID, session SessionID, revoked bool) {
		t.Helper()
		var got bool
		var sessions int
		if err := st.catalogR.QueryRowContext(ctx,
			`SELECT revoked, (SELECT COUNT(*) FROM auth_session WHERE id = ?) FROM device WHERE id = ?`, session, device,
		).Scan(&got, &sessions); err != nil {
			t.Fatal(err)
		}
		if got != revoked || (sessions == 0) != revoked {
			t.Fatalf("%s: revoked=%v sessions=%d, want revoked=%v", device, got, sessions, revoked)
		}
	}
	check("dev-oidc-legacy", "sess-legacy", true)
	check("dev-paired", "sess-paired", false)

	// Sign-ins after the upgrade survive a restart, and so does a row without
	// a subject key, which shows the revocation does not run again.
	const subject = "oidc:v1:0123456789abcdef"
	if err := st.LinkOIDCSubject(ctx, subject, "p"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(ctx, subject,
		Device{ID: "dev-oidc-new", Name: "Web (idp)", SecretHash: "hash"}, "sess-new", time.Now()); err != nil {
		t.Fatal(err)
	}
	enrollIssueDevice(t, st, "dev-oidc-later", "sess-later", "p")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(ctx, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	check("dev-oidc-new", "sess-new", false)
	check("dev-oidc-later", "sess-later", false)
	check("dev-paired", "sess-paired", false)
}

func TestOpenDropsRevokedLegacyOIDCPartyScreens(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(ctx, dir, Options{SeedProfile: SeedProfileDevelopment})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	enrollIssueDevice(t, st, "dev-oidc-legacy", "sess-legacy", "profile-default")
	enrollIssueDevice(t, st, "dev-paired", "sess-paired", "profile-default")
	if err := st.RevokeDevice(ctx, "dev-oidc-legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `
		INSERT INTO party_session(session_id, host_profile_id, join_code, started_at_ms, expires_at_ms)
		VALUES ('party', 'profile-default', 'JOIN', 1, 4102444800000);
		INSERT INTO party_screen(screen_id, session_id, profile_id, device_id, name, kind, carrier, registered_at_ms) VALUES
		  ('legacy', 'party', 'profile-default', 'dev-oidc-legacy', 'L', 'joined', 'local', 1),
		  ('paired', 'party', 'profile-default', 'dev-paired', 'P', 'joined', 'local', 1);`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(ctx, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	var live string
	if err := st.eventsR.QueryRowContext(ctx, `SELECT group_concat(screen_id) FROM party_screen WHERE dropped_at_ms IS NULL`).Scan(&live); err != nil || live != "paired" {
		t.Fatalf("live screens = %q, %v; want paired", live, err)
	}
}
