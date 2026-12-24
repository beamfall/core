// Package offlinepack is the generic, domain-agnostic Offline Pack substrate
// (ADR-0098 area 6). Offline content uses the Offline Pack regime, not
// exportable downloads. This package owns the server spine: pack rows/items,
// distinct Offline Pack grants/manifests/status envelopes, per-target validation
// through a pluggable TargetResolver registry, and encrypted BFKW/BFOP serving
// with the live revoke/relock/seal byte-denial check.
//
// It carries NO domain vocabulary. A target is an opaque (kind, ref): a
// registered TargetResolver translates it into the visible Media that belong in
// the pack. The Music target resolvers (Albums, Playlists/Collections, explicit
// Tracks, frozen Stations) live in the Music plugin and register here via a core adapter — the
// one place music words touch the pack substrate. No provider catalog item can
// become a pack item: a resolver returns store.MediaID values, and pack items
// FK to the media table, so only Beamfall Media ever enters a pack.
package offlinepack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/store"
)

// ErrUnknownTargetKind is returned when no resolver is registered for a target
// kind.
var ErrUnknownTargetKind = errors.New("offline pack: unknown target kind")

// ErrEmptyTarget is returned when a target resolves to zero visible Media (e.g.
// every member is hidden/sealed for the caller, or a Station generator returned
// nothing). No pack row is created in that case.
var ErrEmptyTarget = errors.New("offline pack: target resolved to no visible media")

// TargetKindMedia is the built-in generic resolver kind: an explicit list of
// Media ids (the domain-agnostic "pack these specific items" target).
const TargetKindMedia = "media"

// BuildJobKind is the ADR-0013 job-substrate kind for Offline Pack packaging.
const BuildJobKind store.JobKind = "offline-pack-build"

// DefaultBuildByteBudget bounds the plaintext bytes committed by one build.
// It is deliberately independent of the number and size of requested items,
// and sized for a multi-container video target at the default quality.
const DefaultBuildByteBudget uint64 = 64 << 30

// Download qualities a pack build accepts. Original seals each item's own
// bytes; the others transcode video items to a bounded-height MP4 through the
// Service's Transcoder. Audio items keep their original bytes at every quality.
const (
	QualityOriginal = "original"
	QualityHigh     = "high"
	QualityMedium   = "medium"
	QualityLow      = "low"
)

// ErrOriginalItemTooLarge refuses an Original-quality build of a video item
// larger than the BFOP per-item bound: Original seals the source's own bytes,
// and BFOP cannot carry an item over 4 GiB. A transcoded quality is bounded by
// its output instead, so it is the way to pack such an item.
var ErrOriginalItemTooLarge = errors.New("offline pack: a video item is larger than the 4 GiB limit for original quality; choose high, medium or low quality")

// ErrManifestPartsUnsupported refuses a multi-Part Media for a client that did
// not declare manifest Parts support (ADR-0157 Amendment A): the kits shipped
// before CORE-3016 reject a manifest with part_ordinal, markers or a repeated
// media_id, so such a client gets a clear refusal instead of a corrupt pack.
var ErrManifestPartsUnsupported = errors.New("offline pack: this Media has several files; update the app to download it")

// ErrUnknownQuality is returned for a quality outside the four named values.
var ErrUnknownQuality = errors.New("offline pack: unknown download quality")

// NormalizeQuality validates a requested quality. Empty means original.
func NormalizeQuality(quality string) (string, error) {
	switch quality {
	case "", QualityOriginal:
		return QualityOriginal, nil
	case QualityHigh, QualityMedium, QualityLow:
		return quality, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnknownQuality, quality)
	}
}

// TranscodeProgress reports live progress from a video item transcode.
// OutTime is the encoded output position; Duration (when positive) overrides an
// unprobed catalog duration; Speed is FFmpeg's real-time multiplier (0 when N/A).
type TranscodeProgress struct {
	OutTime  time.Duration
	Duration time.Duration
	Speed    float64
}

// Transcoder writes a transcoded copy of the plaintext source file src to dst
// at quality (one of high, medium or low). streams is the source file's
// persisted per-stream inventory (empty when the scan recorded none), so the
// transcoder can tell an HDR source from SDR. When non-nil, onProgress receives
// live transcode progress updates. The composition root wires it to FFmpeg;
// nil (the default) refuses every non-original video build.
type Transcoder func(ctx context.Context, src, dst, quality string, streams []store.MediaFileStream, onProgress func(TranscodeProgress)) error

// PipeTranscoder transcodes a video item in an Encrypted Library. It reads the
// decrypted source from input, a token-gated loopback URL, and writes a
// fragmented MP4 to stdout, so no plaintext reaches disk (ADR-0235). quality
// and streams are as for Transcoder. nil (the default) refuses every
// non-original video build in an Encrypted Library.
type PipeTranscoder func(ctx context.Context, input encderiv.Input, stdout io.Writer, quality string, streams []store.MediaFileStream) error

// PipeDurationProbe measures the playback length of a video item in an
// Encrypted Library from its decrypted bytes, read from input as for
// PipeTranscoder, before the transcode starts. The transcode's output must
// cover that length: the catalog's duration need not describe the selected
// Version's file. nil (the default) refuses every non-original video build in
// an Encrypted Library.
type PipeDurationProbe func(ctx context.Context, input encderiv.Input) (time.Duration, error)

// ExpireJobKind runs the server-side Offline Pack eviction/expiry sweep.
const ExpireJobKind store.JobKind = "offline-pack-expire"

// ResolvedTarget is the output of a TargetResolver: the ordered visible Media
// that belong in the pack plus a manifest-safe display label. The resolver MUST
// have applied Reveal/Sealed filtering already (hidden/sealed Media excluded),
// and Label must not leak tombstone text, hidden Library names, or counts.
type ResolvedTarget struct {
	MediaIDs []store.MediaID
	Label    string
}

