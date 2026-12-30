package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/livesource"
)

func addLiveIdentityLibrary(t *testing.T, st *Store, id LibraryID, pluginID string) {
	t.Helper()
	if _, err := st.catalogW.ExecContext(t.Context(),
		"INSERT INTO library(id, title, plugin_id) VALUES (?, ?, ?)", id, string(id), pluginID); err != nil {
		t.Fatal(err)
	}
}

func oneLiveSource(key string) []livesource.Source {
	return []livesource.Source{{Key: key, Number: "1", Title: "One", Locator: "provider/one"}}
}

func identityFilePath(st *Store) string {
	return filepath.Join(st.dataDir, "secrets", liveSourceIdentityFile)
}

func TestLiveSourceIdentityDefeatsPublicEnumerationAndIsolatesScopes(t *testing.T) {
	t.Parallel()
	first := openLive(t)
	knownProvider := sha256.Sum256([]byte("hdhomerun\x00" + "00000000" + "\x00" + "1"))
	sameKey := hex.EncodeToString(knownProvider[:])[:20]
	ingestLive(t, first, liveTestLibrary, oneLiveSource(sameKey), nil)
	firstID := storedLiveSourceID(t, first, liveTestLibrary, sameKey)
	material, err := first.liveSourceIdentityMaterial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, material.active.key[:])
	_, _ = mac.Write([]byte(liveSourceIdentityDomain))
	for _, field := range []string{material.scope, string(liveTestLibrary), liveTestPlugin, liveSourceIdentitySchema, sameKey} {
		_, _ = io.WriteString(mac, strconv.Itoa(len(field)))
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(field))
	}
	expected := MediaID("media-live-" + hex.EncodeToString(mac.Sum(nil)[:liveSourceIdentityPublicIDBytes]))
	if firstID != expected {
		t.Fatalf("stored id = %q, direct keyed derivation = %q", firstID, expected)
	}

	// The old construction supplied an exact public equality oracle. Exhaust a
	// complete 16-bit device-id slice across representative guide numbers and
	// prove none reproduces the keyed projected identifier.
	for device := 0; device <= 0xffff; device++ {
		deviceID := fmt.Sprintf("0000%04x", device)
		for _, guide := range []string{"1", "2.1", "9999"} {
			provider := sha256.Sum256([]byte("hdhomerun\x00" + deviceID + "\x00" + guide))
			providerKey := hex.EncodeToString(provider[:])[:20]
			legacy := sha256.Sum256([]byte(string(liveTestLibrary) + "\x00" + providerKey))
			candidate := MediaID("media-live-" + hex.EncodeToString(legacy[:liveSourceIdentityPublicIDBytes]))
			if candidate == firstID {
				t.Fatalf("public candidate %s/%s reproduced keyed id", deviceID, guide)
			}
		}
	}

	addLiveIdentityLibrary(t, first, "library-other", liveTestPlugin)
	addLiveIdentityLibrary(t, first, "library-plugin-other", "other-plugin")
	ingestLive(t, first, "library-other", oneLiveSource(sameKey), nil)
	ingestLive(t, first, "library-plugin-other", oneLiveSource(sameKey), nil)
	libraryID := storedLiveSourceID(t, first, "library-other", sameKey)
	pluginID := storedLiveSourceID(t, first, "library-plugin-other", sameKey)
	if firstID == libraryID || firstID == pluginID || libraryID == pluginID {
		t.Fatalf("cross-library/plugin ids linked: %q %q %q", firstID, libraryID, pluginID)
	}

	second := openLive(t)
	ingestLive(t, second, liveTestLibrary, oneLiveSource(sameKey), nil)
	serverID := storedLiveSourceID(t, second, liveTestLibrary, sameKey)
	if serverID == firstID {
		t.Fatalf("cross-server ids linked: %q", firstID)
	}
	if strings.Contains(string(firstID), sameKey) {
		t.Fatal("projected id contains provider key")
	}
}

