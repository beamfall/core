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
	// connection over the same underlying socket (for example, a handshaken
	// TLS connection). It runs before Core writes any HTTP request bytes, must
	// honor ctx promptly and must not dial or substitute another connection.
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

func (o *Opener) Open(ctx context.Context, scope Scope, bindingID string, request Request) (*http.Response, error) {
	if ctx == nil {
		return nil, ErrBindingRefused
	}
	request.Header = request.Header.Clone()
	binding, leaseCtx, release, err := o.registry.Acquire(ctx, scope, bindingID)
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
		return nil, requestError("cancelled")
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
	rawConn := conn
	done := make(chan struct{})
	go func() {
		select {
		case <-leaseCtx.Done():
			_ = rawConn.Close()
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
	type verifyResult struct {
		conn net.Conn
		err  error
	}
	verifyCtx, cancelVerify := context.WithTimeout(leaseCtx, binding.Policy.VerifyTimeout)
	verifiedResult := make(chan verifyResult, 1)
	go func() {
		verified, verifyErr := verifier.Verify(verifyCtx, rawConn, binding)
		verifiedResult <- verifyResult{conn: verified, err: verifyErr}
	}()
	var result verifyResult
	select {
	case result = <-verifiedResult:
	case <-verifyCtx.Done():
		cancelVerify()
		closeDone()
		return fail(rawConn, requestError("identity-timeout"))
	}
	cancelVerify()
	if result.err != nil || result.conn == nil || leaseCtx.Err() != nil {
		closeDone()
		return fail(conn, requestError("identity"))
	}
	conn = result.conn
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
	if err := o.registry.writeIfCurrent(binding, func() error {
		if leaseCtx.Err() != nil {
			return ErrBindingRefused
		}
		return httpRequest.Write(conn)
	}); err != nil {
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
		closeDone()
		return fail(conn, requestError("redirect"))
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		closeDone()
		return fail(conn, requestError("deadline"))
	}
	body := &boundedBody{
		body: response.Body, conn: conn, remaining: binding.Policy.MaxResponseBytes,
		idle: binding.Policy.IdleTimeout, release: sync.OnceFunc(func() { closeDone(); releaseAll() }),
	}
	body.timer = time.AfterFunc(body.idle, func() { _ = body.Close() })
	response.Body = body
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
	timer     *time.Timer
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
		if err := b.conn.SetReadDeadline(time.Now().Add(b.idle)); err != nil {
			_ = b.closeLocked()
			return 0, requestError("deadline")
		}
		var probe [1]byte
		n, err := b.body.Read(probe[:])
		_ = b.closeLocked()
		if n != 0 {
			return 0, requestError("response-bytes")
		}
		if errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		return 0, requestError("response-body")
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	if err := b.conn.SetReadDeadline(time.Now().Add(b.idle)); err != nil {
		_ = b.closeLocked()
		return 0, requestError("deadline")
	}
	n, err := b.body.Read(p)
	if b.timer != nil {
		b.timer.Reset(b.idle)
	}
	b.remaining -= int64(n)
	if err != nil {
		_ = b.closeLocked()
		if !errors.Is(err, io.EOF) {
			err = requestError("response-body")
		}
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
	if b.timer != nil {
		b.timer.Stop()
	}
	err := b.conn.Close()
	if closeErr := b.body.Close(); err == nil {
		err = closeErr
	}
	b.release()
	if err != nil {
		return requestError("close")
	}
	return nil
}

func (b Binding) dialAddress() string {
	addr := b.Peer.Addr()
	if b.Zone != "" {
		addr = addr.WithZone(b.Zone)
	}
	return netip.AddrPortFrom(addr, b.Peer.Port()).String()
}
