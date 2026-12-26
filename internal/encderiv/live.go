package encderiv

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
)

// Live HLS on the encrypted plane (ADR-0236). The encoder reads plaintext from
// a run's loopback endpoint and uploads each init segment, media segment and
// playlist back to the same endpoint; core encrypts every upload as it arrives
// under a session key that lives only in memory.

const (
	// liveInitName and livePlaylistName are the muxer's fixed upload names.
	liveInitName     = "init.mp4"
	livePlaylistName = "live.m3u8"
	liveIndexName    = "index.m3u8"
	// Upload ceilings. An init segment is a few kilobytes and a media segment
	// a few seconds of video; the playlist grows with the segment count.
	liveInitLimit     = 4 << 20
	liveSegmentLimit  = 512 << 20
	livePlaylistLimit = 4 << 20
	// Allow a long high-bitrate run and multiple rungs while bounding scratch
	// growth (CORE-2048). Charge per-file overhead even for an empty upload.
	// A segment held only in memory gives its charge back when it is evicted:
	// it no longer occupies anything the caps protect (see SegmentMemory.Evict).
	liveRunUploadBytes     int64 = 48 << 30
	liveSessionUploadBytes int64 = 96 << 30
	liveUploadFileOverhead int64 = 4 << 10
	// livePartSuffix marks a file still being written.
	livePartSuffix = ".part"
	// maxSegmentIndex is the highest segment index liveSegmentName takes.
	maxSegmentIndex = 999_999_999
)

var (
	// liveSegmentName is the session engine's segment pattern.
	liveSegmentName = regexp.MustCompile(`^seg(\d{5}|[1-9]\d{5,8})\.m4s$`)
	// liveRungName bounds a rung to one URL- and path-safe component.
	liveRungName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	// ErrLiveSessionClosed is returned after the session cuts off access.
	ErrLiveSessionClosed = errors.New("encderiv: live session closed")
)

// LiveSession is one encrypted live session: its directory and the session key
// every file in it is encrypted under. Close zeroes the key; the owner removes
// the directory.
type LiveSession struct {
	dir        string
	libraryID  string
	revocation <-chan struct{}
	plaintext  bool

	// mu guards key and closed. Writers and readers hold it shared only while
	// they use the key; Close takes it exclusively to zero it.
	mu     sync.RWMutex
	key    []byte
	closed bool
	cutoff atomic.Bool

	// publish serialises upload reservation (the exists check and .part
	// creation) with the final rename, so two uploads cannot claim one name.
	publish sync.Mutex

	// uploadMu guards the session and all its runs' uploadedBytes counters.
	uploadMu      sync.Mutex
	uploadedBytes int64

	// files are the LiveFiles open now; Close ends them. Lock order: mu,
	// then filesMu, then a LiveFile's own mu.
	filesMu sync.Mutex
	files   map[*LiveFile]struct{}

	notifyMu sync.Mutex
	notifyCh chan struct{}

	// memory, when set, holds this plaintext session's media segments instead
	// of the session directory (CORE-4030); mem is the session's share of it.
	memory *SegmentMemory
	mem    *memSession
}

// NewPlainLiveSession creates the same confined, atomic upload store without
// encryption. It is used only as a pre-publication accounting boundary for
// ordinary live HLS output; callers continue to open the published files
// through their existing confined filesystem path.
func NewPlainLiveSession(dir string) (*LiveSession, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("encderiv: live session directory must be absolute")
	}
	return &LiveSession{dir: filepath.Clean(dir), plaintext: true}, nil
}

// NewLiveSession draws a fresh session key for the files under dir, which must
// be absolute. libraryID binds every file to the session's Library, and
// revocation cuts off access as soon as the Library seals.
func NewLiveSession(dir, libraryID string, revocation <-chan struct{}) (*LiveSession, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("encderiv: live session directory must be absolute")
	}
	if libraryID == "" {
		return nil, errors.New("encderiv: live session needs a Library")
	}
	key, err := libencrypt.NewRandomKey()
	if err != nil {
		return nil, err
	}
	return &LiveSession{dir: filepath.Clean(dir), libraryID: libraryID, key: key, revocation: revocation}, nil
}

// Dir is the session directory.
func (s *LiveSession) Dir() string { return s.dir }

