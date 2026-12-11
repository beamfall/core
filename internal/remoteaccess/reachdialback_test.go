package remoteaccess

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// dialBackRelay is an in-memory relay for the reach probe surface
// (CORE-2030). It answers each reach_probe hello by dialing the requested
// target through gateway, sending a ClientHello that offers only the nonce
// ALPN, and reporting the dial's status as the relay does.
type dialBackRelay struct {
	client  *RelayClient
	gateway func(target netip.AddrPort) (net.Conn, error)
	// answer, when set, replaces the dial-back with a fixed reply frame.
	answer *relayFrame

	mu     sync.Mutex
	hellos []relayHello
}

func newDialBackRelay(t *testing.T, gateway func(netip.AddrPort) (net.Conn, error)) *dialBackRelay {
	t.Helper()
	dir := t.TempDir()
	writeSecret(t, dir, "carrier-secret")
	r := &dialBackRelay{client: newDialableRelay(t, "relay.example.com:7443", dir), gateway: gateway}
	r.client.dial = func(context.Context, string) (net.Conn, error) {
		client, server := net.Pipe()
		go r.serve(server)
		return client, nil
	}
	return r
}

func (r *dialBackRelay) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	frame, err := readRelayFrame(conn)
	if err != nil || frame.Hello == nil {
		return
	}
	r.mu.Lock()
	r.hellos = append(r.hellos, *frame.Hello)
	r.mu.Unlock()
	if r.answer != nil {
		_ = writeRelayFrame(conn, *r.answer)
		return
	}
	status := RelayReachTargetRefused
	if frame.Hello.Surface == relaySurfaceReachProbe && frame.Hello.ReachProbe != nil {
		status = r.dialBack(frame.Hello.ReachProbe)
	}
	_ = writeRelayFrame(conn, relayFrame{
		Type:             relayFrameReachProbeResult,
		ReachProbeResult: &relayReachProbeResult{Status: status},
	})
}

func (r *dialBackRelay) dialBack(probe *relayReachProbe) string {
	addr, err := netip.ParseAddr(probe.Address)
	if err != nil {
		return RelayReachTargetRefused
	}
	conn, err := r.gateway(netip.AddrPortFrom(addr, probe.Port))
	if err != nil {
		return RelayReachRefused
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_ = tls.Client(conn, &tls.Config{
		ServerName: probe.Address,
		NextProtos: []string{reachALPNPrefix + probe.Nonce},
		MinVersion: tls.VersionTLS12,
	}).Handshake()
	return RelayReachConnected
}

func (r *dialBackRelay) seenHellos() []relayHello {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]relayHello(nil), r.hellos...)
}

// forwardingGateway is a fake gateway that forwards the mapped external
// port, and only that port, to serve.
func forwardingGateway(mapped netip.AddrPort, serve func(net.Conn)) func(netip.AddrPort) (net.Conn, error) {
	return func(target netip.AddrPort) (net.Conn, error) {
		if target != mapped {
			return nil, errors.New("connection refused")
		}
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			serve(server)
		}()
		return client, nil
	}
}

func noLoopbackProber(responder *ProbeResponder) (*ReachProber, *int) {
	p := NewReachProber(responder)
	p.timeout = 2 * time.Second
	var loopbacks int
	p.dial = func(context.Context, string) (net.Conn, error) {
		loopbacks++
		return nil, errors.New("gateway has no NAT hairpin")
	}
	return p, &loopbacks
}

var mappedTarget = netip.AddrPortFrom(mappedStatus.ExternalAddress, mappedStatus.ExternalPort)

// TestReachDirectVerifiedFromOutsideByRelayDialBack: with the relay carrier
// up, the direct verdict comes from the relay dialing the mapped port from
// outside, and passes on the nonce this server's listener saw, with no
// gateway loopback probe.
func TestReachDirectVerifiedFromOutsideByRelayDialBack(t *testing.T) {
	responder := NewProbeResponder()
	relay := newDialBackRelay(t, forwardingGateway(mappedTarget, serveTLS(responder, nil)))
	p, loopbacks := noLoopbackProber(responder)
	report := p.Check(context.Background(), ReachInputs{Mapping: mappedStatus, DialBack: relay.client.DialBackProbe})
	if d := report.Direct; !d.Reachable || d.Reason != "" || d.Method != ReachMethodRelayDialBack {
		t.Fatalf("direct = %+v, want reachable via relay_dial_back", d)
	}
	if *loopbacks != 0 {
		t.Fatalf("ran %d gateway loopback probes after an outside pass", *loopbacks)
	}
	hellos := relay.seenHellos()
	if len(hellos) != 1 {
		t.Fatalf("relay saw %d hellos, want 1", len(hellos))
	}
	h := hellos[0]
	if h.Surface != relaySurfaceReachProbe || h.ReachProbe == nil ||
		h.ReachProbe.Address != "203.0.113.7" || h.ReachProbe.Port != 18443 {
		t.Fatalf("hello = %+v, want a reach_probe for 203.0.113.7:18443", h)
	}
	if len(h.Token) == 0 || bytes.Contains(h.Token, []byte("carrier-secret")) {
		t.Fatalf("hello token must be a minted token, not the carrier secret")
	}
	if len(responder.pending) != 0 {
		t.Fatalf("nonce left pending: %d", len(responder.pending))
	}
}

