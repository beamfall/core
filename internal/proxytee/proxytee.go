// Package proxytee streams an origin enclosure through a Stream-Token'd proxy
// to the client while teeing the same bytes to disk, then promotes the teed
// copy from provisional to archived in place (ADR-0052 §2.1-2.2).
//
// The thesis: tapping a provisional item plays it NOW — the server
// ranges the origin enclosure through a Stream-Token'd endpoint to the client
// for instant playback AND writes the same bytes to disk, so by the time it has
// been listened to, it is archived. The streaming path delivers the archive
// rather than gating playback behind a full download.
//
// Invariants honoured here:
//   - The Stream Token fronts the PROXY, never the origin URL (the client never
//     sees the enclosure URL) — ADR-0010 / invariant on Reveal.
//   - The origin fetch goes through the SAME ADR-0012 §9 SSRF gate as every
//     other server-side fetch (the OriginOpener is *scrape.Engine).
//   - The origin URL is a server-only secret: held in memory, never persisted,
//     never logged (invariant #5/#7).
//   - An abandoned mid-stream partial is NEVER auto-promoted:
//     promotion runs only on a full, length-verified body.
//   - Domain-agnostic: "provisional Media", "origin enclosure" are generic; no
//     podcast vocabulary (invariant #1).
package proxytee

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
	"golang.org/x/net/http/httpguts"
)

// OriginOpener opens a vetted origin enclosure for streaming, forwarding the
// client's Range header. Satisfied by *scrape.Engine (its OpenOriginRange runs
// the ADR-0012 §9 SSRF gate). Kept as an interface so tests can supply a local
// httptest origin without the live HTTP client.
type OriginOpener interface {
	OpenOriginRange(ctx context.Context, rawURL, rangeHeader string) (scrape.OriginResponse, error)
}

// OriginAuthOpener extends OriginOpener with an optional upstream Authorization
// header for authenticated feed enclosures. Satisfied by *scrape.Engine.
type OriginAuthOpener interface {
	OriginOpener
	OpenOriginRangeAuth(ctx context.Context, rawURL, rangeHeader, authHeader string) (scrape.OriginResponse, error)
}

// OriginHeadersOpener extends OriginOpener with bounded provider-supplied
// headers for a live origin. The implementation owns redirect and SSRF policy;
// header values are server-only secrets and must never enter an error or log.
type OriginHeadersOpener interface {
	OriginOpener
	OpenOriginRangeHeaders(ctx context.Context, rawURL, rangeHeader string, headers http.Header) (scrape.OriginResponse, error)
}

// Stream is the server-only record of one provisional play: the origin URL to
// range (never persisted, never client-visible), the optional upstream
// Authorization header (in memory only, never persisted, never logged), the
// in-progress tee path, and the final archive path promotion moves the
// completed copy into. archiveDir is derived once at Register time.
type stream struct {
	mediaID         store.MediaID
	originURL       string
	authHeader      string
	originHeaders   http.Header
	teePath         string
	teeRelative     string
	archivePath     string
	archiveRelative string
	generation      uint64
	// live marks an ephemeral non-archival registration. maxStreams bounds
	// simultaneous origin bodies; zero means the provider declared no limit.
	live          bool
	libraryID     store.LibraryID
	maxStreams    int
	activeStreams int
	expiresAt     time.Time
	expiryTimer   *time.Timer
}

type streamSlot struct {
	current     *stream
	guid        string
	owner       bool
	registering bool
	changed     chan struct{}
}

// Service serves the proxy-tee endpoint and owns the provisional-stream
// registry. Construct with New and wire into mediahttp's route table.
type Service struct {
	store               *store.Store
	auth                *auth.Service
	tokens              *streamtoken.Service
	origin              OriginOpener
	archiveDir          string
	archiveByteLimit    int64
	archiveRoot         *os.Root
	archiveInfo         os.FileInfo
	closeOnce           sync.Once
	closeErr            error
	beforeCAS           func()
	afterCAS            func()
	registerProvisional func(context.Context, store.ProvisionalMedia) (store.MediaID, string, error)

	mu         sync.Mutex
	slots      map[store.MediaID]*streamSlot
	activeLive map[store.LibraryID]int
	now        func() time.Time
	afterFunc  func(time.Duration, func()) *time.Timer
}

var closeTeeFile = func(f *os.File) error { return f.Close() }

var errArchiveRootChanged = errors.New("configured archive root changed")

const registrationOwnerWait = 500 * time.Millisecond

// RegistrationBusyError means a promotion or registration still owns the
// Media's slot after the bounded refresh wait.
type RegistrationBusyError struct {
	MediaID store.MediaID
}

func (e *RegistrationBusyError) Error() string {
	return "provisional registration busy: " + string(e.MediaID)
}

// New builds a proxy-tee service. archiveDir is the sole root under which
// partial and completed copies may be created or promoted.
func New(st *store.Store, authService *auth.Service, tokens *streamtoken.Service, origin OriginOpener, archiveDir string) (*Service, error) {
	absoluteRoot, err := filepath.Abs(archiveDir)
	if err != nil || archiveDir == "" {
		return nil, errors.New("archive root is required")
	}
	parent, err := os.OpenRoot(filepath.Dir(absoluteRoot))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	rootName := filepath.Base(absoluteRoot)
	if err := parent.MkdirAll(rootName, 0o700); err != nil {
		return nil, err
	}
	pathInfo, err := parent.Lstat(rootName)
	if err != nil {
		return nil, err
	}
	if pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.IsDir() {
		return nil, errors.New("archive root must be a non-symlink directory")
	}
	archiveRoot, err := parent.OpenRoot(rootName)
	if err != nil {
		return nil, err
	}
	archiveInfo, err := archiveRoot.Stat(".")
	if err != nil {
		_ = archiveRoot.Close()
		return nil, err
	}
	pathInfo, err = os.Lstat(absoluteRoot)
	if err != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(archiveInfo, pathInfo) {
		_ = archiveRoot.Close()
		return nil, errArchiveRootChanged
	}
	return &Service{
		store:               st,
		auth:                authService,
		tokens:              tokens,
		origin:              origin,
		archiveDir:          absoluteRoot,
		archiveByteLimit:    scrape.EnclosureDownloadLimit,
		archiveRoot:         archiveRoot,
		archiveInfo:         archiveInfo,
		slots:               map[store.MediaID]*streamSlot{},
		activeLive:          map[store.LibraryID]int{},
		now:                 time.Now,
		afterFunc:           time.AfterFunc,
		registerProvisional: st.RegisterProvisionalMedia,
	}, nil
}

