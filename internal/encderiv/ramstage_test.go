package encderiv

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// privateTempDir is t.TempDir without group or other access. t.TempDir's mode
// follows the umask, and under 0002 it is group-writable, which NewRAMStage
// refuses.
func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- a directory needs its execute bit
		t.Fatal(err)
	}
	return dir
}

func TestRAMStageBoundsReservations(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ram")
	stage, err := NewRAMStage(root, 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("root = %v, %v; want a private directory", info, err)
	}
	// One job of 4 MiB plus its overhead fits twice, not three times.
	dirA, releaseA, err := stage.Acquire(4 << 20)
	if err != nil {
		t.Fatal(err)
	}
	dirB, releaseB, err := stage.Acquire(4 << 20)
	if err != nil {
		t.Fatal(err)
	}
	if dirA == dirB || filepath.Dir(dirA) != root {
		t.Fatalf("job directories %q %q, want distinct children of %q", dirA, dirB, root)
	}
	if _, _, err := stage.Acquire(4 << 20); !errors.Is(err, ErrStageBudget) {
		t.Fatalf("third reservation = %v, want ErrStageBudget", err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "0001"+StageSuffix), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	releaseA()
	releaseA() // idempotent: a second call must not return the room twice
	if _, err := os.Stat(dirA); !os.IsNotExist(err) {
		t.Fatalf("released job directory still exists: %v", err)
	}
	dirC, releaseC, err := stage.Acquire(4 << 20)
	if err != nil {
		t.Fatalf("reservation after a release: %v", err)
	}
	if _, _, err := stage.Acquire(4 << 20); !errors.Is(err, ErrStageBudget) {
		t.Fatalf("a double release returned room twice: %v", err)
	}
	releaseB()
	releaseC()
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("RAM staging left %d entries", len(entries))
	}
	_ = dirC
}

func TestRAMStageRefusesUnboundedAndOversizedJobs(t *testing.T) {
	stage, err := NewRAMStage(privateTempDir(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := stage.Acquire(0); err == nil {
		t.Fatal("an unbounded job was admitted")
	}
	if _, _, err := stage.Acquire(1 << 30); !errors.Is(err, ErrStageBudget) {
		t.Fatalf("oversized job = %v, want ErrStageBudget", err)
	}
}

func TestNewRAMStageValidatesItsRoot(t *testing.T) {
	base := t.TempDir()
	if _, err := NewRAMStage("relative/dir", 1); err == nil {
		t.Fatal("accepted a relative directory")
	}
	if _, err := NewRAMStage(base, 0); err == nil {
		t.Fatal("accepted a zero budget")
	}
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRAMStage(link, 1); err == nil {
		t.Fatal("accepted a symlink")
	}
	loose := filepath.Join(base, "loose")
	if err := os.Mkdir(loose, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o777); err != nil { // #nosec G302 -- test intentionally sets 0777 to verify NewRAMStage rejects world-writable dir
		t.Fatal(err)
	}
	if _, err := NewRAMStage(loose, 1); err == nil {
		t.Fatal("accepted a directory writable by others")
	}
}

func TestRAMStageSweepRemovesLeftoverJobs(t *testing.T) {
	root := privateTempDir(t)
	stage, err := NewRAMStage(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(root, "job-crashed")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "0001"+StageSuffix), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "other")
	if err := os.Mkdir(keep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := stage.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("leftover job directory survived: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("sweep removed a directory that is not a job's: %v", err)
	}
}

// TestRunStagesOnRAMStageDirWithoutPlaintext: a job staged in a RAM stage's
// directory writes only ciphertext there, and leaves nothing once released.
func TestRunStagesOnRAMStageDirWithoutPlaintext(t *testing.T) {
	fx, job := newJobFixture(t)
	stage, err := NewRAMStage(privateTempDir(t), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	job.MaxBytes = 16 << 20
	dir, release, err := stage.Acquire(job.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	job.StageDir = dir
	result, err := Run(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	leaks, files, err := scanForPlaintext(fx.needles, stage.Root(), fx.tmpDir)
	if err != nil || len(leaks) > 0 || files == 0 {
		t.Fatalf("scan: %d files, leaks %v, err %v", files, leaks, err)
	}
	if err := result.Close(); err != nil {
		t.Fatal(err)
	}
	release()
	assertNoFiles(t, stage.Root(), fx.tmpDir)
}