// TestReachDirectClosedFromOutside: a relay that cannot connect to the
// mapped port is an outside answer, reported as such rather than as an
// unverified hairpin.
func TestReachDirectClosedFromOutside(t *testing.T) {
	responder := NewProbeResponder()
	relay := newDialBackRelay(t, func(netip.AddrPort) (net.Conn, error) { return nil, errors.New("refused") })
	p, loopbacks := noLoopbackProber(responder)
	report := p.Check(context.Background(), ReachInputs{Mapping: mappedStatus, DialBack: relay.client.DialBackProbe})
	if d := report.Direct; d.Reachable || d.Reason != ReachReasonConnectionRefused || d.Method != ReachMethodRelayDialBack {
		t.Fatalf("direct = %+v, want connection_refused via relay_dial_back", d)
	}
	if *loopbacks != 0 {
		t.Fatalf("ran %d gateway loopback probes after an outside answer", *loopbacks)
	}
}

// TestReachDirectDialBackWrongResponder: the mapped port answers, but not
// with this server's listener.
func TestReachDirectDialBackWrongResponder(t *testing.T) {
	responder := NewProbeResponder()
	other := NewProbeResponder()
	relay := newDialBackRelay(t, forwardingGateway(mappedTarget, serveTLS(other, nil)))
	p, _ := noLoopbackProber(responder)
	report := p.Check(context.Background(), ReachInputs{Mapping: mappedStatus, DialBack: relay.client.DialBackProbe})
	if d := report.Direct; d.Reachable || d.Reason != ReachReasonWrongResponder || d.Method != ReachMethodRelayDialBack {
		t.Fatalf("direct = %+v, want wrong_responder via relay_dial_back", d)
	}
}

// TestReachDirectFallsBackWhenRelayCannotProbe: an older relay, a target the
// relay refuses, or rate limiting leave the gateway loopback check in charge.
func TestReachDirectFallsBackWhenRelayCannotProbe(t *testing.T) {
	answers := map[string]relayFrame{
		"old relay":      {Type: relayFrameError, Error: "invalid hello"},
		"target refused": {Type: relayFrameReachProbeResult, ReachProbeResult: &relayReachProbeResult{Status: RelayReachTargetRefused}},
		"rate limited":   {Type: relayFrameReachProbeResult, ReachProbeResult: &relayReachProbeResult{Status: RelayReachRateLimited}},
		"unavailable":    {Type: relayFrameReachProbeResult, ReachProbeResult: &relayReachProbeResult{Status: RelayReachUnavailable}},
	}
	for name, answer := range answers {
		responder := NewProbeResponder()
		relay := newDialBackRelay(t, nil)
		relay.answer = &answer
		p, loopbacks := noLoopbackProber(responder)
		report := p.Check(context.Background(), ReachInputs{Mapping: mappedStatus, DialBack: relay.client.DialBackProbe})
		if d := report.Direct; d.Method != ReachMethodGatewayLoopback || d.Reason != ReachReasonProbeError {
			t.Fatalf("%s: direct = %+v, want the gateway loopback result", name, d)
		}
		if *loopbacks != 1 {
			t.Fatalf("%s: ran %d gateway loopback probes, want 1", name, *loopbacks)
		}
	}
}

func TestDialBackProbeRedactsTokenFromRelayErrors(t *testing.T) {
	relay := newDialBackRelay(t, nil)
	relay.answer = &relayFrame{Type: relayFrameError, Error: "unauthorized carrier-secret"}
	_, err := relay.client.DialBackProbe(context.Background(), mappedTarget, strings.Repeat("a", 32))
	if err == nil || strings.Contains(err.Error(), "carrier-secret") {
		t.Fatalf("err = %v, want a refusal without the secret", err)
	}
	relay.answer = &relayFrame{Type: relayFrameError, Error: "invalid hello"}
	if _, err := relay.client.DialBackProbe(context.Background(), mappedTarget, strings.Repeat("a", 32)); !errors.Is(err, ErrRelayInvalidHello) {
		t.Fatalf("err = %v, want ErrRelayInvalidHello", err)
	}
}