func (s *Service) checkArchiveRoot() error {
	pathInfo, err := os.Lstat(s.archiveDir)
	if err != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.IsDir() || !os.SameFile(s.archiveInfo, pathInfo) {
		return errArchiveRootChanged
	}
	heldInfo, err := s.archiveRoot.Stat(".")
	if err != nil || !os.SameFile(s.archiveInfo, heldInfo) {
		return errArchiveRootChanged
	}
	return nil
}

// ArchiveDir is the absolute archive root that promoted copies live under.
// The direct byte route opens them rooted on it (CORE-3652).
func (s *Service) ArchiveDir() string { return s.archiveDir }

// Close releases the archive root descriptor. It is safe to call repeatedly.
func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		for mediaID, slot := range s.slots {
			if slot != nil && slot.current != nil && slot.current.live {
				s.deleteLiveSlotLocked(mediaID, slot)
			}
		}
		s.mu.Unlock()
		s.closeErr = s.archiveRoot.Close()
	})
	return s.closeErr
}

func (s *Service) relativeArchivePath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(s.archiveDir, absolute)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return "", errors.New("archive path must be beneath the configured archive root")
	}
	return relative, nil
}

// Registration describes a first-play provisional to stream-and-archive.
type Registration struct {
	// MediaID, when non-empty, registers the stream against an existing
	// catalogued Media (such as a rebound download whose file went missing)
	// while still keying credential and removal checks on GUID.
	MediaID   store.MediaID
	LibraryID store.LibraryID
	// GUID is the feed entry's identity External ID; it keys the
	// durable Media ID, preserved across promotion.
	GUID string
	// Title seeds the provisional Media row.
	Title string
	// Container/Codec/Class seed playback before the real probe; "" defaults to
	// the audio enclosure common case in the store writer.
	Container string
	Codec     string
	Class     store.MediaClass
	// OriginURL is the enclosure to range. Server-only secret: never persisted,
	// never returned to a client, never logged.
	OriginURL string
	// FeedURL scopes AuthHeader: an origin on a different host receives
	// AuthHeader only when schemeful same-site with FeedURL.
	FeedURL string
	// AuthHeader is the Subscription's upstream Authorization header value.
	// Server-only secret: held in memory, never persisted, never returned to a
	// client, never logged.
	AuthHeader string
	// ArchivePath is where the completed copy is promoted in place; the tee
	// writes to "<ArchivePath>.partial" until completion.
	ArchivePath string
}

// LiveRegistration describes an ephemeral live-origin registration for an
// existing Live Source Media. Unlike Registration it creates no Media, tee or
// archive path. OriginURL and every OriginHeaders value are held in memory
// only and never returned to a client or included in an error.
type LiveRegistration struct {
	LibraryID     store.LibraryID
	MediaID       store.MediaID
	OriginURL     string
	OriginHeaders http.Header
	// MaxStreams is the provider's concurrent-tune bound across LibraryID.
	// Zero means no provider-declared limit.
	MaxStreams int
	// ExpiresAt bounds the in-memory origin and header lifetime to the Stream
	// Token produced for this playback decision. Zero uses the live-token TTL.
	ExpiresAt time.Time
}

// LiveRegistrationLease identifies one observed generation of a live
// registration. Its fields are intentionally private: callers may use it only
// to retire the exact authorized generation they observed, never an entry
// installed concurrently by another playback request.
type LiveRegistrationLease struct {
	mediaID    store.MediaID
	libraryID  store.LibraryID
	generation uint64
}

const (
	maxLiveOriginHeaders     = 16
	maxLiveOriginHeaderBytes = 16 << 10
	maxLiveRegistrations     = 4096
	maxLiveRegistrationTTL   = time.Hour
)

func scopedOriginAuth(feedURL, originURL, authHeader string) string {
	if strings.TrimSpace(authHeader) == "" || !scrape.SameSite(feedURL, originURL) {
		return ""
	}
	return authHeader
}

func cloneLiveOriginHeaders(headers http.Header) (http.Header, error) {
	cloned := make(http.Header, len(headers))
	total := 0
	count := 0
	for name, values := range headers {
		// Range is chosen by the authenticated client request. Letting an
		// origin registration supply it would make the proxied response differ
		// from the Stream-Token'd request the server authorized.
		lower := strings.ToLower(name)
		if !httpguts.ValidHeaderFieldName(name) || strings.EqualFold(name, "Range") ||
			strings.HasPrefix(lower, "proxy-") || slices.Contains([]string{
			"host", "content-length", "transfer-encoding", "connection", "upgrade", "te", "trailer", "keep-alive",
		}, lower) {
			return nil, errors.New("reserved live origin header")
		}
		total += len(name)
		copied := make([]string, len(values))
		for i, value := range values {
			count++
			if count > maxLiveOriginHeaders || !httpguts.ValidHeaderFieldValue(value) {
				return nil, errors.New("invalid live origin headers")
			}
			total += len(value)
			if total > maxLiveOriginHeaderBytes {
				return nil, errors.New("live origin headers exceed limit")
			}
			copied[i] = value
		}
		cloned[name] = copied
	}
	return cloned, nil
}