// TargetResolver is the plugin surface. A resolver for a target kind translates
// an opaque target ref into the visible Media that belong in the pack, applying
// the caller's Reveal/Sealed filter. Resolvers live in domain packages
// (e.g. the Music plugin, via a core adapter) and register into a Service.
type TargetResolver interface {
	Resolve(ctx context.Context, targetRef string, filter store.LibraryFilter) (ResolvedTarget, error)
}

// ProfileTargetResolver is an optional TargetResolver extension for targets
// that depend on the requesting Profile (for example its watch state). The
// Service calls ResolveForProfile instead of Resolve when a resolver has it.
type ProfileTargetResolver interface {
	ResolveForProfile(ctx context.Context, targetRef string, profileID store.ProfileID, filter store.LibraryFilter) (ResolvedTarget, error)
}

// Store is the persistence seam the Service needs (satisfied by *store.Store).
// Narrow by intent so the package's store coupling is explicit.
type Store interface {
	CreateOfflinePack(ctx context.Context, pack store.OfflinePack, items []store.OfflinePackItem, now time.Time) (store.OfflinePack, error)
	CreateAuthorizedOfflinePack(ctx context.Context, pack store.OfflinePack, items []store.OfflinePackItem, now time.Time, publication store.OfflinePackPublication, authorize func() (string, time.Time, error)) (store.OfflinePack, error)
	OfflinePackByID(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePack, error)
	OfflinePacksForProfile(ctx context.Context, profileID store.ProfileID) ([]store.OfflinePack, error)
	OfflinePackListForProfile(ctx context.Context, profileID store.ProfileID) (store.OfflinePackList, error)
	OfflinePackItems(ctx context.Context, id store.OfflinePackID) ([]store.OfflinePackItem, error)
	RevokeOfflinePack(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, now time.Time) (store.OfflinePack, error)
	ExpireOfflinePacks(ctx context.Context, now time.Time) (int, error)
	TerminalOfflinePackIDs(ctx context.Context, ids []store.OfflinePackID) ([]store.OfflinePackID, error)
	SetOfflinePackProgress(ctx context.Context, id store.OfflinePackID, bytesReady, bytesTotal int64, now time.Time) (store.OfflinePack, error)
	NextOfflinePackGrantSequence(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, now time.Time) (store.OfflinePack, error)
	CreateOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding store.OfflinePackDownloadBinding, libraries []store.LibraryID, now, expires time.Time) (bool, error)
	OfflinePackDownloadGrantBinding(ctx context.Context, hash [sha256.Size]byte, target store.OfflinePackDownloadTarget, now time.Time) (store.OfflinePackDownloadBinding, error)
	ConsumeOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding store.OfflinePackDownloadBinding, now time.Time) (bool, error)
	ReserveOfflinePackDownload(ctx context.Context, hash [sha256.Size]byte, binding store.OfflinePackDownloadBinding, now time.Time, length, limit int64) (bool, error)
	FinishOfflinePackDownload(ctx context.Context, hash [sha256.Size]byte, first, end, size, refund int64) (bool, error)
	BumpOfflinePackGeneration(ctx context.Context, id store.OfflinePackID, generation store.OfflinePackGeneration, now time.Time) (store.OfflinePack, error)
	BumpOfflinePackGenerationForDevice(ctx context.Context, id store.DeviceID, now time.Time) ([]store.OfflinePackID, error)
	BumpOfflinePackGenerationForProfile(ctx context.Context, id store.ProfileID, now time.Time) ([]store.OfflinePackID, error)
	BumpOfflinePackGenerationAllBackup(ctx context.Context, now time.Time) ([]store.OfflinePackID, error)
	VisibleMediaBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.Media, error)
	PrimaryMediaFile(ctx context.Context, id store.MediaID, filter store.LibraryFilter) (store.MediaFile, error)
	MediaFilesForMedia(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.MediaFile, error)
	MediaVersionPartCount(ctx context.Context, id store.MediaID, versionLabel string) (int, error)
	MediaVersionFilesBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.MediaVersionFiles, error)
	MarkersForMedia(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.Marker, error)
	MediaFileStreams(ctx context.Context, fingerprint string) ([]store.MediaFileStream, error)
	Libraries(ctx context.Context, filter store.LibraryFilter) ([]store.Library, error)
	Profile(ctx context.Context, id store.ProfileID) (store.Profile, error)
	TrackOfflinePackBuild(ctx context.Context, build store.OfflinePackBuild, now time.Time) (store.OfflinePackBuild, error)
	SetOfflinePackBuildProgress(ctx context.Context, id store.OfflinePackID, progress float64, now time.Time) error
	FailOfflinePackBuild(ctx context.Context, id store.OfflinePackID, reason string, now time.Time) error
	BuildingOfflinePackIDs(ctx context.Context) ([]store.OfflinePackID, error)
	RestartOfflinePackBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, payload []byte, now time.Time) (bool, error)
	DeleteFailedOfflinePackBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) error
	DeleteOfflinePackBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) error
	OfflinePackBuildByID(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePackBuild, error)
	OfflinePackBuildsForProfile(ctx context.Context, profileID store.ProfileID) ([]store.OfflinePackBuild, error)
	WatchedMediaForProfile(ctx context.Context, profileID store.ProfileID) (map[store.MediaID]bool, error)
	ProfilesWithReclaimWatched(ctx context.Context) ([]store.ProfileID, error)
	OfflinePacksOwedInvalidation(ctx context.Context) ([]store.OfflinePackInvalidation, error)
	PendingOfflinePackRemovals(ctx context.Context) ([]store.OfflinePackID, error)
	ClearOfflinePackRemovals(ctx context.Context, ids []store.OfflinePackID) error
	UncatalogedOfflinePackIDs(ctx context.Context, ids []store.OfflinePackID) ([]store.OfflinePackID, error)
	OfflinePackStorageUsage(ctx context.Context, profileID store.ProfileID, deviceID store.DeviceID) (store.OfflinePackStorageUsage, error)
	ListJobs(ctx context.Context, statuses ...store.JobStatus) ([]store.Job, error)
}

