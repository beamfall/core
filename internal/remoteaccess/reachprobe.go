package remoteaccess

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Reachability self-test (CORE-1969). The server dials its own public path
// and sends nothing but a TLS ClientHello whose ALPN list carries a one-time
// nonce. Its own TLS listener (wrapped by ProbeResponder) recognises the
// nonce, records it, and aborts the handshake before any certificate, request
// or response is exchanged. No library data, request or credential ever
// travels. The relay path is tested through the relay's public host: the
// relay routes by SNI and forwards the ClientHello byte-blind like any other
// public connection (ADR-0018), so no relay-side probe protocol is needed.
//
// The direct check runs from inside the network: it depends on the gateway
// looping a connection to its own public address back to the LAN (NAT
// hairpin), so its Method is gateway_loopback and a pass is not an outside
// test. A gateway without hairpin refuses or drops that connection even when
// outside clients could connect, so with an active mapping a refused or
// timed-out direct probe reports hairpin_unverified rather than claiming the
// port is closed.
//
// When the relay carrier is connected the direct path is first tested from
// outside (CORE-2030): the relay dials the mapped external address and port
// and sends the same nonce-only ClientHello. The relay dials only the
// requesting connection's own public address, so this opens no new inbound
// exposure, and it reports only whether the connection opened; this server
// decides by whether its listener saw the nonce. A pass is Method
// relay_dial_back. When the relay cannot run the probe (an older relay, a
// target it refuses, rate limiting) the gateway loopback check runs instead.

// Reachability paths.
const (
	ReachPathDirect = "direct"
	ReachPathRelay  = "relay"
)

// How a path was checked: the direct path through the gateway loopback from
// inside the network, the relay path through the relay's public host.
const (
	ReachMethodGatewayLoopback = "gateway_loopback"
	ReachMethodRelay           = "relay"
	// ReachMethodRelayDialBack: the relay dialed the mapped port from
	// outside the network, so a pass is verified from outside.
	ReachMethodRelayDialBack = "relay_dial_back"
)

// Reachability reason codes, a closed vocabulary the Console localizes.
const (
	ReachReasonNotMapped          = "not_mapped"
	ReachReasonDoubleNAT          = "double_nat"
	ReachReasonConnectionRefused  = "connection_refused"
	ReachReasonTimeout            = "timeout"
	ReachReasonWrongResponder     = "wrong_responder"
	ReachReasonRelayNotConfigured = "relay_not_configured"
	ReachReasonRelayDisconnected  = "relay_disconnected"
	ReachReasonProbeError         = "probe_error"
	// ReachReasonHairpinUnverified: the mapping is active but the inside-out
	// loopback probe was refused or timed out, which a gateway without NAT
	// hairpin also causes. Reachability from outside is unknown.
	ReachReasonHairpinUnverified = "hairpin_unverified"
)

const (
	reachALPNPrefix  = "beamfall-reach/"
	reachTimeout     = 5 * time.Second
	reachAlertGrace  = 250 * time.Millisecond
	relayDefaultPort = "443"
)

var errReachProbeSeen = errors.New("remoteaccess: reachability probe received")

// ReachVerdict is the outcome for one path.
type ReachVerdict struct {
	Path      string
	Reachable bool
	// Method is a ReachMethod* code naming how the probe was sent, set
	// whenever a probe ran. Empty when the verdict needed no probe.
	Method string
	// Reason is a ReachReason* code when Reachable is false.
	Reason string
}

// ReachReport is one self-test run over both paths.
type ReachReport struct {
	CheckedAt time.Time
	Direct    ReachVerdict
	Relay     ReachVerdict
}

// ProbeResponder is the listener half: it recognises probe nonces in the
// ClientHello and aborts those handshakes.
type ProbeResponder struct {
	mu      sync.Mutex
	pending map[string]chan struct{}
}

// NewProbeResponder returns an empty responder.
func NewProbeResponder() *ProbeResponder {
	return &ProbeResponder{pending: map[string]chan struct{}{}}
}

