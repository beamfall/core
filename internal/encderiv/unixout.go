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
	"slices"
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
//     init.mp4 and every earlier segment, and a playlist ending with a
//     newline confirms init.mp4 and every segment it lists (FFmpeg closes
//     a segment before it lists it, so even a cut playlist lists only whole
//     segments). FFmpeg rewrites its playlist after each segment, the last
//     one included, so a clean run confirms everything;
//   - a playlist stays staged too, because FFmpeg flushes it in 32 KiB
//     pieces and a cut that falls on a line boundary still ends with a
//     newline. One whose final line is neither a segment URI nor
//     #EXT-X-ENDLIST was cut mid-entry and is discarded. Any other is
//     confirmed by the encoder's next upload of the same playlist or by a
//     segment it does not yet list, and at Finish only if its final tag is
//     #EXT-X-ENDLIST, which FFmpeg writes last. A
//     confirmed playlist is published once every segment it lists has
//     been, never one listing fewer segments than one already published.
//
// Finish never publishes a staged upload that is still unconfirmed, and
// Revoke and Abort discard them: they are what an encoder that died
// mid-file leaves. A segment a playlist listed that was never stored fails
// the run at Finish, so a lost segment is never silent.
//
// With a publication limit (LiveRunConfig.PublishLimit) the output is the
// uploaded run's stage (CORE-4202): confirmed segments publish in segment
// order only up to the limit, and init.mp4 only together with or after the
// first segment this run publishes, so neither a cold launch nor a
// restarted encoder makes an init public before a validated segment. A
// segment more than unixSegmentWindow past the last published one is held
// unread, before it takes an upload slot, so the encoder blocks writing it
// and no socket is bound past it until publication catches up.
type unixOutput struct {
	e       *endpoint
	sink    *liveSink
	dir     string
	peerUID func(*net.UnixConn) (int, error)
	gate    <-chan struct{}
	done    chan struct{}
	loops   sync.WaitGroup
	// slots bounds the uploads handled at once to the endpoint's limit.
	// FFmpeg finishes a write into the socket buffer and moves on without
	// waiting for it to be read, so under slow storage more connections can
	// be waiting than the limit allows: they wait here for a slot instead
	// of tripping the limit and failing the run (CORE-3963).
	slots chan struct{}
	// limit is the highest segment that may be published, nil for no limit.
	// It is called with stageMu held.
	limit func() int
	// drained closes when the encoder has exited (drain), releasing held
	// segments: nothing more can arrive.
	drained chan struct{}

	mu       sync.Mutex
	reusable []*net.UnixListener
	segments map[int]*net.UnixListener
	next     int // the next segment index to bind
	conns    map[*net.UnixConn]struct{}
	draining bool
	closed   bool

	stageMu     sync.Mutex
	staged      map[string]stagedMedia
	playlists   map[string]*playlistSlot
	initOK      bool
	through     int // segments up to through are confirmed
	stored      int // segments up to stored are published
	storedPast  map[int]bool
	unstored    map[int]bool // segments a playlist listed, not yet stored
	arrived     int          // the highest segment whose connection arrived
	stageClosed bool
	// mediaOut records that this run published a segment of its own, after
	// which a limited run's init.mp4 may publish.
	mediaOut bool
	// advanced closes, and is replaced, whenever stored advances or the
	// limit is read again, waking held segments.
	advanced chan struct{}
}

type stagedMedia struct {
	upload  *stagedUpload
	segment int // -1 for init.mp4
}

// stagedPlaylist is a playlist upload held until it is confirmed.
type stagedPlaylist struct {
	upload   *stagedUpload // nil for live.m3u8, which core discards
	last     int           // the highest segment it lists, -1 for none
	segments []int         // every segment it lists
	endlist  bool          // its final tag is #EXT-X-ENDLIST
}

func (p *stagedPlaylist) discard() {
	if p != nil && p.upload != nil {
		p.upload.discard()
	}
}

// playlistSlot holds one playlist name's staged uploads: the newest, not
// yet confirmed, and the newest confirmed one, waiting for its segments.
type playlistSlot struct {
	pending   *stagedPlaylist
	ready     *stagedPlaylist
	published int // the highest segment a published copy listed
}