type DeviceKeyAttestationVerifier interface {
	VerifyDeviceKey(ctx context.Context, enrollmentID string, publicKey, attestation []byte) error
}

// SealedPredicate reports whether a Library is currently Sealed (ADR-0098 area
// 2). Sealed state is runtime, in-memory, and owned by the encryption seam
// (internal/libencrypt), so the composition root wires this off
// libencrypt.Manager. A Sealed Library serves NOTHING: its Media must never be
// frozen into a pack manifest (build time) and a previously-built pack with a
// member sealed AFTER issue is denied at serve time. nil (the default) treats
// no Library as sealed, so deployments without library encryption pay nothing.
// Domain-agnostic — the seam names no music type.
type SealedPredicate func(libraryID store.LibraryID) bool

// EncryptedContentSource opens libencrypt's shared seekable chunked-AEAD
// plaintext view. Every open carries the object's immutable identity as plain
// strings (object class + persisted object id — TECHDUR-CORE-CRYPTO-1); the
// composition root adapts them onto libencrypt's ObjectContext so this package
// stays decoupled from the crypto layer. Context cancellation releases the
// Library lease after active decrypt operations stop, even if the build is
// still writing pack output.
type EncryptedContentSource interface {
	OpenDecryptReader(ctx context.Context, libraryID, ciphertextPath, objectClass, immutableObjectID string) (io.ReadSeekCloser, error)
}

// ObjectContextResolver derives the immutable object identity (class +
// persisted object id) for one encrypted media file from persisted identifiers
// (the library's media-file inventory); the path is only the lookup key, never
// the identity. The composition root wires it over the store.
type ObjectContextResolver func(libraryID store.LibraryID, path string) (objectClass, immutableObjectID string, err error)

// EncryptedPredicate reports whether a Library's file paths name libencrypt
// ciphertext. Keeping this distinct from SealedPredicate matters: an Unsealed
// encrypted Library may serve decrypted bytes, while a plain Library must still
// be opened directly.
type EncryptedPredicate func(libraryID store.LibraryID) bool

// ScopeReauthorizer rebuilds a build's Profile-bound scope from the Profile's
// current record, refusing a Profile whose policy no longer authorizes it. The
// composition root wires auth.Service.ReauthorizeProfileScope.
type ScopeReauthorizer func(ctx context.Context, scope auth.Scope, profile store.Profile) (auth.Scope, error)

// Service builds and serves Offline Packs.
type Service struct {
	store           Store
	authority       *Authority
	now             func() time.Time
	resolvers       map[string]TargetResolver
	sealed          SealedPredicate
	sealPending     func(store.LibraryID) bool
	commitUnsealed  func([]string, func() error) error
	encrypted       EncryptedPredicate
	reauthorize     ScopeReauthorizer
	content         EncryptedContentSource
	attester        DeviceKeyAttestationVerifier
	packRoot        string
	buildByteBudget uint64
	quota           StorageQuota
	quotaMu         sync.Mutex
	reservations    map[*storageReservation]struct{}
	// freeBytes reports the pack volume's free space; nil uses statfs.
	freeBytes func(path string) (uint64, error)
	// transcodeHeadroom and transcodePoll override the transcode cap's
	// defaults when set.
	transcodeHeadroom uint64
	transcodePoll     time.Duration
	transcode         Transcoder
	pipeTranscode     PipeTranscoder
	pipeProbe         PipeDurationProbe
	qualityKbps       QualityKbps
	deviceMu          sync.RWMutex
	devices           map[string]deviceRegistration
	speedMu           sync.RWMutex
	buildSpeeds       map[store.OfflinePackID]float64

	downloadGrantMu       sync.Mutex
	downloadGrantWindow   time.Time
	downloadGrantAttempts map[store.SessionID]int
	// resolveContext binds each encrypted open to its immutable object identity.
	resolveContext ObjectContextResolver
	// playerSpecs resolves manifest Player Specs; nil leaves them out.
	playerSpecs PlayerSpecResolver
	// pipePoll overrides the encrypted transcode's re-authorization interval;
	// zero keeps the encderiv default.
	pipePoll time.Duration
	// encryptItem seals one pack item: EncryptPackItemTo, which a test
	// replaces to land a change while an item is being encrypted.
	encryptItem func(dst io.Writer, cek, manifestDigest []byte, itemIndex uint32, plaintextLen uint64, itemSHA256 []byte, plaintext io.Reader) error
}

// NewService creates an Offline Pack service with the built-in generic "media"
// resolver registered. Music (and any other domain) resolvers register via
// RegisterResolver from the composition root.
func NewService(st Store, authority *Authority, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	s := &Service{
		store:           st,
		authority:       authority,
		now:             now,
		resolvers:       map[string]TargetResolver{},
		devices:         map[string]deviceRegistration{},
		buildSpeeds:     map[store.OfflinePackID]float64{},
		buildByteBudget: DefaultBuildByteBudget,
		encryptItem:     EncryptPackItemTo,
	}
	s.resolvers[TargetKindMedia] = explicitMediaResolver{store: st}
	return s
}

