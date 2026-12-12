package playback

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

const (
	PrecomputeJobKind        store.JobKind = "playback.precompute"
	PrecomputeEvictJobKind   store.JobKind = "playback.precompute.evict"
	precomputeEvictDedupeKey               = "playback-precompute-evict"
	// PrecomputeDropWatchedJobKind drops one watched Media's renditions
	// (CORE-4029); its dedupe key is per Media.
	PrecomputeDropWatchedJobKind      store.JobKind = "playback.precompute.drop-watched"
	precomputeDropWatchedDedupePrefix               = "playback-precompute-drop-watched:"
	maxPrecomputeInitBytes                          = 16 << 20
	maxPrecomputeCiphertextInitBytes                = maxPrecomputeInitBytes + (1 << 20)
)

var (
	ErrPrecomputeAdmission     = errors.New("precompute disk budget is fully reserved")
	ErrPrecomputeInputChanged  = errors.New("precompute input generation changed")
	ErrPrecomputeIncomplete    = errors.New("precompute artifact is incomplete")
	ErrPrecomputeCodecMismatch = errors.New("precompute artifact codec does not match its metadata")
)

type PrecomputeRequest struct {
	MediaID            store.MediaID
	ContentFingerprint string
	RenditionID        store.PlaybackRenditionID
	RungID             string
	Codec              string
	Height             int
	Bandwidth          int
	SourcePath         string
	Path               string
	Priority           int
	// LibraryID and Encrypted mark a request for an Unsealed Encrypted
	// Library (CORE-1963). Its job payload carries neither ContentFingerprint
	// nor SourcePath: the claimed handler reads both from the Library's own DB,
	// so the Media-to-content join never reaches the shared job table.
	LibraryID store.LibraryID
	Encrypted bool
}

type PrecomputeSourceRule struct {
	LibraryID store.LibraryID
	Requests  []PrecomputeRequest
}

type PrecomputePayload struct {
	MediaID            store.MediaID             `json:"mediaID"`
	ContentFingerprint string                    `json:"contentFingerprint"`
	RenditionID        store.PlaybackRenditionID `json:"renditionID"`
	RungID             string                    `json:"rungID"`
	Codec              string                    `json:"codec"`
	Height             int                       `json:"height"`
	Bandwidth          int                       `json:"bandwidth"`
	SourcePath         string                    `json:"sourcePath"`
	Path               string                    `json:"path"`
	LibraryID          store.LibraryID           `json:"libraryID,omitempty"`
	Encrypted          bool                      `json:"encrypted,omitempty"`
}

type PrecomputeEvictPayload struct {
	CacheRoot string `json:"cacheRoot"`
	MaxBytes  int64  `json:"maxBytes"`
}

type PrecomputeSpec struct {
	MediaID            store.MediaID
	ContentFingerprint string
	RenditionID        store.PlaybackRenditionID
	RungID             string
	Codec              string
	Height             int
	Bandwidth          int
	SourcePath         string
	OutputDir          string
	SourceVideo        VideoSignal
}

type PrecomputeGenerator interface {
	PrecomputeHLS(context.Context, PrecomputeSpec) error
}

type PrecomputeJobHandler struct {
	Store     *store.Store
	Generator PrecomputeGenerator
	Admission *PrecomputeResourceGovernor
	Now       func() time.Time
	// Encrypted generates and reads renditions for Unsealed Encrypted
	// Libraries through the shared encrypted-derivative helper (ADR-0235).
	// Sealed reports whether a Library is Sealed. With either nil, every
	// encrypted job is refused.
	Encrypted EncryptedPrecomputeGenerator
	Sealed    func(store.LibraryID) bool
}

// PrecomputeResourceGovernor reserves estimated output bytes before a
// generator starts. Ready bytes and concurrent reservations share one
// mutex-linearized budget, so no pair of workers can both admit against the
// same apparent free space.
type PrecomputeResourceGovernor struct {
	mu       sync.Mutex
	budget   int64
	reserved int64
	// libraryReserved is the reservation total per Library, for the
	// per-Library budgets of ReserveForLibrary (CORE-3526).
	libraryReserved map[store.LibraryID]int64
}

type PrecomputeReservation struct {
	governor  *PrecomputeResourceGovernor
	bytes     int64
	libraryID store.LibraryID
	release   sync.Once
}

func NewPrecomputeResourceGovernor(budget int64) *PrecomputeResourceGovernor {
	return &PrecomputeResourceGovernor{budget: budget}
}

func (g *PrecomputeResourceGovernor) Reserve(estimateBytes int64, readyBytes func() (int64, error)) (*PrecomputeReservation, error) {
	if g == nil || estimateBytes <= 0 || readyBytes == nil {
		return nil, ErrPrecomputeAdmission
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reserveLocked(estimateBytes, readyBytes)
}

func (g *PrecomputeResourceGovernor) reserveLocked(estimateBytes int64, readyBytes func() (int64, error)) (*PrecomputeReservation, error) {
	if g.budget <= 0 {
		return nil, ErrPrecomputeAdmission
	}
	ready, err := readyBytes()
	if err != nil {
		return nil, err
	}
	if ready < 0 {
		return nil, errors.New("precompute ready bytes must be non-negative")
	}
	if ready > g.budget-g.reserved || estimateBytes > g.budget-g.reserved-ready {
		return nil, ErrPrecomputeAdmission
	}
	g.reserved += estimateBytes
	return &PrecomputeReservation{governor: g, bytes: estimateBytes}, nil
}

// ReserveForLibrary admits estimateBytes like Reserve and also holds the
// Library to its own budget (CORE-3526): libraryBudget is the Library's cap in
// bytes, nil to inherit the global budget alone, and 0 to refuse every
// admission. libraryReadyBytes reports the Library's ready bytes. The global
// budget stays the hard ceiling, so a Library at its budget never takes space
// another Library's budget still has, and no Library budget can exceed it.
func (g *PrecomputeResourceGovernor) ReserveForLibrary(libraryID store.LibraryID, libraryBudget *int64, estimateBytes int64, readyBytes, libraryReadyBytes func() (int64, error)) (*PrecomputeReservation, error) {
	if g == nil || estimateBytes <= 0 || readyBytes == nil || libraryReadyBytes == nil {
		return nil, ErrPrecomputeAdmission
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if libraryBudget != nil {
		ready, err := libraryReadyBytes()
		if err != nil {
			return nil, err
		}
		if *libraryBudget <= 0 || ready < 0 || ready > *libraryBudget-g.libraryReserved[libraryID] ||
			estimateBytes > *libraryBudget-g.libraryReserved[libraryID]-ready {
			return nil, ErrPrecomputeAdmission
		}
	}
	reservation, err := g.reserveLocked(estimateBytes, readyBytes)
	if err != nil {
		return nil, err
	}
	if g.libraryReserved == nil {
		g.libraryReserved = map[store.LibraryID]int64{}
	}
	g.libraryReserved[libraryID] += estimateBytes
	reservation.libraryID = libraryID
	return reservation, nil
}

func (r *PrecomputeReservation) Release() {
	if r == nil || r.governor == nil {
		return
	}
	r.release.Do(func() {
		r.governor.mu.Lock()
		r.governor.reserved -= r.bytes
		if r.libraryID != "" {
			if left := r.governor.libraryReserved[r.libraryID] - r.bytes; left > 0 {
				r.governor.libraryReserved[r.libraryID] = left
			} else {
				delete(r.governor.libraryReserved, r.libraryID)
			}
		}
		r.governor.mu.Unlock()
	})
}

// SetBudget replaces the admission budget, for the adaptive budget that
// follows free disk on the cache volume (CORE-4029). Reservations already
// admitted keep running; only new admissions see the new budget.
func (g *PrecomputeResourceGovernor) SetBudget(budget int64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.budget = max(budget, 0)
	g.mu.Unlock()
}

// Budget is the current admission budget.
func (g *PrecomputeResourceGovernor) Budget() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.budget
}

func (g *PrecomputeResourceGovernor) reservedBytes() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reserved
}

