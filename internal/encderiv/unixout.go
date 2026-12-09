//go:build linux || darwin

package encderiv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// unixOutputSupported reports that this platform takes the encoder's
	// uploads over Unix sockets.
	unixOutputSupported = true
	// unixSegmentWindow is how many segment sockets are bound ahead of the
	// newest segment the encoder has connected to. FFmpeg writes one file
	// at a time, so one would do; the slack covers a reader that is still
	// draining earlier sockets.
	unixSegmentWindow = 8
	// unixLongestName is the longest name a socket is bound under
	// ("seg999999999.m4s").
	unixLongestName = len("seg999999999.m4s")
)

// unixOutput receives a live run's uploads over Unix stream sockets, one
// socket per file name, in a private directory (CORE-3940). FFmpeg's unix
// protocol connects, writes the file and closes, so each connection is one
// upload with no HTTP framing. The kernel records the connecting process's
// credentials at connect time, so the uploader is verified even when it
// has exited before its connection is accepted, which the loopback TCP
// peer check cannot do (ADR-0235): a connection whose peer is not this
// process's effective user, or whose peer cannot be read, fails the run.
//
// The sockets carry no length, so completeness is checked instead:
//   - init.mp4 and segments must be whole top-level ISO-BMFF boxes, init
//     holding a moov and a segment with a moof ending with an mdat after
//     it (a segment with no moof is the styp-only segment FFmpeg writes
//     when it has no samples left, which playback reads as the source end);
//   - a playlist must end with a newline;
//   - a media upload stays staged, unpublished, until the encoder is seen
//     to have moved past it: a connection for a later segment confirms
//     init.mp4 and every earlier segment, and a complete playlist confirms
//     init.mp4 and every segment it lists. FFmpeg rewrites its playlist
//     after each segment, the last one included, so a clean run confirms
//     everything. Finish never publishes a staged upload that is still
//     unconfirmed, and Revoke and Abort discard them: they are what an
//     encoder that died mid-file leaves.
type unixOutput struct {
	e       *endpoint
	sink    *liveSink
	dir     string
	peerUID func(*net.UnixConn) (int, error)
	gate    <-chan struct{}
	done    chan struct{}
	loops   sync.WaitGroup

	mu       sync.Mutex
	reusable []*net.UnixListener
	segments map[int]*net.UnixListener
	next     int // the next segment index to bind
	conns    map[*net.UnixConn]struct{}
	draining bool
	closed   bool

	stageMu     sync.Mutex
	staged      map[string]stagedMedia
	initOK      bool
	through     int // segments up to through are confirmed
	stageClosed bool
}

type stagedMedia struct {
	upload  *stagedUpload
	segment int // -1 for init.mp4
}

