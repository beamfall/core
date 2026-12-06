package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	first := openLive(t)
	const sameKey = "low-entropy-provider-key"
	ingestLive(t, first, liveTestLibrary, oneLiveSource(sameKey), nil)
	firstID := storedLiveSourceID(t, first, liveTestLibrary, sameKey)

	// The old construction supplied an exact public equality oracle. Exhaust a
	// complete 16-bit device-id slice across representative guide numbers and
	// prove none reproduces the keyed projected identifier.
	for device := 0; device <= 0xffff; device++ {
		deviceID := fmt.Sprintf("0000%04x", device)
		for _, guide := range []string{"1", "2.1", "9999"} {
			provider := sha256.Sum256([]byte("hdhomerun\x00" + deviceID + "\x00" + guide))
			providerKey := hex.EncodeToString(provider[:])[:20]
			legacy := sha256.Sum256([]byte(string(liveTestLibrary) + "\x00" + providerKey))
			candidate := MediaID("media-live-" + hex.EncodeToString(legacy[:])[:20])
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

func TestLiveSourceIdentityMaterialIsProtectedAndFailuresAreRedacted(t *testing.T) {
	st := openLive(t)
	const sourceKey = "enumerable-device-and-guide"
	ingestLive(t, st, liveTestLibrary, oneLiveSource(sourceKey), nil)
	path := identityFilePath(st)
	original, err := os.ReadFile(path)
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
	tests := map[string]func() error{
		"missing":   func() error { return os.Remove(path) },
		"malformed": func() error { return os.WriteFile(path, []byte("{not-json"), 0o600) },
		"weak": func() error {
			bad := valid
			bad.Active.Key = base64.RawStdEncoding.EncodeToString(make([]byte, liveSourceIdentityKeyBytes))
			return writeIdentityFixture(path, bad, 0o600)
		},
		"wrong scope": func() error {
			bad := valid
			bad.Scope = strings.Repeat("a", 64)
			if bad.Scope == valid.Scope {
				bad.Scope = strings.Repeat("b", 64)
			}
			return writeIdentityFixture(path, bad, 0o600)
		},
		"wrong format": func() error {
			bad := valid
			bad.Format++
			return writeIdentityFixture(path, bad, 0o600)
		},
		"duplicate version": func() error {
			bad := valid
			previous := bad.Active
			bad.Previous = &previous
			return writeIdentityFixture(path, bad, 0o600)
		},
		"insecure mode": func() error { return os.Chmod(path, 0o644) },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o600); err != nil {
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
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func bytesContain(data []byte, value string) bool {
	return strings.Contains(string(data), value)
}

func writeIdentityFixture(path string, file liveSourceIdentityKeyFile, mode os.FileMode) error {
	raw, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), mode)
}

func TestLiveSourceIdentityRotationRollbackAndRetirementPreserveState(t *testing.T) {
	st := openLive(t)
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	two := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	ten := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	progress := PlaybackProgress{ProfileID: "profile-default", MediaID: two, PositionSeconds: 12, DurationSeconds: 120}
	if err := st.UpsertPlaybackProgress(t.Context(), progress, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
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
	retired, err := st.RetirePreviousLiveSourceIdentity(t.Context())
	if err != nil || retired.ActiveVersion != 2 || retired.PreviousVersion != 0 {
		t.Fatalf("retire = %+v err=%v", retired, err)
	}
	if _, err := st.RollbackLiveSourceIdentityRotation(t.Context()); !errors.Is(err, ErrLiveSourceIdentityRotationState) {
		t.Fatalf("post-retirement rollback error = %v", err)
	}
	stored, ok, err := st.PlaybackProgressFor(t.Context(), "profile-default", two)
	if err != nil || !ok || stored.PositionSeconds != progress.PositionSeconds {
		t.Fatalf("progress after lifecycle = %+v ok=%v err=%v", stored, ok, err)
	}
	var oldAliases int
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT count(*) FROM live_source_identity_alias WHERE key_version = 1").Scan(&oldAliases); err != nil || oldAliases != 0 {
		t.Fatalf("old aliases = %d err=%v", oldAliases, err)
	}
}

func TestLiveSourceIdentityBackupRestorePreservesProjectedID(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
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
