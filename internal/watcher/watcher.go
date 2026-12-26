// Package watcher observes Library roots and asks the existing scan path to run.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/scan/scanignore"
	"github.com/beamfall/core/internal/store"
	"github.com/fsnotify/fsnotify"
)

// EnqueueScan enqueues the existing full-Library scan job for a Library root.
type EnqueueScan func(context.Context, store.LibraryID, string)

// defaultMaxWatchedDirs caps the number of directories a single root may arm a
// native watch handle for. fsnotify opens one OS file handle per watched
// directory (one kqueue fd per dir on darwin); a Downloads-scale tree
// (~26k dirs and growing via Create events) would otherwise drive
// kern.num_files to ENFILE: file table overflow. Once the cap is hit the root
// stops arming new watches and falls back to the periodic Schedule scan, which
// ADR-0032 designates as the correctness backstop. 50k leaves generous headroom
// over real libraries while staying far below the kernel file-table ceiling.
const (
	defaultMaxWatchedDirs = 50_000
	defaultAddTimeout     = time.Second
	// defaultRetryBase and defaultRetryMax bound the capped exponential backoff
	// used to re-establish a root's live watch after the native watcher fails
	// (fatal backend error, timed-out registration, unreadable root). Live
	// watching recovers on its own instead of staying degraded until restart.
	defaultRetryBase = time.Second
	defaultRetryMax  = 5 * time.Minute
	// defaultStableAfter is how long a re-established watch must survive before
	// its failure count is forgotten. A watch that comes up and dies again
	// sooner keeps climbing the backoff instead of restarting every
	// defaultRetryBase forever.
	defaultStableAfter = time.Minute
	// defaultWarnInterval is the least time between two degrade warnings for
	// one root; failures in between are counted and reported on the next one.
	defaultWarnInterval = 5 * time.Minute
	// defaultRearmGap is the least time between the starts of two overflow
	// recovery walks on one root, so sustained overflow does not re-walk the
	// tree back to back.
	defaultRearmGap = 2 * time.Second
	// defaultStabilityWindow matches the scan's file-stability quiet period so
	// the watcher re-arms a delayed scan after a fresh file settles.
	defaultStabilityWindow = 5 * time.Second
)

// Status reports the current watcher state for a Library or root.
type Status struct {
	Active    bool
	Available bool
	Error     string
}

// Options configures the watcher service.
type Options struct {
	Debounce    time.Duration
	NewWatcher  func() (Backend, error)
	EnqueueScan EnqueueScan
	// EnqueueRescan asks for a scan that starts after the call even when one is
	// already running, which may have passed the changed path. Nil uses
	// EnqueueScan.
	EnqueueRescan EnqueueScan
	Logger        *slog.Logger
	// MaxWatchedDirs caps the watched-directory count per root (fd-leak guard).
	// Zero uses defaultMaxWatchedDirs.
	MaxWatchedDirs int
	// AddTimeout bounds each native watch registration. Zero uses one second.
	AddTimeout time.Duration
	// Disabled suppresses live watching while leaving scheduled scans untouched.
	Disabled bool
	// StabilityWindow overrides defaultStabilityWindow for post-stability
	// re-scan scheduling (primarily for tests).
	StabilityWindow time.Duration
	// DetectRemoteFS overrides the platform remote/FUSE mount check (for tests).
	DetectRemoteFS func(string) (string, bool)
}

// Backend is the native watcher seam.
type Backend interface {
	Add(string) error
	Close() error
	Events() <-chan fsnotify.Event
	Errors() <-chan error
}

type watchBackend = Backend

type backend struct {
	*fsnotify.Watcher
}

func (b backend) Events() <-chan fsnotify.Event { return b.Watcher.Events }
func (b backend) Errors() <-chan error          { return b.Watcher.Errors }

// Service manages root watchers and debounce timers.
type Service struct {
	mu       sync.Mutex
	roots    map[rootKey]*rootState
	debounce time.Duration
	newWatch func() (Backend, error)
	enqueue  EnqueueScan
	rescan   EnqueueScan
	logger   *slog.Logger
	maxWatch int
	addWait  time.Duration
	// retryBase/retryMax are the restart backoff bounds; tests shrink them.
	retryBase   time.Duration
	retryMax    time.Duration
	stableAfter time.Duration
	warnEvery   time.Duration
	rearmGap    time.Duration
	ctx         context.Context
	cancel      context.CancelFunc
	closed      bool
	disabled    bool
	// syncMu orders SyncRoots calls, so the last one applies the newest saved
	// folder set. allowed holds the folder set SyncRoots last applied to a
	// Library; Observe refuses a root outside it (CORE-1280).
	syncMu          sync.Mutex
	allowed         map[store.LibraryID][]string
	stabilityWindow time.Duration
	detectRemoteFS  func(string) (string, bool)
}