// RegisterLive records a validated live origin against an existing Live
// Source Media. Every authorized playback gets a fresh generation and bounded
// expiry, even when the origin is unchanged. Replacement affects only future
// opens; an already-open response retains its own request context and body.
func (s *Service) RegisterLive(ctx context.Context, reg LiveRegistration) (store.MediaID, LiveRegistrationLease, error) {
	if err := ctx.Err(); err != nil {
		return "", LiveRegistrationLease{}, err
	}
	if reg.LibraryID == "" || reg.MediaID == "" || strings.TrimSpace(reg.OriginURL) == "" || reg.MaxStreams < 0 {
		return "", LiveRegistrationLease{}, errors.New("invalid live registration")
	}
	live, err := s.store.MediaIsLive(ctx, reg.MediaID)
	if err != nil || !live {
		return "", LiveRegistrationLease{}, errors.New("invalid live registration")
	}
	media, err := s.store.Media(ctx, reg.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true, PlaybackGate: true})
	if err != nil || media.LibraryID != reg.LibraryID {
		return "", LiveRegistrationLease{}, errors.New("invalid live registration")
	}
	headers, err := cloneLiveOriginHeaders(reg.OriginHeaders)
	if err != nil {
		return "", LiveRegistrationLease{}, err
	}

	now := s.now().UTC()
	expiresAt := reg.ExpiresAt.UTC()
	if reg.ExpiresAt.IsZero() {
		expiresAt = now.Add(maxLiveRegistrationTTL)
	}
	if !expiresAt.After(now) {
		return "", LiveRegistrationLease{}, errors.New("invalid live registration")
	}
	if maximum := now.Add(maxLiveRegistrationTTL); expiresAt.After(maximum) {
		expiresAt = maximum
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictExpiredLiveLocked(now)
	slot := s.slots[reg.MediaID]
	if (slot == nil || slot.current == nil || !slot.current.live) && !s.makeLiveCapacityLocked() {
		return "", LiveRegistrationLease{}, errors.New("live registration capacity reached")
	}
	if slot == nil {
		slot = &streamSlot{changed: make(chan struct{})}
		s.slots[reg.MediaID] = slot
	}
	generation := uint64(1)
	if slot.current != nil {
		generation = slot.current.generation + 1
		if slot.current.live && slot.current.expiryTimer != nil {
			slot.current.expiryTimer.Stop()
		}
	}
	registered := &stream{
		mediaID:       reg.MediaID,
		originURL:     reg.OriginURL,
		originHeaders: headers,
		generation:    generation,
		live:          true,
		libraryID:     reg.LibraryID,
		maxStreams:    reg.MaxStreams,
		expiresAt:     expiresAt,
	}
	registered.expiryTimer = s.afterFunc(expiresAt.Sub(now), func() {
		s.expireLiveRegistration(reg.MediaID, generation)
	})
	slot.current = registered
	if slot.changed == nil {
		slot.changed = make(chan struct{})
	} else {
		close(slot.changed)
		slot.changed = make(chan struct{})
	}
	return reg.MediaID, LiveRegistrationLease{mediaID: reg.MediaID, libraryID: reg.LibraryID, generation: generation}, nil
}

func (s *Service) evictExpiredLiveLocked(now time.Time) {
	for mediaID, slot := range s.slots {
		if slot == nil || slot.current == nil || !slot.current.live || slot.current.activeStreams != 0 || slot.current.expiresAt.After(now) {
			continue
		}
		s.deleteLiveSlotLocked(mediaID, slot)
	}
}

func (s *Service) expireLiveRegistration(mediaID store.MediaID, generation uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || !slot.current.live || slot.current.generation != generation || slot.current.activeStreams != 0 {
		return
	}
	s.deleteLiveSlotLocked(mediaID, slot)
}

func (s *Service) deleteLiveSlotLocked(mediaID store.MediaID, slot *streamSlot) {
	if slot != nil && slot.current != nil && slot.current.live && slot.current.expiryTimer != nil {
		slot.current.expiryTimer.Stop()
	}
	delete(s.slots, mediaID)
	if slot != nil {
		close(slot.changed)
	}
}

// makeLiveCapacityLocked admits one additional live registration, evicting the
// soonest-expiring idle live entry if the hard cap has been reached. It never
// evicts an active tune or an archival/provisional registration.
func (s *Service) makeLiveCapacityLocked() bool {
	liveCount := 0
	var candidateID store.MediaID
	var candidate *streamSlot
	for mediaID, slot := range s.slots {
		if slot == nil || slot.current == nil || !slot.current.live {
			continue
		}
		liveCount++
		if slot.current.activeStreams == 0 && (candidate == nil || slot.current.expiresAt.Before(candidate.current.expiresAt)) {
			candidateID, candidate = mediaID, slot
		}
	}
	if liveCount < maxLiveRegistrations {
		return true
	}
	if candidate == nil {
		return false
	}
	s.deleteLiveSlotLocked(candidateID, candidate)
	return true
}

// LiveRegistrationLease returns an opaque lease for the current live
// registration when it belongs to libraryID. Callers must obtain this only
// after authorizing the corresponding Live Source locator.
func (s *Service) LiveRegistrationLease(mediaID store.MediaID, libraryID store.LibraryID) LiveRegistrationLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || !slot.current.live || slot.current.libraryID != libraryID {
		return LiveRegistrationLease{}
	}
	return LiveRegistrationLease{mediaID: mediaID, libraryID: libraryID, generation: slot.current.generation}
}

// RetireLive removes only the exact live registration generation represented
// by lease. A zero, stale or cross-Library lease is a no-op, so a failed refresh
// cannot erase a newer origin installed by a concurrent request.
func (s *Service) RetireLive(lease LiveRegistrationLease) bool {
	if lease.mediaID == "" || lease.libraryID == "" || lease.generation == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[lease.mediaID]
	if slot == nil || slot.current == nil || !slot.current.live ||
		slot.current.libraryID != lease.libraryID || slot.current.generation != lease.generation {
		return false
	}
	s.deleteLiveSlotLocked(lease.mediaID, slot)
	return true
}

func subscriptionStreamID(guid string) store.SubscriptionID {
	id, _, ok := strings.Cut(guid, "\x00")
	if !ok {
		return ""
	}
	return store.SubscriptionID(id)
}

