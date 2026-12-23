package offlinepack

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// volume is a pack volume of a fixed size: what is on it is no longer free.
func volume(capacity uint64) func(string) (uint64, error) {
	return func(root string) (uint64, error) {
		var used uint64
		err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			used += uint64(info.Size()) //nolint:gosec // file sizes are non-negative
			return nil
		})
		return capacity - min(used, capacity), err
	}
}

// The transcode's output is on disk already, so it must not be demanded of the
// free space a second time.
func TestStagedBytesAreNotReservedAgain(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	svc.freeBytes = volume(22 << 10)
	sources := []packBuildSource{{transcode: true}}
	r := &storageReservation{profile: "a", device: "x"}
	if err := svc.reserveStorage(t.Context(), r, 8<<10, 16<<10); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(svc.packRoot, "0000.src.mp4")
	svc.startWrite(r, dst, 8<<10)
	if err := os.WriteFile(dst, make([]byte, 10<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	sources[0].transcoded, sources[0].size = true, 10<<10
	if err := svc.growStorage(t.Context(), r, 10<<10, sources, QualityMedium); err != nil {
		t.Fatalf("10 KiB to seal with 12 KiB free: %v", err)
	}
	if got := r.pendingDisk(); got != packFileSize(10<<10) {
		t.Fatalf("pending = %d, want only the sealed file", got)
	}
}

// Another build's partly written file has left the free space and its claim.
func TestPartlyWrittenFilesAreNotReservedAgain(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	if err := os.MkdirAll(svc.packRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	svc.freeBytes = volume(100)
	first := &storageReservation{profile: "a", device: "x"}
	second := &storageReservation{profile: "b", device: "y"}
	if err := svc.reserveStorage(t.Context(), first, 60, 60); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(svc.packRoot, "partial")
	svc.startWrite(first, path, 60)
	if err := os.WriteFile(path, make([]byte, 50), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.reserveStorage(t.Context(), second, 40, 40); err != nil {
		t.Fatalf("50 free, 10 still owed to the first build: %v", err)
	}
	svc.releaseStorage(second)
	if err := os.WriteFile(path, make([]byte, 60), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.finishWrite(first)
	if err := svc.reserveStorage(t.Context(), second, 40, 40); err != nil {
		t.Fatalf("first build fully written: %v", err)
	}
}

// Disk admission counts the BFOP framing; the quotas count plaintext.
func TestFreeSpaceCountsStoredSize(t *testing.T) {
	const plaintext = 17 // bytes-media-alpha
	stored, err := BFOPFileSize(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []uint64{stored - 1, stored} {
		svc, authService, _, _ := newFixture(t)
		svc.SetStorageQuota(StorageQuota{Global: plaintext})
		svc.freeBytes = volume(free)
		_, err := svc.BuildPack(context.Background(), scopeFor(t, authService, "session-default"),
			BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
		if free < stored && !errors.Is(err, ErrStorageFull) {
			t.Fatalf("%d free for a %d byte file: err = %v, want ErrStorageFull", free, stored, err)
		}
		if free == stored && err != nil {
			t.Fatalf("%d free: %v", free, err)
		}
	}
}

// A whole transcoding build fits a volume that holds its staged and sealed
// files, though its transcode beat the estimate.
func TestTranscodeBuildFitsItsActualPeak(t *testing.T) {
	const output = 100
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	svc.SetTranscoder((&fakeTranscoder{out: map[string][]byte{QualityMedium: make([]byte, output)}}).transcode)
	svc.freeBytes = volume(output + packFileSize(output))
	if _, err := svc.BuildPack(context.Background(), scopeFor(t, authService, "session-default"),
		BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha", Quality: QualityMedium}); err != nil {
		t.Fatal(err)
	}
}
