package offlinepack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/store"
)

func TestReclaimWatchedHonorsOptInAndPartialPacks(t *testing.T) {
	svc, authService, st, clock := newFixture(t)
	ctx := context.Background()
	scope := scopeFor(t, authService, "session-revealed")

	singlePack, err := svc.BuildPack(ctx, scope, BuildPackRequest{
		TargetKind: TargetKindMedia,
		TargetRef:  "media-alpha",
	})
	if err != nil {
		t.Fatalf("BuildPack(single): %v", err)
	}
	multiPack, err := svc.BuildPack(ctx, scope, BuildPackRequest{
		TargetKind: TargetKindMedia,
		TargetRef:  "media-alpha,media-archive",
	})
	if err != nil {
		t.Fatalf("BuildPack(multi): %v", err)
	}

	// Mark only media-alpha watched.
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID:       scope.ProfileID,
		MediaID:         "media-alpha",
		PositionSeconds: 120,
		DurationSeconds: 120,
	}, true, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
		t.Fatalf("UpsertPlaybackProgress(media-alpha): %v", err)
	}

	// Default-off: scheduled sweep does nothing until profile opts in.
	if n, err := svc.HandleReclaimWatchedJob(ctx); err != nil || n != 0 {
		t.Fatalf("default-off HandleReclaimWatchedJob = %d, %v; want 0, nil", n, err)
	}

	if err := st.SetClientPref(ctx, scope.ProfileID, store.ProfileOfflinePackReclaimWatchedPrefKey, "on", clock()); err != nil {
		t.Fatalf("SetClientPref(on): %v", err)
	}

	// With opt-in active, singlePack (all watched) is revoked & swept; multiPack (media-archive unwatched) stays ready.
	n, err := svc.HandleReclaimWatchedJob(ctx)
	if err != nil || n != 1 {
		t.Fatalf("first HandleReclaimWatchedJob = %d, %v; want 1, nil", n, err)
	}

	gotSingle, err := st.OfflinePackByID(ctx, singlePack.ID, scope.ProfileID)
	if err != nil {
		t.Fatalf("OfflinePackByID(single): %v", err)
	}
	if gotSingle.State != store.OfflinePackRevoked {
		t.Fatalf("singlePack state = %q, want %q", gotSingle.State, store.OfflinePackRevoked)
	}
	if _, err := os.Stat(filepath.Join(svc.packRoot, string(singlePack.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reclaimed pack directory still exists: %v", err)
	}

	gotMulti, err := st.OfflinePackByID(ctx, multiPack.ID, scope.ProfileID)
	if err != nil {
		t.Fatalf("OfflinePackByID(multi): %v", err)
	}
	if gotMulti.State != store.OfflinePackReady {
		t.Fatalf("multiPack state = %q, want %q", gotMulti.State, store.OfflinePackReady)
	}
	if _, err := os.Stat(filepath.Join(svc.packRoot, string(multiPack.ID))); err != nil {
		t.Fatalf("partial pack directory missing: %v", err)
	}

	// Marking the remaining item watched allows reclamation of multiPack.
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID:       scope.ProfileID,
		MediaID:         "media-archive",
		PositionSeconds: 120,
		DurationSeconds: 120,
	}, true, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
		t.Fatalf("UpsertPlaybackProgress(media-archive): %v", err)
	}

	n, err = svc.HandleReclaimWatchedJob(ctx)
	if err != nil || n != 1 {
		t.Fatalf("second HandleReclaimWatchedJob = %d, %v; want 1, nil", n, err)
	}
	gotMulti, err = st.OfflinePackByID(ctx, multiPack.ID, scope.ProfileID)
	if err != nil {
		t.Fatalf("OfflinePackByID(multi after): %v", err)
	}
	if gotMulti.State != store.OfflinePackRevoked {
		t.Fatalf("multiPack state after all watched = %q, want %q", gotMulti.State, store.OfflinePackRevoked)
	}
	if _, err := os.Stat(filepath.Join(svc.packRoot, string(multiPack.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reclaimed multiPack directory still exists: %v", err)
	}

	// Idempotent repeat sweep does nothing.
	if n, err := svc.HandleReclaimWatchedJob(ctx); err != nil || n != 0 {
		t.Fatalf("idempotent HandleReclaimWatchedJob = %d, %v; want 0, nil", n, err)
	}
}

func TestReclaimWatchedConcurrency(t *testing.T) {
	svc, authService, st, clock := newFixture(t)
	ctx := context.Background()
	scope := scopeFor(t, authService, "session-default")

	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{
		TargetKind: TargetKindMedia,
		TargetRef:  "media-alpha",
	})
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID:       scope.ProfileID,
		MediaID:         "media-alpha",
		PositionSeconds: 100,
		DurationSeconds: 100,
	}, true, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
		t.Fatalf("UpsertPlaybackProgress: %v", err)
	}
	if err := st.SetClientPref(ctx, scope.ProfileID, store.ProfileOfflinePackReclaimWatchedPrefKey, "on", clock()); err != nil {
		t.Fatalf("SetClientPref: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				if _, err := svc.ReclaimWatched(ctx, scope.ProfileID); err != nil {
					t.Errorf("ReclaimWatched: %v", err)
				}
				return
			}
			if _, err := svc.ReclaimWatchedDue(ctx); err != nil {
				t.Errorf("ReclaimWatchedDue: %v", err)
			}
		}(i)
	}
	wg.Wait()

	got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
	if err != nil {
		t.Fatalf("OfflinePackByID: %v", err)
	}
	if got.State != store.OfflinePackRevoked {
		t.Fatalf("pack state = %q, want %q", got.State, store.OfflinePackRevoked)
	}
}
