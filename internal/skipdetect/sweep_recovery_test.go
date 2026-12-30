package skipdetect

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type retryDetector struct {
	fakeDetector
	calls     int
	permanent bool
	interrupt context.CancelFunc
}

func (d *retryDetector) Chapters(ctx context.Context, _ string) ([]ffmpeg.Chapter, error) {
	d.calls++
	if d.calls == 1 || d.permanent && d.calls == 3 {
		return nil, errors.New("private /secret/path")
	}
	if d.calls == 2 {
		d.interrupt()
		return nil, ctx.Err()
	}
	return nil, nil
}

func TestSweepRecovery(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(map[bool]string{false: "transient", true: "persistent"}[permanent], func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			lib, err := st.CreateUngrantedLibraryWithRoots(ctx, "Local", false, "", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			enable(t, st, lib.ID)
			seedVideo(t, st, lib.ID, "first", 100)
			seedVideo(t, st, lib.ID, "second", 100)
			ids, err := st.MediaIDsAfter(ctx, "", 10)
			if err != nil || len(ids) != 2 {
				t.Fatalf("fixture IDs = %v, %v", ids, err)
			}
			job, err := NewSweepJob(time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.EnqueueJob(ctx, job); err != nil {
				t.Fatal(err)
			}
			job, err = st.ClaimNextJob(ctx, "worker", nil, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}

			interrupted, cancel := context.WithCancel(ctx)
			defer cancel()
			detector := &retryDetector{permanent: permanent, interrupt: cancel}
			handle := SweepHandler(NewService(st, detector))
			job.Checkpoint = []byte(`{"version":1,"failed":9419,"detected":7}`)
			for _, run := range []context.Context{ctx, interrupted} {
				result, err := handle(run, job)
				if !errors.Is(err, jobs.ErrYielded) {
					t.Fatalf("expected retry yield, got %v, calls %d", err, detector.calls)
				}
				var cp sweepCheckpoint
				if err := json.Unmarshal(result.Checkpoint, &cp); err != nil || cp.LastID != "" || cp.Failed != 9419 || cp.Detected != 7 {
					t.Fatalf("advanced before retry: %s", result.Checkpoint)
				}
				job.Checkpoint = result.Checkpoint
			}
			result, err := handle(ctx, job)
			if err != nil || detector.calls != 4 {
				t.Fatalf("completion %v, calls %d", err, detector.calls)
			}
			var cp sweepCheckpoint
			if err := json.Unmarshal(result.Checkpoint, &cp); err != nil || cp.LastID != string(ids[1]) || cp.RetryID != "" || cp.Unmarked != cp.Detected-7 || cp.Skipped != 0 {
				t.Fatalf("cursor or classification: %s", result.Checkpoint)
			}
			persisted, err := st.Job(ctx, job.ID)
			if err != nil || !strings.Contains(persisted.Progress.Message, "legacy 9419") || strings.Contains(persisted.Progress.Message, "/secret") {
				t.Fatalf("progress %q, %v", persisted.Progress.Message, err)
			}
			if permanent {
				if cp.Failed != 9420 || cp.Detected != 8 || cp.Recovered != 0 || cp.Stages["chapters"] != 1 || len(cp.Stages) != 1 {
					t.Fatalf("persistent: %s", result.Checkpoint)
				}
			} else if cp.Failed != 9419 || cp.Detected != 9 || cp.Recovered != 1 || len(cp.Stages) != 0 {
				t.Fatalf("transient: %s", result.Checkpoint)
			}
		})
	}
}

func TestSweepSkipsMissingPrimary(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lib, err := st.CreateUngrantedLibraryWithRoots(ctx, "Local", false, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	enable(t, st, lib.ID)
	media, path := seedVideo(t, st, lib.ID, "unavailable", 100)
	if err := st.MarkMediaFileMissing(ctx, lib.ID, path); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PrimaryMediaFile(ctx, media.ID, serverFilter); !errors.Is(err, store.ErrNoPrimaryMediaFile) {
		t.Fatalf("expected absent primary, got %v", err)
	}
	ran, marked, err := NewService(st, &fakeDetector{}).sweepItem(ctx, media.ID)
	if ran || marked || err != nil {
		t.Fatalf("missing file: ran %t, marked %t, error %v", ran, marked, err)
	}
}

func TestSweepSkipsIneligibleRowsWithoutSpendingAnalysisBudget(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lib, err := st.CreateUngrantedLibraryWithRoots(ctx, "Disabled", false, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second", "third", "fourth", "fifth"} {
		seedVideo(t, st, lib.ID, name, 300)
	}
	job, err := NewSweepJob(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	job, err = st.ClaimNextJob(ctx, "worker", nil, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	result, err := SweepHandler(NewService(st, &fakeDetector{}))(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	var cp sweepCheckpoint
	if err := json.Unmarshal(result.Checkpoint, &cp); err != nil || cp.Skipped != 5 || cp.Detected != 5 || cp.Failed != 0 {
		t.Fatalf("unexpected checkpoint %s: %v", result.Checkpoint, err)
	}
}
