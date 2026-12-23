//go:build linux

package encderiv

import (
	"net/netip"
	"os"
)

// procSocketTables are the kernel socket tables the peer check reads, in order.
var procSocketTables = []string{"/proc/net/tcp", "/proc/net/tcp6"}

// checkPeer refuses a connection unless its client socket is owned by this
// process's effective user (the one every file and key the server opens is
// checked against). Any same-user peer is accepted: a process running as the
// server's user already holds its key access (ADR-0235 D1, ADR-0045 §2.2).
//
// The check fails closed, with two different refusals:
//   - errForbidden for a live socket another user owns, and when no socket
//     table can be read at all: a refusal that fails the job.
//   - errPeerGone when the socket is absent from the tables or already
//     closed by its owner (an orphaned FIN_WAIT or TIME_WAIT row records uid
//     0, not its owner): the client hung up before the check, as the
//     transcoder does when it aborts a Range read to seek. It refuses the
//     request without implying a foreign process made it.
func checkPeer(peer, server netip.AddrPort) error {
	return checkPeerTables(procSocketTables, os.Geteuid(), peer, server)
}

func checkPeerTables(tables []string, euid int, peer, server netip.AddrPort) error {
	readable := false
	for _, name := range tables {
		file, err := os.Open(name) //nolint:gosec // fixed /proc socket table paths
		if err != nil {
			continue
		}
		uid, st, inode, found, err := peerSocket(file, peer, server)
		_ = file.Close()
		if err != nil {
			return errForbidden
		}
		readable = true
		if found {
			return classifyPeer(uid, st, inode, euid)
		}
	}
	if !readable {
		return errForbidden
	}
	return errPeerGone
}