// PrecomputeEvictJobHandler runs the cache's self-cleaning pass
// (CleanPrecomputeCache) for each eviction job. Budget, when set, supplies the
// effective budget at run time in place of the payload's, so the adaptive
// budget applies to scheduled jobs queued before free disk changed; it runs
// first so the pass sees the budget it publishes. Stats keeps the result.
type PrecomputeEvictJobHandler struct {
	Store  *store.Store
	Now    func() time.Time
	Budget func(context.Context) int64
	Policy PrecomputeCleanupPolicy
	Stats  *PrecomputeCacheStats
	Logger *slog.Logger
}

func RequestPrecomputeRendition(ctx context.Context, st *store.Store, req PrecomputeRequest, now time.Time) (store.Job, error) {
	if st == nil {
		return store.Job{}, errors.New("store is required")
	}
	req, err := hydratePrecomputeRequest(ctx, st, req)
	if err != nil {
		return store.Job{}, err
	}
	if err := validatePrecomputeRequest(req); err != nil {
		return store.Job{}, err
	}
	now = normalizePrecomputeTime(now)
	payload, err := json.Marshal(req.payload())
	if err != nil {
		return store.Job{}, err
	}
	return st.EnqueueJob(ctx, store.Job{
		Kind:      PrecomputeJobKind,
		Class:     store.JobClassBackground,
		Priority:  req.Priority,
		DedupeKey: precomputeDedupeKey(req.RenditionID),
		Payload:   payload,
		CreatedAt: now,
		RunAfter:  now,
	})
}

// PrecomputeMediaRenditions is the explicit generation-setup entry point
// ADR-0057 §2 requires: an operator, Schedule, Source/Collection rule, event,
// or display setup names a Media and the server enqueues one precompute job per
// honest ladder rung the source can back (ADR-0010 §8 — never upscaled). It is
// the shared substrate behind every explicit trigger (the Console mutation, a
// Schedule's BuildJobs, a Source rule) so generation stays uniform and never
// fires on popularity (ADR-0057 §2: no automatic popularity generation in v1).
//
// renditionTarget names the cached codec to precompute (the H.264 baseline the
// HLS ladder transcodes to). cacheRoot is the disposable cache directory each
// rendition's bytes live under (ADR-0057 §3 — server-derived, rebuildable, not
// a Library Version); each rung gets a deterministic sub-path keyed by Media,
// fingerprint, and rung so a regenerate reuses the same cache identity. The
// returned jobs are the enqueued precompute jobs (one per rung). The claimed
// handler installs Generating only after admission, so a deduped re-trigger can
// never invalidate the generation already doing the work.
func PrecomputeMediaRenditions(ctx context.Context, st *store.Store, mediaID store.MediaID, renditionTarget, cacheRoot string, now time.Time) ([]store.Job, error) {
	return precomputeMediaRenditions(ctx, st, mediaID, renditionTarget, cacheRoot, now, nil)
}

// PrecomputeMediaRenditionsAllowingEncrypted is PrecomputeMediaRenditions for
// a server that can generate renditions for Unsealed Encrypted Libraries
// through the shared encrypted-derivative helper (CORE-1963). sealed reports
// whether a Library is Sealed; a Sealed Library, or a nil predicate, enqueues
// nothing.
func PrecomputeMediaRenditionsAllowingEncrypted(ctx context.Context, st *store.Store, mediaID store.MediaID, renditionTarget, cacheRoot string, now time.Time, sealed func(store.LibraryID) bool) ([]store.Job, error) {
	return precomputeMediaRenditions(ctx, st, mediaID, renditionTarget, cacheRoot, now, sealed)
}

func precomputeMediaRenditions(ctx context.Context, st *store.Store, mediaID store.MediaID, renditionTarget, cacheRoot string, now time.Time, sealed func(store.LibraryID) bool) ([]store.Job, error) {
	_, requests, err := precomputeMediaRequests(ctx, st, mediaID, renditionTarget, cacheRoot, sealed)
	if err != nil {
		return nil, err
	}
	now = normalizePrecomputeTime(now)
	out := make([]store.Job, 0, len(requests))
	for _, req := range requests {
		job, err := RequestPrecomputeRendition(ctx, st, req, now)
		if err != nil {
			return out, err
		}
		out = append(out, job)
	}
	return out, nil
}

// precomputeIneligible is the refusal for a Media whose source cannot back a
// precomputed rendition at all (an image, no source file, a source the full
// transcode refuses). A Library-wide trigger skips such a Media instead of
// abandoning the rest of the Library.
type precomputeIneligible string

func (e precomputeIneligible) Error() string { return string(e) }

// precomputeMediaRequests builds one request per honest ladder rung the
// Media's source can back. It returns no requests for an Encrypted Library the
// caller cannot generate on (see precomputeMediaRenditions).
func precomputeMediaRequests(ctx context.Context, st *store.Store, mediaID store.MediaID, renditionTarget, cacheRoot string, sealed func(store.LibraryID) bool) (store.Media, []PrecomputeRequest, error) {
	if st == nil {
		return store.Media{}, nil, errors.New("store is required")
	}
	if mediaID == "" {
		return store.Media{}, nil, errors.New("media ID is required")
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return store.Media{}, nil, errors.New("cache root is required")
	}
	if strings.TrimSpace(renditionTarget) == "" {
		renditionTarget = "h264"
	}
	media, err := st.Media(ctx, mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return store.Media{}, nil, err
	}
	if media.Class == store.MediaClassImage {
		return media, nil, precomputeIneligible("image media cannot be precomputed")
	}
	// Encrypted Libraries fail closed unless the caller can generate on the
	// encrypted plane (sealed != nil) and the Library is Unsealed: a public
	// precomputed HLS rendition is a plaintext derivative in the shared cache.
	encrypted, err := st.LibraryEncrypted(ctx, media.LibraryID)
	if err != nil {
		return media, nil, err
	}
	if encrypted && (sealed == nil || sealed(media.LibraryID)) {
		return media, nil, nil
	}
	files, err := st.MediaFilesForMedia(ctx, mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return media, nil, err
	}
	if len(files) == 0 {
		return media, nil, precomputeIneligible("media has no source files")
	}
	source := files[0]
	streams, err := st.MediaFileStreams(ctx, source.ContentFingerprint)
	if err != nil {
		return media, nil, err
	}
	sourceVideo := VideoSignalFromStreams(streams)
	if reason := sourceVideo.FullTranscodeRefusal(); reason != "" {
		return media, nil, precomputeIneligible(reason)
	}
	rungs := rungsFor(media.VideoWidth, media.VideoHeight)
	out := make([]PrecomputeRequest, 0, len(rungs))
	for _, rung := range rungs {
		renditionID := PrecomputeRenditionID(mediaID, source.ContentFingerprint, rung.ID)
		req := PrecomputeRequest{
			MediaID:            mediaID,
			ContentFingerprint: source.ContentFingerprint,
			RenditionID:        renditionID,
			RungID:             rung.ID,
			Codec:              renditionTarget,
			Height:             rung.Height,
			Bandwidth:          rung.Bandwidth,
			SourcePath:         source.Path,
			Path:               filepath.Join(cacheRoot, string(renditionID)),
		}
		if encrypted {
			req = encryptedPrecomputeRequest(req, media.LibraryID, cacheRoot)
		}
		// A height-unknown source yields the single "source" rung with Height 0;
		// the precompute request requires a positive height, so stamp the source
		// height (still never upscaled — it IS the source) before validating.
		if req.Height <= 0 {
			req.Height = media.VideoHeight
		}
		if req.Height <= 0 {
			// No probed dimensions at all: cannot honestly size a rendition, so
			// skip rather than invent one (ADR-0010 §8: honest to the source).
			continue
		}
		out = append(out, req)
	}
	return media, out, nil
}

