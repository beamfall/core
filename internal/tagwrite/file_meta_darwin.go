package tagwrite

import (
	"encoding/binary"
	"io/fs"
	"os"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// isSystemAttr reports whether the system writes the attribute itself: it notes
// which app made a file.
func isSystemAttr(name string) bool { return name == "com.apple.provenance" }

// The parts of <sys/attr.h> and <sys/kauth.h> that access rules need.
const (
	sysFgetattrlist       = 228
	sysFsetattrlist       = 229
	attrExtendedSecurity  = 0x00400000
	filesecMagic          = 0x012cc16d
	filesecHeader         = 4 + 16 + 16 // the magic, then the IDs of the owner and the group
	filesecNoRules        = 0xffffffff
	filesecMaxRules       = 128
	filesecRule           = 24
	filesecRulesHeader    = 8
	maxFilesec            = filesecHeader + filesecRulesHeader + filesecMaxRules*filesecRule
	attrReferenceAndCount = 4 + 8
)

func attrListCall(call uintptr, fd int, buf []byte) error {
	list := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: attrExtendedSecurity}
	//nolint:gosec // G103, G115: the call takes pointers to memory that lives on; a descriptor is small.
	_, _, errno := unix.Syscall6(call, uintptr(fd), uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func readAccessRules(f *os.File) accessRules {
	unknown := accessRules{unknown: true}
	buf := make([]byte, attrReferenceAndCount+maxFilesec)
	switch err := attrListCall(sysFgetattrlist, int(f.Fd()), buf); err { //nolint:gosec // G115: a descriptor is small.
	case nil:
	case unix.ENOTSUP, unix.EINVAL:
		return accessRules{} // The volume has none.
	default:
		return unknown
	}
	// The size of the answer, then the place, counted from here, and the size of
	// the rules.
	order := binary.NativeEndian
	size := int(order.Uint32(buf))
	start, length := 4+int(int32(order.Uint32(buf[4:]))), int(order.Uint32(buf[8:])) //nolint:gosec // G115: the field is signed.
	if length == 0 {
		return accessRules{}
	}
	if size > len(buf) || start < attrReferenceAndCount || length < filesecHeader+filesecRulesHeader || start+length > size {
		return unknown
	}
	rules := buf[start : start+length]
	if order.Uint32(rules) != filesecMagic {
		return unknown
	}
	if rules = rules[filesecHeader:]; order.Uint32(rules) == filesecNoRules || order.Uint32(rules) == 0 {
		return accessRules{}
	}
	return accessRules{data: slices.Clone(rules)}
}

// rulesHoldMode is set where the access rules include the mode.
const rulesHoldMode = false

func setAccessRules(f *os.File, rules accessRules) error {
	order := binary.NativeEndian
	buf := order.AppendUint32(nil, 8)
	buf = order.AppendUint32(buf, uint32(filesecHeader+len(rules.data))) //nolint:gosec // G115: at most maxFilesec.
	buf = order.AppendUint32(buf, filesecMagic)
	buf = append(append(buf, make([]byte, filesecHeader-4)...), rules.data...)
	return attrListCall(sysFsetattrlist, int(f.Fd()), buf) //nolint:gosec // G115: a descriptor is small.
}

// dropAccessRules removes the rules that a new file has from its folder.
func dropAccessRules(f *os.File) {
	if readAccessRules(f).exist() {
		none := binary.NativeEndian.AppendUint32(nil, filesecNoRules)
		_ = setAccessRules(f, accessRules{data: binary.NativeEndian.AppendUint32(none, 0)})
	}
}

// leastRights returns the rights that everyone but the owner has under the rules.
// They can deny anything to anyone.
func (r accessRules) leastRights() fs.FileMode { return 0 }

// forOtherGroup returns the rules for a file whose group could not be kept. They
// name their users and groups, and so mean the same.
func (r accessRules) forOtherGroup(fs.FileMode) accessRules { return r }
