package tagwrite

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// isSystemAttr reports whether the system writes the attribute itself.
func isSystemAttr(string) bool { return false }

// isAccessRule reports whether the attribute is an access control list, which
// changes with the mode.
func isAccessRule(name string) bool { return strings.HasPrefix(name, "system.") }

// readAccessRules has nothing to add: the list has the access rules.
func readAccessRules(int, map[string][]byte) error { return nil }

// setFileAttr sets an attribute, or removes it for a nil value.
func setFileAttr(f *os.File, name string, value []byte) error {
	fd := int(f.Fd()) //nolint:gosec // G115: a descriptor is small.
	switch {
	case value == nil:
		return unix.Fremovexattr(fd, name)
	case name == "security.ima" || name == "security.evm":
		return fmt.Errorf("%s signs the content", name)
	default:
		return unix.Fsetxattr(fd, name, value, 0)
	}
}
