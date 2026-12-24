package tagwrite

import (
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// accessRulesAttr is the name under which the system stores access rules. It
// does not list the attribute.
const accessRulesAttr = "com.apple.system.Security"

// isSystemAttr reports whether the system writes the attribute itself: it notes
// which app made a file.
func isSystemAttr(name string) bool { return name == "com.apple.provenance" }

func isAccessRule(name string) bool { return name == accessRulesAttr }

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

// readAccessRules adds the access rules to attrs, if the file has any.
func readAccessRules(fd int, attrs map[string][]byte) error {
	buf := make([]byte, attrReferenceAndCount+maxFilesec)
	switch err := attrListCall(sysFgetattrlist, fd, buf); err {
	case nil:
	case unix.ENOTSUP, unix.EINVAL:
		return nil // The volume has none.
	default:
		return fmt.Errorf("read the access rules: %w", err)
	}
	// The size of the answer, then the place, counted from here, and the size of
	// the rules.
	order := binary.NativeEndian
	size := int(order.Uint32(buf))
	start, length := 4+int(int32(order.Uint32(buf[4:]))), int(order.Uint32(buf[8:])) //nolint:gosec // G115: the field is signed.
	if length == 0 {
		return nil
	}
	if size > len(buf) || start < attrReferenceAndCount || length < filesecHeader+filesecRulesHeader || start+length > size {
		return fmt.Errorf("unexpected access rules")
	}
	rules := buf[start : start+length]
	if order.Uint32(rules) != filesecMagic {
		return fmt.Errorf("unexpected access rules")
	}
	if rules = rules[filesecHeader:]; order.Uint32(rules) != filesecNoRules {
		attrs[accessRulesAttr] = slices.Clone(rules)
	}
	return nil
}

// setFileAttr sets an attribute, or removes it for a nil value.
func setFileAttr(f *os.File, name string, value []byte) error {
	fd := int(f.Fd()) //nolint:gosec // G115: a descriptor is small.
	switch {
	case name != accessRulesAttr && value == nil:
		return unix.Fremovexattr(fd, name)
	case name != accessRulesAttr:
		return unix.Fsetxattr(fd, name, value, 0)
	}
	order := binary.NativeEndian
	if value == nil {
		value = order.AppendUint32(nil, filesecNoRules)
		value = order.AppendUint32(value, 0)
	}
	buf := order.AppendUint32(nil, 8)
	buf = order.AppendUint32(buf, uint32(filesecHeader+len(value))) //nolint:gosec // G115: at most maxFilesec.
	buf = order.AppendUint32(buf, filesecMagic)
	buf = append(append(buf, make([]byte, filesecHeader-4)...), value...)
	return attrListCall(sysFsetattrlist, fd, buf)
}
