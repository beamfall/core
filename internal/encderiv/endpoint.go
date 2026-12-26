package encderiv

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// tokenBytes is the bearer token's entropy: 256 bits.
	tokenBytes = 32
	// sourcePath is the only resource the endpoint serves under its token.
	sourcePath = "source"
	// copyChunkBytes bounds each body write so revocation and expiry are
	// observed between chunks.
	copyChunkBytes = 64 << 10
	// readHeaderTimeout bounds a request that never finishes its headers.
	readHeaderTimeout = 10 * time.Second
	// maxHeaderBytes bounds the request headers the endpoint will parse.
	maxHeaderBytes = 16 << 10
	// outPath is the prefix of the upload resources a live run accepts
	// (ADR-0236 D1): out/<rung>/<name>.
	outPath = "out"
	// liveUploadConcurrency bounds the PUT handlers admitted per encoder run.
	liveUploadConcurrency = 4
)

// Opener returns a fresh plaintext view of the source. The endpoint opens one
// per request and closes it when the response ends.
type Opener func() (io.ReadSeekCloser, error)

// peerChecker refuses a connection whose client socket the server cannot
// vouch for. On Linux the socket must be owned by this process's user (the
// kernel socket tables); on macOS it must be held by a process the server
// spawned (proc_info); elsewhere every loopback peer is accepted.
type peerChecker func(peer, server netip.AddrPort) error

// defaultPeer is the check a job, capture or live run uses unless it sets
// its own. A variable so tests whose transcoder runs in-process can widen it.
var defaultPeer peerChecker = checkPeer

// uploadSink stores the uploads a live run's encoder sends (ADR-0236 D1). The
// endpoint routes only out/<rung>/<name> for its own rung to it.
type uploadSink interface {
	// uploadLimit reports whether name is on the closed upload list and the
	// most bytes its body may carry.
	uploadLimit(name string) (limit int64, ok bool)
	// upload consumes body and uses publish for the final rename. errUploadExists
	// means the name is already published or reserved and nothing was read.
	upload(name string, body io.Reader, publish func(func() error) error) error
}

var (
	errForbidden      = errors.New("encderiv: request refused")
	errSourceFailure  = errors.New("encderiv: source could not be read")
	errUploadFailure  = errors.New("encderiv: upload could not be stored")
	errUploadTooLarge = errors.New("encderiv: upload exceeds its size limit")
	// errUploadTruncated is a body that ended before its declared end. It
	// must not reach the encryptor as io.ErrUnexpectedEOF, which there means
	// a short final frame, or the partial file would be published.
	errUploadTruncated   = errors.New("encderiv: upload body ended early")
	errUploadExists      = errors.New("encderiv: upload name already published")
	errUploadBudget      = errors.New("upload byte budget exceeded")
	errUploadConcurrency = errors.New("too many concurrent uploads")
)

// endpoint serves one source over loopback HTTP for the life of one job.
type endpoint struct {
	cutoff   func() bool
	token    string
	host     string
	server   netip.AddrPort
	size     int64
	idle     time.Duration
	deadline time.Time
	now      func() time.Time
	peer     peerChecker

	// sink and rung, when sink is set, accept the encoder's uploads under
	// out/<rung>/ (a live run, ADR-0236 D1).
	sink uploadSink
	rung string
	// out, when set, receives the encoder's uploads over Unix sockets
	// instead of sink (see unixOutput).
	out *unixOutput

	srv       *http.Server
	serveDone chan struct{}
	// failed is closed by the first failure, so a live run's owner can kill the
	// encoder at once instead of waiting for it to exit.
	failed chan struct{}
	// link, when set, is the primary endpoint of a two-rung run: this
	// endpoint's first failure fails it too, so one Failed covers the
	// whole process (see LiveRunConfig.PairRung).
	link *endpoint
	// sibling, when set on a two-rung run's primary endpoint, is its pair:
	// upload progress on the primary refreshes the pair's idle clock too, so
	// a long hold on one rung cannot idle-expire the other (CORE-4238).
	sibling *endpoint

	mu            sync.Mutex
	open          Opener
	revoked       bool
	disabled      bool
	expired       bool
	active        int
	activeUploads int
	lastSeen      time.Time
	failErr       error
	inflight      sync.WaitGroup
	// held pauses idle accounting while the encoder is stopped on purpose
	// (LiveRun.Suspend). holds counts every hold change, so a read that
	// timed out across a Suspend or Continue can tell (CORE-0022).
	held  bool
	holds uint64

	abortOnce  sync.Once
	revokeOnce sync.Once
}

