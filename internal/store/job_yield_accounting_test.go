package store

import (
	"context"
	"testing"
	"time"
)

// TestJobYieldAccounting covers CORE-4040: every yield is counted apart from
// attempts, a waiting yield records its reason and keeps the earliest
// waiting-since across repeated refusals, and a plain yield or an outcome
// clears the wait.
func TestJobYieldAccounting(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(100, 0).UTC()
	if _, err := st.EnqueueJob(ctx, Job{ID: "job-wait", Kind: "asset-catch-up", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	claimAndYield := func(at time.Time, reason string, since time.Time) Job {
		t.Helper()
		claimed, err := st.ClaimNextJob(ctx, "worker", nil, at)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.YieldJobWaiting(ctx, claimed.ID, claimed.LeaseOwner, nil, at, at, reason, since); err != nil {
			t.Fatal(err)
		}
		job, err := st.Job(ctx, claimed.ID)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}

	first := claimAndYield(now, "playback", time.Time{})
	if first.Attempts != 1 || first.Yields != 1 || first.WaitReason != "playback" || !first.WaitingSince.Equal(now) {
		t.Fatalf("after first refusal: attempts=%d yields=%d reason=%q since=%v", first.Attempts, first.Yields, first.WaitReason, first.WaitingSince)
	}
	// A job refused again carries its wait start forward (the app passes the
	// stored one back).
	second := claimAndYield(now.Add(30*time.Second), "background", first.WaitingSince)
	if second.Attempts != 2 || second.Yields != 2 || second.WaitReason != "background" || !second.WaitingSince.Equal(now) {
		t.Fatalf("after second refusal: attempts=%d yields=%d reason=%q since=%v, want since kept at %v", second.Attempts, second.Yields, second.WaitReason, second.WaitingSince, now)
	}
	// A job preempted mid-run starts a new wait rather than inheriting the
	// start of a wait that already ended in admission.
	preempted := claimAndYield(now.Add(45*time.Second), "playback", time.Time{})
	if !preempted.WaitingSince.Equal(now.Add(45 * time.Second)) {
		t.Fatalf("after mid-run preemption: since=%v, want %v", preempted.WaitingSince, now.Add(45*time.Second))
	}
	batch := claimAndYield(now.Add(time.Minute), "", time.Time{})
	if batch.Yields != 4 || batch.WaitReason != "" || !batch.WaitingSince.IsZero() {
		t.Fatalf("after batch yield: yields=%d reason=%q since=%v, want wait cleared", batch.Yields, batch.WaitReason, batch.WaitingSince)
	}
	if batch.Attempts-batch.Yields != 0 {
		t.Fatalf("real attempts = %d, want 0 for a job that only yielded", batch.Attempts-batch.Yields)
	}

	// A job that was admitted and running at a restart resumes as yielded,
	// but it is not waiting: resume clears the stale wait it was claimed with.
	stale := claimAndYield(now.Add(90*time.Second), "playback", time.Time{})
	if _, err := st.ClaimNextJob(ctx, "worker", nil, now.Add(100*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResumeInterruptedJobs(ctx, now.Add(110*time.Second)); err != nil {
		t.Fatal(err)
	}
	resumed, err := st.Job(ctx, stale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.WaitReason != "playback" || resumed.Status != JobStatusYielded || resumed.WaitReason != "" || !resumed.WaitingSince.IsZero() {
		t.Fatalf("resumed job: status=%q reason=%q since=%v, want yielded with no wait", resumed.Status, resumed.WaitReason, resumed.WaitingSince)
	}

	// Real attempts: the interrupted run and the completing one.
	waiting := claimAndYield(now.Add(2*time.Minute), "scan", time.Time{})
	claimed, err := st.ClaimNextJob(ctx, "worker", nil, now.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, claimed.ID, claimed.LeaseOwner, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	done, err := st.Job(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if waiting.WaitReason != "scan" || done.WaitReason != "" || !done.WaitingSince.IsZero() || done.Attempts-done.Yields != 2 {
		t.Fatalf("completed job: reason=%q since=%v attempts=%d yields=%d", done.WaitReason, done.WaitingSince, done.Attempts, done.Yields)
	}
}