func TestLiveSourceIdentityConcurrentFirstUseCommitsOneKey(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	const workers = 12
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := st.ReplaceLiveLineup(context.Background(), liveTestLibrary, liveTestLineup(), nil, livesource.RollingWindow(liveTestNow))
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ingest: %v", err)
		}
	}
	file, err := readLiveSourceIdentityFile(identityFilePath(st))
	if err != nil {
		t.Fatal(err)
	}
	if file.Active.Version != 1 || file.Previous != nil {
		t.Fatalf("key file = %+v", file)
	}
	var aliases int
	if err := st.catalogR.QueryRowContext(t.Context(), "SELECT count(*) FROM live_source_identity_alias").Scan(&aliases); err != nil {
		t.Fatal(err)
	}
	if aliases != len(liveTestLineup()) {
		t.Fatalf("aliases = %d, want %d", aliases, len(liveTestLineup()))
	}
}

func TestAttachedRefusesLiveSourceIdentityLifecycle(t *testing.T) {
	t.Parallel()
	st := openAttached(t)
	ctx := t.Context()
	_, err := st.BeginLiveSourceIdentityRotation(ctx)
	requireAuthorityRefusal(t, err)
	_, err = st.MigrateLiveSourceIdentities(ctx, 1)
	requireAuthorityRefusal(t, err)
	_, err = st.RollbackLiveSourceIdentityRotation(ctx)
	requireAuthorityRefusal(t, err)
	_, err = st.RetirePreviousLiveSourceIdentity(ctx)
	requireAuthorityRefusal(t, err)
}

func TestLiveSourceIdentityCollisionsFailClosed(t *testing.T) {
	t.Parallel()
	t.Run("projected media id occupied", func(t *testing.T) {
		st := openLive(t)
		material, err := st.liveSourceIdentityMaterial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		identity := liveSourceIdentity(material.active, material.scope, liveTestLibrary, liveTestPlugin, "occupied")
		occupied := liveSourceMediaID(identity)
		if _, err := st.catalogW.ExecContext(t.Context(), `
			INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
			VALUES (?, ?, 'Occupied', 0, '', '', 'video', 'scan', 1)
		`, occupied, liveTestLibrary); err != nil {
			t.Fatal(err)
		}
		_, err = st.ReplaceLiveLineup(t.Context(), liveTestLibrary, oneLiveSource("occupied"), nil, livesource.RollingWindow(liveTestNow))
		if !errors.Is(err, ErrLiveSourceIdentityUnavailable) {
			t.Fatalf("occupied projection error = %v", err)
		}
	})

	t.Run("alias belongs to different provider input", func(t *testing.T) {
		st := openLive(t)
		ingestLive(t, st, liveTestLibrary, oneLiveSource("first"), nil)
		material, err := st.liveSourceIdentityMaterial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		const ownerID = MediaID("media-live-collision-owner")
		if _, err := st.catalogW.ExecContext(t.Context(), `
			INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
			VALUES (?, ?, 'Owner', 0, '', '', 'video', 'scan', 1)
		`, ownerID, liveTestLibrary); err != nil {
			t.Fatal(err)
		}
		if _, err := st.catalogW.ExecContext(t.Context(), `
			INSERT INTO live_source(media_id, library_id, source_key, locator)
			VALUES (?, ?, 'different-input', 'owner')
		`, ownerID, liveTestLibrary); err != nil {
			t.Fatal(err)
		}
		collision := liveSourceIdentity(material.active, material.scope, liveTestLibrary, liveTestPlugin, "second")
		if _, err := st.catalogW.ExecContext(t.Context(), `
			INSERT INTO live_source_identity_alias(media_id, key_version, identity) VALUES (?, ?, ?)
		`, ownerID, material.active.version, collision[:]); err != nil {
			t.Fatal(err)
		}
		_, err = st.ReplaceLiveLineup(t.Context(), liveTestLibrary, oneLiveSource("second"), nil, livesource.RollingWindow(liveTestNow))
		if !errors.Is(err, ErrLiveSourceIdentityUnavailable) {
			t.Fatalf("cross-input alias error = %v", err)
		}
	})
}