type endpointConfig struct {
	cutoff   func() bool
	disabled bool
	open     Opener
	size     int64
	deadline time.Time
	idle     time.Duration
	now      func() time.Time
	peer     peerChecker
	sink     uploadSink
	rung     string
	// noListener starts no HTTP server: a live run whose encoder neither
	// reads the source nor uploads over HTTP needs none.
	noListener bool
}

// startEndpoint listens on an ephemeral IPv4 loopback port and serves until
// Revoke. The listener never binds a non-loopback address.
func startEndpoint(cfg endpointConfig) (*endpoint, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("encderiv: token: %w", err)
	}
	var ln net.Listener
	var server netip.AddrPort
	if !cfg.noListener {
		var err error
		if ln, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			return nil, fmt.Errorf("encderiv: listen: %w", err)
		}
		tcp, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			_ = ln.Close()
			return nil, errors.New("encderiv: listener has no TCP address")
		}
		server = tcp.AddrPort()
		server = netip.AddrPortFrom(server.Addr().Unmap(), server.Port())
	}
	now := cfg.now
	if now == nil {
		now = time.Now
	}
	e := &endpoint{
		token:     hex.EncodeToString(raw),
		host:      server.String(),
		server:    server,
		size:      cfg.size,
		idle:      cfg.idle,
		deadline:  cfg.deadline,
		now:       now,
		peer:      cfg.peer,
		open:      cfg.open,
		disabled:  cfg.disabled,
		cutoff:    cfg.cutoff,
		sink:      cfg.sink,
		rung:      cfg.rung,
		lastSeen:  now(),
		serveDone: make(chan struct{}),
		failed:    make(chan struct{}),
	}
	clear(raw)
	if ln == nil {
		close(e.serveDone)
		return e, nil
	}
	e.srv = &http.Server{
		Handler:           e,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       cfg.idle,
		MaxHeaderBytes:    maxHeaderBytes,
		// The request line carries the token; the server's own diagnostics
		// never reach a log.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	go func() {
		defer close(e.serveDone)
		_ = e.srv.Serve(ln)
	}()
	return e, nil
}

// URL is the transcoder's input. It carries the token, so it is a secret.
func (e *endpoint) URL() string {
	return "http://" + e.host + "/" + e.token + "/" + sourcePath
}

// OutputURL is the base a live run's encoder uploads under: out/<rung>. It
// carries the token, so it is a secret.
func (e *endpoint) OutputURL() string {
	return "http://" + e.host + "/" + e.token + "/" + outPath + "/" + e.rung
}

// Port is the loopback port the transcoder's sandbox must be allowed to reach.
func (e *endpoint) Port() int { return int(e.server.Port()) }

// Err reports the first failure that should fail the job even if the
// transcoder exits cleanly: a source that could not be read, or a token used
// after it was revoked or expired.
func (e *endpoint) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.failErr
}

// Abort refuses requests and closes open connections without joining handlers.
func (e *endpoint) Abort() {
	e.abortOnce.Do(func() {
		e.mu.Lock()
		e.revoked = true
		e.mu.Unlock()
		if e.srv != nil {
			_ = e.srv.Close()
		}
		if e.out != nil {
			e.out.abort()
		}
	})
}

// Revoke aborts the endpoint and joins its handlers and server.
func (e *endpoint) Revoke() {
	e.Abort()
	e.revokeOnce.Do(func() {
		if e.out != nil {
			e.out.close()
		}
		e.inflight.Wait()
		<-e.serveDone
		e.mu.Lock()
		e.open = nil
		e.mu.Unlock()
	})
}

// Drain revokes the token once the requests already sent have been served.
// It stops accepting connections and lets the handlers in flight finish
// before revoking. Use it after the encoder has exited: FFmpeg ends an upload
// without waiting for the answer, so its last upload can still be arriving
// when it exits, and Revoke would cut it off. With the client gone, each
// handler ends at its body's end, or within the idle timeout at worst.
func (e *endpoint) Drain() {
	wait := e.idle
	if wait <= 0 {
		wait = readHeaderTimeout
	}
	if e.out != nil {
		e.out.drain()
	}
	if e.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		_ = e.srv.Shutdown(ctx)
	}
	e.Revoke()
}

// Failed is closed once the endpoint has recorded a failure (see Err).
func (e *endpoint) Failed() <-chan struct{} { return e.failed }

func (e *endpoint) fail(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failLocked(err)
}

