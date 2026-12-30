package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inspectingSealer runs inspect before the real seal, at the point a crash
// would freeze whatever plaintext the backup has staged.
type inspectingSealer struct {
	SnapshotSealer
	inspect func(sourceDir, envelopePath string) error
}

func (s inspectingSealer) SealDirectory(ctx context.Context, sourceDir, envelopePath string) (string, error) {
	if err := s.inspect(sourceDir, envelopePath); err != nil {
		return "", err
	}
	return s.SnapshotSealer.SealDirectory(ctx, sourceDir, envelopePath)
}

func openStagingTestStore(t *testing.T, dest string) (*Store, string) {
	t.Helper()
	dataDir := migratedDataDir(t)
	st, err := Open(context.Background(), dataDir, Options{SeedDevelopmentData: true, AllowedRoots: []string{dest}})
	if err != nil {
		t.Fatal(err)
	}
	installBackupTestSealer(st, dataDir)
	t.Cleanup(func() { _ = st.Close() })
	return st, dataDir
}

func treeFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error { // #nosec G703 -- root is a test-owned directory.
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestBackupNeverStagesPlaintextOnDestination(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dest := t.TempDir()
	st, dataDir := openStagingTestStore(t, dest)
	canonicalDest, err := filepath.EvalSymlinks(dest)
	if err != nil {
		t.Fatal(err)
	}
	crash := errors.New("injected crash while sealing")
	inspected := false
	st.SetSnapshotSealer(inspectingSealer{SnapshotSealer: st.snapshotSealer, inspect: func(sourceDir, envelopePath string) error {
		inspected = true
		if pathWithinRoot(canonicalDest, sourceDir) {
			t.Errorf("plaintext snapshot %s is staged on the destination %s", sourceDir, canonicalDest)
		}
		if len(treeFiles(t, sourceDir)) == 0 {
			t.Errorf("plaintext snapshot %s is empty", sourceDir)
		}
		if files := treeFiles(t, canonicalDest); len(files) != 0 {
			t.Errorf("destination holds files before the envelope is sealed: %v", files)
		}
		if !pathWithinRoot(canonicalDest, envelopePath) {
			t.Errorf("envelope %s is outside the destination", envelopePath)
		}
		return crash
	}})
	if _, err := st.Backup(ctx, dest); !errors.Is(err, crash) {
		t.Fatalf("Backup = %v, want the injected crash", err)
	}
	if !inspected {
		t.Fatal("sealer was never reached")
	}
	if files := treeFiles(t, canonicalDest); len(files) != 0 {
		t.Fatalf("destination after a failed seal = %v, want no files", files)
	}
	if files := treeFiles(t, filepath.Join(dataDir, backupStagingDirName)); len(files) != 0 {
		t.Fatalf("data-dir staging after a failed seal = %v, want it cleaned", files)
	}
}

func TestBackupPublishesOnlyCiphertextAndCleansStaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dest := t.TempDir()
	st, dataDir := openStagingTestStore(t, dest)
	result, err := st.Backup(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	set := filepath.Base(result.Directory)
	got := treeFiles(t, dest)
	want := []string{filepath.Join(set, backupReceiptBasename), filepath.Join(set, backupEnvelopeBasename)}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("destination = %v, want only %v", got, want)
	}
	staging := filepath.Join(dataDir, backupStagingDirName)
	info, err := os.Stat(staging)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("staging root mode = %v, want 0700", info.Mode().Perm())
	}
	if files := treeFiles(t, staging); len(files) != 0 {
		t.Fatalf("data-dir staging after backup = %v, want empty", files)
	}
}

// plantStaging leaves what a crashed backup would: a staging directory holding
// a plaintext secret.
func plantStaging(t *testing.T, dir string) string {
	t.Helper()
	staged := filepath.Join(dir, backupStagingPrefix+"crashed")
	if err := os.MkdirAll(filepath.Join(staged, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "secrets", "stream-token.key"), []byte("plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	return staged
}

func TestLeftoverBackupStagingIsRemovedByBackupPruneAndStartup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		sweep func(st *Store, dest string) error
	}{
		{"backup", func(st *Store, dest string) error { _, err := st.Backup(ctx, dest); return err }},
		{"prune", func(st *Store, dest string) error { _, err := st.PruneBackups(ctx, dest, 1); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := t.TempDir()
			st, dataDir := openStagingTestStore(t, dest)
			legacy := plantStaging(t, dest)
			if err := os.MkdirAll(filepath.Join(dataDir, backupStagingDirName), 0o700); err != nil {
				t.Fatal(err)
			}
			crashed := plantStaging(t, filepath.Join(dataDir, backupStagingDirName))
			keep := filepath.Join(dest, "operator-notes.txt")
			if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := tc.sweep(st, dest); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{legacy, crashed} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("leftover staging %s survived: %v", path, err)
				}
			}
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("unrelated destination file removed: %v", err)
			}
		})
	}
	t.Run("startup", func(t *testing.T) {
		st, dataDir := openStagingTestStore(t, t.TempDir())
		if err := os.MkdirAll(filepath.Join(dataDir, backupStagingDirName), 0o700); err != nil {
			t.Fatal(err)
		}
		crashed := plantStaging(t, filepath.Join(dataDir, backupStagingDirName))
		if err := st.ClearBackupStaging(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(crashed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("leftover staging survived startup sweep: %v", err)
		}
	})
}

func TestBackupStagingSweepNeverFollowsSymlinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dest := t.TempDir()
	st, dataDir := openStagingTestStore(t, dest)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	destLink := filepath.Join(dest, backupStagingPrefix+"link")
	if err := os.Symlink(outside, destLink); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, backupStagingDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	stagingLink := filepath.Join(dataDir, backupStagingDirName, "link")
	if err := os.Symlink(outside, stagingLink); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PruneBackups(ctx, dest, 1); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{destLink, stagingLink} {
		if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staging symlink %s survived: %v", link, err)
		}
	}
	got, err := os.ReadFile(victim) // #nosec G304 -- victim is inside a test temp directory.
	if err != nil || string(got) != "keep" {
		t.Fatalf("sweep followed a symlink out of its root: %q, %v", got, err)
	}
}

func TestBackupRefusesDestinationInsideStaging(t *testing.T) {
	t.Parallel()
	st, dataDir := openStagingTestStore(t, t.TempDir())
	_, err := st.Backup(context.Background(), filepath.Join(dataDir, backupStagingDirName, "sets"))
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("Backup into the staging root = %v, want a validation error", err)
	}
}

func TestClearBackupStagingReportsUndeletablePlaintext(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	st, dataDir := openStagingTestStore(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(dataDir, backupStagingDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	crashed := plantStaging(t, filepath.Join(dataDir, backupStagingDirName))
	locked := filepath.Join(crashed, "secrets")
	if err := os.Chmod(locked, 0o500); err != nil { // #nosec G302 -- test directory made unwritable to block removal.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) // #nosec G302 -- restores the test directory's default mode.
	if err := st.ClearBackupStaging(); err == nil || !strings.Contains(err.Error(), "plaintext backup staging") {
		t.Fatalf("ClearBackupStaging = %v, want an error naming the plaintext staging", err)
	}
	if err := os.Chmod(locked, 0o700); err != nil { // #nosec G302 -- restores the test directory's default mode.
		t.Fatal(err)
	}
	if err := st.ClearBackupStaging(); err != nil {
		t.Fatalf("ClearBackupStaging after repair: %v", err)
	}
	if _, err := os.Lstat(crashed); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging survived the repaired sweep: %v", err)
	}
}