// PrecomputeRenditionID derives the stable cache identity for one (Media,
// fingerprint, rung) precomputed rendition. It is deterministic so an explicit
// re-trigger reuses the same cache object (regenerate, not duplicate) and so
// the eviction/serving paths can address it.
const precomputeRecipeVersion = "v2"

func PrecomputeRenditionID(mediaID store.MediaID, fingerprint, rungID string) store.PlaybackRenditionID {
	cleanFingerprint := strings.ReplaceAll(fingerprint, ":", "-")
	return store.PlaybackRenditionID(fmt.Sprintf("precompute:%s:%s:%s:%s", mediaID, precomputeRecipeVersion, cleanFingerprint, rungID))
}

// PurgePrecomputedRenditionsForMedia removes every precomputed HLS rendition
// directory belonging to one Media — across all its fingerprints and rungs —
// under the disk cache root, matching on the shared precompute:<mediaID>: prefix
// PrecomputeRenditionID mints (the on-disk directory name). It is the reconcile
// hook for the Encrypted-Library crash-recovery sweep (ADR-0045 §reconcile,
// ENCPRIV-10d): precompute is fail-closed for an Encrypted Library, so any
// rendition dir found for its media is a crash-stranded plaintext HLS leak. An
// empty cache root (no cache configured) is a no-op; missing entries are fine.
// Hard delete is correct — the segments are losslessly regenerable from the
// sealed original, so invariant #6 recoverability does not attach to leaked
// plaintext, which invariant #5 forbids at rest.
func PurgePrecomputedRenditionsForMedia(cacheRoot string, mediaID store.MediaID) error {
	if strings.TrimSpace(cacheRoot) == "" || mediaID == "" {
		return nil
	}
	prefix := fmt.Sprintf("precompute:%s:", mediaID)
	entries, err := os.ReadDir(cacheRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var joined error
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(cacheRoot, entry.Name())); err != nil {
			joined = errors.Join(joined, err)
		}
	}
	publishedMediaDir := filepath.Join(cacheRoot, ".precompute-published", fmt.Sprintf("%x", []byte(mediaID)))
	if err := os.RemoveAll(publishedMediaDir); err != nil {
		joined = errors.Join(joined, err)
	}
	return joined
}

// SweepPrecomputeResidue runs before job workers resume. Every staging entry
// belongs to a process that can no longer be running, while immutable published
// generation directories survive only when a ready catalog row references
// them. This bounds both pre-publish and rename-before-CAS crash residue. Rows
// still generating from a run this process does not own are failed first
// (CORE-2054); the returned count covers removed filesystem entries only.
func SweepPrecomputeResidue(ctx context.Context, st *store.Store, cacheRoot string) (int, error) {
	if st == nil {
		return 0, errors.New("store is required")
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return 0, errors.New("cache root is required")
	}
	if _, err := st.FailStalePlaybackRenditionGenerations(ctx, time.Now().UTC()); err != nil {
		return 0, err
	}
	removed := 0
	stagingRoot := filepath.Join(cacheRoot, ".precompute-staging")
	entries, err := os.ReadDir(stagingRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(stagingRoot, entry.Name())); err != nil {
			return removed, err
		}
		removed++
	}

	paths, err := st.ReadyPlaybackRenditionPaths(ctx)
	if err != nil {
		return removed, err
	}
	referenced := make(map[string]bool, len(paths))
	for _, path := range paths {
		referenced[filepath.Clean(path)] = true
	}
	publishedRoot := filepath.Join(cacheRoot, ".precompute-published")
	mediaDirs, err := os.ReadDir(publishedRoot)
	if errors.Is(err, os.ErrNotExist) {
		return removed, nil
	}
	if err != nil {
		return removed, err
	}
	for _, mediaDir := range mediaDirs {
		mediaPath := filepath.Join(publishedRoot, mediaDir.Name())
		generations, readErr := os.ReadDir(mediaPath)
		if readErr != nil {
			return removed, readErr
		}
		for _, generation := range generations {
			path := filepath.Join(mediaPath, generation.Name())
			if referenced[filepath.Clean(path)] {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				return removed, err
			}
			removed++
		}
		remaining, readErr := os.ReadDir(mediaPath)
		if readErr == nil && len(remaining) == 0 {
			_ = os.Remove(mediaPath)
		}
	}
	return removed, nil
}

func PrecomputeScheduleID(libraryID store.LibraryID) store.ScheduleID {
	return store.ScheduleID("playback-precompute:" + string(libraryID))
}

func (r PrecomputeSourceRule) ScheduleID() store.ScheduleID {
	return PrecomputeScheduleID(r.LibraryID)
}

func (r PrecomputeSourceRule) BuildJobs(now time.Time) ([]store.Job, error) {
	if r.LibraryID == "" {
		return nil, errors.New("library ID is required")
	}
	return PrecomputeScheduleJobs(now, r.Requests)
}

func PrecomputeScheduleJobs(now time.Time, requests []PrecomputeRequest) ([]store.Job, error) {
	now = normalizePrecomputeTime(now)
	out := make([]store.Job, 0, len(requests))
	for _, req := range requests {
		if err := validatePrecomputeRequest(req); err != nil {
			return nil, err
		}
		payload, err := json.Marshal(req.payload())
		if err != nil {
			return nil, err
		}
		out = append(out, store.Job{
			Kind:      PrecomputeJobKind,
			Class:     store.JobClassBackground,
			Priority:  req.Priority,
			DedupeKey: precomputeDedupeKey(req.RenditionID),
			Payload:   payload,
			CreatedAt: now,
			RunAfter:  now,
		})
	}
	return out, nil
}

func RequestPrecomputeEviction(ctx context.Context, st *store.Store, cacheRoot string, maxBytes int64, now time.Time) (store.Job, error) {
	if st == nil {
		return store.Job{}, errors.New("store is required")
	}
	payload, err := precomputeEvictPayload(cacheRoot, maxBytes)
	if err != nil {
		return store.Job{}, err
	}
	now = normalizePrecomputeTime(now)
	return st.EnqueueJob(ctx, store.Job{
		Kind:      PrecomputeEvictJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: precomputeEvictDedupeKey,
		Payload:   payload,
		CreatedAt: now,
		RunAfter:  now,
	})
}

// PrecomputeDropWatchedPayload names the Media whose renditions to drop.
type PrecomputeDropWatchedPayload struct {
	CacheRoot string        `json:"cache_root"`
	MediaID   store.MediaID `json:"media_id"`
}

