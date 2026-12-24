package tagwrite

import (
	"encoding/binary"
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// setTestAttributes gives the file attributes and access rules, and the folder
// rules that new files inherit.
func setTestAttributes(t *testing.T, dir, path string) {
	t.Helper()
	rules := func(user uint32) []byte {
		out := binary.LittleEndian.AppendUint32(nil, 2)
		for _, rule := range [][3]uint32{{1, 6, 1<<32 - 1}, {2, 4, user}, {4, 4, 1<<32 - 1}, {16, 6, 1<<32 - 1}, {32, 0, 1<<32 - 1}} {
			out = binary.LittleEndian.AppendUint16(out, uint16(rule[0])) //nolint:gosec // G115: small test fixture.
			out = binary.LittleEndian.AppendUint16(out, uint16(rule[1])) //nolint:gosec // G115: small test fixture.
			out = binary.LittleEndian.AppendUint32(out, rule[2])
		}
		return out
	}
	for _, attr := range []struct {
		path, name string
		value      []byte
	}{
		{path, "user.note", []byte("mine")}, {path, "user.empty", nil},
		{path, "system.posix_acl_access", rules(1234)}, {dir, "system.posix_acl_default", rules(4321)},
	} {
		if err := unix.Setxattr(attr.path, attr.name, attr.value, 0); errors.Is(err, unix.ENOTSUP) {
			t.Logf("no %s here", attr.name)
		} else if err != nil {
			t.Fatal(attr.name, err)
		}
	}
}
