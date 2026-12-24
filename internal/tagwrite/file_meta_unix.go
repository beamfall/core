//go:build linux || darwin

package tagwrite

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// maxFileAttrs bounds the bytes of extended attributes that are copied.
const maxFileAttrs = 16 << 20

// copyFileAttrs copies the extended attributes that the system lets it copy.
func copyFileAttrs(from, to *os.File) {
	src, dst := int(from.Fd()), int(to.Fd()) //nolint:gosec // G115: a descriptor is small.
	list, err := growingRead(func(buf []byte) (int, error) { return unix.Flistxattr(src, buf) })
	if err != nil {
		return
	}
	total := 0
	for name := range strings.SplitSeq(string(list), "\x00") {
		if name == "" || isSystemAttr(name) {
			continue
		}
		value, err := growingRead(func(buf []byte) (int, error) { return unix.Fgetxattr(src, name, buf) })
		if err != nil || total+len(value) > maxFileAttrs {
			continue
		}
		total += len(value)
		_ = unix.Fsetxattr(dst, name, value, 0)
	}
}

// growingRead calls read with a buffer of the size that it asks for.
func growingRead(read func([]byte) (int, error)) ([]byte, error) {
	for range 8 {
		size, err := read(nil)
		if err != nil {
			return nil, err
		}
		if size > maxFileAttrs {
			return nil, fmt.Errorf("more than %d bytes of attributes", maxFileAttrs)
		}
		if size == 0 {
			return []byte{}, nil
		}
		buf := make([]byte, size)
		n, err := read(buf)
		if errors.Is(err, unix.ERANGE) {
			continue // It grew in between.
		}
		return buf[:max(n, 0)], err
	}
	return nil, unix.ERANGE
}
