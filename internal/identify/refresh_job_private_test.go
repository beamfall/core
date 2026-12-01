package identify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// refreshCursorStore is a RefreshJobStore whose Library is private (an
// Encrypted Library plane) or plaintext, recording every checkpoint the job
// writes to the shared jobs table and the cursor it keeps on the plane.
type refreshCursorStore struct {
	private     bool
	ids         []store.MediaID
	checkpoints [][]byte
	cursor      store.MediaID
	failSets    int
}

func (s *refreshCursorStore) MediaIDsForLibrary(context.Context, store.LibraryID) ([]store.MediaID, error) {
	return slices.Clone(s.ids), nil
}

func (s *refreshCursorStore) LibraryMediaIDsAfter(_ context.Context, _ store.LibraryID, after store.MediaID, limit int) ([]store.MediaID, error) {
	out := []store.MediaID{}
	for _, id := range s.ids {
		if id > after && len(out) < limit {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *refreshCursorStore) UpdateJobCheckpoint(_ context.Context, _ store.JobID, _ string, checkpoint []byte, _ store.JobProgress, _ time.Time) error {
	s.checkpoints = append(s.checkpoints, slices.Clone(checkpoint))
	return nil
}

func (s *refreshCursorStore) RenewJobLease(context.Context, store.JobID, string, time.Time) (time.Time, error) {
	return time.Now().Add(time.Minute), nil
}

func (s *refreshCursorStore) LibraryJobCursor(context.Context, store.LibraryID, store.JobID) (store.MediaID, bool, error) {
	return s.cursor, s.private, nil
}

func (s *refreshCursorStore) SetLibraryJobCursor(_ context.Context, _ store.LibraryID, _ store.JobID, cursor store.MediaID) error {
	if !s.private {
		return store.ErrLibraryJobCursorShared
	}
	if s.failSets > 0 {
		s.failSets--
		return errors.New("plane write failed")
	}
	s.cursor = cursor
	return nil
}

// runRefresh runs one claim of the refresh job and carries its checkpoint
// forward the way the jobs registry does. With no provenance reader Refresh
// reports nothing to refresh, so every visited Media counts as one skip.
func runRefresh(t *testing.T, st *refreshCursorStore, job *store.Job) error {
	t.Helper()
	result, err := RefreshJobHandler(st, NewService(nil, nil, nil), 0)(t.Context(), *job)
	switch {
	case errors.Is(err, jobs.ErrYielded):
		job.Checkpoint = result.Checkpoint
	case len(st.checkpoints) > 0:
		job.Checkpoint = st.checkpoints[len(st.checkpoints)-1]
	}
	return err
}

func refreshFixture(private bool, n int) (*refreshCursorStore, *store.Job, error) {
	st := &refreshCursorStore{private: private}
	for i := range n {
		st.ids = append(st.ids, store.MediaID(fmt.Sprintf("private-media-%02d", i)))
	}
	job, err := NewRefreshJob("library-private", time.Unix(1_700_000_000, 0).UTC())
	job.ID = "job-refresh"
	return st, &job, err
}

// CORE-0706: an Encrypted Library's refresh walk keeps its Media-ID cursor
// on the Library's own plane, so no checkpoint in the shared jobs table names
// a private Media, and a finished walk clears the plane cursor.
func TestRefreshJobKeepsEncryptedCursorOffSharedCheckpoint(t *testing.T) {
	st, job, err := refreshFixture(true, 25)
	if err != nil {
		t.Fatal(err)
	}
	claims := 0
	for {
		claims++
		err := runRefresh(t, st, job)
		if err == nil {
			break
		}
		if !errors.Is(err, jobs.ErrYielded) || claims > 10 {
			t.Fatalf("claim %d: %v", claims, err)
		}
	}
	if claims != 3 {
		t.Fatalf("claims = %d, want 3 batches", claims)
	}
	for _, checkpoint := range st.checkpoints {
		if strings.Contains(string(checkpoint), "private-media") {
			t.Fatalf("shared checkpoint names a private Media: %s", checkpoint)
		}
	}
	last := string(st.checkpoints[len(st.checkpoints)-1])
	if !strings.Contains(last, `"skipped":25`) || !strings.Contains(last, `"total":25`) {
		t.Fatalf("final checkpoint = %s", last)
	}
	if st.cursor != "" {
		t.Fatalf("plane cursor = %q after a finished walk", st.cursor)
	}
}

// A plane cursor write that fails after the checkpoint landed replays the
// batch on the next claim instead of skipping it.
func TestRefreshJobPlaneCursorFailureReplaysBatch(t *testing.T) {
	st, job, err := refreshFixture(true, 15)
	if err != nil {
		t.Fatal(err)
	}
	st.failSets = 1
	if err := runRefresh(t, st, job); err == nil || errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("first claim = %v, want the plane write failure", err)
	}
	if st.cursor != "" {
		t.Fatalf("plane cursor = %q after a failed write", st.cursor)
	}
	for claims := 0; ; claims++ {
		err := runRefresh(t, st, job)
		if err == nil {
			break
		}
		if !errors.Is(err, jobs.ErrYielded) || claims > 5 {
			t.Fatalf("claim: %v", err)
		}
	}
	// 10 replayed + 15 walked: every Media was visited at least once.
	if last := string(st.checkpoints[len(st.checkpoints)-1]); !strings.Contains(last, `"skipped":25`) {
		t.Fatalf("final checkpoint = %s", last)
	}
}

// A plaintext Library keeps its cursor in the checkpoint, as before.
func TestRefreshJobPlaintextCursorStaysInCheckpoint(t *testing.T) {
	st, job, err := refreshFixture(false, 12)
	if err != nil {
		t.Fatal(err)
	}
	if err := runRefresh(t, st, job); !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("first claim = %v, want yield", err)
	}
	if !strings.Contains(string(job.Checkpoint), `"last_id":"private-media-09"`) {
		t.Fatalf("checkpoint = %s", job.Checkpoint)
	}
	if err := runRefresh(t, st, job); err != nil {
		t.Fatalf("second claim = %v", err)
	}
}
