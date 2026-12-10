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
	claimAndYield := func(at time.Time, reason string) Job {
		t.Helper()
		claimed, err := st.ClaimNextJob(ctx, "worker", nil, at)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.YieldJobWaiting(ctx, claimed.ID, claimed.LeaseOwner, nil, at, at, reason); err != nil {
			t.Fatal(err)
		}
		job, err := st.Job(ctx, claimed.ID)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}

	first := claimAndYield(now, "playback")
	if first.Attempts != 1 || first.Yields != 1 || first.WaitReason != "playback" || !first.WaitingSince.Equal(now) {
		t.Fatalf("after first refusal: attempts=%d yields=%d reason=%q since=%v", first.Attempts, first.Yields, first.WaitReason, first.WaitingSince)
	}
	second := claimAndYield(now.Add(30*time.Second), "background")
	if second.Attempts != 2 || second.Yields != 2 || second.WaitReason != "background" || !second.WaitingSince.Equal(now) {
		t.Fatalf("after second refusal: attempts=%d yields=%d reason=%q since=%v, want since kept at %v", second.Attempts, second.Yields, second.WaitReason, second.WaitingSince, now)
	}
	batch := claimAndYield(now.Add(time.Minute), "")
	if batch.Yields != 3 || batch.WaitReason != "" || !batch.WaitingSince.IsZero() {
		t.Fatalf("after batch yield: yields=%d reason=%q since=%v, want wait cleared", batch.Yields, batch.WaitReason, batch.WaitingSince)
	}
	if batch.Attempts-batch.Yields != 0 {
		t.Fatalf("real attempts = %d, want 0 for a job that only yielded", batch.Attempts-batch.Yields)
	}

	waiting := claimAndYield(now.Add(2*time.Minute), "scan")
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
	if waiting.WaitReason != "scan" || done.WaitReason != "" || !done.WaitingSince.IsZero() || done.Attempts-done.Yields != 1 {
		t.Fatalf("completed job: reason=%q since=%v attempts=%d yields=%d", done.WaitReason, done.WaitingSince, done.Attempts, done.Yields)
	}
}
