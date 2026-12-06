package lanorigin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

type Verifier interface {
	// Verify authenticates the device owning conn and may return a wrapped
	// connection (for example, a handshaken TLS connection). It runs before
	// Core writes any HTTP request bytes.
	Verify(ctx context.Context, conn net.Conn, binding Binding) (net.Conn, error)
}

type Opener struct {
	registry  *Registry
	dialer    Dialer
	verifiers map[string]Verifier
	global    chan struct{}
}

func NewOpener(registry *Registry, dialer Dialer, verifiers map[string]Verifier, maximumConcurrent int) (*Opener, error) {
	if registry == nil || dialer == nil || maximumConcurrent <= 0 || maximumConcurrent > 1024 {
		return nil, ErrInvalidBinding
	}
	copyVerifiers := make(map[string]Verifier, len(verifiers))
	for id, verifier := range verifiers {
		if !validToken(id, 128, false) || verifier == nil {
			return nil, ErrInvalidBinding
		}
		copyVerifiers[id] = verifier
	}
	return &Opener{registry: registry, dialer: dialer, verifiers: copyVerifiers, global: make(chan struct{}, maximumConcurrent)}, nil
}

func (o *Opener) Open(ctx context.Context, scope Scope, bindingID string, expectedEpoch uint64, request Request) (*http.Response, error) {
	if ctx == nil {
		return nil, ErrBindingRefused
	}
	request.Header = request.Header.Clone()
	binding, leaseCtx, release, err := o.registry.Acquire(ctx, scope, bindingID, expectedEpoch)
	if err != nil {
		return nil, err
	}
	if err := validateRequest(binding.Policy, request); err != nil {
		release()
		return nil, err
	}
	select {
	case o.global <- struct{}{}:
	case <-leaseCtx.Done():
		release()
		return nil, context.Cause(leaseCtx)
	default:
		release()
		return nil, ErrBindingBusy
	}
	releaseAll := sync.OnceFunc(func() {
		<-o.global
		release()
	})
	fail := func(conn net.Conn, cause error) (*http.Response, error) {
		if conn != nil {
			_ = conn.Close()
		}
		releaseAll()
		return nil, cause
	}

	dialCtx, cancelDial := context.WithTimeout(leaseCtx, binding.Policy.ConnectTimeout)
	network := "tcp4"
	if binding.Peer.Addr().Is6() {
		network = "tcp6"
	}
	conn, err := o.dialer.DialContext(dialCtx, network, binding.dialAddress())
	cancelDial()
	if err != nil {
		return fail(conn, requestError("dial"))
	}
	if err := matchConnectedPeer(conn.RemoteAddr(), binding); err != nil {
		return fail(conn, err)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-leaseCtx.Done():
			_ = conn.Close()
			releaseAll()
		case <-done:
		}
	}()
	closeDone := sync.OnceFunc(func() { close(done) })

	verifier := o.verifiers[binding.Verifier.ID]
	if verifier == nil {
		closeDone()
		return fail(conn, requestError("verifier-unavailable"))
	}
	verified, err := verifier.Verify(leaseCtx, conn, binding)
	if err != nil || verified == nil {
		closeDone()
		return fail(conn, requestError("identity"))
	}
	conn = verified
	if err := matchConnectedPeer(conn.RemoteAddr(), binding); err != nil {
		closeDone()
		return fail(conn, err)
	}

	httpRequest, err := http.NewRequestWithContext(leaseCtx, request.Method, "http://bound.invalid"+request.Target, nil)
	if err != nil {
		closeDone()
		return fail(conn, requestError("request"))
	}
	httpRequest.Host = binding.dialAddress()
	httpRequest.Header = request.Header.Clone()
	if err := conn.SetWriteDeadline(time.Now().Add(binding.Policy.HeaderTimeout)); err != nil {
		closeDone()
		return fail(conn, requestError("deadline"))
	}
	if err := httpRequest.Write(conn); err != nil {
		closeDone()
		return fail(conn, requestError("write"))
	}
	if err := conn.SetReadDeadline(time.Now().Add(binding.Policy.HeaderTimeout)); err != nil {
		closeDone()
		return fail(conn, requestError("deadline"))
	}
	wireReader := bufio.NewReaderSize(conn, min(binding.Policy.MaxHeaderBytes, 32*1024))
	header, err := readHeaderBlock(wireReader, binding.Policy.MaxHeaderBytes)
	if err != nil {
		closeDone()
		return fail(conn, requestError("response-header"))
	}
	reader := bufio.NewReader(io.MultiReader(bytes.NewReader(header), wireReader))
	response, err := http.ReadResponse(reader, httpRequest)
	if err != nil {
		closeDone()
		return fail(conn, requestError("response"))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_ = response.Body.Close()
		closeDone()
		return fail(conn, requestError("redirect"))
	}
	_ = conn.SetDeadline(time.Time{})
	response.Body = &boundedBody{
		body: response.Body, conn: conn, remaining: binding.Policy.MaxResponseBytes,
		idle: binding.Policy.IdleTimeout, release: sync.OnceFunc(func() { closeDone(); releaseAll() }),
	}
	return response, nil
}

func matchConnectedPeer(remote net.Addr, binding Binding) error {
	tcp, ok := remote.(*net.TCPAddr)
	if !ok || tcp == nil {
		return requestError("peer")
	}
	addr, ok := netip.AddrFromSlice(tcp.IP)
	if !ok || addr.Is4In6() || uint16(tcp.Port) != binding.Peer.Port() || addr != binding.Peer.Addr() || tcp.Zone != binding.Zone {
		return requestError("peer")
	}
	return nil
}

func readHeaderBlock(reader io.Reader, maximum int) ([]byte, error) {
	if maximum <= 0 {
		return nil, errors.New("invalid header limit")
	}
	result := make([]byte, 0, min(maximum, 4096))
	one := make([]byte, 1)
	for len(result) < maximum {
		n, err := reader.Read(one)
		if n == 1 {
			result = append(result, one[0])
			if len(result) >= 4 && bytes.Equal(result[len(result)-4:], []byte("\r\n\r\n")) {
				return result, nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("response header limit exceeded")
}

type boundedBody struct {
	body      io.ReadCloser
	conn      net.Conn
	remaining int64
	idle      time.Duration
	release   func()
	mu        sync.Mutex
	closed    bool
}

func (b *boundedBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, net.ErrClosed
	}
	if b.remaining == 0 {
		_ = b.conn.SetReadDeadline(time.Now().Add(b.idle))
		var probe [1]byte
		n, err := b.body.Read(probe[:])
		_ = b.closeLocked()
		if n != 0 {
			return 0, requestError("response-bytes")
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	_ = b.conn.SetReadDeadline(time.Now().Add(b.idle))
	n, err := b.body.Read(p)
	b.remaining -= int64(n)
	if err != nil {
		_ = b.closeLocked()
	}
	return n, err
}

func (b *boundedBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closeLocked()
}

func (b *boundedBody) closeLocked() error {
	if b.closed {
		return nil
	}
	b.closed = true
	err := b.body.Close()
	if closeErr := b.conn.Close(); err == nil {
		err = closeErr
	}
	b.release()
	return err
}

func (b Binding) dialAddress() string {
	addr := b.Peer.Addr()
	if b.Zone != "" {
		addr = addr.WithZone(b.Zone)
	}
	return netip.AddrPortFrom(addr, b.Peer.Port()).String()
}
