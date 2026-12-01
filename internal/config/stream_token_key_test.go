package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// bootConcurrently runs n first boots of loadOrCreateStreamTokenKey against
// one data dir at once and returns every key they settled on.
func bootConcurrently(t *testing.T, dataDir string, n int) [][]byte {
	t.Helper()
	keys := make([][]byte, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var done sync.WaitGroup
	for i := range n {
		done.Add(1)
		go func() {
			defer done.Done()
			<-start
			keys[i], errs[i] = loadOrCreateStreamTokenKey(dataDir)
		}()
	}
	close(start)
	done.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("boot %d: %v", i, err)
		}
	}
	return keys
}

// assertOneDurableKey checks every boot holds the key the file now stores, the
// file is 0600, and no temp candidate was left behind.
func assertOneDurableKey(t *testing.T, dataDir string, keys [][]byte) {
	t.Helper()
	path := filepath.Join(dataDir, "stream-token.key")
	durable, err := readStreamTokenKey(path)
	if err != nil {
		t.Fatalf("read durable key: %v", err)
	}
	for i, key := range keys {
		if !bytes.Equal(key, durable) {
			t.Fatalf("boot %d holds a key that is not the durable key", i)
		}
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("read data dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".stream-token.key-") {
			t.Fatalf("temp key candidate left behind: %s", entry.Name())
		}
	}
}

// Two first boots that both find no key and both reach the publish point
// together must still converge on one durable key (CORE-0699). The hook holds
// each boot until both have generated a candidate, so the race is forced on
// every run rather than left to scheduling.
func TestSimultaneousFirstBootsConvergeOnOneDurableKey(t *testing.T) {
	dataDir := t.TempDir()
	var arrived sync.WaitGroup
	arrived.Add(2)
	streamTokenKeyBeforePublish = func() {
		arrived.Done()
		arrived.Wait()
	}
	t.Cleanup(func() { streamTokenKeyBeforePublish = nil })

	keys := bootConcurrently(t, dataDir, 2)
	assertOneDurableKey(t, dataDir, keys)

	// A later boot reads the same key back.
	again, err := loadOrCreateStreamTokenKey(dataDir)
	if err != nil {
		t.Fatalf("reboot: %v", err)
	}
	assertOneDurableKey(t, dataDir, [][]byte{again, keys[0]})
}

// Many unsynchronized first boots also converge.
func TestManyConcurrentFirstBootsConvergeOnOneDurableKey(t *testing.T) {
	dataDir := t.TempDir()
	keys := bootConcurrently(t, dataDir, 8)
	assertOneDurableKey(t, dataDir, keys)
}

// A boot that loses the race still refuses a winner's key file whose mode is
// not 0600, rather than adopting it silently.
func TestLosingBootValidatesTheWinnersKeyFile(t *testing.T) {
	dataDir := t.TempDir()
	path := filepath.Join(dataDir, "stream-token.key")
	streamTokenKeyBeforePublish = func() {
		if err := os.WriteFile(path, []byte(strings.Repeat("A", 43)+"\n"), 0o644); err != nil { //nolint:gosec // G306: the test plants a deliberately over-permissive key file.
			t.Errorf("plant winner: %v", err)
		}
		if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // G302: the test plants a deliberately over-permissive key file.
			t.Errorf("chmod winner: %v", err)
		}
	}
	t.Cleanup(func() { streamTokenKeyBeforePublish = nil })
	if _, err := loadOrCreateStreamTokenKey(dataDir); err == nil || !strings.Contains(err.Error(), "must be mode 0600") {
		t.Fatalf("loadOrCreateStreamTokenKey = %v, want a mode 0600 refusal", err)
	}
}