// startUnixOutput binds ep's Unix socket output and starts receiving.
func startUnixOutput(ep *endpoint, sink *liveSink, first int, peerUID func(*net.UnixConn) (int, error), gate <-chan struct{}) error {
	dir, err := unixSocketDir()
	if err != nil {
		return err
	}
	o := &unixOutput{
		e:        ep,
		sink:     sink,
		dir:      dir,
		peerUID:  peerUID,
		gate:     gate,
		done:     make(chan struct{}),
		segments: make(map[int]*net.UnixListener),
		next:     first,
		conns:    make(map[*net.UnixConn]struct{}),
		staged:   make(map[string]stagedMedia),
		through:  first - 1,
	}
	ep.out = o
	names := []string{liveInitName, livePlaylistName}
	if sink.session.plaintext {
		names = append(names, liveIndexName)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, name := range names {
		l, err := o.listen(name)
		if err != nil {
			return err
		}
		o.reusable = append(o.reusable, l)
		o.loops.Add(1)
		go o.serve(l, name, false)
	}
	return o.bindThroughLocked(first + unixSegmentWindow - 1)
}

// unixSocketDir makes the private socket directory. Socket paths must fit
// the platform's sun_path; a temporary directory too deep for that falls
// back to /tmp, and the run is refused if neither fits.
func unixSocketDir() (string, error) {
	var lastErr error
	for _, parent := range []string{os.TempDir(), "/tmp"} {
		dir, err := os.MkdirTemp(parent, "bfo-")
		if err != nil {
			lastErr = err
			continue
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		if len(dir)+1+unixLongestName < sunPathMax {
			return dir, nil
		}
		_ = os.Remove(dir)
		lastErr = fmt.Errorf("encderiv: socket directory %q is too long for a Unix socket path", dir)
	}
	return "", lastErr
}

func (o *unixOutput) listen(name string) (*net.UnixListener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(o.dir, name), Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(true)
	return l, nil
}

// bindThroughLocked binds the segment sockets up to last.
func (o *unixOutput) bindThroughLocked(last int) error {
	last = min(last, maxSegmentIndex)
	for ; o.next <= last; o.next++ {
		l, err := o.listen(fmt.Sprintf("seg%05d.m4s", o.next))
		if err != nil {
			return err
		}
		o.segments[o.next] = l
		o.loops.Add(1)
		go o.serve(l, fmt.Sprintf("seg%05d.m4s", o.next), true)
	}
	return nil
}

// arrive records a verified connection for segment k: the window moves to
// k, and sockets for segments the encoder has passed over are closed.
func (o *unixOutput) arrive(k int) {
	o.mu.Lock()
	if !o.closed && !o.draining {
		if err := o.bindThroughLocked(k + unixSegmentWindow); err != nil {
			o.mu.Unlock()
			o.e.fail(errUploadFailure)
			return
		}
		for i, l := range o.segments {
			if i <= k-unixSegmentWindow {
				_ = l.Close()
				delete(o.segments, i)
			}
		}
	}
	o.mu.Unlock()
	o.confirm(true, k-1)
}

// serve accepts on one socket: once for a segment, repeatedly otherwise.
func (o *unixOutput) serve(l *net.UnixListener, name string, once bool) {
	defer o.loops.Done()
	defer func() { _ = l.Close() }()
	if o.gate != nil {
		select {
		case <-o.gate:
		case <-o.done:
			return
		}
	}
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if o.isDraining() {
				o.acceptPending(l, name, once)
			}
			return
		}
		o.handle(conn, name)
		if once {
			return
		}
	}
}

// acceptPending handles the connections already waiting on l once the run
// is draining: the encoder has exited, so no more can arrive.
func (o *unixOutput) acceptPending(l *net.UnixListener, name string, once bool) {
	for {
		if o.isClosed() || !pendingConnection(l) {
			return
		}
		_ = l.SetDeadline(time.Now().Add(time.Second))
		conn, err := l.AcceptUnix()
		if err != nil {
			return
		}
		o.handle(conn, name)
		if once {
			return
		}
	}
}

// pendingConnection reports whether l has a connection waiting, without
// blocking.
func pendingConnection(l *net.UnixListener) bool {
	raw, err := l.SyscallConn()
	if err != nil {
		return false
	}
	ready := false
	_ = raw.Control(func(fd uintptr) {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // a socket descriptor fits int32
		n, err := unix.Poll(fds, 0)
		ready = err == nil && n > 0 && fds[0].Revents&unix.POLLIN != 0
	})
	return ready
}

func (o *unixOutput) isDraining() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.draining && !o.closed
}

func (o *unixOutput) isClosed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.closed
}

func (o *unixOutput) track(conn *net.UnixConn) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return false
	}
	o.conns[conn] = struct{}{}
	return true
}

func (o *unixOutput) untrack(conn *net.UnixConn) {
	o.mu.Lock()
	delete(o.conns, conn)
	o.mu.Unlock()
	_ = conn.Close()
}

