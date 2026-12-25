//go:build unix

package scan

import (
	"os"
	"syscall"
)

// Open without waiting for a FIFO writer.
const scanFileOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK

// clearScanFileNonblock restores blocking reads once the file is known to be
// regular, so a network or FUSE filesystem cannot answer a read with EAGAIN.
func clearScanFileNonblock(file *os.File) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var setErr error
	if err := conn.Control(func(fd uintptr) { setErr = syscall.SetNonblock(int(fd), false) }); err != nil {
		return err
	}
	return setErr
}
