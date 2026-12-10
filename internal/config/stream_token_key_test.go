package config

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestConcurrentFirstBootsConvergeOnOneStreamTokenKey starts several first
// boots against one empty data directory at once. Every one must come up with
// the same key, and it must be the key left on disk: a boot that kept a key
// another boot then overwrote would sign stream tokens no restart can verify.
func TestConcurrentFirstBootsConvergeOnOneStreamTokenKey(t *testing.T) {
	const boots = 16
	for round := range 20 {
		dataDir := filepath.Join(t.TempDir(), "data")
		keys := make([][]byte, boots)
		errs := make([]error, boots)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range boots {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				keys[i], errs[i] = loadOrCreateStreamTokenKey(dataDir)
			}()
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d boot %d: %v", round, i, err)
			}
		}
		durable, err := loadOrCreateStreamTokenKey(dataDir)
		if err != nil {
			t.Fatalf("round %d reload: %v", round, err)
		}
		for i, key := range keys {
			if !bytes.Equal(key, durable) {
				t.Fatalf("round %d boot %d kept a key that is not the durable one", round, i)
			}
		}
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "stream-token.key" {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("round %d data dir holds %v, want only stream-token.key", round, names)
		}
	}
}