// BuildPackRequest names a pack to build.
type BuildPackRequest struct {
	TargetKind        string
	TargetRef         string
	ExpiresAt         *time.Time
	DevicePublicKey   []byte
	DeviceAttestation []byte
	// WrapSuite is empty for the legacy BFKW v1 behavior. Hybrid BFKW v2 is
	// emitted only when this is the exact HybridWrapSuite identifier and the
	// caller also supplies HybridDevicePublicKey.
	WrapSuite             string
	HybridDevicePublicKey []byte
	SelectedVersions      map[store.MediaID]string
	// Quality is one of the Quality values; empty means original.
	Quality string
	// PackID, when set, is the ID the caller already handed out for a
	// background build. A retried job with an existing pack returns that pack.
	PackID store.OfflinePackID
	// ResultPackID, when set and PackID is not, is the ID a synchronous
	// caller reads its pack back by (CORE-3117). The pack is built under it,
	// but it has no pending build row: nothing lists, retries or cancels it.
	ResultPackID store.OfflinePackID
	// ManifestParts reports that the client accepts manifest items with
	// part_ordinal and chapter markers (ADR-0157 Amendment A). Without it the
	// manifest keeps the original item shape: chapter Markers are left out and
	// a multi-Part Media is refused with ErrManifestPartsUnsupported.
	ManifestParts bool
	// ManifestPlayerSpec reports that the client accepts a player_spec on
	// manifest items (ADR-0246 §4.3). Kits that predate it reject unknown
	// item fields, so without it the item keeps its earlier shape.
	ManifestPlayerSpec bool
	// ClientKey is the creating client's key (CORE-3620): a create with the
	// same key on the same Device returns that Device's building pack.
	ClientKey string
	// PackGeneration is the owner's pack generation the build was admitted
	// under. The build seals only while it is still current.
	PackGeneration store.PackGeneration
}

// BuildJobPayload is the durable payload for BuildJobKind. It carries the
// already-authorized caller scope because jobs run after the HTTP request exits.
type BuildJobPayload struct {
	TargetKind            string                          `json:"targetKind"`
	TargetRef             string                          `json:"targetRef"`
	ExpiresAt             *time.Time                      `json:"expiresAt,omitempty"`
	SessionID             store.SessionID                 `json:"sessionID"`
	DeviceID              store.DeviceID                  `json:"deviceID"`
	DeviceRole            store.DeviceRole                `json:"deviceRole"`
	ProfileID             store.ProfileID                 `json:"profileID"`
	Profile               store.ProfileKind               `json:"profile"`
	Revealed              bool                            `json:"revealed"`
	LibraryIDs            []store.LibraryID               `json:"libraryIDs,omitempty"`
	AllLibraries          bool                            `json:"allLibraries,omitempty"`
	Certification         []store.CertificationConstraint `json:"certification,omitempty"`
	DevicePublicKey       []byte                          `json:"devicePublicKey"`
	DeviceAttestation     []byte                          `json:"deviceAttestation"`
	WrapSuite             string                          `json:"wrapSuite,omitempty"`
	HybridDevicePublicKey []byte                          `json:"hybridDevicePublicKey,omitempty"`
	SelectedVersions      map[store.MediaID]string        `json:"selectedVersions,omitempty"`
	Quality               string                          `json:"quality,omitempty"`
	PackID                store.OfflinePackID             `json:"packID,omitempty"`
	ResultPackID          store.OfflinePackID             `json:"resultPackID,omitempty"`
	ManifestParts         bool                            `json:"manifestParts,omitempty"`
	ManifestPlayerSpec    bool                            `json:"manifestPlayerSpec,omitempty"`
	// OwnerID, ClientKey and PackGeneration (CORE-3620) bind the build to the
	// owner and generation it was admitted under. A legacy payload carries
	// none of them.
	OwnerID        store.ProfileOwnerID `json:"ownerID,omitempty"`
	ClientKey      string               `json:"clientKey,omitempty"`
	PackGeneration store.PackGeneration `json:"packGeneration,omitempty"`

	// A legacy payload's zero value is valid only while the Device is still
	// at its initial binding generation.
	PlayerBindingGeneration int `json:"playerBindingGeneration,omitempty"`
}

// BuildJobPayloadFor snapshots the caller's pack authority into a job payload.
func BuildJobPayloadFor(scope auth.Scope, req BuildPackRequest) ([]byte, error) {
	if err := ValidateWrapCapability(req.WrapSuite, req.HybridDevicePublicKey); err != nil {
		return nil, err
	}
	return json.Marshal(BuildJobPayload{
		TargetKind:            req.TargetKind,
		TargetRef:             req.TargetRef,
		ExpiresAt:             req.ExpiresAt,
		SessionID:             scope.SessionID,
		DeviceID:              scope.DeviceID,
		DeviceRole:            scope.DeviceRole,
		ProfileID:             scope.ProfileID,
		Profile:               scope.Profile,
		Revealed:              scope.Revealed,
		LibraryIDs:            append([]store.LibraryID(nil), scope.LibraryIDs...),
		AllLibraries:          scope.AllLibraries,
		Certification:         append([]store.CertificationConstraint(nil), scope.Certification...),
		DevicePublicKey:       append([]byte(nil), req.DevicePublicKey...),
		DeviceAttestation:     append([]byte(nil), req.DeviceAttestation...),
		WrapSuite:             req.WrapSuite,
		HybridDevicePublicKey: append([]byte(nil), req.HybridDevicePublicKey...),
		SelectedVersions:      req.SelectedVersions,
		Quality:               req.Quality,
		PackID:                req.PackID,
		ResultPackID:          req.ResultPackID,
		ManifestParts:         req.ManifestParts,
		ManifestPlayerSpec:    req.ManifestPlayerSpec,
		OwnerID:               scope.OwnerID,
		ClientKey:             req.ClientKey,
		PackGeneration:        req.PackGeneration,

		PlayerBindingGeneration: scope.PlayerBindingGeneration,
	})
}