// RequestPrecomputeDropWatched queues the drop of a Media's renditions after
// it turned watched, delayed so the finishing play winds down first. Queuing
// it twice for one Media keeps one job.
func RequestPrecomputeDropWatched(ctx context.Context, st *store.Store, cacheRoot string, mediaID store.MediaID, now time.Time) (store.Job, error) {
	if st == nil {
		return store.Job{}, errors.New("store is required")
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return store.Job{}, errors.New("cache root is required")
	}
	if mediaID == "" {
		return store.Job{}, errors.New("media ID is required")
	}
	payload, err := json.Marshal(PrecomputeDropWatchedPayload{CacheRoot: cacheRoot, MediaID: mediaID})
	if err != nil {
		return store.Job{}, err
	}
	now = normalizePrecomputeTime(now)
	return st.EnqueueJob(ctx, store.Job{
		Kind:      PrecomputeDropWatchedJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: precomputeDropWatchedDedupePrefix + string(mediaID),
		Payload:   payload,
		CreatedAt: now,
		RunAfter:  now.Add(DefaultPrecomputeWatchedDelay),
	})
}

func PrecomputeEvictScheduleJob(cacheRoot string, maxBytes int64) func(time.Time) ([]store.Job, error) {
	return func(now time.Time) ([]store.Job, error) {
		payload, err := precomputeEvictPayload(cacheRoot, maxBytes)
		if err != nil {
			return nil, err
		}
		now = normalizePrecomputeTime(now)
		return []store.Job{{
			Kind:      PrecomputeEvictJobKind,
			Class:     store.JobClassBackground,
			DedupeKey: precomputeEvictDedupeKey,
			Payload:   payload,
			CreatedAt: now,
			RunAfter:  now,
		}}, nil
	}
}

func (h PrecomputeJobHandler) Handle(ctx context.Context, job store.Job) error {
	if h.Store == nil {
		return errors.New("store is required")
	}
	if h.Generator == nil {
		return errors.New("precompute generator is required")
	}
	if h.Admission == nil {
		return errors.New("precompute admission governor is required")
	}
	var payload PrecomputePayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return fmt.Errorf("precompute payload: %w", err)
	}
	req := payload.request()
	if err := validatePrecomputeRequest(req); err != nil {
		return err
	}
	if job.ID == "" || strings.TrimSpace(job.LeaseOwner) == "" {
		return errors.New("precompute requires its owning job lease")
	}
	media, err := h.Store.Media(ctx, req.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return err
	}
	encrypted, err := h.Store.LibraryEncrypted(ctx, media.LibraryID)
	if err != nil {
		return err
	}
	if encrypted || req.Encrypted {
		run, hydrated, err := h.encryptedRun(ctx, req, media, encrypted)
		if err != nil {
			return err
		}
		return h.generate(ctx, job, hydrated, media, run)
	}
	return h.generate(ctx, job, req, media, precomputeRun{
		paths: precomputeGenerationPaths,
		generate: func(ctx context.Context, spec PrecomputeSpec, _ int64) error {
			return h.Generator.PrecomputeHLS(ctx, spec)
		},
		verify: verifyPrecomputeArtifactCodec,
	})
}

// precomputeRun is what differs between a public and an encrypted precompute:
// where the generation stages and publishes, how it is generated and verified,
// and (encrypted only) the revocation check that stops it once the Library is
// Sealed or the job is cancelled.
type precomputeRun struct {
	paths    func(req PrecomputeRequest, job store.Job, generation int64) (staging, published string)
	generate func(ctx context.Context, spec PrecomputeSpec, estimateBytes int64) error
	verify   func(root, rungID, expectedCodec string) error
	revoked  func(ctx context.Context) error
}

func (r precomputeRun) check(ctx context.Context) error {
	if r.revoked == nil {
		return nil
	}
	return r.revoked(ctx)
}

func (h PrecomputeJobHandler) generate(ctx context.Context, job store.Job, req PrecomputeRequest, media store.Media, run precomputeRun) error {
	estimateBytes, err := precomputeEstimateBytes(media.DurationSeconds, req.Bandwidth)
	if err != nil {
		return err
	}
	budgets, err := h.Store.PlaybackCacheLibraryBudgets(ctx)
	if err != nil {
		return err
	}
	var libraryBudget *int64
	if budget, ok := budgets[media.LibraryID]; ok {
		libraryBudget = &budget
	}
	reservation, err := h.Admission.ReserveForLibrary(media.LibraryID, libraryBudget, estimateBytes, func() (int64, error) {
		health, err := h.Store.PlaybackRenditionCacheHealth(ctx)
		return health.ReadyBytes, err
	}, func() (int64, error) {
		return h.Store.PlaybackRenditionReadyBytesForLibrary(ctx, media.LibraryID)
	})
	if err != nil {
		return err
	}
	defer reservation.Release()

	var previousReady *store.PlaybackRendition
	previous, previousErr := h.Store.PlaybackRendition(ctx, req.RenditionID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if previousErr == nil && previous.Status == store.PlaybackRenditionReady {
		previousReady = &previous
	} else if previousErr != nil && !errors.Is(previousErr, store.ErrPlaybackRenditionNotFound) {
		return previousErr
	}
	started := h.now()
	generation, previousPath, err := h.Store.StartPlaybackRenditionGeneration(
		ctx, req.playbackRendition(store.PlaybackRenditionGenerating, 0, started), job.ID, job.LeaseOwner,
	)
	if err != nil {
		return err
	}
	failGeneration := func(restorePrevious bool) {
		if restorePrevious && previousReady != nil && previousReady.MediaID == req.MediaID && previousReady.ContentFingerprint == req.ContentFingerprint {
			cleanupCtx := context.WithoutCancel(ctx)
			if err := h.Store.RestorePlaybackRenditionGeneration(cleanupCtx, *previousReady, req.SourcePath, generation, job.ID, job.LeaseOwner, func() error {
				return run.check(cleanupCtx)
			}, h.now()); err == nil {
				return
			}
		}
		_ = h.Store.FailPlaybackRenditionGeneration(context.WithoutCancel(ctx), req.RenditionID, generation, h.now())
	}

	// A composed rendition's picture never comes from the source, so the
	// source-video gate (refusals, tone-map) does not apply to it.
	var sourceVideo VideoSignal
	if req.RungID != ComposedRungID {
		sourceVideo, err = precomputeSourceVideo(ctx, h.Store, req.ContentFingerprint)
		if err != nil {
			failGeneration(false)
			return err
		}
	}
	if err := verifyPrecomputeInput(ctx, h.Store, req); err != nil {
		failGeneration(false)
		return err
	}
	stagingPath, publishedPath := run.paths(req, job, generation)
	published := false
	defer func() {
		_ = os.RemoveAll(stagingPath)
		if !published {
			_ = os.RemoveAll(publishedPath)
		}
	}()
	if err := os.MkdirAll(filepath.Dir(stagingPath), 0o700); err != nil {
		failGeneration(false)
		return err
	}

	spec := req.spec()
	spec.OutputDir = stagingPath
	spec.SourceVideo = sourceVideo
	if err := run.generate(ctx, spec, estimateBytes); err != nil {
		failGeneration(false)
		return err
	}
	if err := run.check(ctx); err != nil {
		failGeneration(false)
		return err
	}
	if err := run.verify(stagingPath, req.RungID, req.Codec); err != nil {
		failGeneration(true)
		return err
	}
	if err := verifyPrecomputeInput(ctx, h.Store, req); err != nil {
		failGeneration(false)
		return err
	}
	sizeBytes, err := dirSize(stagingPath)
	if err != nil {
		failGeneration(false)
		return err
	}
	if sizeBytes > estimateBytes {
		failGeneration(false)
		return fmt.Errorf("precompute artifact exceeds reserved bytes: %d > %d", sizeBytes, estimateBytes)
	}
	if err := os.MkdirAll(filepath.Dir(publishedPath), 0o700); err != nil {
		failGeneration(false)
		return err
	}
	if err := run.check(ctx); err != nil {
		failGeneration(false)
		return err
	}
	if err := os.Rename(stagingPath, publishedPath); err != nil {
		failGeneration(false)
		return err
	}
	ready := req.playbackRendition(store.PlaybackRenditionReady, sizeBytes, h.now())
	ready.Path = publishedPath
	ready.CreatedAt = time.UnixMilli(generation).UTC()
	if err := h.Store.PublishPlaybackRenditionGeneration(ctx, ready, req.SourcePath, generation, job.ID, job.LeaseOwner); err != nil {
		failGeneration(false)
		if errors.Is(err, store.ErrPlaybackRenditionInputStale) {
			return ErrPrecomputeInputChanged
		}
		return err
	}
	published = true
	cacheRoot := filepath.Dir(req.Path)
	if relative, ok := precomputeCacheRelativePath(cacheRoot, previousPath); ok && previousPath != publishedPath {
		if root, err := os.OpenRoot(cacheRoot); err == nil {
			_ = removeRootedEntry(root, relative)
			_ = root.Close()
		}
	}
	return nil
}

func (h PrecomputeJobHandler) now() time.Time {
	if h.Now != nil {
		if now := h.Now(); !now.IsZero() {
			return now.UTC()
		}
	}
	return time.Now().UTC()
}

func precomputeEstimateBytes(durationSeconds, bandwidth int) (int64, error) {
	if durationSeconds <= 0 {
		return 0, errors.New("precompute requires a known source duration for bounded admission")
	}
	if bandwidth <= 0 {
		return 0, errors.New("precompute bandwidth must be positive")
	}
	// Reserve the requested video rate plus 256 Kbit/s for audio/container
	// overhead, then add ten percent and one MiB for playlists/init fragments.
	if int64(bandwidth) > math.MaxInt64-256_000 {
		return 0, errors.New("precompute reservation size overflows")
	}
	bitsPerSecond := int64(bandwidth) + 256_000
	if int64(durationSeconds) > math.MaxInt64/bitsPerSecond {
		return 0, errors.New("precompute reservation size overflows")
	}
	bytes := bitsPerSecond * int64(durationSeconds) / 8
	if bytes > (math.MaxInt64-1_048_576)/11*10 {
		return 0, errors.New("precompute reservation size overflows")
	}
	return bytes + bytes/10 + 1_048_576, nil
}

func verifyPrecomputeInput(ctx context.Context, st *store.Store, req PrecomputeRequest) error {
	files, err := st.MediaFilesForMedia(ctx, req.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPrecomputeInputChanged, err)
	}
	for _, file := range files {
		if file.ContentFingerprint == req.ContentFingerprint && filepath.Clean(file.Path) == filepath.Clean(req.SourcePath) {
			return nil
		}
	}
	return ErrPrecomputeInputChanged
}

