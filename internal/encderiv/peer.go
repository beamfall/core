package encderiv

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

// errPeerGone is a peer check that found no live client socket: the client
// closed the connection before the check ran (an aborted Range request: the
// transcoder seeks by closing and reopening), so the socket is gone from the
// kernel table or lingers there orphaned, in FIN_WAIT or TIME_WAIT, with its
// owner no longer recorded. The request is refused, but nothing says a
// foreign process sent it, so it does not fail the job the way errForbidden
// does.
var errPeerGone = errors.New("encderiv: peer socket is gone")

// TCP states in the kernel's socket tables (the st column, hex).
const (
	tcpFinWait1 = 0x04
	tcpFinWait2 = 0x05
	tcpTimeWait = 0x06
	tcpClose    = 0x07
	tcpLastAck  = 0x09
	tcpClosing  = 0x0B
)

// peerOrphaned reports whether a client socket in state st has been closed by
// its owner. The kernel reports such a socket's uid as 0 (it no longer has a
// file), so its uid says nothing about who owned it.
func peerOrphaned(st uint8) bool {
	switch st {
	case tcpFinWait1, tcpFinWait2, tcpTimeWait, tcpClose, tcpLastAck, tcpClosing:
		return true
	}
	return false
}

// classifyPeer decides a found client socket: accepted when this process's
// user owns an active socket, errPeerGone when the client already closed it
// (an orphaned closing/TIME_WAIT row has inode 0 and uid 0, or our own user's
// closing socket), errForbidden when another user's live socket holds it.
func classifyPeer(uid uint32, st uint8, inode uint64, euid int) error {
	if peerOrphaned(st) {
		if inode != 0 && int64(uid) != int64(euid) {
			return errForbidden
		}
		return errPeerGone
	}
	if int64(uid) != int64(euid) {
		return errForbidden
	}
	return nil
}

// peerUID finds, in one Linux /proc/net/tcp or /proc/net/tcp6 table, the
// socket whose local address is peer and whose remote address is server (the
// client end of a connection to the endpoint) and returns its owner's uid.
// found is false when no row matches; rows that do not parse cannot match and
// are skipped.
func peerUID(table io.Reader, peer, server netip.AddrPort) (uid uint32, found bool, err error) {
	uid, _, _, found, err = peerSocket(table, peer, server)
	return uid, found, err
}

// peerSocket is peerUID that also returns the socket's TCP state and inode.
func peerSocket(table io.Reader, peer, server netip.AddrPort) (uid uint32, st uint8, inode uint64, found bool, err error) {
	scanner := bufio.NewScanner(table)
	first := true
	for scanner.Scan() {
		if first {
			// The header row names the columns.
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 {
			continue
		}
		local, ok := parseProcAddr(fields[1])
		if !ok || local != peer {
			continue
		}
		remote, ok := parseProcAddr(fields[2])
		if !ok || remote != server {
			continue
		}
		value, err := strconv.ParseUint(fields[7], 10, 32)
		if err != nil {
			continue
		}
		state, err := strconv.ParseUint(fields[3], 16, 8)
		if err != nil {
			continue
		}
		var ino uint64
		if len(fields) >= 10 {
			if parsed, err := strconv.ParseUint(fields[9], 10, 64); err == nil {
				ino = parsed
			}
		}
		return uint32(value), uint8(state), ino, true, nil
	}
	return 0, 0, 0, false, scanner.Err()
}

// parseProcAddr decodes one ADDR:PORT column. The kernel prints each 32-bit
// word of the address as a host-order integer (one word for IPv4, four for
// IPv6) and the port as plain hex.
func parseProcAddr(field string) (netip.AddrPort, bool) {
	addrHex, portHex, ok := strings.Cut(field, ":")
	if !ok || len(portHex) != 4 {
		return netip.AddrPort{}, false
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	raw, err := hex.DecodeString(addrHex)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		binary.NativeEndian.PutUint32(raw[i:i+4], binary.BigEndian.Uint32(raw[i:i+4]))
	}
	var addr netip.Addr
	if len(raw) == 4 {
		addr = netip.AddrFrom4([4]byte(raw))
	} else {
		addr = netip.AddrFrom16([16]byte(raw))
	}
	return netip.AddrPortFrom(addr.Unmap(), uint16(port)), true
}