// Register materializes the provisional Media (store.CreateProvisionalMedia)
// and records the origin URL + paths in the in-memory registry so a subsequent
// proxy fetch for this Media can range the origin and tee to disk. It returns
// the durable Media ID, which a Stream Token then fronts. Idempotent on the
// (LibraryID, GUID)-derived Media ID.
func (s *Service) Register(ctx context.Context, reg Registration) (store.MediaID, error) {
	if reg.OriginURL == "" {
		return "", errors.New("origin URL is required")
	}
	if reg.ArchivePath == "" {
		return "", errors.New("archive path is required")
	}
	archiveRelative, err := s.relativeArchivePath(reg.ArchivePath)
	if err != nil {
		return "", err
	}
	if err := s.checkArchiveRoot(); err != nil {
		return "", err
	}
	if err := s.archiveRoot.MkdirAll(filepath.Dir(archiveRelative), 0o700); err != nil {
		return "", err
	}
	archivePath := filepath.Join(s.archiveDir, archiveRelative)
	teeRelative := archiveRelative + ".partial"
	teePath := archivePath + ".partial"
	stableID := reg.targetMediaID()
	subID := subscriptionStreamID(reg.GUID)

	// A promotion owner pins its generation until the store CAS completes. Wait
	// briefly for the common completion case, but never for the whole stream.
	// Re-read the map after every wake because promotion can delete the old slot.
	wait := time.NewTimer(registrationOwnerWait)
	defer wait.Stop()
	var slot *streamSlot
	var observed *stream
	for {
		s.mu.Lock()
		if subID != "" {
			if _, err := s.store.Subscription(ctx, subID); err != nil {
				s.mu.Unlock()
				return "", err
			}
		}
		slot = s.slots[stableID]
		if slot == nil {
			slot = &streamSlot{changed: make(chan struct{})}
			s.slots[stableID] = slot
		}
		if !slot.owner && !slot.registering {
			slot.registering = true
			slot.guid = reg.GUID
			observed = slot.current
			s.mu.Unlock()
			break
		}
		changed := slot.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-wait.C:
			return "", &RegistrationBusyError{MediaID: stableID}
		case <-changed:
		}
	}
	if err := s.checkArchiveRoot(); err != nil {
		s.releaseRegistration(stableID, slot)
		return "", err
	}
	// A catalogued feed entry owns its file-less Media before any registration;
	// a rollback must not take that Media away once removal has cascaded the
	// subscription_entry row that would otherwise vouch for it (CORE-3267).
	// The slot is held registering, so no sibling registration races this read.
	_, existingErr := s.store.Media(ctx, stableID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	preexisting := existingErr == nil
	mediaID, previousPath, err := s.registerProvisional(ctx, store.ProvisionalMedia{
		MediaID:   reg.MediaID,
		LibraryID: reg.LibraryID,
		GUID:      reg.GUID,
		Title:     reg.Title,
		Container: reg.Container,
		Codec:     reg.Codec,
		Class:     reg.Class,
		TeePath:   teePath,
	})
	if err != nil {
		s.releaseRegistration(stableID, slot)
		return "", err
	}
	if err := ctx.Err(); err != nil {
		compensateErr := s.compensateRegistration(ctx, mediaID, teePath, previousPath, preexisting)
		s.releaseRegistration(stableID, slot)
		return "", errors.Join(err, compensateErr)
	}

	s.mu.Lock()
	live := s.slots[stableID]
	if live != slot || !slot.registering || slot.current != observed {
		s.mu.Unlock()
		compensateErr := s.compensateRegistration(ctx, mediaID, teePath, previousPath, preexisting)
		s.releaseRegistration(stableID, slot)
		return "", errors.Join(&RegistrationBusyError{MediaID: stableID}, compensateErr)
	}
	if subID != "" {
		if _, subErr := s.store.Subscription(ctx, subID); subErr != nil {
			if errors.Is(subErr, store.ErrSubscriptionNotFound) {
				slot.current = nil
			}
			s.mu.Unlock()
			compensateErr := s.compensateRegistration(ctx, mediaID, teePath, previousPath, preexisting)
			s.releaseRegistration(stableID, slot)
			return "", errors.Join(subErr, compensateErr)
		}
	}
	generation := uint64(1)
	if slot.current != nil {
		generation = slot.current.generation + 1
	}
	slot.current = &stream{
		originURL:       reg.OriginURL,
		authHeader:      scopedOriginAuth(reg.FeedURL, reg.OriginURL, reg.AuthHeader),
		teePath:         teePath,
		teeRelative:     teeRelative,
		archivePath:     archivePath,
		archiveRelative: archiveRelative,
		generation:      generation,
	}
	slot.registering = false
	close(slot.changed)
	slot.changed = make(chan struct{})
	s.mu.Unlock()
	if previousPath != "" && previousPath != teePath {
		if previousRelative, relativeErr := s.relativeArchivePath(previousPath); relativeErr == nil && s.checkArchiveRoot() == nil {
			_ = s.archiveRoot.Remove(previousRelative)
		}
	}
	return mediaID, nil
}

// EnsureRegistered returns the Media ID of a live stream already registered
// for reg's origin, and otherwise registers one. Unlike Register it never waits
// on, or replaces, a stream that is serving the same origin, so a repeat play
// while the first full fetch is still teeing keeps that fetch. An empty
// ArchivePath is chosen beneath the archive root from the Media ID.
func (r Registration) targetMediaID() store.MediaID {
	if r.MediaID != "" {
		return r.MediaID
	}
	return store.ProvisionalMediaID(r.LibraryID, r.GUID)
}

func (s *Service) EnsureRegistered(ctx context.Context, reg Registration) (store.MediaID, error) {
	stableID := reg.targetMediaID()
	authHeader := scopedOriginAuth(reg.FeedURL, reg.OriginURL, reg.AuthHeader)
	if current, ok := s.lookupForGUID(stableID, reg.GUID); ok && current.originURL == reg.OriginURL && current.authHeader == authHeader {
		return stableID, nil
	}
	if reg.ArchivePath == "" {
		reg.ArchivePath = s.archivePathFor(stableID, reg.Container)
	}
	mediaID, err := s.Register(ctx, reg)
	var busy *RegistrationBusyError
	if errors.As(err, &busy) {
		// A promotion still owns the slot; the stream it holds keeps serving.
		if current, ok := s.lookupForGUID(stableID, reg.GUID); ok && current.originURL == reg.OriginURL && current.authHeader == authHeader {
			return stableID, nil
		}
	}
	return mediaID, err
}

// RevokeSubscription drops every in-memory proxy registration (and cached
// upstream credential) belonging to id so an unexpired Stream Token cannot
// continue fetching with cached credentials after the Subscription is removed.
func (s *Service) RevokeSubscription(id store.SubscriptionID) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for mediaID, slot := range s.slots {
		if slot == nil || subscriptionStreamID(slot.guid) != id {
			continue
		}
		delete(s.slots, mediaID)
		close(slot.changed)
	}
}

// Registered reports whether mediaID has a live in-memory stream.
func (s *Service) Registered(mediaID store.MediaID) bool {
	_, ok := s.lookup(mediaID)
	return ok
}

