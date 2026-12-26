package tagwrite

import (
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// setTestAttributes gives the file attributes and access rules, and the folder
// rules that new files inherit.
func setTestAttributes(t *testing.T, dir, path string) {
	t.Helper()
	rules := map[string]string{dir: "everyone allow execute,file_inherit"}
	if path != dir {
		rules[path] = "everyone allow read,readattr"
		for name, value := range map[string]string{"com.example.note": "mine", "com.example.empty": ""} {
			if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
				t.Fatal(name, err)
			}
		}
	}
	for path, rule := range rules {
		if out, err := exec.Command("/bin/chmod", "+a", rule, path).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
			t.Fatalf("chmod: %v: %s", err, out)
		}
	}
}

func testAttributes(t *testing.T, path string) string {
	t.Helper()
	attrs, err := exec.Command("/usr/bin/xattr", "-l", path).CombinedOutput() // #nosec G204 -- test fixture
	if err != nil {
		t.Fatalf("xattr: %v: %s", err, attrs)
	}
	list, err := exec.Command("/bin/ls", "-led", path).CombinedOutput() // #nosec G204 -- test fixture
	if err != nil {
		t.Fatalf("ls: %v: %s", err, list)
	}
	_, rules, _ := strings.Cut(string(list), "\n")
	var kept []string
	for line := range strings.Lines(string(attrs)) {
		if !strings.HasPrefix(line, "com.apple.provenance") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "") + rules
}
