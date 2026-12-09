//go:build linux

package encderiv

import (
	"net"

	"golang.org/x/sys/unix"
)

// sunPathMax is the size of sockaddr_un.sun_path.
const sunPathMax = 108

// socketPeerUID returns the user of the process that connected conn, as
// the kernel recorded it at connect time (SO_PEERCRED).
func socketPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) //nolint:gosec // a socket descriptor fits int
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return int(cred.Uid), nil
}