// Retire drops the in-memory registration of an unplayed stream and removes its
// partial copy. A stream a promotion or registration still owns is left.
func (s *Service) Retire(mediaID store.MediaID) {
	s.mu.Lock()
	slot := s.slots[mediaID]
	if slot == nil || slot.owner || slot.registering {
		s.mu.Unlock()
		return
	}
	delete(s.slots, mediaID)
	close(slot.changed)
	current := slot.current
	if current != nil && current.live && current.expiryTimer != nil {
		current.expiryTimer.Stop()
	}
	s.mu.Unlock()
	if current == nil || s.checkArchiveRoot() != nil {
		return
	}
	// Only the partial this slot wrote. The final archive path may belong to a
	// catalog row (a promotion that kept an existing file), so it is never
	// unlinked here.
	if current.teePath != "" {
		if rel, err := s.relativeArchivePath(current.teePath); err == nil {
			_ = s.archiveRoot.Remove(rel)
		}
	}
}

// archivePathFor names a stream's archive copy: one file per Media ID directly
// beneath the archive root, with an extension taken from a safe container name.
func (s *Service) archivePathFor(mediaID store.MediaID, container string) string {
	ext := "bin"
	if container != "" && len(container) <= 8 && strings.IndexFunc(container, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) < 0 {
		ext = container
	}
	return filepath.Join(s.archiveDir, string(mediaID)+"."+ext)
}

func (s *Service) releaseRegistration(mediaID store.MediaID, slot *streamSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots[mediaID] != slot || !slot.registering {
		return
	}
	slot.registering = false
	close(slot.changed)
	if slot.current == nil {
		delete(s.slots, mediaID)
		return
	}
	slot.changed = make(chan struct{})
}

func (s *Service) compensateRegistration(ctx context.Context, mediaID store.MediaID, registeredPath, previousPath string, keepMedia bool) error {
	compensated, err := s.store.CompensateProvisionalMediaRegistration(context.WithoutCancel(ctx), mediaID, registeredPath, previousPath, keepMedia)
	if err != nil || compensated {
		return err
	}
	return errors.New("provisional registration compensation lost ownership")
}

func (s *Service) lookupForGUID(mediaID store.MediaID, guid string) (*stream, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || slot.guid != guid {
		return nil, false
	}
	if slot.current.live && !slot.current.expiresAt.After(s.now()) && slot.current.activeStreams == 0 {
		s.deleteLiveSlotLocked(mediaID, slot)
		return nil, false
	}
	return slot.current, true
}

func (s *Service) lookup(mediaID store.MediaID) (*stream, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil {
		return nil, false
	}
	if slot.current.live && !slot.current.expiresAt.After(s.now()) && slot.current.activeStreams == 0 {
		s.deleteLiveSlotLocked(mediaID, slot)
		return nil, false
	}
	return slot.current, true
}

// acquireLiveStream reserves one provider tune before the origin is opened.
// live is false for an archival registration; admitted is false only when a
// live registration has reached its non-zero bound.
func (s *Service) acquireLiveStream(mediaID store.MediaID) (st *stream, live, admitted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || !slot.current.live {
		return nil, false, false
	}
	st = slot.current
	if !st.expiresAt.After(s.now()) {
		if st.activeStreams == 0 {
			s.deleteLiveSlotLocked(mediaID, slot)
		}
		return nil, false, false
	}
	if st.maxStreams > 0 && s.activeLive[st.libraryID] >= st.maxStreams {
		return st, true, false
	}
	st.activeStreams++
	s.activeLive[st.libraryID]++
	return st, true, true
}

func (s *Service) releaseLiveStream(st *stream) {
	if st == nil {
		return
	}
	s.mu.Lock()
	if st.activeStreams > 0 {
		st.activeStreams--
		if s.activeLive[st.libraryID] <= 1 {
			delete(s.activeLive, st.libraryID)
		} else {
			s.activeLive[st.libraryID]--
		}
	}
	if st.activeStreams == 0 && !st.expiresAt.After(s.now()) {
		slot := s.slots[st.mediaID]
		if slot != nil && slot.current == st {
			s.deleteLiveSlotLocked(st.mediaID, slot)
		}
	}
	s.mu.Unlock()
}

func (s *Service) acquirePromotion(mediaID store.MediaID) (*stream, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || slot.owner || slot.registering {
		return nil, false
	}
	slot.owner = true
	return slot.current, true
}

func (s *Service) releasePromotion(mediaID store.MediaID, generation uint64, promoted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slots[mediaID]
	if slot == nil || slot.current == nil || slot.current.generation != generation {
		return
	}
	if promoted {
		// Wake registrations waiting on this generation before removing its slot;
		// each waiter re-reads the map after the channel wake.
		slot.owner = false
		close(slot.changed)
		delete(s.slots, mediaID)
		return
	}
	slot.owner = false
	close(slot.changed)
	slot.changed = make(chan struct{})
}

