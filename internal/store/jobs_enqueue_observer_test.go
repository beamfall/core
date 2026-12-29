package store

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestJobEnqueueObserverFiresOncePerCommittedEnqueue pins CORE-0607: every
// path that commits a job row wakes the claimers once, and a rejected enqueue
// does not.
func TestJobEnqueueObserverFiresOncePerCommittedEnqueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var wakes atomic.Int64
	st.SetJobEnqueueObserver(func() { wakes.Add(1) })
	now := time.Date(2026, 6, 12, 11, 0, 0, 0, time.UTC)
	step := func(name string, want int64, run func() error) {
		t.Helper()
		before := wakes.Load()
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := wakes.Load() - before; got != want {
			t.Fatalf("%s: wakes = %d, want %d", name, got, want)
		}
	}

	var failed Job
	step("EnqueueJob", 1, func() error {
		var err error
		failed, err = st.EnqueueJob(ctx, Job{Kind: "retention-sweep", Class: JobClassBackground, CreatedAt: now})
		return err
	})
	step("RetryJob", 1, func() error {
		if err := st.CancelJob(ctx, failed.ID, now); err != nil {
			return err
		}
		_, err := st.RetryJob(ctx, failed.ID, now)
		return err
	})
	due := now.Add(time.Hour)
	if _, err := st.BeginScheduleOccurrence(ctx, "scan:library-local", due, due, []Job{{Kind: "scan", Payload: []byte(`{}`), CreatedAt: due}}); err != nil {
		t.Fatal(err)
	}
	step("EnqueueScheduleOccurrenceMember", 1, func() error {
		_, err := st.EnqueueScheduleOccurrenceMember(ctx, "scan:library-local", due, 0, due)
		return err
	})

	before := wakes.Load()
	if _, err := st.EnqueueJob(ctx, Job{Kind: "", CreatedAt: now}); err == nil {
		t.Fatal("invalid enqueue succeeded")
	}
	if _, err := st.RetryJob(ctx, "missing-job", now); err == nil {
		t.Fatal("retry of a missing job succeeded")
	}
	if got := wakes.Load() - before; got != 0 {
		t.Fatalf("failed enqueues woke the claimers %d times", got)
	}
}

// TestEveryJobInsertWakesClaimers is the ratchet: the job row is inserted in
// exactly one function, and each function that commits that insert calls the
// enqueue observer, so a new enqueue path cannot skip the wake.
func TestEveryJobInsertWakesClaimers(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	inserters := map[string]bool{}
	committers := map[string]bool{}
	notifiers := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file) // #nosec G304 -- Glob of this package directory
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(fset, file, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			body := string(src[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset])
			if strings.Contains(strings.ToLower(body), "insert into job(") {
				inserters[fn.Name.Name] = true
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch name := calleeName(call); name {
				case "enqueueJobTx":
					committers[fn.Name.Name] = true
				case "notifyJobEnqueued":
					notifiers[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	if len(inserters) != 1 || !inserters["enqueueJobTx"] {
		t.Fatalf("job rows must be inserted only by enqueueJobTx, found %v", inserters)
	}
	for name := range committers {
		if !notifiers[name] {
			t.Errorf("%s enqueues a job but never calls notifyJobEnqueued after commit", name)
		}
	}
	if len(committers) == 0 {
		t.Fatal("found no enqueueJobTx caller; the ratchet is not scanning")
	}
}

func calleeName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}