type rootKey struct {
	libraryID store.LibraryID
	root      string
}

type fileSnapshot struct {
	size    int64
	modTime time.Time
}

type rootState struct {
	key             rootKey
	backend         Backend
	debounce        time.Duration
	stabilityWindow time.Duration
	enqueue         EnqueueScan
	rescan          EnqueueScan
	logger          *slog.Logger
	maxWatch        int
	addWait         time.Duration
	newWatch        func() (Backend, error)
	retryBase       time.Duration
	retryMax        time.Duration
	// stableAfter and warnEvery bound a flapping root: see the defaults.
	stableAfter    time.Duration
	warnEvery      time.Duration
	rearmGap       time.Duration
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	timer          *time.Timer
	stabilityTimer *time.Timer
	pendingStable  map[string]fileSnapshot
	// needRescan makes the next fire use rescan.
	needRescan bool
	active     bool
	available  bool
	starting   bool
	err        string
	closed     bool
	timedOut   bool
	// watched is the set of directories this root has armed a native watch
	// for. It dedupes Add calls (handleEvent re-walks subtrees on every Create
	// event) and enforces maxWatch so a huge tree can't exhaust the kernel
	// file table. capWarned ensures the cap-reached warning logs once.
	// Each entry maps the armed path to its symlink-resolved real path, and
	// watchedReal indexes those real paths so a directory reached again
	// through a symlink is not armed a second time (CORE-0625).
	watched     map[string]string
	watchedReal map[string]struct{}
	capWarned   bool
	// degraded is set from the first failure of an outage until the watch is
	// re-established, so one outage is reported at most once however many
	// restarts fail. warned records that the report was actually logged (and
	// so a "restored" line is owed); lastWarn and suppressed rate-limit the
	// reports across outages. lastOverflowLog does the same for overflows.
	degraded        bool
	warned          bool
	lastWarn        time.Time
	suppressed      int
	lastOverflowLog time.Time
	// retry is the pending backoff restart, if any. failures counts restarts
	// scheduled since the watch last stayed up for stableAfter and drives the
	// backoff exponent; startedAt is when the current watch came up.
	retry     *time.Timer
	failures  int
	startedAt time.Time
	// rearming is set while an overflow recovery walk is in flight.
	rearming bool
	// rearmAgain records an overflow that arrived during a recovery walk, which
	// may have lost a Create the walk already passed; the walk repeats once.
	rearmAgain bool
	// work counts this root's goroutines that can still act on it: the event
	// loop, an overflow recovery walk, a backoff restart and a debounced scan
	// enqueue. Each joins under mu only while the root is open, and close sets
	// closed under mu before it waits, so once close returns nothing of this
	// root runs and no scan for it can be enqueued (CORE-0699).
	work sync.WaitGroup
	// detectRemoteFS reports a mount where live watching is unreliable.
	detectRemoteFS func(string) (string, bool)
}

var errRemoteFS = errors.New("using scheduled scans")