func precomputeGenerationPaths(req PrecomputeRequest, job store.Job, generation int64) (staging, published string) {
	cacheRoot := filepath.Dir(req.Path)
	identity := fmt.Sprintf("%s\x00%s\x00%d\x00%d", req.RenditionID, job.ID, job.LeaseGeneration, generation)
	digest := sha256.Sum256([]byte(identity))
	name := fmt.Sprintf("%x", digest[:])
	mediaDir := fmt.Sprintf("%x", []byte(req.MediaID))
	staging = filepath.Join(cacheRoot, ".precompute-staging", name+".stage")
	published = filepath.Join(cacheRoot, ".precompute-published", mediaDir, name)
	return staging, published
}

func verifyPrecomputeArtifact(root, rungID string) error {
	return verifyPrecomputeArtifactCodec(root, rungID, "h264")
}

func verifyPrecomputeArtifactCodec(root, rungID, expectedCodec string) error {
	return verifyPrecomputeArtifactWith(root, rungID, expectedCodec, func(artifactRoot *os.Root, name string) ([]byte, error) {
		return readPrecomputeMemberBounded(artifactRoot, name, maxPrecomputeInitBytes)
	}, nil)
}

// verifyPrecomputeArtifactWith verifies a staged generation. read returns a
// playlist's text (an encrypted generation decrypts it in memory); member,
// when set, additionally checks every file of the generation.
func verifyPrecomputeArtifactWith(root, rungID, expectedCodec string, read func(artifactRoot *os.Root, name string) ([]byte, error), member func(artifactRoot *os.Root, name string) error) error {
	artifactRoot, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("%w: artifact root: %v", ErrPrecomputeIncomplete, err)
	}
	defer artifactRoot.Close()
	master, err := read(artifactRoot, masterPlaylistName)
	if err != nil {
		return fmt.Errorf("%w: master playlist: %v", ErrPrecomputeIncomplete, err)
	}
	masterText := string(master)
	if !strings.HasPrefix(masterText, "#EXTM3U\n") || !strings.Contains(masterText, rungID+"/index.m3u8") {
		return fmt.Errorf("%w: invalid master playlist", ErrPrecomputeIncomplete)
	}
	media, err := read(artifactRoot, filepath.Join(rungID, "index.m3u8"))
	if err != nil {
		return fmt.Errorf("%w: media playlist: %v", ErrPrecomputeIncomplete, err)
	}
	mediaText := string(media)
	if !strings.HasPrefix(mediaText, "#EXTM3U\n") || !strings.Contains(mediaText, "#EXT-X-ENDLIST") {
		return fmt.Errorf("%w: unfinished media playlist", ErrPrecomputeIncomplete)
	}
	if err := verifyPrecomputePlaylistReferences(artifactRoot, rungID, mediaText); err != nil {
		return err
	}
	initReference, ok := precomputeInitReference(mediaText)
	if !ok {
		return fmt.Errorf("%w: media playlist has no initialization section", ErrPrecomputeIncomplete)
	}
	initName := filepath.Join(rungID, initReference)
	initInfo, err := artifactRoot.Lstat(initName)
	if err != nil {
		return fmt.Errorf("%w: initialization section: %v", ErrPrecomputeIncomplete, err)
	}
	if !initInfo.Mode().IsRegular() || initInfo.Size() <= 0 || initInfo.Size() > maxPrecomputeInitBytes {
		return fmt.Errorf("%w: invalid initialization section size %d", ErrPrecomputeIncomplete, initInfo.Size())
	}
	initData, err := read(artifactRoot, initName)
	if err != nil {
		return fmt.Errorf("%w: initialization section: %v", ErrPrecomputeIncomplete, err)
	}
	if len(initData) == 0 || len(initData) > maxPrecomputeInitBytes {
		return fmt.Errorf("%w: invalid decrypted initialization section size %d", ErrPrecomputeIncomplete, len(initData))
	}
	codec, err := precomputeInitVideoCodec(initData)
	if err != nil {
		return fmt.Errorf("%w: initialization codec: %v", ErrPrecomputeIncomplete, err)
	}
	if codec != expectedCodec {
		return errors.Join(ErrPrecomputeIncomplete, fmt.Errorf("%w: generated video codec %q does not match requested %q", ErrPrecomputeCodecMismatch, codec, expectedCodec))
	}
	segments := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %s", ErrPrecomputeIncomplete, path)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%w: invalid member %s", ErrPrecomputeIncomplete, path)
		}
		if member != nil {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if err := member(artifactRoot, rel); err != nil {
				return err
			}
		}
		if strings.HasSuffix(entry.Name(), ".m4s") || strings.HasSuffix(entry.Name(), ".ts") {
			segments++
		}
		return nil
	})
	if err != nil {
		return err
	}
	if segments == 0 {
		return fmt.Errorf("%w: no media segments", ErrPrecomputeIncomplete)
	}
	return nil
}

