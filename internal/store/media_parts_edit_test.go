package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// partEditFixture imports two single-file Media (discs) with known durations.
func partEditFixture(t *testing.T, st *Store) (disc1, disc2 MediaID, fp1, fp2 string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	first := versionImport("library-local", filepath.Join(root, "Alpha.Film.mkv"), "Alpha Film")
	second := versionImport("library-local", filepath.Join(root, "Beta.Film.mkv"), "Beta Film")
	m1, _, err := st.ImportMediaFile(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	m2, _, err := st.ImportMediaFile(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if m1.ID == m2.ID {
		t.Fatalf("fixture Media grouped together: %s", m1.ID)
	}
	for id, secs := range map[MediaID]int{m1.ID: 3000, m2.ID: 2400} {
		if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET duration_seconds = ? WHERE id = ?`, secs, id); err != nil {
			t.Fatal(err)
		}
	}
	return m1.ID, m2.ID, first.ContentFingerprint, second.ContentFingerprint
}

// partOrder lists the live Part fingerprints of mediaID in playback order.
func partOrder(t *testing.T, st *Store, mediaID MediaID) []string {
	t.Helper()
	rows, err := st.catalogR.QueryContext(context.Background(), `
		SELECT content_fingerprint FROM media_file
		WHERE media_id = ? AND missing_at_ms IS NULL
		ORDER BY version_label, part_ordinal, rowid
	`, mediaID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fp string
		if err := rows.Scan(&fp); err != nil {
			t.Fatal(err)
		}
		out = append(out, fp)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func samePartOrder(got []string, want ...string) bool {
	return slices.Equal(got, want)
}

func mediaTrashed(t *testing.T, st *Store, id MediaID) bool {
	t.Helper()
	var trashed sql.NullInt64
	if err := st.catalogR.QueryRowContext(context.Background(),
		`SELECT trashed_at_ms FROM media WHERE id = ?`, id).Scan(&trashed); err != nil {
		t.Fatal(err)
	}
	return trashed.Valid
}

// TestCombineMediaOrdersPartsAndMapsResume: combining two discs yields one
// Media whose Parts play disc-then-track, whose resume point is mapped onto the
// combined timeline, and whose source is trashed but not restorable on its own.
func TestCombineMediaOrdersPartsAndMapsResume(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	disc1, disc2, fp1, fp2 := partEditFixture(t, st)
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: disc2, PositionSeconds: 600, DurationSeconds: 2400,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}

	batch, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if batch.ID == "" || batch.Kind != opKindCombineMedia {
		t.Fatalf("batch = %+v", batch)
	}
	if got := partOrder(t, st, disc1); !samePartOrder(got, fp1, fp2) {
		t.Fatalf("combined Parts = %v, want [%s %s]", got, fp1, fp2)
	}
	if !mediaTrashed(t, st, disc2) {
		t.Fatal("source Media was not trashed")
	}
	progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc1)
	if err != nil || !ok {
		t.Fatalf("combined progress ok=%v err=%v", ok, err)
	}
	if progress.PositionSeconds != 3600 {
		t.Fatalf("mapped resume = %d, want 3600 (3000 + 600)", progress.PositionSeconds)
	}
	var pinned int
	if err := st.catalogR.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM media_file WHERE media_id = ? AND part_pinned = 1`, disc1).Scan(&pinned); err != nil {
		t.Fatal(err)
	}
	if pinned != 2 {
		t.Fatalf("pinned Parts = %d, want 2", pinned)
	}
	if err := st.RestoreMedia(ctx, disc2, filter); !errors.Is(err, ErrRestoreMergedVersion) {
		t.Fatalf("RestoreMedia(combined source) = %v, want ErrRestoreMergedVersion", err)
	}
}

// TestCombineMediaUndoRestoresSource: undoing a combine returns each Part to
// its own Media and untrashes the source.
func TestCombineMediaUndoRestoresSource(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	disc1, disc2, fp1, fp2 := partEditFixture(t, st)
	batch, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := partOrder(t, st, disc1); !samePartOrder(got, fp1) {
		t.Fatalf("target Parts after undo = %v", got)
	}
	if got := partOrder(t, st, disc2); !samePartOrder(got, fp2) {
		t.Fatalf("source Parts after undo = %v", got)
	}
	if mediaTrashed(t, st, disc2) {
		t.Fatal("source Media still trashed after undo")
	}
}

// TestSplitMediaRestoresCombinedSource: splitting the second disc's Part back
// out restores the original source Media and its resume point.
func TestSplitMediaRestoresCombinedSource(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	disc1, disc2, fp1, fp2 := partEditFixture(t, st)
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: disc2, PositionSeconds: 600, DurationSeconds: 2400,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	batch, err := st.SplitMedia(ctx, disc1, []string{fp2}, filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if batch.Kind != opKindSplitMedia {
		t.Fatalf("batch = %+v", batch)
	}
	if got := partOrder(t, st, disc1); !samePartOrder(got, fp1) {
		t.Fatalf("kept Parts = %v", got)
	}
	if got := partOrder(t, st, disc2); !samePartOrder(got, fp2) {
		t.Fatalf("split Parts = %v, want the original source back", got)
	}
	if mediaTrashed(t, st, disc2) {
		t.Fatal("split Media is still trashed")
	}
	progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc2)
	if err != nil || !ok || progress.PositionSeconds != 600 {
		t.Fatalf("split progress = %+v ok=%v err=%v, want 600", progress, ok, err)
	}
	if _, err := st.SplitMedia(ctx, disc1, []string{fp1}, filter, time.Now()); err == nil {
		t.Fatal("splitting every Part out of a Media succeeded")
	}
}

// TestSplitMediaMapsCombinedResumeBackToReturnedSource: progress a Profile made
// on the combined Media inside the returned source's Parts maps back to the
// source; a position in another Part leaves the source's own resume point.
func TestSplitMediaMapsCombinedResumeBackToReturnedSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		position int
		want     int
	}{
		{"inside source parts", 3300, 300},
		{"outside source parts", 100, 600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			disc1, disc2, _, fp2 := partEditFixture(t, st)
			policy := ResumePolicy{Class: MediaClassVideo}
			if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
				ProfileID: "profile-default", MediaID: disc2, PositionSeconds: 600, DurationSeconds: 2400,
				UpdatedAt: time.Now().Add(-time.Hour),
			}, false, policy); err != nil {
				t.Fatal(err)
			}
			if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
				ProfileID: "profile-default", MediaID: disc1, PositionSeconds: tc.position, DurationSeconds: 5400,
				UpdatedAt: time.Now(),
			}, false, policy); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SplitMedia(ctx, disc1, []string{fp2}, filter, time.Now()); err != nil {
				t.Fatal(err)
			}
			progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc2)
			if err != nil || !ok || progress.PositionSeconds != tc.want {
				t.Fatalf("split progress = %+v ok=%v err=%v, want %d", progress, ok, err, tc.want)
			}
		})
	}
}