// NewService creates a watcher service. A nil logger defaults to slog.Default().
func NewService(opts Options) *Service {
	if opts.Debounce <= 0 {
		opts.Debounce = 100 * time.Millisecond
	}
	if opts.NewWatcher == nil {
		opts.NewWatcher = func() (Backend, error) {
			w, err := fsnotify.NewWatcher()
			if err != nil {
				return nil, err
			}
			return backend{Watcher: w}, nil
		}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.MaxWatchedDirs <= 0 {
		opts.MaxWatchedDirs = defaultMaxWatchedDirs
	}
	if opts.AddTimeout <= 0 {
		opts.AddTimeout = defaultAddTimeout
	}
	stabilityWindow := opts.StabilityWindow
	if stabilityWindow <= 0 {
		stabilityWindow = defaultStabilityWindow
	}
	detectRemoteFS := opts.DetectRemoteFS
	if detectRemoteFS == nil {
		detectRemoteFS = detectRemoteOrFUSE
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		roots:           map[rootKey]*rootState{},
		debounce:        opts.Debounce,
		stabilityWindow: stabilityWindow,
		detectRemoteFS:  detectRemoteFS,
		newWatch:        opts.NewWatcher,
		enqueue:         opts.EnqueueScan,
		rescan:          opts.EnqueueRescan,
		logger:          opts.Logger,
		maxWatch:        opts.MaxWatchedDirs,
		addWait:         opts.AddTimeout,
		retryBase:       defaultRetryBase,
		retryMax:        defaultRetryMax,
		stableAfter:     defaultStableAfter,
		warnEvery:       defaultWarnInterval,
		rearmGap:        defaultRearmGap,
		disabled:        opts.Disabled,
		ctx:             ctx,
		cancel:          cancel,
	}
}

// Observe starts watching one Library root if it is not already tracked.
func (s *Service) Observe(libraryID store.LibraryID, root string) Status {
	root = filepath.Clean(root)
	key := rootKey{libraryID: libraryID, root: root}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Status{Error: "watcher service closed"}
	}
	if s.disabled {
		s.mu.Unlock()
		return Status{Error: "live watcher disabled; using scheduled scans"}
	}
	if allowed, ok := s.allowed[libraryID]; ok && !withinRoots(allowed, root) {
		// A scan resolved before the folder left the Library must not
		// re-arm its watch.
		s.mu.Unlock()
		return Status{Error: "folder is not part of the library"}
	}
	if state, ok := s.roots[key]; ok {
		status := state.status()
		s.mu.Unlock()
		if status.Active {
			return status
		}
		if state.addTimedOut() {
			// A timed-out registration is retried in the background with
			// backoff; never block Observe on the same stalled filesystem.
			return status
		}
		return state.startOrRetry()
	}
	state := &rootState{
		key:             key,
		debounce:        s.debounce,
		stabilityWindow: s.stabilityWindow,
		enqueue:         s.enqueue,
		rescan:          s.rescan,
		logger:          s.logger,
		maxWatch:        s.maxWatch,
		addWait:         s.addWait,
		newWatch:        s.newWatch,
		detectRemoteFS:  s.detectRemoteFS,
		retryBase:       s.retryBase,
		retryMax:        s.retryMax,
		stableAfter:     s.stableAfter,
		warnEvery:       s.warnEvery,
		rearmGap:        s.rearmGap,
		ctx:             s.ctx,
		watched:         map[string]string{},
		watchedReal:     map[string]struct{}{},
		pendingStable:   map[string]fileSnapshot{},
	}
	state.ctx, state.cancel = context.WithCancel(s.ctx)
	s.roots[key] = state
	s.mu.Unlock()

	return state.startOrRetry()
}

// Status reports the aggregate watcher state for a Library.
func (s *Service) Status(libraryID store.LibraryID) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disabled {
		return Status{Error: "live watcher disabled; using scheduled scans"}
	}
	var keys []rootKey
	for key := range s.roots {
		if key.libraryID == libraryID {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].root < keys[j].root })
	var aggregate Status
	var errs []string
	for _, key := range keys {
		st := s.roots[key].status()
		if st.Active {
			aggregate.Active = true
		}
		if st.Available {
			aggregate.Available = true
		}
		if st.Error != "" {
			errs = append(errs, st.Error)
		}
	}
	if len(errs) > 0 {
		aggregate.Error = strings.Join(errs, "; ")
	}
	return aggregate
}

// Forget stops watching every root of a Library and drops their state, so a
// deleted Library's folders raise no further scan jobs. A later Observe of the
// same root starts a fresh watch.
func (s *Service) Forget(libraryID store.LibraryID) error {
	s.mu.Lock()
	delete(s.allowed, libraryID)
	s.mu.Unlock()
	return s.forgetRoots(libraryID, func(string) bool { return false })
}

// SyncRoots makes a Library's watches match its saved folder set: load reads
// that set, a root no longer in it stops being watched, so a removed folder
// raises no further scan jobs, and a new one starts (CORE-1280). Calls are
// serialized and load runs inside, so overlapping edits end on the newest set.
func (s *Service) SyncRoots(libraryID store.LibraryID, load func() ([]string, error)) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	roots, err := load()
	if err != nil {
		return err
	}
	cleaned := make([]string, 0, len(roots))
	keep := make(map[string]bool, len(roots))
	for _, root := range roots {
		root = filepath.Clean(root)
		cleaned = append(cleaned, root)
		keep[root] = true
	}
	s.mu.Lock()
	if s.allowed == nil {
		s.allowed = map[store.LibraryID][]string{}
	}
	s.allowed[libraryID] = cleaned
	s.mu.Unlock()
	err = s.forgetRoots(libraryID, func(root string) bool { return keep[root] })
	for _, root := range cleaned {
		_ = s.Observe(libraryID, root)
	}
	return err
}