// Cutoff refuses subsequent reads and opens without waiting for current
// readers or uploads. Close disposes of the descriptors and key.
func (s *LiveSession) Cutoff() {
	s.cutoff.Store(true)
	s.notify()
}

func (s *LiveSession) isCutoff() bool {
	select {
	case <-s.revocation:
		return true
	default:
		return s.cutoff.Load()
	}
}

// WaitChan returns a channel closed the next time a file is published or the
// session is cut off. Callers subscribe before checking disk readiness so no
// rename can be missed between check and wait.
func (s *LiveSession) WaitChan() <-chan struct{} {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if s.notifyCh == nil {
		s.notifyCh = make(chan struct{})
	}
	return s.notifyCh
}

func (s *LiveSession) notify() {
	s.notifyMu.Lock()
	ch := s.notifyCh
	s.notifyCh = nil
	s.notifyMu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// Close zeroes the session key and ends every file open in the session, so a
// response still streaming one stops at its next read: once the session ends,
// for example because its Library was sealed, no more plaintext leaves it.
// Nothing new can be written or opened.
func (s *LiveSession) Close() {
	s.Cutoff()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	libencrypt.ZeroKey(s.key)
	s.key = nil
	s.filesMu.Lock()
	files := s.files
	s.files = nil
	s.filesMu.Unlock()
	for f := range files {
		f.end()
	}
}

// object binds a file to its Library and its place in the session, so a file
// moved to another name fails authentication.
func (s *LiveSession) object(rel string) libencrypt.ObjectContext {
	return libencrypt.ObjectContext{
		LibraryID:         s.libraryID,
		ObjectClass:       libencrypt.ObjectClassGeneratedAsset,
		ImmutableObjectID: "live/" + rel,
	}
}

// resolve turns a slash-separated relative name into a path inside the
// session directory.
func (s *LiveSession) resolve(rel string) (string, error) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return "", fmt.Errorf("encderiv: invalid live file name %q", rel)
	}
	for part := range strings.SplitSeq(rel, "/") {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, livePartSuffix) {
			return "", fmt.Errorf("encderiv: invalid live file name %q", rel)
		}
	}
	return filepath.Join(s.dir, filepath.FromSlash(rel)), nil
}