// TestReorderPartsChangesPlaybackOrderAndUndoes: reorder pins the new order,
// and undo puts the old order back.
func TestReorderPartsChangesPlaybackOrderAndUndoes(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	disc1, disc2, fp1, fp2 := partEditFixture(t, st)
	if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	batch, err := st.ReorderParts(ctx, disc1, []string{fp2, fp1}, filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := partOrder(t, st, disc1); !samePartOrder(got, fp2, fp1) {
		t.Fatalf("reordered Parts = %v", got)
	}
	if _, err := st.ReorderParts(ctx, disc1, []string{fp2}, filter, time.Now()); err == nil {
		t.Fatal("reorder naming only some Parts succeeded")
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := partOrder(t, st, disc1); !samePartOrder(got, fp1, fp2) {
		t.Fatalf("Parts after reorder undo = %v", got)
	}
}

// TestCombineMediaMapsLastSourceResumeWithUnknownRuntime: a source's resume
// point needs only the runtimes before it, so the last source maps onto the
// combined timeline even when its own runtime is not yet measured.
func TestCombineMediaMapsLastSourceResumeWithUnknownRuntime(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	disc1, disc2, _, _ := partEditFixture(t, st)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET duration_seconds = 0 WHERE id = ?`, disc2); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: disc2, PositionSeconds: 600, DurationSeconds: 2400,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc1)
	if err != nil || !ok {
		t.Fatalf("combined progress ok=%v err=%v; the resume point was dropped", ok, err)
	}
	if progress.PositionSeconds != 3600 || progress.Watched || progress.DurationSeconds != 0 && progress.DurationSeconds < progress.PositionSeconds {
		t.Fatalf("mapped resume = %+v, want position 3600 (3000 + 600), not watched, no runtime shorter than the position", progress)
	}
}

// TestCombineMediaKeepsUnplayedPartsUnwatched: a finished disc one combined
// with a disc two the Profile never played resumes at disc two, and only two
// finished discs make a finished Media.
func TestCombineMediaKeepsUnplayedPartsUnwatched(t *testing.T) {
	for _, tc := range []struct {
		name        string
		disc2       *PlaybackProgress
		finishDisc2 bool
		watched     bool
	}{
		{name: "disc two never played"},
		{name: "disc two begun before disc one was finished", disc2: &PlaybackProgress{PositionSeconds: 600, DurationSeconds: 2400}},
		{name: "both finished", disc2: &PlaybackProgress{DurationSeconds: 2400}, finishDisc2: true, watched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			disc1, disc2, _, _ := partEditFixture(t, st)
			policy := ResumePolicy{Class: MediaClassVideo}
			if tc.disc2 != nil {
				progress := *tc.disc2
				progress.ProfileID, progress.MediaID = "profile-default", disc2
				if err := st.UpsertPlaybackProgress(ctx, progress, tc.finishDisc2, policy); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Millisecond)
			}
			if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
				ProfileID: "profile-default", MediaID: disc1, PositionSeconds: 3000, DurationSeconds: 3000,
			}, true, policy); err != nil {
				t.Fatal(err)
			}
			if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, filter, time.Now()); err != nil {
				t.Fatal(err)
			}
			progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc1)
			if err != nil || !ok {
				t.Fatalf("combined progress ok=%v err=%v", ok, err)
			}
			if progress.Watched != tc.watched || progress.PlayCount != 1 || !tc.watched && (progress.PositionSeconds != 3000 || progress.DurationSeconds != 5400) {
				t.Fatalf("combined progress = %+v, want watched %v, one play, and unfinished Media resuming at 3000 of 5400", progress, tc.watched)
			}
			if err := st.rebuildEngagementProjections(ctx); err != nil {
				t.Fatalf("rebuild: %v", err)
			}
		})
	}
}

// TestCombineMediaWithUnknownRuntimeIsNotWatched: without the first disc's
// runtime there is no resume point to carry, but an unplayed disc two still
// keeps the combined Media from reading watched.
func TestCombineMediaWithUnknownRuntimeIsNotWatched(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	disc1, disc2, _, _ := partEditFixture(t, st)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET duration_seconds = 0 WHERE id = ?`, disc1); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: disc1}, true, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CombineMedia(ctx, disc1, []MediaID{disc2}, LibraryFilter{Revealed: true, AllLibraries: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", disc1)
	if err != nil || !ok || progress.Watched || progress.PositionSeconds != 0 || progress.PlayCount != 1 {
		t.Fatalf("combined progress = %+v ok=%v err=%v, want unwatched from the start with one play", progress, ok, err)
	}
	if err := st.rebuildEngagementProjections(ctx); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
}