// withinRoots reports whether root is one of roots or lies under one.
func withinRoots(roots []string, root string) bool {
	for _, allowed := range roots {
		if root == allowed || strings.HasPrefix(root, strings.TrimSuffix(allowed, string(filepath.Separator))+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// forgetRoots stops and drops every watched root of a Library that keep
// rejects.
func (s *Service) forgetRoots(libraryID store.LibraryID, keep func(root string) bool) error {
	s.mu.Lock()
	var states []*rootState
	for key, state := range s.roots {
		if key.libraryID == libraryID && !keep(key.root) {
			states = append(states, state)
			delete(s.roots, key)
		}
	}
	s.mu.Unlock()
	// Closed outside the service lock: closing a native watch on a stalled
	// filesystem must not block Observe or Status for other Libraries.
	var errs []error
	for _, state := range states {
		if err := state.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close stops every tracked watcher.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.cancel()
	var errs []error
	for key, state := range s.roots {
		if err := state.close(); err != nil {
			errs = append(errs, err)
		}
		delete(s.roots, key)
	}
	return errors.Join(errs...)
}

// startOrRetry starts the root's watch now and, on failure, marks it
// unavailable and schedules a background restart with backoff.
func (s *rootState) startOrRetry() Status {
	if err := s.start(); err != nil {
		status := s.markUnavailable(err)
		if !errors.Is(err, errRemoteFS) {
			s.scheduleRestart()
		}
		return status
	}
	return s.status()
}

func (s *rootState) start() error {
	s.mu.Lock()
	if s.closed || s.active || s.starting {
		s.mu.Unlock()
		return nil
	}
	s.starting = true
	s.mu.Unlock()

	// Checked on every start, so no retry can arm a watch on a remote mount.
	if s.detectRemoteFS != nil {
		if fsKind, remote := s.detectRemoteFS(s.key.root); remote {
			s.mu.Lock()
			s.starting = false
			s.mu.Unlock()
			return fmt.Errorf("live watch on %s mount is unreliable; %w", fsKind, errRemoteFS)
		}
	}
	backend, err := s.newWatch()
	if err != nil {
		s.mu.Lock()
		s.starting = false
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.starting = false
		s.mu.Unlock()
		_ = backend.Close()
		return nil
	}
	s.backend = backend
	s.resetWatchedLocked()
	s.mu.Unlock()
	if err := s.addTree(s.key.root); err != nil {
		_ = backend.Close()
		s.mu.Lock()
		s.backend = nil
		s.resetWatchedLocked()
		s.starting = false
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.starting = false
		s.mu.Unlock()
		_ = backend.Close()
		return nil
	}
	s.active = true
	s.available = true
	s.starting = false
	s.err = ""
	s.timedOut = false
	// failures is deliberately kept: only a watch that then stays up for
	// stableAfter earns a fresh backoff (see fail).
	s.startedAt = time.Now()
	s.degraded = false
	recovered := s.warned
	s.warned = false
	s.work.Add(1)
	s.mu.Unlock()
	if recovered {
		s.logger.Info("live watch restored", "library", string(s.key.libraryID), "root", s.key.root)
	}
	go func() {
		defer s.work.Done()
		s.run(backend)
	}()
	return nil
}

// scheduleRestart arms one backoff timer that re-establishes the watch. The
// delay doubles per consecutive failure from retryBase up to retryMax.
func (s *rootState) scheduleRestart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active || s.retry != nil || s.ctx.Err() != nil {
		return
	}
	delay := s.retryBase
	for i := 0; i < s.failures && delay < s.retryMax; i++ {
		delay *= 2
	}
	if delay > s.retryMax {
		delay = s.retryMax
	}
	s.failures++
	s.retry = time.AfterFunc(delay, s.retryStart)
}

func (s *rootState) retryStart() {
	s.mu.Lock()
	s.retry = nil
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.work.Add(1)
	s.mu.Unlock()
	defer s.work.Done()
	s.startOrRetry()
}

func (s *rootState) run(backend Backend) {
	// Pin the backend this goroutine was started for, and close it on every
	// exit path: markUnavailable only flips flags, and a subsequent Observe
	// overwrites s.backend — without the close here each error/re-observe
	// cycle would leak the old watcher's descriptors and goroutine.
	defer func() { _ = backend.Close() }()
	for {
		select {
		case <-s.ctx.Done():
			return
		case event, ok := <-backend.Events():
			if !ok {
				s.fail(backend, errors.New("watcher closed"))
				return
			}
			s.handleEvent(event)
		case err, ok := <-backend.Errors():
			if !ok {
				s.fail(backend, errors.New("watcher error channel closed"))
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				// The kernel dropped events (e.g. a large copy) but the
				// watches are intact: keep running and recover what was lost.
				s.recoverOverflow()
				continue
			}
			s.fail(backend, err)
			return
		}
	}
}

// fail degrades a running root after its backend died and schedules a
// backoff restart so live watching comes back without operator action.
func (s *rootState) fail(backend Backend, err error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if s.backend == backend {
		s.backend = nil
		s.resetWatchedLocked()
	}
	if time.Since(s.startedAt) >= s.stableAfter {
		s.failures = 0
	}
	s.mu.Unlock()
	s.markUnavailable(err)
	s.scheduleRestart()
}

// recoverOverflow re-arms directories whose Create events were lost and then
// asks for a scan of the root, since any media event may have been dropped.
// At most one recovery walk runs at a time so the event loop keeps draining.
func (s *rootState) recoverOverflow() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.rearming {
		s.rearmAgain = true
		s.mu.Unlock()
		return
	}
	s.rearming = true
	s.work.Add(1)
	// A long copy overflows the queue again and again; each overflow is
	// recovered, but only one per warnEvery is worth a line.
	now := time.Now()
	level := slog.LevelDebug
	if s.lastOverflowLog.IsZero() || now.Sub(s.lastOverflowLog) >= s.warnEvery {
		s.lastOverflowLog = now
		level = slog.LevelInfo
	}
	s.mu.Unlock()
	s.logger.Log(s.ctx, level, "live watch event queue overflowed; rescanning root", "library", string(s.key.libraryID), "root", s.key.root)
	go func() {
		defer s.work.Done()
		for {
			walkStart := time.Now()
			// A directory removed and recreated while events were lost keeps
			// its old path in watched although the kernel released its
			// watch, so forget the set and re-arm the whole tree. Adding an
			// already-armed directory again is harmless.
			s.mu.Lock()
			s.resetWatchedLocked()
			s.mu.Unlock()
			if err := s.addTree(s.key.root); err != nil {
				s.logger.Debug("overflow re-arm walk failed", "library", string(s.key.libraryID), "root", s.key.root, "reason", err)
			}
			s.mu.Lock()
			again := s.rearmAgain && !s.closed
			s.rearmAgain = false
			if !again {
				s.rearming = false
			}
			s.mu.Unlock()
			if !again {
				break
			}
			// Coalesce back-to-back overflows: the repeat walk waits out the
			// gap since this walk started.
			if wait := s.rearmGap - time.Since(walkStart); wait > 0 {
				select {
				case <-time.After(wait):
				case <-s.ctx.Done():
				}
			}
		}
		s.triggerRescan()
	}()
}

func (s *rootState) handleEvent(event fsnotify.Event) {
	if event.Name == "" {
		return
	}
	if s.handleIgnoreMarker(event) {
		s.triggerRescan()
		return
	}
	wasDir := false
	if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename|fsnotify.Chmod) == 0 {
		return
	}
	// Chmod storms on already-watched paths must not trigger full scans unless
	// permissions just made an unwatched directory readable.
	if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 && event.Op&fsnotify.Chmod != 0 {
		s.handleChmod(event.Name)
		return
	}
	if event.Op&fsnotify.Create != 0 {
		wasDir = s.handleCreate(event.Name)
	}
	if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		wasDir = s.isWatched(event.Name)
		s.forgetTree(event.Name)
		// Create events arm the EvalSymlinks-resolved path, but the removed
		// path itself no longer resolves — prune the parent-resolved form too
		// (e.g. macOS /var/... events for watches armed under /private/var/...).
		if parent, err := filepath.EvalSymlinks(filepath.Dir(event.Name)); err == nil {
			resolved := filepath.Join(parent, filepath.Base(event.Name))
			wasDir = wasDir || s.isWatched(resolved)
			s.forgetTree(resolved)
		}
	}
	// The temp-name filter is for files: a folder named like one holds media.
	if !wasDir && isIgnoredWatchTempFile(event.Name) {
		return
	}
	// A running scan skips a fresh file anyway, and the file gets its own
	// rescan once it settles, so only other changes need one here.
	if event.Op&(fsnotify.Create|fsnotify.Write) != 0 && s.trackFreshFile(event.Name) {
		s.trigger()
		return
	}
	s.triggerRescan()
}

func isIgnoredWatchTempFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true
	}
	return strings.HasSuffix(base, ".part") ||
		strings.HasSuffix(base, ".tmp") ||
		strings.HasSuffix(base, ".crdownload") ||
		strings.HasSuffix(base, ".!qb")
}

func (s *rootState) isWatched(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.watched[filepath.Clean(path)]
	return ok
}

func pathWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return rel == "." || filepath.IsLocal(rel)
}

// handleCreate arms a new folder, a linked one included, and reports whether
// name is a folder. The scan follows a linked folder wherever it leads
// (walkScanTree), so the watcher does too.
func (s *rootState) handleCreate(name string) bool {
	info, err := os.Stat(name)
	if err != nil || !info.IsDir() {
		return false
	}
	path := name
	if resolved, err := filepath.EvalSymlinks(name); err == nil {
		path = resolved
	}
	// A subtree that vanished or cannot be read must not affect the
	// root; a timed-out registration closes the backend and run's
	// restart path takes over.
	if err := s.addTree(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.logger.Debug("watch for new directory failed", "library", string(s.key.libraryID), "root", s.key.root, "path", path, "reason", err)
	}
	return true
}

func (s *rootState) handleChmod(name string) {
	info, err := os.Stat(name)
	if err != nil || !info.IsDir() {
		return
	}
	clean := filepath.Clean(name)
	s.mu.Lock()
	_, alreadyWatched := s.watched[clean]
	before := len(s.watched)
	s.mu.Unlock()
	if alreadyWatched {
		return
	}
	if err := s.addTree(clean); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.logger.Debug("watch for chmod directory failed", "library", string(s.key.libraryID), "root", s.key.root, "path", clean, "reason", err)
		return
	}
	s.mu.Lock()
	after := len(s.watched)
	s.mu.Unlock()
	if after > before {
		s.triggerRescan()
	}
}

