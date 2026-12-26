package offlinepack

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenVerifiedDeviceKeyRegistryMovesRejectedStoreAside(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	for name, content := range map[string]string{
		"corrupt":   "{not json",
		"other key": `{"v":1,"records":{},"mac":"AAAA"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "keys.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			reg, aside, err := OpenVerifiedDeviceKeyRegistry(path, key)
			if err != nil || aside == "" || !reg.diskEnabled() {
				t.Fatalf("aside=%q err=%v", aside, err)
			}
			if kept, err := os.ReadFile(aside); err != nil || string(kept) != content { // #nosec G304 -- under t.TempDir
				t.Fatalf("rejected store not preserved: %q %v", kept, err)
			}
			reg.mu.Lock()
			err = reg.saveLocked()
			reg.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if _, again, err := OpenVerifiedDeviceKeyRegistry(path, key); err != nil || again != "" {
				t.Fatalf("fresh store: aside=%q err=%v", again, err)
			}
		})
	}
}

func TestOpenVerifiedDeviceKeyRegistryLeavesUnreadableStore(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs enforced file permissions")
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}
	_, aside, err := OpenVerifiedDeviceKeyRegistry(path, []byte("0123456789abcdef"))
	if err == nil || aside != "" {
		t.Fatalf("aside=%q err=%v, want a read error", aside, err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
}