func TestLiveSourceIdentityRefusesLegacyUnkeyedRows(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	const legacyID = MediaID("media-live-public-hash")
	if _, err := st.catalogW.ExecContext(t.Context(), `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
		VALUES (?, ?, 'Legacy', 0, '', '', 'video', 'scan', 1)
	`, legacyID, liveTestLibrary); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(t.Context(), `
		INSERT INTO live_source(media_id, library_id, source_key, locator)
		VALUES (?, ?, 'legacy-key', 'legacy/locator')
	`, legacyID, liveTestLibrary); err != nil {
		t.Fatal(err)
	}
	_, err := st.ReplaceLiveLineup(t.Context(), liveTestLibrary, oneLiveSource("legacy-key"), nil, livesource.RollingWindow(liveTestNow))
	if !errors.Is(err, ErrLiveSourceIdentityUnavailable) {
		t.Fatalf("legacy ingest error = %v", err)
	}
	if _, err := os.Stat(identityFilePath(st)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy refusal provisioned replacement key: %v", err)
	}
	var aliases int
	if err := st.catalogR.QueryRowContext(t.Context(), "SELECT count(*) FROM live_source_identity_alias").Scan(&aliases); err != nil || aliases != 0 {
		t.Fatalf("legacy refusal aliases = %d err=%v", aliases, err)
	}
}

func TestLiveSourceIdentityMaterialIsProtectedAndFailuresAreRedacted(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	const sourceKey = "enumerable-device-and-guide"
	ingestLive(t, st, liveTestLibrary, oneLiveSource(sourceKey), nil)
	path := identityFilePath(st)
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	fixtureName := filepath.Base(path)
	original, err := readIdentityFixture(root, fixtureName)
	if err != nil {
		t.Fatal(err)
	}
	if bytesContain(original, sourceKey) {
		t.Fatal("identity file contains provider key")
	}
	for _, target := range []struct {
		path string
		mode os.FileMode
	}{{filepath.Dir(path), 0o700}, {path, 0o600}} {
		info, err := os.Stat(target.path)
		if err != nil {
			t.Fatalf("stat %s: %v", target.path, err)
		}
		if info.Mode().Perm() != target.mode {
			t.Fatalf("%s mode = %v, want %v", target.path, info.Mode().Perm(), target.mode)
		}
	}
	var valid liveSourceIdentityKeyFile
	if err := json.Unmarshal(original, &valid); err != nil {
		t.Fatal(err)
	}
	secret := valid.Active.Key
	symlinkDir := t.TempDir()
	symlinkRoot, err := os.OpenRoot(symlinkDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = symlinkRoot.Close() })
	const symlinkName = "outside-key"
	if err := replaceIdentityFixture(symlinkRoot, symlinkName, original); err != nil {
		t.Fatal(err)
	}
	symlinkTarget := filepath.Join(symlinkDir, symlinkName)
	tests := map[string]func() error{
		"missing":   func() error { return root.Remove(fixtureName) },
		"malformed": func() error { return replaceIdentityFixture(root, fixtureName, []byte("{not-json")) },
		"weak": func() error {
			bad := valid
			bad.Active.Key = base64.RawStdEncoding.EncodeToString(make([]byte, liveSourceIdentityKeyBytes))
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"wrong scope": func() error {
			bad := valid
			bad.Scope = strings.Repeat("a", 64)
			if bad.Scope == valid.Scope {
				bad.Scope = strings.Repeat("b", 64)
			}
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"wrong format": func() error {
			bad := valid
			bad.Format++
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"wrong key": func() error {
			bad := valid
			bad.Active.Key = base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("x", liveSourceIdentityKeyBytes)))
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"wrong key version": func() error {
			bad := valid
			bad.Active.Version += 2
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"duplicate version": func() error {
			bad := valid
			previous := bad.Active
			bad.Previous = &previous
			return writeIdentityFixture(root, fixtureName, bad)
		},
		"insecure mode": func() error { return root.Chmod(fixtureName, insecureIdentityFixtureMode()) },
		"symlink": func() error {
			if err := root.Remove(fixtureName); err != nil {
				return err
			}
			return root.Symlink(symlinkTarget, fixtureName)
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			if err := root.Remove(fixtureName); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := replaceIdentityFixture(root, fixtureName, original); err != nil {
				t.Fatal(err)
			}
			if err := mutate(); err != nil {
				t.Fatal(err)
			}
			_, err := st.ReplaceLiveLineup(t.Context(), liveTestLibrary, oneLiveSource(sourceKey), nil, livesource.RollingWindow(liveTestNow))
			if !errors.Is(err, ErrLiveSourceIdentityUnavailable) {
				t.Fatalf("error = %v, want fixed identity error", err)
			}
			for _, leak := range []string{sourceKey, secret, valid.Scope, path} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaked %q: %v", leak, err)
				}
			}
		})
	}
	if err := root.Remove(fixtureName); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := replaceIdentityFixture(root, fixtureName, original); err != nil {
		t.Fatal(err)
	}
}