// WrapTLSConfig returns a clone of base that aborts any handshake whose
// ClientHello offers a reachability-probe ALPN, and otherwise delegates to
// base's own GetConfigForClient (SNI composition, ACME) unchanged.
func (r *ProbeResponder) WrapTLSConfig(base *tls.Config) *tls.Config {
	if base == nil {
		return nil
	}
	wrapped := base.Clone()
	inner := base.GetConfigForClient
	wrapped.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if r.observe(hello.SupportedProtos) {
			return nil, errReachProbeSeen
		}
		if inner != nil {
			return inner(hello)
		}
		return nil, nil
	}
	return wrapped
}

// observe reports whether protos carry a probe ALPN, signalling a pending
// nonce. An unknown nonce is still a probe and is still aborted.
func (r *ProbeResponder) observe(protos []string) bool {
	probe := false
	for _, p := range protos {
		nonce, ok := strings.CutPrefix(p, reachALPNPrefix)
		if !ok {
			continue
		}
		probe = true
		r.mu.Lock()
		if ch, pending := r.pending[nonce]; pending {
			delete(r.pending, nonce)
			close(ch)
		}
		r.mu.Unlock()
	}
	return probe
}

func (r *ProbeResponder) register(nonce string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	r.mu.Lock()
	r.pending[nonce] = ch
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		delete(r.pending, nonce)
		r.mu.Unlock()
	}
}

// ReachProber is the sending half.
type ReachProber struct {
	responder *ProbeResponder
	dial      func(ctx context.Context, addr string) (net.Conn, error)
	timeout   time.Duration
	now       func() time.Time
}

// NewReachProber returns a prober whose probes the responder recognises.
func NewReachProber(responder *ProbeResponder) *ReachProber {
	return &ReachProber{
		responder: responder,
		dial: func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		},
		timeout: reachTimeout,
		now:     time.Now,
	}
}

// ReachInputs is what the self-test needs to know about each path.
type ReachInputs struct {
	Mapping         PortMapStatus
	RelayConfigured bool
	RelayConnected  bool
	RelayPublicHost string
	// DialBack, when set, asks the relay to dial the mapped port from
	// outside. Nil when no relay carrier is connected.
	DialBack DialBackFunc
}

// DialBackFunc asks the relay to dial target and offer only nonce as ALPN,
// returning the relay's RelayReach* status (RelayClient.DialBackProbe).
type DialBackFunc func(ctx context.Context, target netip.AddrPort, nonce string) (string, error)

// Check probes both paths concurrently.
func (p *ReachProber) Check(ctx context.Context, in ReachInputs) ReachReport {
	report := ReachReport{CheckedAt: p.now().UTC()}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		report.Direct = p.checkDirect(ctx, in.Mapping, in.DialBack)
	}()
	go func() {
		defer wg.Done()
		report.Relay = p.checkRelay(ctx, in)
	}()
	wg.Wait()
	return report
}

func (p *ReachProber) checkDirect(ctx context.Context, m PortMapStatus, dialBack DialBackFunc) ReachVerdict {
	v := ReachVerdict{Path: ReachPathDirect}
	if m.State != PortMapMapped || m.ExternalPort == 0 {
		v.Reason = ReachReasonNotMapped
		return v
	}
	addr := m.ExternalAddress.Unmap()
	if !addr.IsValid() {
		v.Reason = ReachReasonProbeError
		return v
	}
	if !publicAddr(addr) {
		v.Reason = ReachReasonDoubleNAT
		return v
	}
	target := netip.AddrPortFrom(addr, m.ExternalPort)
	if dialBack != nil {
		if reachable, reason, ok := p.probeDialBack(ctx, target, dialBack); ok {
			v.Method = ReachMethodRelayDialBack
			v.Reachable, v.Reason = reachable, reason
			return v
		}
	}
	v.Method = ReachMethodGatewayLoopback
	v.Reachable, v.Reason = p.Probe(ctx, target.String(), addr.String())
	if v.Reason == ReachReasonTimeout || v.Reason == ReachReasonConnectionRefused {
		v.Reason = ReachReasonHairpinUnverified
	}
	return v
}

