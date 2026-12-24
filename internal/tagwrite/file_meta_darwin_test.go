package tagwrite

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

// setTestAttributes gives the file attributes and access rules, and the folder
// rules that new files inherit.
func setTestAttributes(t *testing.T, dir, path string) {
	t.Helper()
	for name, value := range map[string]string{"com.example.note": "mine", "com.example.empty": "", "com.apple.ResourceFork": "fork"} {
		if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
			t.Fatal(name, err)
		}
	}
	for path, rule := range map[string]string{path: "everyone allow read,readattr", dir: "everyone allow execute,file_inherit"} {
		if out, err := exec.Command("/bin/chmod", "+a", rule, path).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
			t.Fatalf("chmod: %v: %s", err, out)
		}
	}
	f, err := os.Open(path) // #nosec G304 -- test fixture
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	attrs, err := readFileAttrs(f)
	if err != nil || len(attrs[accessRulesAttr]) == 0 {
		t.Fatalf("attributes = %v, %v", attrs, err)
	}
}