func bytesContain(data []byte, value string) bool {
	return strings.Contains(string(data), value)
}

func readIdentityFixture(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(f)
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	return data, closeErr
}

func replaceIdentityFixture(root *os.Root, name string, data []byte) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return writeSyncClose(f, data)
}

func writeIdentityFixture(root *os.Root, name string, file liveSourceIdentityKeyFile) error {
	raw, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return replaceIdentityFixture(root, name, append(raw, '\n'))
}

// insecureIdentityFixtureMode is deliberately broader than the production
// maximum; keeping it behind a fixture helper lets the test exercise refusal
// while every file creation remains root-confined and private.
func insecureIdentityFixtureMode() os.FileMode {
	return 0o600 | (os.ModePerm & 0o044)
}

func TestLiveSourceIdentityRotationRollbackAndRetirementPreserveState(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	two := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	ten := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	progress := PlaybackProgress{ProfileID: "profile-default", MediaID: two, PositionSeconds: 12, DurationSeconds: 120}
	if err := st.UpsertPlaybackProgress(t.Context(), progress, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{"INSERT INTO access_grant(id, profile_id, media_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 1, 1)", []any{"grant-live", "profile-managed", two}},
		{"INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'cache-probe', 'text', 'kept')", []any{two}},
		{"INSERT INTO collection(id, library_id, name, created_at_ms, updated_at_ms) VALUES ('collection-live', ?, 'Live', 1, 1)", []any{liveTestLibrary}},
		{"INSERT INTO collection_media(collection_id, media_id, added_at_ms) VALUES ('collection-live', ?, 1)", []any{two}},
		{"INSERT INTO playback_rendition(id, media_id, content_fingerprint, kind, status, rung_id, codec, path, created_at_ms, last_used_at_ms) VALUES ('rendition-live', ?, 'live-fingerprint', 'hls', 'ready', 'copy', 'h264', '/cache/live', 1, 1)", []any{two}},
	} {
		if _, err := st.catalogW.ExecContext(t.Context(), statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	rotation, err := st.BeginLiveSourceIdentityRotation(t.Context())
	if err != nil || rotation.ActiveVersion != 2 || rotation.PreviousVersion != 1 {
		t.Fatalf("begin = %+v err=%v", rotation, err)
	}
	if _, err := st.RetirePreviousLiveSourceIdentity(t.Context()); !errors.Is(err, ErrLiveSourceIdentityRotationState) {
		t.Fatalf("premature retire error = %v", err)
	}
	step, err := st.MigrateLiveSourceIdentities(t.Context(), 1)
	if err != nil || step.Migrated != 1 || !step.More {
		t.Fatalf("first migration = %+v err=%v", step, err)
	}
	step, err = st.MigrateLiveSourceIdentities(t.Context(), 1)
	if err != nil || step.Migrated != 1 || step.More {
		t.Fatalf("second migration = %+v err=%v", step, err)
	}
	rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context())
	if err != nil || rolled.ActiveVersion != 1 || rolled.PreviousVersion != 2 {
		t.Fatalf("rollback = %+v err=%v", rolled, err)
	}
	rolled, err = st.RollbackLiveSourceIdentityRotation(t.Context())
	if err != nil || rolled.ActiveVersion != 2 || rolled.PreviousVersion != 1 {
		t.Fatalf("roll forward = %+v err=%v", rolled, err)
	}
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	if got := storedLiveSourceID(t, st, liveTestLibrary, "k2"); got != two {
		t.Fatalf("k2 id changed: %q -> %q", two, got)
	}
	if got := storedLiveSourceID(t, st, liveTestLibrary, "k10"); got != ten {
		t.Fatalf("k10 id changed: %q -> %q", ten, got)
	}
	identityRoot, err := os.OpenRoot(filepath.Dir(identityFilePath(st)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = identityRoot.Close() })
	var hookErr error
	st.liveIdentityRetireHook = func() {
		hookErr = identityRoot.Chmod(liveSourceIdentityFile, 0o400)
	}
	if _, err := st.RetirePreviousLiveSourceIdentity(t.Context()); !errors.Is(err, ErrLiveSourceIdentityUnavailable) {
		t.Fatalf("retire with failed secret replacement error = %v", err)
	}
	st.liveIdentityRetireHook = nil
	if hookErr != nil {
		t.Fatal(hookErr)
	}
	if err := identityRoot.Chmod(liveSourceIdentityFile, 0o600); err != nil {
		t.Fatal(err)
	}
	var rollbackAliases int
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT count(*) FROM live_source_identity_alias WHERE key_version = 1").Scan(&rollbackAliases); err != nil || rollbackAliases != 2 {
		t.Fatalf("aliases after failed retirement = %d err=%v", rollbackAliases, err)
	}
	if rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context()); err != nil || rolled.ActiveVersion != 1 {
		t.Fatalf("rollback after failed retirement = %+v err=%v", rolled, err)
	}
	if rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context()); err != nil || rolled.ActiveVersion != 2 {
		t.Fatalf("roll forward after failed retirement = %+v err=%v", rolled, err)
	}
	retired, err := st.RetirePreviousLiveSourceIdentity(t.Context())
	if err != nil || retired.ActiveVersion != 2 || retired.PreviousVersion != 0 {
		t.Fatalf("retire = %+v err=%v", retired, err)
	}
	if _, err := st.RollbackLiveSourceIdentityRotation(t.Context()); !errors.Is(err, ErrLiveSourceIdentityRotationState) {
		t.Fatalf("post-retirement rollback error = %v", err)
	}
	// A live play keeps its row under the same ID but no resume position
	// (ADR-0244 D4, CORE-3775); the row surviving is the identity check.
	stored, ok, err := st.PlaybackProgressFor(t.Context(), "profile-default", two)
	if err != nil || !ok || stored.MediaID != progress.MediaID || stored.PositionSeconds != 0 {
		t.Fatalf("progress after lifecycle = %+v ok=%v err=%v", stored, ok, err)
	}
	for table, query := range map[string]string{
		"grant":      "SELECT count(*) FROM access_grant WHERE media_id = ?",
		"field":      "SELECT count(*) FROM media_field_text WHERE media_id = ? AND value = 'kept'",
		"collection": "SELECT count(*) FROM collection_media WHERE media_id = ?",
		"rendition":  "SELECT count(*) FROM playback_rendition WHERE media_id = ? AND status = 'ready'",
	} {
		var count int
		if err := st.catalogR.QueryRowContext(t.Context(), query, two).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s state after lifecycle = %d err=%v", table, count, err)
		}
	}
	var oldAliases int
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT count(*) FROM live_source_identity_alias WHERE key_version = 1").Scan(&oldAliases); err != nil || oldAliases != 0 {
		t.Fatalf("old aliases = %d err=%v", oldAliases, err)
	}
}