func (p *ReachProber) checkRelay(ctx context.Context, in ReachInputs) ReachVerdict {
	v := ReachVerdict{Path: ReachPathRelay}
	host := strings.TrimSpace(in.RelayPublicHost)
	switch {
	case !in.RelayConfigured || host == "":
		v.Reason = ReachReasonRelayNotConfigured
		return v
	case !in.RelayConnected:
		v.Reason = ReachReasonRelayDisconnected
		return v
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = host, relayDefaultPort
	}
	v.Method = ReachMethodRelay
	v.Reachable, v.Reason = p.Probe(ctx, net.JoinHostPort(name, port), name)
	return v
}

// Probe sends one nonce ClientHello to addr with SNI serverName and reports
// whether this server's own listener received it.
func (p *ReachProber) Probe(ctx context.Context, addr, serverName string) (bool, string) {
	nonce, err := reachNonce()
	if err != nil {
		return false, ReachReasonProbeError
	}
	seen, done := p.responder.register(nonce)
	defer done()

	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	conn, err := p.dial(ctx, addr)
	if err != nil {
		return false, dialReason(err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	client := tls.Client(conn, &tls.Config{
		ServerName: serverName,
		NextProtos: []string{reachALPNPrefix + nonce},
		MinVersion: tls.VersionTLS12,
	})
	herr := client.HandshakeContext(ctx)
	select {
	case <-seen:
		return true, ""
	default:
	}
	if herr == nil {
		// Something completed a handshake with us: not this server, which
		// always aborts a probe.
		return false, ReachReasonWrongResponder
	}
	// The responder records the nonce before it sends the abort alert, so a
	// short grace covers scheduling between the two.
	grace := time.NewTimer(reachAlertGrace)
	defer grace.Stop()
	select {
	case <-seen:
		return true, ""
	case <-grace.C:
	}
	if ctx.Err() != nil || isTimeout(herr) {
		return false, ReachReasonTimeout
	}
	return false, ReachReasonWrongResponder
}

// probeDialBack asks the relay to probe target from outside. ok is false when
// the relay could not run the probe, so the caller falls back to the gateway
// loopback check.
func (p *ReachProber) probeDialBack(ctx context.Context, target netip.AddrPort, dialBack DialBackFunc) (reachable bool, reason string, ok bool) {
	nonce, err := reachNonce()
	if err != nil {
		return false, "", false
	}
	seen, done := p.responder.register(nonce)
	defer done()
	ctx, cancel := context.WithTimeout(ctx, relayReachHandshakeBound)
	defer cancel()
	status, err := dialBack(ctx, target, nonce)
	if err != nil {
		return false, "", false
	}
	switch status {
	case RelayReachConnected:
		// The relay reports once its ClientHello is answered; the responder
		// records the nonce before it aborts, so a short grace covers the
		// scheduling between the two.
		grace := time.NewTimer(reachAlertGrace)
		defer grace.Stop()
		select {
		case <-seen:
			return true, "", true
		case <-grace.C:
			return false, ReachReasonWrongResponder, true
		}
	case RelayReachRefused:
		return false, ReachReasonConnectionRefused, true
	case RelayReachTimeout:
		return false, ReachReasonTimeout, true
	default:
		return false, "", false
	}
}

func dialReason(err error) string {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return ReachReasonConnectionRefused
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return ReachReasonTimeout
	default:
		return ReachReasonProbeError
	}
}

// publicAddr is false for private, shared (RFC 6598 carrier-grade NAT),
// loopback, link-local, unspecified, cloud IMDS, and canonical IANA
// special-purpose addresses: a gateway reporting one of those sits behind
// another NAT or is not routable from the internet.
func publicAddr(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	if !a.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}

var nonPublicPrefixes = func() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
		"224.0.0.0/4", "240.0.0.0/4",
		"::/96", "::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48",
		"2001::/23", "2002::/16",
		"fc00::/7", "fd00:ec2::/32", "fe80::/10", "fec0::/10", "ff00::/8",
	}
	prefixes := make([]netip.Prefix, len(raw))
	for i, s := range raw {
		prefixes[i] = netip.MustParsePrefix(s)
	}
	return prefixes
}()

func reachNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
