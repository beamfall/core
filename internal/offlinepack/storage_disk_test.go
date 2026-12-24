package offlinepack

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	svc.transcodeHeadroom = output
	if _, err := svc.BuildPack(context.Background(), scopeFor(t, authService, "session-default"),
		BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha", Quality: QualityMedium}); err != nil {
		t.Fatal(err)
	}
}

// A transcode with no estimate is claimed before it starts and cancelled when
// it outgrows the free space, instead of filling the volume first.
func TestUnestimatedTranscodeIsCappedByFreeSpace(t *testing.T) {
	const reserve, headroom, capacity, step = 1 << 20, 32 << 10, 1<<20 + 512<<10, 4 << 10
	for name, quota := range map[string]StorageQuota{
		"free space": {MinFreeBytes: reserve},
		"quota":      {Global: 64 << 10},
	} {
		t.Run(name, func(t *testing.T) {
			svc, authService, st, _ := newFixture(t)
			setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
			svc.SetStorageQuota(quota)
			svc.freeBytes = volume(capacity)
			svc.transcodeHeadroom, svc.transcodePoll = headroom, time.Millisecond
			written := 0
			svc.SetTranscoder(func(ctx context.Context, _, dst, _ string, _ []store.MediaFileStream, _ func(TranscodeProgress)) error {
				file, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // test path
				if err != nil {
					return err
				}
				defer func() { _ = file.Close() }()
				for written < capacity {
					n, err := file.Write(make([]byte, step))
					written += n
					if err != nil {
						return err
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(5 * time.Millisecond):
					}
				}
				return nil
			})
			_, err := svc.BuildPack(t.Context(), scopeFor(t, authService, "session-default"),
				BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha", Quality: QualityMedium})
			want := ErrStorageQuota
			if quota.MinFreeBytes != 0 {
				want = ErrStorageFull
			}
			if !errors.Is(err, want) {
				t.Fatalf("err = %v, want %v", err, want)
			}
			if written > capacity-reserve {
				t.Fatalf("wrote %d bytes into the reserve", written)
			}
		})
	}
}

// With no room for the headroom, an unestimated transcode never starts.
func TestUnestimatedTranscodeNeedsRoomBeforeItStarts(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	svc.freeBytes = volume(1 << 10)
	svc.transcodeHeadroom = 1 << 10
	fake := &fakeTranscoder{}
	svc.SetTranscoder(fake.transcode)
	_, err := svc.BuildPack(t.Context(), scopeFor(t, authService, "session-default"),
		BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha", Quality: QualityMedium})
	if !errors.Is(err, ErrStorageFull) || len(fake.calls) != 0 {
		t.Fatalf("err = %v, calls %v", err, fake.calls)
	}
}

// An encrypted transcode's staging framing is disk, not quota: one that fits
// the quota in plaintext must not be cancelled.
func TestEncryptedTranscodeQuotaCountsPlaintext(t *testing.T) {
	const output = 100 << 10
	svc, _, _, _ := newFixture(t)
	if err := os.MkdirAll(svc.packRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	svc.SetStorageQuota(StorageQuota{Global: output})
	svc.freeBytes = volume(1 << 20)
	svc.transcodeHeadroom, svc.transcodePoll = 1, time.Millisecond
	sources := []packBuildSource{{transcode: true, encrypted: true}}
	r := &storageReservation{profile: "a", device: "x"}
	path := filepath.Join(svc.packRoot, "0000.stage")
	err := svc.transcodeCapped(t.Context(), r, sources, 0, QualityMedium, path, 0, func(ctx context.Context) error {
		if err := os.WriteFile(path, make([]byte, stagedFileSize(output, true)), 0o600); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(100 * time.Millisecond):
			return nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.bytes != output {
		t.Fatalf("quota claim = %d, want %d", r.bytes, output)
	}
}

// afterCreate runs a hook once the pack row is committed.
type afterCreate struct {
	Store
	hook func()
}

func (s afterCreate) CreateOfflinePack(ctx context.Context, pack store.OfflinePack, items []store.OfflinePackItem, now time.Time) (store.OfflinePack, error) {
	created, err := s.Store.CreateOfflinePack(ctx, pack, items, now)
	s.hook()
	return created, err
}

// A build being published is counted once: as usage or as reserved, not both.
func TestPublicationIsNotCountedTwice(t *testing.T) {
	const size = 17 // bytes-media-alpha
	svc, authService, _, _ := newFixture(t)
	svc.SetStorageQuota(StorageQuota{Global: 2 * size})
	other := &storageReservation{profile: "other", device: "other"}
	result := make(chan error, 1)
	svc.store = afterCreate{Store: svc.store, hook: func() {
		go func() { result <- svc.reserveStorage(t.Context(), other, size, size) }()
		// Time for the reservation to run now, were it not held off.
		select {
		case err := <-result:
			result <- err
		case <-time.After(200 * time.Millisecond):
		}
	}}
	if _, err := svc.BuildPack(t.Context(), scopeFor(t, authService, "session-default"),
		BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatalf("reservation during publication: %v", err)
	}
}
