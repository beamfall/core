package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Two first boots against one empty data directory must end on the same
// durable key. Before CORE-0699 each generated its own key and wrote it with a
// plain truncating write, so the loser served tokens signed with a key that no
// longer existed on disk and the next restart invalidated them.
func TestConcurrentFirstBootsConvergeOnOneDurableKey(t *testing.T) {
	for round := 0; round < 20; round++ {
		dataDir := t.TempDir()
		const boots = 8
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
		durable, err := readStreamTokenKey(filepath.Join(dataDir, "stream-token.key"))
		if err != nil {
			t.Fatalf("round %d: read durable key: %v", round, err)
		}
		for i := range boots {
			if errs[i] != nil {
				t.Fatalf("round %d boot %d: %v", round, i, errs[i])
			}
			if !bytes.Equal(keys[i], durable) {
				t.Fatalf("round %d boot %d holds a key that is not the durable one", round, i)
			}
		}
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".stream-token.key.") {
				t.Fatalf("round %d: temporary key file %s left behind", round, entry.Name())
			}
		}
	}
}

// A later boot reads the published key back unchanged.
func TestStreamTokenKeyIsStableAcrossBoots(t *testing.T) {
	dataDir := t.TempDir()
	first, err := loadOrCreateStreamTokenKey(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := loadOrCreateStreamTokenKey(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) || len(first) != 32 {
		t.Fatalf("second boot key differs from the first (len %d)", len(first))
	}
}