// startUnixOutput binds ep's Unix socket output and starts receiving. With
// parent set, the socket directory is parent/<sub> (a two-rung run's second
// rung, inside the first rung's directory and so inside the confinement the
// encoder already holds for it).
func startUnixOutput(ep *endpoint, sink *liveSink, first int, peerUID func(*net.UnixConn) (int, error), gate <-chan struct{}, parent string, limit func() int) error {
	var dir string
	var err error
	if parent != "" {
		dir, err = unixNestedSocketDir(parent)
	} else {
		dir, err = unixSocketDir()
	}
	if err != nil {
		return err
	}
	o := &unixOutput{
		e:          ep,
		sink:       sink,
		dir:        dir,
		peerUID:    peerUID,
		gate:       gate,
		done:       make(chan struct{}),
		slots:      make(chan struct{}, liveUploadConcurrency),
		limit:      limit,
		drained:    make(chan struct{}),
		advanced:   make(chan struct{}),
		segments:   make(map[int]*net.UnixListener),
		next:       first,
		conns:      make(map[*net.UnixConn]struct{}),
		staged:     make(map[string]stagedMedia),
		playlists:  make(map[string]*playlistSlot),
		through:    first - 1,
		stored:     first - 1,
		storedPast: make(map[int]bool),
		unstored:   make(map[int]bool),
		arrived:    first - 1,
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
	socketDirMu.Lock()
	defer socketDirMu.Unlock()
	var lastErr error
	for _, parent := range []string{os.TempDir(), "/tmp"} {
		dir, err := os.MkdirTemp(parent, socketDirPrefix+strconv.Itoa(os.Getpid())+"-")
		if err != nil {
			lastErr = err
			continue
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		if len(dir)+1+unixLongestName < sunPathMax {
			if err := os.WriteFile(filepath.Join(dir, socketDirMarker), nil, 0o600); err != nil {
				_ = os.Remove(dir)
				return "", err
			}
			liveSocketDirs.Store(dir, struct{}{})
			return dir, nil
		}
		_ = os.Remove(dir)
		lastErr = fmt.Errorf("encderiv: socket directory %q is too long for a Unix socket path", dir)
	}
	return "", lastErr
}

// unixPairSubdir names a two-rung run's second socket directory inside the
// first's.
const unixPairSubdir = "pair"

// unixNestedSocketDir makes parent/pair, refusing a path too long for a
// Unix socket.
func unixNestedSocketDir(parent string) (string, error) {
	dir := filepath.Join(parent, unixPairSubdir)
	if len(dir)+1+unixLongestName >= sunPathMax {
		return "", fmt.Errorf("encderiv: socket directory %q is too long for a Unix socket path", dir)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("encderiv: pair socket directory: %w", err)
	}
	return dir, nil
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
		l, err := o.listen(segmentName(o.next))
		if err != nil {
			return err
		}
		o.segments[o.next] = l
		o.loops.Add(1)
		go o.serve(l, segmentName(o.next), true)
	}
	return nil
}

// segmentName is segment k's file and socket name.
func segmentName(k int) string { return fmt.Sprintf("seg%05d.m4s", k) }

// arrive records a verified connection for segment k: the window moves to
// k, and sockets for segments the encoder has passed over are closed. A
// passed-over socket with a connection waiting stays open: FFmpeg writes
// one file at a time, so that connection was made before segment k's, and
// the socket's own accept handles it and then closes the socket. Since
// FFmpeg connected to segment k after every earlier one, a passed-over
// socket with nothing waiting can get no connection that matters.
func (o *unixOutput) arrive(k int) {
	o.mu.Lock()
	if !o.closed && !o.draining {
		if err := o.bindThroughLocked(k + unixSegmentWindow); err != nil {
			o.mu.Unlock()
			o.e.fail(errUploadFailure)
			return
		}
		for i, l := range o.segments {
			if i <= k-unixSegmentWindow && !pendingConnection(l) {
				_ = l.Close()
				delete(o.segments, i)
			}
		}
	}
	o.mu.Unlock()
	o.confirm(true, k-1, k)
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
	segment := -1
	if digits, ok := strings.CutPrefix(name, "seg"); ok {
		segment, _ = strconv.Atoi(strings.TrimSuffix(digits, ".m4s"))
		if !o.awaitWindow(segment) {
			return
		}
	}
	if !o.acquireSlot() {
		return
	}
	defer o.releaseSlot()
	if _, err := o.e.enter(true); err != nil {
		if err == errUploadConcurrency {
			o.e.uploadFailure(err)
			return
		}
		o.e.fail(err)
		return
	}
	defer o.e.exit(true)
	if segment >= 0 {
		o.arrive(segment)
	}
	limit, _ := o.sink.uploadLimit(name)
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	body := &uploadBody{e: o.e, src: conn, rc: conn, remaining: limit}
	var err2 error
	if name == livePlaylistName || name == liveIndexName {
		// The playlist is read whole (it is small) so that it can be held
		// until it is confirmed and the segments it lists are published.
		check := &playlistCheck{src: body}
		var data []byte
		if data, err2 = io.ReadAll(check); err2 == nil {
			err2 = o.stagePlaylist(name, data, check.segments, check.endlist, check.complete)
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

// acquireSlot waits for an upload slot. Slow storage makes it wait, which
// is the backpressure FFmpeg needs (CORE-3963). The wait is bounded as the
// token is: it ends when the output stops or the run fails, and it fails
// the run once the token is cut off, reaches its deadline, or sees no
// upload progress for the idle timeout, as a stalled upload would. It
// reports whether the caller holds a slot and must release it.
func (o *unixOutput) acquireSlot() bool {
	select {
	case o.slots <- struct{}{}:
		return true
	default:
	}
	for {
		wait, err := o.e.slotWait()
		if err != nil {
			o.e.fail(err)
			return false
		}
		timer := time.NewTimer(wait)
		select {
		case o.slots <- struct{}{}:
			timer.Stop()
			return true
		case <-o.done:
			timer.Stop()
			return false
		case <-o.e.Failed():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

// releaseSlot frees an upload slot for acquireSlot.
func (o *unixOutput) releaseSlot() { <-o.slots }

// awaitWindow holds segment k's connection unread while a limited run's
// segments staged past the last published one fill unixSegmentWindow
// (CORE-4202). The encoder then blocks writing k, its arrival is not
// recorded, and so no socket is bound past the window: the scratch the run
// holds unpublished stays bounded however far the encoder could run ahead.
// The hold ends when publication catches up or the encoder has exited, and
// counts as upload progress, so the idle timeout does not fail the upload
// it deliberately stalled. The hold is bounded by the token's own deadline:
// a window that never advances fails the run with ErrExpired at the TTL
// instead of pinning the connection and its staged scratch past it. It
// reports false once the output stops or the run fails.
func (o *unixOutput) awaitWindow(k int) bool {
	held := false
	var expiry *time.Timer
	var expired <-chan time.Time
	defer func() {
		if expiry != nil {
			expiry.Stop()
		}
	}()
	for {
		o.stageMu.Lock()
		if o.limit == nil || o.stageClosed || k <= o.stored+unixSegmentWindow {
			o.stageMu.Unlock()
			if held {
				o.e.progress()
			}
			return true
		}
		wake := o.advanced
		o.stageMu.Unlock()
		held = true
		if expiry == nil {
			remaining := o.e.deadline.Sub(o.e.now())
			if remaining <= 0 {
				o.e.expire()
				return false
			}
			expiry = time.NewTimer(remaining)
			expired = expiry.C
		}
		select {
		case <-wake:
		case <-o.drained:
			o.e.progress()
			return true
		case <-o.done:
			return false
		case <-o.e.Failed():
			return false
		case <-expired:
			o.e.expire()
			return false
		}
	}
}

// publish publishes the confirmed uploads a raised limit now admits.
func (o *unixOutput) publish() {
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed || o.limit == nil {
		return
	}
	o.publishStagedLocked()
	o.publishPlaylistsLocked()
	o.wakeLocked()
}

// wakeLocked wakes the segments awaitWindow holds to check again.
func (o *unixOutput) wakeLocked() {
	close(o.advanced)
	o.advanced = make(chan struct{})
}

// publishStagedLocked publishes a limited run's confirmed media in segment
// order up to the limit. init.mp4 goes first, only once a segment of this
// run is published or about to be, so it never precedes a validated
// segment. A publication error fails the run, and the rest stays staged
// for abort to discard.
func (o *unixOutput) publishStagedLocked() {
	limit := o.limit()
	var ready []string
	for name, m := range o.staged {
		if m.segment >= 0 && m.segment <= limit && o.confirmedLocked(m.segment) {
			ready = append(ready, name)
		}
	}
	slices.SortFunc(ready, func(a, b string) int { return o.staged[a].segment - o.staged[b].segment })
	if init, ok := o.staged[liveInitName]; ok && o.initOK && (o.mediaOut || len(ready) > 0) {
		delete(o.staged, liveInitName)
		if err := o.commitLocked(init); err != nil {
			o.e.uploadFailure(failureCause(err))
			return
		}
	}
	for _, name := range ready {
		m := o.staged[name]
		delete(o.staged, name)
		if err := o.commitLocked(m); err != nil {
			o.e.uploadFailure(failureCause(err))
			return
		}
		o.mediaOut = true
	}
}

// stage stores a media upload unpublished and publishes it at once if it
// is already confirmed.
func (o *unixOutput) stage(name string, segment int, check *boxCheck) error {
	upload, err := o.sink.stage(name, check)
	if errors.Is(err, errUploadExists) && segment >= 0 {
		// An earlier run published this segment.
		o.stageMu.Lock()
		o.storedLocked(segment)
		o.stageMu.Unlock()
	}
	if err != nil {
		return err
	}
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed {
		upload.discard()
		return ErrRevoked
	}
	m := stagedMedia{upload: upload, segment: segment}
	if o.limit == nil && o.confirmedLocked(segment) {
		return o.commitLocked(m)
	}
	if old, ok := o.staged[name]; ok {
		old.upload.discard()
	}
	o.staged[name] = m
	if o.limit != nil {
		o.publishStagedLocked()
	}
	return nil
}

// commitLocked publishes a confirmed media upload and then any confirmed
// playlist that was waiting for it.
func (o *unixOutput) commitLocked(m stagedMedia) error {
	if err := m.upload.commit(o.e.publish); err != nil {
		return err
	}
	if m.segment >= 0 {
		o.storedLocked(m.segment)
	}
	return nil
}

// storedLocked records segment k as published, and publishes the confirmed
// playlists it completes.
func (o *unixOutput) storedLocked(k int) {
	if k <= o.stored {
		return
	}
	delete(o.unstored, k)
	o.storedPast[k] = true
	for o.storedPast[o.stored+1] {
		delete(o.storedPast, o.stored+1)
		o.stored++
	}
	o.wakeLocked()
	o.publishPlaylistsLocked()
}

// storedAllLocked reports whether every segment in ks is published.
func (o *unixOutput) storedAllLocked(ks []int) bool {
	for _, k := range ks {
		if k > o.stored && !o.storedPast[k] {
			return false
		}
	}
	return true
}

// stagePlaylist holds a playlist upload: index.m3u8 in a staged file,
// live.m3u8 (which core discards) as what it lists. The upload confirms
// init.mp4, the segments it lists, and the same playlist's previous upload.
//
// FFmpeg ends every playlist it writes with a segment URI or
// #EXT-X-ENDLIST, so one ending in any other tag was cut mid-entry: it still
// confirms the whole segments it lists, but it is discarded. A segment past
// the playlist's last that already arrived confirms it at once: FFmpeg writes
// the playlist before it opens the next segment, but the two connections are
// handled concurrently, so the segment's can be seen first.
func (o *unixOutput) stagePlaylist(name string, data []byte, segments []int, endlist, complete bool) error {
	last := -1
	for _, k := range segments {
		last = max(last, k)
	}
	p := &stagedPlaylist{last: last, segments: segments, endlist: endlist}
	if name == liveIndexName && complete {
		upload, err := o.sink.stage(name, bytes.NewReader(data))
		if err != nil {
			return err
		}
		p.upload = upload
	}
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed {
		p.discard()
		return ErrRevoked
	}
	slot := o.playlists[name]
	if slot == nil {
		slot = &playlistSlot{published: -1}
		o.playlists[name] = slot
	}
	slot.promote()
	if complete {
		slot.pending = p
		if o.arrived > last {
			slot.promote()
		}
	}
	for _, k := range segments {
		if !o.storedAllLocked([]int{k}) {
			o.unstored[k] = true
		}
	}
	o.confirmLocked(true, last, -1)
	o.publishPlaylistsLocked()
	return nil
}

// promote confirms the slot's pending playlist, which replaces an older
// confirmed one that is still waiting.
func (s *playlistSlot) promote() {
	if s.pending == nil {
		return
	}
	s.ready.discard()
	s.ready, s.pending = s.pending, nil
}

// publishPlaylistsLocked publishes each confirmed playlist whose segments
// are all published. One that lists no segment, or fewer than a copy
// already published, is discarded instead.
func (o *unixOutput) publishPlaylistsLocked() {
	for _, slot := range o.playlists {
		p := slot.ready
		if p == nil || !o.storedAllLocked(p.segments) {
			continue
		}
		slot.ready = nil
		if p.last < 0 || p.last < slot.published {
			p.discard()
			continue
		}
		slot.published = p.last
		if p.upload == nil {
			continue
		}
		if err := p.upload.commit(o.e.publish); err != nil {
			o.e.uploadFailure(failureCause(err))
		}
	}
}

func (o *unixOutput) confirmedLocked(segment int) bool {
	if segment < 0 {
		return o.initOK
	}
	return segment <= o.through
}

// confirm marks init.mp4 (when initOK) and the segments up to through as
// complete and publishes those already staged. A connection for segment
// arrived (-1 for none) also confirms each pending playlist that does not
// list it: the encoder finished that playlist before moving on.
func (o *unixOutput) confirm(initOK bool, through, arrived int) {
	o.stageMu.Lock()
	defer o.stageMu.Unlock()
	if o.stageClosed {
		return
	}
	o.confirmLocked(initOK, through, arrived)
}

func (o *unixOutput) confirmLocked(initOK bool, through, arrived int) {
	o.initOK = o.initOK || initOK
	o.through = max(o.through, through)
	if arrived >= 0 {
		o.arrived = max(o.arrived, arrived)
		for _, slot := range o.playlists {
			if slot.pending != nil && slot.pending.last < arrived {
				slot.promote()
			}
		}
	}
	if o.limit != nil {
		o.publishStagedLocked()
		o.publishPlaylistsLocked()
		return
	}
	for name, m := range o.staged {
		if !o.confirmedLocked(m.segment) {
			continue
		}
		delete(o.staged, name)
		if err := o.commitLocked(m); err != nil {
			o.e.uploadFailure(failureCause(err))
		}
	}
	o.publishPlaylistsLocked()
}

// finishPlaylists runs once the encoder has exited and every upload it sent
// is handled: a pending playlist whose final tag is #EXT-X-ENDLIST is
// confirmed, any other is discarded, and a confirmed playlist that still
// waits for a segment is discarded. A segment a playlist listed that was
// never published fails the run, unless it arrived whole and only the
// publication limit holds it: the limit still applies at Finish, and what
// it holds is discarded with the run.
func (o *unixOutput) finishPlaylists() {
	o.stageMu.Lock()
	if o.stageClosed {
		o.stageMu.Unlock()
		return
	}
	for _, slot := range o.playlists {
		if slot.pending != nil && slot.pending.endlist {
			slot.promote()
		}
		slot.pending.discard()
		slot.pending = nil
	}
	o.publishPlaylistsLocked()
	for _, slot := range o.playlists {
		slot.ready.discard()
		slot.ready = nil
	}
	lost := false
	for k := range o.unstored {
		if m, ok := o.staged[segmentName(k)]; !ok || !o.confirmedLocked(m.segment) {
			lost = true
		}
	}
	o.stageMu.Unlock()
	if lost {
		o.e.fail(errUploadFailure)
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
	if !o.draining {
		close(o.drained)
	}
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
	o.finishPlaylists()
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
	for _, slot := range o.playlists {
		slot.pending.discard()
		slot.ready.discard()
		slot.pending, slot.ready = nil, nil
	}
	o.stageMu.Unlock()
}

// close waits for the socket handlers after abort and removes the socket
// directory.
func (o *unixOutput) close() {
	o.loops.Wait()
	// Removing and deregistering the directory is one step to a sweep, which
	// would otherwise find it unregistered and take it for a predecessor's.
	socketDirMu.Lock()
	defer socketDirMu.Unlock()
	if filepath.Base(o.dir) != unixPairSubdir {
		_ = os.Remove(filepath.Join(o.dir, socketDirMarker))
	}
	_ = os.Remove(o.dir)
	liveSocketDirs.Delete(o.dir)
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
// end with a newline, and records the segments it lists, whether its final
// tag is #EXT-X-ENDLIST, and whether its final line is a segment URI or
// #EXT-X-ENDLIST, as every playlist FFmpeg finishes writing ends.
type playlistCheck struct {
	src      io.Reader
	line     []byte
	last     byte
	segments []int
	endlist  bool
	complete bool
	seen     bool
	err      error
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
		if strings.TrimSpace(name) != "" {
			c.endlist = name == "#EXT-X-ENDLIST"
			c.complete = c.endlist || !strings.HasPrefix(name, "#")
		}
		if liveSegmentName.MatchString(name) {
			if k, convErr := strconv.Atoi(name[3 : len(name)-4]); convErr == nil {
				c.segments = append(c.segments, k)
			}
		}
		c.line = c.line[:0]
	}
	if errors.Is(err, io.EOF) {
		if !c.seen || c.last != '\n' {
			c.err = errUploadTruncated
			return 0, c.err
		}
	}
	return n, err
}
