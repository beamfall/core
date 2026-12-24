//go:build linux || darwin

package tagwrite

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// readFileAttrs returns the extended attributes and the access control list.
func readFileAttrs(f *os.File) (map[string][]byte, error) {
	fd := int(f.Fd()) //nolint:gosec // G115: a descriptor is small.
	list, err := growingRead(func(buf []byte) (int, error) { return unix.Flistxattr(fd, buf) })
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) {
		list, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	attrs, total := map[string][]byte{}, 0
	for name := range strings.SplitSeq(string(list), "\x00") {
		if name == "" || isSystemAttr(name) {
			continue
		}
		value, err := growingRead(func(buf []byte) (int, error) { return unix.Fgetxattr(fd, name, buf) })
		if err != nil {
			return nil, fmt.Errorf("read attribute %q: %w", name, err)
		}
		if total += len(value); total > maxFileAttrs {
			return nil, fmt.Errorf("more than %d bytes of attributes", maxFileAttrs)
		}
		attrs[name] = value
	}
	return attrs, readAccessRules(fd, attrs)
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
