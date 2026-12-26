package tagwrite

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	posixRulesAttr = "system.posix_acl_access"
	nfsRulesAttr   = "system.nfs4_acl"
)

// isSystemAttr reports whether the attribute is about access or about the old
// content.
func isSystemAttr(name string) bool {
	return strings.HasPrefix(name, "system.") || name == "security.capability" || name == "security.ima" || name == "security.evm"
}

func readAccessRules(f *os.File) accessRules {
	for _, name := range []string{posixRulesAttr, nfsRulesAttr} {
		data, err := growingRead(func(buf []byte) (int, error) { return unix.Fgetxattr(int(f.Fd()), name, buf) }) //nolint:gosec // G115: a descriptor is small.
		switch {
		case errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL):
		case err != nil:
			return accessRules{unknown: true}
		case len(data) > 0 && (name != nfsRulesAttr || !isModeOnly(data)):
			return accessRules{name: name, data: data}
		}
	}
	return accessRules{}
}

// isModeOnly reports whether an NFS list names only the owner, the group and
// everyone. A server that supports lists makes such a one from the mode.
func isModeOnly(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	count, rest := binary.BigEndian.Uint32(data), data[4:]
	for ; count > 0; count-- {
		if len(rest) < 16 {
			return false
		}
		size := uint64(binary.BigEndian.Uint32(rest[12:]))
		rest = rest[16:]
		if size > uint64(len(rest)) {
			return false
		}
		if who := string(rest[:size]); who != "OWNER@" && who != "GROUP@" && who != "EVERYONE@" {
			return false
		}
		rest = rest[min((size+3)&^3, uint64(len(rest))):]
	}
	return true
}

// rulesHoldMode is set where the access rules include the mode.
const rulesHoldMode = true

func setAccessRules(f *os.File, rules accessRules) error {
	return unix.Fsetxattr(int(f.Fd()), rules.name, rules.data, 0) //nolint:gosec // G115: a descriptor is small.
}

// dropAccessRules removes the rules that a new file has from its folder. An NFS
// list cannot be removed.
func dropAccessRules(f *os.File) {
	_ = unix.Fremovexattr(int(f.Fd()), posixRulesAttr) //nolint:gosec // G115: a descriptor is small.
}

// The entries of <linux/posix_acl_xattr.h>: a tag, the rights and an ID, after a
// version.
const (
	posixHeader     = 4
	posixEntry      = 8
	posixOwner      = 0x01
	posixOwnerGroup = 0x04
	posixMask       = 0x10
	posixOther      = 0x20
)

// posixEntries calls visit with the place, the tag and the rights of each entry,
// and reports whether the rules have the known form.
func (r accessRules) posixEntries(visit func(at int, tag, rights uint16)) bool {
	if r.name != posixRulesAttr || len(r.data) < posixHeader || (len(r.data)-posixHeader)%posixEntry != 0 || binary.LittleEndian.Uint32(r.data) != 2 {
		return false
	}
	for at := posixHeader; at < len(r.data); at += posixEntry {
		visit(at, binary.LittleEndian.Uint16(r.data[at:]), binary.LittleEndian.Uint16(r.data[at+2:]))
	}
	return true
}

// leastRights returns the rights that everyone but the owner has under the rules.
func (r accessRules) leastRights() fs.FileMode {
	mask, least := uint16(7), uint16(7)
	if !r.posixEntries(func(_ int, tag, rights uint16) {
		if tag == posixMask {
			mask = rights
		}
	}) {
		return 0
	}
	r.posixEntries(func(_ int, tag, rights uint16) {
		switch tag {
		case posixOwner, posixMask:
		case posixOther:
			least &= rights
		default:
			least &= rights & mask
		}
	})
	return fs.FileMode(least)
}

// forOtherGroup returns the rules for a file whose group could not be kept, or no
// data. The new group and the old one, now among the others, get only the
// least rights that anyone had.
func (r accessRules) forOtherGroup(least fs.FileMode) accessRules {
	out := accessRules{name: r.name, data: slices.Clone(r.data)}
	if !r.posixEntries(func(at int, tag, _ uint16) {
		if tag == posixOwnerGroup || tag == posixOther {
			binary.LittleEndian.PutUint16(out.data[at+2:], uint16(least)) //nolint:gosec // G115: three bits.
		}
	}) {
		return accessRules{}
	}
	return out
}