// handle receives one upload. The peer is verified before anything else:
// a connection from another user, or one whose user cannot be read, fails
// the run and stops the output.
func (o *unixOutput) handle(conn *net.UnixConn, name string) {
	if !o.track(conn) {
		_ = conn.Close()
		return
	}
	defer o.untrack(conn)
	uid, err := o.peerUID(conn)
	if err != nil || uid != os.Geteuid() {
		o.e.fail(errForbidden)
		o.e.Abort()
		return
	}
	if _, err := o.e.enter(true); err != nil {
		if err == errUploadConcurrency {
			o.e.uploadFailure(err)
			return
		}
		o.e.fail(err)
		return
	}
	defer o.e.exit(true)
	segment := -1
	if digits, ok := strings.CutPrefix(name, "seg"); ok {
		segment, _ = strconv.Atoi(strings.TrimSuffix(digits, ".m4s"))
		o.arrive(segment)
	}
	limit, _ := o.sink.uploadLimit(name)
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	body := &uploadBody{e: o.e, src: conn, rc: conn, remaining: limit}
	var err2 error
	if name == livePlaylistName || name == liveIndexName {
		// The playlist is read whole (it is small) so that the segments it
		// lists are published before it is.
		var data []byte
		if data, err2 = io.ReadAll(&playlistCheck{src: body, o: o}); err2 == nil {
			err2 = o.sink.upload(name, bytes.NewReader(data), o.e.publish)
		}
	} else {
		err2 = o.stage(name, segment, &boxCheck{src: body, segment: segment >= 0})
	}
	switch {
	case err2 == nil && body.err == nil:
	case errors.Is(err2, errUploadExists) && body.err == nil:
		// A restarted encoder sends init.mp4 again; the first copy stays.
		if _, err := io.Copy(io.Discard, body); err != nil {
			o.e.uploadFailure(body.err)
		}
	case errors.Is(err2, errUploadBudget):
		o.e.uploadFailure(errUploadBudget)
	case errors.Is(err2, ErrRevoked), errors.Is(err2, ErrExpired):
		o.e.uploadFailure(err2)
	default:
		o.e.uploadFailure(body.err)
	}
}

// stage stores a media upload unpublished and publishes it at once if it
// is already confirmed.
func (o *unixOutput) stage(name string, segment int, check *boxCheck) error {
	upload, err := o.sink.stage(name, check)
	if err != nil {
		return err
	}
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed {
		upload.discard()
		return ErrRevoked
	}
	if o.confirmedLocked(segment) {
		return upload.commit(o.e.publish)
	}
	if old, ok := o.staged[name]; ok {
		old.upload.discard()
	}
	o.staged[name] = stagedMedia{upload: upload, segment: segment}
	return nil
}

func (o *unixOutput) confirmedLocked(segment int) bool {
	if segment < 0 {
		return o.initOK
	}
	return segment <= o.through
}

// confirm marks init.mp4 (when initOK) and the segments up to through as
// complete and publishes those already staged.
func (o *unixOutput) confirm(initOK bool, through int) {
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed {
		return
	}
	o.initOK = o.initOK || initOK
	o.through = max(o.through, through)
	for name, m := range o.staged {
		if !o.confirmedLocked(m.segment) {
			continue
		}
		delete(o.staged, name)
		if err := m.upload.commit(o.e.publish); err != nil {
			o.e.uploadFailure(failureCause(err))
		}
	}
}

// failureCause maps a publication error to the failure it records.
func failureCause(err error) error {
	switch {
	case errors.Is(err, errUploadBudget):
		return errUploadBudget
	case errors.Is(err, ErrRevoked), errors.Is(err, ErrExpired):
		return err
	}
	return nil
}

// drain stops binding new sockets, handles the connections already
// waiting, and waits for every socket's handler.
func (o *unixOutput) drain() {
	o.mu.Lock()
	o.draining = true
	past := time.Unix(1, 0)
	for _, l := range o.reusable {
		_ = l.SetDeadline(past)
	}
	for _, l := range o.segments {
		_ = l.SetDeadline(past)
	}
	o.mu.Unlock()
	o.loops.Wait()
}

