package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backupcore "github.com/beamfall/core/internal/backup"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/restorestage"
	storecore "github.com/beamfall/core/internal/store"
)

func TestBackupInspectDecryptsOnlyToExplicitOutput(t *testing.T) {
	t.Parallel()

	key, ciphertext := inspectTestEnvelope(t, []byte("inspect plaintext"))
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "backup.bbk")
	outputPath := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(inputPath, ciphertext, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	err := backup(context.Background(), []string{
		"inspect",
		"--input", inputPath,
		"--output", outputPath,
		"--backup-id", "inspect-fixture",
		"--key", key.Display(),
	}, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // test fixture: outputPath is confined to t.TempDir.
	got, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "inspect plaintext" {
		t.Fatalf("output = %q", got)
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("output mode = %o, want 600", info.Mode().Perm())
	}
	if strings.Contains(stdout.String(), "inspect plaintext") || strings.Contains(stdout.String(), key.Display()) {
		t.Fatalf("stdout exposed secret material: %q", stdout.String())
	}
	for _, field := range []string{`"version":4`, `"wrap_suite":`, `"recipient_key_fingerprint":`, `"hybrid_recipient_key_fingerprint":`} {
		if !strings.Contains(stdout.String(), field) {
			t.Errorf("stdout missing safe metadata %s: %q", field, stdout.String())
		}
	}
}

func TestBackupInspectDecryptsV1Envelope(t *testing.T) {
	t.Parallel()

	key, err := backupcore.MintBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := inspectTestEnvelopeV1(t, key, []byte("legacy plaintext"))
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "backup-v1.bbk")
	outputPath := filepath.Join(dir, "restored-v1.db")
	if err := os.WriteFile(inputPath, ciphertext, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	if err := backup(context.Background(), []string{
		"inspect",
		"--input", inputPath,
		"--output", outputPath,
		"--key", key.Display(),
	}, &stdout); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // test fixture: outputPath is confined to t.TempDir.
	got, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "legacy plaintext" {
		t.Fatalf("output = %q", got)
	}
	if !strings.Contains(stdout.String(), `"version":1`) {
		t.Fatalf("stdout = %q, want v1 metadata", stdout.String())
	}
}

func TestBackupInspectRequiresOutputBeforeDecrypting(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	err := backup(context.Background(), []string{
		"inspect",
		"--input", filepath.Join(t.TempDir(), "missing.bbk"),
		"--key", "sensitive-key-text",
	}, &stdout)
	if err == nil || err.Error() != "--output is required" {
		t.Fatalf("error = %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestBackupInspectWrongKeyPreservesErrUnwrapAndRemovesOutput(t *testing.T) {
	t.Parallel()

	_, ciphertext := inspectTestEnvelope(t, []byte("must not survive"))
	wrongKey, err := backupcore.MintBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "backup.bbk")
	outputPath := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(inputPath, ciphertext, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	err = backup(context.Background(), []string{
		"inspect",
		"--input", inputPath,
		"--output", outputPath,
		"--backup-id", "inspect-fixture",
		"--key", wrongKey.Display(),
	}, &stdout)
	if !errors.Is(err, libencrypt.ErrUnwrap) {
		t.Fatalf("error = %v, want ErrUnwrap", err)
	}
	if _, statErr := os.Stat(outputPath); !os.IsNotExist(statErr) {
		t.Fatalf("output remains after wrong key: %v", statErr)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestBackupInspectHelpIsDebugOnlyAndHidesKeyFlag(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	if err := backup(context.Background(), []string{"inspect", "--help"}, &stdout); err != nil {
		t.Fatal(err)
	}
	help := stdout.String()
	if !strings.Contains(help, "debug-only") {
		t.Fatalf("help does not identify debug-only command: %q", help)
	}
	if strings.Contains(help, "--key") {
		t.Fatalf("help exposed hidden key input flag: %q", help)
	}
}

func TestBackupUpgradeKeyAddsHybridRecipientAndRejectsSubstitution(t *testing.T) {
	key, err := backupcore.MintBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.PublicWrapKey()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := backupcore.ParsePublicWrapKey(public.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if _, err := backupcore.StorePublicWrapKey(dataDir, legacy); err != nil {
		t.Fatal(err)
	}
	wrong, err := backupcore.MintBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := backup(context.Background(), []string{
		"upgrade-key", "--data-dir", dataDir, "--key", wrong.Display(),
	}, io.Discard); err == nil {
		t.Fatal("recipient substitution was accepted")
	}
	loaded, err := backupcore.LoadPublicWrapKey(dataDir)
	if err != nil || loaded.HasHybrid() {
		t.Fatalf("failed upgrade changed legacy recipient: %+v, %v", loaded, err)
	}
	var stdout bytes.Buffer
	if err := backup(context.Background(), []string{
		"upgrade-key", "--data-dir", dataDir, "--key", key.Display(),
	}, &stdout); err != nil {
		t.Fatal(err)
	}
	loaded, err = backupcore.LoadPublicWrapKey(dataDir)
	if err != nil || !loaded.HasHybrid() {
		t.Fatalf("hybrid recipient not installed: %+v, %v", loaded, err)
	}
	if strings.Contains(stdout.String(), key.Display()) {
		t.Fatal("upgrade output exposed the Backup Key")
	}
}

func TestRestoreHelpDocumentsIdentityReplacementOverride(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	if err := restore(context.Background(), []string{"--help"}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "replace-identity") {
		t.Fatalf("restore help omits identity override: %q", stdout.String())
	}
}

func TestRestoreFailureRestoresOriginalAndReportsRecoveryPaths(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	restoreFailure := errors.New("injected restore failure")
	oldRestoreBackup := restoreBackupFn
	restoreBackupFn = partialThenFailingRestore(restoreFailure)
	t.Cleanup(func() { restoreBackupFn = oldRestoreBackup })

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, restoreFailure) {
		t.Fatalf("restore err = %v, want injected failure", err)
	}
	// #nosec G304 -- dataDir is this test's own t.TempDir()-rooted live data
	// directory from restoreFailureFixture; the name is a fixed literal.
	original, readErr := os.ReadFile(filepath.Join(dataDir, "original"))
	if readErr != nil {
		t.Fatalf("read restored original: %v", readErr)
	}
	if string(original) != "original live bytes" {
		t.Fatalf("restored original = %q", original)
	}
	failed := restoreRecoveryPaths(t, dataDir, ".failed-restore-")
	if len(failed) != 1 {
		t.Fatalf("failed restore recovery paths = %v, want one", failed)
	}
	if _, statErr := os.Stat(filepath.Join(failed[0], "partial-restore")); statErr != nil {
		t.Fatalf("failed restore was not preserved: %v", statErr)
	}
	if !strings.Contains(err.Error(), dataDir) || !strings.Contains(err.Error(), failed[0]) {
		t.Fatalf("restore err omits recovery paths: %v", err)
	}
	if snapshots := restoreRecoveryPaths(t, dataDir, ".pre-restore-"); len(snapshots) != 0 {
		t.Fatalf("rollback left original snapshot paths: %v", snapshots)
	}
}

type checkedOutput func()

func (check checkedOutput) Write(p []byte) (int, error) {
	check()
	return len(p), nil
}

func TestRestoreKeepsOwnershipAcrossReplacement(t *testing.T) {
	t.Setenv("BEAMFALL_STREAM_TOKEN_KEY", "")
	logger := slog.Default()
	t.Cleanup(func() {
		slog.SetDefault(logger)
		ffmpeg.SetProbeHardeningShim("")
	})
	for _, rollback := range []bool{false, true} {
		name := "publish"
		if rollback {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			manifest, dataDir, key := restoreFailureFixture(t)
			manifest = legacyRestoreManifest(t, manifest, key)
			ctx := t.Context()
			oldRestore, oldRename := restoreBackupFn, renameRestoreDataDir
			t.Cleanup(func() { restoreBackupFn, renameRestoreDataDir = oldRestore, oldRename })
			failure := errors.New("injected restore failure")
			var replacing, publishing, rolledBack, printed bool
			renameRestoreDataDir = func(from, to string) error {
				if from == dataDir && strings.HasPrefix(to, dataDir+".pre-restore-") {
					replacing = true
					if err := refuseServerLock(dataDir); !errors.Is(err, errOfflineServerRunning) {
						t.Errorf("original lock before rename: %v", err)
					}
				}
				if err := oldRename(from, to); err != nil {
					return err
				}
				if to == dataDir && strings.HasPrefix(from, dataDir+".pre-restore-") {
					rolledBack = true
					if err := refuseServerLock(dataDir); !errors.Is(err, errOfflineServerRunning) {
						t.Errorf("original lock after rollback: %v", err)
					}
				}
				return nil
			}
			restoreBackupFn = func(ctx context.Context, manifest, dir string) error {
				publishing = true
				journal, present, err := restorestage.ReadJournal(dir)
				if err != nil || !present {
					t.Errorf("restore gap has no journal: present=%t err=%v", present, err)
				} else if err := refuseServerLock(journal.Snapshot); !errors.Is(err, errOfflineServerRunning) {
					t.Errorf("moved original lock: %v", err)
				}
				serveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				err = runWithOutput(serveCtx, []string{"serve", "--data-dir", dir, "--addr", "127.0.0.1:0", "--discovery-enabled=false"}, io.Discard)
				cancel()
				if err == nil || !strings.Contains(err.Error(), "a restore is running or was interrupted") {
					t.Errorf("serve in the restore gap: %v", err)
				}
				if _, err := os.Lstat(dataDir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("serve recreated the target during restore: %v", err)
				}
				if err := tokenCreate(ctx, []string{"--data-dir", dir, "--name", "competing"}, io.Discard); err == nil || !strings.Contains(err.Error(), "a restore is running or was interrupted") {
					t.Errorf("token create in the restore gap: %v", err)
				}
				// Simulate a contender that passed the first journal check
				// before the rename. Even then it must leave the target empty.
				if release, _, err := takeServerLock(dir, true, false); err == nil {
					release()
					t.Error("late contender took the replacement lock")
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Errorf("late contender left entries in the replacement: %v, %v", entries, err)
				}
				if rollback {
					return partialThenFailingRestore(failure)(ctx, manifest, dir)
				}
				return oldRestore(ctx, manifest, dir)
			}
			out := checkedOutput(func() {
				printed = true
				if err := refuseServerLock(dataDir); !errors.Is(err, errOfflineServerRunning) {
					t.Errorf("restored lock after handoff: %v", err)
				}
			})
			err := restore(ctx, []string{"--manifest", manifest, "--data-dir", dataDir}, out)
			if (rollback && !errors.Is(err, failure)) || (!rollback && err != nil) {
				t.Fatalf("restore returned %v", err)
			}
			if !replacing || !publishing || rolledBack != rollback || printed == rollback {
				t.Fatalf("restore boundaries reached: rename=%t publish=%t rollback=%t output=%t", replacing, publishing, rolledBack, printed)
			}
			release, err := lockServeDataDir(dataDir)
			if err != nil {
				t.Fatalf("settled directory remained blocked: %v", err)
			}
			release()
		})
	}
}

func TestRestoreRejectsSymlinkedDataDirectoryOwners(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dataDir, alias); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	restoreArgs := []string{"restore", "--manifest", manifest, "--key", key, "--data-dir"}

	oldRestore := restoreBackupFn
	t.Cleanup(func() { restoreBackupFn = oldRestore })
	restoreBackupFn = func(ctx context.Context, manifest, dir string) error {
		tokenArgs := []string{"token", "create", "--data-dir", alias + string(filepath.Separator), "--name", "competing"}
		if err := runWithOutput(ctx, tokenArgs, io.Discard); err == nil || !strings.Contains(err.Error(), "is a symlink") {
			t.Errorf("token create through dangling alias: %v", err)
		}
		if err := oldRestore(ctx, manifest, dir); err != nil {
			return err
		}
		if err := runWithOutput(ctx, tokenArgs, io.Discard); err == nil || !strings.Contains(err.Error(), "is a symlink") {
			t.Errorf("token create through alias before restore handoff: %v", err)
		}
		return nil
	}
	if err := runWithOutput(ctx, append(restoreArgs, dataDir), io.Discard); err != nil {
		t.Fatal(err)
	}
	restoreBackupFn = oldRestore
	if err := runWithOutput(ctx, append(restoreArgs, alias), io.Discard); err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Errorf("restore through alias: %v", err)
	}
}

func TestRollbackMigrationCommandVerifiesBeforeCreatingMissingTarget(t *testing.T) {
	ctx := t.Context()
	sourceDir := t.TempDir()
	source, err := storecore.Open(ctx, sourceDir, storecore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	manifests, err := filepath.Glob(filepath.Join(sourceDir, "backups", "pre-migration", "session-*", "manifest.json"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("migration manifests = %v, err = %v", manifests, err)
	}
	manifest := manifests[0]
	dataDir := filepath.Join(t.TempDir(), "missing", "data")
	args := []string{"restore", "--data-dir", dataDir, "--rollback-manifest"}
	catalog := filepath.Join(filepath.Dir(manifest), "catalog.db")
	if err := os.Rename(catalog, catalog+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := runWithOutput(ctx, append(args, manifest), io.Discard); err == nil || !strings.Contains(err.Error(), "backup manifest entry catalog") {
		t.Errorf("migration manifest with missing catalog payload: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(dataDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed verification created the target's parent: %v", err)
	}
	if err := os.Rename(catalog+".saved", catalog); err != nil {
		t.Fatal(err)
	}
	printed := false
	out := checkedOutput(func() {
		printed = true
		if err := refuseServerLock(dataDir); !errors.Is(err, errOfflineServerRunning) {
			t.Errorf("migration rollback lost its lock before reporting success: %v", err)
		}
	})
	if err := runWithOutput(ctx, append(args, manifest), out); err != nil {
		t.Fatal(err)
	}
	if !printed {
		t.Fatal("migration rollback did not report success")
	}
	for _, name := range []string{"catalog.db", "events.db"} {
		//nolint:gosec // both directories belong to this test and names are fixed.
		want, err := os.ReadFile(filepath.Join(filepath.Dir(manifest), name))
		if err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // both directories belong to this test and names are fixed.
		got, err := os.ReadFile(filepath.Join(dataDir, "db", name))
		if err != nil || !sqliteFilesEqualIgnoringJournalHeader(got, want) {
			t.Errorf("restored %s differs from migration snapshot: %v", name, err)
		}
	}
}

func legacyRestoreManifest(t *testing.T, envelope, keyText string) string {
	t.Helper()
	key, err := backupcore.ParseBackupKey(keyText)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "legacy")
	if _, err := backupcore.OpenDirectory(t.Context(), key, envelope, dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "manifest.json")
	//nolint:gosec // path is confined to this test's temporary directory.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["restoreInstructionsVersion"] = json.RawMessage("1")
	delete(manifest, "operationalFiles")
	raw, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storecore.VerifyBackupManifest(t.Context(), path); err != nil {
		t.Fatalf("verify legacy fixture: %v", err)
	}
	return path
}

func TestRestoreCommandCreatesMissingTarget(t *testing.T) {
	manifest, _, key := restoreFailureFixture(t)
	dataDir := filepath.Join(t.TempDir(), "missing", "data")
	var out bytes.Buffer
	if err := restore(t.Context(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "db", "catalog.db")); err != nil {
		t.Fatalf("restored catalog missing: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "restored "+dataDir {
		t.Fatalf("restore output = %q, want the new target without a rollback copy", got)
	}
	if snapshots := restoreRecoveryPaths(t, dataDir, ".pre-restore-"); len(snapshots) != 0 {
		t.Fatalf("restore kept a lock-only snapshot: %v", snapshots)
	}
}

func TestRestoreFailureRestoresExistingEmptyDataDirectory(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	if err := os.Remove(filepath.Join(dataDir, "original")); err != nil {
		t.Fatalf("empty live data directory: %v", err)
	}
	restoreFailure := errors.New("injected restore failure")
	oldRestoreBackup := restoreBackupFn
	restoreBackupFn = partialThenFailingRestore(restoreFailure)
	t.Cleanup(func() { restoreBackupFn = oldRestoreBackup })

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, restoreFailure) {
		t.Fatalf("restore err = %v, want injected failure", err)
	}
	entries, readErr := os.ReadDir(dataDir)
	if readErr != nil || len(entries) != 1 || entries[0].Name() != serverLockName {
		t.Fatalf("restored empty data directory entries=%v err=%v", entries, readErr)
	}
	failed := restoreRecoveryPaths(t, dataDir, ".failed-restore-")
	if len(failed) != 1 {
		t.Fatalf("failed restore recovery paths = %v, want one", failed)
	}
	if _, statErr := os.Stat(filepath.Join(failed[0], "partial-restore")); statErr != nil {
		t.Fatalf("failed restore was not preserved: %v", statErr)
	}
	if !strings.Contains(err.Error(), dataDir) || !strings.Contains(err.Error(), failed[0]) {
		t.Fatalf("restore err omits recovery paths: %v", err)
	}
}

func TestRestoreSnapshotSyncFailureRollsBackDurably(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	syncFailure := errors.New("injected snapshot sync failure")
	oldRestoreBackup := restoreBackupFn
	oldSync := syncRestoreDataDirRoot
	restoreCalled := false
	restoreBackupFn = func(context.Context, string, string) error {
		restoreCalled = true
		return nil
	}
	syncCalls := 0
	syncRestoreDataDirRoot = func(path string) error {
		syncCalls++
		if syncCalls == 1 {
			return syncFailure
		}
		return oldSync(path)
	}
	t.Cleanup(func() {
		restoreBackupFn = oldRestoreBackup
		syncRestoreDataDirRoot = oldSync
	})

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, syncFailure) {
		t.Fatalf("restore err = %v, want snapshot sync failure", err)
	}
	if restoreCalled {
		t.Fatal("restore ran after snapshot durability failed")
	}
	if syncCalls != 2 {
		t.Fatalf("parent sync calls = %d, want snapshot attempt plus rollback sync", syncCalls)
	}
	// #nosec G304 -- dataDir is the test's own t.TempDir()-rooted live path.
	original, readErr := os.ReadFile(filepath.Join(dataDir, "original"))
	if readErr != nil || string(original) != "original live bytes" {
		t.Fatalf("original after snapshot rollback = %q err=%v", original, readErr)
	}
	if snapshots := restoreRecoveryPaths(t, dataDir, ".pre-restore-"); len(snapshots) != 0 {
		t.Fatalf("snapshot rollback left recovery paths: %v", snapshots)
	}
}

func TestRestoreFailureWithoutPartialTargetRestoresOriginal(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	restoreFailure := errors.New("injected pre-publish restore failure")
	oldRestoreBackup := restoreBackupFn
	restoreBackupFn = func(context.Context, string, string) error { return restoreFailure }
	t.Cleanup(func() { restoreBackupFn = oldRestoreBackup })

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, restoreFailure) {
		t.Fatalf("restore err = %v, want injected failure", err)
	}
	// #nosec G304 -- dataDir is the test's own t.TempDir()-rooted live path.
	original, readErr := os.ReadFile(filepath.Join(dataDir, "original"))
	if readErr != nil || string(original) != "original live bytes" {
		t.Fatalf("restored original = %q err=%v", original, readErr)
	}
	if !strings.Contains(err.Error(), dataDir) || !strings.Contains(err.Error(), "no failed restore directory") {
		t.Fatalf("restore err omits recovery status: %v", err)
	}
	if failed := restoreRecoveryPaths(t, dataDir, ".failed-restore-"); len(failed) != 0 {
		t.Fatalf("unexpected failed restore recovery paths: %v", failed)
	}
}

func TestRestoreRollbackSyncFailureReportsPreservedPaths(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	restoreFailure := errors.New("injected restore failure")
	rollbackSyncFailure := errors.New("injected rollback sync failure")
	oldRestoreBackup := restoreBackupFn
	oldSync := syncRestoreDataDirRoot
	restoreBackupFn = partialThenFailingRestore(restoreFailure)
	syncCalls := 0
	syncRestoreDataDirRoot = func(path string) error {
		syncCalls++
		if syncCalls == 2 {
			return rollbackSyncFailure
		}
		return oldSync(path)
	}
	t.Cleanup(func() {
		restoreBackupFn = oldRestoreBackup
		syncRestoreDataDirRoot = oldSync
	})

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, restoreFailure) || !strings.Contains(err.Error(), rollbackSyncFailure.Error()) {
		t.Fatalf("restore err = %v, want restore and rollback sync failures", err)
	}
	if _, present, err := restorestage.ReadJournal(dataDir); err != nil || !present {
		t.Fatalf("restore journal after undurable rollback: present=%t err=%v", present, err)
	}
	failed := restoreRecoveryPaths(t, dataDir, ".failed-restore-")
	if len(failed) != 1 {
		t.Fatalf("failed restore recovery paths = %v, want one", failed)
	}
	if !strings.Contains(err.Error(), dataDir) || !strings.Contains(err.Error(), failed[0]) {
		t.Fatalf("restore err omits preserved paths: %v", err)
	}
	// #nosec G304 -- dataDir is the test's own t.TempDir()-rooted live path.
	original, readErr := os.ReadFile(filepath.Join(dataDir, "original"))
	if readErr != nil || string(original) != "original live bytes" {
		t.Fatalf("restored original = %q err=%v", original, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(failed[0], "partial-restore")); statErr != nil {
		t.Fatalf("failed restore recovery directory missing: %v", statErr)
	}
}

func TestRestoreRollbackFailureReportsBothPreservedDirectories(t *testing.T) {
	manifest, dataDir, key := restoreFailureFixture(t)
	restoreFailure := errors.New("injected restore failure")
	rollbackFailure := errors.New("injected rollback failure")
	oldRestoreBackup := restoreBackupFn
	oldRename := renameRestoreDataDir
	restoreBackupFn = partialThenFailingRestore(restoreFailure)
	renameCalls := 0
	renameRestoreDataDir = func(source, target string) error {
		renameCalls++
		if renameCalls == 3 {
			return rollbackFailure
		}
		// #nosec G703 -- source and target are the restore command's own
		// t.TempDir()-rooted data directory and its sibling recovery paths.
		return os.Rename(source, target)
	}
	t.Cleanup(func() {
		restoreBackupFn = oldRestoreBackup
		renameRestoreDataDir = oldRename
	})

	err := restore(context.Background(), []string{"--manifest", manifest, "--data-dir", dataDir, "--key", key}, io.Discard)
	if !errors.Is(err, restoreFailure) {
		t.Fatalf("restore err = %v, want injected restore failure", err)
	}
	if !strings.Contains(err.Error(), rollbackFailure.Error()) {
		t.Fatalf("restore err = %v, want rollback failure", err)
	}
	snapshots := restoreRecoveryPaths(t, dataDir, ".pre-restore-")
	failed := restoreRecoveryPaths(t, dataDir, ".failed-restore-")
	if len(snapshots) != 1 || len(failed) != 1 {
		t.Fatalf("recovery paths snapshots=%v failed=%v, want one of each", snapshots, failed)
	}
	if !strings.Contains(err.Error(), snapshots[0]) || !strings.Contains(err.Error(), failed[0]) {
		t.Fatalf("restore err omits preserved paths: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(snapshots[0], "original")); statErr != nil {
		t.Fatalf("original recovery directory missing: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(failed[0], "partial-restore")); statErr != nil {
		t.Fatalf("failed restore recovery directory missing: %v", statErr)
	}
}

// partialThenFailingRestore stubs restoreBackupFn so it writes a partial
// restore into the target data directory and then fails, exercising the
// rollback path. target is always this test binary's own t.TempDir()-rooted
// data directory, supplied by restoreFailureFixture via the --data-dir flag.
func partialThenFailingRestore(restoreFailure error) func(context.Context, string, string) error {
	return func(_ context.Context, _, target string) error {
		// #nosec G703 G304 -- target is the test's own t.TempDir()-rooted data
		// directory; no manifest- or archive-derived component reaches it.
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		// #nosec G703 G304 -- same t.TempDir()-rooted target as above.
		if err := os.WriteFile(filepath.Join(target, "partial-restore"), []byte("failed restore bytes"), 0o600); err != nil {
			return err
		}
		return restoreFailure
	}
}

func restoreFailureFixture(t *testing.T) (string, string, string) {
	t.Helper()
	ctx := context.Background()
	backupDir := t.TempDir()
	sourceDir := t.TempDir()
	source, err := storecore.Open(ctx, sourceDir, storecore.Options{
		SeedDevelopmentData: true,
		AllowedRoots:        []string{backupDir},
	})
	if err != nil {
		t.Fatalf("open backup source: %v", err)
	}
	source.SetSnapshotSealer(backupcore.NewDirectorySealer(sourceDir))
	result, err := source.Backup(ctx, backupDir)
	if err != nil {
		_ = source.Close()
		t.Fatalf("backup source: %v", err)
	}
	escrow, err := backupcore.ReadBootstrapEscrow(sourceDir)
	if err != nil {
		_ = source.Close()
		t.Fatalf("read backup key escrow: %v", err)
	}
	if err := source.Close(); err != nil {
		t.Fatalf("close backup source: %v", err)
	}
	dataDir := filepath.Join(t.TempDir(), "live")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir live data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "original"), []byte("original live bytes"), 0o600); err != nil {
		t.Fatalf("write original live data: %v", err)
	}
	return result.Manifest, dataDir, escrow.Key.Display()
}

func restoreRecoveryPaths(t *testing.T, dataDir, marker string) []string {
	t.Helper()
	paths, err := filepath.Glob(dataDir + marker + "*")
	if err != nil {
		t.Fatalf("glob restore recovery paths: %v", err)
	}
	return paths
}

func inspectTestEnvelope(t *testing.T, plaintext []byte) (backupcore.BackupKey, []byte) {
	t.Helper()

	key, err := backupcore.MintBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	bucket := &inspectMemoryBucket{objects: make(map[string][]byte)}
	if err := backupcore.NewService(bucket).Backup(context.Background(), key, "inspect-fixture", bytes.NewReader(plaintext)); err != nil {
		t.Fatal(err)
	}
	if len(bucket.objects) != 1 {
		t.Fatalf("backup objects = %d, want 1", len(bucket.objects))
	}
	for _, object := range bucket.objects {
		return key, object
	}
	t.Fatal("backup object missing")
	return backupcore.BackupKey{}, nil
}

func inspectTestEnvelopeV1(t *testing.T, key backupcore.BackupKey, plaintext []byte) []byte {
	t.Helper()

	dek, err := libencrypt.NewRandomKey()
	if err != nil {
		t.Fatal(err)
	}
	defer libencrypt.ZeroKey(dek)
	keyBytes := key.Bytes()
	defer libencrypt.ZeroKey(keyBytes)
	wrapped, err := libencrypt.AEADWrap(keyBytes, dek)
	if err != nil {
		t.Fatal(err)
	}
	var envelope bytes.Buffer
	envelope.WriteString("BBK1")
	envelope.WriteByte(1)
	//nolint:gosec // test fixture: wrapped test key length is intentionally encoded in the uint16 wire field.
	if err := binary.Write(&envelope, binary.BigEndian, uint16(len(wrapped))); err != nil {
		t.Fatal(err)
	}
	envelope.Write(wrapped)
	if err := libencrypt.EncryptStream(&envelope, bytes.NewReader(plaintext), dek); err != nil {
		t.Fatal(err)
	}
	return envelope.Bytes()
}

type inspectMemoryBucket struct {
	objects map[string][]byte
}

func (b *inspectMemoryBucket) Put(_ context.Context, key string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	b.objects[key] = data
	return nil
}

func (b *inspectMemoryBucket) Get(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := b.objects[key]
	if !ok {
		return nil, backupcore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (b *inspectMemoryBucket) Delete(_ context.Context, key string) error {
	delete(b.objects, key)
	return nil
}

func (b *inspectMemoryBucket) List(_ context.Context, prefix string) ([]string, error) {
	var keys []string
	for key := range b.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// sqliteFilesEqualIgnoringJournalHeader compares two SQLite files byte for
// byte except the header fields a WAL-mode open rewrites: the file format
// versions (offsets 18-19), the change counter (24-27) and the
// version-valid-for number (92-95).
func sqliteFilesEqualIgnoringJournalHeader(got, want []byte) bool {
	if len(got) != len(want) || len(got) < 100 {
		return bytes.Equal(got, want)
	}
	masked := func(b []byte) []byte {
		c := bytes.Clone(b)
		for _, r := range [][2]int{{18, 20}, {24, 28}, {92, 96}} {
			clear(c[r[0]:r[1]])
		}
		return c
	}
	return bytes.Equal(masked(got), masked(want))
}
