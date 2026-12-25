package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// A database error that a cancel caused is the cancel; a lost lease never is, or
// a stale owner would write a checkpoint (CORE-5164).
func TestStoppedByContextClassifiesErrors(t *testing.T) {
	interrupted := errors.New("interrupted (9)")
	ctx, cancel := context.WithCancel(context.Background())
	if stoppedByContext(ctx, interrupted) {
		t.Fatal("a database error on a live context is not a cancel")
	}
	cancel()
	if !stoppedByContext(ctx, interrupted) {
		t.Fatal("a database error on a cancelled context is the cancel")
	}
	if stoppedByContext(ctx, jobs.ErrLeaseLost) {
		t.Fatal("a lost lease is not a cancel")
	}
}

// CORE-5164: a rescan stopped anywhere and resumed counts a moved file and a
// missing one as an uninterrupted rescan does.
func TestRescanCancelledAnywhereCountsMovedAndMissing(t *testing.T) {
	// feature:scan-pipeline
	for name, mutate := range map[string]func(b string) error{
		"moved":   func(b string) error { return os.Rename(b, filepath.Join(filepath.Dir(b), "bb.mkv")) },
		"missing": os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			scan := func(ctx context.Context, st *store.Store, req Request, cp *jobCheckpoint, started time.Time) (Result, error) {
				return scanFromCheckpoint(ctx, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(1), nil, req, *cp, started,
					func(c jobCheckpoint, _ store.JobProgress) error { *cp = c; return nil })
			}
			setup := func() (*store.Store, Request, string) {
				root, dir := t.TempDir(), storetest.MigratedDataDir(t)
				for _, n := range []string{"a.mkv", "b.mkv", "c.mkv"} {
					writeScanFile(t, root, n, []byte("bytes "+n))
				}
				st := storetest.OpenAt(t, dir)
				req := Request{LibraryID: partsLibrary(t, st), Root: root}
				if _, err := scan(t.Context(), st, req, &jobCheckpoint{}, time.Now().UTC().Add(-time.Minute)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(5 * time.Millisecond) // last_seen has millisecond resolution
				if err := mutate(filepath.Join(root, "b.mkv")); err != nil {
					t.Fatal(err)
				}
				return st, req, dir
			}
			counts := func(r Result) [5]int {
				return [5]int{r.FilesSeen, r.FilesAdded, r.FilesChanged, r.MediaImported, r.FilesMissing}
			}
			st, req, _ := setup()
			whole := newCancelAtCheck(t.Context(), 0)
			uninterrupted, err := scan(whole, st, req, &jobCheckpoint{}, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			want := counts(uninterrupted)
			for at := int64(1); at <= whole.checks.Load(); at += 7 {
				st, req, dir := setup()
				started := time.Now().UTC()
				var cp jobCheckpoint
				result, err := scan(newCancelAtCheck(t.Context(), at), st, req, &cp, started)
				if err != nil {
					if result.interrupted != nil {
						cp = *result.interrupted
					}
					if err := st.Close(); err != nil {
						t.Fatal(err)
					}
					st = storetest.OpenAt(t, dir)
					if result, err = scan(t.Context(), st, req, &cp, started); err != nil {
						t.Fatal(err)
					}
				}
				if got := counts(result); got != want {
					t.Errorf("cancel at %d: seen/added/changed/imported/missing = %v, want %v", at, got, want)
				}
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
