//go:build darwin

package encderiv

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

// sunPathMax is the size of sockaddr_un.sun_path.
const sunPathMax = 104

// xucredVersion is XUCRED_VERSION from <sys/ucred.h>.
const xucredVersion = 0

// socketPeerUID returns the effective user of the process that connected
// conn, as the kernel recorded it at connect time (LOCAL_PEERCRED).
func socketPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Xucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED) //nolint:gosec // a socket descriptor fits int
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	if cred.Version != xucredVersion {
		return 0, errors.New("encderiv: unknown peer credential version")
	}
	return int(cred.Uid), nil
}