// trackFreshFile arms the settle check for a file still inside the stability
// window and reports whether it did.
func (s *rootState) trackFreshFile(name string) bool {
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	age := time.Since(info.ModTime())
	if age < 0 || age >= s.stabilityWindow {
		return false
	}
	delay := (s.stabilityWindow - age) + 50*time.Millisecond
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.pendingStable == nil {
		s.pendingStable = map[string]fileSnapshot{}
	}
	s.pendingStable[filepath.Clean(name)] = fileSnapshot{size: info.Size(), modTime: info.ModTime()}
	if s.stabilityTimer == nil {
		s.stabilityTimer = time.AfterFunc(delay, s.checkStability)
		return true
	}
	s.stabilityTimer.Stop()
	s.stabilityTimer.Reset(delay)
	return true
}

func (s *rootState) checkStability() {
	s.mu.Lock()
	if s.closed || len(s.pendingStable) == 0 {
		s.mu.Unlock()
		return
	}
	snapshot := make(map[string]fileSnapshot, len(s.pendingStable))
	for p, snap := range s.pendingStable {
		snapshot[p] = snap
	}
	s.mu.Unlock()

	now := time.Now()
	settledAny := false
	var nextDelay time.Duration
	remaining := map[string]fileSnapshot{}
	for p, prev := range snapshot {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() != prev.size || !info.ModTime().Equal(prev.modTime) {
			remaining[p] = fileSnapshot{size: info.Size(), modTime: info.ModTime()}
			if nextDelay == 0 || s.stabilityWindow < nextDelay {
				nextDelay = s.stabilityWindow + 50*time.Millisecond
			}
			continue
		}
		age := now.Sub(info.ModTime())
		if age >= 0 && age < s.stabilityWindow {
			remaining[p] = prev
			rem := (s.stabilityWindow - age) + 50*time.Millisecond
			if nextDelay == 0 || rem < nextDelay {
				nextDelay = rem
			}
			continue
		}
		settledAny = true
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	for p := range snapshot {
		// Keep any newer snapshot that arrived while we were statting.
		if cur, ok := s.pendingStable[p]; ok && cur == snapshot[p] {
			if next, keep := remaining[p]; keep {
				s.pendingStable[p] = next
			} else {
				delete(s.pendingStable, p)
			}
		}
	}
	if len(s.pendingStable) > 0 {
		if nextDelay <= 0 {
			nextDelay = s.stabilityWindow + 50*time.Millisecond
		}
		if s.stabilityTimer == nil {
			s.stabilityTimer = time.AfterFunc(nextDelay, s.checkStability)
		} else {
			s.stabilityTimer.Stop()
			s.stabilityTimer.Reset(nextDelay)
		}
	}
	s.mu.Unlock()

	if settledAny {
		s.requireRescan()
		s.fire()
	}
}

// forgetTree drops path and its descendants from the watched set. The native
// backend already released those watches when the directory vanished; without
// the prune, addTree's dedup would skip re-arming a directory recreated at the
// same path, silently downgrading that subtree to the periodic Schedule scan.
func (s *rootState) forgetTree(path string) {
	path = filepath.Clean(path)
	prefix := path + string(filepath.Separator)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forgetWatchLocked(path)
	for watched := range s.watched {
		if strings.HasPrefix(watched, prefix) {
			s.forgetWatchLocked(watched)
		}
	}
}

// resetWatchedLocked empties the watched set. Callers hold s.mu.
func (s *rootState) resetWatchedLocked() {
	s.watched = map[string]string{}
	s.watchedReal = map[string]struct{}{}
}

// forgetWatchLocked drops one armed path and its real-path index entry.
// Callers hold s.mu.
func (s *rootState) forgetWatchLocked(path string) {
	if real, ok := s.watched[path]; ok {
		delete(s.watchedReal, real)
		delete(s.watched, path)
	}
}

func (s *rootState) requireRescan() {
	s.mu.Lock()
	s.needRescan = true
	s.mu.Unlock()
}

// triggerRescan is trigger for a change that a scan already running may have
// passed, so a later scan has to cover it.
func (s *rootState) triggerRescan() {
	s.requireRescan()
	s.trigger()
}

func (s *rootState) trigger() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(s.debounce, s.fire)
		return
	}
	// Timer callbacks may already be running; Reset arms the next quiet period.
	s.timer.Stop()
	s.timer.Reset(s.debounce)
}