func TestLiveSourceIdentityRotationIngestDualReadsPrevious(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ingestLive(t, st, liveTestLibrary, oneLiveSource("dual-read"), nil)
	want := storedLiveSourceID(t, st, liveTestLibrary, "dual-read")
	if _, err := st.BeginLiveSourceIdentityRotation(t.Context()); err != nil {
		t.Fatal(err)
	}
	ingestLive(t, st, liveTestLibrary, oneLiveSource("dual-read"), nil)
	if got := storedLiveSourceID(t, st, liveTestLibrary, "dual-read"); got != want {
		t.Fatalf("dual-read changed Media id: %q -> %q", want, got)
	}
	var aliases int
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT count(*) FROM live_source_identity_alias WHERE media_id = ?", want).Scan(&aliases); err != nil || aliases != 2 {
		t.Fatalf("dual-read aliases = %d err=%v, want 2", aliases, err)
	}
}

func TestLiveSourceIdentityMigrationContinuesWhileRolledBack(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	sources := []livesource.Source{
		{Key: "rollback-a", Number: "1", Locator: "a"},
		{Key: "rollback-b", Number: "2", Locator: "b"},
		{Key: "rollback-c", Number: "3", Locator: "c"},
	}
	ingestLive(t, st, liveTestLibrary, sources, nil)
	if _, err := st.BeginLiveSourceIdentityRotation(t.Context()); err != nil {
		t.Fatal(err)
	}
	if step, err := st.MigrateLiveSourceIdentities(t.Context(), 1); err != nil || step.Migrated != 1 || !step.More {
		t.Fatalf("first migration = %+v err=%v", step, err)
	}
	if rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context()); err != nil || rolled.ActiveVersion != 1 {
		t.Fatalf("rollback = %+v err=%v", rolled, err)
	}
	if step, err := st.MigrateLiveSourceIdentities(t.Context(), 10); err != nil || step.Migrated != 2 || step.More {
		t.Fatalf("migration while rolled back = %+v err=%v", step, err)
	}
	if rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context()); err != nil || rolled.ActiveVersion != 2 {
		t.Fatalf("roll forward = %+v err=%v", rolled, err)
	}
}