// HandleBuildJob executes one ADR-0013 Offline Pack packaging job. A job
// under a pre-assigned pack ID keeps its pending build row current: building
// with progress while it runs, and failed with a reason code when it ends
// without sealing (CORE-1743).
func (s *Service) HandleBuildJob(ctx context.Context, payload []byte) (store.OfflinePack, error) {
	var job BuildJobPayload
	if err := json.Unmarshal(payload, &job); err != nil {
		return store.OfflinePack{}, err
	}
	if job.PackID != "" && job.PackGeneration == "" {
		// A build queued before generations existed seals under the
		// generation its pending row was given; without the row it ends.
		build, err := s.store.OfflinePackBuildByID(ctx, job.PackID, job.ProfileID)
		switch {
		case err == nil:
			job.PackGeneration = build.PackGeneration
		case errors.Is(err, store.ErrOfflinePackBuildNotFound):
			// Sealed already (a re-run returns its pack) or deleted.
			pack, err := s.store.OfflinePackByID(ctx, job.PackID, job.ProfileID)
			if errors.Is(err, store.ErrOfflinePackNotFound) {
				return store.OfflinePack{}, nil
			}
			return pack, err
		default:
			return store.OfflinePack{}, err
		}
	}
	if _, err := s.TrackBuild(ctx, payload); err != nil {
		if errors.Is(err, store.ErrPackGenerationMismatch) {
			// The owner's pack rows were deleted after this build was
			// admitted, or the owner is gone: the build ends and writes
			// nothing (CORE-3620).
			return store.OfflinePack{}, nil
		}
		return store.OfflinePack{}, err
	}
	pack, err := s.BuildPack(ctx, auth.Scope{
		SessionID:     job.SessionID,
		OwnerID:       job.OwnerID,
		DeviceID:      job.DeviceID,
		DeviceRole:    job.DeviceRole,
		ProfileID:     job.ProfileID,
		Profile:       job.Profile,
		Revealed:      job.Revealed,
		LibraryIDs:    append([]store.LibraryID(nil), job.LibraryIDs...),
		AllLibraries:  job.AllLibraries,
		Certification: append([]store.CertificationConstraint(nil), job.Certification...),

		PlayerBindingGeneration: job.PlayerBindingGeneration,
	}, BuildPackRequest{
		TargetKind:            job.TargetKind,
		TargetRef:             job.TargetRef,
		ExpiresAt:             job.ExpiresAt,
		DevicePublicKey:       append([]byte(nil), job.DevicePublicKey...),
		DeviceAttestation:     append([]byte(nil), job.DeviceAttestation...),
		WrapSuite:             job.WrapSuite,
		HybridDevicePublicKey: append([]byte(nil), job.HybridDevicePublicKey...),
		SelectedVersions:      job.SelectedVersions,
		Quality:               job.Quality,
		PackID:                job.PackID,
		ResultPackID:          job.ResultPackID,
		ManifestParts:         job.ManifestParts,
		ManifestPlayerSpec:    job.ManifestPlayerSpec,
		ClientKey:             job.ClientKey,
		PackGeneration:        job.PackGeneration,
	})
	if errors.Is(err, store.ErrPackGenerationMismatch) {
		return store.OfflinePack{}, nil
	}
	if err != nil {
		if failErr := s.recordBuildFailure(ctx, job.PackID, err); failErr != nil {
			return store.OfflinePack{}, errors.Join(err, failErr)
		}
	}
	return pack, err
}

// WithRegisteredDeviceKey fills a request that names no device public key
// with the key and attestation registered for the Device. A request that
// carries a key, or a Device with none registered, is returned unchanged.
func (s *Service) WithRegisteredDeviceKey(deviceID store.DeviceID, req BuildPackRequest) BuildPackRequest {
	if len(req.DevicePublicKey) != 0 {
		return req
	}
	s.deviceMu.RLock()
	registered := s.devices[string(deviceID)]
	s.deviceMu.RUnlock()
	req.DevicePublicKey = append([]byte(nil), registered.publicKey...)
	req.DeviceAttestation = append([]byte(nil), registered.attestation...)
	return req
}

// AdmitBuild runs the bound checks a build request can pass or fail before any
// job is queued or any byte is read. It refuses an Original-quality request
// with ErrOriginalItemTooLarge when a video item exceeds the BFOP per-item
// bound. Transcoded qualities are bounded after the transcode, so they fail
// admission only with ErrManifestPartsUnsupported, for a client that did not
// set ManifestParts. Any other error is the same failure BuildPack would
// report for the request.
func (s *Service) AdmitBuild(ctx context.Context, scope auth.Scope, req BuildPackRequest) error {
	if err := ValidateWrapCapability(req.WrapSuite, req.HybridDevicePublicKey); err != nil {
		return err
	}
	quality, err := NormalizeQuality(req.Quality)
	if err != nil {
		return err
	}
	if quality != QualityOriginal && req.ManifestParts {
		return nil
	}
	_, err = s.resolveBuildSources(ctx, scope, req, quality)
	if quality != QualityOriginal && !errors.Is(err, ErrManifestPartsUnsupported) {
		return nil
	}
	return err
}

// resolveBuildSources resolves the request's target to the visible Media to
// pack and preflights each item's source file and bounds.
func (s *Service) resolveBuildSources(ctx context.Context, scope auth.Scope, req BuildPackRequest, quality string) ([]packBuildSource, error) {
	target, err := s.resolveTargetMedia(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	sources, err := s.preflightBuildSources(ctx, scope, target.ids, target.visible, target.filter, req, quality)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, ErrEmptyTarget
	}
	return sources, nil
}

// resolvedTargetMedia is a target resolved for the caller: the resolver's
// ordered Media ids, the visible catalog rows among them, and the filter they
// were read through.
type resolvedTargetMedia struct {
	ids     []store.MediaID
	visible map[store.MediaID]store.Media
	filter  store.LibraryFilter
}