// ServeProxy is the Stream-Token'd proxy endpoint at /api/media/proxy/<token>.
// It verifies the token against the live session scope (the token fronts the
// PROXY — the origin URL is resolved server-side from the registry, never from
// the token or the client), opens the origin enclosure with the client's Range
// forwarded and streams the bytes to the client. Provisional registrations are
// also teed to disk and promoted on a full length-verified body; live
// registrations are explicitly non-archival and only hold a bounded provider
// tune for the request lifetime.
func (s *Service) ServeProxy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Content-Disposition", "inline")
	token := strings.TrimPrefix(r.URL.Path, "/api/media/proxy/")
	if token == "" || token == r.URL.Path {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	authenticated, err := s.tokens.Authenticate(token, streamtoken.TargetMediaProxy)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	grant := authenticated.Grant()
	scope, err := s.auth.Scope(r.Context(), grant.SessionID)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	grant, err = s.tokens.VerifyAuthenticated(r.Context(), authenticated, scope)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	// The Media must be visible to the verifying scope (reveal-filtered) before
	// any origin byte is fetched — a restricted provisional never streams to an
	// unrevealed session.
	if _, err := s.store.Media(r.Context(), grant.MediaID, scope.PlaybackFilter()); err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	st, ok := s.lookup(grant.MediaID)
	if !ok {
		// Promotion removes the registration once one viewer's full GET
		// archives the copy; a token minted before then keeps playing from it.
		if s.serveArchived(w, r, grant.MediaID, scope.PlaybackFilter()) {
			return
		}
		// No active provisional stream and no archive copy (the registry entry
		// was lost across a restart). The entry stays replayable — a higher
		// layer re-registers it; the proxy itself just reports gone.
		http.Error(w, "stream unavailable", http.StatusNotFound)
		return
	}

	liveRequest := st.live
	if liveRequest {
		admittedStream, live, admitted := s.acquireLiveStream(grant.MediaID)
		if !live {
			http.Error(w, "stream unavailable", http.StatusNotFound)
			return
		}
		if !admitted {
			http.Error(w, "stream limit reached", http.StatusTooManyRequests)
			return
		}
		st = admittedStream
		defer s.releaseLiveStream(st)
	}

	rangeReq := strings.TrimSpace(r.Header.Get("Range")) != ""
	owner := false
	if !liveRequest && !rangeReq {
		if owned, acquired := s.acquirePromotion(grant.MediaID); acquired {
			st, owner = owned, true
		}
	}
	promoted := false
	if owner {
		defer func() { s.releasePromotion(grant.MediaID, st.generation, promoted) }()
	}

	origin, err := s.openOrigin(r.Context(), st, r.Header.Get("Range"))
	if err != nil {
		// Never echo the origin URL or its error verbatim (it can carry feed
		// credentials) — OpenOriginRange already sanitised it, but keep the
		// client-facing message generic.
		http.Error(w, "origin unavailable", http.StatusBadGateway)
		return
	}
	defer origin.Body.Close()
	contentType, archiveAllowed := proxyContentType(origin.ContentType)
	contentRange := origin.ContentRange
	acceptRanges := origin.AcceptRanges
	if liveRequest {
		var allowed bool
		contentType, allowed = liveProxyContentType(origin.ContentType)
		if !allowed {
			http.Error(w, "origin unavailable", http.StatusBadGateway)
			return
		}
		origin.Body, allowed = liveProxyMediaBody(origin.Body)
		if !allowed {
			http.Error(w, "origin unavailable", http.StatusBadGateway)
			return
		}
		archiveAllowed = false
		acceptRanges = ""
		if strings.EqualFold(strings.TrimSpace(origin.AcceptRanges), "bytes") {
			acceptRanges = "bytes"
		}
		contentRange = ""
		if origin.StatusCode == http.StatusPartialContent {
			var valid bool
			contentRange, valid = canonicalLiveContentRange(origin.ContentRange)
			if !valid {
				http.Error(w, "origin unavailable", http.StatusBadGateway)
				return
			}
		}
	}
	// Exactly one full-resource request owns the archive writer. Range requests
	// and concurrent peers remain client-only, so they cannot corrupt .partial.
	var teeFile *os.File
	if !liveRequest && owner && archiveAllowed {
		teeFile, _ = s.openTee(st.teeRelative)
	}
	keepTee := false
	discardTee := func() {
		_ = teeFile.Close()
		_ = s.discardChangedPromotion(st.teeRelative)
		keepTee = true
	}
	if teeFile != nil {
		defer func() {
			if !keepTee {
				discardTee()
			}
		}()
	}

	w.Header().Set("Content-Type", contentType)
	if acceptRanges != "" {
		w.Header().Set("Accept-Ranges", acceptRanges)
	}
	if contentRange != "" {
		w.Header().Set("Content-Range", contentRange)
	}
	w.WriteHeader(origin.StatusCode)

	if teeFile == nil {
		_, _ = io.Copy(w, origin.Body)
		return
	}
	client := proxyClientWriter{Writer: w}
	written, err := io.Copy(io.MultiWriter(&client, teeFile), io.LimitReader(origin.Body, s.archiveByteLimit))
	if err != nil {
		if client.failed || r.Context().Err() != nil {
			_ = teeFile.Close()
			keepTee = true
		}
		return
	}
	if written == s.archiveByteLimit {
		remainder := bufio.NewReader(origin.Body)
		_, err := remainder.Peek(1)
		if err == nil {
			discardTee()
			_, _ = io.Copy(w, remainder)
			return
		}
		if !errors.Is(err, io.EOF) {
			if r.Context().Err() != nil {
				_ = teeFile.Close()
				keepTee = true
			}
			return
		}
	}
	if origin.StatusCode != http.StatusOK || origin.TotalSize <= 0 || written != origin.TotalSize {
		return
	}
	teeInfo, err := teeFile.Stat()
	if err != nil || !teeInfo.Mode().IsRegular() || teeInfo.Size() != origin.TotalSize {
		return
	}
	// Close the tee before fingerprinting + moving so the bytes are flushed.
	if err := closeTeeFile(teeFile); err != nil {
		return
	}
	keepTee = true
	didPromote, err := s.promote(r.Context(), grant.MediaID, st, teeInfo)
	if err != nil {
		// Promotion failed (hash/move/store error): leave the provisional intact
		// and the partial on disk so a retry can promote it. Do not surface to
		// the client — its bytes already arrived.
		return
	}
	promoted = didPromote
}

// serveArchived serves mediaID's promoted copy, with Range support, when its
// primary file is a live, non-provisional regular file beneath this service's
// archive root. Library files elsewhere belong to the direct stream endpoint,
// so anything else reports false and the caller answers "stream unavailable".
func (s *Service) serveArchived(w http.ResponseWriter, r *http.Request, mediaID store.MediaID, filter store.LibraryFilter) bool {
	file, err := s.store.PrimaryMediaFile(r.Context(), mediaID, filter)
	if err != nil || store.IsProvisionalMediaFile(file) || !file.MissingAt.IsZero() {
		return false
	}
	relative, err := s.relativeArchivePath(file.Path)
	if err != nil || s.checkArchiveRoot() != nil {
		return false
	}
	archived, err := s.archiveRoot.Open(relative)
	if err != nil {
		return false
	}
	defer archived.Close()
	info, err := archived.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	contentType, _ := proxyContentType(mime.TypeByExtension(filepath.Ext(relative)))
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", info.ModTime(), archived)
	return true
}

// proxyClientWriter distinguishes a downstream write failure from a bad copy
// of the origin response.
type proxyClientWriter struct {
	io.Writer
	failed bool
}