func (s *rootState) fire() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	enqueue := s.enqueue
	if s.needRescan && s.rescan != nil {
		enqueue = s.rescan
	}
	s.needRescan = false
	key := s.key
	ctx := s.ctx
	s.work.Add(1)
	s.mu.Unlock()
	defer s.work.Done()
	if enqueue != nil {
		enqueue(ctx, key.libraryID, key.root)
	}
}

func (s *rootState) markUnavailable(err error) Status {
	s.mu.Lock()
	s.available = false
	s.active = false
	if err != nil {
		s.err = err.Error()
		s.timedOut = errors.Is(err, context.DeadlineExceeded)
	}
	// One report per outage, and across outages at most one per warnEvery: a
	// root that keeps coming up and dying must not write a line each time.
	level, suppressed := slog.LevelDebug, 0
	if !s.degraded {
		s.degraded = true
		now := time.Now()
		if s.lastWarn.IsZero() || now.Sub(s.lastWarn) >= s.warnEvery {
			level, suppressed = slog.LevelWarn, s.suppressed
			s.lastWarn, s.suppressed, s.warned = now, 0, true
		} else {
			s.suppressed++
		}
	}
	status := s.snapshotLocked()
	s.mu.Unlock()
	if s.logger.Enabled(s.ctx, level) {
		attrs := []any{"library", string(s.key.libraryID), "root", s.key.root, "reason", err}
		if suppressed > 0 {
			attrs = append(attrs, "failures_since_last_warning", suppressed)
		}
		s.logger.Log(s.ctx, level, "live watch unavailable; using scheduled scans", attrs...)
	}
	return status
}

func (s *rootState) addTimedOut() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timedOut
}

func (s *rootState) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *rootState) snapshotLocked() Status {
	return Status{
		Active:    s.active,
		Available: s.available,
		Error:     s.err,
	}
}

func (s *rootState) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.active = false
	s.available = false
	s.starting = false
	s.err = "watcher closed"
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.stabilityTimer != nil {
		s.stabilityTimer.Stop()
		s.stabilityTimer = nil
	}
	s.pendingStable = nil
	if s.retry != nil {
		s.retry.Stop()
		s.retry = nil
	}
	backend := s.backend
	s.backend = nil
	s.resetWatchedLocked()
	s.mu.Unlock()
	// Cancel first: an enqueue in flight sees a done context and an event loop
	// or registration walk returns, so the join below is prompt.
	s.cancel()
	var err error
	if backend != nil {
		err = backend.Close()
	}
	s.work.Wait()
	return err
}

