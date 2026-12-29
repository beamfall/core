package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A change made while an equal job is already under way needs one more run
// after it: the running one may have passed the changed file.
func TestEnqueueJobForChangeRunsAgainAfterClaimedJob(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1000, 0).UTC()
	request := Job{
		Kind: "scan", Class: JobClassBackground, Priority: 5, DedupeKey: "library-local:/media",
		Payload: []byte(`{"version":2,"root":"/media"}`), CreatedAt: now,
	}
	enqueue := func(at time.Time) Job {
		t.Helper()
		request.CreatedAt = at
		job, err := st.EnqueueJobForChange(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	claim := func(at time.Time) Job {
		t.Helper()
		job, err := st.ClaimNextJob(ctx, "worker", nil, at)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}

	first := enqueue(now)
	if queued := enqueue(now); queued.ID != first.ID {
		t.Fatalf("a change before the claim made job %s, want %s", queued.ID, first.ID)
	}
	running := claim(now)
	enqueue(now.Add(time.Second))
	if err := st.YieldJob(ctx, running.ID, running.LeaseOwner, []byte(`{"cursor":"b"}`), now, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if yielded := enqueue(now.Add(3 * time.Second)); yielded.ID != first.ID {
		t.Fatalf("a change during a yield made job %s, want %s", yielded.ID, first.ID)
	}
	running = claim(now.Add(4 * time.Second))
	if running.ID != first.ID {
		t.Fatalf("claimed %s before %s completed", running.ID, first.ID)
	}
	if err := st.CompleteJob(ctx, running.ID, running.LeaseOwner, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}

	again := claim(now.Add(6 * time.Second))
	if again.ID == first.ID || again.Kind != request.Kind || again.Priority != 5 || again.DedupeKey != request.DedupeKey ||
		string(again.Payload) != string(request.Payload) || string(again.Checkpoint) != "{}" {
		t.Fatalf("follow-up job = %+v", again)
	}
	if err := st.CompleteJob(ctx, again.ID, again.LeaseOwner, now.Add(7*time.Second)); err != nil {
		t.Fatal(err)
	}
	if extra, err := st.ClaimNextJob(ctx, "worker", nil, now.Add(8*time.Second)); !errors.Is(err, ErrNoRunnableJob) {
		t.Fatalf("a third run was queued: %+v, %v", extra, err)
	}
}

// Plain deduplication and a cancelled job queue nothing more.
func TestRunAgainNeedsAChangeAndACompletedJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Unix(1000, 0).UTC()
	request := Job{Kind: "scan", DedupeKey: "k", CreatedAt: now}
	for name, finish := range map[string]func(*Store, Job) error{
		"deduplicated only": func(st *Store, job Job) error {
			if _, err := st.EnqueueJob(ctx, request); err != nil {
				return err
			}
			return st.CompleteJob(ctx, job.ID, job.LeaseOwner, now)
		},
		"cancelled": func(st *Store, job Job) error {
			if _, err := st.EnqueueJobForChange(ctx, request); err != nil {
				return err
			}
			return st.CancelJob(ctx, job.ID, now)
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			if _, err := st.EnqueueJob(ctx, request); err != nil {
				t.Fatal(err)
			}
			job, err := st.ClaimNextJob(ctx, "worker", nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if err := finish(st, job); err != nil {
				t.Fatal(err)
			}
			if extra, err := st.ClaimNextJob(ctx, "worker", nil, now.Add(time.Second)); !errors.Is(err, ErrNoRunnableJob) {
				t.Fatalf("another run was queued: %+v, %v", extra, err)
			}
		})
	}
}
