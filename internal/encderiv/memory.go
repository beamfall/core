package encderiv

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SegmentMemory holds published live media segments of plaintext sessions in
// process memory instead of the scratch directory (CORE-4030). Every byte it
// holds, staged or published, is charged against a global limit and the owning
// session's limit; an upload that would pass either is spilled to the session's
// scratch directory through the normal disk admission, so memory never grows
// past the caps. Files are keyed by their absolute path in the session
// directory, so readers find them where the disk copy would have been.
type SegmentMemory struct {
	limit        int64
	sessionLimit int64
	now          func() time.Time

	mu       sync.Mutex
	used     int64
	peak     int64
	files    map[string]*memSegment
	pending  map[string]struct{}
	sessions map[string]*memSession
	stats    SegmentMemoryStats
	// changed is closed and replaced when a segment is published.
	changed chan struct{}
}

// SegmentMemoryStats is a point-in-time view of a SegmentMemory.
type SegmentMemoryStats struct {
	// Limit and SessionLimit are the global and per-session caps in bytes.
	Limit, SessionLimit int64
	// Used is the bytes held now, staged uploads included; Peak is the most
	// ever held.
	Used, Peak int64
	// Segments is the number of published segments held now.
	Segments int
	// Stored counts segments published to memory; Spilled counts uploads that
	// went to disk because a cap was reached; Evicted counts segments released
	// before their session ended.
	Stored, Spilled, Evicted uint64
	// StoredBytes and SpilledBytes total the bytes of those segments.
	StoredBytes, SpilledBytes int64
}

type memSegment struct {
	owner *memSession
	// data is held exact-size (cap == len, within slack), so Used, which counts
	// len(data), matches the heap. A reader opened before an eviction keeps
	// its bytes alive after they leave Used; that overhang is bounded by the
	// segments in flight to readers at the time.
	data []byte
	mod  time.Time
	// charged and runBytes are what the upload that made this segment added
	// to the live upload caps (liveRunUploadBytes, liveSessionUploadBytes); an
	// eviction hands them back. Zero for a segment Put in directly.
	charged  int64
	runBytes *int64
}

// memSession is one LiveSession's share of the store.
type memSession struct {
	dir     string
	live    *LiveSession
	used    int64
	dropped bool
	spilled bool
}

// NewSegmentMemory returns a store holding at most limit bytes overall and
// sessionLimit bytes for any one session. A sessionLimit of zero or above
// limit means limit.
func NewSegmentMemory(limit, sessionLimit int64) *SegmentMemory {
	if sessionLimit <= 0 || sessionLimit > limit {
		sessionLimit = limit
	}
	return &SegmentMemory{
		limit:        limit,
		sessionLimit: sessionLimit,
		now:          time.Now,
		files:        make(map[string]*memSegment),
		pending:      make(map[string]struct{}),
		sessions:     make(map[string]*memSession),
	}
}

