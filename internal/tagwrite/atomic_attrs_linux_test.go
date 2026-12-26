package tagwrite

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// posixRules returns access rules that name a user.
func posixRules(group, user, mask, other uint16) []byte {
	out := binary.LittleEndian.AppendUint32(nil, 2)
	for _, rule := range []struct {
		tag, rights uint16
		id          uint32
	}{{1, 6, 1<<32 - 1}, {2, user, 1234}, {4, group, 1<<32 - 1}, {16, mask, 1<<32 - 1}, {32, other, 1<<32 - 1}} {
		out = binary.LittleEndian.AppendUint16(out, rule.tag)
		out = binary.LittleEndian.AppendUint16(out, rule.rights)
		out = binary.LittleEndian.AppendUint32(out, rule.id)
	}
	return out
}

// setTestAttributes gives the file attributes and access rules, and the folder
// rules that new files inherit.
func setTestAttributes(t *testing.T, dir, path string) {
	t.Helper()
	attrs := map[string][]byte{"user.note": []byte("mine"), "user.empty": nil, "system.posix_acl_access": posixRules(0, 4, 6, 0)}
	if path == dir {
		attrs = nil
	}
	set := func(path, name string, value []byte) {
		if err := unix.Setxattr(path, name, value, 0); errors.Is(err, unix.ENOTSUP) {
			t.Logf("no %s here", name)
		} else if err != nil {
			t.Fatal(name, err)
		}
	}
	for name, value := range attrs {
		set(path, name, value)
	}
	set(dir, "system.posix_acl_default", posixRules(5, 7, 7, 0))
}

func testAttributes(t *testing.T, path string) string {
	t.Helper()
	names := make([]byte, 1<<16)
	n, err := unix.Listxattr(path, names)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for name := range strings.SplitSeq(string(names[:n]), "\x00") {
		if name == "" {
			continue
		}
		value := make([]byte, 1<<16)
		n, err := unix.Getxattr(path, name, value)
		if err != nil {
			t.Fatal(name, err)
		}
		out = append(out, fmt.Sprintf("%s=%q", name, value[:n]))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// TestAccessRulesOfAnotherGroup: the old group is now among the others, and the new
// one has nothing to do with the file.
func TestAccessRulesOfAnotherGroup(t *testing.T) {
	for _, tc := range []struct{ group, user, mask, other, least uint16 }{
		{group: 0, user: 6, mask: 6, other: 4, least: 0},
		{group: 6, user: 4, mask: 7, other: 5, least: 4},
		{group: 7, user: 7, mask: 4, other: 7, least: 4},
		{group: 4, user: 0, mask: 4, other: 4, least: 0},
	} {
		rules := accessRules{name: posixRulesAttr, data: posixRules(tc.group, tc.user, tc.mask, tc.other)}
		least := rules.leastRights()
		if least != 0o777&least || uint16(least) != tc.least { //nolint:gosec // G115: three bits.
			t.Errorf("%+v: least = %o", tc, least)
		}
		if got := rules.forOtherGroup(least).data; !slices.Equal(got, posixRules(tc.least, tc.user, tc.mask, tc.least)) {
			t.Errorf("%+v: %q", tc, got)
		}
	}
	nfs := accessRules{name: nfsRulesAttr, data: nfsRules("bob@example.test")}
	if nfs.leastRights() != 0 || nfs.forOtherGroup(0).data != nil {
		t.Error("an NFS list was taken for a POSIX one")
	}
}

func nfsRules(names ...string) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(names))) //nolint:gosec // G115: small test fixture.
	for _, name := range names {
		out = append(out, make([]byte, 12)...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(name))) //nolint:gosec // G115: small test fixture.
		out = append(append(out, name...), make([]byte, (4-len(name)%4)%4)...)
	}
	return out
}

// TestNFSRulesFromTheMode: every file of some servers has such a list.
func TestNFSRulesFromTheMode(t *testing.T) {
	mode := nfsRules("OWNER@", "GROUP@", "EVERYONE@")
	if !isModeOnly(mode) {
		t.Error("the list of a mode counts as rules")
	}
	for _, data := range [][]byte{nil, mode[:len(mode)-9], nfsRules("OWNER@", "bob@example.test"), {255, 255, 255, 255}} {
		if isModeOnly(data) {
			t.Errorf("%q counts as a mode", data)
		}
	}
}