func (w *proxyClientWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.failed = err != nil || n != len(p)
	return n, err
}

func proxyContentType(raw string) (header string, archiveAllowed bool) {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err == nil && (mediaType == "application/octet-stream" ||
		mediaType == "application/ogg" || mediaType == "application/mp4" ||
		strings.HasPrefix(mediaType, "audio/") || strings.HasPrefix(mediaType, "video/") ||
		strings.HasPrefix(mediaType, "image/")) {
		return raw, true
	}
	return "application/octet-stream", raw == ""
}

// liveProxyContentType rejects document and playlist responses and returns a
// parameter-free canonical media type. Passing an HLS playlist through would
// put provider segment addresses in client-visible bytes and make the client,
// rather than Core, fetch the origin.
func liveProxyContentType(raw string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", false
	}
	switch mediaType {
	case "application/mpegurl", "application/vnd.apple.mpegurl", "application/x-mpegurl",
		"audio/mpegurl", "audio/vnd.apple.mpegurl", "audio/x-mpegurl",
		"video/mpegurl", "video/vnd.apple.mpegurl", "video/x-mpegurl",
		"audio/m3u", "audio/x-m3u", "audio/scpls", "audio/x-scpls",
		"application/smil", "application/smil+xml", "video/smil",
		"application/vnd.ms-asf", "video/x-ms-asf":
		return "", false
	}
	allowed := mediaType == "application/octet-stream" || mediaType == "application/ogg" ||
		mediaType == "application/mp4" || strings.HasPrefix(mediaType, "audio/") || strings.HasPrefix(mediaType, "video/")
	return mediaType, allowed
}

const livePlaylistSniffBytes = 512

type bufferedOriginBody struct {
	*bufio.Reader
	io.Closer
}

// liveProxyMediaBody rejects common playlist signatures even when an origin
// lies with an allowlisted audio/video Content-Type. The bounded prefix remains
// buffered for an accepted stream, so sniffing consumes no client-visible byte.
func liveProxyMediaBody(body io.ReadCloser) (io.ReadCloser, bool) {
	reader := bufio.NewReaderSize(body, livePlaylistSniffBytes)
	for size := 1; size <= livePlaylistSniffBytes; size++ {
		prefix, err := reader.Peek(size)
		final := errors.Is(err, io.EOF)
		if err != nil && !final && !errors.Is(err, bufio.ErrBufferFull) {
			return body, false
		}
		switch classifyLivePrefix(prefix, final) {
		case livePrefixMedia:
			return &bufferedOriginBody{Reader: reader, Closer: body}, true
		case livePrefixPlaylist:
			return body, false
		}
		if final {
			return body, false
		}
	}
	return body, false
}

type livePrefixDecision uint8

const (
	livePrefixUndecided livePrefixDecision = iota
	livePrefixMedia
	livePrefixPlaylist
)

func classifyLivePrefix(prefix []byte, final bool) livePrefixDecision {
	raw := string(prefix)
	const bom = "\ufeff"
	if len(raw) < len(bom) && strings.HasPrefix(bom, raw) {
		if final {
			return livePrefixPlaylist
		}
		return livePrefixUndecided
	}
	raw = strings.TrimPrefix(raw, bom)
	trimmed := strings.TrimLeft(raw, " \t\r\n")
	if trimmed == "" {
		if final {
			return livePrefixPlaylist
		}
		return livePrefixUndecided
	}
	for _, value := range []byte(trimmed) {
		if value == '\t' || value == '\n' || value == '\r' || value >= 0x20 && value <= 0x7e {
			continue
		}
		return livePrefixMedia
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "<") {
		// XML is a document, not live media. This includes XML declarations,
		// ASX and SMIL even when the origin lies with an audio/video MIME.
		return livePrefixPlaylist
	}
	for _, signature := range []string{"#extm3u", "[playlist]", "http://", "https://"} {
		if strings.HasPrefix(lower, signature) {
			return livePrefixPlaylist
		}
		if strings.HasPrefix(signature, lower) {
			if final {
				return livePrefixPlaylist
			}
			return livePrefixUndecided
		}
	}
	if strings.Contains(lower, "\n") || len(prefix) >= livePlaylistSniffBytes {
		// A bounded all-text line set is a relative M3U/PLS-style document.
		return livePrefixPlaylist
	}
	if final {
		// A finite body that never produced a decisive binary byte is a text
		// document, including a one-line relative M3U without a trailing newline.
		return livePrefixPlaylist
	}
	return livePrefixUndecided
}

// canonicalLiveContentRange accepts only the byte-range response shape Core
// understands and re-emits it from parsed integers. Origin-controlled spacing,
// parameters and reflected metadata never reach the client.
func canonicalLiveContentRange(raw string) (string, bool) {
	unit, value, ok := strings.Cut(strings.TrimSpace(raw), " ")
	if !ok || !strings.EqualFold(unit, "bytes") || strings.Contains(value, " ") {
		return "", false
	}
	bounds, totalText, ok := strings.Cut(value, "/")
	if !ok || totalText == "" || strings.Contains(totalText, "/") {
		return "", false
	}
	startText, endText, ok := strings.Cut(bounds, "-")
	if !ok || startText == "" || endText == "" || strings.Contains(endText, "-") {
		return "", false
	}
	start, err := strconv.ParseUint(startText, 10, 64)
	if err != nil {
		return "", false
	}
	end, err := strconv.ParseUint(endText, 10, 64)
	if err != nil || end < start {
		return "", false
	}
	canonicalTotal := "*"
	if totalText != "*" {
		total, err := strconv.ParseUint(totalText, 10, 64)
		if err != nil || total == 0 || end >= total {
			return "", false
		}
		canonicalTotal = strconv.FormatUint(total, 10)
	}
	return "bytes " + strconv.FormatUint(start, 10) + "-" + strconv.FormatUint(end, 10) + "/" + canonicalTotal, true
}