func precomputeInitReference(playlist string) (string, bool) {
	for _, line := range strings.Split(playlist, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#EXT-X-MAP:") {
			continue
		}
		reference, ok := quotedPlaylistAttribute(line, "URI")
		return reference, ok && validPrecomputePlaylistReference(reference)
	}
	return "", false
}

// precomputeInitVideoCodec reads the video sample entry from a bounded fMP4
// initialization section. It parses BMFF box boundaries rather than searching
// arbitrary bytes, so a codec-looking string in metadata cannot satisfy it.
func precomputeInitVideoCodec(init []byte) (string, error) {
	moov, count, ok := precomputeBMFFNamedChildren(init, "moov", 0)
	if !ok || count != 1 {
		return "", fmt.Errorf("expected exactly one moov box, got %d", count)
	}
	var codecs []string
	videoTracks := 0
	malformed := false
	if !precomputeBMFFEach(moov, 0, func(typ string, body []byte) bool {
		if typ != "trak" {
			return true
		}
		mdia, mdiaCount, ok := precomputeBMFFNamedChildren(body, "mdia", 0)
		if !ok || mdiaCount != 1 {
			malformed = true
			return true
		}
		handler, ok := precomputeBMFFHandler(mdia)
		if !ok {
			malformed = true
			return true
		}
		if handler != "vide" {
			return true
		}
		videoTracks++
		minf, minfCount, ok := precomputeBMFFNamedChildren(mdia, "minf", 0)
		if !ok || minfCount != 1 {
			malformed = true
			return true
		}
		stbl, stblCount, ok := precomputeBMFFNamedChildren(minf, "stbl", 0)
		if !ok || stblCount != 1 {
			malformed = true
			return true
		}
		stsd, stsdCount, ok := precomputeBMFFNamedChildren(stbl, "stsd", 0)
		if !ok || stsdCount != 1 || len(stsd) < 8 {
			malformed = true
			return true
		}
		declared := int(binary.BigEndian.Uint32(stsd[4:8]))
		entries := 0
		if !precomputeBMFFEach(stsd[8:], 0, func(sampleType string, body []byte) bool {
			entries++
			codec, valid := precomputeVisualSampleEntryCodec(sampleType, body)
			if !valid {
				malformed = true
			} else {
				codecs = append(codecs, codec)
			}
			return true
		}) || declared != entries || declared != 1 {
			malformed = true
		}
		return true
	}) {
		return "", errors.New("malformed BMFF box")
	}
	if malformed {
		return "", errors.New("malformed video sample table")
	}
	if videoTracks != 1 || len(codecs) != 1 {
		return "", fmt.Errorf("expected exactly one video track and sample entry, got %d tracks and %d entries", videoTracks, len(codecs))
	}
	return codecs[0], nil
}

func precomputeVisualSampleEntryCodec(sampleType string, body []byte) (string, bool) {
	// ISO/IEC 14496-12 VisualSampleEntry is 78 bytes before codec-specific
	// child boxes. Pin the fixed fields that prove this is a real video sample
	// entry rather than an empty box carrying a trusted-looking fourcc.
	if len(body) < 78 || !allZero(body[:6]) || binary.BigEndian.Uint16(body[6:8]) == 0 ||
		binary.BigEndian.Uint16(body[24:26]) == 0 || binary.BigEndian.Uint16(body[26:28]) == 0 ||
		binary.BigEndian.Uint16(body[40:42]) == 0 {
		return "", false
	}
	switch sampleType {
	case "avc1", "avc3":
		avcC, count, ok := precomputeBMFFNamedChildren(body[78:], "avcC", 0)
		return "h264", ok && count == 1 && validAVCDecoderConfigurationRecord(avcC)
	case "hvc1", "hev1":
		return "hevc", true
	case "av01":
		return "av1", true
	case "vp09":
		return "vp9", true
	default:
		return sampleType, true
	}
}

func validAVCDecoderConfigurationRecord(data []byte) bool {
	if len(data) < 7 || data[0] != 1 || data[4]&0xfc != 0xfc || data[4]&0x03 == 2 || data[5]&0xe0 != 0xe0 {
		return false
	}
	offset := 6
	var ok bool
	offset, ok = consumeAVCParameterSets(data, offset, int(data[5]&0x1f), 7)
	if !ok || offset >= len(data) {
		return false
	}
	offset, ok = consumeAVCParameterSets(data, offset+1, int(data[offset]), 8)
	if !ok {
		return false
	}
	if offset == len(data) {
		return true
	}
	// High-profile records may append chroma/bit-depth fields and SPS-ext.
	if !avcProfileHasExtensions(data[1]) || len(data)-offset < 4 ||
		data[offset]&0xfc != 0xfc || data[offset]&0x03 > 3 ||
		data[offset+1]&0xf8 != 0xf8 || data[offset+1]&0x07 > 6 ||
		data[offset+2]&0xf8 != 0xf8 || data[offset+2]&0x07 > 6 {
		return false
	}
	extensions := int(data[offset+3])
	if extensions == 0 {
		return offset+4 == len(data)
	}
	offset, ok = consumeAVCParameterSets(data, offset+4, extensions, 13)
	return ok && offset == len(data)
}

