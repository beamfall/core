//go:build windows

package remoteaccess

import (
	"net"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// A held writer rechecks quickly at first, so a fast link is not paced by
	// the poll, then every unsentPollInterval.
	unsentFastPollInterval = 100 * time.Microsecond
	unsentFastPollFor      = 2 * time.Millisecond
	unsentPollInterval     = time.Millisecond
	// unsentMaxWait bounds one write's wait, so a carrier whose relay has
	// stopped reading falls through to the kernel's own blocking instead of
	// polling forever.
	unsentMaxWait = 2 * time.Second

	// sioTCPInfo is SIO_TCP_INFO, _WSAIORW(IOC_VENDOR, 39): the connection's
	// TCP_INFO_v0, on Windows 10 1703 and later and Windows Server 2019.
	sioTCPInfo = 0xD8000027
)

// tcpInfoV0 is TCP_INFO_v0 (mstcpip.h). Go's natural alignment reproduces the
// C layout, padding included.
type tcpInfoV0 struct {
	State             uint32
	Mss               uint32
	ConnectionTimeMs  uint64
	TimestampsEnabled uint8
	RttUs             uint32
	MinRttUs          uint32
	BytesInFlight     uint32
	Cwnd              uint32
	SndWnd            uint32
	RcvWnd            uint32
	RcvBuf            uint32
	BytesOut          uint64
	BytesIn           uint64
	BytesReordered    uint32
	BytesRetrans      uint32
	FastRetrans       uint32
	DupAcksIn         uint32
	TimeoutEpisodes   uint32
	SynRetrans        uint8
}

// boundTCPUnsentBacklog wraps the connection so each write first waits for the
// unsent backlog to fall to relayCarrierUnsentLowat. Windows has no
// TCP_NOTSENT_LOWAT, and SO_SNDBUF would also cap the bytes in flight, so the
// writer is paced from SIO_TCP_INFO instead (CORE-2291). A system that does not
// answer SIO_TCP_INFO leaves the connection unbounded.
func boundTCPUnsentBacklog(conn *net.TCPConn) net.Conn {
	raw, err := conn.SyscallConn()
	if err != nil {
		return conn
	}
	return &unsentBoundConn{Conn: conn, raw: raw}
}

// unsentBoundConn embeds the connection as a net.Conn, not a *net.TCPConn, so
// no promoted method (ReadFrom) reaches the socket without passing Write.
type unsentBoundConn struct {
	net.Conn
	raw syscall.RawConn
	// written counts the bytes the socket has accepted. SIO_TCP_INFO reports
	// bytes sent but not bytes queued, so the backlog is the difference.
	written atomic.Uint64
	// writeDeadline is the caller's write deadline in Unix nanoseconds, zero
	// for none, so the wait ends when the write itself would time out.
	writeDeadline atomic.Int64
}

func (c *unsentBoundConn) SetDeadline(t time.Time) error {
	c.storeWriteDeadline(t)
	return c.Conn.SetDeadline(t)
}

func (c *unsentBoundConn) SetWriteDeadline(t time.Time) error {
	c.storeWriteDeadline(t)
	return c.Conn.SetWriteDeadline(t)
}

func (c *unsentBoundConn) storeWriteDeadline(t time.Time) {
	if t.IsZero() {
		c.writeDeadline.Store(0)
		return
	}
	c.writeDeadline.Store(t.UnixNano())
}

func (c *unsentBoundConn) Write(p []byte) (int, error) {
	for start := time.Now(); ; {
		unsent, ok := c.unsent()
		if !ok || unsent <= relayCarrierUnsentLowat {
			break
		}
		now := time.Now()
		waited := now.Sub(start)
		if waited >= unsentMaxWait {
			break
		}
		// Past the deadline the write below reports the timeout itself.
		if deadline := c.writeDeadline.Load(); deadline != 0 && now.UnixNano() >= deadline {
			break
		}
		if waited < unsentFastPollFor {
			time.Sleep(unsentFastPollInterval)
		} else {
			time.Sleep(unsentPollInterval)
		}
	}
	n, err := c.Conn.Write(p)
	c.written.Add(uint64(max(n, 0))) //nolint:gosec // G115: max(n, 0) is not negative.
	return n, err
}

// unsent estimates the bytes written but not yet sent.
func (c *unsentBoundConn) unsent() (int64, bool) {
	var info tcpInfoV0
	var infoErr error
	if err := c.raw.Control(func(fd uintptr) {
		var version, returned uint32 // Version 0 asks for TCP_INFO_v0.
		infoErr = windows.WSAIoctl(windows.Handle(fd), sioTCPInfo,
			(*byte)(unsafe.Pointer(&version)), uint32(unsafe.Sizeof(version)),
			(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)),
			&returned, nil, 0)
	}); err != nil || infoErr != nil {
		return 0, false
	}
	return unsentBytes(c.written.Load(), info.BytesOut, info.BytesRetrans), true
}

// unsentBytes is the backlog: bytes written less bytes put on the wire.
// BytesOut counts retransmissions too, so they are taken back out.
func unsentBytes(written, bytesOut uint64, bytesRetrans uint32) int64 {
	sent := bytesOut - min(bytesOut, uint64(bytesRetrans))
	return int64(written) - int64(sent) //nolint:gosec // G115: byte counts of one connection stay far below 2^63.
}