// resolveTargetMedia resolves the request's target through its registered
// resolver under the caller's Library filter (Reveal and Sealed applied) and
// re-reads the result as visible Media. A build and an estimate share it, so
// both see the same pack membership.
func (s *Service) resolveTargetMedia(ctx context.Context, scope auth.Scope, req BuildPackRequest) (resolvedTargetMedia, error) {
	resolver, ok := s.resolvers[req.TargetKind]
	if !ok {
		return resolvedTargetMedia{}, fmt.Errorf("%w: %q", ErrUnknownTargetKind, req.TargetKind)
	}
	filter, err := s.filter(ctx, scope)
	if err != nil {
		return resolvedTargetMedia{}, err
	}
	var resolved ResolvedTarget
	if profileResolver, ok := resolver.(ProfileTargetResolver); ok {
		resolved, err = profileResolver.ResolveForProfile(ctx, req.TargetRef, scope.ProfileID, filter)
	} else {
		resolved, err = resolver.Resolve(ctx, req.TargetRef, filter)
	}
	if err != nil {
		return resolvedTargetMedia{}, err
	}
	if len(resolved.MediaIDs) == 0 {
		return resolvedTargetMedia{}, ErrEmptyTarget
	}
	if len(resolved.MediaIDs) > MaxManifestItems {
		return resolvedTargetMedia{}, errors.New("offline pack exceeds item bound")
	}
	// Defense in depth: re-confirm every resolved id is visible Media before it
	// is frozen, and build the manifest from those rows so titles are the
	// catalog's (never resolver-supplied free text). A resolver that returned a
	// hidden id (a bug) is dropped here, not written into the pack.
	visible, err := s.store.VisibleMediaBatch(ctx, resolved.MediaIDs, filter)
	if err != nil {
		return resolvedTargetMedia{}, err
	}
	return resolvedTargetMedia{ids: resolved.MediaIDs, visible: visible, filter: filter}, nil
}

// WrapRecipientKID is the device key thumbprint a pack built for req is
// bound to: the P-256 KID for the v1 suite and the hybrid KID for the v2
// suite (CORE-4781).
func WrapRecipientKID(req BuildPackRequest) (string, error) {
	_, kid, err := selectWrapRecipient(req)
	return kid, err
}

// ValidatePackWrapBinding reports whether a stored pack is bound to the
// recipient key and wrap suite req names: the same suite-dispatched KID as
// WrapRecipientKID and a WrappedCEK that parses as that suite's envelope. A
// synchronous caller uses it so a hybrid BFKW v2 pack is never handed out as
// (or checked against) the classical P-256 thumbprint.
func ValidatePackWrapBinding(req BuildPackRequest, pack store.OfflinePack) error {
	suite, kid, err := selectWrapRecipient(req)
	if err != nil {
		return err
	}
	if pack.DeviceKeyThumbprint != kid {
		return fmt.Errorf("%w: pack is not sealed to the requesting device key", errInvalidOfflinePackBytes)
	}
	if err := parseWrappedEnvelopeForSuite(suite, pack.WrappedCEK); err != nil {
		return fmt.Errorf("%w: pack wrap does not match the requested suite", errInvalidOfflinePackBytes)
	}
	return nil
}

func selectWrapRecipient(req BuildPackRequest) (string, string, error) {
	if err := ValidateWrapCapability(req.WrapSuite, req.HybridDevicePublicKey); err != nil {
		return "", "", err
	}
	suite := req.WrapSuite
	if suite == "" {
		suite = WrapSuite
	}
	switch suite {
	case WrapSuite:
		kid, err := DeviceKID(req.DevicePublicKey)
		return suite, kid, err
	case HybridWrapSuite:
		if err := ValidateHybridRecipientBinding(req.HybridDevicePublicKey, req.DevicePublicKey); err != nil {
			return "", "", err
		}
		kid := hybridDeviceKIDBytesCanonical(req.HybridDevicePublicKey)
		return suite, strictBase64URL.EncodeToString(kid[:]), nil
	}
	return "", "", fmt.Errorf("%w: unsupported wrap suite", errInvalidOfflinePackBytes)
}