func (e *endpoint) failLocked(err error) {
	if err == errUploadBudget || err == errUploadConcurrency {
		// Refuse the token immediately. The encoder owner handles process
		// shutdown after Failed is signaled.
		e.revoked = true
	}
	if e.failErr == nil {
		e.failErr = err
		close(e.failed)
		if e.link != nil {
			// Lock order is pair before primary; a primary never locks its pair.
			e.link.fail(err)
		}
	}
}

// expire ends the token because the encoder stopped making progress.
func (e *endpoint) expire() {
	e.mu.Lock()
	e.expired = true
	e.mu.Unlock()
	e.fail(ErrExpired)
}

// enter admits one request while the token is live and registers it so
// Revoke waits for it.
func (e *endpoint) enter(upload bool) (Opener, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cutOffLocked() || e.disabled || e.open == nil {
		return nil, ErrRevoked
	}
	now := e.now()
	if e.expired || !now.Before(e.deadline) || (e.active == 0 && !e.held && now.Sub(e.lastSeen) > e.idle) {
		e.expired = true
		return nil, ErrExpired
	}
	if upload {
		if e.activeUploads >= liveUploadConcurrency {
			e.failLocked(errUploadConcurrency)
			return nil, errUploadConcurrency
		}
		e.activeUploads++
	}
	e.active++
	e.lastSeen = now
	e.inflight.Add(1)
	return e.open, nil
}

// slotWait reports how long an upload waiting for a slot may wait before
// the token must be checked again: no later than its deadline, and no
// longer than the idle timeout past the last upload progress, which every
// admitted body read and every finished upload records. It returns the
// error enter would once the token is cut off or that time has passed.
// While the endpoint is held the idle bound only paces the recheck.
func (e *endpoint) slotWait() (time.Duration, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cutOffLocked() || e.disabled || e.open == nil {
		return 0, ErrRevoked
	}
	now := e.now()
	wait := e.deadline.Sub(now)
	switch {
	case e.idle > 0 && e.held:
		wait = min(wait, e.idle)
	case e.idle > 0:
		wait = min(wait, e.idle-now.Sub(e.lastSeen))
	}
	if e.expired || wait <= 0 {
		e.expired = true
		return 0, ErrExpired
	}
	return wait, nil
}

// progress records upload progress for the idle timeout: an upload the
// output held on purpose was not stalled by the encoder (CORE-4202).
func (e *endpoint) progress() {
	e.mu.Lock()
	e.lastSeen = e.now()
	sibling := e.sibling
	e.mu.Unlock()
	if sibling != nil {
		sibling.progress()
	}
}

func (e *endpoint) exit(upload bool) {
	e.mu.Lock()
	e.active--
	if upload {
		e.activeUploads--
	}
	e.lastSeen = e.now()
	e.mu.Unlock()
	e.inflight.Done()
}

// hold starts or ends a deliberate encoder stop. A stopped encoder sends
// nothing, and that silence is not a stall: while held, no idle timeout
// expires the token. Either change restarts the idle clock from now, so a
// resumed encoder gets a full idle timeout to send again.
func (e *endpoint) hold(on bool) {
	e.mu.Lock()
	e.held = on
	e.holds++
	e.lastSeen = e.now()
	e.mu.Unlock()
}

// holdState reports whether the endpoint is held and how many hold changes
// it has seen.
func (e *endpoint) holdState() (bool, uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.held, e.holds
}

func (e *endpoint) cutOffLocked() bool {
	return e.revoked || e.cutoff != nil && e.cutoff()
}

// live reports whether an admitted response may write its next chunk.
func (e *endpoint) live() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.liveLocked()
}

// publish serializes the final token check and rename with run revocation.
func (e *endpoint) publish(rename func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.liveLocked(); err != nil {
		return err
	}
	return rename()
}

func (e *endpoint) liveLocked() error {
	if e.cutOffLocked() {
		return ErrRevoked
	}
	now := e.now()
	if e.expired || !now.Before(e.deadline) {
		e.expired = true
		return ErrExpired
	}
	e.lastSeen = now
	return nil
}

// route returns the resource named after the token, and false when the path
// does not carry the token.
func (e *endpoint) route(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/")
	if !ok {
		return "", false
	}
	token, resource, ok := strings.Cut(rest, "/")
	if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(e.token)) != 1 {
		return "", false
	}
	return resource, true
}

// uploadTarget accepts out/<rung>/<name> for this run's rung and a name on the
// sink's closed list.
func (e *endpoint) uploadTarget(resource string) (string, int64, bool) {
	name, ok := strings.CutPrefix(resource, outPath+"/"+e.rung+"/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return "", 0, false
	}
	limit, ok := e.sink.uploadLimit(name)
	return name, limit, ok
}