// addTree walks root and arms a native watch on each directory not already
// watched, deduping via s.watched so repeated walks (handleEvent re-walks on
// every Create event) never re-Add a path. It stops arming new watches once
// s.maxWatch directories are armed, logging a single warning, so a
// Downloads-scale tree cannot exhaust the kernel file table. Directories
// beyond the cap fall back to the Schedule scan (ADR-0032 backstop).
//
// A subdirectory that cannot be read or watched because it is unreadable or
// already gone (lost+found, a NAS #recycle folder) is skipped so the rest of
// the tree stays live; only a failure on root itself is returned.
func (s *rootState) addTree(root string) error {
	root = filepath.Clean(root)
	skippable := func(path string, err error) bool {
		if filepath.Clean(path) == root || (!errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist)) {
			return false
		}
		s.logger.Debug("skipping unwatchable directory", "library", string(s.key.libraryID), "root", s.key.root, "path", path, "reason", err)
		return true
	}
	ignoreRoot := filepath.Clean(s.key.root)
	if !pathWithinRoot(ignoreRoot, root) {
		if resolvedRoot, err := filepath.EvalSymlinks(ignoreRoot); err == nil {
			ignoreRoot = resolvedRoot
		}
	}
	ignores := scanignore.New(ignoreRoot)
	// WalkDir does not follow symlinked directories, so every directory it
	// visits sits at realRoot plus its path relative to root.
	realRoot := root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = resolved
	}
	// WalkDir Lstats its root, so a root that is itself a symlink reads as a
	// non-directory and arms nothing. A trailing separator makes the Lstat
	// follow the link while paths stay under the configured root (CORE-4254).
	walkRoot := root
	if info, err := os.Lstat(root); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		walkRoot = root + string(filepath.Separator)
	}
	return filepath.WalkDir(walkRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if skippable(path, err) {
				if entry != nil && !entry.IsDir() {
					return nil
				}
				return fs.SkipDir
			}
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		path = filepath.Clean(path)
		// An ignored folder's subtree is left unwatched, as the scan leaves
		// it unscanned (CORE-0364). A folder holding a marker keeps its own
		// watch so removing the marker arms the subtree again.
		var descend error
		if path != root && path != filepath.Clean(s.key.root) && path != ignoreRoot {
			if scanignore.HasMarker(path) {
				descend = fs.SkipDir
			} else if ignores.Skip(path, true) {
				return fs.SkipDir
			}
		}

		s.mu.Lock()
		if s.closed || s.backend == nil {
			s.mu.Unlock()
			return filepath.SkipAll
		}
		if _, ok := s.watched[path]; ok {
			s.mu.Unlock()
			return descend
		}
		real := realRoot
		if rel, relErr := filepath.Rel(root, path); relErr == nil && rel != "." {
			real = filepath.Join(realRoot, rel)
		}
		// Already armed under another path (a symlink into the tree, or an
		// unresolved root such as macOS /var against /private/var): that
		// watch covers this directory and its subtree.
		if _, ok := s.watchedReal[real]; ok {
			s.mu.Unlock()
			return fs.SkipDir
		}
		if len(s.watched) >= s.maxWatch {
			if !s.capWarned {
				s.capWarned = true
				s.logger.Warn("watched-directory cap reached; new directories will rely on the periodic Schedule scan",
					"library", string(s.key.libraryID), "root", s.key.root, "cap", s.maxWatch)
			}
			s.mu.Unlock()
			return filepath.SkipAll
		}
		backend := s.backend
		s.mu.Unlock()

		if err := addWithTimeout(s.ctx, backend, path, s.addWait); err != nil {
			if skippable(path, err) {
				return fs.SkipDir
			}
			return err
		}
		s.mu.Lock()
		if s.closed || s.backend == nil {
			s.mu.Unlock()
			return filepath.SkipAll
		}
		s.watched[path] = real
		s.watchedReal[real] = struct{}{}
		s.mu.Unlock()
		return descend
	})
}

func addWithTimeout(ctx context.Context, backend Backend, path string, timeout time.Duration) error {
	result := make(chan error, 1)
	go func() { result <- backend.Add(path) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		_ = backend.Close()
		return ctx.Err()
	case <-timer.C:
		_ = backend.Close()
		return fmt.Errorf("watch registration for %q timed out after %s: %w", path, timeout, context.DeadlineExceeded)
	}
}

// handleIgnoreMarker reacts to the ignore files changing (CORE-0364): a new
// .nomedia or .ignore marker drops the watches below its folder, keeping the
// folder's own so the marker's removal is seen, and a removed marker or a
// changed .beamfallignore arms what is no longer ignored. A folder a changed
// .beamfallignore newly excludes keeps its watch until the watcher restarts;
// the scan it triggers skips that folder all the same. It reports whether
// event was about an ignore file.
func (s *rootState) handleIgnoreMarker(event fsnotify.Event) bool {
	name := filepath.Base(event.Name)
	if !scanignore.IsMarkerName(name) && name != scanignore.RulesFileName {
		return false
	}
	dir := filepath.Dir(event.Name)
	switch {
	case scanignore.IsMarkerName(name) && event.Op&fsnotify.Create != 0:
		if filepath.Clean(dir) != filepath.Clean(s.key.root) {
			s.unwatchBelow(dir)
		}
	case event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) != 0:
		if err := s.addTree(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.logger.Debug("watch for unignored directory failed", "library", string(s.key.libraryID), "root", s.key.root, "path", dir, "reason", err)
		}
	}
	return true
}

// unwatchBelow releases the backend watches on path's descendants, when the
// backend can, and forgets them; path's own watch stays.
func (s *rootState) unwatchBelow(path string) {
	prefix := filepath.Clean(path) + string(filepath.Separator)
	s.mu.Lock()
	remover, _ := s.backend.(interface{ Remove(string) error })
	var dropped []string
	for watched := range s.watched {
		if strings.HasPrefix(watched, prefix) {
			dropped = append(dropped, watched)
			s.forgetWatchLocked(watched)
		}
	}
	s.mu.Unlock()
	if remover == nil {
		return
	}
	for _, watched := range dropped {
		_ = remover.Remove(watched)
	}
}