// Rel names path relative to the session directory, slash-separated, or
// reports false when path lies outside it.
func (s *LiveSession) Rel(path string) (string, bool) {
	rel, err := filepath.Rel(s.dir, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// encrypt writes src encrypted to dst under the session key.
func (s *LiveSession) encrypt(dst io.Writer, src io.Reader, rel string) error {
	if s.plaintext {
		_, err := io.Copy(dst, src)
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.isCutoff() {
		return ErrLiveSessionClosed
	}
	return libencrypt.EncryptStreamV2(dst, src, s.key, s.object(rel))
}

// WriteFile replaces the file at rel with data, encrypted. Core uses it for
// the playlists it serves itself.
func (s *LiveSession) WriteFile(rel string, data []byte) error {
	path, err := s.resolve(rel)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*"+livePartSuffix)
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = s.encrypt(f, bytes.NewReader(data), rel)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && s.isCutoff() {
		err = ErrLiveSessionClosed
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err == nil {
		s.notify()
	} else {
		_ = os.Remove(tmp)
	}
	return err
}

// put stores one upload at rel: encrypted into rel.part, then renamed into
// place. A name already published, or one another upload is writing, is
// refused with errUploadExists before body is read (first writer wins).
func (s *LiveSession) put(rel string, body io.Reader, runBytes *int64, admit func(int64) error, publish func(func() error) error) error {
	staged, err := s.stagePut(rel, body, runBytes, admit)
	if err != nil {
		return err
	}
	return staged.commit(publish)
}

// stagePut is put up to the rename: the upload is complete in rel.part, which
// keeps the name reserved until the staged upload is committed or discarded.
func (s *LiveSession) stagePut(rel string, body io.Reader, runBytes *int64, admit func(int64) error) (*stagedUpload, error) {
	if _, err := s.resolve(rel); err != nil {
		return nil, err
	}
	if s.memoryEligible(rel) {
		return s.stageMemory(rel, body, runBytes, admit)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	path := filepath.FromSlash(rel)
	part := path + livePartSuffix
	s.publish.Lock()
	if _, err := root.Lstat(path); err == nil {
		s.publish.Unlock()
		_ = root.Close()
		return nil, errUploadExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		s.publish.Unlock()
		_ = root.Close()
		return nil, err
	}
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	s.publish.Unlock()
	if err != nil {
		_ = root.Close()
		if errors.Is(err, fs.ErrExist) {
			return nil, errUploadExists
		}
		return nil, err
	}
	err = s.encrypt(&liveUploadWriter{dst: f, session: s, runBytes: runBytes, overhead: liveUploadFileOverhead, admit: admit}, body, rel)
	return s.staged(root, f, part, path, err)
}

// stageReplace is replace up to the rename, into a .part file of its own, so
// no lock is held while the upload waits to be committed.
func (s *LiveSession) stageReplace(rel string, body io.Reader, runBytes *int64, admit func(int64) error) (*stagedUpload, error) {
	if !s.plaintext {
		return nil, errors.New("encderiv: mutable live upload requires a plaintext session")
	}
	if _, err := s.resolve(rel); err != nil {
		return nil, err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	path := filepath.FromSlash(rel)
	part := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"-"+hex.EncodeToString(nonce[:])+livePartSuffix)
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	_, err = io.Copy(&liveUploadWriter{dst: f, session: s, runBytes: runBytes, overhead: liveUploadFileOverhead, admit: admit}, body)
	return s.staged(root, f, part, path, err)
}

// staged closes a staged upload's .part file and holds it, or removes it when
// writing failed or the session was cut off meanwhile.
func (s *LiveSession) staged(root *os.Root, f *os.File, part, path string, err error) (*stagedUpload, error) {
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && s.isCutoff() {
		err = ErrLiveSessionClosed
	}
	staged := &stagedUpload{session: s, root: root, part: part, path: path}
	if err != nil {
		staged.discard()
		return nil, err
	}
	return staged, nil
}

// stagedUpload is a complete upload held in its .part file until commit
// renames it into place or discard removes it.
type stagedUpload struct {
	session    *LiveSession
	root       *os.Root
	part, path string
	// mem is set for a segment staged in segment memory (possibly spilled to
	// disk); root, part and path are then unused.
	mem *memUpload
}

// commit publishes the upload through publish, under the session's publish
// lock, or removes it if publication is refused.
func (u *stagedUpload) commit(publish func(func() error) error) error {
	s := u.session
	err := ErrLiveSessionClosed
	if !s.isCutoff() {
		s.publish.Lock()
		if u.mem != nil {
			err = publish(u.mem.commit)
		} else {
			err = publish(func() error { return u.root.Rename(u.part, u.path) })
		}
		s.publish.Unlock()
	}
	if err != nil {
		u.discard()
		return err
	}
	if u.mem != nil {
		u.mem.close()
	} else {
		_ = u.root.Close()
	}
	s.notify()
	return nil
}

// discard removes the upload unpublished.
func (u *stagedUpload) discard() {
	if u.mem != nil {
		u.mem.discard()
		return
	}
	_ = u.root.Remove(u.part)
	_ = u.root.Close()
}

// replace stores a mutable plaintext upload (the unknown-duration event
// playlist or a restarted plaintext encoder's init.mp4) through the same
// bounded writer, then atomically renames it over the previous version. Media
// segments and encrypted init files remain first-writer-wins.
func (s *LiveSession) replace(rel string, body io.Reader, runBytes *int64, admit func(int64) error, publish func(func() error) error) error {
	if !s.plaintext {
		return errors.New("encderiv: mutable live upload requires a plaintext session")
	}
	if _, err := s.resolve(rel); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	path := filepath.FromSlash(rel)
	part := path + livePartSuffix
	s.publish.Lock()
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		s.publish.Unlock()
		return err
	}
	err = func() error {
		_, copyErr := io.Copy(&liveUploadWriter{dst: f, session: s, runBytes: runBytes, overhead: liveUploadFileOverhead, admit: admit}, body)
		if closeErr := f.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return copyErr
		}
		if s.isCutoff() {
			return ErrLiveSessionClosed
		}
		return publish(func() error { return root.Rename(part, path) })
	}()
	s.publish.Unlock()
	if err != nil {
		_ = f.Close()
		_ = root.Remove(part)
		return err
	}
	s.notify()
	return nil
}

// Open returns a decrypting view of the file at rel. A file that fails
// authentication does not open.
func (s *LiveSession) Open(rel string) (*LiveFile, error) {
	path, err := s.resolve(rel)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path) // #nosec G304 -- path is a validated name inside the session's own directory
	if err != nil {
		return nil, err
	}
	return s.OpenFile(rel, f)
}

// OpenFile takes ownership of an already confined ciphertext descriptor and
// binds its decryption to rel. It closes the descriptor on failure.
func (s *LiveSession) OpenFile(rel string, f *os.File) (*LiveFile, error) {
	if s.plaintext {
		_ = f.Close()
		return nil, errors.New("encderiv: plaintext live files use the confined filesystem reader")
	}
	if _, err := s.resolve(rel); err != nil {
		_ = f.Close()
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	// Held until the file is registered, so Close cannot miss it.
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.isCutoff() {
		_ = f.Close()
		return nil, ErrLiveSessionClosed
	}
	r, err := libencrypt.NewDecryptReaderV2(f, info.Size(), s.key, s.object(rel))
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	size, err := r.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = r.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	lf := &LiveFile{owner: s, file: f, r: r, size: size, modTime: info.ModTime()}
	s.filesMu.Lock()
	if s.files == nil {
		s.files = make(map[*LiveFile]struct{})
	}
	s.files[lf] = struct{}{}
	s.filesMu.Unlock()
	return lf, nil
}

// LiveFile is a decrypted view of one live session file. Once its session
// closes, every read fails with ErrLiveSessionClosed.
type LiveFile struct {
	owner   *LiveSession
	mu      sync.Mutex
	ended   bool
	file    *os.File
	r       *libencrypt.DecryptReaderV2
	size    int64
	modTime time.Time
}

// Size is the plaintext length.
func (f *LiveFile) Size() int64 { return f.size }

// ModTime is when the ciphertext was published.
func (f *LiveFile) ModTime() time.Time { return f.modTime }

func (f *LiveFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended || f.owner.isCutoff() {
		return 0, ErrLiveSessionClosed
	}
	n, err := f.r.Read(p)
	if f.owner.isCutoff() {
		clear(p[:n])
		return 0, ErrLiveSessionClosed
	}
	return n, err
}

func (f *LiveFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended || f.owner.isCutoff() {
		return 0, ErrLiveSessionClosed
	}
	return f.r.Seek(offset, whence)
}

// ReadAt reads at off without moving the Read offset.
func (f *LiveFile) ReadAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended || f.owner.isCutoff() {
		return 0, ErrLiveSessionClosed
	}
	pos, err := f.r.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err := f.r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(f.r, p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	if _, seekErr := f.r.Seek(pos, io.SeekStart); err == nil {
		err = seekErr
	}
	if f.owner.isCutoff() {
		clear(p[:n])
		return 0, ErrLiveSessionClosed
	}
	return n, err
}

// Close closes the underlying file. It ends the file before leaving the
// session's set, so a concurrent session Close never misses a live reader.
func (f *LiveFile) Close() error {
	f.mu.Lock()
	err := f.endLocked()
	f.mu.Unlock()
	f.owner.filesMu.Lock()
	delete(f.owner.files, f)
	f.owner.filesMu.Unlock()
	return err
}

// end closes the file for its session's Close.
func (f *LiveFile) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.endLocked()
}

func (f *LiveFile) endLocked() error {
	if f.ended {
		return nil
	}
	f.ended = true
	f.r = nil
	return f.file.Close()
}

// liveSink accepts one run's uploads into its rung directory.
type liveSink struct {
	session *LiveSession
	rung    string
	// admit is called before ciphertext reaches scratch. A refusal aborts the
	// upload and therefore the encoder run before it can exceed its disk charge.
	admit func(int64) error

	uploadedBytes int64
}

func (k *liveSink) uploadLimit(name string) (int64, bool) {
	switch {
	case name == liveInitName:
		return liveInitLimit, true
	case name == livePlaylistName:
		return livePlaylistLimit, true
	case name == liveIndexName:
		return livePlaylistLimit, true
	case liveSegmentName.MatchString(name):
		return liveSegmentLimit, true
	}
	return 0, false
}

func (k *liveSink) upload(name string, body io.Reader, publish func(func() error) error) error {
	if name == livePlaylistName {
		// Core writes the playlists it serves; the muxer's own is discarded.
		_, err := io.Copy(io.Discard, body)
		return err
	}
	if name == liveIndexName || (name == liveInitName && k.session.plaintext) {
		return k.session.replace(k.rung+"/"+name, body, &k.uploadedBytes, k.admit, publish)
	}
	return k.session.put(k.rung+"/"+name, body, &k.uploadedBytes, k.admit, publish)
}

// stage stores an upload without publishing it: init.mp4, a segment, or
// (on the Unix socket output) the plaintext index.m3u8.
func (k *liveSink) stage(name string, body io.Reader) (*stagedUpload, error) {
	if name == liveIndexName || (name == liveInitName && k.session.plaintext) {
		return k.session.stageReplace(k.rung+"/"+name, body, &k.uploadedBytes, k.admit)
	}
	return k.session.stagePut(k.rung+"/"+name, body, &k.uploadedBytes, k.admit)
}

// liveUploadWriter charges ciphertext before it reaches the scratch file.
// Charges are cumulative, including writes to files that fail to publish.
type liveUploadWriter struct {
	dst      io.Writer
	session  *LiveSession
	runBytes *int64
	overhead int64
	admit    func(int64) error
	// charged totals what this writer has added to the budgets, so a memory
	// segment can hand it back when it is evicted.
	charged int64
}

func (w *liveUploadWriter) Write(p []byte) (int, error) {
	n := int64(len(p)) + w.overhead
	if w.admit != nil {
		if err := w.admit(n); err != nil {
			return 0, err
		}
	}
	s := w.session
	s.uploadMu.Lock()
	if n > liveRunUploadBytes-*w.runBytes || n > liveSessionUploadBytes-s.uploadedBytes {
		s.uploadMu.Unlock()
		return 0, errUploadBudget
	}
	*w.runBytes += n
	s.uploadedBytes += n
	s.uploadMu.Unlock()
	w.overhead = 0
	w.charged += n
	return w.dst.Write(p)
}

// LiveRunConfig describes one encoder run of a live session.
type LiveRunConfig struct {
	Disabled bool
	// Session receives the run's uploads.
	Session *LiveSession
	// Rung is the run's rendition directory, one path component.
	Rung string
	// Open and Size are the plaintext source, as for a Job.
	Open Opener
	Size int64
	// NoSource marks a run whose encoder reads its input itself and only
	// uploads here: Open and Size are unused, the source route refuses
	// every request, and with the Unix socket output no loopback HTTP
	// server is started at all (SourceURL is then empty and Port zero).
	NoSource bool
	// TTL and IdleTimeout default to the package defaults. The idle timeout
	// counts encoder activity only (ADR-0236 D3).
	TTL         time.Duration
	IdleTimeout time.Duration
	// AdmitUpload runs before each bounded output chunk is written to scratch.
	// It may reserve exact retained growth or refuse the run.
	AdmitUpload func(int64) error
	// StartSegment is the first media segment the encoder writes. On Linux
	// and macOS the encoder uploads over Unix sockets (see unixOutput), and
	// the segment sockets are bound from here.
	StartSegment int
	// PairRung, when set, is a second rendition directory the same encoder
	// uploads to from the same start segment (one process, two rungs, ADR-0010
	// §8). Its sockets sit in a directory inside the first rung's, so the
	// encoder's confinement is the single-rung one. Only the Unix socket
	// output carries a pair; elsewhere StartLiveRun returns
	// ErrLivePairUnsupported and the caller runs one rung.
	PairRung string
	// PublishLimit, when set, makes the Unix socket output the run's stage
	// (CORE-4202): it returns the highest segment that may be published,
	// and confirmed segments past it stay staged, unpublished, until the
	// limit rises and Publish is called. The output then also holds the
	// encoder back once a window of segments waits unpublished (see
	// unixOutput). The loopback HTTP output ignores it and publishes
	// directly. It is called with the output's staging lock held, so it must
	// not call back into the run. Nil, the production default until
	// CORE-2643, means no limit.
	PublishLimit func() int

	now  func() time.Time
	peer peerChecker
	// peerUID reads a Unix socket peer's user; nil means the kernel's.
	peerUID func(*net.UnixConn) (int, error)
	// httpOutput keeps the loopback HTTP PUT output where Unix sockets
	// would be used, for the tests of that transport.
	httpOutput bool
	// acceptGate, when set, holds the Unix sockets' accepts until it closes.
	acceptGate <-chan struct{}
}

// LiveRun is one encoder run's endpoint: the source the encoder reads and the
// sink it uploads to, under one token. Revoke ends both.
type LiveRun struct {
	ep *endpoint
	// pair is a two-rung run's second rung (see LiveRunConfig.PairRung). Its
	// failures also fail ep.
	pair *endpoint
}

// UnixOutputSupported reports that this platform takes a live run's uploads
// over Unix sockets, the output a PublishLimit stages. Elsewhere the encoder
// uploads over loopback HTTP and publication is direct.
const UnixOutputSupported = unixOutputSupported

// ErrLivePairUnsupported refuses a two-rung run where the encoder would
// upload over loopback HTTP: only the Unix socket output carries a pair.
var ErrLivePairUnsupported = errors.New("encderiv: a two-rung live run needs the Unix socket output")

// StartLiveRun opens a run's loopback endpoint.
func StartLiveRun(cfg LiveRunConfig) (*LiveRun, error) {
	switch {
	case cfg.Session == nil || (cfg.Open == nil && !cfg.NoSource):
		return nil, errors.New("encderiv: live run is missing its session or source")
	case cfg.Size < 0:
		return nil, errors.New("encderiv: negative source size")
	case !liveRungName.MatchString(cfg.Rung):
		return nil, errors.New("encderiv: invalid live rung")
	case cfg.StartSegment < 0 || cfg.StartSegment > maxSegmentIndex:
		return nil, errors.New("encderiv: invalid live start segment")
	case cfg.PairRung != "" && (!liveRungName.MatchString(cfg.PairRung) || cfg.PairRung == cfg.Rung):
		return nil, errors.New("encderiv: invalid live pair rung")
	}
	if cfg.TTL <= 0 {
		cfg.TTL = LiveTTL
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.peer == nil {
		cfg.peer = defaultPeer
	}
	if cfg.peerUID == nil {
		cfg.peerUID = socketPeerUID
	}
	if cfg.NoSource {
		cfg.Open, cfg.Size = refuseSource, 0
	}
	unixOut := unixOutputSupported && !cfg.httpOutput
	if cfg.PairRung != "" && !unixOut {
		return nil, ErrLivePairUnsupported
	}
	ep, err := startLiveEndpoint(cfg, cfg.Rung, unixOut, "")
	if err != nil {
		return nil, err
	}
	run := &LiveRun{ep: ep}
	if cfg.PairRung != "" {
		// The pair reads no source: the encoder's one input is ep's.
		pairCfg := cfg
		pairCfg.Open, pairCfg.Size, pairCfg.NoSource = refuseSource, 0, true
		pair, err := startLiveEndpoint(pairCfg, cfg.PairRung, true, ep.out.dir)
		if err != nil {
			ep.Revoke()
			return nil, err
		}
		pair.link = ep
		ep.mu.Lock()
		ep.sibling = pair
		ep.mu.Unlock()
		run.pair = pair
	}
	return run, nil
}

// startLiveEndpoint opens one rung's endpoint and, with unixOut, its Unix
// socket output (inside parent when that is set).
func startLiveEndpoint(cfg LiveRunConfig, rung string, unixOut bool, parent string) (*endpoint, error) {
	sink := &liveSink{session: cfg.Session, rung: rung, admit: cfg.AdmitUpload}
	var httpSink uploadSink = sink
	if unixOut {
		httpSink = nil
	}
	ep, err := startEndpoint(endpointConfig{
		disabled: cfg.Disabled,
		cutoff:   cfg.Session.isCutoff,
		open:     cfg.Open,
		size:     cfg.Size,
		deadline: cfg.now().Add(cfg.TTL),
		idle:     cfg.IdleTimeout,
		now:      cfg.now,
		peer:     cfg.peer,
		sink:     httpSink,
		rung:     rung,

		noListener: cfg.NoSource && unixOut,
	})
	if err != nil {
		return nil, err
	}
	if unixOut {
		if err := startUnixOutput(ep, sink, cfg.StartSegment, cfg.peerUID, cfg.acceptGate, parent, cfg.PublishLimit); err != nil {
			ep.Revoke()
			return nil, err
		}
	}
	return ep, nil
}

// SourceURL is the plaintext source the encoder reads. It carries the token.
// It is empty when the run started no HTTP server (see NoSource).
func (r *LiveRun) SourceURL() string {
	if r.ep.srv == nil {
		return ""
	}
	return r.ep.URL()
}

// refuseSource is a NoSource run's opener: the encoder reads its input
// itself, so a request for the source is not the encoder's and fails the
// run.
func refuseSource() (io.ReadSeekCloser, error) {
	return nil, errors.New("encderiv: live run has no source")
}

// OutputURL is the base the encoder uploads under: unix:<dir> for the Unix
// socket output, otherwise an HTTP URL that carries the token.
func (r *LiveRun) OutputURL() string {
	if r.ep.out != nil {
		return "unix:" + r.ep.out.dir
	}
	return r.ep.OutputURL()
}

// PairOutputURL is a two-rung run's second rung base (unix:<dir>, a
// directory inside OutputURL's), or empty for a one-rung run.
func (r *LiveRun) PairOutputURL() string {
	if r.pair == nil {
		return ""
	}
	return "unix:" + r.pair.out.dir
}

// Port is the loopback port the encoder's sandbox must allow.
func (r *LiveRun) Port() int { return r.ep.Port() }

// Secret is the token, for redacting the URLs from diagnostics.
func (r *LiveRun) Secret() string { return r.ep.token }

// Enable admits requests for a registered run. An aborted run stays closed.
func (r *LiveRun) Enable() {
	for _, ep := range r.endpoints() {
		ep.mu.Lock()
		ep.disabled = false
		ep.mu.Unlock()
	}
}

// Suspend holds the run's idle timeout while its encoder is stopped on
// purpose (encode-ahead pacing stops it with SIGSTOP, CORE-0022): an upload
// cut off mid-segment, a slot wait or the gap before the next upload does not
// expire the token while it is held. The run's TTL still applies.
func (r *LiveRun) Suspend() {
	for _, ep := range r.endpoints() {
		ep.hold(true)
	}
}

// Continue ends a Suspend. The idle timeout starts again from now, so the
// resumed encoder has all of it to send again.
func (r *LiveRun) Continue() {
	for _, ep := range r.endpoints() {
		ep.hold(false)
	}
}

// Suspended reports whether the run is held by Suspend.
func (r *LiveRun) Suspended() bool {
	held, _ := r.ep.holdState()
	return held
}

// endpoints is the pair (when there is one) and then the first rung: the
// order every teardown takes, so the first rung's socket directory, which
// holds the pair's, is removed last.
func (r *LiveRun) endpoints() []*endpoint {
	if r.pair == nil {
		return []*endpoint{r.ep}
	}
	return []*endpoint{r.pair, r.ep}
}

// Publish publishes the confirmed segments a raised PublishLimit now admits,
// in segment order, and lets a held encoder continue. It does nothing for a
// run without a limit or without the Unix socket output.
func (r *LiveRun) Publish() {
	for _, ep := range r.endpoints() {
		if ep.out != nil {
			ep.out.publish()
		}
	}
}

// Abort refuses new requests and closes connections without joining handlers.
func (r *LiveRun) Abort() {
	for _, ep := range r.endpoints() {
		ep.Abort()
	}
}

// Revoke ends the token and waits for requests in flight; an upload cut off
// leaves no file behind.
func (r *LiveRun) Revoke() {
	if r.pair != nil {
		// Close both rungs before joining either, so neither keeps
		// accepting while the other's handlers drain.
		r.Abort()
	}
	for _, ep := range r.endpoints() {
		ep.Revoke()
	}
}

// Finish ends the token after the encoder has exited, once the uploads it
// already sent are stored (see endpoint.Drain).
func (r *LiveRun) Finish() {
	for _, ep := range r.endpoints() {
		ep.Drain()
	}
}

// Failed is closed once the endpoint refused a request with the token, saw an
// upload fail, or expired. A two-rung run's pair failing closes it too.
func (r *LiveRun) Failed() <-chan struct{} { return r.ep.Failed() }

// Err is the endpoint's first failure, or nil.
func (r *LiveRun) Err() error { return r.ep.Err() }

// PairErr is a two-rung run's second rung's own first failure, or nil: the
// rung whose upload broke, so the owner can run the next encoder on one rung.
func (r *LiveRun) PairErr() error {
	if r.pair == nil {
		return nil
	}
	return r.pair.Err()
}