func (e *endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	resource, ok := e.route(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if resource != sourcePath && e.sink == nil {
		if e.out != nil {
			// The encoder uploads over Unix sockets, so a request with the
			// token for anything but the source is not the encoder's.
			e.fail(errForbidden)
		}
		http.NotFound(w, r)
		return
	}
	// From here the caller has proven the token, so every refusal also fails
	// the job: a token presented wrongly is a token that may have leaked.
	var upload string
	var limit int64
	if resource == sourcePath {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			e.fail(errForbidden)
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	} else {
		if upload, limit, ok = e.uploadTarget(resource); !ok {
			e.fail(errForbidden)
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPut {
			e.fail(errForbidden)
			w.Header().Set("Allow", http.MethodPut)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	}
	if r.Host != e.host {
		e.fail(errForbidden)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if e.peer != nil {
		if err := e.peer(netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port()), e.server); err != nil {
			if errors.Is(err, errPeerGone) {
				// The client hung up before its socket could be checked (an
				// aborted Range read). Refuse it, but only a confirmed foreign
				// socket fails the job.
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			e.fail(errForbidden)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	isUpload := upload != ""
	open, err := e.enter(isUpload)
	if err != nil {
		if err == errUploadConcurrency {
			e.failUpload(w, err)
			return
		}
		e.fail(err)
		http.Error(w, "gone", http.StatusGone)
		return
	}
	defer e.exit(isUpload)
	if isUpload {
		e.receive(w, r, upload, limit)
		return
	}
	e.serveRange(w, r, open)
}

// receive hands one upload body to the sink. The body counts as encoder
// activity while it arrives, and a body that stalls for the idle timeout ends
// the token (ADR-0236 D3).
func (e *endpoint) receive(w http.ResponseWriter, r *http.Request, name string, limit int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.ContentLength > limit {
		w.Header().Set("Connection", "close")
		e.fail(errUploadTooLarge)
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	rc := http.NewResponseController(w)
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
	body := &uploadBody{e: e, src: r.Body, rc: rc, remaining: limit}
	err := e.sink.upload(name, body, e.publish)
	switch {
	case err == nil && body.err == nil:
		w.WriteHeader(http.StatusCreated)
	case errors.Is(err, errUploadExists) && body.err == nil:
		// A restarted encoder sends names an earlier run of the same session
		// already published (init.mp4 every time). The first copy stays; the
		// body is drained and acknowledged with 204 No Content (2xx) so FFmpeg
		// does not treat the duplicate init upload as a fatal 4xx error.
		if _, err := io.Copy(io.Discard, body); err != nil {
			e.failUpload(w, body.err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errUploadBudget):
		e.failUpload(w, errUploadBudget)
	case errors.Is(err, ErrRevoked), errors.Is(err, ErrExpired):
		e.failUpload(w, err)
	default:
		e.failUpload(w, body.err)
	}
}

// failUpload records an upload that did not complete and answers it. A nil
// cause indicates an unexpected sink failure. The connection closes
// after the answer: otherwise the server drains the rest of the body first,
// with no deadline, and a stalled encoder never sees the refusal.
func (e *endpoint) failUpload(w http.ResponseWriter, cause error) {
	w.Header().Set("Connection", "close")
	status, text := e.uploadFailure(cause)
	http.Error(w, text, status)
}

// uploadFailure records an upload that did not complete, as failUpload
// describes, and returns the HTTP answer for it.
func (e *endpoint) uploadFailure(cause error) (int, string) {
	switch {
	case cause == errUploadBudget, cause == errUploadConcurrency:
		e.fail(cause)
		return http.StatusRequestEntityTooLarge, cause.Error()
	case errors.Is(cause, errUploadTooLarge):
		e.fail(errUploadTooLarge)
		return http.StatusRequestEntityTooLarge, "too large"
	case errors.Is(cause, ErrRevoked), errors.Is(cause, ErrExpired):
		e.fail(cause)
		return http.StatusGone, "gone"
	case isTimeout(cause):
		e.expire()
		return http.StatusGone, "gone"
	default:
		e.fail(errUploadFailure)
		return http.StatusInternalServerError, "unavailable"
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// uploadBody is one upload's request body as the sink reads it: each read is
// admitted only while the token is live, may block at most the idle timeout,
// and may not take the body past its limit. err keeps the first failure so
// the endpoint can tell a body failure from a sink failure.
type uploadBody struct {
	e         *endpoint
	src       io.Reader
	rc        interface{ SetReadDeadline(time.Time) error }
	remaining int64
	err       error
}

func (b *uploadBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if err := b.e.live(); err != nil {
		b.err = err
		return 0, err
	}
	// One byte past the limit is enough to tell an oversized body.
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.readHeld(p)
	if int64(n) > b.remaining {
		b.err = errUploadTooLarge
		return 0, b.err
	}
	b.remaining -= int64(n)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = errUploadTruncated
	}
	if err != nil && !errors.Is(err, io.EOF) {
		b.err = err
		return n, err
	}
	// The read can block across revocation. Publication checks again under
	// the endpoint lock.
	if liveErr := b.e.live(); liveErr != nil {
		b.err = liveErr
		return 0, liveErr
	}
	return n, err
}

// readHeld reads src under the idle deadline. A timeout that a hold covered
// (the endpoint is held, or a Suspend or Continue fell inside the read) is
// the stopped encoder's silence, not a stall: the deadline is rearmed and
// the read goes on, as the connection allows after a deadline (CORE-0022).
func (b *uploadBody) readHeld(p []byte) (int, error) {
	for {
		_, before := b.e.holdState()
		if b.e.idle > 0 {
			if err := b.rc.SetReadDeadline(time.Now().Add(b.e.idle)); err != nil {
				return 0, err
			}
		}
		n, err := b.src.Read(p)
		if n > 0 || !isTimeout(err) {
			return n, err
		}
		if held, after := b.e.holdState(); !held && after == before {
			return n, err
		}
		if liveErr := b.e.live(); liveErr != nil {
			return 0, liveErr
		}
	}
}

type sourceReader struct {
	endpoint *endpoint
	source   io.Reader
}

func (r sourceReader) Read(p []byte) (int, error) {
	if err := r.endpoint.live(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

func (e *endpoint) serveRange(w http.ResponseWriter, r *http.Request, open Opener) {
	start, end, partial, ok := parseRange(r.Header.Get("Range"), e.size)
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Accept-Ranges", "bytes")
	if !ok {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(e.size, 10))
		http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if err := e.live(); err != nil {
		http.Error(w, "gone", http.StatusGone)
		return
	}
	src, err := open()
	if err != nil {
		e.fail(errSourceFailure)
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = src.Close() }()
	if err := e.live(); err != nil {
		http.Error(w, "gone", http.StatusGone)
		return
	}
	if _, err := src.Seek(start, io.SeekStart); err != nil {
		e.fail(errSourceFailure)
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	if err := e.live(); err != nil {
		http.Error(w, "gone", http.StatusGone)
		return
	}
	length := end - start + 1
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, e.size))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	buf := make([]byte, copyChunkBytes)
	defer clear(buf)
	reader := sourceReader{endpoint: e, source: src}
	for length > 0 {
		n := int(min(length, int64(len(buf))))
		if _, err := io.ReadFull(reader, buf[:n]); err != nil {
			// A source that fails authentication or ends before its declared
			// length must fail the job even if the transcoder exits cleanly on
			// the short input it saw.
			if errors.Is(err, ErrRevoked) || errors.Is(err, ErrExpired) {
				e.fail(err)
			} else {
				e.fail(errSourceFailure)
			}
			panic(http.ErrAbortHandler)
		}
		// Checked after the read, which can block, so no chunk is written once
		// the token has ended.
		if err := e.live(); err != nil {
			e.fail(err)
			panic(http.ErrAbortHandler)
		}
		if _, err := w.Write(buf[:n]); err != nil {
			// The transcoder closed the connection (a seek, or it is done), or
			// revocation closed it under the write.
			if err := e.live(); err != nil {
				e.fail(err)
			}
			return
		}
		length -= int64(n)
	}
}

// parseRange accepts no Range header or one single bytes=N-M / bytes=N- range
// and reports whether it is satisfiable. Suffix ranges, multiple ranges, other
// units and ranges starting at or beyond the end are refused (416).
func parseRange(header string, size int64) (start, end int64, partial, ok bool) {
	if header == "" {
		return 0, size - 1, false, true
	}
	spec, found := strings.CutPrefix(header, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	first, last, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false, false
	}
	start, okStart := parseDigits(first)
	if !okStart || start >= size {
		return 0, 0, false, false
	}
	end = size - 1
	if last != "" {
		parsed, okEnd := parseDigits(last)
		if !okEnd || parsed < start {
			return 0, 0, false, false
		}
		end = min(parsed, size-1)
	}
	return start, end, true, true
}

func parseDigits(s string) (int64, bool) {
	if s == "" || len(s) > 18 {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}
