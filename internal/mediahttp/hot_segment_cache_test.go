package mediahttp

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestHotSegmentCacheCopiesOutsideLock(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "hot_segment_cache.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Only direct unlocks release the lock before the return expression runs.
	want := map[string][]string{
		"begin": {"c.mu.Lock", "c.mu.Unlock", "cloneSegmentBytes"},
		"store": {"cloneSegmentBytes", "c.storeOwned"},
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || types.ExprString(fn.Recv.List[0].Type) != "*hotSegmentCache" {
			continue
		}
		name := fn.Name.Name
		if want[name] == nil && name != "storeOwned" {
			continue
		}
		var got []string
		for n := range ast.Preorder(fn.Body) {
			if d, ok := n.(*ast.DeferStmt); ok && name == "begin" && types.ExprString(d.Call.Fun) == "c.mu.Unlock" {
				t.Fatal("begin defers unlock past the copy")
			}
			if c, ok := n.(*ast.CallExpr); ok {
				id := types.ExprString(c.Fun)
				if id == "cloneSegmentBytes" || (name != "storeOwned" && (id == "c.mu.Lock" || id == "c.mu.Unlock" || id == "c.storeOwned")) {
					got = append(got, id)
				}
			}
		}
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s lock/copy sequence = %v, want %v", name, got, want[name])
		}
		delete(want, name)
	}
	if len(want) > 0 {
		t.Errorf("missing cache methods: %v", want)
	}
}

func TestHotSegmentCacheConcurrentMutationIsolation(t *testing.T) {
	cache := newHotSegmentCache(1024)
	_, _, _, _, first := cache.begin("segment")
	_, _, _, _, second := cache.begin("segment")
	defer first.done()
	defer second.done()

	want := []byte("segment")
	if !cache.store("segment", want, time.Time{}) {
		t.Fatal("initial store failed")
	}

	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				got, _, hit, _, lease := cache.begin("segment")
				if !hit || !bytes.Equal(got, want) {
					errs <- string(got)
					lease.done()
					return
				}
				got[0] = 'x'
				lease.done()
			}
		}()
	}
	for range 100 {
		input := []byte("segment")
		if !cache.store("segment", input, time.Time{}) {
			t.Fatal("concurrent store failed")
		}
		input[0] = 'x'
	}
	wg.Wait()
	close(errs)
	for got := range errs {
		t.Fatalf("cached bytes mutated: %q", got)
	}
}