// abort closes every socket and connection and discards staged uploads.
func (o *unixOutput) abort() {
	o.mu.Lock()
	if !o.closed {
		o.closed = true
		close(o.done)
		for _, l := range o.reusable {
			_ = l.Close()
		}
		for _, l := range o.segments {
			_ = l.Close()
		}
		for c := range o.conns {
			_ = c.Close()
		}
	}
	o.mu.Unlock()
	o.stageMu.Lock()
	o.stageClosed = true
	for name, m := range o.staged {
		m.upload.discard()
		delete(o.staged, name)
	}
	o.stageMu.Unlock()
}

// close waits for the socket handlers after abort and removes the socket
// directory.
func (o *unixOutput) close() {
	o.loops.Wait()
	_ = os.RemoveAll(o.dir)
}

// boxCheck passes a media upload through while checking that it is a
// sequence of whole top-level ISO-BMFF boxes: init.mp4 holding a moov, a
// segment that holds a moof ending with an mdat after it. A body that breaks
// off inside a box, or that does not end as its kind must, fails with
// errUploadTruncated. A segment cut at a box boundary before its moof passes
// here; it is never confirmed, because the encoder died writing it.
type boxCheck struct {
	src     io.Reader
	segment bool

	header  [16]byte
	have    int    // header bytes collected for the next box
	left    uint64 // payload bytes left in the current box
	inBox   bool
	boxes   int
	moov    bool
	moof    bool
	endMdat bool
	err     error
}

func (c *boxCheck) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.src.Read(p)
	if scanErr := c.scan(p[:n]); scanErr != nil {
		c.err = scanErr
		return 0, scanErr
	}
	if errors.Is(err, io.EOF) && !c.complete() {
		c.err = errUploadTruncated
		return 0, c.err
	}
	return n, err
}

func (c *boxCheck) complete() bool {
	if c.inBox || c.have > 0 || c.boxes == 0 {
		return false
	}
	if c.segment {
		return !c.moof || c.endMdat
	}
	return c.moov
}

func (c *boxCheck) scan(b []byte) error {
	for len(b) > 0 {
		if c.inBox {
			k := min(c.left, uint64(len(b)))
			c.left -= k
			b = b[k:]
			c.inBox = c.left > 0
			continue
		}
		need := 8
		if c.have >= 8 && be32(c.header[:4]) == 1 {
			need = 16
		}
		k := copy(c.header[c.have:need], b)
		c.have += k
		b = b[k:]
		if c.have < need {
			continue
		}
		if need == 8 && be32(c.header[:4]) == 1 {
			continue // a 64-bit size follows
		}
		size := uint64(be32(c.header[:4]))
		if need == 16 {
			size = uint64(be32(c.header[8:12]))<<32 | uint64(be32(c.header[12:16]))
		}
		if size < uint64(need) {
			return errUploadTruncated // size 0 (to end of file) or smaller than its header
		}
		kind := string(c.header[4:8])
		c.boxes++
		c.moov = c.moov || kind == "moov"
		c.moof = c.moof || kind == "moof"
		c.endMdat = kind == "mdat" && c.moof
		c.left = size - uint64(need)
		c.inBox = c.left > 0
		c.have = 0
	}
	return nil
}

// playlistCheck passes a playlist upload through, refuses one that does not
// end with a newline, and, once it is complete, confirms init.mp4 and every
// segment it lists.
type playlistCheck struct {
	src  io.Reader
	o    *unixOutput
	line []byte
	last byte
	max  int
	seen bool
	err  error
}

func (c *playlistCheck) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.src.Read(p)
	for _, b := range p[:n] {
		c.seen = true
		c.last = b
		if b != '\n' {
			if len(c.line) <= unixLongestName {
				c.line = append(c.line, b)
			}
			continue
		}
		name := strings.TrimSuffix(string(c.line), "\r")
		if liveSegmentName.MatchString(name) {
			if k, convErr := strconv.Atoi(name[3 : len(name)-4]); convErr == nil {
				c.max = max(c.max, k+1)
			}
		}
		c.line = c.line[:0]
	}
	if errors.Is(err, io.EOF) {
		if !c.seen || c.last != '\n' {
			c.err = errUploadTruncated
			return 0, c.err
		}
		c.o.confirm(true, c.max-1)
	}
	return n, err
}