func TestLiveSourceIdentityRotationRecoversRetirementCrashWhileRolledBack(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	sources := []livesource.Source{
		{Key: "crash-a", Number: "1", Locator: "a"},
		{Key: "crash-b", Number: "2", Locator: "b"},
		{Key: "crash-c", Number: "3", Locator: "c"},
	}
	ingestLive(t, st, liveTestLibrary, sources, nil)
	want := storedLiveSourceID(t, st, liveTestLibrary, "crash-a")
	if _, err := st.BeginLiveSourceIdentityRotation(t.Context()); err != nil {
		t.Fatal(err)
	}
	if step, err := st.MigrateLiveSourceIdentities(t.Context(), 10); err != nil || step.Migrated != 3 || step.More {
		t.Fatalf("migration = %+v err=%v", step, err)
	}
	if rolled, err := st.RollbackLiveSourceIdentityRotation(t.Context()); err != nil || rolled.ActiveVersion != 1 || rolled.PreviousVersion != 2 {
		t.Fatalf("rollback = %+v err=%v", rolled, err)
	}

	// Reproduce a process death after retirement durably removed Previous from
	// the file but before its catalog transaction committed: v2 aliases, key
	// verifier and completed cursor all survive while the file names only v1.
	file, err := readLiveSourceIdentityFile(identityFilePath(st))
	if err != nil {
		t.Fatal(err)
	}
	file.Previous = nil
	if err := persistLiveSourceIdentityFile(identityFilePath(st), file); err != nil {
		t.Fatal(err)
	}

	rotation, err := st.BeginLiveSourceIdentityRotation(t.Context())
	if err != nil || rotation.ActiveVersion != 2 || rotation.PreviousVersion != 1 {
		t.Fatalf("begin after retirement crash = %+v err=%v", rotation, err)
	}
	var stale int
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT count(*) FROM live_source_identity_alias WHERE key_version = 2").Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("stale reused-generation aliases = %d err=%v", stale, err)
	}
	if step, err := st.MigrateLiveSourceIdentities(t.Context(), 10); err != nil || step.Migrated != 3 || step.More {
		t.Fatalf("replacement generation migration = %+v err=%v", step, err)
	}
	if got := storedLiveSourceID(t, st, liveTestLibrary, "crash-a"); got != want {
		t.Fatalf("crash recovery changed Media id: %q -> %q", want, got)
	}
}