func consumeAVCParameterSets(data []byte, offset, count int, nalType byte) (int, bool) {
	if count <= 0 {
		return offset, false
	}
	for range count {
		if len(data)-offset < 2 {
			return offset, false
		}
		size := int(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
		if size <= 0 || size > len(data)-offset || data[offset]&0x80 != 0 || data[offset]&0x1f != nalType {
			return offset, false
		}
		if nalType == 7 && (size < 4 || !bytes.Equal(data[offset+1:offset+4], data[1:4])) {
			return offset, false
		}
		if nalType == 8 && size < 2 {
			return offset, false
		}
		offset += size
	}
	return offset, true
}

func avcProfileHasExtensions(profile byte) bool {
	switch profile {
	case 44, 83, 86, 100, 110, 118, 122, 128, 134, 135, 138, 139, 144:
		return true
	default:
		return false
	}
}

func allZero(data []byte) bool {
	for _, value := range data {
		if value != 0 {
			return false
		}
	}
	return true
}

func precomputeBMFFHandler(mdia []byte) (string, bool) {
	hdlr, count, ok := precomputeBMFFNamedChildren(mdia, "hdlr", 0)
	if !ok || count != 1 || len(hdlr) < 12 {
		return "", false
	}
	return string(hdlr[8:12]), true
}

func precomputeBMFFNamedChildren(data []byte, wanted string, skip int) ([]byte, int, bool) {
	var found []byte
	count := 0
	ok := precomputeBMFFEach(data, skip, func(typ string, body []byte) bool {
		if typ == wanted {
			count++
			found = body
		}
		return true
	})
	return found, count, ok
}

func readPrecomputeMemberBounded(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("precompute member read needs a positive bound")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("invalid member size %d", info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("precompute member exceeds its read bound")
	}
	return data, nil
}

func precomputeBMFFEach(data []byte, skip int, visit func(string, []byte) bool) bool {
	if skip < 0 || skip > len(data) {
		return false
	}
	for offset := skip; offset < len(data); {
		if len(data)-offset < 8 {
			return false
		}
		size := int64(binary.BigEndian.Uint32(data[offset : offset+4]))
		header := int64(8)
		switch size {
		case 1:
			if len(data)-offset < 16 {
				return false
			}
			large := binary.BigEndian.Uint64(data[offset+8 : offset+16])
			if large > math.MaxInt64 {
				return false
			}
			size = int64(large) // #nosec G115 -- large is bounded to MaxInt64 immediately above.
			header = 16
		case 0:
			size = int64(len(data) - offset)
		}
		if size < header || size > int64(len(data)-offset) {
			return false
		}
		end := offset + int(size) // #nosec G115 -- size <= len(data)-offset, an int, so it fits.
		if !visit(string(data[offset+4:offset+8]), data[offset+int(header):end]) {
			return true
		}
		offset = end
	}
	return true
}

func verifyPrecomputePlaylistReferences(root *os.Root, rungID, playlist string) error {
	references := make([]string, 0)
	for _, line := range strings.Split(playlist, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			reference, ok := quotedPlaylistAttribute(line, "URI")
			if !ok {
				return fmt.Errorf("%w: invalid media initialization reference", ErrPrecomputeIncomplete)
			}
			references = append(references, reference)
			continue
		}
		if !strings.HasPrefix(line, "#") {
			references = append(references, line)
		}
	}
	segments := 0
	for _, reference := range references {
		if !validPrecomputePlaylistReference(reference) {
			return fmt.Errorf("%w: unsafe media reference %q", ErrPrecomputeIncomplete, reference)
		}
		info, err := root.Lstat(filepath.Join(rungID, reference))
		if err != nil {
			return fmt.Errorf("%w: media reference %q: %v", ErrPrecomputeIncomplete, reference, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%w: invalid media reference %q", ErrPrecomputeIncomplete, reference)
		}
		if strings.HasSuffix(reference, ".m4s") || strings.HasSuffix(reference, ".ts") {
			segments++
		}
	}
	if segments == 0 {
		return fmt.Errorf("%w: media playlist has no segments", ErrPrecomputeIncomplete)
	}
	return nil
}

func quotedPlaylistAttribute(line, name string) (string, bool) {
	prefix := name + `="`
	start := strings.Index(line, prefix)
	if start < 0 {
		return "", false
	}
	value := line[start+len(prefix):]
	end := strings.IndexByte(value, '"')
	if end < 0 {
		return "", false
	}
	return value[:end], true
}

func validPrecomputePlaylistReference(reference string) bool {
	if reference == "" || filepath.IsAbs(reference) || strings.ContainsAny(reference, `\?#`) {
		return false
	}
	clean := filepath.Clean(reference)
	return clean == reference && clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func (h PrecomputeEvictJobHandler) Handle(ctx context.Context, job store.Job) error {
	if h.Store == nil {
		return errors.New("store is required")
	}
	var payload PrecomputeEvictPayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return fmt.Errorf("precompute eviction payload: %w", err)
	}
	_, err := h.Clean(ctx, payload.CacheRoot, payload.MaxBytes)
	return err
}

// HandleDropWatched runs one PrecomputeDropWatchedJobKind job.
func (h PrecomputeEvictJobHandler) HandleDropWatched(ctx context.Context, job store.Job) error {
	if h.Store == nil {
		return errors.New("store is required")
	}
	var payload PrecomputeDropWatchedPayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return fmt.Errorf("precompute drop-watched payload: %w", err)
	}
	result, err := DropWatchedPrecomputedRenditions(ctx, h.Store, payload.CacheRoot, payload.MediaID, h.now())
	h.Stats.RecordWatchedDrop(result)
	if h.Logger != nil && (len(result.Evicted) > 0 || err != nil) {
		attrs := []any{"media_id", payload.MediaID, "bytes_freed", result.BytesFreed}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		h.Logger.InfoContext(ctx, "playback renditions of watched media dropped", attrs...)
	}
	return err
}

// Clean runs one self-cleaning pass now, outside the job queue: the server
// calls it at startup once the residue sweep has run.
func (h PrecomputeEvictJobHandler) Clean(ctx context.Context, cacheRoot string, maxBytes int64) (PrecomputeCleanupResult, error) {
	policy := h.Policy
	policy.MaxBytes = maxBytes
	if h.Budget != nil {
		policy.MaxBytes = h.Budget(ctx)
	}
	result, err := CleanPrecomputeCache(ctx, h.Store, cacheRoot, policy, h.now())
	h.Stats.RecordCleanup(result)
	if h.Logger != nil && (len(result.Evicted) > 0 || result.StagingRemoved > 0 || result.UntrackedRemoved > 0 || err != nil) {
		attrs := []any{"budget_bytes", policy.MaxBytes, "bytes_freed", result.BytesFreed, "staging_removed", result.StagingRemoved, "untracked_removed", result.UntrackedRemoved}
		for reason, n := range result.Evicted {
			attrs = append(attrs, "evicted_"+string(reason), n)
		}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		h.Logger.InfoContext(ctx, "playback rendition cache cleaned", attrs...)
	}
	return result, err
}

func (h PrecomputeEvictJobHandler) now() time.Time {
	if h.Now != nil {
		if now := h.Now(); !now.IsZero() {
			return now.UTC()
		}
	}
	return time.Now().UTC()
}

func EvictPrecomputedRenditionsOverBudget(ctx context.Context, st *store.Store, cacheRoot string, maxBytes int64, now time.Time) ([]store.PlaybackRendition, error) {
	if st == nil {
		return nil, errors.New("store is required")
	}
	if cacheRoot == "" {
		return nil, errors.New("cache root is required")
	}
	// The store can commit some evictions before a later one fails. Remove
	// the committed artifacts even when the rest of the eviction must retry.
	evicted, cleanupErr := st.EvictPlaybackRenditionsOverBudget(ctx, maxBytes, now)
	_, err := removeEvictedRenditions(cacheRoot, evicted)
	return evicted, errors.Join(cleanupErr, err)
}

// precomputeCacheRelativePath translates a catalog path for rooted operations.
// The filesystem operation must still enforce containment through an os.Root.
func precomputeCacheRelativePath(root, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	relative, err := filepath.Rel(rootAbs, pathAbs)
	return relative, err == nil && relative != "." && filepath.IsLocal(relative)
}

func precomputeEvictPayload(cacheRoot string, maxBytes int64) ([]byte, error) {
	if strings.TrimSpace(cacheRoot) == "" {
		return nil, errors.New("cache root is required")
	}
	if maxBytes < 0 {
		return nil, errors.New("cache budget must be non-negative")
	}
	return json.Marshal(PrecomputeEvictPayload{CacheRoot: cacheRoot, MaxBytes: maxBytes})
}

type FFmpegPrecomputeGenerator struct {
	Runner *ffmpeg.Runner
	// Composer resolves composed pictures for ComposedRungID jobs; nil means
	// composed renditions cannot be generated.
	Composer GenerationComposer

	// startHLS is a test seam for the background encode; nil uses the Runner.
	startHLS func(ctx context.Context, src, dir string, r ffmpeg.Rendition) (interface{ Wait() error }, error)
}