// BuildPack is the server-only ADR-0157/0208 producer. It resolves an audio or
// video target, transcodes video items when a non-original quality is asked, verifies the enrolled device key attestation, selects one immutable
// Version per Media, seals BFOP bytes, wraps the per-revision CEK, signs the
// manifest, and persists the authority snapshot atomically.
func (s *Service) BuildPack(ctx context.Context, scope auth.Scope, req BuildPackRequest) (store.OfflinePack, error) {
	if s.authority == nil || s.attester == nil || s.packRoot == "" {
		return store.OfflinePack{}, errors.New("offline pack authority, attestation verifier, and pack root are required")
	}
	if scope.ProfileID == "" || scope.DeviceID == "" {
		return store.OfflinePack{}, errors.New("offline pack requires an enrolled Profile device")
	}
	req = s.WithRegisteredDeviceKey(scope.DeviceID, req)
	if len(req.DeviceAttestation) == 0 {
		return store.OfflinePack{}, fmt.Errorf("%w is required", ErrDeviceAttestation)
	}
	if err := s.attester.VerifyDeviceKey(ctx, string(scope.DeviceID), req.DevicePublicKey, req.DeviceAttestation); err != nil {
		return store.OfflinePack{}, fmt.Errorf("%w: %w", ErrDeviceAttestation, err)
	}
	wrapSuite, deviceKID, err := selectWrapRecipient(req)
	if err != nil {
		return store.OfflinePack{}, err
	}
	quality, err := NormalizeQuality(req.Quality)
	if err != nil {
		return store.OfflinePack{}, err
	}
	// assignedID is the ID handed out before the build ran: a tracked
	// background build's, or else a synchronous caller's result ID.
	assignedID := req.PackID
	if assignedID == "" {
		assignedID = req.ResultPackID
	}
	if assignedID != "" {
		if !ValidPackID(assignedID) {
			return store.OfflinePack{}, errors.New("offline pack ID is malformed")
		}
		existing, err := s.store.OfflinePackByID(ctx, assignedID, scope.ProfileID)
		if err == nil {
			if existing.DeviceKeyThumbprint != deviceKID || parseWrappedEnvelopeForSuite(wrapSuite, existing.WrappedCEK) != nil {
				return store.OfflinePack{}, fmt.Errorf("%w: existing pack wrap capability mismatch", errInvalidOfflinePackBytes)
			}
			return existing, nil
		}
		if !errors.Is(err, store.ErrOfflinePackNotFound) {
			return store.OfflinePack{}, err
		}
	}
	now := s.now().UTC()
	expiry, err := packExpiry(now, req.ExpiresAt)
	if err != nil {
		return store.OfflinePack{}, err
	}
	sources, err := s.resolveBuildSources(ctx, scope, req, quality)
	if err != nil {
		return store.OfflinePack{}, err
	}
	packID := assignedID
	if packID == "" {
		packID, err = NewPackID()
		if err != nil {
			return store.OfflinePack{}, err
		}
	}
	packDir, err := s.packDir(packID)
	if err != nil {
		return store.OfflinePack{}, err
	}
	if err := os.MkdirAll(s.packRoot, 0o700); err != nil {
		return store.OfflinePack{}, err
	}
	reservation := &storageReservation{profile: scope.ProfileID, device: scope.DeviceID}
	if err := s.admitStorage(ctx, reservation, sources, quality); err != nil {
		return store.OfflinePack{}, err
	}
	defer s.releaseStorage(reservation)
	stageDir, err := os.MkdirTemp(s.packRoot, stageDirPrefix+string(packID)+"-*")
	if err != nil {
		return store.OfflinePack{}, err
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	progress := s.newBuildProgress(ctx, req.PackID, sources)
	// Registered first so a failure part-way through the transcodes still
	// releases the ones already staged.
	defer removeTranscodes(sources)
	if err := s.transcodeSources(ctx, scope, sources, stageDir, quality, progress, reservation); err != nil {
		return store.OfflinePack{}, err
	}
	bytesTotal, err := s.checkBuildBytes(sources)
	if err != nil {
		return store.OfflinePack{}, err
	}
	storageBytesTotal, err := uint64ToInt64(bytesTotal)
	if err != nil {
		return store.OfflinePack{}, err
	}
	// Staged bytes are already on disk. Reserve the sealed files still to be
	// written, and the actual output against the quotas through publication.
	_, pending := s.buildDemand(sources, quality)
	if err := s.reserveStorage(ctx, reservation, bytesTotal, pending); err != nil {
		return store.OfflinePack{}, err
	}

	items := make([]store.OfflinePackItem, 0, len(sources))
	manifestItems := make([]ManifestItem, 0, len(sources))
	librarySet := map[string]struct{}{}
	for _, source := range sources {
		sum, err := s.packSourceDigest(ctx, scope, source)
		if err != nil {
			return store.OfflinePack{}, err
		}
		progress.step()
		digest := base64.RawURLEncoding.EncodeToString(sum[:])
		sortOrder := len(items) + 1
		items = append(items, store.OfflinePackItem{
			MediaID: source.mediaID, PartOrdinal: source.partOrdinal, SortOrder: sortOrder,
			SelectedVersion: source.selectedVersion, PlaintextSize: source.storageSize, SHA256: digest,
		})
		manifestItems = append(manifestItems, ManifestItem{
			MediaID: string(source.mediaID), SelectedVersion: source.selectedVersion,
			Size: source.size, SHA256: digest, PartOrdinal: source.partOrdinal, Markers: source.markers,
			PlayerSpec: source.playerSpec,
		})
		librarySet[string(source.libraryID)] = struct{}{}
	}
	libraryIDs := make([]string, 0, len(librarySet))
	for id := range librarySet {
		libraryIDs = append(libraryIDs, id)
	}
	slices.Sort(libraryIDs)
	const revision = uint64(1)
	binding := ManifestBinding{
		V: 1, Iss: s.authority.Issuer(), Aud: OfflinePackAudience,
		PackID: string(packID), ProfileID: string(scope.ProfileID), LibraryIDs: libraryIDs,
		DeviceEnrollmentID: string(scope.DeviceID), DeviceKeyThumbprint: deviceKID,
		ManifestRevision: revision, PackExpiresAt: expiry.Unix(), Items: manifestItems,
		WrapSuite: wrapSuite,
	}
	manifestDigest, err := ManifestSHA256(binding)
	if err != nil {
		return store.OfflinePack{}, err
	}
	manifestDigestRaw, _ := base64.RawURLEncoding.DecodeString(manifestDigest)
	cek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, cek); err != nil {
		return store.OfflinePack{}, err
	}
	aad, err := BuildWrapAADForSuite(WrapAADFields{
		Issuer: s.authority.Issuer(), PackID: string(packID), ProfileID: string(scope.ProfileID),
		DeviceEnrollmentID: string(scope.DeviceID), DeviceKeyThumbprint: deviceKID,
		ManifestSHA256: manifestDigest, ManifestRevision: "1",
	}, wrapSuite)
	if err != nil {
		return store.OfflinePack{}, err
	}
	var envelope []byte
	if wrapSuite == HybridWrapSuite {
		envelope, err = WrapHybridCEK(req.HybridDevicePublicKey, aad, cek)
	} else {
		envelope, err = WrapCEK(req.DevicePublicKey, aad, cek)
	}
	if err != nil {
		return store.OfflinePack{}, err
	}
	envelopeDigest, err := wrappedEnvelopeSHA256ForSuite(wrapSuite, envelope)
	if err != nil {
		return store.OfflinePack{}, err
	}
	// A pre-assigned ID with no pack row may name the directory of a crashed
	// earlier attempt; nothing references it, so start clean.
	if err := os.RemoveAll(packDir); err != nil {
		return store.OfflinePack{}, err
	}
	if err := os.MkdirAll(packDir, 0o700); err != nil {
		return store.OfflinePack{}, err
	}
	keepPackDir := false
	defer func() {
		if !keepPackDir {
			_ = os.RemoveAll(packDir)
		}
	}()
	for i, source := range sources {
		reader, err := s.openPackSource(ctx, scope, source)
		if err != nil {
			return store.OfflinePack{}, err
		}
		path := filepath.Join(packDir, fmt.Sprintf("%04d.bfop", i))
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // validated server-owned pack directory and generated filename
		if err != nil {
			_ = reader.Close()
			return store.OfflinePack{}, err
		}
		digest, err := base64.RawURLEncoding.DecodeString(items[i].SHA256)
		if err != nil {
			_ = file.Close()
			_ = reader.Close()
			return store.OfflinePack{}, err
		}
		s.startWrite(reservation, path, packFileSize(source.size))
		encodeErr := s.encryptItem(file, cek, manifestDigestRaw, uint32(i), source.size, digest, reader)
		// Durable before the catalog row names it.
		var syncErr error
		if encodeErr == nil {
			syncErr = file.Sync()
		}
		closeFileErr := errors.Join(syncErr, file.Close())
		closeReaderErr := reader.Close()
		if closeReaderErr != nil {
			return store.OfflinePack{}, closeReaderErr
		}
		if encodeErr != nil {
			return store.OfflinePack{}, encodeErr
		}
		if closeFileErr != nil {
			return store.OfflinePack{}, closeFileErr
		}
		if err := s.reauthorizeBuildSources(ctx, scope, source); err != nil {
			return store.OfflinePack{}, err
		}
		s.finishWrite(reservation)
		items[i].CiphertextPath = path
		// Sealed: this item's transcode is no longer needed, so the build's
		// peak disk use is one staged item beyond the sealed ones.
		releaseTranscode(&sources[i])
		progress.step()
	}
	if err := errors.Join(syncDir(packDir), syncDir(s.packRoot)); err != nil {
		return store.OfflinePack{}, err
	}
	scopeTemplate := GrantClaims{
		V: 1, Iss: s.authority.Issuer(), Aud: OfflinePackAudience,
		PackID: string(packID), ProfileID: string(scope.ProfileID), LibraryIDs: libraryIDs,
		DeviceEnrollmentID: string(scope.DeviceID), DeviceKeyThumbprint: deviceKID,
		ManifestRevision: revision, ManifestSHA256: manifestDigest,
		Rights: []string{OfflinePlayRight},
	}
	manifestClaims := ManifestClaims{
		V: binding.V, Iss: binding.Iss, Aud: binding.Aud, PackID: binding.PackID,
		ProfileID: binding.ProfileID, LibraryIDs: binding.LibraryIDs,
		DeviceEnrollmentID: binding.DeviceEnrollmentID, DeviceKeyThumbprint: binding.DeviceKeyThumbprint,
		ManifestRevision: binding.ManifestRevision, ManifestSHA256: manifestDigest,
		GrantScopeSHA256: GrantScopeSHA256(scopeTemplate), PackExpiresAt: binding.PackExpiresAt,
		Items: manifestItems, Wrap: ManifestWrap{
			Suite: wrapSuite, DeviceKID: deviceKID,
			Envelope: base64.RawURLEncoding.EncodeToString(envelope), EnvelopeSHA256: envelopeDigest,
		},
	}
	storeLibraryIDs := make([]store.LibraryID, len(libraryIDs))
	for i := range libraryIDs {
		storeLibraryIDs[i] = store.LibraryID(libraryIDs[i])
	}
	pack := store.OfflinePack{
		ID:                  packID,
		ProfileID:           scope.ProfileID,
		DeviceID:            scope.DeviceID,
		TargetKind:          req.TargetKind,
		TargetRef:           req.TargetRef,
		State:               store.OfflinePackReady,
		BytesTotal:          storageBytesTotal,
		BytesReady:          storageBytesTotal,
		ExpiresAt:           &expiry,
		DeviceEnrollmentID:  string(scope.DeviceID),
		DeviceKeyThumbprint: deviceKID,
		DevicePublicKey:     append([]byte(nil), req.DevicePublicKey...),
		DeviceAttested:      true,
		LibraryIDs:          storeLibraryIDs,
		ManifestRevision:    revision,
		ManifestSHA256:      manifestDigest,
		RevGrant:            1, RevEnrollment: 1, RevProfile: 1, RevLibraryPolicy: 1, RevBackup: 1,
		WrappedCEK:     append([]byte(nil), envelope...),
		OwnerID:        scope.OwnerID,
		ClientKey:      req.ClientKey,
		PackGeneration: req.PackGeneration,
	}
	var created store.OfflinePack
	knownEncrypted := make(map[store.LibraryID]bool)
	for _, source := range sources {
		if source.encrypted {
			knownEncrypted[source.libraryID] = true
		}
	}
	var encryptedLibraries []string
	for _, id := range storeLibraryIDs {
		if knownEncrypted[id] || s.isEncrypted(id) {
			encryptedLibraries = append(encryptedLibraries, string(id))
		}
	}
	err = s.publishStorage(reservation, func() (err error) {
		if len(encryptedLibraries) != 0 {
			if s.commitUnsealed == nil {
				return encryptedBuildRevoked()
			}
			publication := store.OfflinePackPublication{
				SessionID: scope.SessionID,
				Now:       s.now,
				Guard: func(commit func() error) error {
					return s.commitUnsealed(encryptedLibraries, commit)
				},
			}
			created, err = s.store.CreateAuthorizedOfflinePack(ctx, pack, items, now, publication, func() (string, time.Time, error) {
				var revealUntil time.Time
				for _, source := range sources {
					revealExpiry, err := s.authorizeBuildSource(ctx, scope, source.mediaID, source.libraryID)
					if err != nil {
						return "", time.Time{}, fmt.Errorf("offline pack seal stopped: %w: %w", encderiv.ErrRevoked, err)
					}
					if !revealExpiry.IsZero() && (revealUntil.IsZero() || revealExpiry.Before(revealUntil)) {
						revealUntil = revealExpiry
					}
				}
				manifest, err := s.authority.SignManifest(manifestClaims)
				return manifest, revealUntil, err
			})
			if errors.Is(err, store.ErrOfflinePackAuthorizationChanged) {
				err = fmt.Errorf("offline pack seal stopped: %w: %w", encderiv.ErrRevoked, err)
			}
		} else {
			pack.Manifest, err = s.authority.SignManifest(manifestClaims)
			if err != nil {
				return err
			}
			created, err = s.store.CreateOfflinePack(ctx, pack, items, now)
		}
		return err
	})
	if err != nil {
		return store.OfflinePack{}, err
	}
	keepPackDir = true
	return created, nil
}