// Stats reports the store's current use and counters.
func (m *SegmentMemory) Stats() SegmentMemoryStats {
	if m == nil {
		return SegmentMemoryStats{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	stats := m.stats
	stats.Limit, stats.SessionLimit = m.limit, m.sessionLimit
	stats.Used, stats.Peak, stats.Segments = m.used, m.peak, len(m.files)
	return stats
}

// UseMemory makes a plaintext session stage its media segments in m. It must
// be called before the session's first upload. Encrypted sessions keep their
// files on disk.
func (s *LiveSession) UseMemory(m *SegmentMemory) error {
	if m == nil {
		return nil
	}
	if !s.plaintext {
		return errors.New("encderiv: segment memory requires a plaintext session")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[s.dir]; ok {
		return errors.New("encderiv: session directory already uses segment memory")
	}
	s.memory = m
	s.mem = &memSession{dir: s.dir, live: s}
	m.sessions[s.dir] = s.mem
	return nil
}

// DropDir releases every segment held for the session directory dir, or for
// session directories inside it, and refuses later publications into them. Teardown calls it before removing the
// directory; it is idempotent.
func (m *SegmentMemory) DropDir(dir string) {
	if m == nil {
		return
	}
	dir = filepath.Clean(dir)
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := dir + string(filepath.Separator)
	for sessionDir, owner := range m.sessions {
		if sessionDir != dir && !strings.HasPrefix(sessionDir, prefix) {
			continue
		}
		owner.dropped = true
		delete(m.sessions, sessionDir)
		for path, seg := range m.files {
			if seg.owner == owner {
				m.removeLocked(path, seg)
			}
		}
	}
}

// EvictIf releases the segments held directly in dir whose name drop accepts,
// and returns how many it released. An evicted segment's bytes stop counting
// against the live upload caps: they no longer exist anywhere.
func (m *SegmentMemory) EvictIf(dir string, drop func(name string) bool) int {
	if m == nil {
		return 0
	}
	dir = filepath.Clean(dir)
	m.mu.Lock()
	var evicted []*memSegment
	for path, seg := range m.files {
		if filepath.Dir(path) == dir && drop(filepath.Base(path)) {
			m.removeLocked(path, seg)
			evicted = append(evicted, seg)
		}
	}
	m.stats.Evicted += uint64(len(evicted))
	m.mu.Unlock()
	for _, seg := range evicted {
		seg.refundUploadBudget()
	}
	return len(evicted)
}

// Open returns a reader over the segment held at path.
func (m *SegmentMemory) Open(path string) (*MemFile, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	seg := m.files[filepath.Clean(path)]
	m.mu.Unlock()
	if seg == nil {
		return nil, false
	}
	return &MemFile{Reader: bytes.NewReader(seg.data), info: memInfo{name: filepath.Base(path), size: int64(len(seg.data)), mod: seg.mod}}, true
}

// Has reports whether a segment is held, or being staged, at path.
func (m *SegmentMemory) Has(path string) bool {
	if m == nil {
		return false
	}
	path = filepath.Clean(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	_, staged := m.pending[path]
	return m.files[path] != nil || staged
}

// List describes the segments held directly in dir, sorted by name.
func (m *SegmentMemory) List(dir string) []fs.DirEntry {
	if m == nil {
		return nil
	}
	dir = filepath.Clean(dir)
	m.mu.Lock()
	var entries []fs.DirEntry
	for path, seg := range m.files {
		if filepath.Dir(path) == dir {
			entries = append(entries, fs.FileInfoToDirEntry(memInfo{name: filepath.Base(path), size: int64(len(seg.data)), mod: seg.mod}))
		}
	}
	m.mu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries
}

// Evict releases the segment held at path and reports whether one was held.
// Readers that already opened it keep their copy. The segment's bytes stop
// counting against the live upload caps.
func (m *SegmentMemory) Evict(path string) bool {
	if m == nil {
		return false
	}
	path = filepath.Clean(path)
	m.mu.Lock()
	seg := m.files[path]
	if seg == nil {
		m.mu.Unlock()
		return false
	}
	m.removeLocked(path, seg)
	m.stats.Evicted++
	m.mu.Unlock()
	seg.refundUploadBudget()
	return true
}

// refundUploadBudget hands back to the run and session upload caps what the
// upload that made this segment charged. Only a segment held purely in
// memory comes here: a spilled upload is a file on disk and keeps its charge.
// It takes the session's upload lock, so the caller must not hold the
// store's.
func (seg *memSegment) refundUploadBudget() {
	if seg.charged <= 0 || seg.runBytes == nil || seg.owner == nil || seg.owner.live == nil {
		return
	}
	s := seg.owner.live
	s.uploadMu.Lock()
	*seg.runBytes = max(0, *seg.runBytes-seg.charged)
	s.uploadedBytes = max(0, s.uploadedBytes-seg.charged)
	s.uploadMu.Unlock()
}

// Put publishes data at path for the session that owns dir, first writer wins:
// it reports true when path is held afterwards. It reports false, without
// error, when the session does not use m or a cap would be passed; the caller
// then writes to disk.
func (m *SegmentMemory) Put(dir, path string, data []byte) (bool, error) {
	if m == nil {
		return false, nil
	}
	data = exactSize(data) // copy outside the leaf lock
	path = filepath.Clean(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := m.sessions[filepath.Clean(dir)]
	if owner == nil {
		return false, nil
	}
	if m.files[path] != nil {
		return true, nil
	}
	if _, staged := m.pending[path]; staged {
		return false, errUploadExists
	}
	n := int64(len(data))
	if !m.reserveLocked(owner, n) {
		m.noteSpillLocked(owner, n, "put")
		return false, nil
	}
	m.publishLocked(owner, path, data, 0, nil)
	return true, nil
}

// exactSize returns data, or a copy with cap == len when data carries spare
// capacity of more than 1/8 of its length (append and bytes.Buffer growth),
// which the byte accounting does not see.
func exactSize(data []byte) []byte {
	if cap(data)-len(data) <= len(data)/8 {
		return data
	}
	return append(make([]byte, 0, len(data)), data...)
}

func (m *SegmentMemory) reserveLocked(owner *memSession, n int64) bool {
	if owner.dropped || n > m.limit-m.used || n > m.sessionLimit-owner.used {
		return false
	}
	m.used += n
	owner.used += n
	m.peak = max(m.peak, m.used)
	return true
}

func (m *SegmentMemory) releaseLocked(owner *memSession, n int64) {
	m.used -= n
	owner.used -= n
}

func (m *SegmentMemory) removeLocked(path string, seg *memSegment) {
	delete(m.files, path)
	m.releaseLocked(seg.owner, int64(len(seg.data)))
}

func (m *SegmentMemory) publishLocked(owner *memSession, path string, data []byte, charged int64, runBytes *int64) {
	m.files[path] = &memSegment{owner: owner, data: data, mod: m.now(), charged: charged, runBytes: runBytes}
	m.stats.Stored++
	m.stats.StoredBytes += int64(len(data))
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
}

// WaitChan returns a channel closed when the next segment is published. A
// segment held here writes no file, so waiters for one select on this as
// well as on file events (CORE-4030).
func (m *SegmentMemory) WaitChan() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == nil {
		m.changed = make(chan struct{})
	}
	return m.changed
}

// noteSpillLocked counts an upload sent to disk and logs the first one of
// each session, so a capped store is visible without a line per segment.
func (m *SegmentMemory) noteSpillLocked(owner *memSession, n int64, cause string) {
	m.stats.Spilled++
	m.stats.SpilledBytes += n
	if owner.dropped || owner.spilled {
		return
	}
	owner.spilled = true
	limit := "global"
	if owner.used+n > m.sessionLimit {
		limit = "session"
	}
	slog.Warn("transcode segment memory full; writing this session's segments to disk",
		"session_dir", filepath.Base(owner.dir), "cap", limit, "cause", cause,
		"used_bytes", m.used, "limit_bytes", m.limit, "session_used_bytes", owner.used, "session_limit_bytes", m.sessionLimit)
}

// MemFile reads one memory-held segment. It implements the read side of
// *os.File that live serving uses.
type MemFile struct {
	*bytes.Reader
	info memInfo
}

// Stat describes the segment.
func (f *MemFile) Stat() (fs.FileInfo, error) { return f.info, nil }

// Close releases nothing; the segment's bytes stay until it is evicted and
// every reader is done.
func (f *MemFile) Close() error { return nil }

type memInfo struct {
	name string
	size int64
	mod  time.Time
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { return 0o600 }
func (i memInfo) ModTime() time.Time { return i.mod }
func (i memInfo) IsDir() bool        { return false }
func (i memInfo) Sys() any           { return nil }

// memUpload stages one segment upload in memory, spilling it to a .part file
// in the session directory the first time a write would pass a cap.
type memUpload struct {
	s     *LiveSession
	path  string // absolute
	rel   string // os-separated, relative to the session directory
	admit func(int64) error

	buf      []byte
	reserved int64
	// charged and runBytes are what the upload added to the live upload caps.
	charged  int64
	runBytes *int64
	root     *os.Root
	part     string
	file     *os.File
	disk     io.Writer
}

func (u *memUpload) Write(p []byte) (int, error) {
	if u.file == nil {
		m, n := u.s.memory, int64(len(p))
		m.mu.Lock()
		if u.s.mem.dropped {
			m.mu.Unlock()
			return 0, ErrLiveSessionClosed
		}
		ok := m.reserveLocked(u.s.mem, n)
		if !ok {
			m.noteSpillLocked(u.s.mem, u.reserved+n, "upload")
		}
		m.mu.Unlock()
		if ok {
			u.reserved += n
			u.buf = append(u.buf, p...)
			return len(p), nil
		}
		if err := u.spill(); err != nil {
			return 0, err
		}
	}
	return u.disk.Write(p)
}

// spill moves what is buffered so far into rel.part under the disk admission
// and continues there.
func (u *memUpload) spill() error {
	s := u.s
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	part := u.rel + livePartSuffix
	f, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = root.Close()
		return err
	}
	u.root, u.part, u.file = root, part, f
	u.disk = &admitWriter{dst: f, admit: u.admit, overhead: liveUploadFileOverhead}
	buf := u.buf
	u.releaseMemory()
	if len(buf) > 0 {
		if _, err := u.disk.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

func (u *memUpload) releaseMemory() {
	if u.reserved > 0 {
		m := u.s.memory
		m.mu.Lock()
		m.releaseLocked(u.s.mem, u.reserved)
		m.mu.Unlock()
	}
	u.buf, u.reserved = nil, 0
}

// finish ends staging: memory uploads hand over their reservation at commit,
// spilled ones close their .part file.
func (u *memUpload) finish(err error) error {
	if u.file != nil {
		if closeErr := u.file.Close(); err == nil {
			err = closeErr
		}
	}
	return err
}

// commit publishes the upload under the session's publish lock.
func (u *memUpload) commit() error {
	m := u.s.memory
	if u.file != nil {
		err := u.root.Rename(u.part, u.rel)
		m.mu.Lock()
		delete(m.pending, u.path)
		m.mu.Unlock()
		return err
	}
	data := exactSize(u.buf) // copy outside the leaf lock
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pending, u.path)
	if u.s.mem.dropped {
		m.releaseLocked(u.s.mem, u.reserved)
		u.reserved = 0
		return ErrLiveSessionClosed
	}
	m.publishLocked(u.s.mem, u.path, data, u.charged, u.runBytes)
	u.buf, u.reserved = nil, 0
	return nil
}

// discard drops the upload unpublished.
func (u *memUpload) discard() {
	u.releaseMemory()
	if u.file != nil {
		_ = u.file.Close()
		_ = u.root.Remove(u.part)
	}
	if u.root != nil {
		_ = u.root.Close()
	}
	m := u.s.memory
	m.mu.Lock()
	delete(m.pending, u.path)
	m.mu.Unlock()
}

func (u *memUpload) close() {
	if u.root != nil {
		_ = u.root.Close()
	}
}

// admitWriter charges the disk admission before bytes reach a spilled file.
type admitWriter struct {
	dst      io.Writer
	admit    func(int64) error
	overhead int64
}

func (w *admitWriter) Write(p []byte) (int, error) {
	if w.admit != nil {
		if err := w.admit(int64(len(p)) + w.overhead); err != nil {
			return 0, err
		}
	}
	w.overhead = 0
	return w.dst.Write(p)
}

// memoryEligible reports whether an upload at rel is staged in memory: a media
// segment of a session that uses segment memory.
func (s *LiveSession) memoryEligible(rel string) bool {
	if s.memory == nil {
		return false
	}
	name := rel[strings.LastIndexByte(rel, '/')+1:]
	return liveSegmentName.MatchString(name)
}

// stageMemory is stagePut for a segment staged in memory. The caller has
// checked rel and holds nothing.
func (s *LiveSession) stageMemory(rel string, body io.Reader, runBytes *int64, admit func(int64) error) (*stagedUpload, error) {
	path := filepath.Join(s.dir, filepath.FromSlash(rel))
	m := s.memory
	s.publish.Lock()
	m.mu.Lock()
	_, staged := m.pending[path]
	held := staged || m.files[path] != nil
	if !held {
		m.pending[path] = struct{}{}
	}
	m.mu.Unlock()
	if held {
		s.publish.Unlock()
		return nil, errUploadExists
	}
	_, err := os.Lstat(path) // #nosec G703 -- rel was confined to the session dir by the caller
	if err == nil {
		err = errUploadExists
	} else if errors.Is(err, fs.ErrNotExist) {
		_, err = os.Lstat(path + livePartSuffix) // #nosec G703 -- as above
		if err == nil {
			err = errUploadExists
		} else if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	s.publish.Unlock()
	u := &memUpload{s: s, path: path, rel: filepath.FromSlash(rel), admit: admit}
	if err != nil {
		u.discard()
		return nil, err
	}
	// The upload budget counts every byte; only spilled bytes are admitted to
	// disk.
	w := &liveUploadWriter{dst: u, session: s, runBytes: runBytes, overhead: liveUploadFileOverhead}
	err = u.finish(s.encrypt(w, body, rel))
	u.charged, u.runBytes = w.charged, runBytes
	if err == nil && s.isCutoff() {
		err = ErrLiveSessionClosed
	}
	if err != nil {
		u.discard()
		return nil, err
	}
	return &stagedUpload{session: s, mem: u}, nil
}