func (g FFmpegPrecomputeGenerator) PrecomputeHLS(ctx context.Context, spec PrecomputeSpec) error {
	if err := validatePrecomputeSpec(spec); err != nil {
		return err
	}
	runner := g.Runner
	if runner == nil {
		runner = ffmpeg.New()
	}
	if spec.RungID == ComposedRungID {
		return g.precomputeComposedHLS(ctx, runner, spec)
	}
	rungDir := filepath.Join(spec.OutputDir, spec.RungID)
	if err := os.RemoveAll(rungDir); err != nil {
		return err
	}
	if err := os.MkdirAll(rungDir, 0o700); err != nil {
		return err
	}
	start := g.startHLS
	if start == nil {
		start = func(ctx context.Context, src, dir string, r ffmpeg.Rendition) (interface{ Wait() error }, error) {
			return runner.StartBackgroundHLS(ctx, src, dir, r)
		}
	}
	proc, err := start(ctx, spec.SourcePath, rungDir, spec.Rendition())
	if err != nil {
		return err
	}
	if err := proc.Wait(); err != nil {
		return err
	}
	// The marker lives at the rendition root (spec.OutputDir, the row's Path),
	// where precomputedRenditionCompatible and the encrypted path read it.
	if spec.SourceVideo.NeedsToneMap() {
		if err := os.WriteFile(filepath.Join(spec.OutputDir, toneMappedSDRMarker), []byte("ok\n"), 0o600); err != nil {
			return err
		}
	}
	return writePrecomputeMasterPlaylist(filepath.Join(spec.OutputDir, "master.m3u8"), spec)
}

func precomputeSourceVideo(ctx context.Context, st *store.Store, fingerprint string) (VideoSignal, error) {
	streams, err := st.MediaFileStreams(ctx, fingerprint)
	if err != nil {
		return VideoSignal{}, err
	}
	sourceVideo := VideoSignalFromStreams(streams)
	if reason := sourceVideo.FullTranscodeRefusal(); reason != "" {
		return VideoSignal{}, errors.New(reason)
	}
	return sourceVideo, nil
}

func hydratePrecomputeRequest(ctx context.Context, st *store.Store, req PrecomputeRequest) (PrecomputeRequest, error) {
	if req.MediaID == "" || req.Encrypted {
		return req, nil
	}
	if req.ContentFingerprint != "" && req.SourcePath != "" {
		return req, nil
	}
	files, err := st.MediaFilesForMedia(ctx, req.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return req, err
	}
	if len(files) == 0 {
		return req, errors.New("media has no source files")
	}
	if req.ContentFingerprint == "" {
		req.ContentFingerprint = files[0].ContentFingerprint
	}
	if req.SourcePath == "" {
		req.SourcePath = files[0].Path
	}
	return req, nil
}

func validatePrecomputeRequest(req PrecomputeRequest) error {
	if req.MediaID == "" {
		return errors.New("media ID is required")
	}
	if req.Encrypted {
		if err := validateEncryptedPrecomputeRequest(req); err != nil {
			return err
		}
	} else if req.ContentFingerprint == "" {
		return errors.New("content fingerprint is required")
	}
	if req.RenditionID == "" {
		return errors.New("playback rendition ID is required")
	}
	if req.RungID == "" {
		return errors.New("playback rung is required")
	}
	if err := validateKnownRungID(req.RungID, req.Height); err != nil {
		return err
	}
	if req.Codec == "" {
		return errors.New("playback codec is required")
	}
	// The precompute generator and its master playlist currently produce H.264
	// only. Fail closed here, before enqueue or generation, so a caller cannot
	// publish H.264 bytes under HEVC (or arbitrary) rendition metadata.
	if req.Codec != "h264" {
		return fmt.Errorf("unsupported precompute codec %q: only h264 is implemented", req.Codec)
	}
	if req.Height <= 0 || req.Bandwidth <= 0 {
		return errors.New("playback height and bandwidth must be positive")
	}
	if precomputeVideoKbps(req.Bandwidth) <= 0 {
		return errors.New("playback bandwidth must exceed the audio and mux reserve")
	}
	if req.SourcePath == "" && !req.Encrypted {
		return errors.New("source path is required")
	}
	if req.Path == "" {
		return errors.New("precomputed output path is required")
	}
	return nil
}

// precomputeVideoKbps is the video maxrate for a precomputed ladder rung. The
// rung's Bandwidth is the whole advertised peak, bandwidthFor(videoKbps), so the
// audio and mux reserve comes off before it caps the video; otherwise the
// encode's real peak would exceed the BANDWIDTH its master playlist declares
// (CORE-1846, ADR-0010 section 8).
func precomputeVideoKbps(bandwidth int) int {
	return (bandwidth - audioMuxReserve) / 1000
}

func validatePrecomputeSpec(spec PrecomputeSpec) error {
	return validatePrecomputeRequest(PrecomputeRequest{
		MediaID:            spec.MediaID,
		ContentFingerprint: spec.ContentFingerprint,
		RenditionID:        spec.RenditionID,
		RungID:             spec.RungID,
		Codec:              spec.Codec,
		Height:             spec.Height,
		Bandwidth:          spec.Bandwidth,
		SourcePath:         spec.SourcePath,
		Path:               spec.OutputDir,
	})
}

func (req PrecomputeRequest) payload() PrecomputePayload {
	return PrecomputePayload{
		MediaID:            req.MediaID,
		ContentFingerprint: req.ContentFingerprint,
		RenditionID:        req.RenditionID,
		RungID:             req.RungID,
		Codec:              req.Codec,
		Height:             req.Height,
		Bandwidth:          req.Bandwidth,
		SourcePath:         req.SourcePath,
		Path:               req.Path,
		LibraryID:          req.LibraryID,
		Encrypted:          req.Encrypted,
	}
}

func (p PrecomputePayload) request() PrecomputeRequest {
	return PrecomputeRequest{
		MediaID:            p.MediaID,
		ContentFingerprint: p.ContentFingerprint,
		RenditionID:        p.RenditionID,
		RungID:             p.RungID,
		Codec:              p.Codec,
		Height:             p.Height,
		Bandwidth:          p.Bandwidth,
		SourcePath:         p.SourcePath,
		Path:               p.Path,
		LibraryID:          p.LibraryID,
		Encrypted:          p.Encrypted,
	}
}

func (req PrecomputeRequest) spec() PrecomputeSpec {
	return PrecomputeSpec{
		MediaID:            req.MediaID,
		ContentFingerprint: req.ContentFingerprint,
		RenditionID:        req.RenditionID,
		RungID:             req.RungID,
		Codec:              req.Codec,
		Height:             req.Height,
		Bandwidth:          req.Bandwidth,
		SourcePath:         req.SourcePath,
		OutputDir:          req.Path,
	}
}

func (req PrecomputeRequest) playbackRendition(status store.PlaybackRenditionStatus, sizeBytes int64, now time.Time) store.PlaybackRendition {
	return store.PlaybackRendition{
		ID:                 req.RenditionID,
		MediaID:            req.MediaID,
		ContentFingerprint: req.ContentFingerprint,
		Kind:               store.PlaybackRenditionKindHLS,
		Status:             status,
		RungID:             req.RungID,
		Codec:              req.Codec,
		Height:             req.Height,
		Bandwidth:          req.Bandwidth,
		Path:               req.Path,
		SizeBytes:          sizeBytes,
		CreatedAt:          normalizePrecomputeTime(now),
		LastUsedAt:         normalizePrecomputeTime(now),
	}
}

func precomputeDedupeKey(id store.PlaybackRenditionID) string {
	return "playback-precompute:" + string(id)
}

func normalizePrecomputeTime(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func dirSize(root string) (int64, error) {
	var total int64
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	}); err != nil {
		return 0, err
	}
	return total, nil
}

func writePrecomputeMasterPlaylist(path string, spec PrecomputeSpec) error {
	return os.WriteFile(path, PrecomputeMasterPlaylist(spec), 0o600)
}