func TestLiveSourceIdentityBackupRestorePreservesProjectedID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := migratedDataDir(t)
	backupDir := t.TempDir()
	st, err := OpenOwner(ctx, dataDir, Options{SeedDevelopmentData: true, AllowedRoots: []string{backupDir}})
	if err != nil {
		t.Fatal(err)
	}
	addLiveTestLibraries(t, st)
	ingestLive(t, st, liveTestLibrary, oneLiveSource("restore-key"), nil)
	want := storedLiveSourceID(t, st, liveTestLibrary, "restore-key")
	result, err := st.backupPlaintextForTest(ctx, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	restoreDir := filepath.Join(t.TempDir(), "restored")
	if _, err := RestoreBackupWithOptions(ctx, result.Manifest, restoreDir, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenOwner(ctx, restoreDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	ingestLive(t, restored, liveTestLibrary, oneLiveSource("restore-key"), nil)
	if got := storedLiveSourceID(t, restored, liveTestLibrary, "restore-key"); got != want {
		t.Fatalf("restored id = %q, want %q", got, want)
	}
}

// BenchmarkLiveSourceIdentityBoundedMigration pins the rotation hot path to a
// cursor seek plus one bounded page. The 100k case deliberately starts near
// the tail so a regression to scanning already-migrated rows is visible.
func BenchmarkLiveSourceIdentityBoundedMigration(b *testing.B) {
	for _, catalogSources := range []int{1_000, 100_000} {
		b.Run(fmt.Sprintf("sources-%d", catalogSources), func(b *testing.B) {
			ctx := context.Background()
			st, err := OpenOwner(ctx, b.TempDir(), Options{SeedDevelopmentData: true})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			if _, err := st.catalogW.ExecContext(ctx,
				"INSERT INTO library(id, title, plugin_id) VALUES (?, 'Live benchmark', ?)",
				liveTestLibrary, liveTestPlugin); err != nil {
				b.Fatal(err)
			}
			if _, err := st.ReplaceLiveLineup(ctx, liveTestLibrary, oneLiveSource("seed"), nil, livesource.RollingWindow(liveTestNow)); err != nil {
				b.Fatal(err)
			}
			tx, err := st.catalogW.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			mediaInsert, err := tx.PrepareContext(ctx, `
				INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
				VALUES (?, ?, 'Benchmark', 0, '', '', 'video', 'scan', 1)
			`)
			if err != nil {
				b.Fatal(err)
			}
			liveInsert, err := tx.PrepareContext(ctx, `
				INSERT INTO live_source(media_id, library_id, source_key, locator)
				VALUES (?, ?, ?, 'benchmark')
			`)
			if err != nil {
				b.Fatal(err)
			}
			for i := range catalogSources {
				id := MediaID(fmt.Sprintf("media-live-bench-%08d", i))
				if _, err := mediaInsert.ExecContext(ctx, id, liveTestLibrary); err != nil {
					b.Fatal(err)
				}
				if _, err := liveInsert.ExecContext(ctx, id, liveTestLibrary, fmt.Sprintf("source-%08d", i)); err != nil {
					b.Fatal(err)
				}
			}
			_ = mediaInsert.Close()
			_ = liveInsert.Close()
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			rotation, err := st.BeginLiveSourceIdentityRotation(ctx)
			if err != nil {
				b.Fatal(err)
			}
			cursor := fmt.Sprintf("media-live-bench-%08d", catalogSources-65)
			b.ReportMetric(float64(catalogSources), "catalog_sources")
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				if _, err := st.catalogW.ExecContext(ctx,
					"DELETE FROM live_source_identity_alias WHERE key_version = ?", rotation.ActiveVersion); err != nil {
					b.Fatal(err)
				}
				if _, err := st.catalogW.ExecContext(ctx, `
					UPDATE live_source_identity_migration
					SET cursor_media_id = ?, complete = 0 WHERE key_version = ?
				`, cursor, rotation.ActiveVersion); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				step, err := st.MigrateLiveSourceIdentities(ctx, 32)
				if err != nil || step.Migrated != 32 || !step.More {
					b.Fatalf("migration = %+v err=%v", step, err)
				}
			}
		})
	}
}
