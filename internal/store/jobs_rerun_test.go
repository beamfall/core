package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEnqueueJobForChangeQueuesOneFreshRunHoweverTheActiveOneEnds(t *testing.T) {
	now := time.Now().UTC()
	request := Job{Kind: "scan", DedupeKey: "lib:/root", Priority: 7, Payload: []byte(`{"version":2}`), CreatedAt: now}
	open := func(t *testing.T) (*Store, func() Job, func() (Job, error)) {
		t.Helper()
		st, err := Open(t.Context(), migratedDataDir(t), Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ask := func() Job {
			t.Helper()
			job, err := st.EnqueueJobForChange(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			return job
		}
		claim := func() (Job, error) {
			return st.ClaimNextJob(t.Context(), "worker", nil, time.Now().UTC().Add(time.Second))
		}
		return st, ask, claim
	}
	mustClaim := func(t *testing.T, claim func() (Job, error)) Job {
		t.Helper()
		job, err := claim()
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	noneLeft := func(t *testing.T, claim func() (Job, error)) {
		t.Helper()
		if job, err := claim(); !errors.Is(err, ErrNoRunnableJob) {
			t.Fatalf("unexpected further run %+v, %v", job, err)
		}
	}
	complete := func(st *Store, job Job) error {
		return st.CompleteJob(context.Background(), job.ID, job.LeaseOwner, now)
	}
	fail := func(st *Store, job Job) error {
		return st.FailJob(context.Background(), job.ID, job.LeaseOwner, "scan failed", now)
	}

	for name, finish := range map[string]func(*Store, Job) error{"completed": complete, "failed": fail} {
		t.Run("running then "+name, func(t *testing.T) {
			st, ask, claim := open(t)
			ask()
			first := mustClaim(t, claim)
			if err := st.UpdateJobCheckpoint(t.Context(), first.ID, first.LeaseOwner, []byte(`{"cursor":"m"}`), JobProgress{Current: 3}, now); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if got := ask(); got.ID != first.ID {
					t.Fatal("request created a second active job")
				}
			}
			noneLeft(t, claim) // nothing overlaps the active run
			woken := 0
			st.SetJobEnqueueObserver(func() { woken++ })
			if err := finish(st, first); err != nil {
				t.Fatal(err)
			}
			if woken != 1 {
				t.Fatalf("workers woken %d times, want 1", woken)
			}
			next := mustClaim(t, claim)
			if next.ID == first.ID || string(next.Checkpoint) != "{}" || next.Progress.Current != 0 ||
				next.DedupeKey != request.DedupeKey || next.Priority != request.Priority || string(next.Payload) != `{"version":2}` {
				t.Fatalf("follow-up = %+v payload %s checkpoint %s", next, next.Payload, next.Checkpoint)
			}
			if err := finish(st, next); err != nil {
				t.Fatal(err)
			}
			noneLeft(t, claim)
		})
	}

	t.Run("part-way after a restart", func(t *testing.T) {
		st, ask, claim := open(t)
		ask()
		first := mustClaim(t, claim)
		if err := st.UpdateJobCheckpoint(t.Context(), first.ID, first.LeaseOwner, []byte(`{"cursor":"m"}`), JobProgress{}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResumeInterruptedJobs(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		ask()
		resumed := mustClaim(t, claim)
		if err := complete(st, resumed); err != nil {
			t.Fatal(err)
		}
		if next := mustClaim(t, claim); resumed.ID != first.ID || next.ID == first.ID {
			t.Fatalf("resumed %s, then %s; want %s, then a new job", resumed.ID, next.ID, first.ID)
		}
	})

	t.Run("not started yet", func(t *testing.T) {
		st, ask, claim := open(t)
		ask()
		ask()
		first := mustClaim(t, claim)
		// Parked before any work, as when the drive is missing: the next claim
		// starts over, so it already covers the request.
		if err := st.YieldJob(t.Context(), first.ID, first.LeaseOwner, nil, now, now); err != nil {
			t.Fatal(err)
		}
		ask()
		if err := complete(st, mustClaim(t, claim)); err != nil {
			t.Fatal(err)
		}
		noneLeft(t, claim)
	})

	t.Run("marked by a prerelease build", func(t *testing.T) {
		st, ask, claim := open(t)
		first := ask()
		if _, err := st.eventsW.ExecContext(t.Context(), `UPDATE job SET payload_json = json_set(payload_json, '$.store_rerun_requested', json('true')) WHERE id = ?`, first.ID); err != nil {
			t.Fatal(err)
		}
		first = mustClaim(t, claim)
		ask()
		if err := complete(st, first); err != nil {
			t.Fatal(err)
		}
		next := mustClaim(t, claim)
		if next.ID == first.ID || string(next.Payload) != `{"version":2}` {
			t.Fatalf("follow-up = %+v payload %s", next, next.Payload)
		}
		if err := complete(st, next); err != nil {
			t.Fatal(err)
		}
		noneLeft(t, claim)
	})

	t.Run("canceled", func(t *testing.T) {
		st, ask, claim := open(t)
		ask()
		first := mustClaim(t, claim)
		ask()
		if err := st.CancelJob(t.Context(), first.ID, now); err != nil {
			t.Fatal(err)
		}
		noneLeft(t, claim)
	})
}