// promote checks the completed tee for an existing content identity before moving it.
// A duplicate leaves the provisional stream replayable. Otherwise the archive
// keeps the stream's Media ID and records its sampled fingerprint.
func (s *Service) promote(ctx context.Context, mediaID store.MediaID, st *stream, expected os.FileInfo) (bool, error) {
	if err := s.checkArchiveRoot(); err != nil {
		return false, err
	}
	promoted, err := s.openCompletedRegular(st.teeRelative, expected)
	if err != nil {
		return false, err
	}
	defer promoted.Close()
	legacyFingerprint, err := hashOpenFile(promoted)
	if err != nil {
		return false, err
	}
	sample, err := store.SampleMediaFileContentAt(ctx, promoted, expected.Size())
	if err != nil {
		return false, err
	}
	if err := s.validatePublication(st.teeRelative, expected, promoted); err != nil {
		return false, err
	}
	_, duplicate, err := s.store.LiveMediaFileExistsByFingerprint(ctx, sample, legacyFingerprint)
	if err != nil || duplicate {
		return false, err
	}
	if err := s.checkArchiveRoot(); err != nil {
		return false, err
	}
	if err := s.archiveRoot.MkdirAll(filepath.Dir(st.archiveRelative), 0o700); err != nil {
		return false, err
	}
	if err := s.checkRegularIdentity(st.teeRelative, expected); err != nil {
		return false, err
	}
	if err := s.archiveRoot.Rename(st.teeRelative, st.archiveRelative); err != nil {
		return false, err
	}
	if err := s.checkArchiveRoot(); err != nil {
		return false, errors.Join(err, s.rollbackPromotion(st, expected))
	}
	if err := s.checkRegularIdentity(st.archiveRelative, expected); err != nil {
		_ = s.discardChangedPromotion(st.archiveRelative)
		return false, err
	}
	if s.beforeCAS != nil {
		s.beforeCAS()
	}
	updated, err := s.store.PromoteProvisionalMediaGeneration(ctx, mediaID, st.teePath, sample, legacyFingerprint, st.archivePath)
	var duplicatePromotion *store.ProvisionalPromotionDuplicateError
	if errors.As(err, &duplicatePromotion) {
		if duplicatePromotion.KeepArchive {
			return false, nil
		}
		return false, s.rollbackPromotion(st, expected)
	}
	if err != nil {
		return false, errors.Join(err, s.rollbackPromotion(st, expected))
	}
	if !updated {
		return false, errors.Join(store.ErrProvisionalRegistrationConflict, s.rollbackPromotion(st, expected))
	}
	if s.afterCAS != nil {
		s.afterCAS()
	}
	if err := s.validatePublication(st.archiveRelative, expected, promoted); err != nil {
		compensated, compensationErr := s.store.CompensateProvisionalMediaPromotion(
			context.WithoutCancel(ctx), mediaID, sample, st.archivePath, st.teePath,
		)
		if compensationErr != nil {
			return false, errors.Join(err, compensationErr)
		}
		if !compensated {
			return false, errors.Join(err, store.ErrProvisionalRegistrationConflict)
		}
		if rootErr := s.checkArchiveRoot(); rootErr != nil {
			closeErr := promoted.Close()
			return false, errors.Join(err, rootErr, closeErr, s.discardChangedPromotion(st.archiveRelative))
		}
		return false, errors.Join(err, s.rollbackPromotion(st, expected))
	}
	return true, nil
}

func (s *Service) openOrigin(ctx context.Context, st *stream, rangeHeader string) (scrape.OriginResponse, error) {
	if len(st.originHeaders) != 0 {
		opener, ok := s.origin.(OriginHeadersOpener)
		if !ok {
			return scrape.OriginResponse{}, errors.New("live origin headers unavailable")
		}
		return opener.OpenOriginRangeHeaders(ctx, st.originURL, rangeHeader, st.originHeaders.Clone())
	}
	if st.authHeader != "" {
		opener, ok := s.origin.(OriginAuthOpener)
		if !ok {
			return scrape.OriginResponse{}, errors.New("authenticated origin opener unavailable")
		}
		return opener.OpenOriginRangeAuth(ctx, st.originURL, rangeHeader, st.authHeader)
	}
	return s.origin.OpenOriginRange(ctx, st.originURL, rangeHeader)
}

func (s *Service) validatePublication(relative string, expected os.FileInfo, promoted *os.File) error {
	if err := s.checkArchiveRoot(); err != nil {
		return err
	}
	fileInfo, err := promoted.Stat()
	if err != nil || !fileInfo.Mode().IsRegular() || !os.SameFile(expected, fileInfo) ||
		fileInfo.Size() != expected.Size() || !fileInfo.ModTime().Equal(expected.ModTime()) {
		return errors.New("archive file no longer matches the completed tee")
	}
	return s.checkRegularIdentity(relative, fileInfo)
}

func (s *Service) openCompletedRegular(relative string, expected os.FileInfo) (*os.File, error) {
	if err := s.checkRegularIdentity(relative, expected); err != nil {
		return nil, err
	}
	file, err := s.archiveRoot.Open(relative)
	if err != nil {
		return nil, err
	}
	if err := s.validatePublication(relative, expected, file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (s *Service) checkRegularIdentity(relative string, expected os.FileInfo) error {
	info, err := s.archiveRoot.Lstat(relative)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(expected, info) {
		return errors.New("promoted archive identity changed")
	}
	return nil
}

func (s *Service) rollbackPromotion(st *stream, expected os.FileInfo) error {
	if err := s.checkArchiveRoot(); err != nil {
		return errors.Join(err, s.discardChangedPromotion(st.archiveRelative))
	}
	if err := s.checkRegularIdentity(st.archiveRelative, expected); err != nil {
		return errors.Join(err, s.discardChangedPromotion(st.archiveRelative))
	}
	return s.archiveRoot.Rename(st.archiveRelative, st.teeRelative)
}

func (s *Service) discardChangedPromotion(relative string) error {
	err := s.archiveRoot.Remove(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func hashOpenFile(file *os.File) (string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// openTee replaces an abandoned partial and then exclusively creates the sole
// full-response tee target. Root confinement prevents ancestor symlink escape;
// O_EXCL prevents a final-component symlink insertion race after removal.
func (s *Service) openTee(relative string) (*os.File, error) {
	if err := s.checkArchiveRoot(); err != nil {
		return nil, err
	}
	if err := s.archiveRoot.MkdirAll(filepath.Dir(relative), 0o700); err != nil {
		return nil, err
	}
	if err := s.archiveRoot.Remove(relative); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return s.archiveRoot.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}
