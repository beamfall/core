//go:build windows

package remoteaccess

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// feature:self-hosted-relay — the backlog is bytes written less bytes put on
// the wire, and retransmitted bytes do not count as new data sent (CORE-2291).
func TestUnsentBytes(t *testing.T) {
	for _, c := range []struct {
		name                string
		written, out, retra uint64
		want                int64
	}{
		{"nothing written", 0, 0, 0, 0},
		{"all sent", 1000, 1000, 0, 0},
		{"backlog", 50000, 20000, 0, 30000},
		{"retransmits are not progress", 50000, 20000, 5000, 35000},
		{"retransmits above total", 100, 50, 80, 100},
	} {
		if got := unsentBytes(c.written, c.out, uint32(c.retra)); got != c.want { //nolint:gosec // G115: small test values.
			t.Errorf("%s: unsentBytes(%d, %d, %d) = %d, want %d", c.name, c.written, c.out, c.retra, got, c.want)
		}
	}
}

// feature:self-hosted-relay — the dialled carrier writes through the bound
// below TLS, and a relay that never reads leaves the writer held with about
// relayCarrierUnsentLowat unsent. An unbounded writer keeps going until the
// send buffer is full (CORE-2291).
func TestDialBoundedTLSHoldsWriter(t *testing.T) {
	carrier, _ := dialTestCarrier(t)
	bound, ok := carrier.NetConn().(*unsentBoundConn)
	if !ok {
		t.Fatalf("connection below TLS is %T", carrier.NetConn())
	}
	if _, ok := bound.unsent(); !ok {
		t.Skip("SIO_TCP_INFO is not available on this Windows")
	}
	const chunk = 4 << 10
	var written atomic.Int64
	go func() {
		buf := make([]byte, chunk)
		for {
			n, err := carrier.Write(buf)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()

	// Well inside unsentMaxWait, after which one more write is let through.
	time.Sleep(unsentMaxWait / 4)
	before := written.Load()
	time.Sleep(unsentMaxWait / 4)
	if after := written.Load(); after != before {
		t.Fatalf("writer was not held: %d more bytes accepted", after-before)
	}
	unsent, ok := bound.unsent()
	if !ok {
		t.Fatal("no connection info")
	}
	// One TLS record of chunk bytes plus its framing may pass the check.
	if limit := int64(relayCarrierUnsentLowat + 2*chunk); unsent > limit {
		t.Fatalf("%d bytes unsent, want at most %d", unsent, limit)
	}
	if unsent <= 0 {
		t.Fatalf("%d bytes unsent: the relay's window never filled", unsent)
	}
}

// feature:self-hosted-relay — a write deadline ends the bound's wait: the held
// write returns the timeout near the deadline, not after unsentMaxWait.
func TestBoundCarrierWriteHonoursDeadline(t *testing.T) {
	carrier, _ := dialTestCarrier(t)
	bound := carrier.NetConn().(*unsentBoundConn)
	buf := make([]byte, 64<<10)
	const deadline = 300 * time.Millisecond
	start := time.Now()
	if err := bound.SetWriteDeadline(start.Add(deadline)); err != nil {
		t.Fatal(err)
	}
	var err error
	for err == nil {
		_, err = bound.Write(buf)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write ended with %v, want a deadline error", err)
	}
	if took := time.Since(start); took > deadline+unsentMaxWait/4 {
		t.Fatalf("write returned after %v, want about %v", took, deadline)
	}
}
