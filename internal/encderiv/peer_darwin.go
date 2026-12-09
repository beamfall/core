//go:build darwin

package encderiv

import (
	"encoding/binary"
	"net/netip"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// checkPeer refuses a connection unless its client socket is held by a
// process this server spawned: one of its descendants, which includes the
// transcoder the job started (under sandbox-exec it keeps the same process).
// Another user's process, or any process the server did not start, is
// refused even with the right token. A lookup that fails refuses: the check
// fails closed (ADR-0235 D1).
//
// macOS does not expose other processes' sockets in the kernel's TCP table
// without a private entitlement, so the socket is found through the
// descendants' own file descriptors instead.
func checkPeer(peer, server netip.AddrPort) error {
	return checkPeerIn(darwinProcs{}, os.Getpid(), peer, server)
}

// procSource reads the processes and sockets checkPeer looks at. A seam so
// tests can describe processes that cannot be created on demand.
type procSource interface {
	children(pid int) ([]int, error)
	sockets(pid int) ([]sockAddrs, error)
}

// sockAddrs is a TCP socket's local and remote address.
type sockAddrs struct {
	local, remote netip.AddrPort
}

// maxPeerProcs bounds how many descendants checkPeer reads.
const maxPeerProcs = 64

func checkPeerIn(src procSource, self int, peer, server netip.AddrPort) error {
	want := sockAddrs{
		local:  netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port()),
		remote: netip.AddrPortFrom(server.Addr().Unmap(), server.Port()),
	}
	queue, err := src.children(self)
	if err != nil {
		return errForbidden
	}
	for seen := 0; len(queue) > 0 && seen < maxPeerProcs; seen++ {
		pid := queue[0]
		queue = queue[1:]
		// A process that exits or cannot be read mid-walk cannot hold the
		// socket for this check; it is skipped, and a socket found nowhere
		// refuses.
		if socks, err := src.sockets(pid); err == nil {
			for _, s := range socks {
				if s == want {
					return nil
				}
			}
		}
		if kids, err := src.children(pid); err == nil {
			queue = append(queue, kids...)
		}
	}
	return errForbidden
}

// darwinProcs reads processes through the proc_info system call, the call
// behind libproc, without cgo.
type darwinProcs struct{}

// proc_info calls, flavors and the record layouts read from them (xnu
// bsd/sys/proc_info.h).
const (
	procInfoCallListPIDs = 1
	procInfoCallPIDInfo  = 2
	procInfoCallFDInfo   = 3

	procPPIDOnly          = 6 // proc_listpids type: children of one parent
	procPIDListFDs        = 1 // struct proc_fdinfo[]
	procPIDFDSocketInfo   = 3 // struct socket_fdinfo
	proxFDTypeSocket      = 2
	procFDInfoSize        = 8
	socketFDInfoSize      = 792
	sockFamily            = 184 // psi.soi_family
	sockKind              = 256 // psi.soi_kind
	sockInFport           = 264 // psi.soi_proto in_sockinfo insi_fport: an int whose first two bytes are the port in network order
	sockInLport           = 268
	sockInVflag           = 288
	sockInFaddr           = 296 // in6_addr, or in4in6_addr with the IPv4 address last
	sockInLaddr           = 312
	sockInfoKindTCP       = 2
	inpIPv4               = 0x1
	inpIPv6               = 0x2
	procListInitialLength = 64
)

// procInfo makes the proc_info system call directly. x/sys has no libSystem
// wrapper for it and the manager does not use cgo; the call number has not
// changed since it was added, and a call that stops working only refuses
// connections (TestCheckPeerDarwinReadsRealProcesses catches it).
func procInfo(call, pid, flavor int, arg uint64, buf []byte) (int, error) {
	//nolint:staticcheck // SA1019: no libSystem wrapper exists for proc_info.
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, uintptr(call), uintptr(pid), uintptr(flavor),
		uintptr(arg), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) // #nosec G103 G115 -- buf outlives the call; arguments are small non-negative values.
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}

// procList fills a growing buffer until the call leaves room to spare, so
// the list it returns is not cut short.
func procList(call, pid, flavor, item int) ([]byte, error) {
	buf := make([]byte, procListInitialLength*item)
	for {
		n, err := procInfo(call, pid, flavor, 0, buf)
		if err != nil {
			return nil, err
		}
		if n < len(buf) {
			return buf[:n-n%item], nil
		}
		buf = make([]byte, 2*len(buf))
	}
}

func (darwinProcs) children(pid int) ([]int, error) {
	buf, err := procList(procInfoCallListPIDs, procPPIDOnly, pid, 4)
	if err != nil {
		return nil, err
	}
	var pids []int
	for i := 0; i+4 <= len(buf); i += 4 {
		if p := int(int32(binary.LittleEndian.Uint32(buf[i:]))); p > 0 { //nolint:gosec // a pid is an int32
			pids = append(pids, p)
		}
	}
	return pids, nil
}

func (darwinProcs) sockets(pid int) ([]sockAddrs, error) {
	fds, err := procList(procInfoCallPIDInfo, pid, procPIDListFDs, procFDInfoSize)
	if err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	info := make([]byte, socketFDInfoSize)
	var socks []sockAddrs
	for i := 0; i+procFDInfoSize <= len(fds); i += procFDInfoSize {
		if le.Uint32(fds[i+4:]) != proxFDTypeSocket {
			continue
		}
		fd := le.Uint32(fds[i:])
		if fd > 1<<31-1 {
			continue
		}
		n, err := procInfo(procInfoCallFDInfo, pid, procPIDFDSocketInfo, uint64(fd), info)
		if err != nil || n < socketFDInfoSize {
			continue
		}
		if s, ok := parseSocketFDInfo(info); ok {
			socks = append(socks, s)
		}
	}
	return socks, nil
}

// parseSocketFDInfo reads a TCP socket's IPv4 or IPv6 addresses from a
// socket_fdinfo record.
func parseSocketFDInfo(b []byte) (sockAddrs, bool) {
	le, be := binary.LittleEndian, binary.BigEndian
	if len(b) < socketFDInfoSize {
		return sockAddrs{}, false
	}
	family := le.Uint32(b[sockFamily:])
	kind := le.Uint32(b[sockKind:])
	if (family != unix.AF_INET && family != unix.AF_INET6) || kind != sockInfoKindTCP {
		return sockAddrs{}, false
	}
	var laddr, faddr netip.Addr
	switch vflag := b[sockInVflag]; {
	case vflag&inpIPv4 != 0:
		laddr = netip.AddrFrom4([4]byte(b[sockInLaddr+12 : sockInLaddr+16]))
		faddr = netip.AddrFrom4([4]byte(b[sockInFaddr+12 : sockInFaddr+16]))
	case vflag&inpIPv6 != 0:
		laddr = netip.AddrFrom16([16]byte(b[sockInLaddr : sockInLaddr+16])).Unmap()
		faddr = netip.AddrFrom16([16]byte(b[sockInFaddr : sockInFaddr+16])).Unmap()
	default:
		return sockAddrs{}, false
	}
	return sockAddrs{
		local:  netip.AddrPortFrom(laddr, be.Uint16(b[sockInLport:])),
		remote: netip.AddrPortFrom(faddr, be.Uint16(b[sockInFport:])),
	}, true
}
