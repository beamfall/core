package scan

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/sourcehealth"
	"github.com/beamfall/core/internal/store"
)

func TestHandlerWithSourceHealth(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	now := time.Date(2026, time.December, 13, 12, 0, 0, 0, time.UTC)
	tracker := sourcehealth.NewTracker(sourcehealth.Options{
		Now: func() time.Time { return now },
	})

	root := t.TempDir()
	job, err := NewJob(JobRequest{
		ID:        "job-source-health",
		LibraryID: "lib-source-health",
		Root:      root,
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}
	req, err := requestFromJobPayload(job.Payload)
	if err != nil {
		t.Fatalf("requestFromJobPayload: %v", err)
	}
	sourceID := req.Root

	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("RemoveAll root: %v", err)
	}

	calls := 0
	inner := func(ctx context.Context, job store.Job) (jobs.Result, error) {
		calls++
		return jobs.Result{}, nil
	}
	handler := HandlerWithSourceHealth(inner, tracker)

	// 1. Root missing -> inner called, tracker records failure.
	if _, err := handler(ctx, job); err != nil {
		t.Fatalf("first call error = %v, want nil from stub inner", err)
	}
	if calls != 1 {
		t.Fatalf("calls after first attempt = %d, want 1", calls)
	}
	st := tracker.Status(sourceID)
	if !st.Known || st.Healthy || st.ConsecutiveFailures != 1 {
		t.Fatalf("status after first failure = %+v, want known unhealthy with 1 failure", st)
	}
	firstNextRetry := st.NextRetry
	wantFirstRetry := now.Add(sourcehealth.DefaultBaseBackoff)
	if !firstNextRetry.Equal(wantFirstRetry) {
		t.Fatalf("first NextRetry = %v, want %v", firstNextRetry, wantFirstRetry)
	}

	// 2. Immediate second call -> inner NOT called, yields with RunAfter == NextRetry.
	res, err := handler(ctx, job)
	if !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("immediate retry error = %v, want ErrYielded", err)
	}
	if calls != 1 {
		t.Fatalf("calls after immediate retry = %d, want 1", calls)
	}
	if !res.RunAfter.Equal(firstNextRetry) {
		t.Fatalf("yielded RunAfter = %v, want %v", res.RunAfter, firstNextRetry)
	}

	// 3. Advance clock past NextRetry -> inner called again; backoff doubles after second failure.
	now = firstNextRetry.Add(time.Second)
	if _, err := handler(ctx, job); err != nil {
		t.Fatalf("retry after backoff error = %v, want nil from stub inner", err)
	}
	if calls != 2 {
		t.Fatalf("calls after backoff elapsed = %d, want 2", calls)
	}
	st = tracker.Status(sourceID)
	if !st.Known || st.Healthy || st.ConsecutiveFailures != 2 {
		t.Fatalf("status after second failure = %+v, want known unhealthy with 2 failures", st)
	}
	secondNextRetry := st.NextRetry
	wantSecondRetry := now.Add(2 * sourcehealth.DefaultBaseBackoff)
	if !secondNextRetry.Equal(wantSecondRetry) {
		t.Fatalf("second NextRetry = %v, want %v (doubled backoff)", secondNextRetry, wantSecondRetry)
	}

	// 4. Recreate directory and advance clock past NextRetry -> inner called, tracker Healthy with LastSuccess set.
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("MkdirAll root: %v", err)
	}
	now = secondNextRetry.Add(time.Second)
	if _, err := handler(ctx, job); err != nil {
		t.Fatalf("recovery call error = %v, want nil", err)
	}
	if calls != 3 {
		t.Fatalf("calls after recovery = %d, want 3", calls)
	}
	st = tracker.Status(sourceID)
	if !st.Known || !st.Healthy || st.ConsecutiveFailures != 0 {
		t.Fatalf("status after recovery = %+v, want known healthy with 0 failures", st)
	}
	if !st.LastSuccess.Equal(now) {
		t.Fatalf("LastSuccess = %v, want %v", st.LastSuccess, now)
	}

	// 5. Next call runs immediately without advancing the clock.
	if _, err := handler(ctx, job); err != nil {
		t.Fatalf("follow-up healthy call error = %v, want nil", err)
	}
	if calls != 4 {
		t.Fatalf("calls after follow-up healthy call = %d, want 4", calls)
	}
}

func TestHandlerWithSourceHealthPassthrough(t *testing.T) {
	// feature:scan-pipeline
	ctx := context.Background()
	calls := 0
	inner := func(ctx context.Context, job store.Job) (jobs.Result, error) {
		calls++
		return jobs.Result{}, nil
	}

	if _, err := HandlerWithSourceHealth(inner, nil)(ctx, store.Job{}); err != nil {
		t.Fatalf("nil tracker call error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("nil tracker calls = %d, want 1", calls)
	}

	tracker := sourcehealth.NewTracker(sourcehealth.Options{})
	if _, err := HandlerWithSourceHealth(inner, tracker)(ctx, store.Job{Payload: []byte("not-json")}); err != nil {
		t.Fatalf("invalid payload call error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("invalid payload calls = %d, want 2", calls)
	}
}
