// Package graph exposes the generic API contract used by Beamfall clients.
package graph

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/scan"
	schedulepkg "github.com/beamfall/core/internal/schedule"
	"github.com/beamfall/core/internal/sourcehealth"
	"github.com/beamfall/core/internal/stalldiag"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
	"github.com/beamfall/core/internal/workflow/convert"
	"github.com/vektah/gqlparser/v2/ast"
)

// ServerInfo describes the connected Beamfall server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// PlaybackAdjustments advertises the pitch shift and tempo ranges
	// playback info accepts.
	PlaybackAdjustments PlaybackAdjustmentRanges `json:"playbackAdjustments"`
}

// PlaybackAdjustmentRanges is the accepted range of each playback adjustment
// field: a pitch shift in whole semitones and a tempo factor, both inclusive.
type PlaybackAdjustmentRanges struct {
	PitchShiftSemitonesMin int     `json:"pitchShiftSemitonesMin"`
	PitchShiftSemitonesMax int     `json:"pitchShiftSemitonesMax"`
	TempoMin               float64 `json:"tempoMin"`
	TempoMax               float64 `json:"tempoMax"`
}

// playbackAdjustmentRanges reports the ranges the encoder accepts.
func playbackAdjustmentRanges() PlaybackAdjustmentRanges {
	return PlaybackAdjustmentRanges{
		PitchShiftSemitonesMin: ffmpeg.MinPitchShiftSemitones,
		PitchShiftSemitonesMax: ffmpeg.MaxPitchShiftSemitones,
		TempoMin:               ffmpeg.MinTempo,
		TempoMax:               ffmpeg.MaxTempo,
	}
}

// serverVersion is the running server version reported by ServerInfo and used
// as the comparison baseline for the opt-in version check: the release version
// linked into the binary (capabilities.ReleaseVersion, stamped by the release
// pipeline and the Dockerfile; CORE-1096, CORE-1532). An unstamped build
// reports "development", which is deliberately non-numeric so the version
// check never claims an update is available against it.
func serverVersion() string {
	if version := strings.TrimSpace(capabilities.ReleaseVersion); version != "" {
		return version
	}
	return "development"
}

// SessionInfo describes the current server-side session scope. The track
// preference fields mirror the session Profile so clients can pre-select
// audio/subtitle tracks deterministically (session-scoped client overrides
// stay client-side).
type SessionInfo struct {
	ID         string `json:"id"`
	DeviceRole string `json:"deviceRole"`
	ProfileID  string `json:"profileID"`
	Profile    string `json:"profile"`
	Revealed   bool   `json:"revealed"`
	// RevealPinSet reports whether this session's Profile can reveal (an adult
	// Profile with a Restrictions PIN). It never says whether restricted
	// Libraries exist (ADR-0004); clients use it to hide a PIN prompt that
	// cannot succeed (CORE-2462).
	RevealPinSet      bool     `json:"revealPinSet"`
	ExpiresAt         string   `json:"expiresAt,omitempty"`
	AudioLanguages    []string `json:"audioLanguages,omitempty"`
	SubtitleLanguages []string `json:"subtitleLanguages,omitempty"`
	SubtitleMode      string   `json:"subtitleMode,omitempty"`
	PreferSDH         bool     `json:"preferSDH,omitempty"`
}

// SourceItem is one rendered item returned by a Section Source.
type SourceItem struct {
	BrowseTitleKey string            `json:"browseTitleKey,omitempty"`
	ID             string            `json:"id"`
	LibraryID      string            `json:"libraryID,omitempty"`
	Kind           string            `json:"kind"`
	Title          string            `json:"title"`
	Summary        string            `json:"summary,omitempty"`
	ArtworkSlots   map[string]string `json:"artworkSlots,omitempty"`
	// Artwork is present only when the item really has stored artwork —
	// clients render the fallback frame on absence instead of probing
	// by-convention URLs for 404s.
	Artwork *SourceItemArtwork `json:"artwork,omitempty"`
	// Restricted marks that the item's owning Library is restricted (ADR-0004
	// §4 — Library-level granularity, NOT a per-item secret flag). It is
	// emitted ONLY to a Revealed scope; an unrevealed/locked session never
	// receives this key at all (the absence is the privacy enforcement — no
	// count or placement of restricted titles leaks to an unauthorized
	// viewer). With omitempty, even a Revealed response carries the key only on
	// actually-restricted items: ABSENT MEANS false (clients decode missing as
	// not-restricted).
	Restricted bool `json:"restricted,omitempty"`
	// Locked marks that the item is visible but blocked by a certification
	// ceiling whose FilterVisibility is "locked".
	// Clients render a visual lock treatment; the server denies the byte gate.
	// With omitempty, absent means not-locked (most items). NEVER set on
	// restricted-Library items — Restricted and Locked are orthogonal.
	Locked bool `json:"locked,omitempty"`
	// Muted marks that the item is reached by the acting Profile's Per-Profile
	// Mute: it is surfaced on purpose (explicit search, direct
	// navigation) or survives a passive rail via a positive signal (a Favorite-
	// overridden broad-category mute). Clients render a subtle "Muted" badge +
	// inline Unmute control — marked, not hidden, so the state is legible and
	// reversible in place. With omitempty, absent means not-muted (most items).
	// Domain-neutral, named by shape (invariants 1-2); mirrors the Restricted/
	// Locked per-item flag treatment.
	Muted bool `json:"muted,omitempty"`
	// Engagement is the acting Profile's playback state for the item; absent
	// means none. See SourceItemEngagement.
	Engagement *SourceItemEngagement `json:"engagement,omitempty"`
	// MediaClass is a media-kind item's playback class ("audio", "video"), so
	// a client can choose a class-appropriate placeholder for an artwork-less
	// card (CORE-1492). An entity item carries the class its linked Media
	// share, so a container of audio frames its art like its tracks
	// (CORE-2362). Absent for unknown or mixed classes.
	MediaClass string `json:"mediaClass,omitempty"`
	// Year is a Media item's stored year or an Entity card's display year.
	// Absent when no year is known.
	Year int `json:"year,omitempty"`
	// DurationSeconds is a Media item's stored runtime, so a list row can
	// state it without a detail read (CORE-2386). Absent for entities and for
	// Media with no known runtime.
	DurationSeconds int `json:"durationSeconds,omitempty"`
	// Certification and AudienceScore are a media-kind item's display rating
	// (PG-13, TV-MA) and 0-10 audience score from the core-conventional
	// plugin fields, so a card can state them without a detail read
	// (CORE-2398). Each is absent when the item carries none.
	Certification string   `json:"certification,omitempty"`
	AudienceScore *float64 `json:"audienceScore,omitempty"`
	// AudienceScoreLabel names the score's source: the Library plugin's
	// declared label for its score field, per locale. AudienceScoreVotes is
	// the vote count behind it. Each is absent without a score, and the label
	// for a Library whose plugin declares none (CORE-2415).
	AudienceScoreLabel plugin.LocaleString `json:"audienceScoreLabel,omitempty"`
	AudienceScoreVotes int                 `json:"audienceScoreVotes,omitempty"`
	// PlaysAlone is true when the item's Library plugin declares that its
	// Media play alone: a client starts it with a one-item queue and never
	// auto-advances into or out of it. Absent otherwise (CORE-3147).
	PlaysAlone bool `json:"playsAlone,omitempty"`
	// PlaceholderIcon names, from the Library icon vocabulary, the icon the
	// item's Library plugin declares: a client draws it in place of missing
	// artwork instead of its media-class glyph. Absent otherwise (CORE-3336).
	PlaceholderIcon string `json:"placeholderIcon,omitempty"`
	// SelectPlays is true when the item's Library plugin declares that its
	// Media are picked by title to play: a client starts it on Select rather
	// than opening its detail. Absent otherwise (CORE-3307).
	SelectPlays bool `json:"selectPlays,omitempty"`
	// StackCount is the number of photos a stacked photo-timeline card stands
	// for, its own included, on a libraryItems browse asked for stacks.
	// Absent on an unstacked item (CORE-0308).
	StackCount int `json:"stackCount,omitempty"`
	// Byline names the person-archetype Entities linked to audio Media or
	// audio containers, in link order, so a card credits them under its title
	// (CORE-2362). Absent for every other item.
	Byline []string `json:"byline,omitempty"`
	// Subtitle tells a Media item apart from its siblings: the Library
	// plugin's MediaSubtitle template rendered for the item in each locale
	// the template declares (CORE-1226). Core renders it without reading its
	// words. Absent when the plugin declares none or the item has no value.
	Subtitle plugin.LocaleString `json:"subtitle,omitempty"`
	// Sequence and Index are a Media item's stored structural ordinals, so a
	// client can number and order siblings (CORE-2386). Absent when unset.
	Sequence float64 `json:"sequence,omitempty"`
	Index    float64 `json:"index,omitempty"`
	// Container names the outermost container Entity holding a Media item,
	// found through the Library plugin's declared container relations, so a
	// card can name what the item belongs to and group siblings without a
	// detail read (CORE-2524). Absent for entities and for Media no container
	// holds.
	Container *SourceItemContainer `json:"container,omitempty"`
}

// SourceItemContainer is the container Entity a Media item belongs to: its
// id (an Entity id), title and stored poster, when it has one.
type SourceItemContainer struct {
	ID      string             `json:"id"`
	Title   string             `json:"title"`
	Artwork *SourceItemArtwork `json:"artwork,omitempty"`
}

// SourceItemArtwork describes an item's stored artwork. Poster is the
// canonical serve path; clients append the compiled-in derivative bucket
// vocabulary (?bucket=w320/w640/w1280, ADR-0014 §2) — buckets are named by
// shape and never enumerated per item. DominantColor is the poster's most
// common colour as lowercase #rrggbb, for tinting a surface before the poster
// loads; it is omitted when the poster holds no decodable colour.
type SourceItemArtwork struct {
	Poster        string `json:"poster"`
	DominantColor string `json:"dominantColor,omitempty"`
}

// JobInfo describes one durable background job without exposing raw payloads.
// Target names the Library a job works on; it is filled only when the session
// may see that Library's operational detail (see jobNeedsRedaction).
type JobInfo struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Class      string          `json:"class"`
	Status     string          `json:"status"`
	Progress   JobProgressInfo `json:"progress"`
	Attempts   int             `json:"attempts"`
	CreatedAt  string          `json:"createdAt,omitempty"`
	UpdatedAt  string          `json:"updatedAt,omitempty"`
	StartedAt  string          `json:"startedAt,omitempty"`
	FinishedAt string          `json:"finishedAt,omitempty"`
	Error      string          `json:"error,omitempty"`
	Target     *JobTargetInfo  `json:"target,omitempty"`
}

// JobTargetInfo is what a Library-scoped job works on: the Library, the folder
// a scan walks (empty for whole-Library jobs) and whether a scan re-runs
// metadata backfill.
type JobTargetInfo struct {
	LibraryID    string `json:"libraryID"`
	LibraryTitle string `json:"libraryTitle"`
	Root         string `json:"root,omitempty"`
	Backfill     bool   `json:"backfill,omitempty"`
}

// JobProgressInfo describes user-visible job progress.
type JobProgressInfo struct {
	Current int64  `json:"current"`
	Total   int64  `json:"total"`
	Unit    string `json:"unit"`
	Message string `json:"message,omitempty"`
}

// JobEventInfo is one durable job history/log event. Payload is omitted when
// the job targets an unrevealed or unknown Library because future event payloads
// may carry filesystem details.
type JobEventInfo struct {
	ID         string `json:"id"`
	JobID      string `json:"jobID"`
	OccurredAt string `json:"occurredAt"`
	Type       string `json:"type"`
	Payload    string `json:"payload,omitempty"`
}

// OperationsGovernorInfo reports the live resource-governor state behind
// Operations controls: configured generation workers, background CPU budget,
// low-power posture, and whether realtime transcode is preempting generation.
type OperationsGovernorInfo struct {
	Available                     bool `json:"available"`
	GenerationWorkers             int  `json:"generationWorkers"`
	BackgroundCPUBudget           int  `json:"backgroundCPUBudget"`
	ActiveTranscodes              int  `json:"activeTranscodes"`
	ActiveGeneration              int  `json:"activeGeneration"`
	GenerationAllowed             bool `json:"generationAllowed"`
	LowPowerMode                  bool `json:"lowPowerMode"`
	TranscodePreemptingBackground bool `json:"transcodePreemptingBackground"`
}

// GovernorStateInfo is the live per-kind admission state of the resource
// governor (CORE-4040): which background job kinds hold the CPU budget, which
// wait for it and in what order, and how often each has yielded. Admin-only
// and read-only. Available is false when the server runs without a governor.
type GovernorStateInfo struct {
	Available bool                    `json:"available"`
	Kinds     []GovernorKindStateInfo `json:"kinds"`
}

// GovernorKindStateInfo is one background job kind the governor has seen.
// State is "running" (holds a lease), "waiting" (queued for the budget) or
// "idle". WaitingPosition is 1-based and 0 unless waiting; Reason says what
// the waiting kind is held behind: "transcode", "scan", "budget" or "turn".
type GovernorKindStateInfo struct {
	Kind            string  `json:"kind"`
	State           string  `json:"state"`
	Holding         int     `json:"holding"`
	Yields          int     `json:"yields"`
	WaitingPosition int     `json:"waitingPosition"`
	WaitingSince    *string `json:"waitingSince,omitempty"`
	Reason          *string `json:"reason,omitempty"`
}

// GovernorKindStateProvider is the optional per-kind view a governor offers
// beyond GovernorStatusProvider; *governor.Governor satisfies it.
type GovernorKindStateProvider interface {
	KindStates() []governor.KindState
}

// ArtworkLocator reports stored-artwork presence and a cache-busting version
// token per slot; *artwork.Service satisfies it (interface at the consumer —
// graph asks whether a slot exists and, when it does, for its version so the
// emitted URL is content-addressed and caches hard, ADR-0014 §2). ok=false
// means the slot has no stored artwork (omit the URL — reveal-safe). The
// dominant-colour methods report a stored poster's colour as lowercase
// #rrggbb; ok=false means there is no poster or no colour to read from it.
type ArtworkLocator interface {
	ArtworkVersion(id store.MediaID, slot string) (string, bool)
	EntityArtworkVersion(id store.EntityID, slot string) (string, bool)
	DominantColor(id store.MediaID) (string, bool)
	EntityDominantColor(id store.EntityID) (string, bool)
}

// ArtworkBatchLocator is an optional extension of ArtworkLocator that resolves
// every present slot version for a Media item or Entity in one directory read.
type ArtworkBatchLocator interface {
	ArtworkVersions(id store.MediaID) map[string]string
	EntityArtworkVersions(id store.EntityID) map[string]string
}

type ArtworkCandidateFetcher interface {
	FetchResource(ctx context.Context, rawURL string) ([]byte, error)
}

type ArtworkCandidateImporter interface {
	WithArtworkPublication(context.Context, store.MediaID, store.LibraryID, string, string, []byte, bool, func(store.ArtworkFilePublication) error) error
	WithArtworkRevert(context.Context, store.MediaID, store.LibraryID, string, func(ctx context.Context, journal func() (string, error)) error) error
	WithMediaArtworkMutation(context.Context, store.MediaID, func(context.Context) error) error
}

// ScanObserver receives the Library/root pair after a scan enqueue succeeds.
type ScanObserver interface {
	Observe(store.LibraryID, string)
}

// WatchedObserver receives the unwatched→watched transition for a Profile's
// Media. The Scrobble Integration Plugin is the consumer: it
// maps the transition to the Profile's linked, eligible scrobble targets and
// pushes a submission. This is an IN-PROCESS callback seam, NOT a new Core SSE
// event kind — ADR-0040 §2.5 holds (the scrobble plugin "adds no event kinds").
// Nil (the default) means no observer, so a build with the plugin off does
// nothing here. The callback fires only on the TRANSITION (not on every report
// of an already-watched item) so a service is never double-scrobbled by repeated
// position reports past the watched threshold.
type WatchedObserver interface {
	Watched(WatchedTransition)
}

// WatchedTransition is the payload of the unwatched→watched callback. It carries
// the Profile, the watched Media's generic facts (id, Library, class, title,
// year), its External IDs (the scrobble identity handles, resolved by the
// resolver from the store), and the watched instant. It names no domain concept
// — the service-specific mapping lives entirely in the plugin's adapters
// (invariant #1).
type WatchedTransition struct {
	ProfileID   store.ProfileID
	MediaID     store.MediaID
	LibraryID   store.LibraryID
	Class       store.MediaClass
	Title       string
	Year        int
	ExternalIDs []store.MediaExternalID
	// Audio carries optional richer outbound metadata (ADR-0098 area 7) the
	// scrobble plugin attaches to audio submissions: contributor/release display
	// names plus MusicBrainz ids. It is resolved by the OutboundMetadataResolver
	// seam (nil → empty) and is named by SHAPE, not domain — a video transition
	// leaves it zero and the plugin's adapters degrade when it is absent.
	Audio     OutboundAudioMetadata
	WatchedAt time.Time
}

// OutboundAudioMetadata is the generic richer-metadata carrier the watched
// transition hands to the scrobble plugin (ADR-0098 area 7). Core names no
// domain concept here: it is the resolver's job (composition root, driven by
// the activated Music plugin's declared relations/fields) to fill these from
// generic Entity/relation/external-ID reads. All fields are optional.
type OutboundAudioMetadata struct {
	ContributorName string
	ReleaseName     string
	ContributorMBID string
	ReleaseMBID     string
}

// OutboundMetadataResolver resolves the richer outbound audio metadata for a
// watched Media (ADR-0098 area 7). It is an interface-at-consumer seam:
// the composition root supplies it using the activated Music
// plugin's declared relation/field/scheme selectors, so Core hardcodes no
// Music slugs (ADR-0098: "the matcher receives plugin-owned relation
// selectors"). Resolution is best-effort — any miss returns the zero value and
// the submission degrades, never failing the playback report. Nil resolver (the
// default) means no enrichment, preserving the pre-MUSIC-7 behavior.
type OutboundMetadataResolver interface {
	ResolveOutboundAudioMetadata(ctx context.Context, mediaID store.MediaID) OutboundAudioMetadata
}

type LibraryMutationObserver interface {
	LibraryCreated(context.Context, store.LibraryID, []string)
	LibraryRootsChanged(context.Context, store.LibraryID, []string)
	// LibraryDeleted follows a soft delete: the Library's folders must stop
	// being watched and its scan schedule must stop firing.
	LibraryDeleted(context.Context, store.LibraryID)
	// LibraryRestored follows a restore: watching and the scan schedule resume
	// and the Library is rescanned.
	LibraryRestored(context.Context, store.LibraryID)
	// LibraryPurged follows a permanent removal, so state kept outside the
	// catalog for the removed Media and entities can go too.
	LibraryPurged(context.Context, store.LibraryPurge)
	// MediaPurged follows a purge of trashed Media, so state kept outside the
	// catalog for them can go too (CORE-1281).
	MediaPurged(context.Context, []store.MediaID)
}

// SkipDetectionObserver is an optional extension of LibraryMutationObserver:
// the composition root queues the skip-detect sweep when an operator turns
// detection on, so markers appear without a rescan (CORE-3080).
type SkipDetectionObserver interface {
	SkipDetectionEnabled(context.Context, store.LibraryID)
}

type ScheduleUpdater interface {
	Update(context.Context, store.ScheduleID, *store.ScheduleTrigger, *bool) (store.Schedule, error)
}

type JobRunner interface {
	RunOne(context.Context, []store.JobClass, time.Time) (store.Job, error)
}

// RunningJobCanceler is the optional half of a JobRunner that can stop a job's
// handler in this process at once. jobCancel uses it, when the runner has it,
// so a cancelled job stops working now rather than at its next lease renewal.
type RunningJobCanceler interface {
	CancelRunning(store.JobID) bool
}

type GovernorStatusProvider interface {
	GenerationWorkers() int
	BackgroundCPUBudget() int
	ActiveTranscodes() int
	ActiveGeneration() int
	GenerationAllowed() bool
}

// SourceHealthReader reads reachability snapshots by source ID (CORE-4556).
// *sourcehealth.Tracker satisfies this interface directly.
type SourceHealthReader interface {
	Status(id string) sourcehealth.Status
}

// Options carries optional production wiring for NewHandler. Nil interface
// fields preserve the same "capability unavailable" behavior as the zero-value
// Handler wiring used by tests.
type Options struct {
	AuditRecorder           observability.AuditRecorder
	ObservabilityController ObservabilityController
	SuppressedPlugins       []plugin.ID
	// ShippedPlugins is every plugin this server ships, including bundles a
	// Console override keeps out of the live registry. The Console reads it so
	// a deactivated plugin stays listed and can be activated again.
	ShippedPlugins *plugin.Registry
	// IncompatiblePlugins are stored plugins Core keeps but did not load
	// because their SDK range excludes the embedded plugin SDK. The Console
	// lists them inactive with the reason and refuses to activate them.
	IncompatiblePlugins          []plugin.IncompatiblePlugin
	HardwareAcceleration         config.HardwareAccelReport
	Identify                     *identify.Service
	Artwork                      ArtworkLocator
	EntityBrowseSources          map[plugin.ID]map[string][]store.EntityBrowseSource
	EntityGroupRules             map[plugin.ID]map[string]EntityGroupRule
	StreamTokens                 *streamtoken.Service
	ArtworkCandidateFetcher      ArtworkCandidateFetcher
	ArtworkCandidateImporter     ArtworkCandidateImporter
	ScanObserver                 ScanObserver
	LibraryMutationObserver      LibraryMutationObserver
	WatchedObserver              WatchedObserver
	OutboundMetadataResolver     OutboundMetadataResolver
	ScrobbleStatusSource         ScrobbleStatusSource
	ScheduleUpdater              ScheduleUpdater
	JobRunner                    JobRunner
	PlaybackCache                PlaybackCacheController
	Governor                     GovernorStatusProvider
	FeedSearcher                 FeedSearcher
	SubscriptionSeeder           SubscriptionSeeder
	RemoteArtwork                RemoteArtworkRegistrar
	PrePlayPolicy                PrePlayPolicy
	AssetSweep                   func(context.Context)
	SonicAnalysisAvailable       func() bool
	SonicAnalysisSweep           func(context.Context)
	SubscriptionSecrets          SubscriptionSecretStore
	SubscriptionStreamRevoker    SubscriptionStreamRevoker
	ScraperCredentialStore       ScraperCredentialStore
	ScraperCredentialInvalidator ScraperCredentialInvalidator
	PushRegistrar                PushRegistrar
	Conductor                    *conductor.Registry
	QueryEmbedder                QueryEmbedder
	TranscodeTerminator          TranscodeTerminator
	PlaybackObserver             PlaybackObserver
	HostMetrics                  HostMetricsSource
	// StallDiagnosis is the bounded in-memory stall timeline: playback reports
	// feed it, and the admin stall reads analyse it (CORE-3842). Nil means off.
	StallDiagnosis              *stalldiag.Recorder
	TranscodeAdmission          TranscodeCapacityProbe
	UpdateChecker               UpdateChecker
	ServerVersion               string
	WatcherStatus               WatcherStatusProvider
	TranscodeRuntime            TranscodeRuntime
	QBittorrentIngest           QBittorrentIngestProvider
	QBittorrentIngestConfigurer QBittorrentIngestConfigurer
	LiveSourceConfigs           LiveSourceConfigStore
	IntegrationLifecycle        IntegrationLifecycle
	IntegrationActionRunner     integrationhost.ActionRunner
	RemoteAccess                RemoteAccessProvider
	PortMapping                 PortMappingController
	LibEncrypt                  LibEncryptManager
	EncryptedLibraryDBLifecycle EncryptedLibraryDBLifecycle
	EncryptedGeneratedAssets    EncryptedGeneratedAssetRewrapper
	EncryptedArtwork            EncryptedArtworkRewrapper
	EncryptedManagedSubtitles   EncryptedManagedSubtitleRewrapper
	EncryptedDerivativePurgers  []EncryptedDerivativePurger
	ExtensionPusher             ExtensionPusher
	AccessRequestPusher         AccessRequestPusher
	OfflinePacks                OfflinePackService
	// SourceHealth reads per-source reachability state for LibraryInfo (CORE-4556).
	SourceHealth SourceHealthReader
}

// Handler serves the GraphQL HTTP endpoint.
type Handler struct {
	// partyMu serializes Watch Party timeline moves with their fan-out
	// (graph_watchparty.go partyTransition).
	partyMu sync.Mutex
	// leadWatch holds the pending silence check of each playing lead party
	// (graph_groupconductor.go watchLeadLocked). Guarded by partyMu.
	leadWatch map[string]*time.Timer
	// historyDeleteLocks holds one *sync.Mutex per Profile owner: a
	// deleteMyEngagement holds it from its history-token check through the
	// PIN accounting and the token rotation (mydata.go), so a token another
	// deletion rotates in between cannot fail a delete after its PIN attempt
	// was counted.
	historyDeleteLocks sync.Map

	// capabilityRepublish re-publishes the advertised capabilities after a
	// flip (SetCapabilityRepublisher); nil leaves the boot snapshot.
	capabilityRepublish func(context.Context)

	manifest        *manifest.Service
	auth            *auth.Service
	store           *store.Store
	plugins         *plugin.Registry
	identify        *identify.Service
	artwork         ArtworkLocator
	tokens          *streamtoken.Service
	candidateFetch  ArtworkCandidateFetcher
	candidateImport ArtworkCandidateImporter
	scanObserver    ScanObserver
	libraryObserver LibraryMutationObserver
	hardwareAccel   config.HardwareAccelReport

	// Immutable after construction, keyed by plugin ID and Entity kind.
	entityBrowseSources map[plugin.ID]map[string][]store.EntityBrowseSource
	// entityBrowseRules is entityBrowseSources keyed by plugin ID string, as
	// every Source read carries it to the store.
	entityBrowseRules map[string]map[string][]store.EntityBrowseSource
	entityGroupRules  map[plugin.ID]map[string]EntityGroupRule

	// Immutable after construction, keyed by plugin ID and container kind.
	engagementContainers map[store.EngagementContainerKey]store.EngagementContainerRelations
	// containerNests are the activated bundles' declared container nestings,
	// which an item action on a container follows to its parts in a Library
	// of the declaring plugin.
	containerNests []store.ContainerNest

	// transcodeRuntime is the live transcoder wiring the transcode-config
	// resolver reads and applies; liveTranscodeCap is the cap now in force.
	transcodeRuntime TranscodeRuntime
	liveTranscodeCap atomic.Int64
	// transcodeConfigMu serializes a transcode-config write with its live
	// apply, so an older save can never overwrite a newer one in the running
	// transcoder (CORE-1970).
	transcodeConfigMu sync.Mutex
	// scanPreviews holds the single-use rescan preview tokens (CORE-1054).
	scanPreviews scanPreviewTokens
	// mutationAuditAppend is a test seam for mutation audit records.
	// Nil uses store.AppendActivity in production.
	mutationAuditAppend func(context.Context, store.ActivityEntry) error
	// deviceTranscodeSessionIDs lets tests inject a lookup failure after revoke.
	deviceTranscodeSessionIDs func(context.Context, store.DeviceID) ([]store.SessionID, error)
	// audit records every admin-scoped GraphQL operation, including reads and
	// authorization refusals. It never records arguments, values, or error text.
	audit observability.AuditRecorder
	// watchedObserver receives the unwatched→watched transition for the Scrobble
	// Integration Plugin. Nil (the default) leaves the playback
	// path unchanged — the plugin is off.
	watchedObserver WatchedObserver
	// outboundMetadata resolves richer outbound audio metadata for a watched
	// audio Media (ADR-0098 area 7). Nil (the default) → no enrichment.
	outboundMetadata OutboundMetadataResolver
	// scrobbleStatus exposes the Scrobble Integration Plugin's read-only status
	// (dead-letter/skip feeds + configured adapters) for the operator diagnostic
	// surface (ADR-0098 area 7). Nil (the default, plugin off) → empty reads.
	scrobbleStatus  ScrobbleStatusSource
	scheduleUpdater ScheduleUpdater
	jobRunner       JobRunner
	governor        GovernorStatusProvider
	feedSearcher    FeedSearcher
	seeder          SubscriptionSeeder
	remoteArtwork   RemoteArtworkRegistrar
	feedProber      FeedProber
	feedPreviewer   FeedPreviewer
	feedErrorClass  func(error) store.FeedErrorClass
	feedPoller      SubscriptionPoller
	// feedCatalogue overrides the store's feed-catalogue reads and writes;
	// nil uses the store (graph_feeds.go).
	feedCatalogue subscriptionCatalogue

	filePlanMu    sync.Mutex
	filePlanCache map[string]cachedFilePlan
	filePlanOrder []string
	prePlayPolicy PrePlayPolicy
	// playbackCache wires the precomputed-playback-rendition cache controls:
	// explicit operator generation, on-demand eviction, and the
	// cache-health snapshot the Console surfaces. Nil (the default) reports the
	// cache as unconfigured and refuses the write mutations, honest for a build
	// with no cache root/budget set.
	playbackCache PlaybackCacheController
	// assetSweep re-arms Generated Asset generation after Marker mutations
	// (ADR-0033 §4: thumbnails are generated when a Marker is created or its
	// timestamp edited). Nil (the default) disables.
	assetSweep func(context.Context)
	// sonicAnalysisAvailable and sonicAnalysisSweep back the per-Library
	// sonic-analysis toggle (graph_sonic.go). Nil reports analysis
	// unavailable and refuses turning the toggle on.
	sonicAnalysisAvailable func() bool
	sonicAnalysisSweep     func(context.Context)
	// remoteAccess reports direct-HTTPS/ACME + relay carrier status to the
	// manager Console (ADR-0012/0018/0025). Nil (the default) reports both
	// paths disabled — honest for a LAN-only server.
	remoteAccess RemoteAccessProvider
	// portMapping owns automatic router port mapping and the reachability
	// self-test (CORE-1969). Nil (the default) leaves both unavailable.
	portMapping PortMappingController
	// portMappingMu keeps the persisted opt-in and the applied one in step
	// when two toggles race.
	portMappingMu sync.Mutex
	// watcherProvider reports the fsnotify per-Library Watcher state to the
	// manager Console. Nil (the default) reports every Library as
	// unavailable — honest for a build with no Watcher running.
	watcherProvider WatcherStatusProvider
	// qbittorrentIngest reports the qBittorrent ingest config + status feed to
	// the manager Console. Nil (the default) reports ingest disabled.
	qbittorrentIngest QBittorrentIngestProvider
	// qbittorrentConfigurer is the write half of the ingest seam (ADR-0020 §6,
	// FEAT-10): it persists routing + connection, stores the password in the
	// secure store, and reconfigures the running ingestor without a restart. Nil
	// (the default) means the build cannot edit ingest config — the mutation
	// reports it unavailable rather than silently dropping the write.
	qbittorrentConfigurer QBittorrentIngestConfigurer
	// liveSourceConfigs stores live Library source locators in the secret
	// store (ADR-0244 D6); nil means this build cannot edit them.
	liveSourceConfigs LiveSourceConfigStore
	// libraryMediaDir holds the server folders of feed Libraries created
	// without folders (CORE-4017); empty leaves them without folders.
	libraryMediaDir string
	// librarySetupHooks are compiled plugin values keyed by plugin ID that
	// may implement sdk.LibrarySetupValidator or sdk.LibrarySetupApplier
	// (ADR-0248 D3); nil means no plugin adds setup checks or steps.
	librarySetupHooks map[string]any
	// setupCredentialPairs maps a server setup credential's declared ref to
	// the partner ref it must be set with (CORE-4277); nil means none pair.
	setupCredentialPairs map[string]string
	// jellyfinCompat stores and applies the compatibility settings
	// (CORE-2683); nil means the build cannot edit them.
	jellyfinCompat JellyfinCompatController
	// queryEmbedder is the read-side seam of the ADR-0041 Enrichment Plugin: it
	// turns a query string into a vector of one EmbeddingKind so Core can run
	// SemanticSearch. It is the symmetric partner of the write-only
	// EmbeddingProvider — the same plugin that produced the indexed vectors must
	// embed the query in the same space. Nil (the default) means no Enrichment
	// Plugin is active, so semantic search is honestly unavailable and search
	// falls back to keyword.
	queryEmbedder QueryEmbedder
	// suppressedPlugins hides plugin-contributed operator surfaces while leaving
	// the registry loaded for local/self-hosted runtime use.
	suppressedPlugins map[plugin.ID]bool
	// shippedPlugins is the Console's view of every shipped plugin; nil means
	// the live registry is the whole set.
	shippedPlugins *plugin.Registry
	// incompatiblePlugins are stored plugins left unloaded by an SDK mismatch.
	incompatiblePlugins []plugin.IncompatiblePlugin
	// transcodeTerminator aborts a Session's in-flight transcodes when its
	// device key is revoked (ADR-0012 §7 — revocation kills live transports, not
	// just future requests). Satisfied by *playback.Sessions. Nil (the default)
	// means no transcoder is wired, so device revocation still blocks future auth
	// and ends the device's event streams (those self-terminate on the next
	// per-event scope re-evaluation), it just has no in-flight transcode to abort.
	transcodeTerminator TranscodeTerminator
	// playbackObserver and hostMetrics feed the Console dashboard: the held
	// playback decision per live session, and the in-memory host sample ring.
	playbackObserver PlaybackObserver
	hostMetrics      HostMetricsSource
	stallDiagnosis   *stalldiag.Recorder
	sourceHealth     SourceHealthReader
	// transcodeAdmission is the join-time capacity probe:
	// acceptWatchParty consults it to tell a joining member whether a transcode-
	// needing client will be degraded to the lowest rung under current server
	// load. Satisfied by *playback.Sessions. Nil (the default) leaves the join
	// unannotated (Degraded=false) — honest for a build with no transcoder.
	transcodeAdmission TranscodeCapacityProbe
	// updateChecker performs the opt-in, default-off version check (ADR-0013
	// §7). Nil (the default) reports the check unavailable — the updateStatus
	// field then honestly mirrors the stored opt-in config with no outbound
	// request. Satisfied by *updatecheck.Service. No telemetry (invariant #5).
	updateChecker UpdateChecker
	// observability flips ADR-0146's local OTel metrics layer at runtime. Nil
	// means the config persists but the running process has no exporter seam.
	observability ObservabilityController
	// serverVersion is the running server version the version check compares
	// against. Empty defaults to the same value ServerInfo reports.
	serverVersion string
	// subscriptionSecrets is the write-side seam for a private feed's
	// Authorization header: the composition root
	// wires in the 0600 secretFiles store. addSubscription writes the secret
	// here keyed by a per-Subscription ref and persists only the ref in the DB;
	// removeSubscription clears it. Nil (the default) means a build with no
	// secure store wired cannot accept a private-feed credential — the mutation
	// rejects an inbound header rather than persisting it plaintext.
	subscriptionSecrets SubscriptionSecretStore
	// subscriptionStreamRevoker drops any in-memory proxy-tee stream
	// registrations and cached credentials when a Subscription is removed.
	subscriptionStreamRevoker SubscriptionStreamRevoker
	// scraperCredentials is the read/write seam for plugin-declared scraper
	// AuthRefs (ADR-0003/0061, invariant #5). It is separate from
	// subscriptionSecrets so callers that only need private-feed writes do not
	// inherit read access.
	scraperCredentials ScraperCredentialStore
	// integrationLifecycle performs ADR-0058 server-owned Integration Worker
	// lifecycle actions (the re-approval-on-permission-expansion rule lives here).
	// The composition root wires it; nil means lifecycle actions that need the
	// controller (apply-update) are unavailable on this server.
	integrationLifecycle IntegrationLifecycle
	// integrationActionRunner dispatches server-declared Plugin Action
	// Descriptors to the worker transport after graph validates the descriptor
	// and its required grants. Nil means run-action is unavailable.
	integrationActionRunner integrationhost.ActionRunner
	// pluginSurfaceService queries and invokes Integration Worker declared
	// generic Viewer surfaces (ADR-0058 / ADR-0241). Nil leaves the surface dormant.
	pluginSurfaceService PluginSurfaceService
	// liveLibraryServer reports whether the live tune path serves a Library;
	// nil keeps the liveLibraries projection empty (CORE-4128).
	liveLibraryServer LiveLibraryServer
	// pluginHotReloader applies staged plugin inventory changes into the live
	// runtime without requiring a server restart.
	pluginHotReloader PluginHotReloader
	// pluginDiagnosticsProvider reports live runtime diagnostics and bounded logs
	// for active sandboxed plugins.
	pluginDiagnosticsProvider PluginDiagnosticsProvider
	// addonManager manages dynamic plugin registries, verified installs,
	// confirmed sideloads, removal staging, and rollback history.
	addonManager *plugin.AddonManager
	// configChangeBus notifies in-process plugin runtimes when scoped plugin
	// config values are persisted or cleared.
	configChangeBus *plugin.ConfigChangeBus
	// scraperCredentialInvalidator clears runtime auth caches after an AuthRef
	// rotates or is disabled. The scrape engine caches login-bearer tokens by
	// endpoint+AuthRef; mutation success must make old tokens stop being reused.
	scraperCredentialInvalidator ScraperCredentialInvalidator
	// scraperExtensions reads the scraper declarations the pinned plugin-sdk
	// does not carry yet (CORE-1127); nil means plugin.ScraperExtensionsOf.
	scraperExtensions func(plugin.ScraperSpec) plugin.ScraperExtensions
	// libEncrypt is the per-Encrypted-Library key model seam (ADR-0045 §2.4,
	// ENC-2): the composition root wires the libencrypt.Manager (over the 0600
	// secretFiles secure store) in here. It provisions the DEK + three wraps,
	// seals/unseals, and surfaces the user-held Recovery Key exactly once. Nil
	// (the default) means key management is unavailable on this build — the
	// provisioning/unseal mutations report it disabled rather than touching keys.
	libEncrypt LibEncryptManager
	// encryptedLibraryDBLifecycle is the ENC-DB-4 store-owned metadata DB
	// lifecycle. When wired, graph seal/unseal status is the combined key+DB
	// lifecycle rather than key-only.
	encryptedLibraryDBLifecycle EncryptedLibraryDBLifecycle
	// encryptedGeneratedAssets rewrites existing fingerprint-keyed Generated
	// Asset ciphertext during encrypted-Library DEK rewrap.
	encryptedGeneratedAssets EncryptedGeneratedAssetRewrapper
	// encryptedArtwork rewrites sealed Media artwork originals during
	// encrypted-Library DEK rewrap (CORE-3761).
	encryptedArtwork EncryptedArtworkRewrapper
	// encryptedManagedSubtitles rewrites downloaded managed subtitles during
	// encrypted-Library DEK rewrap (CORE-3103).
	encryptedManagedSubtitles EncryptedManagedSubtitleRewrapper
	// encryptedDerivativePurgers remove regenerable ciphertext derivative
	// caches during encrypted-Library DEK rewrap.
	encryptedDerivativePurgers []EncryptedDerivativePurger
	// pushRegistrar persists a viewer's device push token at enrollment (ADR-0039
	// §2.5, PUSH-1). The composition root wires in the persisting push.Registrar.
	// Nil (the default) means push-token registration is unavailable on this
	// build — registerDevicePushToken reports it disabled and the client falls
	// back to the polled inbox. The seam takes a token + platform only; the
	// resolver supplies the calling session's own Profile/Device, so a session
	// can never register a token for another device.
	pushRegistrar    PushRegistrar
	webPushPublicKey string
	// extensionPusher fans a parental extension request out to every adult
	// Profile's devices. Nil (the default) or a dormant
	// dispatcher makes the push a no-op — the request, the adults' inbox
	// notifications, and the managed Profile's SSE outcome are unaffected; only
	// the real-time push accelerator is skipped (clients fall back to the polled
	// inbox). The payload carries only {type, eventId} (invariant #5).
	extensionPusher ExtensionPusher
	// accessRequestPusher fans an access request out to every adult Profile's
	// enrolled devices (ADR-0113 §2.2 + ADR-0039 push reuse). Nil (the default)
	// or a dormant dispatcher makes the push a no-op.
	accessRequestPusher AccessRequestPusher
	// conductor is the in-memory Ambient Group Conductor: the
	// ephemeral registry of beat-accurate multi-room audio sync groups. Nil (the
	// default) means the build has no Conductor wired, so the group resolvers
	// report it unavailable. Group state is NEVER persisted (no migration) — it is
	// reassembled on reconnect like the Ambient Queue. Sync signals it produces
	// ride the existing /api/events SSE outbox via store.AppendGroupSyncEvent.
	conductor *conductor.Registry
	// offlinePacks is the generic Offline Pack substrate (ADR-0098 area 6): the
	// composition root wires *offlinepack.Service. Nil (the default) means the
	// build has no pack substrate, so the pack mutations/queries report it
	// unavailable. The Music target resolvers are registered into the service at
	// composition time, so graph stays domain-agnostic — it only builds, lists,
	// revokes, and mints grants for opaque (kind, ref) targets.
	offlinePacks OfflinePackService
	// webhooks is the console webhook manager (CORE-1697). Nil means the build
	// has none, so the webhook fields report it unavailable.
	webhooks WebhookAdmin
	// serverLogSource is the redacted in-memory log tail (CORE-1716). Nil means
	// the server keeps none; the console field then reports it unavailable.
	serverLogSource ServerLogSource
	// agentAccess is the server's ceiling on admin API token tiers
	// (CORE-4044). Below diagnostics the agent fields (agentCatalog,
	// diagnosticsBundle) answer as unknown top-level fields. The zero value is
	// off.
	agentAccess auth.AgentAccess
	// agentAllowProfiles lets diagnosticsBundle carry runtime profiles
	// (CORE-4044). Off by default: a bundle then holds logs and statistics.
	agentAllowProfiles bool
	// restoreStager stages console restores for the next start (CORE-1720).
	// Nil means the build has none; the fields then report it unavailable.
	restoreStager RestoreStager
	// backupKeyEscrow reveals and confirms the backup key (CORE-2032). Nil
	// means nothing is pending.
	backupKeyEscrow BackupKeyEscrow
	// backupOps reads scheduled-backup state and runs restore drills
	// (CORE-0778). Nil means the build has none.
	backupOps BackupOps

	// playbackInvalidationMu guards playbackInvalidation and playbackPaused so
	// periodic playback reports are throttled while pause/finish/end transitions
	// invalidate promptly (CORE-1308).
	playbackInvalidationMu sync.Mutex
	playbackInvalidation   map[store.ProfileID]playbackInvalidationState
	playbackPaused         map[playbackStreamKey]time.Time
	playerPresenceMu       sync.Mutex
	playerStreams          map[store.SessionID]playerStreamPresence
	// liveCursorKey protects the opaque, process-local Live Source page cursors
	// and scoped freshness validators (CORE-248). Restarting Core
	// deliberately invalidates outstanding short-lived cursors; clients safely
	// restart from the first page.
	liveCursorKey [32]byte
	// livePageSlots bounds concurrent lineup/guide work so slow consumers
	// cannot multiply SQLite and JSON allocations without limit.
	livePageSlots   chan struct{}
	nowFunc         func() time.Time
	afterFunc       func(time.Duration, func()) func() bool
	lyricsProviders []lyrics.Provider
}

// OfflinePackService is the consumer-side seam for the Offline Pack substrate
// (ADR-0098 area 6), satisfied by *offlinepack.Service. Targets are opaque
// (kind, ref) pairs the registered resolvers interpret; graph never names a
// music kind, keeping the wire surface domain-agnostic.
type OfflinePackService interface {
	BuildPack(ctx context.Context, scope auth.Scope, req offlinepack.BuildPackRequest) (store.OfflinePack, error)
	AdmitBuild(ctx context.Context, scope auth.Scope, req offlinepack.BuildPackRequest) error
	// Estimate sizes a target per quality without building (CORE-4173).
	Estimate(ctx context.Context, scope auth.Scope, req offlinepack.BuildPackRequest) (offlinepack.PackEstimate, error)
	WithRegisteredDeviceKey(deviceID store.DeviceID, req offlinepack.BuildPackRequest) offlinepack.BuildPackRequest
	Revoke(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePack, error)
	Pack(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePack, error)
	Packs(ctx context.Context, profileID store.ProfileID) ([]store.OfflinePack, error)
	// PackList reads the pending builds, packs and pack generation as one
	// snapshot (CORE-3620, C9).
	PackList(ctx context.Context, profileID store.ProfileID) (store.OfflinePackList, error)
	SyncProgress(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, bytesReady, bytesTotal int64) (store.OfflinePack, error)
	IssuePackGrant(ctx context.Context, scope auth.Scope, id store.OfflinePackID) (string, error)
	IssueDownloadGrant(ctx context.Context, scope auth.Scope, target store.OfflinePackDownloadTarget) (string, time.Time, error)
	// Background builds that have not sealed yet (CORE-1743).
	TrackBuild(ctx context.Context, payload []byte) (store.OfflinePackBuild, error)
	Builds(ctx context.Context, profileID store.ProfileID) ([]store.OfflinePackBuild, error)
	BuildTranscodeSpeed(id store.OfflinePackID) float64
	RetryBuild(ctx context.Context, scope auth.Scope, id store.OfflinePackID) (store.OfflinePackBuild, []byte, error)
	FailBuild(ctx context.Context, id store.OfflinePackID, reason string) error
	DismissBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) error
	CancelBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) error
	// BuildJobCanceled fails the build an operator-cancelled job was running.
	BuildJobCanceled(ctx context.Context, payload []byte) error
	// InvalidateDevice bumps rev_enrollment and reclaims files for a revoked device.
	InvalidateDevice(ctx context.Context, deviceID store.DeviceID) error
	// InvalidateProfile bumps rev_profile and reclaims files for a disabled profile.
	InvalidateProfile(ctx context.Context, profileID store.ProfileID) error
}

// SetOfflinePacks wires the Offline Pack substrate (ADR-0098 area 6).
func (h *Handler) SetOfflinePacks(svc OfflinePackService) {
	h.offlinePacks = svc
}

// SetAddonManager wires the dynamic plugin registry, catalog install, and
// rollback manager on Handler.
func (h *Handler) SetAddonManager(mgr *plugin.AddonManager) {
	h.addonManager = mgr
}

// PluginSurfaceService exposes generic worker-provided Viewer surfaces and
// interactive action execution (ADR-0058 / ADR-0241).
type PluginSurfaceService interface {
	PluginSurfaces(ctx context.Context, placement, locale string, includeAdmin bool) ([]pluginsurface.SurfaceDescriptor, error)
	QueryPluginSurface(ctx context.Context, pluginID string, req pluginsurface.QueryRequest, allowAdmin bool) (pluginsurface.QueryResponse, error)
	InvokePluginSurfaceAction(ctx context.Context, pluginID string, req pluginsurface.ActionRequest, allowAdmin bool) (pluginsurface.ActionResponse, error)
}

// PluginHotReloadResultInfo reports the outcome of applying staged plugin
// inventory changes to the live runtime without restarting the server.
type PluginHotReloadResultInfo struct {
	Applied        bool     `json:"applied"`
	Loaded         []string `json:"loaded"`
	Unloaded       []string `json:"unloaded"`
	Reloaded       []string `json:"reloaded"`
	PendingRestart bool     `json:"pendingRestart"`
}

// PluginDiagnosticLogEntry describes one recent bounded host log emitted by
// a sandboxed plugin.
type PluginDiagnosticLogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
}

// PluginDiagnosticsInfo reports runtime health, call counts, latency, and
// recent bounded logs for one active sandboxed plugin.
type PluginDiagnosticsInfo struct {
	PluginID       string                     `json:"pluginID"`
	Runtime        string                     `json:"runtime"`
	Version        string                     `json:"version,omitempty"`
	LoadedAt       string                     `json:"loadedAt,omitempty"`
	Capabilities   []string                   `json:"capabilities"`
	CallCount      int64                      `json:"callCount"`
	ErrorCount     int64                      `json:"errorCount"`
	LastError      string                     `json:"lastError,omitempty"`
	LastCallAt     string                     `json:"lastCallAt,omitempty"`
	AvgLatencyMS   float64                    `json:"avgLatencyMS"`
	P95LatencyMS   float64                    `json:"p95LatencyMS"`
	LastLatencyMS  float64                    `json:"lastLatencyMS"`
	OutboundCalls  int64                      `json:"outboundCalls"`
	StateOps       int64                      `json:"stateOps"`
	ExtensionCalls int64                      `json:"extensionCalls"`
	CatalogOps     int64                      `json:"catalogOps"`
	PlaybackOps    int64                      `json:"playbackOps"`
	RecentLogs     []PluginDiagnosticLogEntry `json:"recentLogs"`
}

// PluginHotReloader promotes staged plugin inventory changes into the live
// runtime without restarting the server.
type PluginHotReloader interface {
	ApplyStagedPlugins(ctx context.Context) (PluginHotReloadResultInfo, error)
}

// PluginDiagnosticsProvider reports runtime diagnostics for active plugins.
type PluginDiagnosticsProvider interface {
	PluginDiagnostics(ctx context.Context, pluginID string) ([]PluginDiagnosticsInfo, error)
}

// SetPluginHotReloader wires the live plugin hot reloader on Handler.
func (h *Handler) SetPluginHotReloader(reloader PluginHotReloader) {
	h.pluginHotReloader = reloader
}

// SetPluginDiagnosticsProvider wires the live plugin diagnostics provider on Handler.
func (h *Handler) SetPluginDiagnosticsProvider(provider PluginDiagnosticsProvider) {
	h.pluginDiagnosticsProvider = provider
}

// SetConfigChangeBus wires the live plugin config change bus on Handler.
func (h *Handler) SetConfigChangeBus(bus *plugin.ConfigChangeBus) {
	h.configChangeBus = bus
}

// PushRegistrar is the device-push-token registration seam (ADR-0039 §2.5 /
// PUSH-1; interface at the consumer, ADR-0016). The composition root wires in
// the persisting push.Registrar. Register returns push.ErrPushDisabled when
// registration is gated off so the resolver can report "push unavailable"
// honestly. The push token is an opaque routing handle, not an invariant-#5
// secret; the credentials that sign dispatch live in the secure store, never
// here.
type PushRegistrar interface {
	Register(ctx context.Context, deviceID, profileID, platform, token string) error
	Enabled() bool
}

// SubscriptionSecretStore is the secure-store seam for private-feed credentials
// (invariant #5): the composition root wires in the same 0600 secretFiles store
// the scraper AuthRefs and qBittorrent password use. The graph layer writes the
// literal Authorization header here keyed by a per-Subscription ref and persists
// only the ref to the catalog DB; the credential never touches SQLite or a log.
type SubscriptionSecretStore interface {
	// SetSecret stores value under ref, or clears the stored secret when value
	// is empty (a feed switched back to anonymous).
	SetSecret(ref, value string) error
}

// ScraperCredentialStore is the secure-store seam for scraper AuthRefs
// (invariant #5). Secret values live in the composition root's secure store,
// never in GraphQL, SQLite, logs, or activity rows.
type ScraperCredentialStore interface {
	Secret(ref string) (string, error)
	SetSecret(ref, value string) error
}

// ScraperCredentialDisabler is the optional opt-out half of a
// ScraperCredentialStore that can fall back to a credential bundled into the
// build (CORE-1540). DisableSecret removes the owner's secret and stops the
// AuthRef from resolving to the bundled default; SecretDisabled reports that
// state so the Console can surface it. A store without bundled defaults need not
// implement it: disabling then just clears the owner's secret.
type ScraperCredentialDisabler interface {
	DisableSecret(ref string) error
	SecretDisabled(ref string) bool
}

// ScraperCredentialInvalidator clears runtime auth state derived from an AuthRef.
type ScraperCredentialInvalidator interface {
	InvalidateCredential(ref string)
}

// SubscriptionStreamRevoker drops any in-memory proxy-tee stream registrations
// and cached credentials belonging to a removed Subscription.
type SubscriptionStreamRevoker interface {
	RevokeSubscription(id store.SubscriptionID)
}

// UpdateChecker performs the opt-in version check: given the
// opt-in flag, channel, and running version, it returns the comparison result.
// Defined at the consumer (ADR-0016 §seams); *updatecheck.Service satisfies it.
// When disabled it makes NO outbound request (default-off; invariant #5).
type UpdateChecker interface {
	Check(ctx context.Context, enabled bool, channel, currentVersion string) (UpdateStatusInfo, error)
}

// TranscodeTerminator aborts in-flight transcodes for a device, an auth
// Session, or one Session's playback of a Media. Defined at the consumer
// (ADR-0016 §seams), it is satisfied by the playback Sessions manager.
// The methods return counts so mutations can report how many transcodes stopped.
type TranscodeTerminator interface {
	TerminateSession(sessionID store.SessionID) int
	// RevokeDeviceTranscodes detaches and signals transcodes matching the device
	// or any of its session IDs. The returned wait joins their teardown.
	RevokeDeviceTranscodes(deviceID store.DeviceID, sessionIDs []store.SessionID) (int, func())
	// DetachPlayback detaches one Session's transcodes for one Media and
	// returns a wait that joins their teardown, so a caller can detach under a
	// lock and wait after releasing it.
	DetachPlayback(sessionID store.SessionID, mediaID store.MediaID) (int, func())
}

// TranscodeCapacityProbe reports whether a normal-priority transcode for
// (session, media) could start right now. Defined at the consumer
// (the playback Sessions manager satisfies it via CanAdmitSession). The Watch-
// Party accept path consults it to annotate a join with whether a transcode-
// needing client will be degraded to the lowest rung under current load.
// Advisory only — the authoritative decision is the playbackInfo +
// byte path. Nil leaves the join unannotated (Degraded=false).
type TranscodeCapacityProbe interface {
	CanAdmitSession(sessionID store.SessionID, mediaID store.MediaID) bool
}

// QueryEmbedder turns a search query into an embedding vector for one kind
// (ADR-0041 semantic-search read seam). The active Enrichment Plugin satisfies
// it; Kind reports the embedding kind it indexes so Core scopes SemanticSearch
// to the matching vectors. Available reports whether the embedder can serve a
// query right now (model loaded). Defined at the consumer (ADR-0016 §seams).
type QueryEmbedder interface {
	Kind() store.EmbeddingKind
	Available() bool
	EmbedQuery(ctx context.Context, query string) ([]float32, error)
}

// NewHandler creates a GraphQL handler. plugins may be nil (no overrides).
func NewHandler(manifests *manifest.Service, authService *auth.Service, st *store.Store, plugins *plugin.Registry, options ...Options) *Handler {
	h := &Handler{
		manifest:                  manifests,
		auth:                      authService,
		store:                     st,
		plugins:                   plugins,
		audit:                     observability.NewAuditLogger(nil),
		deviceTranscodeSessionIDs: st.DeviceTranscodeSessionIDs,
	}
	if _, err := rand.Read(h.liveCursorKey[:]); err != nil {
		panic("graph: initialize live page cursor key: " + err.Error())
	}
	h.livePageSlots = make(chan struct{}, livePageMaxConcurrent)
	h.engagementContainers = make(map[store.EngagementContainerKey]store.EngagementContainerRelations)
	for _, id := range plugins.IDs() {
		bundle, _ := plugins.Bundle(id)
		relations := identify.ContainerRelations(bundle)
		h.containerNests = append(h.containerNests, identify.ContainerNestings(string(id), bundle)...)
		for _, kind := range bundle.EntityKinds {
			if kind.Archetype == containerArchetype {
				h.engagementContainers[store.EngagementContainerKey{PluginID: string(id), Kind: kind.Name}] = relations
			}
		}
	}
	if len(options) == 0 {
		return h
	}
	o := options[0]
	if o.AuditRecorder != nil {
		h.audit = o.AuditRecorder
	}
	h.observability = o.ObservabilityController
	if o.ShippedPlugins != nil {
		h.shippedPlugins = o.ShippedPlugins
	}
	h.incompatiblePlugins = append([]plugin.IncompatiblePlugin(nil), o.IncompatiblePlugins...)
	if len(o.SuppressedPlugins) > 0 {
		h.suppressedPlugins = make(map[plugin.ID]bool, len(o.SuppressedPlugins))
		for _, id := range o.SuppressedPlugins {
			if id != "" {
				h.suppressedPlugins[id] = true
			}
		}
	}
	h.hardwareAccel = o.HardwareAcceleration
	h.identify = o.Identify
	h.artwork = o.Artwork
	h.entityBrowseSources = o.EntityBrowseSources
	h.entityBrowseRules = make(map[string]map[string][]store.EntityBrowseSource, len(o.EntityBrowseSources))
	for pluginID, rules := range o.EntityBrowseSources {
		h.entityBrowseRules[string(pluginID)] = rules
	}
	h.entityGroupRules = o.EntityGroupRules
	h.tokens = o.StreamTokens
	h.candidateFetch = o.ArtworkCandidateFetcher
	h.candidateImport = o.ArtworkCandidateImporter
	h.scanObserver = o.ScanObserver
	h.libraryObserver = o.LibraryMutationObserver
	h.watchedObserver = o.WatchedObserver
	h.outboundMetadata = o.OutboundMetadataResolver
	h.scrobbleStatus = o.ScrobbleStatusSource
	h.scheduleUpdater = o.ScheduleUpdater
	h.jobRunner = o.JobRunner
	h.playbackCache = o.PlaybackCache
	h.governor = o.Governor
	h.feedSearcher = o.FeedSearcher
	h.seeder = o.SubscriptionSeeder
	h.remoteArtwork = o.RemoteArtwork
	h.prePlayPolicy = o.PrePlayPolicy
	h.assetSweep = o.AssetSweep
	h.sonicAnalysisAvailable = o.SonicAnalysisAvailable
	h.sonicAnalysisSweep = o.SonicAnalysisSweep
	h.subscriptionSecrets = o.SubscriptionSecrets
	h.subscriptionStreamRevoker = o.SubscriptionStreamRevoker
	h.scraperCredentials = o.ScraperCredentialStore
	h.scraperCredentialInvalidator = o.ScraperCredentialInvalidator
	h.pushRegistrar = o.PushRegistrar
	h.conductor = o.Conductor
	h.queryEmbedder = o.QueryEmbedder
	h.transcodeTerminator = o.TranscodeTerminator
	h.playbackObserver = o.PlaybackObserver
	h.hostMetrics = o.HostMetrics
	h.stallDiagnosis = o.StallDiagnosis
	h.transcodeAdmission = o.TranscodeAdmission
	h.transcodeRuntime = o.TranscodeRuntime
	h.liveTranscodeCap.Store(int64(o.TranscodeRuntime.StartupCap))
	h.updateChecker = o.UpdateChecker
	h.serverVersion = o.ServerVersion
	h.watcherProvider = o.WatcherStatus
	h.qbittorrentIngest = o.QBittorrentIngest
	h.qbittorrentConfigurer = o.QBittorrentIngestConfigurer
	h.liveSourceConfigs = o.LiveSourceConfigs
	h.integrationLifecycle = o.IntegrationLifecycle
	h.integrationActionRunner = o.IntegrationActionRunner
	h.remoteAccess = o.RemoteAccess
	h.portMapping = o.PortMapping
	h.libEncrypt = o.LibEncrypt
	h.encryptedLibraryDBLifecycle = o.EncryptedLibraryDBLifecycle
	h.encryptedGeneratedAssets = o.EncryptedGeneratedAssets
	h.encryptedArtwork = o.EncryptedArtwork
	h.encryptedManagedSubtitles = o.EncryptedManagedSubtitles
	h.encryptedDerivativePurgers = o.EncryptedDerivativePurgers
	h.extensionPusher = o.ExtensionPusher
	h.accessRequestPusher = o.AccessRequestPusher
	h.offlinePacks = o.OfflinePacks
	h.sourceHealth = o.SourceHealth
	return h
}

func (h *Handler) SetAuditRecorder(recorder observability.AuditRecorder) {
	if recorder == nil {
		recorder = observability.NewAuditLogger(nil)
	}
	h.audit = recorder
}

// SetAgentAccess sets the agent API posture from configuration (CORE-4044):
// the ceiling on token tiers, which also decides whether the agent fields
// exist, and whether diagnosticsBundle may carry runtime profiles.
func (h *Handler) SetAgentAccess(access auth.AgentAccess, allowProfiles bool) {
	h.agentAccess = access
	h.agentAllowProfiles = allowProfiles
}

// agentFieldsHidden reports whether the agent fields are absent on this
// server: the build carries no agent API or the operator left it off.
func (h *Handler) agentFieldsHidden() bool {
	return !h.agentAccess.Enabled()
}

// agentAPIFields are the top-level fields that exist only while agent access
// is diagnostics or agent (CORE-4044).
var agentAPIFields = []string{"agentcatalog", "diagnosticsbundle"}

// hiddenAgentField returns the wire name of the first selected agent field
// when those fields are hidden, so the request fails exactly as it would for
// a field the server never had.
func (h *Handler) hiddenAgentField(fields map[string]bool) (string, bool) {
	if !h.agentFieldsHidden() {
		return "", false
	}
	for _, name := range agentAPIFields {
		if fields[name] {
			return fieldHandlerRegistry[name].wireName, true
		}
	}
	return "", false
}

// SetSuppressedPlugins hides plugin-contributed acquisition/configuration
// surfaces. Unknown IDs are harmless; mutation guards report them as unknown.
func (h *Handler) SetSuppressedPlugins(ids []plugin.ID) {
	h.suppressedPlugins = map[plugin.ID]bool{}
	for _, id := range ids {
		if id != "" {
			h.suppressedPlugins[id] = true
		}
	}
}

func (h *Handler) pluginSuppressed(id plugin.ID) bool {
	return h.suppressedPlugins != nil && h.suppressedPlugins[id]
}

// consolePlugins is the registry the Console manages: every plugin this server
// ships, loaded or not. The live registry (h.plugins) holds only active ones.
func (h *Handler) consolePlugins() *plugin.Registry {
	if h.shippedPlugins != nil {
		return h.shippedPlugins
	}
	return h.plugins
}

func (h *Handler) visiblePluginIDs() []plugin.ID {
	return h.unsuppressedPluginIDs(h.plugins)
}

func (h *Handler) unsuppressedPluginIDs(registry *plugin.Registry) []plugin.ID {
	if registry == nil {
		return nil
	}
	ids := []plugin.ID{}
	for _, id := range registry.IDs() {
		if h.pluginSuppressed(id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// SetHardwareAcceleration wires the sanitized startup probe report shown by the
// Console transcode config resolver. The zero value is software-only.
func (h *Handler) SetHardwareAcceleration(report config.HardwareAccelReport) {
	h.hardwareAccel = report
}

// SetIdentify wires the manual-identification service. Nil (the default)
// leaves the identify mutations cleanly unavailable.
func (h *Handler) SetIdentify(service *identify.Service) {
	h.identify = service
}

// SetArtwork wires artwork-presence reporting on SourceItems. Nil (the
// default) honestly omits the artwork field rather than guessing.
func (h *Handler) SetArtwork(locator ArtworkLocator) {
	h.artwork = locator
}

func (h *Handler) SetStreamTokens(tokens *streamtoken.Service) {
	h.tokens = tokens
}

func (h *Handler) SetArtworkCandidateServices(fetcher ArtworkCandidateFetcher, importer ArtworkCandidateImporter) {
	h.candidateFetch = fetcher
	h.candidateImport = importer
}

// SetScanObserver wires the watcher accelerator. Nil (the default) leaves
// scan enqueueing as the only trigger source.
func (h *Handler) SetScanObserver(observer ScanObserver) {
	h.scanObserver = observer
}

// SetWatchedObserver wires the Scrobble Integration Plugin's watched-transition
// consumer. Nil (the default) leaves the playback path silent.
func (h *Handler) SetWatchedObserver(observer WatchedObserver) {
	h.watchedObserver = observer
}

// SetOutboundMetadataResolver wires the richer-outbound-audio-metadata resolver
// (ADR-0098 area 7). Nil leaves submissions un-enriched (metadata degrades).
func (h *Handler) SetOutboundMetadataResolver(resolver OutboundMetadataResolver) {
	h.outboundMetadata = resolver
}

// SetScrobbleStatusSource wires the Scrobble Integration Plugin's read-only
// status source (ADR-0098 area 7). Nil leaves the status reads empty.
func (h *Handler) SetScrobbleStatusSource(source ScrobbleStatusSource) {
	h.scrobbleStatus = source
}

func (h *Handler) SetJobRunner(runner JobRunner) {
	h.jobRunner = runner
}

// SetPlaybackCache wires the precomputed-playback-rendition cache controller.
// Nil (the default) leaves the Console cache controls reporting the
// cache unconfigured and refusing the generation/eviction mutations.
func (h *Handler) SetPlaybackCache(controller PlaybackCacheController) {
	h.playbackCache = controller
}

func (h *Handler) SetGovernor(provider GovernorStatusProvider) {
	h.governor = provider
}

type FeedSearchResult struct {
	Title       string `json:"title"`
	FeedURL     string `json:"feedURL"`
	ArtworkURL  string `json:"artworkURL"`
	Description string `json:"description"`
}

type FeedSearcher interface {
	SearchFeeds(context.Context, string) ([]FeedSearchResult, error)
}

// FeedDirectoryNoticer is the optional half of a FeedSearcher that reports a
// keyed directory it stopped using, such as a revoked or rate-limited
// Podcast Index key (CORE-3005). The Console shows each notice as a status
// row of the plugin it names. A notice never carries a credential.
type FeedDirectoryNoticer interface {
	DirectoryNotices() []FeedDirectoryNotice
}

// FeedDirectoryNotice is one degraded directory: the owning plugin, a stable
// row ID, a display label, a status state and a short operator-facing detail.
type FeedDirectoryNotice struct {
	PluginID string
	ID       string
	Label    plugin.LocaleString
	State    string
	Detail   string
}

// ErrFeedSearchThrottled reports that the directory could not admit a request.
var ErrFeedSearchThrottled = clientError("feed search throttled")

// ErrFeedSearchInvalidURL reports a malformed URL entered for feed discovery.
var ErrFeedSearchInvalidURL = clientError("invalid feed discovery URL")

type feedSearchFunc func(context.Context, string) ([]FeedSearchResult, error)

func (fn feedSearchFunc) SearchFeeds(ctx context.Context, query string) ([]FeedSearchResult, error) {
	return fn(ctx, query)
}

func (h *Handler) SetFeedSearcher(searcher FeedSearcher) {
	h.feedSearcher = searcher
}

// SetAssetSweep wires the callback run after Marker create/update so Marker
// thumbnails regenerate.
func (h *Handler) SetAssetSweep(fn func(context.Context)) {
	h.assetSweep = fn
}

// SetSubscriptionSecrets wires the secure-store seam for private-feed
// credentials (invariant #5). Nil (the default) means an inbound private-feed
// Authorization header is rejected rather than persisted plaintext.
func (h *Handler) SetSubscriptionSecrets(store SubscriptionSecretStore) {
	h.subscriptionSecrets = store
}

// SetSubscriptionStreamRevoker wires proxy-tee stream revocation on
// Subscription removal so cached credentials stop being sent for unexpired tokens.
func (h *Handler) SetSubscriptionStreamRevoker(revoker SubscriptionStreamRevoker) {
	h.subscriptionStreamRevoker = revoker
}

// SetScraperCredentialStore wires the secure-store seam for plugin-declared
// scraper AuthRefs. Nil reports credentials unavailable without leaking secrets.
func (h *Handler) SetScraperCredentialStore(store ScraperCredentialStore) {
	h.scraperCredentials = store
}

// SetScraperCredentialInvalidator wires runtime credential-cache invalidation.
func (h *Handler) SetScraperCredentialInvalidator(invalidator ScraperCredentialInvalidator) {
	h.scraperCredentialInvalidator = invalidator
}

// SetPushRegistrar wires the device-push-token registration seam (ADR-0039 §2.5,
// PUSH-1). Nil (the default) leaves registerDevicePushToken cleanly unavailable —
// the mutation reports push disabled and clients fall back to the polled inbox.
func (h *Handler) SetPushRegistrar(r PushRegistrar) {
	h.pushRegistrar = r
}

// SetConductor wires the in-memory Ambient Group Conductor.
// Nil (the default) leaves the group resolvers cleanly unavailable — formGroup
// and friends report "group conductor unavailable". The Registry is ephemeral;
// nothing it holds is persisted, so wiring it adds no storage and no migration.
func (h *Handler) SetConductor(r *conductor.Registry) {
	h.conductor = r
}

// SetQueryEmbedder wires the ADR-0041 Enrichment Plugin's query-embedding seam.
// Nil (the default) leaves semantic search unavailable — search runs keyword-only
// and the capability endpoint reports the plugin absent.
func (h *Handler) SetQueryEmbedder(embedder QueryEmbedder) {
	h.queryEmbedder = embedder
}

// SetTranscodeTerminator wires the playback session-termination seam so device
// revocation can abort the revoked device's in-flight transcodes.
// Nil (the default) leaves transcode-abort a no-op — revocation still ends the
// device's auth and event streams.
func (h *Handler) SetTranscodeTerminator(t TranscodeTerminator) {
	h.transcodeTerminator = t
}

// SetTranscodeAdmission wires the join-time transcode-capacity probe (ADR-0010
// §6; PANEL-16) so acceptWatchParty can tell a joining member whether a
// transcode-needing client will be degraded to the lowest rung under current
// load. Nil (the default) leaves the join unannotated (Degraded=false).
func (h *Handler) SetTranscodeAdmission(p TranscodeCapacityProbe) {
	h.transcodeAdmission = p
}

// SetUpdateChecker wires the opt-in version-check service and the
// running server version it compares against. Nil checker (the default) leaves
// updateStatus reporting the stored opt-in config with no latest-version probe.
func (h *Handler) SetUpdateChecker(checker UpdateChecker, serverVersion string) {
	h.updateChecker = checker
	h.serverVersion = serverVersion
}

// sourceItem maps one store item onto the wire shape, attaching artwork only
// when a poster really exists. The item is already reveal-filtered by the
// store read, so presence here leaks nothing the response doesn't.
//
// revealed gates the Restricted flag: it is set on the wire ONLY for a Revealed
// scope. An unrevealed/locked caller passes revealed=false and the field stays
// absent (ADR-0004 — no restricted count/placement signal reaches a locked
// session). Locked sessions are never served restricted-Library items anyway,
// so item.Restricted is false for them regardless; gating here is belt-and-
// suspenders against any future caller that forgets the upstream filter.
// item.Locked is propagated unconditionally: the client needs to know whether
// to render the lock treatment, and locked items are always visible to the scope
// that receives them (the byte gate is server-side, not UI-side).
// annotateCards sets the per-item fields a card renders that the feed query
// does not carry: each media item's class (for its placeholder), its
// container, and the acting Profile's engagement.
func (h *Handler) annotateCards(ctx context.Context, scope auth.Scope, items []store.SourceItem) error {
	return h.annotateCardsForProfile(ctx, scope.ProfileID, scope.LibraryFilter(), items, true)
}

func (h *Handler) annotateCardsForProfile(ctx context.Context, profileID store.ProfileID, filter store.LibraryFilter, items []store.SourceItem, useReleaseYear bool) error {
	if err := h.store.AnnotateMediaClass(ctx, items); err != nil {
		return err
	}
	if err := h.annotateBylines(ctx, filter, items, useReleaseYear); err != nil {
		return err
	}
	if err := h.annotateContainers(ctx, filter, items); err != nil {
		return err
	}
	if err := h.annotateSubtitles(ctx, items); err != nil {
		return err
	}
	h.annotateScoreLabels(ctx, items)
	h.annotatePlaysAlone(ctx, items)
	h.annotatePlaceholderIcon(ctx, items)
	return h.store.AnnotateEngagement(ctx, profileID, filter, items, h.engagementContainers)
}

// cardBylineArchetype is the Entity archetype whose linked titles an audio
// card names under its title. Core names the archetype, never a plugin kind.
const cardBylineArchetype = "person"

// maxCardByline caps how many names one card credits.
const maxCardByline = 3

// annotateBylines credits audio Media and audio containers from the
// person-archetype Entities linked to them (CORE-2362, CORE-2764). It runs
// after AnnotateMediaClass. Linked Entities share the visible card's Library.
func (h *Handler) annotateBylines(ctx context.Context, filter store.LibraryFilter, items []store.SourceItem, useReleaseYear bool) error {
	var mediaIDs []store.MediaID
	var entityIDs []store.EntityID
	for _, item := range items {
		if item.MediaClass != store.MediaClassAudio {
			continue
		}
		if item.Kind == "entity" {
			if !item.Locked {
				entityIDs = append(entityIDs, store.EntityID(item.ID))
			}
		} else {
			mediaIDs = append(mediaIDs, item.ID)
		}
	}
	links, err := h.store.MediaEntityLinks(ctx, mediaIDs)
	if err != nil {
		return err
	}
	entities, err := h.store.ReadEntityCardDetails(ctx, filter, entityIDs)
	if err != nil {
		return err
	}
	archetypes := map[store.LibraryID]map[string]string{}
	kindsFor := func(libraryID store.LibraryID) map[string]string {
		if kinds, ok := archetypes[libraryID]; ok {
			return kinds
		}
		kinds := map[string]string{}
		if bundle, found := h.libraryBundle(ctx, libraryID); found {
			for _, kind := range bundle.EntityKinds {
				kinds[kind.Name] = kind.Archetype
			}
		}
		archetypes[libraryID] = kinds
		return kinds
	}
	addCredit := func(item *store.SourceItem, archetype, title string) {
		if len(item.Byline) < maxCardByline && archetype == cardBylineArchetype && !slices.Contains(item.Byline, title) {
			item.Byline = append(item.Byline, title)
		}
	}
	for i := range items {
		item := &items[i]
		if item.MediaClass != store.MediaClassAudio {
			continue
		}
		if item.Kind == "entity" {
			detail, ok := entities[store.EntityID(item.ID)]
			if !ok || item.Locked {
				continue
			}
			kinds := kindsFor(detail.LibraryID)
			if kinds[detail.Kind] != "container" {
				continue
			}
			// The album's release date outranks the earliest-track year a
			// shelf query may have set.
			if useReleaseYear && detail.ReleaseYear > 0 {
				item.Year = detail.ReleaseYear
			}
			for _, credit := range detail.Credits {
				addCredit(item, kinds[credit.Kind], credit.Title)
				if len(item.Byline) == maxCardByline {
					break
				}
			}
			continue
		}
		for _, link := range links[item.ID] {
			addCredit(item, kindsFor(link.LibraryID)[link.Kind], link.Title)
			if len(item.Byline) == maxCardByline {
				break
			}
		}
	}
	return nil
}

func basicSourceItem(item store.SourceItem, revealed bool) SourceItem {
	resp := SourceItem{
		ID:                 string(item.ID),
		LibraryID:          string(item.LibraryID),
		Kind:               item.Kind,
		Title:              item.Title,
		Summary:            item.Summary,
		Locked:             item.Locked,
		Muted:              item.Muted,
		Engagement:         sourceItemEngagement(item.Engagement),
		MediaClass:         string(item.MediaClass),
		Year:               item.Year,
		Byline:             item.Byline,
		Subtitle:           plugin.LocaleString(item.Subtitle),
		DurationSeconds:    item.DurationSeconds,
		Sequence:           item.Sequence,
		Index:              item.Index,
		Certification:      item.Certification,
		AudienceScore:      item.AudienceScore,
		AudienceScoreLabel: plugin.LocaleString(item.AudienceScoreLabel),
		AudienceScoreVotes: item.AudienceScoreVotes,
		PlaysAlone:         item.PlaysAlone,
		PlaceholderIcon:    item.PlaceholderIcon,
		SelectPlays:        item.SelectPlays,
		StackCount:         item.StackCount,
	}
	if revealed {
		resp.Restricted = item.Restricted
	}
	return resp
}

func (h *Handler) sourceItem(item store.SourceItem, revealed bool) SourceItem {
	resp := basicSourceItem(item, revealed)
	resp.Container = h.sourceItemContainer(item)
	if h.artwork == nil {
		return resp
	}
	if item.Kind == "entity" {
		resp.ArtworkSlots = h.entityArtworkSlots(store.EntityID(item.ID))
	} else {
		resp.ArtworkSlots = h.mediaArtworkSlots(item.ID)
	}
	// The poster URL is the poster slot's URL; reuse it rather than resolve
	// the poster's version a second time.
	if poster, ok := resp.ArtworkSlots[artwork.SlotPoster]; ok {
		resp.Artwork = &SourceItemArtwork{Poster: poster}
		color, ok := "", false
		if item.Kind == "entity" {
			color, ok = h.artwork.EntityDominantColor(store.EntityID(item.ID))
		} else {
			color, ok = h.artwork.DominantColor(item.ID)
		}
		if ok {
			resp.Artwork.DominantColor = color
		}
	}
	return resp
}

// artworkSlots maps every known slot that has artwork to its versioned URL
// under base, or nil when none does.
func artworkSlots(base string, version func(slot string) (string, bool)) map[string]string {
	var slots map[string]string
	for _, slot := range artwork.KnownSlots {
		if v, ok := version(slot); ok {
			if slots == nil {
				slots = make(map[string]string, len(artwork.KnownSlots))
			}
			slots[slot] = base + "/" + slot + "?v=" + v
		}
	}
	return slots
}

func formatArtworkSlots(base string, versions map[string]string) map[string]string {
	if len(versions) == 0 {
		return nil
	}
	slots := make(map[string]string, len(versions))
	for slot, v := range versions {
		slots[slot] = base + "/" + slot + "?v=" + v
	}
	return slots
}

// maxGraphQLBody caps the GraphQL request document. A GraphQL query/variables
// payload is small; this ceiling stops an unauthenticated client from forcing
// unbounded allocation in the pre-scope decode below (graph.go decodes the body
// before requiresScope/ScopeFromRequest run), a cheap memory-exhaustion DoS.
const maxGraphQLBody = 256 << 10 // 256 KiB

// requestCarriesScopedKey reports whether the request authenticates with a
// scoped developer API key (ADR-0040 §2.2, Bearer bfk_…). It mirrors the
// credential routing in auth.ScopeFromRequest byte for byte, so any request
// that auth would resolve through the scoped-key path is classified the same
// way here. ServeHTTP uses it to force scope resolution for scoped-key
// callers even when the requested fields need no scope, so the surface-level
// refusal covers every scoped key.
func requestCarriesScopedKey(r *http.Request) bool {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(bearer), store.ScopedKeyPrefix)
}

// extensionRequestOnlyOperation reports whether an operation asks for nothing
// but requestExtension or extensionRequest. Only such an operation resolves a
// managed session outside its access schedule (CORE-3794): the viewer whose
// window ended may ask for more time and read the answer, and any other field
// in the same operation keeps the whole operation behind the schedule.
func extensionRequestOnlyOperation(fields map[string]bool) bool {
	if len(fields) == 0 {
		return false
	}
	for name := range fields {
		if name != "requestextension" && name != "extensionrequest" {
			return false
		}
	}
	return true
}

// ServeHTTP implements the starter GraphQL JSON-over-HTTP contract.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Errors and some fields render in the negotiated locale (CORE-2124).
	w.Header().Add("Vary", "Accept-Language")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeGraphError(w, http.StatusMethodNotAllowed, ErrorCodeInvalid, "method not allowed")
		return
	}
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxGraphQLBody)

	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeGraphError(w, http.StatusRequestEntityTooLarge, ErrorCodeInvalid, "request body too large")
			return
		}
		writeGraphError(w, http.StatusBadRequest, ErrorCodeInvalid, "invalid JSON body")
		return
	}
	plan, err := prepareOperation(req)
	if err != nil {
		// Every parse, validation and operation-selection failure is a
		// malformed request, whatever words its message happens to contain.
		writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInvalid, err.Error())}})
		return
	}
	fields := plan.fields()
	if extensionRequestOnlyOperation(fields) {
		r = r.WithContext(auth.WithExtensionRequestOnly(r.Context()))
	}
	if fields["issueofflinepackdownloadgrant"] {
		w.Header().Set("Cache-Control", "no-store")
	}
	privilegedNames := requestedPrivilegedOperationFields(plan)
	var scope auth.Scope
	if requiresScope(fields) || requestCarriesScopedKey(r) {
		scope, err = h.auth.ScopeFromRequest(r.Context(), r)
		if err != nil {
			if auditErr := h.recordPrivilegedAudit(r.Context(), privilegedNames, refusedAuditActor(err), observability.AuditRefused); auditErr != nil {
				slog.Error("privileged refusal audit failed", "error", auditErr)
			}
			if errors.Is(err, auth.ErrProfileMismatch) {
				// The session moved to another Profile after the route's
				// precondition passed (CORE-2923): the same refusal it gives.
				w.Header().Set("Cache-Control", "no-store")
				refusal := newGraphError(errorCode(errProfileMismatch), errProfileMismatch.Error())
				refusal.Extensions.Reason = errorReason(errProfileMismatch)
				writeJSON(w, http.StatusConflict, response{Errors: []graphError{refusal}})
				return
			}
			status, refusal := scopeRefusal(err)
			if requestCarriesScopedKey(r) {
				// This surface refuses scoped keys whatever their Profile's
				// schedule, so the schedule reason belongs to session
				// credentials only; a key keeps the generic refusal.
				status, refusal = invalidSessionRefusal()
			}
			writeJSON(w, status, response{Errors: []graphError{refusal}})
			return
		}
	}
	// With agent access off the agent fields do not exist (CORE-4044). This
	// runs after credential checks so a token above the ceiling gets the
	// refusal that names the setting rather than a missing field.
	if name, hidden := h.hiddenAgentField(fields); hidden {
		writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInvalid, "unknown top-level field(s): "+name)}})
		return
	}
	privilegedActor := privilegedAuditActor(scope)
	// Scoped developer keys belong to the /v1/ surface; the private
	// GraphQL surface refuses them outright, whatever their scope set. Dispatch
	// gates on role — an admin-scoped key resolves manager-class — so without
	// this surface-level refusal a key could invoke manager mutations.
	// Refusing here, before the
	// mutation-audit lifecycle below, keeps the audit trail unambiguous: a
	// refused key never produces an attempt or finished entry. The scope was
	// still resolved above (requestCarriesScopedKey forces it even for fields
	// that need no scope), so the privileged refusal is attributed to the key.
	if scope.IsScopedKey() {
		if auditErr := h.recordPrivilegedAudit(r.Context(), privilegedNames, privilegedActor, observability.AuditRefused); auditErr != nil {
			slog.Error("privileged refusal audit failed", "error", auditErr)
		}
		writeGraphError(w, http.StatusForbidden, ErrorCodeForbidden, "scoped API keys are not accepted here; use the /v1/ developer surface")
		return
	}
	mutationNames := requestedMutationFields(plan)
	privilegedMutationNames := requestedPrivilegedMutationFields(plan)
	operationID := ""
	if len(mutationNames) > 0 {
		if h.store == nil {
			h.recordPrivilegedAuditFailure(r.Context(), privilegedNames, privilegedActor)
			writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInternal, "mutation audit unavailable")}})
			return
		}
		operationID, err = newMutationOperationID()
		if err != nil {
			h.recordPrivilegedAuditFailure(r.Context(), privilegedNames, privilegedActor)
			writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInternal, "mutation audit unavailable")}})
			return
		}
		if err := h.recordPrivilegedAudit(r.Context(), privilegedMutationNames, privilegedActor, observability.AuditAttempt); err != nil {
			slog.Error("privileged mutation attempt audit failed", "error", err)
			writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInternal, "privileged audit unavailable")}})
			return
		}
		if err := h.appendMutationAudit(r.Context(), mutationAuditEntry(scope, operationID+":attempt", store.ActivityMutationAttempt, "graphql:"+strings.Join(mutationNames, ","), operationID)); err != nil {
			h.recordPrivilegedAuditFailure(r.Context(), privilegedNames, privilegedActor)
			writeJSON(w, http.StatusOK, response{Errors: []graphError{newGraphError(ErrorCodeInternal, "mutation audit unavailable")}})
			return
		}
	}
	resp := h.execute(h.withProfileLocale(r, scope), scope, req, plan)
	// Dispatch has run: the outcome records must land even if the client has
	// since gone away, or the trail keeps an attempt with no finish.
	auditCtx, cancelAudit := postDispatchAuditContext(r.Context())
	defer cancelAudit()
	if auditErr := h.recordPrivilegedResults(auditCtx, plan, privilegedActor, resp); auditErr != nil {
		slog.Error("privileged operation audit failed", "error", auditErr)
		// Reads can still fail closed because no durable state changed. Once a
		// mutation resolver returns, replacing its response would falsely imply
		// that dispatch did not happen and invite a destructive/non-idempotent
		// retry. Preserve that known resolver outcome; the durable request
		// lifecycle below records it under the stable operation ID.
		if operationID == "" && !resp.authorizationRefused {
			resp = response{Errors: []graphError{newGraphError(ErrorCodeInternal, "privileged audit unavailable")}}
		}
	}
	if operationID != "" {
		outcome := "success"
		if resp.authorizationRefused {
			outcome = "refused"
		} else if len(resp.Errors) > 0 {
			outcome = "error"
		}
		entry := mutationAuditEntry(scope, operationID+":finished", store.ActivityMutationFinished, "graphql:"+outcome, operationID)
		if err := h.appendMutationAudit(auditCtx, entry); err != nil {
			slog.Error("mutation finish audit append failed", "operation", operationID, "error", err)
		}
	}
	status := http.StatusOK
	if resp.refusalStatus != 0 {
		status = resp.refusalStatus
	}
	writeJSON(w, status, resp)
}

// postDispatchAuditTimeout bounds the outcome records written after dispatch,
// which no longer follow the request's cancellation.
const postDispatchAuditTimeout = 5 * time.Second

// postDispatchAuditContext detaches the post-dispatch audit records from the
// request's cancellation (keeping its values) under a short bound: side
// effects have already run, so a client disconnect must not drop the finish.
func postDispatchAuditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), postDispatchAuditTimeout)
}

func (h *Handler) appendMutationAudit(ctx context.Context, entry store.ActivityEntry) error {
	if h.mutationAuditAppend != nil {
		return h.mutationAuditAppend(ctx, entry)
	}
	return h.store.AppendActivity(ctx, entry)
}

// BeginAuditedCommand opens the transport-independent privileged mutation
// lifecycle. The operator audit and durable actor-attributed attempt must both
// succeed before a caller dispatches side effects.
func (h *Handler) BeginAuditedCommand(ctx context.Context, scope auth.Scope, operation string) (string, error) {
	operationID, err := newMutationOperationID()
	if err != nil {
		return "", err
	}
	actor := privilegedAuditActor(scope)
	if err := h.recordAuditOperation(ctx, operation, actor, observability.AuditAttempt); err != nil {
		return "", err
	}
	entry := mutationAuditEntry(
		scope,
		operationID+":attempt",
		store.ActivityMutationAttempt,
		operation,
		operationID,
	)
	if err := h.appendMutationAudit(ctx, entry); err != nil {
		h.recordAuditOperationFailure(ctx, operation, actor)
		return "", err
	}
	return operationID, nil
}

// FinishAuditedCommand records the final operator and durable mutation outcome
// under the operation ID returned by BeginAuditedCommand. A returned error is
// post-dispatch: callers must preserve the already-known command result rather
// than turning it into a retryable not-executed response.
func (h *Handler) FinishAuditedCommand(
	ctx context.Context,
	scope auth.Scope,
	operation, operationID string,
	outcome observability.AuditOutcome,
) error {
	ctx, cancel := postDispatchAuditContext(ctx)
	defer cancel()
	actor := privilegedAuditActor(scope)
	recorderErr := h.recordAuditOperation(ctx, operation, actor, outcome)
	entry := mutationAuditEntry(
		scope,
		operationID+":finished",
		store.ActivityMutationFinished,
		operation+":"+string(outcome),
		operationID,
	)
	appendErr := h.appendMutationAudit(ctx, entry)
	return errors.Join(recorderErr, appendErr)
}

func requestedMutationFields(plan operationPlan) []string {
	var names []string
	for _, occurrence := range plan.occurrences {
		if mutationFields[occurrence.canonical] {
			names = append(names, occurrence.canonical)
		}
	}
	return names
}

// privilegedAudit reports whether a field leaves an audit record: every Console
// field, and setRevealPin, which needs an Admin Session too but is published at
// session tier, so adding it to adminFields would break the wire contract.
func privilegedAudit(field string) bool {
	return adminFields[field] || field == "setrevealpin"
}

func requestedPrivilegedOperationFields(plan operationPlan) []string {
	var names []string
	for _, occurrence := range plan.occurrences {
		if privilegedAudit(occurrence.canonical) {
			names = append(names, occurrence.canonical)
		}
	}
	return names
}

func requestedPrivilegedMutationFields(plan operationPlan) []string {
	var names []string
	for _, occurrence := range plan.occurrences {
		if privilegedAudit(occurrence.canonical) && mutationFields[occurrence.canonical] {
			names = append(names, occurrence.canonical)
		}
	}
	return names
}

func (h *Handler) recordPrivilegedAudit(ctx context.Context, names []string, actor observability.AuditActor, outcome observability.AuditOutcome) error {
	var errs []error
	for _, name := range names {
		errs = append(errs, h.recordAuditOperation(ctx, "graphql:"+name, actor, outcome))
	}
	return errors.Join(errs...)
}

func (h *Handler) recordAuditOperation(ctx context.Context, operation string, actor observability.AuditActor, outcome observability.AuditOutcome) error {
	recorder := h.audit
	if recorder == nil {
		recorder = observability.NewAuditLogger(nil)
	}
	return recorder.RecordAudit(ctx, observability.AuditRecord{
		Actor:     actor,
		Operation: operation,
		Outcome:   outcome,
	})
}

func (h *Handler) recordAuditOperationFailure(ctx context.Context, operation string, actor observability.AuditActor) {
	if err := h.recordAuditOperation(ctx, operation, actor, observability.AuditError); err != nil {
		slog.Error("privileged operation audit failed", "error", err)
	}
}

func (h *Handler) recordPrivilegedAuditFailure(ctx context.Context, names []string, actor observability.AuditActor) {
	if err := h.recordPrivilegedAudit(ctx, names, actor, observability.AuditError); err != nil {
		slog.Error("privileged operation audit failed", "error", err)
	}
}

func (h *Handler) recordPrivilegedResults(ctx context.Context, plan operationPlan, actor observability.AuditActor, resp response) error {
	var errs []error
	for _, occurrence := range plan.occurrences {
		if !privilegedAudit(occurrence.canonical) {
			continue
		}
		outcome := privilegedOperationOutcome(occurrence.responseKey, resp)
		occurrenceActor := actor
		if effective, ok := resp.privilegedActors[occurrence.responseKey]; ok {
			occurrenceActor = effective
		}
		errs = append(errs, h.recordPrivilegedAudit(ctx, []string{occurrence.canonical}, occurrenceActor, outcome))
	}
	return errors.Join(errs...)
}

func privilegedOperationOutcome(responseKey string, resp response) observability.AuditOutcome {
	if outcome, ok := resp.privilegedOutcomes[responseKey]; ok {
		return outcome
	}
	if resp.authorizationRefused {
		return observability.AuditRefused
	}
	for _, graphErr := range resp.Errors {
		if len(graphErr.Path) == 0 {
			return observability.AuditError
		}
		if graphErr.Path[0] == responseKey {
			return observability.AuditError
		}
	}
	return observability.AuditSuccess
}

func privilegedAuditActor(scope auth.Scope) observability.AuditActor {
	return observability.AuditActor{
		Authenticated: true,
		SessionID:     string(scope.SessionID),
		DeviceID:      string(scope.DeviceID),
		ProfileID:     string(scope.ProfileID),
		APITokenID:    string(scope.APITokenID),
		// The name and tier, never the secret (CORE-4044).
		APITokenName:   scope.APITokenName,
		APITokenAccess: string(scope.APITokenAccess),
		APIKeyID:       string(scope.APIKeyID),
	}
}

// refusedAuditActor attributes a credential refusal. A token refused by the
// agent access ceiling verified its secret, so the record names it (CORE-4044);
// every other refusal stays anonymous.
func refusedAuditActor(err error) observability.AuditActor {
	var refused *auth.AgentAccessRefusedError
	if !errors.As(err, &refused) {
		return observability.AuditActor{}
	}
	return observability.AuditActor{
		APITokenID:     refused.TokenID,
		APITokenName:   refused.TokenName,
		APITokenAccess: string(refused.Tier),
	}
}

func newMutationOperationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "mutation-" + hex.EncodeToString(raw[:]), nil
}

func mutationAuditEntry(scope auth.Scope, id, action, targetType, targetID string) store.ActivityEntry {
	return store.ActivityEntry{
		OperationID: id,
		OccurredAt:  time.Now().UTC(),
		Action:      action,
		SessionID:   scope.SessionID,
		DeviceID:    scope.DeviceID,
		ProfileID:   scope.ProfileID,
		TargetType:  targetType,
		TargetID:    targetID,
		TokenID:     scope.APITokenID,
		APIKeyID:    scope.APIKeyID,
	}
}

func selectedFieldDispatchOrders(fields map[string]bool) fieldDispatchPlan {
	selected := make(map[fieldDispatchOrder]bool)
	for field, requested := range fields {
		if !requested {
			continue
		}
		registered, ok := fieldHandlerRegistry[field]
		if !ok {
			continue
		}
		for _, order := range registered.run {
			selected[order] = true
		}
	}
	orders := make(fieldDispatchPlan, 0, len(selected))
	for order := range selected {
		orders = append(orders, order)
	}
	slices.Sort(orders)
	return orders
}

func (h *Handler) execute(ctx context.Context, scope auth.Scope, req request, plan operationPlan) response {
	out := response{Data: map[string]any{}, privilegedOutcomes: map[string]observability.AuditOutcome{}}
	// Each privileged occurrence is audited under the scope it last ran or
	// was refused under; one never reached keeps the latest scope.
	actors := map[string]observability.AuditActor{}
	finish := func(resp response) response {
		for _, occurrence := range plan.occurrences {
			if _, ok := actors[occurrence.responseKey]; !ok && privilegedAudit(occurrence.canonical) {
				actors[occurrence.responseKey] = privilegedAuditActor(scope)
			}
		}
		resp = completePrivilegedOutcomes(resp, plan, out.privilegedOutcomes)
		resp.privilegedActors = actors
		return resp
	}
	// Authorize the whole operation before any resolver runs. This keeps a later
	// privileged occurrence from turning an earlier mutation into a partial,
	// unauthorized batch.
	for _, occurrence := range plan.occurrences {
		probe := fieldDispatchContext{
			scope:  scope,
			req:    request{Variables: occurrence.input},
			fields: map[string]bool{occurrence.canonical: true},
		}
		for _, order := range selectedFieldDispatchOrders(probe.fields) {
			if resp := authorizeDispatchOrder(&probe, order); len(resp.Errors) > 0 {
				return finish(resp)
			}
		}
	}
	abort := func(resp response, responseKey string) response {
		if out.Extensions != nil && len(out.Extensions.QueueAdds) > 0 {
			// Keep the committed queue pages and receipts on a batch error.
			resp.Data = out.Data
			resp.Extensions = out.Extensions
			resp.Data[responseKey] = nil
			for i := range resp.Errors {
				resp.Errors[i].Path = []string{responseKey}
			}
			resp.Errors = append(out.Errors, resp.Errors...)
		}
		return finish(resp)
	}
	mergeResult := func(occurrence operationOccurrence, res occurrenceResult) (response, bool) {
		if res.hasActor {
			actors[occurrence.responseKey] = res.actor
		}
		for key, outcome := range res.privilegedOutcomes {
			out.privilegedOutcomes[key] = outcome
		}
		if res.abortResp != nil {
			return abort(*res.abortResp, occurrence.responseKey), true
		}
		for key, value := range res.data {
			out.Data[key] = value
		}
		if res.queueAddReceipt != nil {
			if out.Extensions == nil {
				out.Extensions = &GraphQLResponseExtensions{}
			}
			out.Extensions.QueueAdds = append(out.Extensions.QueueAdds, *res.queueAddReceipt)
		}
		out.Errors = append(out.Errors, res.errs...)
		return response{}, false
	}
	if plan.kind == ast.Query && len(plan.occurrences) > 1 {
		results := make([]occurrenceResult, len(plan.occurrences))
		workers := min(maxConcurrentQueryFields, len(plan.occurrences))
		var next atomic.Int64
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for {
					i := int(next.Add(1) - 1)
					if i >= len(plan.occurrences) {
						return
					}
					results[i] = h.executeOccurrence(ctx, scope, req, plan.occurrences[i])
				}
			}()
		}
		wg.Wait()
		for i, occurrence := range plan.occurrences {
			if resp, aborted := mergeResult(occurrence, results[i]); aborted {
				return resp
			}
		}
		return finish(out)
	}
	mutated := false
	for _, occurrence := range plan.occurrences {
		if mutated {
			refreshed, resp := h.reauthorizeAfterMutation(ctx, scope, occurrence)
			if refreshed.SessionID != "" || len(resp.Errors) == 0 {
				scope = refreshed
			}
			if len(resp.Errors) > 0 {
				return abort(resp, occurrence.responseKey)
			}
		}
		if resp, aborted := mergeResult(occurrence, h.executeOccurrence(ctx, scope, req, occurrence)); aborted {
			return resp
		}
		mutated = mutated || mutationFields[occurrence.canonical]
	}
	return finish(out)
}

const maxConcurrentQueryFields = 4

type occurrenceResult struct {
	data               map[string]any
	errs               []graphError
	privilegedOutcomes map[string]observability.AuditOutcome
	queueAddReceipt    *QueueAddReceipt
	abortResp          *response
	hasActor           bool
	actor              observability.AuditActor
}

func (h *Handler) executeOccurrence(ctx context.Context, scope auth.Scope, req request, occurrence operationOccurrence) occurrenceResult {
	var res occurrenceResult
	if privilegedAudit(occurrence.canonical) {
		res.hasActor = true
		res.actor = privilegedAuditActor(scope)
	}
	occurrenceRequest := req
	occurrenceRequest.Variables = occurrence.input
	dispatch := fieldDispatchContext{
		handler:            h,
		ctx:                ctx,
		scope:              scope,
		req:                occurrenceRequest,
		fields:             map[string]bool{occurrence.canonical: true},
		data:               map[string]any{},
		privilegedOutcomes: map[string]observability.AuditOutcome{},
		canonical:          occurrence.canonical,
		responseKey:        occurrence.responseKey,
		selections:         occurrence.selections,
	}
	for _, order := range selectedFieldDispatchOrders(dispatch.fields) {
		resp := fieldDispatchRuns[order](&dispatch)
		if len(resp.Errors) > 0 {
			res.abortResp = &resp
			res.privilegedOutcomes = dispatch.privilegedOutcomes
			return res
		}
	}
	res.data = dispatch.data
	res.errs = dispatch.errs
	res.privilegedOutcomes = dispatch.privilegedOutcomes
	res.queueAddReceipt = dispatch.queueAddReceipt
	return res
}

// reauthorizeAfterMutation re-resolves a session scope after an earlier
// mutation field of the same operation ran, and authorizes the next field
// against it (CORE-0742). A field such as switchProfile, reveal, relock or an
// Admin Session change alters the session's Profile, Library grants, Reveal
// state or Admin authority; every later field must act on that, never on the
// scope resolved when the request arrived. Admin API tokens carry no session
// and cannot change their authority mid-request, so they keep their scope.
func (h *Handler) reauthorizeAfterMutation(ctx context.Context, scope auth.Scope, occurrence operationOccurrence) (auth.Scope, response) {
	if !scope.IsEnrolledDeviceSession() {
		return scope, response{}
	}
	refreshed, err := h.auth.Scope(ctx, scope.SessionID)
	if err != nil {
		status, refusal := scopeRefusal(err)
		resp := response{
			Errors:               []graphError{refusal},
			authorizationRefused: true,
		}
		// The schedule refusal keeps its 403 after a mutation, as at the
		// request gate; every other re-resolution failure stays a 200
		// GraphQL error, as before (CORE-2950).
		if status == http.StatusForbidden {
			resp.refusalStatus = status
		}
		return auth.Scope{}, resp
	}
	probe := fieldDispatchContext{
		scope:  refreshed,
		req:    request{Variables: occurrence.input},
		fields: map[string]bool{occurrence.canonical: true},
	}
	for _, order := range selectedFieldDispatchOrders(probe.fields) {
		if resp := authorizeDispatchOrder(&probe, order); len(resp.Errors) > 0 {
			// The refreshed scope names who was refused, for the audit.
			return refreshed, resp
		}
	}
	return refreshed, response{}
}

func completePrivilegedOutcomes(resp response, plan operationPlan, outcomes map[string]observability.AuditOutcome) response {
	fallback := observability.AuditError
	if resp.authorizationRefused {
		fallback = observability.AuditRefused
	}
	for _, occurrence := range plan.occurrences {
		if !privilegedAudit(occurrence.canonical) {
			continue
		}
		if _, ok := outcomes[occurrence.responseKey]; !ok {
			outcomes[occurrence.responseKey] = fallback
		}
	}
	resp.privilegedOutcomes = outcomes
	return resp
}

// clientError marks an error the client caused — a bad or missing argument,
// or a lookup the client named that doesn't exist. Its stable message travels
// on the wire verbatim. Every other handler error is internal: logged
// server-side and surfaced as a generic "<field> unavailable" (graphFail).
type clientError string

func (e clientError) Error() string { return string(e) }

// graphFailMessage resolves the wire-safe message for one failed top-level
// field: client-caused errors (graph clientError, store ValidationError) carry
// their stable message verbatim; anything else is an internal failure — logged
// here, never leaked to the client. A field cut short because the client
// abandoned the request (ctx is the request context) logs at debug only.
func graphFailMessage(ctx context.Context, field string, err error) string {
	message := field + " unavailable"
	var le *l10n.Error
	var ce clientError
	var ve store.ValidationError
	switch {
	case errors.As(err, &le):
		// Server-localized text (CORE-2102); its code still comes from the
		// English error it wraps.
		message = le.Localize(l10n.FromContext(ctx))
	case errors.As(err, &ce):
		message = string(ce)
	case errors.As(err, &ve):
		message = string(ve)
	case clientCanceled(ctx, err):
		slog.DebugContext(ctx, "graph field ended by client", "field", field, "error", err)
	default:
		slog.ErrorContext(ctx, "graph field failed", "field", field, "error", err)
	}
	return message
}

// clientCanceled reports whether err is the request's own context ending —
// the client disconnected or aborted (the web UI cancels superseded requests
// on purpose) — rather than a server failure.
func clientCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// graphFail resolves the abort-the-batch wire response for one failed top-level
// field. Mutation fields stop the batch on the first error. If a queueAdd
// committed, execute keeps the data already produced. Read fields accumulate
// per-field errors via readField and resolve the rest of the batch.
func graphFail(ctx context.Context, field string, err error) response {
	if auth.AccessScheduleEnded(err) {
		status, refusal := scopeRefusal(err)
		return response{Errors: []graphError{refusal}, authorizationRefused: true, refusalStatus: status}
	}
	return response{Errors: []graphError{fieldGraphError(ctx, field, err)}}
}

// fieldGraphError builds the wire error for one failed field: its code, its
// client-safe message and, where it carries one, its reason.
func fieldGraphError(ctx context.Context, field string, err error) graphError {
	fail := newGraphError(errorCode(err), graphFailMessage(ctx, field, err))
	fail.Extensions.Reason = errorReason(err)
	return fail
}

// readField records one READ field's outcome under M2 partial-success: on
// success it writes data[dataKey]=result; on error it writes data[dataKey]=null
// and appends a {message, path:[field]} entry to errs, leaving the rest of the
// batch to resolve. dataKey is the camelCase wire key (often equal to field;
// "manifest" → "navigationManifest", "clientprefs" → "clientPrefs"). field is
// the wire-safe error attribution. Unlike graphFail it never aborts — a flaky
// or forbidden read no longer blanks an entire batched screen.
func readField[T any](ctx context.Context, data map[string]any, errs *[]graphError, dataKey, errorField, errorPath string, result T, err error) {
	if err != nil {
		data[dataKey] = nil
		fail := fieldGraphError(ctx, errorField, err)
		fail.Path = []string{errorPath}
		*errs = append(*errs, fail)
		return
	}
	data[dataKey] = result
}

// genreRollUp lists a narrowed "all-items" shelf (a genre shelf) by series:
// Media held in a nested container hierarchy a plugin declares come back as
// their top container, so a TV genre shelf lists shows, not episodes. Every
// other feed lists Media as themselves (nil).
func (h *Handler) genreRollUp(kind string, entityFilter *store.EntityFilter) *store.ContainerRollUp {
	if kind != "all-items" || entityFilter == nil || h.plugins == nil {
		return nil
	}
	members, parents := h.plugins.ContainerRollUpRelations()
	direct := h.plugins.ContainerRollUpDirectRelations()
	if (len(members) == 0 || len(parents) == 0) && len(direct) == 0 {
		return nil
	}
	return &store.ContainerRollUp{MemberRelations: members, ParentRelations: parents, DirectRelations: direct}
}

// playedFilterVars reads the History filters for the played Source kinds:
// the search text and the RFC 3339 bounds on the last play, playedAfter
// inclusive and playedBefore exclusive. A malformed bound is a client error
// rather than a silently widened feed.
func playedFilterVars(req request, queryText string) (store.PlayedFilter, error) {
	after, err := playedBound("playedAfter", req.Variables["playedAfter"])
	if err != nil {
		return store.PlayedFilter{}, err
	}
	before, err := playedBound("playedBefore", req.Variables["playedBefore"])
	if err != nil {
		return store.PlayedFilter{}, err
	}
	return store.PlayedFilter{Query: queryText, PlayedAfter: after, PlayedBefore: before}, nil
}

// playedBound parses one RFC 3339 bound to Unix milliseconds; absent, null or
// blank is 0, unbounded; the epoch itself and any non-string value are client
// errors, since 0 means unbounded. Plays
// are stored in whole milliseconds, so a sub-millisecond bound rounds up: the
// inclusive lower bound and the exclusive upper bound both stay exact.
func playedBound(name string, value any) (int64, error) {
	if value == nil {
		return 0, nil
	}
	raw, ok := value.(string)
	if !ok {
		return 0, clientError(name + " must be an RFC 3339 time")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil || at.UnixMilli() <= 0 {
		return 0, clientError(name + " must be an RFC 3339 time")
	}
	ms := at.UnixMilli()
	if at.Nanosecond()%int(time.Millisecond) != 0 {
		ms++
	}
	return ms, nil
}

func (h *Handler) sourceItems(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	// Validate client text before any Library/Section lookup. Apart from
	// avoiding needless catalog work, this makes the bound independent of
	// whether a requested Library is visible to the caller or the store is
	// available during bootstrap.
	queryText, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	if h.store == nil {
		return []SourceItem{}, nil
	}
	reqLibraryIDs, hasLibraryIDs, err := requestedLibraryIDs(req)
	if err != nil {
		return nil, err
	}
	filter := scope.LibraryFilter()
	if hasLibraryIDs {
		var ok bool
		filter, ok = narrowLibraryFilter(filter, reqLibraryIDs)
		if !ok {
			return []SourceItem{}, nil
		}
	}
	grid, err := h.sectionSourceSettings(ctx, filter, req)
	if err != nil {
		return nil, err
	}
	if grid != nil && len(grid.dedupeShelves) > 0 {
		return h.heroSourceItems(ctx, scope, req, filter, queryText, grid)
	}
	return h.resolveSourceItems(ctx, scope, req, filter, queryText, grid, boundedIntVar(req, "limit", 50, 200), nonNegativeIntVar(req, "offset"))
}

// resolveSourceItems evaluates one Source read once the request is validated
// and any addressed Section is bound (grid is nil for an unaddressed read).
func (h *Handler) resolveSourceItems(ctx context.Context, scope auth.Scope, req request, filter store.LibraryFilter, queryText string, grid *gridSourceSettings, limit, offset int) ([]SourceItem, error) {
	var err error
	var settings gridSourceSettings
	if grid != nil {
		settings = *grid
	} else {
		settings = gridSourceSettings{
			source: manifest.SourceSpec{
				Kind:         stringVar(req, "kind"),
				EntityKind:   trimmedVariable(req, "entityKind"),
				CreditRole:   stringVar(req, "creditRole"),
				FieldFilters: anyMapVar(req, "fieldFilters"),
				// An opaque seed is echoed without trimming.
				Seed:  stringVar(req, "seed"),
				Value: sourceValueVar(req),
			},
			progressFilter: stringVar(req, "progressFilter"),
			sort: manifest.SortKeySpec{
				SortKey:        stringVar(req, "sortKey"),
				SortCreditRole: stringVar(req, "sortCreditRole"),
			},
		}
		if raw := stringMapVar(req, "entityFilter"); raw != nil {
			settings.source.EntityFilter = &manifest.EntityFilter{Kind: raw["kind"], Name: raw["name"]}
		}
	}
	source := settings.source
	libraryID := trimmedVariable(req, "libraryID")
	entityID := trimmedVariable(req, "entityID")
	kind := source.Kind
	focusLibrary := kind == manifest.FocusLibrarySource
	if focusLibrary || kind == "home-shelf" || boolVar(req, "home") || boolVar(req, "homeFocus") {
		filter, err = h.homeMediaFilter(ctx, scope, req, filter, source)
		if err != nil {
			return nil, err
		}
		if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
			return []SourceItem{}, nil
		}
	}
	if focusLibrary {
		var ok bool
		if source.Value == "" {
			return []SourceItem{}, nil
		}
		filter, ok = sourceItemsLibraryFilter(filter, store.LibraryID(source.Value))
		if !ok {
			return []SourceItem{}, nil
		}
		// Keep the query aggregate so Home visibility is enforced on the
		// already narrowed Library filter, even for a stale manifest.
		kind, libraryID = "recently-added", ""
	}
	if kind == "entity-media" && entityID == "" {
		return nil, clientError("entityID is required")
	}
	// entityFilter echoes a manifest SourceSpec's entityFilter object back,
	// like fieldFilters. A partial object is a malformed echo and answers
	// with a stable message — silently dropping it would quietly widen a
	// filtered shelf to the whole catalog. A well-formed filter naming an
	// entity that doesn't exist (or is hidden) yields an empty list.
	var entityFilter *store.EntityFilter
	if declared := source.EntityFilter; declared != nil {
		filterKind := strings.TrimSpace(declared.Kind)
		filterName := strings.TrimSpace(declared.Name)
		if filterKind == "" || filterName == "" {
			return nil, clientError("entityFilter requires kind and name")
		}
		entityFilter = &store.EntityFilter{Kind: filterKind, Name: filterName}
	}
	layout := h.layoutSourceOptions(settings)
	// Addressed grids stay on the Source path so the declared predicates and
	// pagination apply to searches as well as to non-search reads.
	if grid == nil && kind == "all-items" && queryText != "" &&
		(layout.ProgressFilter == "" || layout.ProgressFilter == "any") && layout.SortKey == "" {
		mode, err := parseSearchMode(req)
		if err != nil {
			return nil, err
		}
		if mode == SearchModeSemantic || mode == SearchModeAuto {
			semanticFilter, ok := sourceItemsLibraryFilter(filter, store.LibraryID(libraryID))
			if !ok {
				return []SourceItem{}, nil
			}
			available, err := h.semanticAvailable(ctx, semanticFilter)
			if err != nil {
				return nil, err
			}
			if available {
				items, err := h.semanticItems(ctx, scope.ProfileID, semanticFilter, queryText)
				if err == nil {
					out := make([]SourceItem, len(items))
					for i, item := range items {
						out[i] = item.SourceItem
					}
					return out, nil
				}
				if mode == SearchModeSemantic && !errors.Is(err, errQueryEmbeddingUnavailable) {
					return nil, err
				}
			}
			if mode == SearchModeSemantic {
				return []SourceItem{}, nil
			}
		}
	}
	// Only the played kinds take the History bounds; the rest ignore them.
	var played store.PlayedFilter
	if kind == "recently-played" || kind == "most-played" {
		var err error
		if played, err = playedFilterVars(req, queryText); err != nil {
			return nil, err
		}
	}
	if kind == "home-shelf" {
		items, err := h.sourceItemsHomeShelf(ctx, scope, filter, trimmedVariable(req, "value"), limit, offset)
		if err != nil {
			return nil, err
		}
		if err := h.store.AnnotateMuted(ctx, scope.ProfileID, scope.LibraryFilter(), items); err != nil {
			return nil, err
		}
		if err := h.annotateCards(ctx, scope, items); err != nil {
			return nil, err
		}
		resp := make([]SourceItem, len(items))
		for i, item := range items {
			resp[i] = h.sourceItem(item, scope.Revealed)
		}
		return resp, nil
	}
	if kind == "subscription-new" {
		// New entries reach Profiles across Libraries, so a Sealed Library's
		// entries must drop out the moment it seals (CORE-2958).
		sealed, err := h.sealedFilter(ctx, filter)
		if err != nil {
			return nil, err
		}
		filter = sealed
	}
	items, err := h.sourceItemsWithEntityFilters(ctx, filter, req, store.SourceQuery{
		Kind:                  kind,
		Limit:                 limit,
		Offset:                offset,
		ProfileID:             scope.ProfileID,
		Layout:                layout,
		SectionAddressed:      grid != nil,
		Query:                 queryText,
		EntityKind:            source.EntityKind,
		EntityID:              store.EntityID(entityID),
		ExcludeEditionGroupOf: store.MediaID(trimmedVariable(req, "excludeEditionGroupOf")),
		LibraryID:             store.LibraryID(libraryID),
		// home marks an aggregate request as a Home shelf, which leaves out
		// Libraries a manager hid from Home (CORE-2360).
		Home:         focusLibrary || boolVar(req, "home"),
		FieldFilters: source.FieldFilters,
		EntityFilter: entityFilter,
		RollUp:       h.genreRollUp(kind, entityFilter),
		// seed parameterizes the "random" Source kind; an opaque token, not
		// trimmed (distinct seeds must stay distinct). Empty is a valid seed.
		Seed: source.Seed,
		// value selects a valued predicate Source's band (resume-progress /
		// availability, ADR-0052 §2.6); echoed back from the manifest like the
		// other Source parameters. An unrecognized value yields an empty feed.
		Value: source.Value,
		// The History page searches and narrows the played kinds (CORE-3333).
		Played: played,
	})
	if err != nil {
		return nil, err
	}
	// SourceItems already suppressed muted items via the ProfileID predicate; the
	// SURVIVORS still include broad-muted-but-favorited cards (§2.6 positive-signal
	// override) that §2.7 requires badged ("a Favorite-overridden card").
	if err := h.store.AnnotateMuted(ctx, scope.ProfileID, scope.LibraryFilter(), items); err != nil {
		return nil, err
	}
	if err := h.annotateCards(ctx, scope, items); err != nil {
		return nil, err
	}
	resp := make([]SourceItem, len(items))
	for i, item := range items {
		resp[i] = h.sourceItem(item, scope.Revealed)
	}
	return resp, nil
}

func sourceItemsLibraryFilter(filter store.LibraryFilter, libraryID store.LibraryID) (store.LibraryFilter, bool) {
	if libraryID == "" {
		return filter, true
	}
	if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
		return filter, false
	}
	if len(filter.AllowedIDs) > 0 && !slices.Contains(filter.AllowedIDs, libraryID) {
		return filter, false
	}
	filter.AllowedIDs = []store.LibraryID{libraryID}
	return filter, true
}

func requestedLibraryIDs(req request) ([]store.LibraryID, bool, error) {
	v := newVars(req)
	raw, ok := v.StringList("libraryIDs", "library IDs")
	if err := v.Err(); err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	seen := make(map[store.LibraryID]bool, len(raw))
	ids := make([]store.LibraryID, 0, len(raw))
	for _, entry := range raw {
		id := store.LibraryID(strings.TrimSpace(entry))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, true, nil
}

// narrowLibraryFilter restricts base to requested without ever widening grants.
// An explicit empty requested slice closes visibility (returns ok=false).
func narrowLibraryFilter(base store.LibraryFilter, requested []store.LibraryID) (store.LibraryFilter, bool) {
	if len(requested) == 0 {
		return store.LibraryFilter{}, false
	}
	if len(base.AllowedIDs) == 0 {
		if !base.AllLibraries {
			return store.LibraryFilter{}, false
		}
		out := base
		out.AllLibraries = false
		out.AllowedIDs = slices.Clone(requested)
		return out, true
	}
	allowedSet := make(map[store.LibraryID]bool, len(base.AllowedIDs))
	for _, id := range base.AllowedIDs {
		allowedSet[id] = true
	}
	var merged []store.LibraryID
	for _, id := range requested {
		if allowedSet[id] {
			merged = append(merged, id)
		}
	}
	if len(merged) == 0 {
		return store.LibraryFilter{}, false
	}
	out := base
	out.AllowedIDs = merged
	return out, true
}

// ambientQueue assembles the Ambient Queue on demand from the
// Collection/Source the caller names, scoped to the session's revealed view.
// The queue is NOT a persisted server object: it is reassembled from the named
// Source every call — at ambient session start and on every reconnect — so two
// calls with the same arguments each run a fresh Source evaluation (a "random"
// Source reshuffles unless the client pins a Seed). The Reveal contract applies
// in full because assembly rides the same reveal-filtered SourceItems funnel
// every other rail uses: restricted Media is never served to an unrevealed
// ambient session. The Navigation Manifest's "Ambient" entry stores the
// last-used Source reference as client configuration; the server
// holds no ambient-queue state of its own.
//
// It deliberately reuses sourceItems: an Ambient Queue is just a Source feed
// consumed by the ambient posture, not a new query vocabulary.
//
// The Ambient posture reads as a shared screen (CORE-2988): a private
// Collection feeds it only when its owner shared it to Ambient, so a private
// album never surfaces on a screen the household walks past.
func (h *Handler) ambientQueue(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	scope.AmbientPosture = true
	return h.sourceItems(ctx, scope, req)
}

func (h *Handler) jobs(ctx context.Context, scope auth.Scope) ([]JobInfo, error) {
	if h.store == nil {
		return []JobInfo{}, nil
	}
	jobs, err := h.store.ListJobs(ctx)
	if err != nil {
		return nil, err
	}
	titles, err := h.visibleLibraryTitles(ctx, scope)
	if err != nil {
		return nil, err
	}
	var restricted map[store.LibraryID]bool
	if !scope.Revealed {
		restricted = make(map[store.LibraryID]bool)
		allLibs, libErr := h.store.Libraries(ctx, store.LibraryFilter{AllLibraries: true})
		if libErr == nil {
			for _, lib := range allLibs {
				restricted[lib.ID] = lib.IsRestricted
			}
		} else {
			restricted = nil
		}
	}
	resp := make([]JobInfo, len(jobs))
	for i, job := range jobs {
		resp[i] = h.jobInfoWithMaps(ctx, scope, job, titles, restricted)
	}
	return resp, nil
}

func (h *Handler) job(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	if h.store == nil {
		return JobInfo{}, store.ErrJobNotFound
	}
	id := trimmedVariable(req, "id")
	if id == "" {
		return JobInfo{}, clientError(store.ErrJobNotFound.Error())
	}
	job, err := h.store.Job(ctx, store.JobID(id))
	if errors.Is(err, store.ErrJobNotFound) {
		return JobInfo{}, clientError(err.Error())
	}
	if err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, job), nil
}

// defaultJobEventPage is how many of a job's newest events jobEvents returns
// when the reader names no limit.
const defaultJobEventPage = 200

func (h *Handler) jobEvents(ctx context.Context, scope auth.Scope, req request) ([]JobEventInfo, error) {
	if h.store == nil {
		return []JobEventInfo{}, nil
	}
	id := trimmedVariable(req, "id")
	if id == "" {
		return nil, clientError(store.ErrJobNotFound.Error())
	}
	job, err := h.store.Job(ctx, store.JobID(id))
	if errors.Is(err, store.ErrJobNotFound) {
		return nil, clientError(err.Error())
	}
	if err != nil {
		return nil, err
	}
	// The newest page of the history, in time order: a long job's history is
	// bounded per response, and beforeID pages back from the oldest event a
	// reader already has (CORE-2307).
	page := store.JobEventPage{Limit: boundedIntVar(req, "limit", defaultJobEventPage, store.MaxJobEventPage)}
	if before := trimmedVariable(req, "beforeID"); before != "" {
		beforeID, err := strconv.ParseInt(before, 10, 64)
		if err != nil || beforeID <= 0 {
			return nil, clientError("beforeID must be a job event ID")
		}
		page.BeforeID = beforeID
	}
	events, err := h.store.ListJobEventsPage(ctx, store.JobID(id), page)
	if err != nil {
		return nil, err
	}
	redact := h.jobNeedsRedaction(ctx, scope, job)
	resp := make([]JobEventInfo, len(events))
	for i, event := range events {
		resp[i] = JobEventInfo{
			ID:         strconv.FormatInt(event.ID, 10),
			JobID:      string(event.JobID),
			OccurredAt: formatOptionalTime(event.OccurredAt),
			Type:       event.Type,
		}
		if !redact {
			resp[i].Payload = string(event.Payload)
		}
	}
	return resp, nil
}

func (h *Handler) jobCancel(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return JobInfo{}, clientError(store.ErrJobNotFound.Error())
	}
	cancelled, err := h.store.Job(ctx, store.JobID(id))
	if err != nil {
		if errors.Is(err, store.ErrJobNotFound) {
			return JobInfo{}, clientError(err.Error())
		}
		return JobInfo{}, err
	}
	prior, err := h.store.CancelJobWithPrior(ctx, store.JobID(id), time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrJobTerminal) || errors.Is(err, store.ErrJobNotFound) {
			return JobInfo{}, clientError(err.Error())
		}
		return JobInfo{}, err
	}
	// Stop the worker now. Without this it keeps running, child ffmpegs
	// included, until its next lease renewal finds the job cancelled, which
	// can be minutes later (CORE-2394).
	if prior == store.JobStatusRunning {
		if canceler, ok := h.jobRunner.(RunningJobCanceler); ok {
			canceler.CancelRunning(store.JobID(id))
		}
	}
	// A cancelled offline pack build job never finishes its build, so put
	// the build row back to failed (retryable, dismissable) instead of
	// leaving it building with no worker (CORE-1866). A job a worker was
	// running is left to that worker: it fails the build once it has stopped
	// writing the pack folder, so a retry cannot overlap it.
	if cancelled.Kind == offlinepack.BuildJobKind && prior != store.JobStatusRunning && h.offlinePacks != nil {
		if err := h.offlinePacks.BuildJobCanceled(context.WithoutCancel(ctx), cancelled.Payload); err != nil {
			return JobInfo{}, err
		}
	}
	job, err := h.store.Job(ctx, store.JobID(id))
	if err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, job), nil
}

func (h *Handler) jobRetry(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return JobInfo{}, clientError(store.ErrJobNotFound.Error())
	}
	job, err := h.store.Job(ctx, store.JobID(id))
	if errors.Is(err, store.ErrJobNotFound) {
		return JobInfo{}, clientError(err.Error())
	}
	if err != nil {
		return JobInfo{}, err
	}
	if job.Kind == convert.JobKind {
		if err := h.requireWorkflowCapability(ctx, "conversion"); err != nil {
			return JobInfo{}, err
		}
	}
	job, err = h.store.RetryJob(ctx, job.ID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrJobNotTerminal) || errors.Is(err, store.ErrJobNotFound) {
			return JobInfo{}, clientError(err.Error())
		}
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, job), nil
}

// governorState reports the governor's per-kind admission state; kinds come
// back in the governor's order (sorted by kind).
func (h *Handler) governorState() GovernorStateInfo {
	provider, ok := h.governor.(GovernorKindStateProvider)
	if !ok {
		return GovernorStateInfo{Kinds: []GovernorKindStateInfo{}}
	}
	states := provider.KindStates()
	kinds := make([]GovernorKindStateInfo, 0, len(states))
	for _, state := range states {
		info := GovernorKindStateInfo{Kind: state.Kind, State: "idle", Holding: state.Holding, Yields: int(state.Yields), WaitingPosition: state.Position}
		switch {
		case state.Holding > 0:
			info.State = "running"
		case state.Position > 0:
			info.State = "waiting"
		}
		if state.Position > 0 {
			since := state.WaitingSince.UTC().Format(time.RFC3339)
			info.WaitingSince = &since
			if state.Reason != "" {
				reason := string(state.Reason)
				info.Reason = &reason
			}
		}
		kinds = append(kinds, info)
	}
	return GovernorStateInfo{Available: true, Kinds: kinds}
}

func (h *Handler) operationsGovernor(ctx context.Context) (OperationsGovernorInfo, error) {
	if h.governor == nil {
		cfg, err := h.store.ConsoleConfig(ctx)
		if err != nil {
			return OperationsGovernorInfo{}, err
		}
		return OperationsGovernorInfo{
			Available:         false,
			GenerationWorkers: cfg.BackgroundWorkers,
			LowPowerMode:      cfg.BackgroundWorkers <= 1,
		}, nil
	}
	activeTranscodes := h.governor.ActiveTranscodes()
	activeGeneration := h.governor.ActiveGeneration()
	workers := h.governor.GenerationWorkers()
	budget := h.governor.BackgroundCPUBudget()
	return OperationsGovernorInfo{
		Available:                     true,
		GenerationWorkers:             workers,
		BackgroundCPUBudget:           budget,
		ActiveTranscodes:              activeTranscodes,
		ActiveGeneration:              activeGeneration,
		GenerationAllowed:             h.governor.GenerationAllowed(),
		LowPowerMode:                  workers <= 1 && budget <= 1,
		TranscodePreemptingBackground: activeTranscodes > 0 && activeGeneration > 0,
	}, nil
}

const eventsCompactionJobKind = store.JobKind("events-compaction")

func (h *Handler) runJob(ctx context.Context, scope auth.Scope) (JobInfo, error) {
	if h.jobRunner == nil {
		return JobInfo{}, clientError("job runner unavailable")
	}
	job, err := h.jobRunner.RunOne(ctx, []store.JobClass{store.JobClassBackground}, time.Now().UTC())
	if errors.Is(err, store.ErrNoRunnableJob) {
		return JobInfo{}, clientError("no runnable job")
	}
	if err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, job), nil
}

func (h *Handler) runEventsCompaction(ctx context.Context, scope auth.Scope) (JobInfo, error) {
	now := time.Now().UTC()
	job, err := h.store.EnqueueJob(ctx, store.Job{
		Kind:      eventsCompactionJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(eventsCompactionJobKind),
		Payload:   []byte(`{"source":"console"}`),
		CreatedAt: now,
		RunAfter:  now,
	})
	if err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, job), nil
}

// ProfileInfo is the wire shape for a created or updated Profile.
type ProfileInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	LibraryIDs []string `json:"libraryIDs"`
	// MaxConcurrentStreams is null when the Profile has no stream cap.
	MaxConcurrentStreams *int     `json:"maxConcurrentStreams"`
	TranscodeAllowed     bool     `json:"transcodeAllowed"`
	Disabled             bool     `json:"disabled"`
	AudioLanguages       []string `json:"audioLanguages"`
	SubtitleLanguages    []string `json:"subtitleLanguages"`
	SubtitleMode         string   `json:"subtitleMode"`
	PreferSDH            bool     `json:"preferSDH"`
	// RemoteMaxBitrate is the Profile's playback bitrate cap, in bits per
	// second, for requests that do not come from the LAN (CORE-1717). 0
	// means no per-Profile remote cap.
	RemoteMaxBitrate int `json:"remoteMaxBitrate"`
	// CertificationCeilings are the Profile's per-plugin certification
	// ceilings.
	CertificationCeilings []CertificationCeilingInfo `json:"certificationCeilings"`
	// WalkUpEnabled reports whether a Player Profile allows walk-up browsing
	// on bound display Sessions (ADR-0240 D7).
	WalkUpEnabled bool `json:"walkUpEnabled"`
	// PlayerControllers holds the owner-visible controllers policy on a Player
	// Profile (ADR-0240 D4).
	PlayerControllers *PlayerControllersInfo `json:"playerControllers,omitempty"`
}

// CertificationCeilingInfo is the wire shape for one Profile certification
// ceiling.
type CertificationCeilingInfo struct {
	PluginID     string `json:"pluginID"`
	Ceiling      string `json:"ceiling"`
	AllowUnrated bool   `json:"allowUnrated"`
}

func profileInfo(profile store.Profile) ProfileInfo {
	audioLanguages := profile.AudioLanguages
	if audioLanguages == nil {
		audioLanguages = []string{}
	}
	subtitleLanguages := profile.SubtitleLanguages
	if subtitleLanguages == nil {
		subtitleLanguages = []string{}
	}
	ceilings := make([]CertificationCeilingInfo, 0, len(profile.CertificationCeilings))
	for _, ceiling := range profile.CertificationCeilings {
		ceilings = append(ceilings, CertificationCeilingInfo{
			PluginID:     ceiling.PluginID,
			Ceiling:      ceiling.Ceiling,
			AllowUnrated: ceiling.AllowUnrated,
		})
	}
	return ProfileInfo{
		ID:                    string(profile.ID),
		Name:                  profile.Name,
		Kind:                  string(profile.Kind),
		LibraryIDs:            libraryIDs(profile.Library),
		MaxConcurrentStreams:  profile.MaxConcurrentStreams,
		TranscodeAllowed:      profile.TranscodeAllowed,
		Disabled:              profile.Disabled,
		AudioLanguages:        audioLanguages,
		SubtitleLanguages:     subtitleLanguages,
		SubtitleMode:          string(profile.SubtitleMode),
		PreferSDH:             profile.PreferSDH,
		RemoteMaxBitrate:      profile.RemoteMaxBitrate,
		CertificationCeilings: ceilings,
		WalkUpEnabled:         profile.WalkUpEnabled,
	}
}

func libraryIDs(ids []store.LibraryID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}

// ProfileSummary is the wire shape for one profile-picker entry:
// just enough to choose — policy detail stays on the manager shapes. The
// per-plugin certification ceilings ride along so the Console's Enforced
// Filters picker can render and edit them without a second round trip
// (ADR-0028 §5; matches setCertificationCeiling's return shape). The remote
// bitrate cap rides along for the same reason, so the Console's Profile policy
// control can display the stored cap it edits (CORE-1717, CORE-1853); bits per
// second, 0 meaning unlimited. Avatar is the
// Profile's chosen avatar token, empty when it has none; it is opaque to core
// and clients fall back to a generated avatar (CORE-1196). PictureURL is the
// Profile's uploaded picture, empty when it has none; clients display it in place
// of the avatar (CORE-1240).
type ProfileSummary struct {
	ID                    string                     `json:"id"`
	Name                  string                     `json:"name"`
	Kind                  string                     `json:"kind"`
	Avatar                string                     `json:"avatar"`
	PictureURL            string                     `json:"pictureURL"`
	CertificationCeilings []CertificationCeilingInfo `json:"certificationCeilings"`
	RemoteMaxBitrate      int                        `json:"remoteMaxBitrate"`
	// EntryPinSet is true when switching into this Profile needs its entry
	// PIN. An adult Profile without one opens freely and a managed Profile
	// never needs one (owner decision 2026-11-18, CORE-2581).
	EntryPinSet bool `json:"entryPinSet"`
}

// ProfilePinGrid is the four options offered for each entry PIN position, in
// the order up, down, left, right.
type ProfilePinGrid struct {
	Positions [][]string `json:"positions"`
}

// profilePictureURL is the versioned path a client fetches a Profile's
// picture from, empty when the Profile has none (CORE-1240). The version
// prefix bypasses entries cached before compatibility revalidation.
func profilePictureURL(id store.ProfileID, version int64) string {
	if version == 0 {
		return ""
	}
	return "/api/profiles/picture/" + url.PathEscape(string(id)) + "?v=2-" + strconv.FormatInt(version, 10)
}

// profiles lists the Profiles a picker may offer to any session: Profiles
// are not accounts, so the list is not role-gated, and disabled
// Profiles are hidden — they refuse new sessions and profile switches alike.
// The list is in the manager-chosen picker order (CORE-2477).
func (h *Handler) profiles(ctx context.Context) ([]ProfileSummary, error) {
	return h.profileSummaries(ctx, func(profile store.Profile) bool {
		return !profile.Disabled && profile.Kind != store.ProfilePlayer
	})
}

// profileSummaries builds the picker shape for every Profile include accepts,
// in picker order.
func (h *Handler) profileSummaries(ctx context.Context, include func(store.Profile) bool) ([]ProfileSummary, error) {
	all, err := h.store.Profiles(ctx)
	if err != nil {
		return nil, err
	}
	avatars, err := h.store.ProfileAvatars(ctx)
	if err != nil {
		return nil, err
	}
	pictures, err := h.store.ProfilePictureVersions(ctx)
	if err != nil {
		return nil, err
	}
	entryPINs, err := h.store.ProfileEntryPINsSet(ctx)
	if err != nil {
		return nil, err
	}
	summaries := make([]ProfileSummary, 0, len(all))
	for _, profile := range all {
		if !include(profile) {
			continue
		}
		ceilings := make([]CertificationCeilingInfo, 0, len(profile.CertificationCeilings))
		for _, ceiling := range profile.CertificationCeilings {
			ceilings = append(ceilings, CertificationCeilingInfo{
				PluginID:     ceiling.PluginID,
				Ceiling:      ceiling.Ceiling,
				AllowUnrated: ceiling.AllowUnrated,
			})
		}
		summaries = append(summaries, ProfileSummary{
			ID:                    string(profile.ID),
			Name:                  profile.Name,
			Kind:                  string(profile.Kind),
			Avatar:                avatars[profile.ID],
			PictureURL:            profilePictureURL(profile.ID, pictures[profile.ID]),
			CertificationCeilings: ceilings,
			RemoteMaxBitrate:      profile.RemoteMaxBitrate,
			EntryPinSet:           entryPINs[profile.ID],
		})
	}
	return summaries, nil
}

// reorderProfiles sets the order every Profile picker shows (CORE-2477,
// manager-gated in execute) and returns the picker list in that order.
func (h *Handler) reorderProfiles(ctx context.Context, scope auth.Scope, req request) ([]ProfileSummary, error) {
	v := newVars(req)
	raw, ok := v.StringList("profileIDs", "profile IDs")
	if err := v.Err(); err != nil {
		return nil, err
	}
	if !ok || len(raw) == 0 {
		return nil, clientError("profileIDs is required")
	}
	ids := make([]store.ProfileID, 0, len(raw))
	for _, id := range raw {
		ids = append(ids, store.ProfileID(strings.TrimSpace(id)))
	}
	if err := h.store.ReorderProfiles(ctx, ids); err != nil {
		return nil, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityProfileOrder, "profile", "", ""); err != nil {
		return nil, err
	}
	return h.profiles(ctx)
}

// setProfileAvatar sets any Profile's avatar token (CORE-1241,
// manager-gated in execute); a Profile sets its own with setClientPref. An
// empty avatar returns the Profile to its generated avatar.
func (h *Handler) setProfileAvatar(ctx context.Context, scope auth.Scope, req request) (ProfileSummary, error) {
	profileID := trimmedVariable(req, "profileID")
	if profileID == "" {
		return ProfileSummary{}, clientError("profileID is required")
	}
	v := newVars(req)
	avatar, ok := v.String("avatar")
	if err := v.Err(); err != nil {
		return ProfileSummary{}, err
	}
	if !ok {
		return ProfileSummary{}, clientError("avatar is required")
	}
	id := store.ProfileID(profileID)
	if err := h.store.SetClientPref(ctx, id, store.ProfileAvatarPrefKey, strings.TrimSpace(avatar), time.Now()); err != nil {
		return ProfileSummary{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityProfileAvatar, "profile", profileID, ""); err != nil {
		return ProfileSummary{}, err
	}
	summaries, err := h.profileSummaries(ctx, func(profile store.Profile) bool { return profile.ID == id })
	if err != nil {
		return ProfileSummary{}, err
	}
	if len(summaries) == 0 {
		return ProfileSummary{}, clientError("unknown profile")
	}
	return summaries[0], nil
}

// switchProfile rebinds the calling session to another Profile. The rebind
// always relocks server-side (ADR-0004 — Reveal never survives a profile
// switch), and the returned session reflects the new binding so clients can
// re-render without a second round trip.
func (h *Handler) switchProfile(ctx context.Context, scope auth.Scope, req request) (SessionInfo, error) {
	if scope.IsPlayerBound() {
		return SessionInfo{}, clientError("bound player device cannot switch profiles")
	}
	if scope.SessionFixed {
		// A fixed session never changes Profile (CORE-3618, C3); the Device
		// enters another Profile through the session issue route instead.
		return SessionInfo{}, clientError("fixed session cannot switch profiles")
	}
	profileID := trimmedVariable(req, "profileID")
	if profileID == "" {
		return SessionInfo{}, clientError("profileID is required")
	}
	targetID := store.ProfileID(profileID)
	profile, err := h.store.Profile(ctx, targetID)
	if err != nil {
		return SessionInfo{}, err
	}
	if profile.Kind == store.ProfilePlayer {
		return SessionInfo{}, store.ValidationError("profile not found")
	}
	adult := profile.Kind == store.ProfileAdult
	attemptKeys := pinAttemptKeys(targetID, scope.DeviceID)
	now := time.Now().UTC()
	if adult {
		_, lockedUntil, err := h.store.ReserveAuthAttempt(ctx, profileEntryAttemptAction, attemptKeys, now, profileEntryBackoff)
		if err != nil {
			return SessionInfo{}, err
		}
		if !lockedUntil.IsZero() {
			return SessionInfo{}, clientError("profile PIN attempts throttled")
		}
	}
	switchErr := h.store.SetSessionProfileWithEntryPIN(ctx, scope.SessionID, targetID, trimmedVariable(req, "pin"))
	if switchErr == nil && h.transcodeTerminator != nil {
		// Profile switches keep the auth SessionID. Fence its old playback
		// after the new binding is durable and before returning it to clients.
		h.transcodeTerminator.TerminateSession(scope.SessionID)
	}
	if adult && switchErr == nil {
		if recordErr := h.recordPINSuccess(ctx, profileEntryAttemptAction, attemptKeys, now); recordErr != nil {
			slog.Error("profile entry success attempt append failed", "profile", profileID, "error", recordErr)
		}
	}
	if switchErr != nil {
		if errors.Is(switchErr, store.ErrNoProfileEntryPIN) || errors.Is(switchErr, store.ErrProfileEntryPINMismatch) {
			return SessionInfo{}, clientError("profile PIN required")
		}
		if errors.Is(switchErr, store.ErrProfilePINGuessLimit) {
			// Distinct so a client can say this wait is long (CORE-5104).
			return SessionInfo{}, clientError("profile PIN guess limit throttled")
		}
		if errors.Is(switchErr, store.ErrCredentialKDFBusy) || errors.Is(switchErr, store.ErrProfileEntryThrottled) {
			return SessionInfo{}, clientError("profile PIN attempts throttled")
		}
		if errors.Is(switchErr, store.ErrProfileDisabled) {
			return SessionInfo{}, clientError(switchErr.Error())
		}
		if errors.Is(switchErr, store.ErrSessionProfileFixed) {
			return SessionInfo{}, clientError("fixed session cannot switch profiles")
		}
		return SessionInfo{}, switchErr
	}
	if err := h.logActivity(ctx, scope, store.ActivityProfileSwitch, "profile", profileID, ""); err != nil {
		return SessionInfo{}, err
	}
	expiresAt := ""
	if !scope.ExpiresAt.IsZero() {
		expiresAt = scope.ExpiresAt.UTC().Format(time.RFC3339)
	}
	pinSet, err := h.store.ProfileRevealPINSet(ctx, profile.ID)
	if err != nil {
		return SessionInfo{}, err
	}
	return SessionInfo{
		ID:           string(scope.SessionID),
		DeviceRole:   string(scope.DeviceRole),
		ProfileID:    string(profile.ID),
		Profile:      string(profile.Kind),
		Revealed:     false,
		RevealPinSet: pinSet,
		ExpiresAt:    expiresAt,
	}, nil
}

// profilePinGrid serves the TV "pick from four" grid to an enrolled Device
// session that may switch into the Profile. Every other case the Device cannot
// act on answers null, so a client falls back to normal PIN entry.
func (h *Handler) profilePinGrid(ctx context.Context, scope auth.Scope, req request) (*ProfilePinGrid, error) {
	if !scope.IsEnrolledDeviceSession() || scope.IsPlayerBound() || scope.SessionFixed {
		return nil, clientError("a paired device session that can switch profiles is required")
	}
	profileID := trimmedVariable(req, "profileID")
	if profileID == "" {
		return nil, clientError("profileID is required")
	}
	positions, err := h.store.ProfilePINGrid(ctx, store.ProfileID(profileID), scope.DeviceID)
	if err != nil || positions == nil {
		return nil, err
	}
	return &ProfilePinGrid{Positions: positions}, nil
}

// createProfile inserts a Profile granted Libraries from the creating scope:
// managed Profiles never receive restricted Libraries (they have no reveal
// path), and an unrevealed creator cannot grant what it cannot see. Optional
// policy fields (stream cap, transcode gate, track preferences) apply in the
// same request.
func (h *Handler) createProfile(ctx context.Context, scope auth.Scope, req request) (ProfileInfo, error) {
	name := stringVar(req, "name")
	kind := stringVar(req, "kind")
	settings, hasSettings, err := profileSettingsFromVariables(req)
	if err != nil {
		return ProfileInfo{}, err
	}
	profile, err := h.store.CreateProfile(ctx, name, store.ProfileKind(kind), scope.LibraryFilter())
	if err != nil {
		return ProfileInfo{}, err
	}
	if hasSettings {
		if profile, err = h.store.UpdateProfileSettings(ctx, profile.ID, settings); err != nil {
			return ProfileInfo{}, err
		}
	}
	return h.profileInfoForScope(ctx, scope, profile)
}

// updateProfile applies a partial Profile policy write (Admin Session gated
// in execute, except a session writing only its own Profile's track
// preferences, CORE-1937 — see ownTrackPreferenceWrite). Disabling a Profile refuses new sessions and hides it from
// pickers; engagement history stays untouched.
func (h *Handler) updateProfile(ctx context.Context, scope auth.Scope, req request) (ProfileInfo, error) {
	profileID := trimmedVariable(req, "profileID")
	if profileID == "" {
		return ProfileInfo{}, clientError("profileID is required")
	}
	settings, hasSettings, err := profileSettingsFromVariables(req)
	if err != nil {
		return ProfileInfo{}, err
	}
	v := newVars(req)
	entryPIN, hasEntryPIN := v.String("entryPIN")
	if err := v.Err(); err != nil {
		return ProfileInfo{}, err
	}
	if !hasSettings && !hasEntryPIN {
		return ProfileInfo{}, clientError("no profile settings to update")
	}
	if hasSettings && hasEntryPIN {
		return ProfileInfo{}, clientError("entryPIN must be updated separately from profile settings")
	}
	id := store.ProfileID(profileID)
	if hasEntryPIN {
		if err := h.store.SetProfileEntryPIN(ctx, id, strings.TrimSpace(entryPIN)); err != nil {
			return ProfileInfo{}, err
		}
		if err := h.logActivity(ctx, scope, store.ActivityProfileEntryPIN, "profile", profileID, ""); err != nil {
			return ProfileInfo{}, err
		}
		profile, err := h.store.Profile(ctx, id)
		if err != nil {
			return ProfileInfo{}, err
		}
		return profileInfo(profile), nil
	}
	var before store.Profile
	if settings.Kind != nil {
		before, err = h.store.Profile(ctx, id)
		if err != nil {
			return ProfileInfo{}, err
		}
	}
	profile, err := h.store.UpdateProfileSettings(ctx, id, settings)
	if err != nil {
		return ProfileInfo{}, err
	}
	if settings.Disabled != nil && *settings.Disabled && h.offlinePacks != nil {
		_ = h.offlinePacks.InvalidateProfile(context.WithoutCancel(ctx), id)
	}
	if settings.Kind != nil && before.Kind != profile.Kind && profile.Kind == store.ProfileManaged {
		if err := h.emitAccessCeilingInvalidation(ctx, id); err != nil {
			return ProfileInfo{}, err
		}
	}
	info, err := h.profileInfoForScope(ctx, scope, profile)
	if err != nil {
		return ProfileInfo{}, err
	}
	if !scope.Admin {
		// Only the own-track-preference write (CORE-1937) runs without an
		// Admin Session. Its reply lists only the Library grants the caller
		// can see, so an unrevealed session learns no restricted Library ID.
		if info.LibraryIDs, err = h.visibleLibraryIDs(ctx, scope, info.LibraryIDs); err != nil {
			return ProfileInfo{}, err
		}
	}
	return info, nil
}

// visibleLibraryIDs keeps the Library IDs the scope can currently see, in order.
func (h *Handler) visibleLibraryIDs(ctx context.Context, scope auth.Scope, ids []string) ([]string, error) {
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(libraries))
	for _, library := range libraries {
		visible[string(library.ID)] = true
	}
	kept := make([]string, 0, len(ids))
	for _, id := range ids {
		if visible[id] {
			kept = append(kept, id)
		}
	}
	return kept, nil
}

func (h *Handler) setProfileLibraries(ctx context.Context, scope auth.Scope, req request) (ProfileInfo, error) {
	profileID := store.ProfileID(trimmedVariable(req, "profileID"))
	if profileID == "" {
		return ProfileInfo{}, clientError("profileID is required")
	}
	v := newVars(req)
	rawIDs, ok := v.StringList("libraryIDs", "library IDs")
	if err := v.Err(); err != nil {
		return ProfileInfo{}, err
	}
	if !ok {
		return ProfileInfo{}, clientError("libraryIDs is required")
	}
	ids := make([]store.LibraryID, len(rawIDs))
	for i, rawID := range rawIDs {
		id := store.LibraryID(strings.TrimSpace(rawID))
		if id == "" {
			return ProfileInfo{}, clientError("library IDs cannot be empty")
		}
		restricted, err := h.store.LibraryRestricted(ctx, id)
		// §6: a restricted Library an unrevealed session cannot see answers
		// exactly as a missing one. The store reports a missing Library with
		// this plain error text, not a sentinel.
		if (err != nil && err.Error() == "library not found") || (err == nil && restricted && !scope.Revealed) {
			return ProfileInfo{}, clientError("unknown library")
		}
		if err != nil {
			return ProfileInfo{}, err
		}
		ids[i] = id
	}
	profile, err := h.store.SetProfileLibraries(ctx, profileID, ids)
	if err != nil {
		return ProfileInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityProfileLibrary, "profile", string(profileID), ""); err != nil {
		return ProfileInfo{}, err
	}
	if err := h.emitAccessCeilingInvalidation(ctx, profileID); err != nil {
		return ProfileInfo{}, err
	}
	return h.profileInfoForScope(ctx, scope, profile)
}

// setCertificationCeiling pins or clears a Profile's certification ceiling
// on one plugin's ordered scale (ADR-0028 §5; manager-gated in execute).
// An absent or empty ceiling clears the constraint; a set ceiling must be a
// value of the plugin's declared scale. allowUnrated overrides the
// fail-closed unrated-blocked default.
func (h *Handler) setCertificationCeiling(ctx context.Context, scope auth.Scope, req request) (ProfileInfo, error) {
	profileID := trimmedVariable(req, "profileID")
	pluginID := pluginIDVariable(req)
	if profileID == "" || pluginID == "" {
		return ProfileInfo{}, clientError("profileID and pluginID are required")
	}
	v := newVars(req)
	ceiling, hasCeiling := v.String("ceiling")
	allowUnrated, _ := v.Bool("allowUnrated")
	if err := v.Err(); err != nil {
		return ProfileInfo{}, err
	}
	if !hasCeiling || strings.TrimSpace(ceiling) == "" {
		profile, err := h.store.ClearProfileCertificationCeiling(ctx, store.ProfileID(profileID), pluginID)
		if err != nil {
			return ProfileInfo{}, err
		}
		// Clearing a ceiling changes what this Profile may see → invalidate its
		// still-connected OS surfaces.
		if err := h.emitAccessCeilingInvalidation(ctx, store.ProfileID(profileID)); err != nil {
			return ProfileInfo{}, err
		}
		return h.profileInfoForScope(ctx, scope, profile)
	}
	ceiling = strings.TrimSpace(ceiling)
	if h.plugins == nil {
		return ProfileInfo{}, clientError("unknown plugin")
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return ProfileInfo{}, clientError("unknown plugin")
	}
	if !slices.Contains(bundle.CertificationScale, ceiling) {
		return ProfileInfo{}, clientError(fmt.Sprintf("ceiling %q is not on the plugin's certification scale", ceiling))
	}
	profile, err := h.store.SetProfileCertificationCeiling(ctx, store.ProfileID(profileID), store.ProfileCertificationCeiling{
		PluginID:     pluginID,
		Ceiling:      ceiling,
		AllowUnrated: allowUnrated,
	})
	if err != nil {
		return ProfileInfo{}, err
	}
	// Tightening/raising a ceiling changes what this Profile may see → invalidate
	// its still-connected OS surfaces.
	if err := h.emitAccessCeilingInvalidation(ctx, store.ProfileID(profileID)); err != nil {
		return ProfileInfo{}, err
	}
	return h.profileInfoForScope(ctx, scope, profile)
}

// profileSettingsFromVariables reads the optional Profile policy variables.
// Absent (or JSON-null) variables leave the stored value unchanged;
// maxConcurrentStreams 0 clears the stream cap; remoteMaxBitrate 0 clears the
// Profile's remote bitrate cap.
func profileSettingsFromVariables(req request) (store.ProfileSettings, bool, error) {
	var settings store.ProfileSettings
	has := false
	v := newVars(req)
	if name, ok := v.String("name"); ok {
		settings.Name = &name
		has = true
	}
	if kindText, ok := v.String("kind"); ok {
		kind := store.ProfileKind(kindText)
		settings.Kind = &kind
		has = true
	}
	if number, ok := v.Number("maxConcurrentStreams"); ok {
		limit := int(number)
		settings.MaxConcurrentStreams = &limit
		has = true
	}
	if number, ok := v.Number("remoteMaxBitrate"); ok {
		limit := remoteMaxBitrateVariable(number)
		settings.RemoteMaxBitrate = &limit
		has = true
	}
	for name, target := range map[string]**bool{
		"transcodeAllowed": &settings.TranscodeAllowed,
		"disabled":         &settings.Disabled,
		"preferSDH":        &settings.PreferSDH,
	} {
		if flag, ok := v.Bool(name); ok {
			*target = &flag
			has = true
		}
	}
	for name, target := range map[string]**[]string{
		"audioLanguages":    &settings.AudioLanguages,
		"subtitleLanguages": &settings.SubtitleLanguages,
	} {
		if languages, ok := v.StringList(name, "language tags"); ok {
			*target = &languages
			has = true
		}
	}
	if text, ok := v.String("subtitleMode"); ok {
		mode := store.SubtitleMode(text)
		settings.SubtitleMode = &mode
		has = true
	}
	if err := v.Err(); err != nil {
		return store.ProfileSettings{}, false, err
	}
	return settings, has, nil
}

// LibrarySourceHealthInfo is the per-Library source reachability summary on
// LibraryInfo (CORE-4556).
type LibrarySourceHealthInfo struct {
	State         string `json:"state"`
	LastSuccessAt string `json:"lastSuccessAt,omitempty"`
}

// LibraryInfo is the wire shape for Library management mutations.
type LibraryInfo struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	PluginID     *string `json:"pluginID"`
	PreviewClips bool    `json:"previewClips"`
	// ShowOnHome reports whether Home shelves include this Library's Media
	// (sourceItems with home: true); default true.
	ShowOnHome bool `json:"showOnHome"`
	// WatchHistory reports whether plays of this Library's Media are recorded;
	// default true (CORE-5034).
	WatchHistory bool `json:"watchHistory"`
	// FollowExternalSymlinks reports whether scans of this Library follow
	// symlinked folders whose resolved targets lie outside the resolved
	// Library root; default false (CORE-5153).
	FollowExternalSymlinks bool     `json:"followExternalSymlinks"`
	Restricted             bool     `json:"restricted"`
	Roots                  []string `json:"roots,omitempty"`
	// FamilyScope is the plugin-declared family scope the Library was created
	// with; "" when unset. Omitted from the wire when empty.
	FamilyScope string `json:"familyScope,omitempty"`
	// Custodial and Encrypted are the two orthogonal Library attributes:
	// Custodial means Beamfall holds the canonical copy (its
	// trashed Media is never auto-purged — the durability contract), Encrypted
	// marks the at-rest regime active. Both default false (Scanned + not
	// encrypted). ENC-1 surfaces the attributes only — the key model and cipher
	// are ENC-2/ENC-3.
	Custodial bool `json:"custodial"`
	Encrypted bool `json:"encrypted"`
	// Icon is the Library's effective icon from the fixed Library icon
	// vocabulary; IconChoice is the owner's stored choice ("" and omitted when
	// the Library follows its default); DefaultIcon is what the Library gets
	// with no choice. All three are optional on the wire.
	Icon        string `json:"icon,omitempty"`
	IconChoice  string `json:"iconChoice,omitempty"`
	DefaultIcon string `json:"defaultIcon,omitempty"`
	// MediaClasses, Presentation, and Capabilities mirror the bound plugin's
	// declared modality contract so clients derive experience modes without
	// inspecting plugin IDs. Omitted for unbound libraries.
	MediaClasses []string                `json:"mediaClasses,omitempty"`
	Presentation *PluginPresentationInfo `json:"presentation,omitempty"`
	Capabilities []string                `json:"capabilities,omitempty"`
	// SourceHealth reports the reachability of this Library's source roots
	// when tracked (CORE-4556). Omitted when no root has been probed yet.
	SourceHealth *LibrarySourceHealthInfo `json:"sourceHealth,omitempty"`
	// FileManagementSpec declares how Libraries bound to this plugin organize,
	// name, sidecar-match, write back tags, and check disk hygiene (ADR-0258).
	FileManagementSpec *FileManagementSpecInfo `json:"fileManagementSpec,omitempty"`
}

// createLibrary inserts a Library granted to the manager's Profile, or to the
// owner's Profile when the caller is a token with no Profile.
// A restricted Library may only be created by a revealed session — otherwise
// its existence would leak into the unrevealed world that just created it.
// With libraryType it creates a plugin-declared library type and applies its
// setup input (ADR-0248): the input is validated before anything is created.
func (h *Handler) createLibrary(ctx context.Context, scope auth.Scope, req request) (CreatedLibraryInfo, error) {
	title := stringVar(req, "title")
	restricted := boolVar(req, "restricted")
	pluginID := pluginIDVariable(req)
	familyScope := trimmedVariable(req, "familyScope")
	libraryType := trimmedVariable(req, "libraryType")
	var bundle plugin.Bundle
	var hasBundle bool
	if pluginID != "" {
		if h.plugins == nil || h.pluginSuppressed(plugin.ID(pluginID)) {
			return CreatedLibraryInfo{}, clientError("unknown plugin")
		}
		bundle, hasBundle = h.plugins.Bundle(plugin.ID(pluginID))
		if !hasBundle {
			return CreatedLibraryInfo{}, clientError("unknown plugin")
		}
		// A store-sensitive plugin is never offered on a store surface, so a
		// bound create is refused with or without a libraryType (CORE-4043).
		if isAppStoreSurfaceScope(scope) && h.pluginStoreSensitive(plugin.ID(pluginID), bundle) {
			return CreatedLibraryInfo{}, clientError("unknown plugin")
		}
		if bundle.LibraryDefaults.Restricted {
			restricted = true
		}
	}
	v := newVars(req)
	roots, hasRoots := v.StringList("roots", "roots")
	if err := v.Err(); err != nil {
		return CreatedLibraryInfo{}, err
	}
	if restricted && !scope.Revealed {
		return CreatedLibraryInfo{}, clientError("reveal required to create a restricted library")
	}
	if !hasRoots {
		roots = nil
	}
	var setup *librarySetupPlan
	if libraryType != "" || req.Variables["setup"] != nil {
		plan, err := h.planLibrarySetup(ctx, scope, pluginID, bundle, hasBundle, libraryType, familyScope, roots, req)
		if err != nil {
			return CreatedLibraryInfo{}, err
		}
		setup = plan
		familyScope = plan.familyScope
	}
	// A live-source Library reads its lineup from an owner-entered address,
	// not from server folders (ADR-0244 D6), so it never takes roots.
	if len(roots) > 0 && h.liveSourceRefusesRoots(pluginID) {
		return CreatedLibraryInfo{}, clientError("a live source library has no folders")
	}
	// A family scope is only meaningful against a plugin that declares it:
	// reject a scope on an unbound Library, or one the bound
	// plugin doesn't offer. An empty scope is always accepted (unset).
	if familyScope != "" {
		if pluginID == "" {
			return CreatedLibraryInfo{}, clientError("family scope requires a plugin-bound library")
		}
		if h.plugins == nil {
			return CreatedLibraryInfo{}, clientError("unknown plugin")
		}
		if !hasBundle {
			return CreatedLibraryInfo{}, clientError("unknown plugin")
		}
		if !bundle.FamilyScopeValid(familyScope) {
			return CreatedLibraryInfo{}, clientError("unknown family scope")
		}
	}
	// Refuse a folder the server cannot use before anything is created, so a
	// bad path leaves no half-made Library behind (CORE-1598).
	if err := store.CheckLibraryRoots(roots); err != nil {
		return CreatedLibraryInfo{}, localizeLibraryRootError(err)
	}
	if err := h.store.CheckLibraryRootsOverlap(ctx, "", nil, roots); err != nil {
		return CreatedLibraryInfo{}, localizeLibraryRootError(err)
	}
	if setup != nil {
		if err := h.storeSetupCredentials(ctx, scope, setup.serverCredentials); err != nil {
			return CreatedLibraryInfo{}, err
		}
	}
	var library store.Library
	var err error
	if scope.ProfileID == "" {
		// An admin API token carries no Profile, so its Library is granted to
		// the server owner's Profile (CORE-2921).
		library, err = h.store.CreateOwnerLibraryWithRoots(ctx, title, restricted, pluginID, roots, familyScope)
		if errors.Is(err, store.ErrNoOwnerProfile) {
			return CreatedLibraryInfo{}, clientError("no owner Profile is designated to grant the library to")
		}
	} else {
		library, err = h.store.CreateLibraryWithRoots(ctx, title, restricted, pluginID, scope.ProfileID, roots, familyScope)
	}
	if err != nil {
		return CreatedLibraryInfo{}, err
	}
	if setup != nil {
		if err := h.applyLibrarySetupBeforeAnnounce(ctx, scope, library, pluginID, setup, roots); err != nil {
			return CreatedLibraryInfo{}, err
		}
	}
	normalizedRoots, err := h.store.LibraryRoots(ctx, library.ID)
	if err != nil {
		return CreatedLibraryInfo{}, err
	}
	if h.libraryObserver != nil {
		h.libraryObserver.LibraryCreated(ctx, library.ID, normalizedRoots)
	}
	var refused []LibrarySetupRefusalInfo
	if setup != nil {
		refused = h.followLibrarySetupFeeds(ctx, scope, library.ID, setup)
		refused = append(refused, h.applyLibrarySetupHook(ctx, pluginID, library.ID, setup, normalizedRoots)...)
	}
	// Echo the server-truth binding (not the request value) so clients
	// never have to guess what was stored.
	info, err := h.libraryInfo(ctx, library)
	if err != nil {
		return CreatedLibraryInfo{}, err
	}
	return CreatedLibraryInfo{LibraryInfo: info, SetupRefused: refused}, nil
}

// deleteLibrary soft-deletes a Library (master #42). The Library is
// immediately hidden from all store queries; its scan schedule, profile grants,
// and media rows are preserved, so restoreLibrary brings it back whole until
// purgeLibrary or the retention sweep removes it. Manager role required.
func (h *Handler) deleteLibrary(ctx context.Context, scope auth.Scope, req request) error {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return err
	}
	if !visible {
		return clientError("unknown library")
	}
	if err := h.store.DeleteLibrary(ctx, store.LibraryID(libraryID)); err != nil {
		return err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryDelete, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return err
	}
	if h.libraryObserver != nil {
		h.libraryObserver.LibraryDeleted(ctx, store.LibraryID(libraryID))
	}
	return nil
}

func (h *Handler) libraryInfo(ctx context.Context, library store.Library) (LibraryInfo, error) {
	roots, err := h.store.LibraryRoots(ctx, library.ID)
	if err != nil {
		return LibraryInfo{}, err
	}
	mediaClasses, presentation, capabilities, _ := h.libraryBundleMetadata(library.PluginID)
	declaredIcon, _ := h.libraryIconBasis(library)
	// A stored name this build no longer knows is reported as no choice, so
	// the three icon fields always agree.
	iconChoice := library.Icon
	if !store.IsLibraryIcon(iconChoice) {
		iconChoice = ""
	}
	return LibraryInfo{
		ID:                     string(library.ID),
		Title:                  library.Title,
		PluginID:               library.PluginID,
		PreviewClips:           library.PreviewClips,
		ShowOnHome:             library.ShowOnHome,
		WatchHistory:           library.WatchHistory,
		FollowExternalSymlinks: library.FollowExternalSymlinks,
		Restricted:             library.IsRestricted,
		Roots:                  roots,
		FamilyScope:            library.FamilyScope,
		Custodial:              library.Custodial,
		Encrypted:              library.Encrypted,
		Icon:                   library.EffectiveIcon(declaredIcon, mediaClasses),
		IconChoice:             iconChoice,
		DefaultIcon:            store.DefaultLibraryIcon(declaredIcon, mediaClasses),
		MediaClasses:           mediaClasses,
		Presentation:           presentation,
		Capabilities:           capabilities,
		SourceHealth:           h.librarySourceHealth(roots),
		FileManagementSpec:     h.libraryFileManagementSpec(library),
	}, nil
}

func (h *Handler) librarySourceHealth(roots []string) *LibrarySourceHealthInfo {
	if h.sourceHealth == nil || len(roots) == 0 {
		return nil
	}
	var (
		hasHealthy      bool
		hasUnhealthy    bool
		healthyLastOK   time.Time
		unhealthyLastOK time.Time
	)
	for _, root := range roots {
		st := h.sourceHealth.Status(root)
		if !st.Known {
			continue
		}
		if !st.Healthy {
			hasUnhealthy = true
			if st.LastSuccess.After(unhealthyLastOK) {
				unhealthyLastOK = st.LastSuccess
			}
			continue
		}
		hasHealthy = true
		if st.LastSuccess.After(healthyLastOK) {
			healthyLastOK = st.LastSuccess
		}
	}
	if hasUnhealthy {
		info := &LibrarySourceHealthInfo{State: "notAnswering"}
		if !unhealthyLastOK.IsZero() {
			info.LastSuccessAt = unhealthyLastOK.UTC().Format(time.RFC3339)
		}
		return info
	}
	if hasHealthy {
		info := &LibrarySourceHealthInfo{State: "healthy"}
		if !healthyLastOK.IsZero() {
			info.LastSuccessAt = healthyLastOK.UTC().Format(time.RFC3339)
		}
		return info
	}
	return nil
}

func (h *Handler) libraries(ctx context.Context, scope auth.Scope, req request) ([]LibraryInfo, error) {
	filter := scope.LibraryFilter()
	if boolVar(req, "homeFocus") {
		var err error
		filter, err = h.homeMediaFilter(ctx, scope, req, filter, manifest.SourceSpec{})
		if err != nil {
			return nil, err
		}
	}
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return nil, err
	}
	infos := make([]LibraryInfo, 0, len(libraries))
	for _, library := range libraries {
		info, err := h.libraryInfo(ctx, library)
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func (h *Handler) setLibraryRoots(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	v := newVars(req)
	roots, ok := v.StringList("roots", "roots")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("roots is required")
	}
	if len(roots) > 0 {
		pluginID, err := h.store.LibraryPluginID(ctx, store.LibraryID(libraryID))
		if err != nil {
			return LibraryInfo{}, err
		}
		if h.liveSourceRefusesRoots(pluginID) {
			return LibraryInfo{}, clientError("a live source library has no folders")
		}
	}
	saved, err := h.store.LibraryRoots(ctx, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if err := store.CheckAddedLibraryRoots(saved, roots); err != nil {
		return LibraryInfo{}, localizeLibraryRootError(err)
	}
	if err := h.store.CheckLibraryRootsOverlap(ctx, store.LibraryID(libraryID), saved, roots); err != nil {
		return LibraryInfo{}, localizeLibraryRootError(err)
	}
	if err := h.store.SetLibraryRoots(ctx, store.LibraryID(libraryID), roots); err != nil {
		return LibraryInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryRoots, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return LibraryInfo{}, err
	}
	normalizedRoots, err := h.store.LibraryRoots(ctx, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if h.libraryObserver != nil {
		h.libraryObserver.LibraryRootsChanged(ctx, store.LibraryID(libraryID), normalizedRoots)
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

func (h *Handler) setLibraryPreviewClips(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	v := newVars(req)
	enabled, ok := v.Bool("enabled")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("enabled is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	if err := h.store.SetLibraryPreviewClips(ctx, store.LibraryID(libraryID), enabled); err != nil {
		return LibraryInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryPreviewClips, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return LibraryInfo{}, err
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

// setLibraryShowOnHome sets whether Home shelves include the Library's Media.
// The Library stays in navigation, search and its own Sections either way.
func (h *Handler) setLibraryShowOnHome(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	v := newVars(req)
	enabled, ok := v.Bool("enabled")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("enabled is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	if err := h.store.SetLibraryShowOnHome(ctx, store.LibraryID(libraryID), enabled); err != nil {
		return LibraryInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryShowOnHome, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return LibraryInfo{}, err
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

// setLibraryWatchHistory sets whether plays of the Library's Media are recorded.
// History already recorded is kept either way (CORE-5034).
func (h *Handler) setLibraryWatchHistory(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	v := newVars(req)
	enabled, ok := v.Bool("enabled")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("enabled is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	if err := h.store.SetLibraryWatchHistory(ctx, store.LibraryID(libraryID), enabled); err != nil {
		return LibraryInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryWatchHistory, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return LibraryInfo{}, err
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

// setLibraryFollowExternalSymlinks sets whether scans of the Library follow
// symlinked folders whose resolved targets lie outside the resolved Library
// root (CORE-5153).
func (h *Handler) setLibraryFollowExternalSymlinks(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	v := newVars(req)
	enabled, ok := v.Bool("enabled")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("enabled is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	if err := h.store.SetLibraryFollowExternalSymlinks(ctx, store.LibraryID(libraryID), enabled); err != nil {
		return LibraryInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityLibraryFollowExternalSymlinks, "library", libraryID, store.LibraryID(libraryID)); err != nil {
		return LibraryInfo{}, err
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

// setLibraryRestricted toggles a Library's restriction flag.
// Changing IsRestricted moves the reveal boundary itself, so it requires a
// revealed session in BOTH directions: it mirrors createLibrary's reveal-to-create
// a restricted Library, and it is what makes the now-restricted Library still
// visible to the acting session for the server-truth echo below. The visibility
// check additionally enforces reveal when the current target is already
// restricted (an unrevealed session cannot see it to flip it back). A no-op
// toggle (value already current) short-circuits — no write, no cache purge.
func (h *Handler) setLibraryRestricted(ctx context.Context, scope auth.Scope, req request) (LibraryInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return LibraryInfo{}, clientError("libraryID is required")
	}
	v := newVars(req)
	restricted, ok := v.Bool("restricted")
	if err := v.Err(); err != nil {
		return LibraryInfo{}, err
	}
	if !ok {
		return LibraryInfo{}, clientError("restricted is required")
	}
	if !scope.Revealed {
		return LibraryInfo{}, clientError("reveal required to change library restriction")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if !visible {
		return LibraryInfo{}, clientError("unknown library")
	}
	current, err := h.store.LibraryRestricted(ctx, store.LibraryID(libraryID))
	if err != nil {
		return LibraryInfo{}, err
	}
	if current != restricted {
		if err := h.store.UpdateLibraryRestricted(ctx, store.LibraryID(libraryID), restricted); err != nil {
			return LibraryInfo{}, err
		}
		if err := h.logActivity(ctx, scope, store.ActivityLibraryRestriction, "library", libraryID, store.LibraryID(libraryID)); err != nil {
			return LibraryInfo{}, err
		}
		if err := h.emitLibraryRestrictionInvalidation(ctx, store.LibraryID(libraryID)); err != nil {
			return LibraryInfo{}, err
		}
	}
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return LibraryInfo{}, err
	}
	for _, library := range libraries {
		if library.ID == store.LibraryID(libraryID) {
			return h.libraryInfo(ctx, library)
		}
	}
	return LibraryInfo{}, clientError("unknown library")
}

// emitLibraryRestrictionInvalidation fans a content-free client.invalidate out
// to every Profile granted the Library. A restriction
// toggle changes the visible set for many Profiles at once, so — unlike the
// per-Profile emitAccessCeilingInvalidation — it enumerates the affected
// Profiles and emits one per-Profile event each. Each event carries only the
// Profile and a generic Reason (no Library id, no titles — invariant #5), so the
// existing eventPermitted Profile gate delivers it to exactly that Profile's
// still-connected sessions and never becomes a reveal/existence side-channel. A
// nil store is a no-op.
func (h *Handler) emitLibraryRestrictionInvalidation(ctx context.Context, libraryID store.LibraryID) error {
	if h.store == nil || libraryID == "" {
		return nil
	}
	profiles, err := h.store.ProfilesGrantedLibrary(ctx, libraryID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, profileID := range profiles {
		if err := h.store.AppendInvalidationEvent(ctx, store.InvalidationPayload{
			ProfileID: profileID,
			Reason:    store.InvalidationReasonLibraryRestrictionChanged,
		}, now); err != nil {
			return err
		}
	}
	return nil
}

// scanLibrary enqueues the durable scan job for a Library the manager can see.
// The job dedupes by (library, root) while one is already queued; the existing
// jobs query is the progress surface.
func (h *Handler) scanLibrary(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	root := trimmedVariable(req, "root")
	// Optional backfill flag: re-runs music hydration for audio that
	// lacks the marker. Absent defaults to false — a normal scan, unchanged.
	backfill, _ := newVars(req).Bool("backfill")
	roots, err := h.resolveScanRoots(ctx, scope, libraryID, root)
	if err != nil {
		return JobInfo{}, err
	}
	return h.enqueueScanRoots(ctx, scope, libraryID, roots, backfill)
}

// refreshLibraryMetadata queues the durable Library-wide metadata refresh for a
// Library the caller can see (CORE-1136). The job dedupes by Library while one
// is queued, running or yielded, so a repeat request returns the active job;
// the jobs query is the progress surface and jobCancel stops it.
func (h *Handler) refreshLibraryMetadata(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	if h.identify == nil {
		return JobInfo{}, clientError("identification unavailable")
	}
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	if libraryID == "" {
		return JobInfo{}, clientError("libraryID is required")
	}
	known, err := h.visibleLibrary(ctx, scope, libraryID)
	if err != nil {
		return JobInfo{}, err
	}
	if !known {
		return JobInfo{}, clientError("unknown library")
	}
	job, err := identify.NewRefreshJob(libraryID, time.Now().UTC())
	if err != nil {
		return JobInfo{}, err
	}
	created, err := h.store.EnqueueJob(ctx, job)
	if err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, created), nil
}

// resolveScanRoots checks the Library is visible and returns the roots a scan
// of it walks: the given root when it is one of the Library's folders, or
// every persisted root when root is empty.
func (h *Handler) resolveScanRoots(ctx context.Context, scope auth.Scope, libraryID store.LibraryID, root string) ([]string, error) {
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	known, err := h.visibleLibrary(ctx, scope, libraryID)
	if err != nil {
		return nil, err
	}
	if !known {
		return nil, clientError("unknown library")
	}
	if root == "" {
		persisted, err := h.store.LibraryRoots(ctx, libraryID)
		if err != nil {
			return nil, err
		}
		if len(persisted) == 0 {
			return nil, clientError("library has no roots")
		}
		return persisted, nil
	}
	entry, err := h.store.FolderTree(ctx, libraryID, root, 0, scope.LibraryFilter())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if configured, ok, rootErr := h.configuredScanRoot(ctx, libraryID, root); rootErr == nil && ok {
				return []string{configured}, nil
			}
		}
		return nil, err
	}
	if entry.Kind != "folder" {
		return nil, clientError("scan root is not a folder")
	}
	return []string{root}, nil
}

func (h *Handler) configuredScanRoot(ctx context.Context, libraryID store.LibraryID, root string) (string, bool, error) {
	abs, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return "", false, err
	}
	cleaned := filepath.Clean(abs)
	persisted, err := h.store.LibraryRoots(ctx, libraryID)
	if err != nil {
		return "", false, err
	}
	for _, configured := range persisted {
		if configured == cleaned {
			return configured, true, nil
		}
	}
	return "", false, nil
}

// enqueueScanRoots enqueues one durable scan job per root and returns the
// first job.
func (h *Handler) enqueueScanRoots(ctx context.Context, scope auth.Scope, libraryID store.LibraryID, roots []string, backfill bool) (JobInfo, error) {
	followExternal, err := h.store.LibraryFollowExternalSymlinks(ctx, libraryID)
	if err != nil {
		return JobInfo{}, err
	}
	var first store.Job
	for _, scanRoot := range roots {
		job, err := scan.NewJob(scan.JobRequest{
			LibraryID:              libraryID,
			Root:                   scanRoot,
			CreatedAt:              time.Now().UTC(),
			Backfill:               backfill,
			FollowExternalSymlinks: followExternal,
		})
		if err != nil {
			return JobInfo{}, err
		}
		created, err := h.store.EnqueueJob(ctx, job)
		if err != nil {
			return JobInfo{}, err
		}
		if first.ID == "" {
			first = created
		}
		if h.scanObserver != nil {
			h.scanObserver.Observe(libraryID, scanRoot)
		}
	}
	return h.jobInfo(ctx, scope, first), nil
}

// SubscriptionInfo is the wire shape for one Library-level feed Subscription.
// Manager-gated: feedURL can carry private-feed credentials
// (invariant 5) — it appears here so the Console can manage the Subscription,
// and nowhere else. The private-feed Authorization header is NEVER carried
// here: it lives in the secure store (invariant #5), and the Console only needs
// to know WHETHER a feed has a stored secret (hasAuth), never its value.
type SubscriptionInfo struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryID"`
	FeedURL   string `json:"feedURL"`
	// HasAuth reports whether a private-feed Authorization header is stored in
	// the secure store for this Subscription. The header value is never
	// returned (invariant #5) — only its presence, so the Console can render an
	// "authenticated feed" indicator and offer to replace the secret.
	HasAuth      bool   `json:"hasAuth"`
	Root         string `json:"root"`
	Title        string `json:"title"`
	AddedAt      string `json:"addedAt,omitempty"`
	LastPolledAt string `json:"lastPolledAt,omitempty"`
	Followed     bool   `json:"followed"`
	// NewEntryRoute is where the caller's new entries go: new, queue-end or
	// queue-front (CORE-2958).
	NewEntryRoute string `json:"newEntryRoute"`
	RetentionKind string `json:"retentionKind"`
	RetentionN    *int   `json:"retentionN"`
	// Download policy and catalogue counts (CORE-2953).
	DownloadPolicy  string `json:"downloadPolicy"`
	DownloadLatestN int    `json:"downloadLatestN"`
	EntryCount      int    `json:"entryCount"`
	DownloadedCount int    `json:"downloadedCount"`
	CatalogBytes    int64  `json:"catalogBytes"`
	// Feed health (ADR-0238 §2.2). healthStatus is ok, failing, warning
	// (failing for seven days or more) or retired (the origin answered 410);
	// lastErrorClass is the closed class of the latest failure, never its text.
	HealthStatus   string `json:"healthStatus"`
	LastErrorClass string `json:"lastErrorClass"`
	FailingSince   string `json:"failingSince,omitempty"`
	NextPollAt     string `json:"nextPollAt,omitempty"`
	RetiredAt      string `json:"retiredAt,omitempty"`
	MovedAt        string `json:"movedAt,omitempty"`
	// Followers counts the Profiles following the feed. Manager reads only.
	Followers int `json:"followers"`
}

// SubscriptionRefreshInfo is the viewer-safe refreshSubscription echo: the
// Subscription's identity, display title and feed health. Like FollowInfo it
// never carries feedURL or root.
type SubscriptionRefreshInfo struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	HealthStatus   string `json:"healthStatus"`
	LastErrorClass string `json:"lastErrorClass"`
	FailingSince   string `json:"failingSince,omitempty"`
	NextPollAt     string `json:"nextPollAt,omitempty"`
}

// SubscriptionRefreshAllInfo reports how many Subscriptions a Refresh all
// made due.
type SubscriptionRefreshAllInfo struct {
	Refreshed int `json:"refreshed"`
}

// subscriptionRefreshGap is the minimum time between two manual refreshes of
// one Subscription (ADR-0238 §2.2).
const subscriptionRefreshGap = 5 * time.Minute

type SubscriptionEntryAssociationInfo struct {
	SubscriptionID         string `json:"subscriptionID"`
	GUID                   string `json:"guid"`
	MediaID                string `json:"mediaID"`
	Path                   string `json:"path"`
	ReplayedItemStateSweep int    `json:"replayedItemStateSweep"`
}

func (h *Handler) subscriptionInfo(ctx context.Context, scope auth.Scope, subscription store.Subscription) (SubscriptionInfo, error) {
	info, err := h.subscriptionBaseInfo(ctx, scope, subscription)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	return h.withSubscriptionCatalogue(ctx, info, subscription)
}

// subscriptionBaseInfo is the Subscription row and the caller's follow state,
// without the feed catalogue (a removed Subscription has none).
func (h *Handler) subscriptionBaseInfo(ctx context.Context, scope auth.Scope, subscription store.Subscription) (SubscriptionInfo, error) {
	followed, err := h.store.SubscriptionFollowed(ctx, scope.ProfileID, subscription.ID)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	route, err := h.followNewEntryRoute(ctx, scope, subscription.ID)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	return SubscriptionInfo{
		NewEntryRoute: route,
		ID:            string(subscription.ID),
		LibraryID:     string(subscription.LibraryID),
		FeedURL:       subscription.FeedURL,
		HasAuth:       subscription.AuthRef != "",
		Root:          subscription.Root,
		Title:         subscription.Title,
		AddedAt:       formatOptionalTime(subscription.AddedAt),
		LastPolledAt:  formatOptionalTime(subscription.LastPolledAt),
		Followed:      followed,
		RetentionKind: string(subscription.RetentionKind),
		RetentionN:    subscription.RetentionN,

		HealthStatus:   string(subscription.Health.Status(time.Now().UTC())),
		LastErrorClass: string(subscription.Health.LastErrorClass),
		FailingSince:   formatOptionalTime(subscription.Health.FailingSince),
		NextPollAt:     formatOptionalTime(subscription.Health.NextPollAt),
		RetiredAt:      formatOptionalTime(subscription.Health.RetiredAt),
		MovedAt:        formatOptionalTime(subscription.Health.MovedAt),
	}, nil
}

// refreshSubscription makes one Subscription due for polling now, a retired
// one included, and enqueues the poll job. A Manager may refresh any
// Subscription in a Library it can see; anyone else only one they follow.
// One refresh per Subscription per subscriptionRefreshGap.
func (h *Handler) refreshSubscription(ctx context.Context, scope auth.Scope, req request) (SubscriptionRefreshInfo, error) {
	if scope.DeviceRole != store.DeviceRoleManager && !canFollowFeeds(scope) {
		return SubscriptionRefreshInfo{}, clientError("adult profile or manager role required")
	}
	id := store.SubscriptionID(trimmedVariable(req, "id"))
	if _, err := h.visibleSubscription(ctx, scope, id); err != nil {
		return SubscriptionRefreshInfo{}, err
	}
	if scope.DeviceRole != store.DeviceRoleManager {
		followed, err := h.store.SubscriptionFollowed(ctx, scope.ProfileID, id)
		if err != nil {
			return SubscriptionRefreshInfo{}, err
		}
		if !followed {
			return SubscriptionRefreshInfo{}, clientError("unknown subscription")
		}
	}
	now := time.Now().UTC()
	refreshed, err := h.store.RequestSubscriptionRefresh(ctx, id, now, subscriptionRefreshGap)
	if errors.Is(err, store.ErrSubscriptionRefreshRateLimited) {
		return SubscriptionRefreshInfo{}, clientError("subscription was refreshed recently; try again later")
	}
	if errors.Is(err, store.ErrSubscriptionNotFound) {
		return SubscriptionRefreshInfo{}, clientError("unknown subscription")
	}
	if err != nil {
		return SubscriptionRefreshInfo{}, err
	}
	if err := h.enqueueSubscriptionPoll(ctx, now); err != nil {
		return SubscriptionRefreshInfo{}, err
	}
	health := refreshed.Health
	return SubscriptionRefreshInfo{
		ID:             string(refreshed.ID),
		Title:          refreshed.Title,
		HealthStatus:   string(health.Status(now)),
		LastErrorClass: string(health.LastErrorClass),
		FailingSince:   formatOptionalTime(health.FailingSince),
		NextPollAt:     formatOptionalTime(health.NextPollAt),
	}, nil
}

// refreshAllSubscriptions (manager-gated in execute) makes every
// Subscription in a Library the caller can see, and outside its refresh gap,
// due now and enqueues the poll job. Hidden Libraries are neither refreshed
// nor counted.
func (h *Handler) refreshAllSubscriptions(ctx context.Context, scope auth.Scope, _ request) (SubscriptionRefreshAllInfo, error) {
	now := time.Now().UTC()
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return SubscriptionRefreshAllInfo{}, err
	}
	refreshed, err := h.store.RequestAllSubscriptionsRefresh(ctx, filter, now, subscriptionRefreshGap)
	if err != nil {
		return SubscriptionRefreshAllInfo{}, err
	}
	if refreshed > 0 {
		if err := h.enqueueSubscriptionPoll(ctx, now); err != nil {
			return SubscriptionRefreshAllInfo{}, err
		}
	}
	return SubscriptionRefreshAllInfo{Refreshed: refreshed}, nil
}

// enqueueSubscriptionPoll enqueues the deduped poll job. A poll already
// queued picks the refresh up; one already running reaches it on its next
// run.
func (h *Handler) enqueueSubscriptionPoll(ctx context.Context, now time.Time) error {
	job, err := ingest.NewPollJob(now)
	if err != nil {
		return err
	}
	_, err = h.store.EnqueueJob(ctx, job)
	return err
}

// visibleSubscriptionLibrary is visibleLibrary for the Subscription surface,
// with the caller's filter run through sealedFilter: a Sealed Library serves
// nothing, so its Subscriptions read exactly like a Library that does not
// exist (CORE-2955).
func (h *Handler) visibleSubscriptionLibrary(ctx context.Context, scope auth.Scope, id store.LibraryID) (bool, error) {
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return false, err
	}
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return false, err
	}
	for _, library := range libraries {
		if library.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// visibleLibrary reports whether the scope can currently see the Library —
// the same gate scanLibrary applies before touching Library-scoped state.
func (h *Handler) visibleLibrary(ctx context.Context, scope auth.Scope, id store.LibraryID) (bool, error) {
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return false, err
	}
	for _, library := range libraries {
		if library.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// addSubscription creates a Library-level feed Subscription (manager-gated in
// execute) for a Library the session can currently see.
func (h *Handler) addSubscription(ctx context.Context, scope auth.Scope, req request) (SubscriptionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	feedURL := stringVar(req, "feedURL")
	root := stringVar(req, "root")
	authHeader := stringVar(req, "authHeader")
	title := stringVar(req, "title")
	if libraryID == "" || strings.TrimSpace(feedURL) == "" {
		return SubscriptionInfo{}, clientError("libraryID and feedURL are required")
	}
	// A private-feed Authorization header is a secret (invariant #5): it goes
	// to the secure store, never the catalog DB. Refuse it up front when no
	// secure store is wired rather than silently dropping or plaintext-storing
	// it. A blank header is an anonymous feed — no secret, no rejection.
	hasAuth := strings.TrimSpace(authHeader) != ""
	if hasAuth && h.subscriptionSecrets == nil {
		return SubscriptionInfo{}, clientError("private-feed credentials are unavailable on this server")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return SubscriptionInfo{}, err
	}
	if !visible {
		return SubscriptionInfo{}, clientError("unknown library")
	}
	policy, err := h.requestedOrDefaultPolicy(ctx, req)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	// Everything is never a silent default here: the Console confirms it
	// per feed through setSubscriptionDownloadPolicy.
	if policy.Policy == store.DownloadPolicyEverything {
		return SubscriptionInfo{}, clientError("downloadPolicy everything must be set per feed after adding it")
	}
	// A blank root is the automatic folder: the Library's first root plus the
	// feed's title. A public feed is probed for its title when none is given;
	// a private one is not, since the probe carries no credential.
	if strings.TrimSpace(root) == "" {
		if strings.TrimSpace(title) == "" && !hasAuth && h.feedProber != nil && publicFeedURL(strings.TrimSpace(feedURL)) {
			if probe, err := h.feedProber.ProbeFeed(ctx, strings.TrimSpace(feedURL)); err == nil {
				title = strings.TrimSpace(probe.Title)
			}
		}
		if root, err = h.autoFeedRoot(ctx, store.LibraryID(libraryID), title, feedURL); err != nil {
			return SubscriptionInfo{}, err
		}
	}
	// Persist the row WITHOUT the credential. The auth_ref is set in a second
	// step because it derives from the server-issued Subscription ID.
	subscription, err := h.store.AddSubscription(ctx, store.Subscription{
		LibraryID: store.LibraryID(libraryID),
		FeedURL:   feedURL,
		Root:      root,
		Title:     title,
	}, time.Now().UTC())
	if err != nil {
		return SubscriptionInfo{}, err
	}
	if err := h.catalogue().SetSubscriptionDownloadPolicy(ctx, subscription.ID, policy); err != nil {
		return SubscriptionInfo{}, err
	}
	if hasAuth {
		ref := subscriptionAuthRef(subscription.ID)
		// Secure store first, then the ref: a stored ref must always resolve.
		if err := h.subscriptionSecrets.SetSecret(ref, authHeader); err != nil {
			return SubscriptionInfo{}, err
		}
		if err := h.store.SetSubscriptionAuthRef(ctx, subscription.ID, ref); err != nil {
			return SubscriptionInfo{}, err
		}
		subscription.AuthRef = ref
	}
	return h.subscriptionInfo(ctx, scope, subscription)
}

// subscriptionAuthRef derives the secure-store key for a Subscription's
// private-feed Authorization header from its server-issued ID. The ID is
// already path-safe (a "subscription-" + hex string), so the ref is a stable,
// collision-free secretFiles entry name carrying no credential.
func subscriptionAuthRef(id store.SubscriptionID) string {
	return "subscription-auth-" + string(id)
}

// removeSubscription deletes a Subscription whose Library the session can
// currently see and returns the removed row. Downloaded Media stays.
func (h *Handler) removeSubscription(ctx context.Context, scope auth.Scope, req request) (SubscriptionInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SubscriptionInfo{}, clientError("id is required")
	}
	subscription, err := h.store.Subscription(ctx, store.SubscriptionID(id))
	if err != nil {
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	if !visible {
		// Indistinguishable from a missing Subscription: a restricted
		// Library's subscriptions must not exist for unrevealed sessions.
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	removed, err := h.store.RemoveSubscription(ctx, store.SubscriptionID(id))
	if err != nil {
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	// Reap the private-feed secret so a removed Subscription leaves no orphaned
	// credential in the secure store (invariant #5). Best-effort: the row is
	// already gone, and SetSecret("") on a missing file is a no-op.
	if removed.AuthRef != "" && h.subscriptionSecrets != nil {
		_ = h.subscriptionSecrets.SetSecret(removed.AuthRef, "")
	}
	if h.subscriptionStreamRevoker != nil {
		h.subscriptionStreamRevoker.RevokeSubscription(removed.ID)
	}
	return h.subscriptionBaseInfo(ctx, scope, removed)
}

// subscriptions lists a visible Library's feed Subscriptions.
func (h *Handler) subscriptions(ctx context.Context, scope auth.Scope, req request) ([]SubscriptionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, clientError("unknown library")
	}
	subscriptions, err := h.store.Subscriptions(ctx, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	followers, err := h.store.SubscriptionFollowerCounts(ctx)
	if err != nil {
		return nil, err
	}
	infos := make([]SubscriptionInfo, len(subscriptions))
	for i, subscription := range subscriptions {
		info, err := h.subscriptionInfo(ctx, scope, subscription)
		if err != nil {
			return nil, err
		}
		info.Followers = followers[subscription.ID]
		infos[i] = info
	}
	return infos, nil
}

// FollowInfo is the viewer-safe setFollow echo: identity, display title,
// and the new follow state. Never SubscriptionInfo — that shape carries
// feedURL and root, which are manager-gated (invariant 5) and must not reach
// viewer sessions. (The private-feed credential itself is never in
// SubscriptionInfo at all — it lives in the secure store.)
type FollowInfo struct {
	ID                    string `json:"id"`
	Title                 string `json:"title"`
	Followed              bool   `json:"followed"`
	NewEntryRoute         string `json:"newEntryRoute"`
	NewEntryNotifications bool   `json:"newEntryNotifications"`
}

func (h *Handler) setFollow(ctx context.Context, scope auth.Scope, req request) (FollowInfo, error) {
	id := store.SubscriptionID(trimmedVariable(req, "subscriptionID"))
	if id == "" {
		id = store.SubscriptionID(trimmedVariable(req, "id"))
	}
	if id == "" {
		return FollowInfo{}, clientError("subscriptionID is required")
	}
	subscription, err := h.store.Subscription(ctx, id)
	if err != nil {
		return FollowInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return FollowInfo{}, err
	}
	if !visible {
		// A subscription in a Library the caller cannot see reads exactly
		// as absent — no existence oracle for restricted Libraries.
		return FollowInfo{}, clientError("unknown subscription")
	}
	on := boolVar(req, "on")
	if err := h.store.SetFollow(ctx, scope.ProfileID, id, on, time.Now().UTC()); err != nil {
		return FollowInfo{}, err
	}
	return h.followInfo(ctx, scope, subscription)
}

func (h *Handler) followInfo(ctx context.Context, scope auth.Scope, subscription store.Subscription) (FollowInfo, error) {
	followed, err := h.store.SubscriptionFollowed(ctx, scope.ProfileID, subscription.ID)
	if err != nil {
		return FollowInfo{}, err
	}
	route, err := h.followNewEntryRoute(ctx, scope, subscription.ID)
	if err != nil {
		return FollowInfo{}, err
	}
	on, err := h.store.FollowNotifications(ctx, scope.ProfileID, subscription.ID)
	if err != nil {
		return FollowInfo{}, err
	}
	return FollowInfo{ID: string(subscription.ID), Title: subscription.Title, Followed: followed, NewEntryRoute: route, NewEntryNotifications: on}, nil
}

// followNewEntryRoute is the caller's route; a scope without a Profile reads
// the default.
func (h *Handler) followNewEntryRoute(ctx context.Context, scope auth.Scope, id store.SubscriptionID) (string, error) {
	if scope.ProfileID == "" {
		return string(store.NewEntryRouteNew), nil
	}
	route, err := h.store.FollowNewEntryRoute(ctx, scope.ProfileID, id)
	return string(route), err
}

// setFollowNewEntryRoute sets where new entries of a followed Subscription go
// for the caller's Profile (CORE-2958).
func (h *Handler) setFollowNewEntryRoute(ctx context.Context, scope auth.Scope, req request) (FollowInfo, error) {
	id := store.SubscriptionID(trimmedVariable(req, "subscriptionID"))
	route := store.NewEntryRoute(trimmedVariable(req, "route"))
	if id == "" || !route.Valid() {
		return FollowInfo{}, clientError("subscriptionID and a route of new, queue-end or queue-front are required")
	}
	subscription, err := h.store.Subscription(ctx, id)
	if err != nil {
		return FollowInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return FollowInfo{}, err
	}
	if !visible {
		return FollowInfo{}, clientError("unknown subscription")
	}
	if err := h.store.SetFollowNewEntryRoute(ctx, scope.ProfileID, id, route); err != nil {
		if errors.Is(err, store.ErrNotFollowing) {
			return FollowInfo{}, clientError("follow the subscription first")
		}
		return FollowInfo{}, err
	}
	return h.followInfo(ctx, scope, subscription)
}

func (h *Handler) setSubscriptionRetention(ctx context.Context, scope auth.Scope, req request) (SubscriptionInfo, error) {
	id := store.SubscriptionID(trimmedVariable(req, "id"))
	kind := store.RetentionKind(trimmedVariable(req, "kind"))
	if id == "" || kind == "" {
		return SubscriptionInfo{}, clientError("id and kind are required")
	}
	subscription, err := h.store.Subscription(ctx, id)
	if err != nil {
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return SubscriptionInfo{}, err
	}
	if !visible {
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	v := newVars(req)
	var n *int
	if number, ok := v.Number("n"); ok {
		value := int(number)
		n = &value
	}
	if err := v.Err(); err != nil {
		return SubscriptionInfo{}, err
	}
	updated, err := h.store.SetSubscriptionRetention(ctx, id, kind, n)
	if errors.Is(err, store.ErrSubscriptionNotFound) {
		return SubscriptionInfo{}, clientError("unknown subscription")
	}
	if err != nil {
		return SubscriptionInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivitySubscriptionRetention, "subscription", subscriptionActivityTarget(subscription), updated.LibraryID); err != nil {
		return SubscriptionInfo{}, err
	}
	return h.subscriptionInfo(ctx, scope, updated)
}

func (h *Handler) associateSubscriptionEntry(ctx context.Context, scope auth.Scope, req request) (SubscriptionEntryAssociationInfo, error) {
	id := store.SubscriptionID(trimmedVariable(req, "subscriptionID"))
	guid := trimmedVariable(req, "guid")
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if id == "" || guid == "" || mediaID == "" {
		return SubscriptionEntryAssociationInfo{}, clientError("subscriptionID, guid, and mediaID are required")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return SubscriptionEntryAssociationInfo{}, clientError("unknown media")
	}
	subscription, err := h.store.Subscription(ctx, id)
	if err != nil {
		return SubscriptionEntryAssociationInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return SubscriptionEntryAssociationInfo{}, err
	}
	if !visible {
		return SubscriptionEntryAssociationInfo{}, clientError("unknown subscription")
	}
	if media.LibraryID != subscription.LibraryID {
		return SubscriptionEntryAssociationInfo{}, clientError("media does not belong to the subscription library")
	}
	association, err := h.store.AssociateSubscriptionEntryMedia(ctx, id, guid, mediaID, time.Now().UTC())
	if errors.Is(err, store.ErrSubscriptionNotFound) {
		return SubscriptionEntryAssociationInfo{}, clientError("unknown subscription")
	}
	if err != nil {
		return SubscriptionEntryAssociationInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivitySubscriptionEntryAssociation, "subscription", subscriptionActivityTarget(subscription), subscription.LibraryID); err != nil {
		return SubscriptionEntryAssociationInfo{}, err
	}
	return SubscriptionEntryAssociationInfo{
		SubscriptionID:         string(association.SubscriptionID),
		GUID:                   association.GUID,
		MediaID:                string(association.MediaID),
		Path:                   association.Path,
		ReplayedItemStateSweep: association.ReplayedItemStateSweep,
	}, nil
}

// search returns reveal-filtered Media title matches for the session scope.
func (h *Handler) search(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	text, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	filter, err := h.homeMediaFilter(ctx, scope, req, scope.LibraryFilter(), manifest.SourceSpec{})
	if err != nil {
		return nil, err
	}
	items, err := h.store.SearchMedia(ctx, filter, text, 50)
	if err != nil {
		return nil, err
	}
	// Explicit search is a deliberately-surfaced surface: muted items appear on
	// purpose (§2.2 "searchable on purpose") and carry the Muted badge (§2.7).
	if err := h.store.AnnotateMuted(ctx, scope.ProfileID, scope.LibraryFilter(), items); err != nil {
		return nil, err
	}
	if err := h.annotateCards(ctx, scope, items); err != nil {
		return nil, err
	}
	resp := make([]SourceItem, len(items))
	for i, item := range items {
		resp[i] = h.sourceItem(item, scope.Revealed)
	}
	return resp, nil
}

func (h *Handler) searchFeeds(ctx context.Context, scope auth.Scope, req request) ([]FeedSearchResult, error) {
	if scope.DeviceRole != store.DeviceRoleManager && scope.Profile != store.ProfileAdult {
		return nil, clientError("adult profile or manager role required")
	}
	query, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	if query == "" {
		return nil, clientError("query is required")
	}
	if h.feedSearcher == nil {
		return []FeedSearchResult{}, nil
	}
	results, err := h.feedSearcher.SearchFeeds(ctx, query)
	if errors.Is(err, ErrFeedSearchThrottled) {
		return nil, &l10n.Error{Key: l10n.FeedSearchThrottled, Err: ErrFeedSearchThrottled}
	}
	if errors.Is(err, ErrFeedSearchInvalidURL) {
		return nil, &l10n.Error{Key: l10n.FeedSearchInvalidURL, Err: ErrFeedSearchInvalidURL}
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	deduped := make([]FeedSearchResult, 0, len(results))
	for _, result := range results {
		if strings.TrimSpace(result.FeedURL) == "" || seen[result.FeedURL] {
			continue
		}
		seen[result.FeedURL] = true
		result.ArtworkURL = h.serverArtworkURL(result.ArtworkURL)
		deduped = append(deduped, result)
	}
	return deduped, nil
}

// searchEntities returns reveal-filtered Entity matches (title + declared
// Searchable field values) for the session scope — the second result list
// beside search's Media list, kept a sibling field so the existing search
// shape stays a bare item array.
func (h *Handler) searchEntities(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	text, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	items, err := h.store.SearchBrowsableEntities(ctx, scope.LibraryFilter(), text, 50, h.entityBrowseRules)
	if err != nil {
		return nil, err
	}
	// Entity search results badge muted entities (kind-aware: an entity id that is
	// a direct or broad ENTITY mute target, §2.7).
	if err := h.store.AnnotateMuted(ctx, scope.ProfileID, scope.LibraryFilter(), items); err != nil {
		return nil, err
	}
	if err := h.annotateCards(ctx, scope, items); err != nil {
		return nil, err
	}
	resp := make([]SourceItem, len(items))
	for i, item := range items {
		resp[i] = h.sourceItem(item, scope.Revealed)
	}
	return resp, nil
}

// RevealState reports the session's reveal state after a reveal mutation.
// RevealPinSet mirrors SessionInfo.RevealPinSet.
type RevealState struct {
	Revealed     bool `json:"revealed"`
	RevealPinSet bool `json:"revealPinSet"`
}

const (
	revealAttemptAction       = "reveal"
	revealAttemptWindow       = 5 * time.Minute
	profileEntryAttemptAction = store.ProfileEntryAttemptAction
)

// pinAttemptKeys is the per-(Profile, Device) lane plus a global per-Profile
// lane, so many Devices cannot multiply one Profile's PIN guess budget. Neither
// lane includes the session: a Device can renew into a new session with only its
// device secret, which would hand it a fresh lane (CORE-2108).
func pinAttemptKeys(profile store.ProfileID, device store.DeviceID) []string {
	return store.ProfileEntryAttemptKeys(profile, device)
}

// recordPINSuccess clears every lane in keys after a correct PIN.
func (h *Handler) recordPINSuccess(ctx context.Context, action string, keys []string, now time.Time) error {
	for _, key := range keys {
		if err := h.store.RecordAuthAttempt(ctx, store.AuthAttempt{OccurredAt: now, Action: action, Key: key, Success: true}); err != nil {
			return err
		}
	}
	return nil
}

// revealBackoff is the Reveal-PIN lane's exponential-backoff curve (ADR-0012
// §3): the lockout grows with consecutive failed reveal attempts and resets on
// a correct PIN. Reveal is the family-safety boundary — a flat counter falls to
// a cheap brute force, so the delay doubles per failure up to MaxDelay.
var revealBackoff = store.AuthBackoff{
	Window:       revealAttemptWindow,
	FreeAttempts: 5,
	BaseDelay:    2 * time.Second,
	MaxDelay:     revealAttemptWindow,
}

// profileEntryBackoff is shared with the session issue route, so both entry
// paths throttle one lane alike (CORE-3618).
var profileEntryBackoff = store.ProfileEntryBackoff

// APITokenInfo is the wire shape for one admin API token —
// list metadata only; no secret material in any form.
type APITokenInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
	Revoked    bool   `json:"revoked"`
	// Access is the token tier (CORE-2095): cli, diagnostics or agent.
	Access string `json:"access"`
	// ExpiresAt is when the token stops verifying (CORE-4044); omitted when
	// it never expires.
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// CreatedAPITokenInfo carries the full token string exactly once, from the
// create mutation's response. It is never queryable again.
type CreatedAPITokenInfo struct {
	Token string       `json:"token"`
	Info  APITokenInfo `json:"info"`
}

type BackupInfo struct {
	Manifest string `json:"manifest"`
}

// BackupHistoryEntry is one published backup set surfaced to admin clients:
// its directory, ISO-8601 creation time, on-disk size, whether it passes
// confined integrity verification, and a sanitized failure reason. It never
// carries a computed checksum of an arbitrary server file.
type BackupHistoryEntry struct {
	Directory string `json:"directory"`
	CreatedAt string `json:"createdAt"`
	SizeBytes int64  `json:"sizeBytes"`
	Valid     bool   `json:"valid"`
	Error     string `json:"error,omitempty"`
	// KeyFingerprint is the public wrap-key fingerprint the set was sealed to
	// (empty for a plaintext set). KeyState is "current" when it matches the
	// data directory's wrap key, "archived" when it names an earlier key, and
	// empty when either fingerprint is unknown (BKUP-14 key-to-archive map).
	KeyFingerprint string `json:"keyFingerprint"`
	KeyState       string `json:"keyState"`
}

// VerifyBackupInfo is the result of the admin verifyBackup mutation: whether the
// backup set passed confined integrity verification and a sanitized reason on
// failure.
type VerifyBackupInfo struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (h *Handler) backup(ctx context.Context, req request) (BackupInfo, error) {
	dest := stringVar(req, "dest")
	if strings.TrimSpace(dest) == "" {
		return BackupInfo{}, clientError("dest is required")
	}
	var (
		result store.BackupResult
		err    error
	)
	if h.libEncrypt != nil {
		result, err = h.store.BackupWithOptions(ctx, dest, store.BackupOptions{EncryptedLibraryDBCipher: h.libEncryptDBCipher()})
	} else {
		result, err = h.store.Backup(ctx, dest)
	}
	if err != nil {
		return BackupInfo{}, err
	}
	return BackupInfo{Manifest: result.Manifest}, nil
}

// backupHistory lists the published backup sets under dest (newest first),
// verifying each through the store's confined VerifyBackupSet so the read cannot
// be aimed at arbitrary server files. dest is guarded to the sanctioned backup
// allowlist by the store.
func (h *Handler) backupHistory(ctx context.Context, req request) ([]BackupHistoryEntry, error) {
	dest := stringVar(req, "dest")
	if strings.TrimSpace(dest) == "" {
		return nil, clientError("dest is required")
	}
	summaries, err := h.store.BackupHistory(ctx, dest)
	if err != nil {
		return nil, err
	}
	currentKey := h.currentBackupKeyFingerprint()
	entries := make([]BackupHistoryEntry, 0, len(summaries))
	for _, summary := range summaries {
		createdAt := ""
		if !summary.CreatedAt.IsZero() {
			createdAt = summary.CreatedAt.UTC().Format(time.RFC3339Nano)
		}
		entries = append(entries, BackupHistoryEntry{
			Directory: summary.Directory,
			CreatedAt: createdAt,
			SizeBytes: summary.SizeBytes,
			Valid:     summary.Valid,
			Error:     summary.Error,

			KeyFingerprint: summary.KeyFingerprint,
			KeyState:       backupKeyState(summary.KeyFingerprint, currentKey),
		})
	}
	return entries, nil
}

// verifyBackup runs the store's confined integrity verification over a published
// backup set identified by its manifest path. It never restores or mutates and
// returns only a sanitized pass/fail — never a checksum of an arbitrary file.
func (h *Handler) verifyBackup(ctx context.Context, req request) (VerifyBackupInfo, error) {
	manifestPath := stringVar(req, "manifest")
	if strings.TrimSpace(manifestPath) == "" {
		return VerifyBackupInfo{}, clientError("manifest is required")
	}
	if err := h.store.VerifyBackupSet(ctx, manifestPath); err != nil {
		if store.IsConfinedBackupIntegrityError(err) {
			h.recordManualBackupIntegrityFailure(manifestPath)
		}
		return VerifyBackupInfo{OK: false, Error: err.Error()}, nil
	}
	h.recordManualBackupVerified(manifestPath)
	return VerifyBackupInfo{OK: true}, nil
}

func (h *Handler) apiTokens(ctx context.Context) ([]APITokenInfo, error) {
	tokens, err := h.store.APITokens(ctx)
	if err != nil {
		return nil, err
	}
	infos := make([]APITokenInfo, 0, len(tokens))
	for _, token := range tokens {
		infos = append(infos, apiTokenInfo(token))
	}
	return infos, nil
}

func (h *Handler) createAPIToken(ctx context.Context, scope auth.Scope, req request) (CreatedAPITokenInfo, error) {
	name := trimmedVariable(req, "name")
	if name == "" {
		return CreatedAPITokenInfo{}, clientError("name is required")
	}
	token, secret, err := h.store.CreateAPIToken(ctx, name, time.Now().UTC())
	if err != nil {
		return CreatedAPITokenInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityTokenCreate, "token", token.ID, ""); err != nil {
		return CreatedAPITokenInfo{}, err
	}
	return CreatedAPITokenInfo{Token: secret, Info: apiTokenInfo(token)}, nil
}

func (h *Handler) revokeAPIToken(ctx context.Context, scope auth.Scope, req request) (APITokenInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return APITokenInfo{}, clientError("id is required")
	}
	if err := h.store.RevokeAPIToken(ctx, id); err != nil {
		return APITokenInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityTokenRevoke, "token", id, ""); err != nil {
		return APITokenInfo{}, err
	}
	tokens, err := h.store.APITokens(ctx)
	if err != nil {
		return APITokenInfo{}, err
	}
	for _, token := range tokens {
		if token.ID == id {
			return apiTokenInfo(token), nil
		}
	}
	return APITokenInfo{}, clientError("token not found")
}

func apiTokenInfo(token store.APIToken) APITokenInfo {
	info := APITokenInfo{
		ID:        token.ID,
		Name:      token.Name,
		CreatedAt: token.CreatedAt.UTC().Format(time.RFC3339),
		Revoked:   token.Revoked,
		Access:    string(token.Access),
	}
	if !token.LastUsedAt.IsZero() {
		info.LastUsedAt = token.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if !token.ExpiresAt.IsZero() {
		info.ExpiresAt = token.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return info
}

// AdminSessionInfo reports the caller's Admin Session state: the
// boolean the Console reads to decide whether to surface admin-gated screens,
// and the window's end so the UI can prompt re-auth before it lapses.
type AdminSessionInfo struct {
	Active    bool   `json:"active"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

func (h *Handler) adminSession(scope auth.Scope) AdminSessionInfo {
	if !scope.Admin {
		return AdminSessionInfo{Active: false}
	}
	return AdminSessionInfo{Active: true, ExpiresAt: scope.AdminUntil.UTC().Format(time.RFC3339)}
}

// verifyAdminSession re-authenticates with the server admin password and opens
// the short-lived Admin Session window. On any failure it returns
// the same generic client error — no signal about whether a password is set,
// whether the Profile was eligible, or whether the lockout tripped beyond the
// throttle message. The password arrives in a variable and is never logged.
// With the optional createFirst variable and no admin password on the server,
// it chooses the first password instead (CORE-1132); a server that already has
// one treats the request as an ordinary unlock.
func (h *Handler) verifyAdminSession(ctx context.Context, scope auth.Scope, req request) (AdminSessionInfo, error) {
	password := stringVar(req, "password")
	if strings.TrimSpace(password) == "" {
		return AdminSessionInfo{}, clientError("password is required")
	}
	until, err := h.auth.OpenAdminSession(ctx, scope, password, boolVar(req, "createFirst"))
	if err != nil {
		if errors.Is(err, auth.ErrAdminLocked) {
			return AdminSessionInfo{}, clientError("admin re-auth throttled")
		}
		return AdminSessionInfo{}, clientError("admin password rejected")
	}
	return AdminSessionInfo{Active: true, ExpiresAt: until.UTC().Format(time.RFC3339)}, nil
}

func (h *Handler) endAdminSession(ctx context.Context, scope auth.Scope) (AdminSessionInfo, error) {
	if err := h.auth.EndAdminSession(ctx, scope); err != nil {
		return AdminSessionInfo{}, err
	}
	return AdminSessionInfo{Active: false}, nil
}

// ScopedAPIKeyInfo is the wire shape for one scoped API key —
// list metadata only: name, granted scopes, optional Profile binding; no
// secret material in any form.
type ScopedAPIKeyInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes"`
	ProfileID  string   `json:"profileID,omitempty"`
	CreatedAt  string   `json:"createdAt"`
	LastUsedAt string   `json:"lastUsedAt,omitempty"`
	Revoked    bool     `json:"revoked"`
}

// CreatedScopedAPIKeyInfo carries the full key string exactly once, from the
// create mutation's response. It is never queryable again.
type CreatedScopedAPIKeyInfo struct {
	Key  string           `json:"key"`
	Info ScopedAPIKeyInfo `json:"info"`
}

func (h *Handler) apiKeys(ctx context.Context) ([]ScopedAPIKeyInfo, error) {
	keys, err := h.store.ScopedAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	infos := make([]ScopedAPIKeyInfo, 0, len(keys))
	for _, key := range keys {
		infos = append(infos, scopedAPIKeyInfo(key))
	}
	return infos, nil
}

func (h *Handler) createAPIKey(ctx context.Context, scope auth.Scope, req request) (CreatedScopedAPIKeyInfo, error) {
	name := trimmedVariable(req, "name")
	if name == "" {
		return CreatedScopedAPIKeyInfo{}, clientError("name is required")
	}
	scopes := stringSliceVar(req, "scopes")
	apiScopes := make([]store.APIScope, len(scopes))
	for i, s := range scopes {
		apiScopes[i] = store.APIScope(s)
	}
	profileID := store.ProfileID(trimmedVariable(req, "profileID"))
	key, secret, err := h.store.CreateScopedAPIKey(ctx, name, apiScopes, profileID, time.Now().UTC())
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			return CreatedScopedAPIKeyInfo{}, clientError(string(verr))
		}
		return CreatedScopedAPIKeyInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityKeyCreate, "key", key.ID, ""); err != nil {
		return CreatedScopedAPIKeyInfo{}, err
	}
	return CreatedScopedAPIKeyInfo{Key: secret, Info: scopedAPIKeyInfo(key)}, nil
}

func (h *Handler) revokeAPIKey(ctx context.Context, scope auth.Scope, req request) (ScopedAPIKeyInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return ScopedAPIKeyInfo{}, clientError("id is required")
	}
	if err := h.store.RevokeScopedAPIKey(ctx, id); err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			return ScopedAPIKeyInfo{}, clientError(string(verr))
		}
		return ScopedAPIKeyInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityKeyRevoke, "key", id, ""); err != nil {
		return ScopedAPIKeyInfo{}, err
	}
	keys, err := h.store.ScopedAPIKeys(ctx)
	if err != nil {
		return ScopedAPIKeyInfo{}, err
	}
	for _, key := range keys {
		if key.ID == id {
			return scopedAPIKeyInfo(key), nil
		}
	}
	return ScopedAPIKeyInfo{}, clientError("key not found")
}

func scopedAPIKeyInfo(key store.ScopedAPIKey) ScopedAPIKeyInfo {
	scopes := make([]string, len(key.Scopes))
	for i, s := range key.Scopes {
		scopes[i] = string(s)
	}
	info := ScopedAPIKeyInfo{
		ID:        key.ID,
		Name:      key.Name,
		Scopes:    scopes,
		ProfileID: string(key.ProfileID),
		CreatedAt: key.CreatedAt.UTC().Format(time.RFC3339),
		Revoked:   key.Revoked,
	}
	if !key.LastUsedAt.IsZero() {
		info.LastUsedAt = key.LastUsedAt.UTC().Format(time.RFC3339)
	}
	return info
}

// logActivity appends one ADR-0012 §11 activity-log entry for the acting
// scope. The closed entry shape carries identifiers only — never a PIN,
// code, token, or path. Reveal/relock entries carry no target: they must
// never name restricted content in their payload.
func (h *Handler) logActivity(ctx context.Context, scope auth.Scope, action, targetType, targetID string, libraryID store.LibraryID) error {
	err := h.appendMutationAudit(ctx, store.ActivityEntry{
		OccurredAt: time.Now().UTC(),
		Action:     action,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
		TargetType: targetType,
		TargetID:   targetID,
		LibraryID:  libraryID,
		TokenID:    scope.APITokenID,
		APIKeyID:   scope.APIKeyID,
	})
	if err != nil {
		// The request-level mutation.attempt is durable before dispatch, so a
		// detail-row failure cannot turn already-committed state into a false
		// client failure. The unmatched attempt remains an explicit recovery clue.
		slog.Error("mutation detail audit append failed", "action", action, "error", err)
	}
	return nil
}

// revealOps executes the Reveal-contract session mutations:
// reveal(pin) is PIN-gated and throttled per Profile and Device, relock always works,
// setRevealPin is manager-only. Managed profiles have no reveal path.
func (h *Handler) revealOps(ctx context.Context, scope auth.Scope, fields map[string]bool, req request) (map[string]any, error) {
	data := map[string]any{}
	if fields["setrevealpin"] {
		pin := stringVar(req, "pin")
		if err := h.store.SetProfileRevealPIN(ctx, scope.ProfileID, strings.TrimSpace(pin)); err != nil {
			if errors.Is(err, store.ErrNoRevealPath) {
				return nil, clientError(err.Error())
			}
			return nil, err
		}
		if err := h.logActivity(ctx, scope, store.ActivityProfileRevealPIN, "profile", string(scope.ProfileID), ""); err != nil {
			return nil, err
		}
		data["setrevealpin"] = RevealState{Revealed: scope.Revealed, RevealPinSet: true}
	}
	if fields["reveal"] {
		now := time.Now().UTC()
		attemptKeys := pinAttemptKeys(scope.ProfileID, scope.DeviceID)
		_, lockedUntil, err := h.store.ReserveAuthAttempt(ctx, revealAttemptAction, attemptKeys, now, revealBackoff)
		if err != nil {
			return nil, err
		}
		if !lockedUntil.IsZero() {
			return nil, clientError("reveal attempts throttled")
		}
		pin := stringVar(req, "pin")
		verifyErr := h.store.VerifyRevealPIN(ctx, scope.ProfileID, scope.DeviceID, strings.TrimSpace(pin))
		if verifyErr != nil {
			if errors.Is(verifyErr, store.ErrCredentialKDFBusy) || errors.Is(verifyErr, store.ErrProfilePINGuessLimit) {
				return nil, clientError("reveal attempts throttled")
			}
			if logErr := h.logActivity(ctx, scope, store.ActivityRevealDenied, "", "", ""); logErr != nil {
				return nil, logErr
			}
			if errors.Is(verifyErr, store.ErrNoRevealPath) {
				return nil, clientError(verifyErr.Error())
			}
			return nil, clientError("reveal PIN mismatch")
		}
		if recordErr := h.recordPINSuccess(ctx, revealAttemptAction, attemptKeys, now); recordErr != nil {
			return nil, recordErr
		}
		if err := h.whileScopeProfile(ctx, scope, func() error {
			return h.store.SetSessionRevealed(ctx, scope.SessionID, true)
		}); err != nil {
			return nil, err
		}
		if err := h.logActivity(ctx, scope, store.ActivityReveal, "", "", ""); err != nil {
			return nil, err
		}
		data["reveal"] = RevealState{Revealed: true, RevealPinSet: true}
	}
	if fields["relock"] {
		var restrictedMedia []store.MediaID
		if h.transcodeTerminator != nil {
			restrictedMedia, _ = h.store.SessionRestrictedStreamMediaIDs(ctx, scope.SessionID)
		}
		if err := h.whileScopeProfile(ctx, scope, func() error {
			return h.store.SetSessionRevealed(ctx, scope.SessionID, false)
		}); err != nil {
			return nil, err
		}
		if h.transcodeTerminator != nil {
			for _, mediaID := range restrictedMedia {
				_, wait := h.transcodeTerminator.DetachPlayback(scope.SessionID, mediaID)
				wait()
			}
		}
		if err := h.logActivity(ctx, scope, store.ActivityRelock, "", "", ""); err != nil {
			return nil, err
		}
		pinSet, err := h.store.ProfileRevealPINSet(ctx, scope.ProfileID)
		if err != nil {
			return nil, err
		}
		data["relock"] = RevealState{Revealed: false, RevealPinSet: pinSet}
	}
	return data, nil
}

// TrashEntry is one trashed Media item in the manager trash view.
type TrashEntry struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryID"`
	Title     string `json:"title"`
	TrashedAt string `json:"trashedAt"`
	// MergedInto is set when the Version merge folded this Media into another
	// rather than anyone deleting it; undoBatch(batchID) reverses it.
	MergedInto *TrashMergeInfo `json:"mergedInto,omitempty"`
}

// TrashMergeInfo names the merge batch that trashed a Media and the Media that
// kept its files as Versions.
type TrashMergeInfo struct {
	BatchID       string `json:"batchID"`
	SurvivorID    string `json:"survivorID"`
	SurvivorTitle string `json:"survivorTitle"`
	MergedAt      string `json:"mergedAt"`
}

// DuplicateCopySetInfo is one Media whose live Versions include likely identical
// on-disk copies. Read-only: the server never deletes these files.
type DuplicateCopySetInfo struct {
	MediaID   string              `json:"mediaID"`
	Title     string              `json:"title"`
	LibraryID string              `json:"libraryID"`
	Copies    []DuplicateCopyInfo `json:"copies"`
}

// DuplicateCopyInfo is one file of a DuplicateCopySetInfo.
type DuplicateCopyInfo struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	Label     string `json:"label"`
}

// trashMedia soft-deletes a visible Media item and returns the updated trash.
func (h *Handler) trashMedia(ctx context.Context, scope auth.Scope, req request) ([]TrashEntry, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	media, err := h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown media")
	}
	if err := h.store.TrashMedia(ctx, store.MediaID(mediaID), scope.LibraryWriteFilter(store.LibraryWriteManager)); err != nil {
		return nil, clientError("unknown media")
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaTrash, "media", mediaID, media.LibraryID); err != nil {
		return nil, err
	}
	return h.trashList(ctx, scope)
}

// restoreMedia returns a trashed item to its Library and the updated trash.
func (h *Handler) restoreMedia(ctx context.Context, scope auth.Scope, req request) ([]TrashEntry, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	trashed, err := h.store.TrashedMediaList(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	var libraryID store.LibraryID
	for _, entry := range trashed {
		if entry.ID == store.MediaID(mediaID) {
			libraryID = entry.LibraryID
			break
		}
	}
	if err := h.store.RestoreMedia(ctx, store.MediaID(mediaID), scope.LibraryWriteFilter(store.LibraryWriteManager)); err != nil {
		if errors.Is(err, store.ErrRestoreMergedVersion) {
			return nil, clientError(err.Error())
		}
		return nil, clientError("unknown media")
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaRestore, "media", mediaID, libraryID); err != nil {
		return nil, err
	}
	return h.trashList(ctx, scope)
}

// purgeTrash permanently removes retained trashed Media older than the supplied
// cutoff. It is Admin-Session gated in execute(), requires a revealed manager
// session because the purge is global across Libraries, and still delegates the
// Custodial-Library exemption to store.PurgeTrashedBefore.
func (h *Handler) purgeTrash(ctx context.Context, scope auth.Scope, req request) (BulkOpResult, error) {
	if !scope.Revealed {
		return BulkOpResult{}, clientError("reveal required to purge trash")
	}
	v := newVars(req)
	confirm, ok := v.Bool("confirm")
	if err := v.Err(); err != nil {
		return BulkOpResult{}, err
	}
	if !ok || !confirm {
		return BulkOpResult{}, clientError("confirm is required to purge trash")
	}
	beforeText := strings.TrimSpace(stringVar(req, "before"))
	if beforeText == "" {
		return BulkOpResult{}, clientError("before is required")
	}
	before, err := time.Parse(time.RFC3339, beforeText)
	if err != nil {
		return BulkOpResult{}, clientError("before must be an RFC3339 date-time")
	}
	purged, err := h.store.PurgeTrashedMediaBefore(ctx, before.UTC())
	if len(purged) > 0 && h.libraryObserver != nil {
		h.libraryObserver.MediaPurged(ctx, purged)
	}
	if err != nil {
		return BulkOpResult{}, err
	}
	return BulkOpResult{Affected: len(purged)}, nil
}

func (h *Handler) trashList(ctx context.Context, scope auth.Scope) ([]TrashEntry, error) {
	entries, err := h.store.TrashedMediaList(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	resp := make([]TrashEntry, len(entries))
	for i, entry := range entries {
		resp[i] = TrashEntry{
			ID:        string(entry.ID),
			LibraryID: string(entry.LibraryID),
			Title:     entry.Title,
			TrashedAt: entry.TrashedAt.UTC().Format(time.RFC3339),
		}
		if merge := entry.Merge; merge != nil {
			resp[i].MergedInto = &TrashMergeInfo{
				BatchID:       merge.BatchID,
				SurvivorID:    string(merge.Survivor),
				SurvivorTitle: merge.SurvivorTitle,
				MergedAt:      merge.MergedAt.UTC().Format(time.RFC3339),
			}
		}
	}
	return resp, nil
}

// duplicateCopies lists Media whose live Versions include likely identical
// on-disk copies, for a manager to clean up on disk.
func (h *Handler) duplicateCopies(ctx context.Context, scope auth.Scope) ([]DuplicateCopySetInfo, error) {
	sets, err := h.store.DuplicateCopies(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	resp := make([]DuplicateCopySetInfo, len(sets))
	for i, set := range sets {
		copies := make([]DuplicateCopyInfo, len(set.Copies))
		for j, file := range set.Copies {
			copies[j] = DuplicateCopyInfo{Path: file.Path, SizeBytes: file.SizeBytes, Label: file.VersionLabel}
		}
		resp[i] = DuplicateCopySetInfo{
			MediaID:   string(set.MediaID),
			Title:     set.Title,
			LibraryID: string(set.LibraryID),
			Copies:    copies,
		}
	}
	return resp, nil
}

// ActivityEntryInfo is one activity-log entry on the wire.
type ActivityEntryInfo struct {
	ID         string `json:"id"`
	OccurredAt string `json:"occurredAt"`
	Action     string `json:"action"`
	// Reversible is true when the action is recoverable via Restore (trash-routed
	// operations). Derived from the closed action vocabulary; not stored. Used by
	// E2E audit assertions.
	Reversible bool   `json:"reversible"`
	SessionID  string `json:"sessionID"`
	DeviceID   string `json:"deviceID"`
	ProfileID  string `json:"profileID"`
	TargetType string `json:"targetType,omitempty"`
	TargetID   string `json:"targetID,omitempty"`
	LibraryID  string `json:"libraryID,omitempty"`
	TokenID    string `json:"tokenID,omitempty"`
	APIKeyID   string `json:"apiKeyID,omitempty"`
	// SystemActor names the server subsystem that wrote the entry on its own
	// ("scan"), when no session, token or key acted.
	SystemActor         string                     `json:"systemActor,omitempty"`
	MediaRelationChange *store.MediaRelationChange `json:"mediaRelationChange,omitempty"`
}

// activityReversible returns true for operations routed through Trash and
// recoverable via Restore. False for config changes, auth events, and
// irreversible purges.
func activityReversible(action string) bool {
	switch action {
	case store.ActivityMediaTrash, store.ActivityMediaRestore:
		return true
	default:
		return false
	}
}

// activityLog pages the activity log newest first. Managers read the whole
// log; every other session reads only its own Profile's entries. Both reads
// pass through the caller's reveal filter — an entry referencing a Library
// the session cannot see is omitted as if it never existed.
func (h *Handler) activityLog(ctx context.Context, scope auth.Scope, req request) ([]ActivityEntryInfo, error) {
	query := store.ActivityQuery{
		Filter: scope.LibraryFilter(),
		Limit:  boundedIntVar(req, "limit", 50, 200),
		Offset: nonNegativeIntVar(req, "offset"),
	}
	isManager := scope.DeviceRole == store.DeviceRoleManager && scope.Profile != store.ProfileManaged
	if !isManager {
		query.ProfileID = scope.ProfileID
	}
	entries, err := h.store.ActivityEntries(ctx, query)
	if err != nil {
		return nil, err
	}
	resp := make([]ActivityEntryInfo, len(entries))
	for i, entry := range entries {
		resp[i] = ActivityEntryInfo{
			ID:          strconv.FormatInt(entry.ID, 10),
			OccurredAt:  entry.OccurredAt.UTC().Format(time.RFC3339),
			Action:      entry.Action,
			Reversible:  activityReversible(entry.Action),
			SessionID:   string(entry.SessionID),
			DeviceID:    string(entry.DeviceID),
			ProfileID:   string(entry.ProfileID),
			TargetType:  entry.TargetType,
			TargetID:    entry.TargetID,
			LibraryID:   string(entry.LibraryID),
			SystemActor: entry.SystemActor(),
		}
		if isManager {
			resp[i].TokenID = entry.TokenID
			resp[i].APIKeyID = entry.APIKeyID
		}
	}
	return resp, nil
}

// activityEntry returns one activity-log entry by its string id (ATEST-26:
// E2E audit assertion). Access is self-scoped like activityLog: managers can
// read any entry; non-managers can only read their own Profile's entries.
func (h *Handler) activityEntry(ctx context.Context, scope auth.Scope, req request) (ActivityEntryInfo, error) {
	idStr := trimmedVariable(req, "id")
	if idStr == "" {
		return ActivityEntryInfo{}, clientError("id is required")
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		return ActivityEntryInfo{}, clientError("id must be a positive integer string")
	}
	entry, err := h.store.ActivityByID(ctx, id, scope.LibraryFilter())
	if err != nil {
		return ActivityEntryInfo{}, err
	}
	isManager := scope.DeviceRole == store.DeviceRoleManager && scope.Profile != store.ProfileManaged
	if !isManager && entry.ProfileID != scope.ProfileID {
		return ActivityEntryInfo{}, clientError("not found")
	}
	info := ActivityEntryInfo{
		ID:          strconv.FormatInt(entry.ID, 10),
		OccurredAt:  entry.OccurredAt.UTC().Format(time.RFC3339),
		Action:      entry.Action,
		Reversible:  activityReversible(entry.Action),
		SessionID:   string(entry.SessionID),
		DeviceID:    string(entry.DeviceID),
		ProfileID:   string(entry.ProfileID),
		TargetType:  entry.TargetType,
		TargetID:    entry.TargetID,
		LibraryID:   string(entry.LibraryID),
		SystemActor: entry.SystemActor(),
	}
	if isManager {
		info.TokenID = entry.TokenID
		info.APIKeyID = entry.APIKeyID
		info.MediaRelationChange = entry.MediaRelationChange
	}
	return info, nil
}

// PlaybackReport echoes the stored engagement state after reportPlayback.
type PlaybackReport struct {
	MediaID         string `json:"mediaID"`
	PositionSeconds int    `json:"positionSeconds"`
	Watched         bool   `json:"watched"`
	// Duplicate is true when the report's eventID was already applied for
	// this owner and Device: nothing was written and the fields echo the
	// stored state (CORE-3619, C6).
	Duplicate bool `json:"duplicate"`
}

// rejectReport marks a reportPlayback refusal a retry cannot change: it keeps
// its code and carries REPORT_REJECTED (CORE-3619, C10).
func rejectReport(message clientError) error {
	return reasonedClientError{message: message, reason: ErrorReasonReportRejected}
}

// historyMismatch is the HISTORY_MISMATCH refusal: the named history token is
// not the owner's current one (CORE-3619, C6, C7).
func historyMismatch() error {
	return reasonedClientError{message: clientError("history token does not match"), reason: ErrorReasonHistoryMismatch}
}

// reportPlayback records the session Profile's playback position for a Media
// item it can currently see (the engagement write is reveal-gated the same
// way the read is).
//
// The ambient flag marks an engagement-silent ambient play: the
// Ambient Display posture advances muted media as atmosphere, not intent, and
// must emit no Engagement Event — no resume position, no play count, no
// recently-played row — so ambient viewing never pollutes continue-watching or
// any engagement projection. An ambient report still reveal-resolves the Media
// (so it cannot probe hidden items) and echoes the stored state back, but
// performs NO write: the engagement DB is left untouched.
//
// A report that names eventID and expectedHistoryToken (an offline report,
// CORE-3619) is checked against the owner's history token before anything
// else, so a stale token answers HISTORY_MISMATCH even when the Media is gone
// (O1). The store compares it again in the writing transaction and records
// eventID in the owner and Device ledger there; a repeat answers Duplicate.
func (h *Handler) reportPlayback(ctx context.Context, scope auth.Scope, req request) (PlaybackReport, error) {
	history, err := h.reportHistoryGuard(ctx, scope, req)
	if err != nil {
		return PlaybackReport{}, err
	}
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return PlaybackReport{}, rejectReport("mediaID is required")
	}
	positionSeconds := intVar(req, "positionSeconds")
	durationSeconds := intVar(req, "durationSeconds")
	finished := boolVar(req, "finished")
	ambient := boolVar(req, "ambient")
	// eventTimeMS is the client's monotonic instant the
	// reported position was observed — never server-arrival time. A pre-upgrade
	// client omits it (int64Var reads missing/zero the same, 0), which the store
	// guard treats as "no event-time" (legacy unconditional-overwrite behavior).
	eventTimeMS := int64Var(req, "eventTimeMS")
	// paused says whether the player was paused when it reported, so play
	// history credits no time after a paused report (CORE-1703). Optional: a
	// client that omits it reads as playing.
	var paused *bool
	if p, ok := req.Variables["paused"].(bool); ok {
		paused = &p
	}
	// playedMS is the time, in milliseconds, the client has actually played
	// under playbackID so far (not paused, seeking or buffering); play history
	// credits its growth (CORE-1703). Optional: nil when omitted.
	var playedMS *int64
	if raw, ok := req.Variables["playedMS"]; ok && raw != nil {
		v, ok := playedMSVar(raw)
		if !ok {
			return PlaybackReport{}, rejectReport("playedMS must be a non-negative integer")
		}
		playedMS = &v
	}
	// playbackID is the client's random ID for this play: new each time the
	// player starts the item, kept across pauses and seeks. Play history
	// groups a play by it (CORE-1703). Optional for older clients.
	// It is checked exactly as sent, never trimmed (store.ValidatePlaybackID).
	playbackID := stringVar(req, "playbackID")
	if err := store.ValidatePlaybackID(playbackID); err != nil {
		return PlaybackReport{}, rejectReport(clientError(err.Error()))
	}
	grantID := trimmedVariable(req, "grantID")
	var sequence *int64
	if raw, ok := req.Variables["sequence"]; ok && raw != nil {
		v, ok := playedMSVar(raw)
		if !ok {
			return PlaybackReport{}, rejectReport("sequence must be a non-negative integer")
		}
		sequence = &v
	}
	// rebufferMS is the time, in milliseconds, the player spent rebuffering
	// since its previous report. Optional; a client that sends it at all has
	// its stalls taken from it instead of inferred (CORE-3842).
	var rebufferMS *int64
	if raw, ok := req.Variables["rebufferMS"]; ok && raw != nil {
		v, ok := playedMSVar(raw)
		if !ok || v > maxRebufferMS {
			return PlaybackReport{}, rejectReport("rebufferMS must be a whole number from 0 to 3600000")
		}
		rebufferMS = &v
	}
	// REPORT_REJECTED is for refusals a retry cannot change: a missing or
	// hidden Media (the store answers a ValidationError) or a bad argument. A
	// store failure stays a plain error the client retries.
	media, err := h.store.Media(ctx, store.MediaID(mediaID), scope.PlaybackFilter())
	var invalid store.ValidationError
	if errors.As(err, &invalid) {
		return PlaybackReport{}, rejectReport("unknown media")
	}
	if err != nil {
		return PlaybackReport{}, err
	}
	if durationSeconds <= 0 {
		durationSeconds = media.DurationSeconds
	}
	h.notePlaybackActivity(ctx, scope, media.ID)
	// Stall diagnosis sees a report only once it is accepted, so a retried
	// eventID (answered duplicate) cannot count its rebuffering twice.
	if ambient {
		h.observeStallReport(scope, media.ID, positionSeconds, paused, rebufferMS)
		// Engagement-silent: no write. Echo back the Profile's
		// EXISTING stored state for the Media unchanged — an ambient play never
		// creates, advances, or clears a progress row. With no prior row the
		// zero value (unwatched, position 0) is returned.
		if scope.IsPlayerBound() {
			return PlaybackReport{MediaID: string(media.ID)}, nil
		}
		progress, _, err := h.store.PlaybackProgressFor(ctx, scope.ProfileID, media.ID)
		if err != nil {
			return PlaybackReport{}, err
		}
		return PlaybackReport{
			MediaID:         string(media.ID),
			PositionSeconds: progress.PositionSeconds,
			Watched:         progress.Watched,
		}, nil
	}
	progress, err := h.reportPlaybackForScope(ctx, scope, media, store.PlaybackProgress{
		PositionSeconds: positionSeconds,
		DurationSeconds: durationSeconds,
		EventTimeMS:     eventTimeMS,
		Paused:          paused,
		PlaybackID:      playbackID,
		PlayedMS:        playedMS,
		GrantID:         grantID,
		ReportSequence:  sequence,
		History:         history,
	}, finished)
	switch {
	case errors.Is(err, store.ErrHistoryMismatch):
		return PlaybackReport{}, historyMismatch()
	case errors.Is(err, store.ErrHistoryLedgerUnkeyed):
		return PlaybackReport{}, rejectReport("offline report has no Device or session")
	case errors.Is(err, store.ErrHistoryOwnerGone) && history.EventID != "":
		// A guarded report answers a gone owner as the precheck does, so the
		// client recovers the same way whichever side of the deletion it hit.
		return PlaybackReport{}, historyMismatch()
	case errors.Is(err, store.ErrHistoryOwnerGone):
		return PlaybackReport{}, rejectReport("the Profile's history was deleted")
	case errors.As(err, &invalid):
		return PlaybackReport{}, rejectReport(clientError(invalid.Error()))
	case errors.Is(err, store.ErrHistoryEventDuplicate):
		stored, _, err := h.store.PlaybackProgressFor(ctx, scope.ProfileID, media.ID)
		if err != nil {
			return PlaybackReport{}, err
		}
		return PlaybackReport{
			MediaID:         string(media.ID),
			PositionSeconds: stored.PositionSeconds,
			Watched:         stored.Watched,
			Duplicate:       true,
		}, nil
	case err != nil:
		return PlaybackReport{}, err
	}
	h.observeStallReport(scope, media.ID, positionSeconds, paused, rebufferMS)
	return PlaybackReport{
		MediaID:         string(media.ID),
		PositionSeconds: progress.PositionSeconds,
		Watched:         progress.Watched,
	}, nil
}

// reportHistoryGuard reads reportPlayback's eventID and expectedHistoryToken.
// Neither present (absent or null): no guard. A present field, even an empty
// or non-string one, makes the report guarded, so a malformed guard is
// refused rather than written unguarded. A guarded report needs both as
// non-empty strings, a player-bound session cannot name them (it has no owner
// history), and the token must be the owner's current one.
func (h *Handler) reportHistoryGuard(ctx context.Context, scope auth.Scope, req request) (store.HistoryGuard, error) {
	rawEvent, rawExpected := req.Variables["eventID"], req.Variables["expectedHistoryToken"]
	if rawEvent == nil && rawExpected == nil {
		return store.HistoryGuard{}, nil
	}
	if scope.IsPlayerBound() {
		return store.HistoryGuard{}, rejectReport("a player-bound report cannot name a history token")
	}
	eventID, eventOK := rawEvent.(string)
	expected, expectedOK := rawExpected.(string)
	if !eventOK || !expectedOK || eventID == "" || expected == "" {
		return store.HistoryGuard{}, rejectReport("eventID and expectedHistoryToken must be sent together")
	}
	ok, err := h.store.HistoryTokenMatches(ctx, scope.OwnerID, expected)
	if err != nil {
		return store.HistoryGuard{}, err
	}
	if !ok {
		return store.HistoryGuard{}, historyMismatch()
	}
	if err := store.ValidateHistoryEventID(eventID); err != nil {
		return store.HistoryGuard{}, rejectReport(clientError(err.Error()))
	}
	if int64Var(req, "eventTimeMS") <= 0 {
		return store.HistoryGuard{}, rejectReport("a report naming eventID must send eventTimeMS")
	}
	return store.HistoryGuard{OwnerID: scope.OwnerID, EventID: eventID, ExpectedToken: expected, SessionID: scope.SessionID}, nil
}

// RecordPlaybackProgress records a playback position reported through the
// public /v1 client API for the Scope's Profile. It resolves the Media with the
// same reveal filter as reportPlayback (an error means unknown or hidden), and
// then applies the same resume policy and scrobble transition. The report's
// ProfileID and MediaID come from the Scope and the resolved Media; a zero
// DurationSeconds falls back to the Media's duration.
func (h *Handler) RecordPlaybackProgress(ctx context.Context, scope auth.Scope, report store.PlaybackProgress, finished bool) (store.PlaybackProgress, error) {
	media, err := h.store.Media(ctx, report.MediaID, scope.PlaybackFilter())
	if err != nil {
		return store.PlaybackProgress{}, err
	}
	if report.DurationSeconds <= 0 {
		report.DurationSeconds = media.DurationSeconds
	}
	h.notePlaybackActivity(ctx, scope, media.ID)
	h.observeStallReport(scope, media.ID, report.PositionSeconds, report.Paused, nil)
	return h.reportPlaybackForScope(ctx, scope, media, report, finished)
}

// maxRebufferMS bounds one report's rebufferMS at an hour.
const maxRebufferMS = 3_600_000

// observeStallReport adds a playback report to the in-memory stall timeline
// (CORE-3842). It keeps the session, the Media, the position and whether the
// player was paused or rebuffering; a report without a session is dropped.
func (h *Handler) observeStallReport(scope auth.Scope, mediaID store.MediaID, positionSeconds int, paused *bool, rebufferMS *int64) {
	if h.stallDiagnosis == nil {
		return
	}
	rep := stalldiag.Report{
		Stream:          stalldiag.StreamKey{SessionID: string(scope.SessionID), MediaID: string(mediaID)},
		At:              time.Now(),
		PositionSeconds: float64(positionSeconds),
		Paused:          paused != nil && *paused,
	}
	if rebufferMS != nil {
		rep.RebufferReported = true
		rep.Rebuffer = time.Duration(*rebufferMS) * time.Millisecond
	}
	h.stallDiagnosis.ObserveReport(rep)
}

func (h *Handler) reportPlaybackForScope(ctx context.Context, scope auth.Scope, media store.Media, report store.PlaybackProgress, finished bool) (store.PlaybackProgress, error) {
	if !scope.IsPlayerBound() {
		return h.recordPlaybackProgress(ctx, scope, media, report, finished)
	}
	report.GrantID = strings.TrimSpace(report.GrantID)
	if strings.Contains(report.GrantID, ".") && h.tokens != nil {
		for _, target := range []streamtoken.Target{streamtoken.TargetMediaDirect, streamtoken.TargetMediaHLS} {
			if tokGrant, err := h.tokens.Verify(report.GrantID, target, scope); err == nil && tokGrant.MediaID == media.ID && tokGrant.GrantID != "" {
				report.GrantID = tokGrant.GrantID
				break
			}
		}
	}
	report.MediaID = media.ID
	report.PlayMethod = h.heldPlayMethod(scope.SessionID, media.ID)
	res, err := h.store.RecordPlayerPlaybackReport(
		ctx,
		scope.SessionID,
		scope.DeviceID,
		scope.ProfileID,
		scope.PlayerBindingGeneration,
		report,
		finished,
		h.resumePolicy(ctx, media),
		h.now().UTC(),
	)
	if err != nil {
		return store.PlaybackProgress{}, err
	}
	if !res.Accepted {
		if res.Ended {
			h.clearPlaybackPaused(scope, media.ID)
		}
		return store.PlaybackProgress{MediaID: media.ID}, nil
	}
	attributionScope := auth.Scope{
		ProfileID: res.OriginatorProfileID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
	}
	seq, prevDirty := h.stagePlaybackDirty(attributionScope.ProfileID)
	paused := report.Paused != nil && *report.Paused && !finished
	h.publishPlaybackProgress(ctx, attributionScope, media, res.PriorProgress, res.Progress, paused, finished, true, seq, prevDirty)
	return res.Progress, nil
}

// notePlaybackActivity keeps the calling session's playback of a Media on the
// live-sessions dashboard (CORE-2305). Every progress report counts, ambient
// ones included, since an ambient play still holds a stream. Best-effort: the
// dashboard is advisory, so a failed touch must not fail the report.
func (h *Handler) notePlaybackActivity(ctx context.Context, scope auth.Scope, mediaID store.MediaID) {
	_ = h.store.TouchStreamTokenActivity(ctx, scope.SessionID, scope.ProfileID, mediaID, time.Now().UTC())
	// A client with a long buffer fetches no segments for a while; its progress
	// reports keep its transcode from looking idle to admission control.
	if t, ok := h.transcodeTerminator.(interface {
		NotePlaybackActivity(store.SessionID, store.MediaID)
	}); ok {
		t.NotePlaybackActivity(scope.SessionID, mediaID)
	}
}

// playedMSVar reads reportPlayback's playedMS as /v1 does: a whole number,
// not negative. A fraction is refused, never truncated, so -0.5 cannot pass
// as zero.
func playedMSVar(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int:
		return int64(v), v >= 0
	case int64:
		return v, v >= 0
	case float64:
		if v < 0 || v != math.Trunc(v) || v >= math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

// recordPlaybackProgress writes one non-ambient position report for an already
// reveal-resolved Media and returns the stored state.
func (h *Handler) recordPlaybackProgress(ctx context.Context, scope auth.Scope, media store.Media, report store.PlaybackProgress, finished bool) (store.PlaybackProgress, error) {
	// Capture the prior watched state so we can detect the unwatched→watched
	// TRANSITION below: the scrobble observer must fire exactly
	// once per item, not on every position report past the threshold. A missing
	// prior row reads as unwatched (the zero value), which is correct.
	seqBefore := h.playbackSeq(scope.ProfileID)
	priorProgress, priorExists, err := h.store.PlaybackProgressFor(ctx, scope.ProfileID, media.ID)
	if err != nil {
		return store.PlaybackProgress{}, err
	}
	recorded, err := h.store.RecordPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID:       scope.ProfileID,
		MediaID:         media.ID,
		PositionSeconds: report.PositionSeconds,
		DurationSeconds: report.DurationSeconds,
		EventTimeMS:     report.EventTimeMS,
		DeviceID:        scope.DeviceID,
		PlayMethod:      h.heldPlayMethod(scope.SessionID, media.ID),
		PlaybackID:      report.PlaybackID,
		Paused:          report.Paused,
		PlayedMS:        report.PlayedMS,
		History:         report.History,
	}, finished, h.resumePolicy(ctx, media))
	if err != nil {
		return store.PlaybackProgress{}, err
	}
	if !recorded {
		// Nothing was written, so no page has anything to reload.
		// The answer still names the item, which has no row of its own.
		h.clearPlaybackPaused(scope, media.ID)
		priorProgress.ProfileID, priorProgress.MediaID = scope.ProfileID, media.ID
		return priorProgress, nil
	}
	paused := report.Paused != nil && *report.Paused && !finished
	seq, prevDirty := h.stagePlaybackDirty(scope.ProfileID)
	progress, exists, err := h.store.PlaybackProgressFor(ctx, scope.ProfileID, media.ID)
	if err != nil {
		if !paused {
			h.clearPlaybackPaused(scope, media.ID)
		}
		h.retainPlaybackDirty(scope.ProfileID, h.now().UTC())
		return store.PlaybackProgress{}, err
	}
	// Another report for this Profile staged between our prior read and our
	// write: the readback can match the stale prior while other pages already
	// display that report's value, so this write must still invalidate them.
	raced := scope.ProfileID != "" && seq != seqBefore+1
	changed := raced || priorExists != exists ||
		progress.PositionSeconds != priorProgress.PositionSeconds ||
		progress.DurationSeconds != priorProgress.DurationSeconds ||
		progress.Watched != priorProgress.Watched
	h.publishPlaybackProgress(ctx, scope, media, priorProgress, progress, paused, finished, changed, seq, prevDirty)
	return progress, nil
}

func (h *Handler) publishPlaybackProgress(ctx context.Context, scope auth.Scope, media store.Media, priorProgress, progress store.PlaybackProgress, paused, finished, changed bool, seq, prevDirty uint64) {
	// The scrobble observer handles the unwatched→watched transition under the
	// credited Profile and must never slow or fail the durable playback write.
	if h.watchedObserver != nil && progress.Watched && !priorProgress.Watched {
		h.notifyWatched(ctx, scope.ProfileID, media)
	}
	now := h.now().UTC()
	pausedEdge := h.notePlaybackPaused(scope, media.ID, paused, now)
	immediate := finished || progress.Watched != priorProgress.Watched || pausedEdge
	if !immediate && !changed {
		h.unstagePlaybackDirty(scope.ProfileID, seq, prevDirty)
		return
	}
	if !h.notifyPlaybackProgressAt(ctx, scope, seq, immediate, now) && pausedEdge {
		h.clearPlaybackPaused(scope, media.ID)
	}
}

const (
	playbackInvalidationCooldown = 60 * time.Second
	playbackPausedTTL            = time.Hour
	playbackPausedPruneAt        = 256
)

type playbackStreamKey struct {
	profileID store.ProfileID
	sessionID store.SessionID
	mediaID   store.MediaID
}

type playbackInvalidationState struct {
	lastEmitted time.Time
	seq         uint64
	dirtySeq    uint64
	emittedSeq  uint64
	inFlight    int
	timerSeq    uint64
	stopTimer   func() bool
}

func (s playbackInvalidationState) dirty() bool {
	return s.dirtySeq > s.emittedSeq
}

func (h *Handler) now() time.Time {
	if h.nowFunc != nil {
		return h.nowFunc()
	}
	return time.Now()
}

func (h *Handler) scheduleAfter(d time.Duration, fn func()) func() bool {
	if h.afterFunc != nil {
		return h.afterFunc(d, fn)
	}
	return time.AfterFunc(d, fn).Stop
}

func (h *Handler) notePlaybackPaused(scope auth.Scope, mediaID store.MediaID, paused bool, now time.Time) bool {
	if scope.ProfileID == "" {
		return false
	}
	key := playbackStreamKey{
		profileID: scope.ProfileID,
		sessionID: scope.SessionID,
		mediaID:   mediaID,
	}
	h.playbackInvalidationMu.Lock()
	defer h.playbackInvalidationMu.Unlock()
	if !paused {
		delete(h.playbackPaused, key)
		return false
	}
	if h.playbackPaused == nil {
		h.playbackPaused = make(map[playbackStreamKey]time.Time)
	} else if len(h.playbackPaused) >= playbackPausedPruneAt {
		for k, at := range h.playbackPaused {
			if now.Sub(at) > playbackPausedTTL {
				delete(h.playbackPaused, k)
			}
		}
	}
	_, wasPaused := h.playbackPaused[key]
	h.playbackPaused[key] = now
	return !wasPaused
}

func (h *Handler) clearPlaybackPaused(scope auth.Scope, mediaID store.MediaID) {
	if scope.ProfileID == "" {
		return
	}
	h.playbackInvalidationMu.Lock()
	delete(h.playbackPaused, playbackStreamKey{
		profileID: scope.ProfileID,
		sessionID: scope.SessionID,
		mediaID:   mediaID,
	})
	h.playbackInvalidationMu.Unlock()
}

func cancelPlaybackTimerLocked(state *playbackInvalidationState) {
	state.timerSeq++
	if state.stopTimer != nil {
		state.stopTimer()
		state.stopTimer = nil
	}
}

// playbackSeq reports the Profile's latest staged report sequence.
func (h *Handler) playbackSeq(profileID store.ProfileID) uint64 {
	h.playbackInvalidationMu.Lock()
	defer h.playbackInvalidationMu.Unlock()
	return h.playbackInvalidation[profileID].seq
}

// advancePlaybackSeq marks an engagement write outside reportPlayback, without
// staging dirty state: that write emits its own invalidation.
func (h *Handler) advancePlaybackSeq(profileID store.ProfileID) {
	if profileID == "" {
		return
	}
	h.playbackInvalidationMu.Lock()
	defer h.playbackInvalidationMu.Unlock()
	if h.playbackInvalidation == nil {
		h.playbackInvalidation = make(map[store.ProfileID]playbackInvalidationState)
	}
	state := h.playbackInvalidation[profileID]
	state.seq++
	h.playbackInvalidation[profileID] = state
}

func (h *Handler) stagePlaybackDirty(profileID store.ProfileID) (uint64, uint64) {
	if profileID == "" {
		return 0, 0
	}
	h.playbackInvalidationMu.Lock()
	defer h.playbackInvalidationMu.Unlock()
	if h.playbackInvalidation == nil {
		h.playbackInvalidation = make(map[store.ProfileID]playbackInvalidationState)
	}
	state := h.playbackInvalidation[profileID]
	prevDirty := state.dirtySeq
	state.seq++
	state.dirtySeq = state.seq
	h.playbackInvalidation[profileID] = state
	return state.seq, prevDirty
}

func (h *Handler) retainPlaybackDirty(profileID store.ProfileID, now time.Time) {
	if profileID == "" {
		return
	}
	h.playbackInvalidationMu.Lock()
	if h.playbackInvalidation[profileID].dirty() {
		h.schedulePlaybackFlushLocked(profileID, now)
	}
	h.playbackInvalidationMu.Unlock()
}

func (h *Handler) unstagePlaybackDirty(profileID store.ProfileID, seq, prevDirty uint64) {
	if profileID == "" {
		return
	}
	h.playbackInvalidationMu.Lock()
	state, ok := h.playbackInvalidation[profileID]
	if ok && state.dirtySeq == seq {
		state.dirtySeq = prevDirty
		if !state.dirty() {
			cancelPlaybackTimerLocked(&state)
		}
		h.playbackInvalidation[profileID] = state
	}
	h.playbackInvalidationMu.Unlock()
}

func (h *Handler) schedulePlaybackFlushLocked(profileID store.ProfileID, now time.Time) {
	state := h.playbackInvalidation[profileID]
	if !state.dirty() || state.stopTimer != nil {
		return
	}
	delay := playbackInvalidationCooldown
	if !state.lastEmitted.IsZero() {
		if remaining := playbackInvalidationCooldown - now.Sub(state.lastEmitted); remaining > 0 {
			delay = remaining
		}
	}
	state.timerSeq++
	timerID := state.timerSeq
	state.stopTimer = h.scheduleAfter(delay, func() {
		h.playbackInvalidationMu.Lock()
		st := h.playbackInvalidation[profileID]
		if st.timerSeq != timerID {
			h.playbackInvalidationMu.Unlock()
			return
		}
		st.stopTimer = nil
		h.playbackInvalidation[profileID] = st
		h.playbackInvalidationMu.Unlock()
		h.flushPlaybackInvalidation(context.Background(), auth.Scope{ProfileID: profileID})
	})
	h.playbackInvalidation[profileID] = state
}

// notifyPlaybackProgressAt emits a Profile-scoped engagement-changed
// invalidation after a playback write. Pause/finish/watched-transition edges
// invalidate immediately; periodic reports are throttled per Profile and
// schedule a trailing flush so open viewer pages catch up if the client stays
// paused or silent.
func (h *Handler) notifyPlaybackProgressAt(ctx context.Context, scope auth.Scope, seq uint64, immediate bool, now time.Time) bool {
	if scope.ProfileID == "" {
		return false
	}
	h.playbackInvalidationMu.Lock()
	state := h.playbackInvalidation[scope.ProfileID]
	if state.emittedSeq >= seq {
		h.playbackInvalidationMu.Unlock()
		return true
	}
	emit := immediate || (state.inFlight == 0 && (state.lastEmitted.IsZero() || now.Sub(state.lastEmitted) >= playbackInvalidationCooldown))
	if !emit {
		h.schedulePlaybackFlushLocked(scope.ProfileID, now)
		h.playbackInvalidationMu.Unlock()
		return false
	}
	state.inFlight++
	h.playbackInvalidation[scope.ProfileID] = state
	h.playbackInvalidationMu.Unlock()
	return h.emitPlaybackInvalidation(ctx, scope.ProfileID, seq, now)
}

// flushPlaybackInvalidation emits any engagement invalidation held back by
// periodic progress throttling or a failed outbox append.
func (h *Handler) flushPlaybackInvalidation(ctx context.Context, scope auth.Scope) {
	if scope.ProfileID == "" {
		return
	}
	now := h.now().UTC()
	h.playbackInvalidationMu.Lock()
	state, ok := h.playbackInvalidation[scope.ProfileID]
	if !ok || !state.dirty() {
		h.playbackInvalidationMu.Unlock()
		return
	}
	seq := state.dirtySeq
	state.inFlight++
	h.playbackInvalidation[scope.ProfileID] = state
	h.playbackInvalidationMu.Unlock()
	h.emitPlaybackInvalidation(ctx, scope.ProfileID, seq, now)
}

func (h *Handler) emitPlaybackInvalidation(ctx context.Context, profileID store.ProfileID, seq uint64, now time.Time) bool {
	err := h.store.AppendInvalidationEvent(ctx, store.InvalidationPayload{
		ProfileID: profileID,
		Reason:    store.InvalidationReasonEngagementChanged,
	}, now)

	h.playbackInvalidationMu.Lock()
	state := h.playbackInvalidation[profileID]
	state.inFlight--
	if err == nil {
		if state.lastEmitted.IsZero() || now.After(state.lastEmitted) {
			state.lastEmitted = now
		}
		if seq > state.emittedSeq {
			state.emittedSeq = seq
		}
		if !state.dirty() {
			cancelPlaybackTimerLocked(&state)
		}
	}
	h.playbackInvalidation[profileID] = state
	if state.dirty() {
		h.schedulePlaybackFlushLocked(profileID, now)
	}
	h.playbackInvalidationMu.Unlock()
	return err == nil
}

// heldPlayMethod is the play method the server decided for this session's
// playback of the Media, recorded on each progress report for play history
// (CORE-1703). With no held decision the method is left unknown rather than
// guessed.
func (h *Handler) heldPlayMethod(sessionID store.SessionID, mediaID store.MediaID) string {
	if h.playbackObserver == nil {
		return ""
	}
	seen, ok := h.playbackObserver.PlayObservation(sessionID, mediaID)
	if !ok || seen.Method == store.PlayMethodUnknown || !store.ValidPlayMethod(seen.Method) {
		return ""
	}
	return seen.Method
}

// notifyWatched resolves the watched Media's External IDs and hands the
// transition to the scrobble observer. A failure to read External IDs is
// swallowed — a scrobble is best-effort and must never fail the playback report;
// the plugin will simply skip-with-reason on no identity. The Media's
// LibraryID/Class/Title/Year ride the transition so the plugin can gate
// eligibility and map a submission without a second read.
func (h *Handler) notifyWatched(ctx context.Context, profileID store.ProfileID, media store.Media) {
	h.notifyWatchedAt(ctx, profileID, media, time.Now())
}

// notifyWatchedAt is notifyWatched for a play that happened at watchedAt, such
// as one replayed from a Device's offline log (CORE-3182).
func (h *Handler) notifyWatchedAt(ctx context.Context, profileID store.ProfileID, media store.Media, watchedAt time.Time) {
	externalIDs, err := h.store.MediaExternalIDs(ctx, media.ID)
	if err != nil {
		externalIDs = nil
	}
	// Richer outbound metadata (ADR-0098 area 7): resolve contributor/release +
	// MBIDs
	// for audio Media only. Best-effort — a nil resolver or a miss yields the
	// zero value and the submission degrades, never failing the playback report.
	var audio OutboundAudioMetadata
	if h.outboundMetadata != nil && media.Class == store.MediaClassAudio {
		audio = h.outboundMetadata.ResolveOutboundAudioMetadata(ctx, media.ID)
	}
	h.watchedObserver.Watched(WatchedTransition{
		ProfileID:   profileID,
		MediaID:     media.ID,
		LibraryID:   media.LibraryID,
		Class:       media.Class,
		Title:       media.Title,
		Year:        media.Year,
		ExternalIDs: externalIDs,
		Audio:       audio,
		WatchedAt:   watchedAt.UTC(),
	})
}

// errProfileMismatch refuses a write whose expectedProfileID is not the
// Profile the session is bound to (CORE-2177).
var errProfileMismatch = reasonedClientError{
	message: clientError("the session is bound to another profile"),
	reason:  ErrorReasonProfileMismatch,
}

// withExpectedProfile runs write under the request's optional
// expectedProfileID precondition (CORE-2177). Absent, write runs as before.
// Present, write runs only if the session is bound to that Profile when it
// applies: the store holds every Profile rebind off from the check until write
// returns, so a write a client made for one Profile can never land in the
// Profile a switchProfile moved the session to. A Profile-bound API key has no
// session to rebind, so its fixed Profile is the whole check.
func (h *Handler) withExpectedProfile(ctx context.Context, scope auth.Scope, req request, write func() error) error {
	expected, err := checkExpectedProfile(scope, req)
	if err != nil {
		return err
	}
	if expected == "" || scope.SessionID == "" {
		return write()
	}
	err = h.store.RunWhileSessionBound(ctx, scope.SessionID, expected, write)
	if errors.Is(err, store.ErrSessionProfileMismatch) {
		return errProfileMismatch
	}
	return err
}

// whileScopeProfile runs write only while the session stays bound to the
// Profile this request resolved to (CORE-2923). A write judged for that
// Profile, such as a Reveal whose PIN it verified, never lands after another
// tab switched the session to another Profile between the check and the write.
func (h *Handler) whileScopeProfile(ctx context.Context, scope auth.Scope, write func() error) error {
	if scope.SessionID == "" || scope.ProfileID == "" {
		return write()
	}
	err := h.store.RunWhileSessionBound(ctx, scope.SessionID, scope.ProfileID, write)
	if errors.Is(err, store.ErrSessionProfileMismatch) {
		return errProfileMismatch
	}
	return err
}

// checkExpectedProfile reads the optional expectedProfileID and refuses it up
// front when it is not the Profile this request resolved to. Omitted or null
// means no precondition (""); a supplied value must name a Profile, so a blank
// one is refused rather than read as absent. It never touches the store, so a
// resolver can run it before costly work; withExpectedProfile still makes the
// binding check atomic with the write.
func checkExpectedProfile(scope auth.Scope, req request) (store.ProfileID, error) {
	value, supplied := req.Variables["expectedProfileID"]
	if !supplied || value == nil {
		return "", nil
	}
	id, _ := value.(string)
	expected := store.ProfileID(strings.TrimSpace(id))
	if expected == "" {
		return "", clientError("expectedProfileID cannot be empty")
	}
	if expected != scope.ProfileID {
		return "", errProfileMismatch
	}
	return expected, nil
}

type queueAddResult struct {
	items   []SourceItem
	receipt QueueAddReceipt
}

func (h *Handler) queueAdd(ctx context.Context, scope auth.Scope, req request) (queueAddResult, error) {
	expected, err := checkExpectedProfile(scope, req)
	if err != nil {
		return queueAddResult{}, err
	}
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return queueAddResult{}, clientError("mediaID is required")
	}
	var position *int
	v := newVars(req)
	if value, ok := v.Number("position"); ok {
		p := int(value)
		position = &p
	}
	if err := v.Err(); err != nil {
		return queueAddResult{}, err
	}
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return queueAddResult{}, err
	}
	committed, err := h.auth.AddToQueue(ctx, scope, expected, mediaID, position, filter)
	if err != nil {
		return queueAddResult{}, queueWriteError(err)
	}

	// Keep the committed projection intact if optional card reads fail.
	result := queueAddResult{receipt: QueueAddReceipt{MediaID: committed.MediaID, Position: committed.Position}}
	result.items, err = h.queueItems(ctx, committed.QueueItemsResult)
	if err != nil {
		slog.DebugContext(ctx, "queueAdd card details unavailable", "error", err)
		result.items = h.queueResponse(committed.Items, committed.Filter.Revealed, false)
	}
	return result, nil
}

func (h *Handler) queueOps(ctx context.Context, scope auth.Scope, fields map[string]bool, req request) (map[string]any, error) {
	expected, err := checkExpectedProfile(scope, req)
	if err != nil {
		return nil, err
	}
	authorization, err := h.queueWriteAuthorization(ctx, scope, expected)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	write := func(field string, edit store.QueueEdit) error {
		committed, err := h.store.EditQueueItems(ctx, authorization, edit)
		if err != nil {
			return queueWriteError(err)
		}
		items, err := h.queueItems(ctx, committed)
		if err != nil {
			return err
		}
		data[field] = items
		return nil
	}
	if fields["queueremove"] {
		mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
		if mediaID == "" {
			return nil, clientError("mediaID is required")
		}
		if err := write("queueremove", store.RemoveQueueMedia(mediaID)); err != nil {
			return nil, err
		}
	}
	if fields["queuemove"] {
		mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
		if mediaID == "" {
			return nil, clientError("mediaID is required")
		}
		v := newVars(req)
		number, ok := v.Number("position")
		if err := v.Err(); err != nil {
			return nil, err
		}
		if !ok {
			return nil, clientError("position is required")
		}
		if err := write("queuemove", store.MoveQueueMedia(mediaID, int(number))); err != nil {
			return nil, err
		}
	}
	if fields["queueclear"] {
		if err := write("queueclear", store.ClearQueue()); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func (h *Handler) queueItems(ctx context.Context, committed store.QueueItemsResult) ([]SourceItem, error) {
	cards := slices.Clone(committed.Items)
	if err := h.annotateCardsForProfile(ctx, committed.ProfileID, committed.Filter, cards, true); err != nil {
		return nil, err
	}
	return h.queueResponse(cards, committed.Filter.Revealed, true), nil
}

// queueResponse attaches artwork only when the page's card reads succeeded.
func (h *Handler) queueResponse(items []store.SourceItem, revealed, enriched bool) []SourceItem {
	resp := make([]SourceItem, len(items))
	for i, item := range items {
		if enriched {
			resp[i] = h.sourceItem(item, revealed)
		} else {
			resp[i] = basicSourceItem(item, revealed)
		}
	}
	return resp
}

// IdentifyCandidate is the wire shape for one scraper search candidate
// (ADR-0003 §4: search → candidates → user confirms). Artwork carries
// display-only remote URLs; the server never downloads them — artwork
// application is out of scope for manual identification v1.
type IdentifyCandidate struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Summary string            `json:"summary,omitempty"`
	Year    int               `json:"year,omitempty"`
	Artwork map[string]string `json:"artwork,omitempty"`
}

// MediaInfo is the wire shape for an identified Media row.
type MediaInfo struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Summary   string `json:"summary,omitempty"`
	Year      int    `json:"year,omitempty"`
	Favorited bool   `json:"favorited"`
	// DurationSeconds and MediaClass are the stored runtime and playback
	// class; filled by the media(id) and mediaRelations reads and omitted when
	// unknown, so a client can render a track-list row or card (CORE-1635,
	// CORE-2439).
	DurationSeconds int    `json:"durationSeconds,omitempty"`
	MediaClass      string `json:"mediaClass,omitempty"`
	// LibraryID names the owning Library so a client can build a readable
	// address for the item (CORE-2329); filled only by the media(id) read.
	LibraryID string `json:"libraryID,omitempty"`
	// Live marks a Live Source: a file-less Media a live Library's lineup
	// holds, played by tuning rather than from a file (ADR-0244 D2); filled
	// only by the media(id) read.
	Live bool `json:"live,omitempty"`
	// ArtworkSlots maps each present artwork slot to its URL; filled by the
	// media(id) and mediaRelations reads, omitted when the item carries no
	// artwork.
	ArtworkSlots map[string]string `json:"artworkSlots,omitempty"`
	// Credits lists the Entities linked to this Media item through the owning
	// plugin's Media-targeted relations, in declaration order; filled only by
	// the media(id) read.
	Credits []MediaCreditInfo `json:"credits,omitempty"`
	// MetadataAttribution is the credit declared by the active plugin scraper
	// that supplied this item's metadata; filled only by the media(id) read
	// and omitted when there is none to give (CORE-1126).
	MetadataAttribution *MetadataAttributionInfo `json:"metadataAttribution,omitempty"`
	// Certification and AudienceScore are the display rating and 0-10
	// audience score, as on SourceItem (CORE-2398); filled only by the
	// media(id) read and omitted when the item carries none.
	Certification string   `json:"certification,omitempty"`
	AudienceScore *float64 `json:"audienceScore,omitempty"`
	// AudienceScoreLabel and AudienceScoreVotes name the score's source and
	// vote count, as on SourceItem (CORE-2415); filled only by the media(id)
	// read.
	AudienceScoreLabel plugin.LocaleString `json:"audienceScoreLabel,omitempty"`
	AudienceScoreVotes int                 `json:"audienceScoreVotes,omitempty"`
	// PlaysAlone is as on SourceItem (CORE-3147); filled only by the
	// media(id) read.
	PlaysAlone bool `json:"playsAlone,omitempty"`
	// PlaceholderIcon is as on SourceItem (CORE-3336); filled only by the
	// media(id) read.
	PlaceholderIcon string `json:"placeholderIcon,omitempty"`
	// SelectPlays is as on SourceItem (CORE-3307); filled only by the
	// media(id) read.
	SelectPlays bool `json:"selectPlays,omitempty"`
	// Sequence and Index are the item's stored ordinals, as on SourceItem;
	// Headline renders the plugin's MediaSubtitle segments that name no
	// ordinal (the item's own title when stored), ClassLabel is the plugin's
	// label for the item's class, and VideoWidth and VideoHeight the probed
	// frame size (CORE-2469). Filled only by the media(id) read and omitted
	// when unknown; a stored zero ordinal is kept.
	Sequence    *float64            `json:"sequence,omitempty"`
	Index       *float64            `json:"index,omitempty"`
	Headline    plugin.LocaleString `json:"headline,omitempty"`
	ClassLabel  plugin.LocaleString `json:"classLabel,omitempty"`
	VideoWidth  int                 `json:"videoWidth,omitempty"`
	VideoHeight int                 `json:"videoHeight,omitempty"`
	// Locked is as on SourceItem: the caller's certification ceiling blocks
	// this item in locked mode, so playback is refused. Filled only by the
	// media(id) read, so a direct link can offer "Ask a parent" without a
	// browse card (CORE-3790). A locked read withholds Credits and
	// MetadataAttribution, which a browse card never carries.
	Locked bool `json:"locked,omitempty"`
	// AccessRequest is the calling managed Profile's latest per-title access
	// request for this item, pending or resolved (granted, denied or
	// suppressed). Filled only by the media(id) read, only for a managed
	// Profile, and only from that Profile's own rows; absent when it never
	// asked (CORE-3790, ADR-0113 §2.2).
	AccessRequest *AccessRequestInfo `json:"accessRequest,omitempty"`
	// MotionPart names a still's paired motion clip (ADR-0045 A.1,
	// CORE-2987); filled only by the media(id) read and omitted when the item
	// has none available. A viewer fetches it on demand through the Part of
	// the still's playbackInfo whose partRole is "motion".
	MotionPart *MotionPartInfo `json:"motionPart,omitempty"`
}

// MotionPartInfo is a still's motion Part by its playback selector key within
// the Media: the default Version's companion clip at PartOrdinal 1.
type MotionPartInfo struct {
	VersionLabel string `json:"versionLabel"`
	PartOrdinal  int    `json:"partOrdinal"`
}

// MediaCreditInfo is one Entity a Media item is linked to, with the declared
// kind's display strings so clients can label it without domain knowledge.
// Attributes are the relation's render-only attributes (the plugin declares
// their names) and ArtworkSlots the Entity's artwork; both are omitted when
// empty (CORE-2406).
type MediaCreditInfo struct {
	EntityID        string              `json:"entityID"`
	Title           string              `json:"title"`
	Kind            string              `json:"kind"`
	KindDisplayName plugin.LocaleString `json:"kindDisplayName,omitempty"`
	// KindPluralDisplayName is the kind's declared plural display name, so a
	// client can head a row of these credits with it (CORE-3337).
	KindPluralDisplayName plugin.LocaleString `json:"kindPluralDisplayName,omitempty"`
	Archetype             string              `json:"archetype,omitempty"`
	Relation              string              `json:"relation"`
	Attributes            map[string]string   `json:"attributes,omitempty"`
	ArtworkSlots          map[string]string   `json:"artworkSlots,omitempty"`
}

func (h *Handler) mediaInfo(ctx context.Context, scope auth.Scope, media store.Media) (MediaInfo, error) {
	favorited, err := h.store.MediaFavorited(ctx, scope.ProfileID, media.ID)
	if err != nil {
		return MediaInfo{}, err
	}
	return MediaInfo{
		ID:        string(media.ID),
		Title:     media.Title,
		Summary:   media.Summary,
		Year:      media.Year,
		Favorited: favorited,
	}, nil
}

func (h *Handler) media(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "id"))
	if mediaID == "" {
		return MediaInfo{}, clientError("id is required")
	}
	if err := h.requireWalkUpOrCommandedMedia(ctx, scope, mediaID); err != nil {
		return MediaInfo{}, err
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	info, err := h.mediaInfo(ctx, scope, media)
	if err != nil {
		return MediaInfo{}, err
	}
	info.ArtworkSlots = h.mediaArtworkSlots(media.ID)
	info.DurationSeconds = media.DurationSeconds
	info.MediaClass = string(media.Class)
	info.LibraryID = string(media.LibraryID)
	if live, err := h.store.MediaIsLive(ctx, media.ID); err == nil {
		info.Live = live
	}
	info.Credits = h.mediaCredits(ctx, scope, media.ID)
	info.MetadataAttribution = h.mediaMetadataAttribution(ctx, media.ID)
	if fields, err := h.store.MediaFields(ctx, media.ID, scope.LibraryFilter()); err == nil {
		info.Certification, info.AudienceScore, info.AudienceScoreVotes = store.MediaRatingFrom(fields)
		if info.AudienceScore != nil {
			info.AudienceScoreLabel = h.mediaFieldSpecs(ctx, media.ID)[store.AudienceScoreField].Label
		}
	}
	info.VideoWidth, info.VideoHeight = media.VideoWidth, media.VideoHeight
	flags := h.librarySelectFlags(ctx, media.LibraryID)
	info.PlaysAlone, info.SelectPlays = flags.playsAlone, flags.selectPlays
	info.PlaceholderIcon = h.libraryPlaceholderIcon(ctx, media.LibraryID)
	h.describeOrderedMedia(ctx, media, &info)
	info.MotionPart = h.mediaMotionPart(ctx, scope, media)
	if err := h.annotateMediaAccess(ctx, scope, &info); err != nil {
		return MediaInfo{}, err
	}
	return info, nil
}

// mediaMotionPart returns a still's available motion Part, or nil when it
// has none. A failed read omits it: the motion decorates the read, it never
// gates it.
func (h *Handler) mediaMotionPart(ctx context.Context, scope auth.Scope, media store.Media) *MotionPartInfo {
	if media.Class != store.MediaClassImage {
		return nil
	}
	files, err := h.store.MediaFilesForMedia(ctx, media.ID, scope.LibraryFilter())
	if err != nil {
		return nil
	}
	for _, file := range files {
		if file.PartRole == store.PartRoleMotion && file.VersionLabel == "" {
			return &MotionPartInfo{VersionLabel: file.VersionLabel, PartOrdinal: file.PartOrdinal}
		}
	}
	return nil
}

// mediaArtworkSlots maps a Media item's stored artwork slots to versioned
// URLs, or nil when the item has none or no artwork store is wired.
func (h *Handler) mediaArtworkSlots(id store.MediaID) map[string]string {
	if h.artwork == nil {
		return nil
	}
	if batch, ok := h.artwork.(ArtworkBatchLocator); ok {
		return formatArtworkSlots("/api/media/artwork/"+string(id), batch.ArtworkVersions(id))
	}
	return artworkSlots("/api/media/artwork/"+string(id), func(slot string) (string, bool) {
		return h.artwork.ArtworkVersion(id, slot)
	})
}

// mediaCredits walks the owning bundle's Media-targeted relations in
// declaration order and returns each linked Entity once. A plugin-less item,
// or a relation that fails to resolve, yields no credits rather than an error:
// credits decorate the read, they never gate it.
func (h *Handler) mediaCredits(ctx context.Context, scope auth.Scope, mediaID store.MediaID) []MediaCreditInfo {
	libraryID, err := h.store.MediaLibrary(ctx, mediaID)
	if err != nil {
		return nil
	}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return nil
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return nil
	}
	kinds := map[string]plugin.EntityKind{}
	for _, kind := range bundle.EntityKinds {
		kinds[kind.Name] = kind
	}
	var credits []MediaCreditInfo
	seenRelation := map[string]bool{}
	seenEntity := map[string]bool{}
	for _, kind := range bundle.EntityKinds {
		for _, relation := range kind.Relations {
			if relation.ToKind != plugin.MediaKindName || seenRelation[relation.Name] {
				continue
			}
			seenRelation[relation.Name] = true
			related, err := h.store.EntitiesForMedia(ctx, mediaID, relation.Name, scope.LibraryFilter())
			if err != nil {
				continue
			}
			for _, item := range related {
				id := string(item.Entity.ID)
				if seenEntity[id] {
					continue
				}
				seenEntity[id] = true
				spec := kinds[item.Entity.Kind]
				credits = append(credits, MediaCreditInfo{
					EntityID:              id,
					Title:                 item.Entity.Title,
					Kind:                  item.Entity.Kind,
					KindDisplayName:       spec.DisplayName,
					KindPluralDisplayName: spec.PluralDisplayName,
					Archetype:             spec.Archetype,
					Relation:              relation.Name,
					Attributes:            nonEmptyAttributes(item.Attributes),
					ArtworkSlots:          h.entityArtworkSlots(item.Entity.ID),
				})
			}
		}
	}
	return credits
}

// nonEmptyAttributes drops blank attribute values and returns nil when none
// remain, so an attribute-less credit omits the key on the wire.
func nonEmptyAttributes(attributes map[string]string) map[string]string {
	var out map[string]string
	for name, value := range attributes {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(attributes))
		}
		out[name] = value
	}
	return out
}

// entityArtworkSlots maps an Entity's artwork slots to their versioned URLs,
// or nil when it has none or no artwork service is wired.
func (h *Handler) entityArtworkSlots(id store.EntityID) map[string]string {
	if h.artwork == nil {
		return nil
	}
	if batch, ok := h.artwork.(ArtworkBatchLocator); ok {
		return formatArtworkSlots("/api/entity/artwork/"+string(id), batch.EntityArtworkVersions(id))
	}
	return artworkSlots("/api/entity/artwork/"+string(id), func(slot string) (string, bool) {
		return h.artwork.EntityArtworkVersion(id, slot)
	})
}

func (h *Handler) setFavorite(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return MediaInfo{}, clientError("mediaID is required")
	}
	v := newVars(req)
	favorite, ok := v.Bool("favorite")
	if err := v.Err(); err != nil {
		return MediaInfo{}, err
	}
	if !ok {
		return MediaInfo{}, clientError("favorite is required")
	}
	if err := h.store.SetMediaFavorite(ctx, scope.ProfileID, mediaID, favorite, scope.LibraryWriteFilter(0)); err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	return h.mediaInfo(ctx, scope, media)
}

// identifySearch runs a plugin scraper's search and returns the candidate
// pick list. The optional mediaID names the Media item being identified: it
// sources the scraper's fingerprint variables ({oshash}/{phash}/{duration},
// ADR-0027 D2 §7) and is reveal-gated like identifyApply — a hidden item's
// fingerprints must not leak into outbound queries. With a mediaID the query
// may be empty (fingerprint-driven search).
func (h *Handler) identifySearch(ctx context.Context, scope auth.Scope, req request) ([]IdentifyCandidate, error) {
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	text, err := boundedSearchQuery(stringVar(req, "query"))
	if err != nil {
		return nil, err
	}
	mediaID := trimmedVariable(req, "mediaID")
	if pluginID == "" || scraperID == "" {
		return nil, clientError("pluginID and scraperID are required")
	}
	if strings.TrimSpace(text) == "" && mediaID == "" {
		return nil, clientError("query or mediaID is required")
	}
	if mediaID != "" {
		if _, err := h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter()); err != nil {
			return nil, clientError("unknown media")
		}
	}
	candidates, err := h.identify.Search(ctx, pluginID, scraperID, text, store.MediaID(mediaID))
	if err != nil {
		return nil, err
	}
	resp := make([]IdentifyCandidate, len(candidates))
	for i, candidate := range candidates {
		resp[i] = IdentifyCandidate{
			ID:      candidate.ID,
			Title:   candidate.Title,
			Summary: candidate.Summary,
			Year:    candidate.Year,
			Artwork: candidate.Artwork,
		}
	}
	return resp, nil
}

// identifyApply applies a chosen candidate's lookup document to a Media item
// the session can currently see — the metadata write is reveal-gated the
// same way the read is (the store write itself is server-internal).
func (h *Handler) identifyApply(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	pluginID := pluginIDVariable(req)
	scraperID := trimmedVariable(req, "scraperID")
	candidateID := trimmedVariable(req, "candidateID")
	if mediaID == "" || pluginID == "" || scraperID == "" || candidateID == "" {
		return MediaInfo{}, clientError("mediaID, pluginID, scraperID, and candidateID are required")
	}
	media, err := h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	if err := h.identify.Apply(store.WithArtworkOwner(ctx, media.LibraryID), store.MediaID(mediaID), pluginID, scraperID, candidateID); err != nil {
		return MediaInfo{}, err
	}
	media, err = h.store.Media(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	return h.mediaInfo(ctx, scope, media)
}

// PluginPresentationInfo describes a plugin's media-presentation and engagement
// posture so clients derive experience modes without inspecting plugin IDs.
type PluginPresentationInfo struct {
	ResumeMedia         *bool    `json:"resumeMedia,omitempty"`
	PlaysAlone          bool     `json:"playsAlone,omitempty"`
	SelectPlays         bool     `json:"selectPlays,omitempty"`
	InteractiveSidecars []string `json:"interactiveSidecars,omitempty"`
	DefaultIcon         string   `json:"defaultIcon,omitempty"`
}

func pluginPresentationOf(bundle plugin.Bundle) *PluginPresentationInfo {
	if bundle.Engagement.ResumeMedia == nil &&
		!bundle.Engagement.PlaysAlone &&
		!bundle.Engagement.SelectPlays &&
		len(bundle.InteractiveSidecars) == 0 &&
		bundle.LibraryDefaults.Icon == "" {
		return nil
	}
	var resume *bool
	if bundle.Engagement.ResumeMedia != nil {
		v := *bundle.Engagement.ResumeMedia
		resume = &v
	}
	return &PluginPresentationInfo{
		ResumeMedia:         resume,
		PlaysAlone:          bundle.Engagement.PlaysAlone,
		SelectPlays:         bundle.Engagement.SelectPlays,
		InteractiveSidecars: slices.Clone(bundle.InteractiveSidecars),
		DefaultIcon:         bundle.LibraryDefaults.Icon,
	}
}

func pluginCapabilitiesOf(bundle plugin.Bundle) []string {
	if len(bundle.FeatureEligibility) == 0 {
		return nil
	}
	return slices.Clone(bundle.FeatureEligibility)
}

func (h *Handler) libraryBundleMetadata(pluginID *string) ([]string, *PluginPresentationInfo, []string, string) {
	if pluginID == nil || h.plugins == nil {
		return nil, nil, nil, ""
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(*pluginID))
	if !ok {
		return nil, nil, nil, ""
	}
	return slices.Clone(bundle.MediaClasses), pluginPresentationOf(bundle), pluginCapabilitiesOf(bundle), bundle.Accent
}

// PluginInfo describes one activated plugin bundle for clients (the Manager's
// createLibrary picker).
type PluginInfo struct {
	ID          string              `json:"id"`
	DisplayName plugin.LocaleString `json:"displayName"`
	MediaLabel  plugin.LocaleString `json:"mediaLabel"`
	// MediaClassLabels overrides MediaLabel per value of the conventional
	// "class" Media field (locale maps, ADR-0034); omitted when the bundle
	// declares none — clients fall back to MediaLabel.
	MediaClassLabels map[string]plugin.LocaleString `json:"mediaClassLabels,omitempty"`
	// CertificationScale is the plugin's ordered certification scale (ADR-0028
	// §5), low→high. It is the value vocabulary the enforced-filter Console
	// screen offers as a managed Profile's ceiling; omitted when the plugin
	// declares no scale. The values are plugin data, never core domain vocab.
	CertificationScale []string `json:"certificationScale,omitempty"`
	// MediaClasses, Presentation, and Capabilities carry the plugin's declared
	// modality and capability contract cleanly to clients.
	MediaClasses    []string                `json:"mediaClasses,omitempty"`
	Presentation    *PluginPresentationInfo `json:"presentation,omitempty"`
	Capabilities    []string                `json:"capabilities,omitempty"`
	libraryDefaults plugin.LibraryDefaults
}

// pluginInfoFields is PluginInfo without its methods, so pluginInfoJSON can
// embed it without recursing into PluginInfo.MarshalJSON.
type pluginInfoFields PluginInfo

// pluginInfoJSON is the exact wire form of PluginInfo: its exported fields plus
// libraryDefaults, present only for a restricted default. MarshalJSON writes it
// and WireShape publishes it, so the nested schema cannot drift from the wire.
type pluginInfoJSON struct {
	pluginInfoFields
	LibraryDefaults *plugin.LibraryDefaults `json:"libraryDefaults,omitempty"`
}

// WireShape implements graphshape.WireShaper.
func (PluginInfo) WireShape() any { return pluginInfoJSON{} }

func (p PluginInfo) MarshalJSON() ([]byte, error) {
	out := pluginInfoJSON{pluginInfoFields: pluginInfoFields(p)}
	if p.libraryDefaults.Restricted {
		out.LibraryDefaults = &p.libraryDefaults
	}
	return json.Marshal(out)
}

// pluginInfos lists the activated bundles in activation order.
func (h *Handler) pluginInfos() []PluginInfo {
	infos := []PluginInfo{}
	for _, id := range h.visiblePluginIDs() {
		bundle, ok := h.plugins.Bundle(id)
		if !ok {
			continue
		}
		infos = append(infos, PluginInfo{
			ID:                 string(bundle.ID),
			DisplayName:        bundle.DisplayName,
			MediaLabel:         bundle.MediaLabel,
			MediaClassLabels:   bundle.MediaClassLabels,
			CertificationScale: bundle.CertificationScale,
			MediaClasses:       slices.Clone(bundle.MediaClasses),
			Presentation:       pluginPresentationOf(bundle),
			Capabilities:       pluginCapabilitiesOf(bundle),
			libraryDefaults:    bundle.LibraryDefaults,
		})
	}
	return infos
}

// EntityFieldInfo is one declared field value, stringified per its type.
type EntityFieldInfo struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	// Label is the plugin-declared display label for the field (ADR-0034
	// locale map); omitted when the declaration carries none — clients fall
	// back to Name.
	Label plugin.LocaleString `json:"label,omitempty"`
}

// EntityInfo is the wire shape for one Entity instance.
type EntityInfo struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// KindDisplayName is the plugin-declared display name for Kind (ADR-0034
	// locale map); omitted when the declaration carries none — clients fall
	// back to Kind.
	KindDisplayName plugin.LocaleString `json:"kindDisplayName,omitempty"`
	// Archetype is the plugin-declared shape of Kind ("person", "container",
	// "category", ...); omitted when undeclared. Clients pick a layout from it
	// without domain knowledge (CORE-1635).
	Archetype string            `json:"archetype,omitempty"`
	Fields    []EntityFieldInfo `json:"fields"`
}

// EntityDetailInfo is the entity(id) wire shape: the Entity plus the Entities
// related to it through Entity-to-Entity relations in both directions,
// grouped by kind (CORE-1210). RelatedEntities is omitted when there are none.
// Reads that embed EntityInfo elsewhere do not carry the groups.
// ArtworkSlots maps the Entity's own artwork slots (a person's headshot is
// its poster) to versioned URLs, omitted when it has none (CORE-2406).
type EntityDetailInfo struct {
	EntityInfo
	ArtworkSlots    map[string]string        `json:"artworkSlots,omitempty"`
	RelatedEntities []RelatedEntityGroupInfo `json:"relatedEntities,omitempty"`
	// AudioForm says how an audio container plays, so a client picks its
	// detail layout without domain knowledge (CORE-2288): "feed" when its
	// member Media are a Subscription's catalogued entries (newest first,
	// followable), "long-form" when its Library's plugin resumes audio
	// (resume, numbered parts). Omitted otherwise, where audio reads as
	// numbered tracks.
	AudioForm string `json:"audioForm,omitempty"`
	// SubscriptionID names the Subscription behind a "feed" container, for
	// follow and catalogue reads; omitted otherwise.
	SubscriptionID string `json:"subscriptionID,omitempty"`
}

// Audio forms an entity(id) read reports (CORE-2288).
const (
	audioFormFeed     = "feed"
	audioFormLongForm = "long-form"
)

// RelatedEntityGroupInfo is one Entity kind's share of an Entity's related
// Entities: the kind, its plugin-declared display name and plural display
// name (each omitted when the declaration carries none; clients head the group
// with the plural, then the display name, then Kind), the relation direction
// and the Entities as Source items of kind "entity".
type RelatedEntityGroupInfo struct {
	Kind string `json:"kind"`
	// Direction is "child" for Entities pointing at the context Entity and
	// "parent" for Entities it points at (CORE-2036); one kind related both
	// ways answers one group per direction.
	Direction             string              `json:"direction"`
	KindDisplayName       plugin.LocaleString `json:"kindDisplayName,omitempty"`
	KindPluralDisplayName plugin.LocaleString `json:"kindPluralDisplayName,omitempty"`
	// Archetype is the plugin-declared shape of Kind; omitted when undeclared.
	Archetype string       `json:"archetype,omitempty"`
	Items     []SourceItem `json:"items"`
	// Sections partitions Items, in order, when a group rule splits Kind by
	// a plugin field (CORE-2769): each section names a run of Items by its
	// count. Omitted for an unsplit kind; clients that ignore it still get
	// every Item, ordered section by section.
	Sections []RelatedEntitySectionInfo `json:"sections,omitempty"`
}

// RelatedEntitySectionInfo is one run of a split related group: the grouping
// field's value (empty for Entities without one), its plugin-declared heading
// (omitted when the rule lists none; clients then head it with Value, or
// with the kind's heading when Value is empty) and how many Items it covers.
type RelatedEntitySectionInfo struct {
	Value       string              `json:"value"`
	DisplayName plugin.LocaleString `json:"displayName,omitempty"`
	Count       int                 `json:"count"`
}

// RelatedEntityInfo pairs an Entity with the relation attributes that
// reached it (credit-style links, ADR-0003 §2).
type RelatedEntityInfo struct {
	EntityInfo
	Attributes     map[string]string `json:"attributes"`
	Relation       string            `json:"relation"`
	SortOrder      *int              `json:"sortOrder,omitempty"`
	OperatorLocked bool              `json:"operatorLocked"`
	Undeclared     bool              `json:"undeclared"`
}

// entityQuery resolves entity(id) — reveal-filtered like every read.
func (h *Handler) entityQuery(ctx context.Context, scope auth.Scope, req request) (EntityDetailInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return EntityDetailInfo{}, clientError("id is required")
	}
	entity, err := h.store.Entity(ctx, store.EntityID(id), scope.LibraryFilter())
	if err != nil {
		return EntityDetailInfo{}, clientError("unknown entity")
	}
	info := EntityDetailInfo{
		EntityInfo:   entityInfo(entity, h.entityKindSpec(ctx, entity.LibraryID, entity.Kind)),
		ArtworkSlots: h.entityArtworkSlots(entity.ID),
	}
	filter := scope.LibraryFilter()
	var groupField func(pluginID, kind string) string
	if len(h.entityGroupRules) != 0 {
		groupField = func(pluginID, kind string) string {
			return h.entityGroupRules[plugin.ID(pluginID)][kind].Field
		}
	}
	groups, err := h.store.RelatedEntityGroupsBy(ctx, entity.ID, filter, groupField)
	if err != nil {
		return EntityDetailInfo{}, err
	}
	for _, group := range groups {
		// Related cards display and sort by their earliest linked Media year.
		if err := h.annotateCardsForProfile(ctx, scope.ProfileID, filter, group.Items, false); err != nil {
			return EntityDetailInfo{}, err
		}
		items := make([]SourceItem, len(group.Items))
		for i, item := range group.Items {
			items[i] = h.sourceItem(item, scope.Revealed)
		}
		spec := h.entityKindSpec(ctx, group.LibraryID, group.Kind)
		rule := h.entityGroupRules[plugin.ID(group.PluginID)][group.Kind]
		related := RelatedEntityGroupInfo{
			Kind:                  group.Kind,
			Direction:             group.Direction,
			KindDisplayName:       spec.DisplayName,
			KindPluralDisplayName: spec.PluralDisplayName,
			Archetype:             spec.Archetype,
			Items:                 items,
		}
		rule.apply(&related, group.GroupValues)
		info.RelatedEntities = append(info.RelatedEntities, related)
	}
	if err := h.setAudioForm(ctx, scope, entity, &info); err != nil {
		return EntityDetailInfo{}, err
	}
	return info, nil
}

// setAudioForm fills AudioForm and SubscriptionID for a container whose
// first member Media, as mediaForEntity lists it for this scope, is audio
// (CORE-2288): a feed when that Media is a Subscription entry, else long-form
// when its Library's plugin resumes Media.
func (h *Handler) setAudioForm(ctx context.Context, scope auth.Scope, entity store.Entity, info *EntityDetailInfo) error {
	if info.Archetype != containerArchetype {
		return nil
	}
	first, ok, err := h.store.FirstMediaForEntity(ctx, entity.ID, scope.LibraryFilter())
	if err != nil || !ok {
		return err
	}
	items := []store.SourceItem{first}
	if err := h.store.AnnotateMediaClass(ctx, items); err != nil || items[0].MediaClass != store.MediaClassAudio {
		return err
	}
	_, subscription, found, err := h.store.SubscriptionEntryForMedia(ctx, first.ID)
	if err != nil {
		return err
	}
	if found {
		info.AudioForm = audioFormFeed
		info.SubscriptionID = string(subscription.ID)
		return nil
	}
	if h.resumePolicy(ctx, store.Media{Class: store.MediaClassAudio, LibraryID: first.LibraryID}).Eligible() {
		info.AudioForm = audioFormLongForm
	}
	return nil
}

// entitiesForMedia resolves the Media item's credit-style relations.
func (h *Handler) entitiesForMedia(ctx context.Context, scope auth.Scope, req request) ([]RelatedEntityInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	relation := trimmedVariable(req, "relation")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	if err := h.requireWalkUpOrCommandedMedia(ctx, scope, mediaID); err != nil {
		return nil, err
	}
	related, err := h.store.EntitiesForMedia(ctx, mediaID, relation, scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown media")
	}
	var bundle plugin.Bundle
	if libraryID, err := h.store.MediaLibrary(ctx, mediaID); err == nil {
		bundle = h.relationBundle(ctx, libraryID)
	}
	resp := make([]RelatedEntityInfo, 0, len(related))
	for _, item := range related {
		_, declared := declaredMediaRelation(bundle, item.Entity.Kind, item.Relation)
		attributes := item.Attributes
		if attributes == nil {
			attributes = map[string]string{}
		}
		resp = append(resp, RelatedEntityInfo{
			EntityInfo: entityInfo(item.Entity, h.entityKindSpec(ctx, item.Entity.LibraryID, item.Entity.Kind)),
			Attributes: attributes,
			Relation:   item.Relation, SortOrder: item.SortOrder, OperatorLocked: item.OperatorLocked,
			Undeclared: item.OperatorLocked && !declared,
		})
	}
	return resp, nil
}

// mediaFieldsQuery resolves mediaFields(mediaID) — the Media item's
// plugin-declared field values, stringified per type like EntityFieldInfo.
// Reveal-filtered like every read.
func (h *Handler) mediaFieldsQuery(ctx context.Context, scope auth.Scope, req request) ([]EntityFieldInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	if err := h.requireWalkUpOrCommandedMedia(ctx, scope, store.MediaID(mediaID)); err != nil {
		return nil, err
	}
	fields, err := h.store.MediaFields(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown media")
	}
	declared := h.declaredMediaFields(ctx, store.MediaID(mediaID))
	specs := make(map[string]plugin.FieldSpec, len(declared))
	for _, spec := range declared {
		specs[spec.Name] = spec
	}
	infos := []EntityFieldInfo{}
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		seen[field.Name] = true
		spec := specs[field.Name]
		if spec.Sensitive {
			continue
		}
		infos = append(infos, EntityFieldInfo{
			Name:  field.Name,
			Type:  string(field.Type),
			Value: fieldValueString(field.Type, field.Text, field.Number, field.Flag, field.Date),
			Label: spec.Label,
		})
	}
	// Declared fields with no value yet still appear (empty Value), in
	// declaration order, so an editor can set them for the first time.
	for _, spec := range declared {
		if spec.Sensitive || seen[spec.Name] {
			continue
		}
		infos = append(infos, EntityFieldInfo{Name: spec.Name, Type: string(spec.Type), Label: spec.Label})
	}
	return infos, nil
}

// mediaFieldSpecs maps a Media item's declared MediaFields to the owning
// bundle declaration. Empty when the item is plugin-less or undeclared.
func (h *Handler) mediaFieldSpecs(ctx context.Context, mediaID store.MediaID) map[string]plugin.FieldSpec {
	specs := map[string]plugin.FieldSpec{}
	for _, field := range h.declaredMediaFields(ctx, mediaID) {
		specs[field.Name] = field
	}
	return specs
}

// declaredMediaFields returns the owning bundle's MediaFields in declaration
// order. Nil when the item is plugin-less or the bundle is not loaded.
func (h *Handler) declaredMediaFields(ctx context.Context, mediaID store.MediaID) []plugin.FieldSpec {
	libraryID, err := h.store.MediaLibrary(ctx, mediaID)
	if err != nil {
		return nil
	}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return nil
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return nil
	}
	return bundle.MediaFields
}

type ArtworkCandidateInfo struct {
	ID         string `json:"id"`
	Slot       string `json:"slot"`
	Applied    bool   `json:"applied"`
	PluginID   string `json:"pluginID,omitempty"`
	ScraperID  string `json:"scraperID,omitempty"`
	PreviewURL string `json:"previewURL,omitempty"`
}

func (h *Handler) artworkCandidates(ctx context.Context, scope auth.Scope, req request) ([]ArtworkCandidateInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	slot := trimmedVariable(req, "slot")
	if mediaID == "" || slot == "" {
		return nil, clientError("mediaID and slot are required")
	}
	if !artwork.ValidSlot(slot) {
		return nil, clientError("unknown artwork slot")
	}
	candidates, err := h.store.ArtworkCandidates(ctx, mediaID, slot, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	resp := make([]ArtworkCandidateInfo, len(candidates))
	for i, candidate := range candidates {
		info, err := h.artworkCandidateInfo(ctx, scope, candidate)
		if err != nil {
			return nil, err
		}
		resp[i] = info
	}
	return resp, nil
}

func (h *Handler) pinArtworkCandidate(ctx context.Context, scope auth.Scope, req request) (ArtworkCandidateInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	slot := trimmedVariable(req, "slot")
	candidateID := trimmedVariable(req, "candidateID")
	if mediaID == "" || slot == "" || candidateID == "" {
		return ArtworkCandidateInfo{}, clientError("mediaID, slot, and candidateID are required")
	}
	if !artwork.ValidSlot(slot) {
		return ArtworkCandidateInfo{}, clientError("unknown artwork candidate")
	}
	if h.candidateImport == nil {
		return ArtworkCandidateInfo{}, clientError("artwork candidate pin unavailable")
	}
	candidate, libraryID, err := h.store.ArtworkCandidateWithOwner(ctx, candidateID, scope.LibraryFilter())
	if err != nil || candidate.MediaID != mediaID || candidate.Slot != slot {
		return ArtworkCandidateInfo{}, clientError("unknown artwork candidate")
	}
	data, err := h.artworkCandidateBytes(ctx, candidate, libraryID)
	if err != nil {
		return ArtworkCandidateInfo{}, err
	}
	current, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil || current.LibraryID != libraryID {
		return ArtworkCandidateInfo{}, clientError("unknown artwork candidate")
	}
	apply := h.artworkCandidateApply(scope, current, slot, candidate.SourceURL, data, true)
	apply.WriteFilter = scope.LibraryWriteFilter(store.LibraryWriteManager | store.LibraryWriteAdult)
	if err := h.store.ApplyArtworkCandidate(ctx, apply); err != nil {
		return ArtworkCandidateInfo{}, artworkApplyError(err)
	}
	candidate.Applied = true
	return h.artworkCandidateInfo(ctx, scope, candidate)
}

// artworkSlotChangedMessage answers a pick the store refused because the
// slot changed while the pick was normalized (CORE-3748). Nothing was
// written; the client may pick again.
const artworkSlotChangedMessage = "artwork changed while the pick was prepared; try again"

// artworkApplyError maps the store's artwork-apply refusals to client errors.
func artworkApplyError(err error) error {
	switch {
	case errors.Is(err, store.ErrArtworkProtected):
		return clientError("artwork candidate pin unavailable")
	case errors.Is(err, store.ErrArtworkSlotChanged):
		return clientError("artwork changed while the pick was prepared; try again")
	default:
		return err
	}
}

func (h *Handler) artworkCandidateInfo(ctx context.Context, scope auth.Scope, candidate store.ArtworkCandidate) (ArtworkCandidateInfo, error) {
	info := ArtworkCandidateInfo{
		ID:        candidate.ID,
		Slot:      candidate.Slot,
		Applied:   candidate.Applied,
		PluginID:  candidate.PluginID,
		ScraperID: candidate.ScraperID,
	}
	if h.tokens == nil || scope.SessionID == "" || scope.DeviceID == "" || scope.ProfileID == "" {
		return info, nil
	}
	media, err := h.store.Media(ctx, candidate.MediaID, scope.LibraryFilter())
	if err != nil {
		return ArtworkCandidateInfo{}, clientError("unknown artwork candidate")
	}
	restricted, err := h.store.LibraryRestricted(ctx, media.LibraryID)
	if err != nil {
		return ArtworkCandidateInfo{}, err
	}
	now := time.Now().UTC()
	expires := now.Add(15 * time.Minute)
	if !scope.ExpiresAt.IsZero() && scope.ExpiresAt.Before(expires) {
		expires = scope.ExpiresAt
	}
	token, err := h.tokens.Issue(ctx, streamtoken.Grant{
		Target:     streamtoken.TargetArtworkCandidate,
		MediaID:    candidate.MediaID,
		DeviceID:   scope.DeviceID,
		SessionID:  scope.SessionID,
		ProfileID:  scope.ProfileID,
		Restricted: restricted,
		ExpiresAt:  expires,
	})
	if err != nil {
		return ArtworkCandidateInfo{}, err
	}
	info.PreviewURL = "/api/media/artwork-candidate/" + token + "/" + candidate.ID
	return info, nil
}

// MarkerInfo is the wire shape for one Marker: a named
// point or range on one Media item's canonical timeline. endSeconds is
// absent for point markers; segmentKind is from the closed skip-segment
// vocabulary (clients ignore unknown kinds); tags are free-form.
type MarkerInfo struct {
	ID           string   `json:"id"`
	MediaID      string   `json:"mediaID"`
	Title        string   `json:"title,omitempty"`
	StartSeconds float64  `json:"startSeconds"`
	EndSeconds   *float64 `json:"endSeconds,omitempty"`
	SegmentKind  string   `json:"segmentKind,omitempty"`
	Tags         []string `json:"tags"`
	TrashedAt    string   `json:"trashedAt,omitempty"`
}

func markerInfo(marker store.Marker) MarkerInfo {
	tags := marker.Tags
	if tags == nil {
		tags = []string{}
	}
	return MarkerInfo{
		ID:           string(marker.ID),
		MediaID:      string(marker.MediaID),
		Title:        marker.Title,
		StartSeconds: marker.StartSeconds,
		EndSeconds:   marker.EndSeconds,
		SegmentKind:  marker.SegmentKind,
		Tags:         tags,
		TrashedAt:    formatOptionalTime(marker.TrashedAt),
	}
}

// markersQuery resolves markers(mediaID) — the item's Markers ordered by
// start time. Reveal-filtered like every read; viewer-allowed (clients need
// markers to render skip affordances and timeline chapters).
func (h *Handler) markersQuery(ctx context.Context, scope auth.Scope, req request) ([]MarkerInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	if err := h.requireWalkUpOrCommandedMedia(ctx, scope, store.MediaID(mediaID)); err != nil {
		return nil, err
	}
	markers, err := h.store.MarkersForMedia(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown media")
	}
	// One chapter list per item: the best chapter source present wins
	// (CORE-2965).
	markers = store.PreferredChapterMarkers(markers)
	infos := make([]MarkerInfo, len(markers))
	for i, marker := range markers {
		infos[i] = markerInfo(marker)
	}
	return infos, nil
}

// trashedMarkersQuery resolves trashedMarkers(mediaID) for the manager's
// restore drawer. Normal playback/editor reads use markers(mediaID), which
// remains live-only.
func (h *Handler) trashedMarkersQuery(ctx context.Context, scope auth.Scope, req request) ([]MarkerInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return nil, clientError("mediaID is required")
	}
	markers, err := h.store.TrashedMarkersForMedia(ctx, store.MediaID(mediaID), scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown media")
	}
	infos := make([]MarkerInfo, len(markers))
	for i, marker := range markers {
		infos[i] = markerInfo(marker)
	}
	return infos, nil
}

// markerFromVariables reads the shared create/update marker variables.
// Validation (start >= 0, end > start, segment kind in vocabulary, at least
// one display handle) lives in the store write.
func markerFromVariables(req request) (store.Marker, error) {
	var marker store.Marker
	v := newVars(req)
	if title, ok := v.String("title"); ok {
		marker.Title = title
	}
	if start, ok := v.Number("startSeconds"); ok {
		marker.StartSeconds = start
	}
	if end, ok := v.Number("endSeconds"); ok {
		marker.EndSeconds = &end
	}
	if kind, ok := v.String("segmentKind"); ok {
		marker.SegmentKind = strings.TrimSpace(kind)
	}
	if tags, ok := v.StringList("tags", "tags"); ok {
		marker.Tags = tags
	}
	if err := v.Err(); err != nil {
		return store.Marker{}, err
	}
	return marker, nil
}

// createMarker inserts a Marker on a Media item the manager can see
// (manager-gated in execute; the store write is reveal-gated too).
func (h *Handler) createMarker(ctx context.Context, scope auth.Scope, req request) (MarkerInfo, error) {
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return MarkerInfo{}, clientError("mediaID is required")
	}
	marker, err := markerFromVariables(req)
	if err != nil {
		return MarkerInfo{}, err
	}
	marker.MediaID = store.MediaID(mediaID)
	marker.CreatedByProfile = scope.ProfileID // ADR-0036: stamp authorship so My-Data export/disown is live
	created, err := h.store.CreateMarker(ctx, marker, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return MarkerInfo{}, err
	}
	if h.assetSweep != nil {
		h.assetSweep(ctx)
	}
	return markerInfo(created), nil
}

// updateMarker fully replaces a visible Marker's mutable fields.
func (h *Handler) updateMarker(ctx context.Context, scope auth.Scope, req request) (MarkerInfo, error) {
	markerID := trimmedVariable(req, "markerID")
	if markerID == "" {
		return MarkerInfo{}, clientError("markerID is required")
	}
	marker, err := markerFromVariables(req)
	if err != nil {
		return MarkerInfo{}, err
	}
	marker.ID = store.MarkerID(markerID)
	updated, err := h.store.UpdateMarker(ctx, marker, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if errors.Is(err, store.ErrMarkerNotFound) {
		return MarkerInfo{}, clientError(err.Error())
	}
	if err != nil {
		return MarkerInfo{}, err
	}
	if h.assetSweep != nil {
		h.assetSweep(ctx)
	}
	return markerInfo(updated), nil
}

// deleteMarker soft-deletes a visible Marker and returns the removed row.
func (h *Handler) deleteMarker(ctx context.Context, scope auth.Scope, req request) (MarkerInfo, error) {
	markerID := trimmedVariable(req, "markerID")
	if markerID == "" {
		return MarkerInfo{}, clientError("markerID is required")
	}
	removed, err := h.store.DeleteMarker(ctx, store.MarkerID(markerID), scope.LibraryWriteFilter(store.LibraryWriteManager))
	if err != nil {
		return MarkerInfo{}, clientError("unknown marker")
	}
	if h.assetSweep != nil {
		h.assetSweep(ctx)
	}
	if err := h.logActivity(ctx, scope, store.ActivityMarkerDelete, "marker", string(removed.ID), ""); err != nil {
		return MarkerInfo{}, err
	}
	return markerInfo(removed), nil
}

// restoreMarker restores a soft-deleted visible Marker.
func (h *Handler) restoreMarker(ctx context.Context, scope auth.Scope, req request) (MarkerInfo, error) {
	markerID := trimmedVariable(req, "markerID")
	if markerID == "" {
		return MarkerInfo{}, clientError("markerID is required")
	}
	restored, err := h.store.RestoreMarker(ctx, store.MarkerID(markerID), scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return MarkerInfo{}, clientError("unknown marker")
	}
	if h.assetSweep != nil {
		h.assetSweep(ctx)
	}
	return markerInfo(restored), nil
}

// fieldValueString stringifies one typed field value for the wire.
func fieldValueString(fieldType store.EntityFieldType, text string, number float64, flag bool, date time.Time) string {
	switch fieldType {
	case store.EntityFieldText, store.EntityFieldURL:
		return text
	case store.EntityFieldNumber:
		return strconv.FormatFloat(number, 'f', -1, 64)
	case store.EntityFieldFlag:
		return strconv.FormatBool(flag)
	case store.EntityFieldDate:
		return date.UTC().Format(time.RFC3339)
	}
	return ""
}

// entityKindSpec resolves the declaration behind one stored Entity: the
// entity's Library names the bundle, the bundle declares the kind. The zero
// EntityKind (no display strings) when the Library is plugin-less, the
// registry is absent, or the kind is undeclared — instance reads still work,
// clients fall back to the schema names.
func (h *Handler) entityKindSpec(ctx context.Context, libraryID store.LibraryID, kindName string) plugin.EntityKind {
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return plugin.EntityKind{}
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return plugin.EntityKind{}
	}
	for _, kind := range bundle.EntityKinds {
		if kind.Name == kindName {
			return kind
		}
	}
	return plugin.EntityKind{}
}

// entityInfo builds the wire shape for one Entity, decorated with the display
// strings its kind declaration carries: kind display name plus
// per-field labels, matched by schema name.
func entityInfo(entity store.Entity, kind plugin.EntityKind) EntityInfo {
	info := EntityInfo{
		ID:              string(entity.ID),
		Kind:            entity.Kind,
		Title:           entity.Title,
		KindDisplayName: kind.DisplayName,
		Archetype:       kind.Archetype,
		Fields:          []EntityFieldInfo{},
	}
	specs := map[string]plugin.FieldSpec{}
	for _, field := range kind.Fields {
		specs[field.Name] = field
	}
	for _, field := range entity.Fields {
		spec := specs[field.Name]
		if spec.Sensitive {
			continue
		}
		info.Fields = append(info.Fields, EntityFieldInfo{
			Name:  field.Name,
			Type:  string(field.Type),
			Value: fieldValueString(field.Type, field.Text, field.Number, field.Flag, field.Date),
			Label: spec.Label,
		})
	}
	return info
}

// mediaForEntity resolves the Media items related to one Entity — the
// detail-page item list, one card per edition group outside containers. Reveal-filtered twice over: the Entity must be
// visible to the session, and each related item's Library is filtered again.
// With rollUp, held Media are listed as their outermost containers
// (rollUpContainers, CORE-3058).
func (h *Handler) mediaForEntity(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	entityID := trimmedVariable(req, "entityID")
	if entityID == "" {
		return nil, clientError("entityID is required")
	}
	// A person or category page folds edition groups to one card; a
	// container lists every member (CORE-2475).
	items, err := h.store.MediaForEntityPage(ctx, store.EntityID(entityID), scope.LibraryFilter())
	if err != nil {
		return nil, clientError("unknown entity")
	}
	if boolVar(req, "rollUp") {
		if items, err = h.rollUpContainers(ctx, scope.LibraryFilter(), store.EntityID(entityID), items); err != nil {
			return nil, err
		}
	}
	// Direct navigation reaches muted Media on purpose (§2.2) and badges them (§2.7).
	if err := h.store.AnnotateMuted(ctx, scope.ProfileID, scope.LibraryFilter(), items); err != nil {
		return nil, err
	}
	if err := h.annotateCards(ctx, scope, items); err != nil {
		return nil, err
	}
	resp := make([]SourceItem, len(items))
	for i, item := range items {
		resp[i] = h.sourceItem(item, scope.Revealed)
	}
	return resp, nil
}

// ClientPrefInfo is the wire shape for one per-Profile client preference
// (competitor-gap A23): namespaced key, opaque value the server never
// interprets, and the server-stamped update time.
type ClientPrefInfo struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	UpdatedAt string `json:"updatedAt"`
}

// setClientPref stores (or, with an empty value, clears) one display
// preference for the session's Profile. Viewer-allowed by design: these are
// the Profile's own client display prefs, not catalog mutations.
func (h *Handler) setClientPref(ctx context.Context, scope auth.Scope, req request) (ClientPrefInfo, error) {
	key := stringVar(req, "key")
	value := stringVar(req, "value")
	now := time.Now().UTC()
	// This operation key deliberately lacks a namespace separator. Older
	// servers reject it instead of storing a batch as a regular preference.
	if key == "circles-library-v1" {
		var update struct {
			Expected map[string]string `json:"expected"`
			Changes  map[string]string `json:"changes"`
		}
		if err := json.Unmarshal([]byte(value), &update); err != nil {
			return ClientPrefInfo{}, clientError("invalid library binding update")
		}
		if err := h.store.SaveCircleBindings(ctx, scope.ProfileID, update.Expected, update.Changes, now); err != nil {
			return ClientPrefInfo{}, err
		}
		return ClientPrefInfo{Key: key, UpdatedAt: now.Format(time.RFC3339)}, nil
	}
	if err := h.store.SetClientPref(ctx, scope.ProfileID, key, value, now); err != nil {
		return ClientPrefInfo{}, err
	}
	return ClientPrefInfo{
		Key:       strings.TrimSpace(key),
		Value:     value,
		UpdatedAt: now.Format(time.RFC3339),
	}, nil
}

// withProfileLocale makes the Profile's stored interface language the first
// choice for server-rendered text, ahead of Accept-Language (CORE-2124). The
// preference is read only if something localizes; a failed read falls back
// to Accept-Language.
func (h *Handler) withProfileLocale(r *http.Request, scope auth.Scope) context.Context {
	ctx := r.Context()
	if h.store == nil || scope.ProfileID == "" {
		return ctx
	}
	// A locale already fixed on the request (the server's Accept-Language
	// negotiation) stands in for the header, so it is not lost here.
	accept := r.Header.Get("Accept-Language")
	if fixed := l10n.Fixed(ctx); fixed != "" {
		accept = fixed
	}
	return l10n.WithPreference(ctx, accept, func() string {
		value, err := h.store.ClientPref(ctx, scope.ProfileID, store.ProfileLanguagePrefKey)
		if err != nil {
			slog.Debug("profile language preference unreadable", "error", err)
			return ""
		}
		return value
	})
}

// clientPrefs lists every stored preference for the session's Profile.
func (h *Handler) clientPrefs(ctx context.Context, scope auth.Scope) ([]ClientPrefInfo, error) {
	prefs, err := h.store.ClientPrefs(ctx, scope.ProfileID)
	if err != nil {
		return nil, err
	}
	infos := make([]ClientPrefInfo, len(prefs))
	for i, pref := range prefs {
		infos[i] = ClientPrefInfo{
			Key:       pref.Key,
			Value:     pref.Value,
			UpdatedAt: pref.UpdatedAt.Format(time.RFC3339),
		}
	}
	return infos, nil
}

// resumePolicy resolves the declarative resume eligibility for one Media item:
// the class default, overridden by the owning Library's plugin
// engagement posture when one is declared.
func (h *Handler) resumePolicy(ctx context.Context, media store.Media) store.ResumePolicy {
	policy := store.ResumePolicy{Class: media.Class}
	pluginID, err := h.store.LibraryPluginID(ctx, media.LibraryID)
	if err != nil || pluginID == "" {
		return policy
	}
	if bundle, ok := h.plugins.Bundle(plugin.ID(pluginID)); ok {
		policy.Override = bundle.Engagement.ResumeMedia
	}
	return policy
}

// redactedJobError replaces operational text withheld from unrevealed sessions.
const redactedJobError = "error withheld — reveal required"

func (h *Handler) jobInfo(ctx context.Context, scope auth.Scope, job store.Job) JobInfo {
	return h.jobInfoWithTitles(ctx, scope, job, nil)
}

// jobInfoWithTitles builds JobInfo; titles maps the session's visible Library
// IDs to titles. A nil map is loaded on demand, only for a Library-scoped job.
func (h *Handler) jobInfoWithTitles(ctx context.Context, scope auth.Scope, job store.Job, titles map[store.LibraryID]string) JobInfo {
	return h.jobInfoWithMaps(ctx, scope, job, titles, nil)
}

func (h *Handler) jobInfoWithMaps(ctx context.Context, scope auth.Scope, job store.Job, titles map[store.LibraryID]string, restricted map[store.LibraryID]bool) JobInfo {
	info := JobInfo{
		ID:         string(job.ID),
		Kind:       string(job.Kind),
		Class:      string(job.Class),
		Status:     string(job.Status),
		Progress:   jobProgressInfo(job.Progress),
		Attempts:   job.RealAttempts(),
		CreatedAt:  formatOptionalTime(job.CreatedAt),
		UpdatedAt:  formatOptionalTime(job.UpdatedAt),
		StartedAt:  formatOptionalTime(job.StartedAt),
		FinishedAt: formatOptionalTime(job.FinishedAt),
		Error:      job.Error,
	}
	if h.jobNeedsRedactionWithMap(ctx, scope, job, restricted) {
		if info.Error != "" {
			info.Error = redactedJobError
		}
		info.Progress.Message = ""
		return info
	}
	info.Target = h.jobTarget(ctx, scope, job, titles)
	return info
}

// jobTarget decodes the Library a job works on from its payload. Jobs without a
// library_id, and Libraries the session cannot see, have no target.
func (h *Handler) jobTarget(ctx context.Context, scope auth.Scope, job store.Job, titles map[store.LibraryID]string) *JobTargetInfo {
	var payload struct {
		LibraryID string `json:"library_id"`
		Root      string `json:"root"`
		Backfill  bool   `json:"backfill"`
	}
	if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.LibraryID == "" {
		return nil
	}
	if titles == nil {
		var err error
		if titles, err = h.visibleLibraryTitles(ctx, scope); err != nil {
			return nil
		}
	}
	title, ok := titles[store.LibraryID(payload.LibraryID)]
	if !ok {
		return nil
	}
	return &JobTargetInfo{
		LibraryID:    payload.LibraryID,
		LibraryTitle: title,
		Root:         payload.Root,
		Backfill:     payload.Backfill,
	}
}

// visibleLibraryTitles maps the Libraries the session can see to their titles.
func (h *Handler) visibleLibraryTitles(ctx context.Context, scope auth.Scope) (map[store.LibraryID]string, error) {
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	titles := make(map[store.LibraryID]string, len(libraries))
	for _, library := range libraries {
		titles[library.ID] = library.Title
	}
	return titles, nil
}

// jobNeedsRedaction applies the Reveal contract to the operational job read:
// scan errors and progress strings can embed filesystem paths under restricted
// Libraries. Unrevealed sessions get full text only for jobs whose target
// Library is known and unrestricted; restricted or unknown targets are
// withheld until reveal.
func (h *Handler) jobNeedsRedaction(ctx context.Context, scope auth.Scope, job store.Job) bool {
	return h.jobNeedsRedactionWithMap(ctx, scope, job, nil)
}

func (h *Handler) jobNeedsRedactionWithMap(ctx context.Context, scope auth.Scope, job store.Job, restrictedByLib map[store.LibraryID]bool) bool {
	if scope.Revealed {
		return false
	}
	var payload struct {
		LibraryID string `json:"library_id"`
	}
	if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.LibraryID == "" {
		return true
	}
	libID := store.LibraryID(payload.LibraryID)
	if restrictedByLib != nil {
		isRestricted, ok := restrictedByLib[libID]
		return !ok || isRestricted
	}
	restricted, err := h.store.LibraryRestricted(ctx, libID)
	if err != nil {
		return true
	}
	return restricted
}

func jobProgressInfo(progress store.JobProgress) JobProgressInfo {
	return JobProgressInfo{
		Current: progress.Current,
		Total:   progress.Total,
		Unit:    progress.Unit,
		Message: progress.Message,
	}
}

type ScheduleTriggerInfo struct {
	Kind    string `json:"kind"`
	N       int    `json:"n"`
	Unit    string `json:"unit"`
	Weekday int    `json:"weekday"`
	Hour    int    `json:"hour"`
	Minute  int    `json:"minute"`
}

type ScheduleInfo struct {
	ID           string              `json:"id"`
	JobKind      string              `json:"jobKind"`
	Trigger      ScheduleTriggerInfo `json:"trigger"`
	Enabled      bool                `json:"enabled"`
	Orphaned     bool                `json:"orphaned"`
	NextDue      string              `json:"nextDue"`
	LastEnqueued string              `json:"lastEnqueued"`
}

func (h *Handler) schedules(ctx context.Context) ([]ScheduleInfo, error) {
	rows, err := h.store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	infos := make([]ScheduleInfo, len(rows))
	for i, row := range rows {
		infos[i] = scheduleInfo(row)
	}
	return infos, nil
}

func (h *Handler) updateSchedule(ctx context.Context, scope auth.Scope, req request) (ScheduleInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return ScheduleInfo{}, clientError("id is required")
	}
	trigger, hasTrigger, err := scheduleTriggerFromVariables(req)
	if err != nil {
		return ScheduleInfo{}, err
	}
	v := newVars(req)
	enabled, hasEnabled := v.Bool("enabled")
	if err := v.Err(); err != nil {
		return ScheduleInfo{}, err
	}
	if !hasTrigger && !hasEnabled {
		return ScheduleInfo{}, clientError("trigger or enabled is required")
	}
	var enabledPtr *bool
	if hasEnabled {
		enabledPtr = &enabled
	}
	var updated store.Schedule
	if h.scheduleUpdater != nil {
		updated, err = h.scheduleUpdater.Update(ctx, store.ScheduleID(id), trigger, enabledPtr)
	} else {
		updated, err = h.store.UpdateSchedule(ctx, store.ScheduleID(id), trigger, enabledPtr)
	}
	if err != nil {
		return ScheduleInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityScheduleUpdate, "schedule", id, ""); err != nil {
		return ScheduleInfo{}, err
	}
	return scheduleInfo(updated), nil
}

func scheduleInfo(row store.Schedule) ScheduleInfo {
	nextDue := schedulepkg.NextDue(row.LastCompletedEnqueue, row.Trigger, time.Local)
	return ScheduleInfo{
		ID:           string(row.ID),
		JobKind:      string(row.JobKind),
		Trigger:      scheduleTriggerInfo(row.Trigger),
		Enabled:      row.Enabled,
		Orphaned:     row.Orphaned,
		NextDue:      formatOptionalTime(nextDue),
		LastEnqueued: formatOptionalTime(row.LastCompletedEnqueue),
	}
}

func scheduleTriggerInfo(trigger store.ScheduleTrigger) ScheduleTriggerInfo {
	return ScheduleTriggerInfo{
		Kind:    string(trigger.Kind),
		N:       trigger.N,
		Unit:    string(trigger.Unit),
		Weekday: trigger.Weekday,
		Hour:    trigger.Hour,
		Minute:  trigger.Minute,
	}
}

func scheduleTriggerFromVariables(req request) (*store.ScheduleTrigger, bool, error) {
	value, ok := req.Variables["trigger"]
	if !ok || value == nil {
		return nil, false, nil
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return nil, false, clientError("trigger must be an object")
	}
	kind, ok := raw["kind"].(string)
	if !ok || strings.TrimSpace(kind) == "" {
		return nil, false, clientError("trigger kind is required")
	}
	trigger := store.ScheduleTrigger{Kind: store.ScheduleTriggerKind(strings.TrimSpace(kind))}
	switch trigger.Kind {
	case store.ScheduleTriggerEvery:
		n, hasN := numberField(raw, "n")
		unit, hasUnit := raw["unit"].(string)
		if !hasN || !hasUnit || strings.TrimSpace(unit) == "" {
			return nil, false, clientError("every trigger requires n and unit")
		}
		trigger.N = int(n)
		trigger.Unit = store.ScheduleEveryUnit(strings.TrimSpace(unit))
	case store.ScheduleTriggerDaily:
		hour, hasHour := numberField(raw, "hour")
		minute, hasMinute := numberField(raw, "minute")
		if !hasHour || !hasMinute {
			return nil, false, clientError("daily trigger requires hour and minute")
		}
		trigger.Hour = int(hour)
		trigger.Minute = int(minute)
	case store.ScheduleTriggerWeekly:
		weekday, hasWeekday := numberField(raw, "weekday")
		hour, hasHour := numberField(raw, "hour")
		minute, hasMinute := numberField(raw, "minute")
		if !hasWeekday || !hasHour || !hasMinute {
			return nil, false, clientError("weekly trigger requires weekday, hour, and minute")
		}
		trigger.Weekday = int(weekday)
		trigger.Hour = int(hour)
		trigger.Minute = int(minute)
	default:
		return nil, false, clientError("trigger kind must be every, daily, or weekly")
	}
	if err := store.ValidateScheduleTrigger(trigger); err != nil {
		return nil, false, err
	}
	return &trigger, true, nil
}

func numberField(raw map[string]any, name string) (float64, bool) {
	number, ok := raw[name].(float64)
	return number, ok
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// queryFields and mutationFields together form the registry of top-level
// fields that need an authenticated session scope before execute runs. The
// split classifies each scoped field by effect: queryFields are pure reads
// (including dry-run previews and computed status); mutationFields write or
// command state. Keys are lowercased, matching topLevelFields normalization.
//
// scopedFields below is the union of the two and is the only set requiresScope
// consults — so the auth gate is byte-for-byte identical to the pre-split map.
// MutationFields() exports the mutation half for the action-conformance gate.

// queryFields are the scoped top-level fields that only read state.
var queryFields = map[string]bool{
	"notification":                     true,
	"subscriptionnotificationsettings": true,
	"notificationpreferences":          true, // CORE-4257

	"connectionendpoints":    true,
	"navigationmanifest":     true,
	"manifest":               true,
	"plugins":                true,
	"pluginsurfaces":         true,
	"pluginsurfacequery":     true,
	"playbackrenditioncache": true,
	"entity":                 true,
	"entitiesformedia":       true,
	"entitysearch":           true,
	"entityrelations":        true,
	"mediaforentity":         true,
	"mediafiles":             true,
	"mediatracks":            true,
	"medialyrics":            true,
	"relatedmedia":           true,
	"similarmedia":           true, // CORE-3074: sonically similar Media
	"mediarelations":         true,
	"mediafields":            true,
	"artworkcandidates":      true,
	"markers":                true,
	"trashedmarkers":         true,
	"itemstate":              true,
	"metadatacredits":        true,
	"playqueue":              true,
	"partysession":           true,
	"partystage":             true,
	"sourceitems":            true,
	"libraryentities":        true,
	"libraryitems":           true,
	"libraryfolder":          true,
	"ambientqueue":           true,
	"currentsession":         true,
	"profiles":               true,
	"profilepingrid":         true,
	"search":                 true,
	"searchresult":           true,
	"semanticcapability":     true,
	"searchentities":         true,
	"searchfeeds":            true,
	"trendingfeeds":          true,
	"feedcategories":         true,
	"categoryfeeds":          true,
	"followsuggestions":      true,
	"preplayqueue":           true, // CORE-1701: items to play before a feature
	"preplayclips":           true, // CORE-1701: the Owner's pre-play clip list
	"media":                  true,
	"trashlist":              true,
	"duplicatecopies":        true,
	"tags":                   true,
	"tagassignments":         true,
	"libraries":              true,
	"librarytypes":           true, // ADR-0248: plugin-declared library types for Add Library
	"qualitypolicy":          true,
	"encryptedlibrarystatus": true, // ENC-2 (ADR-0045 §2.4): credential-free Sealed/Unsealed + mode read
	"accessschedule":         true,
	"clientprefs":            true,
	"themes":                 true, // CORE-1178: the session Profile's custom themes
	"serverdefaulttheme":     true, // CORE-1178: the server-default theme layer
	"resolvedtheme":          true, // CORE-1178: the session Profile's resolved theme
	"bookmarks":              true, // CORE-3671: the session Profile's bookmarks, per Media or all
	"mediasharelinks":        true, // CORE-3671: a visible Media's public, credential-free share links
	"homefocus":              true, // CORE-3664: read the session Profile's Focus settings
	"homelayout":             true, // CORE-1972: the session Profile's Home layout
	"homeconfig":             true, // Home customization: read effective Home config or owner template
	"homefilterschema":       true, // Home customization: dynamic filter vocabulary and pinnables
	"previewhomeshelf":       true, // Home customization: live preview of an unsaved shelf
	"identifysearch":         true,
	"identifylookup":         true, // METAPARITY-4 (ADR-0068 §A): paste-an-id direct fetch, read-only
	"fixmatchcandidates":     true, // METAPARITY-4 (ADR-0068 §A): scored candidate list, read-only
	"fixmatchchildren":       true,
	"fixmatchcurrent":        true,
	"fixmatchlockedfields":   true,
	"fixmatchplan":           true, // CORE-0707: stale-safe Fix Match plan token, writes nothing
	"fixmatchpreview":        true, // METAPARITY-4 (ADR-0068 §A): preview-before-apply diff, writes nothing
	"fixmatchsources":        true,
	"unmatchedqueue":         true,
	"unmatchedrecords":       true, // METAPARITY-6 (ADR-0068 §A): the Media-independent review inbox
	"unmatchedsuppressions":  true, // METAPARITY-7 (ADR-0068 §A): active scoped suppressions + provenance
	"navoverride":            true, // WEB-5J (ADR-0061 §Layout editor): current nav/layout override blob
	"navoverridehistory":     true, // WEB-5J (ADR-0061 §Layout editor): audit log of prior overrides
	"subscriptions":          true,
	"subscriptionentries":    true, // CORE-2957: catalogued feed entries, no enclosure URL
	"feedsettings":           true, // CORE-2962: household feed defaults; credential presence for Managers
	"subscriptionfollow":     true, // CORE-2959: the caller's follow state and route
	"jobs":                   true,
	"job":                    true,
	"jobevents":              true,
	"operationsgovernor":     true,
	"governorstate":          true, // CORE-4040: per-kind governor admission state
	"schedules":              true,
	"backuphistory":          true,
	"apitokens":              true,
	"adminsession":           true,
	"apikeys":                true,
	"activitylog":            true,
	"activity":               true, // ATEST-26: singular by-ID activity entry for E2E audit assertions
	"myengagement":           true,
	"mydatasummary":          true,
	"myengagementlog":        true,
	"mysessions":             true,
	"myplayhistory":          true,
	"myplaystats":            true,
	"scrobblelinks":          true, // MUSIC-7 (ADR-0098 area 7): own Profile's scrobble links (non-secret)
	"scrobbleeligibility":    true, // MUSIC-7 (ADR-0098 area 7): per-visible-Library scrobble eligibility
	"scrobblestatus":         true, // MUSIC-7 (ADR-0098 area 7): admin diagnostic (dead-letter/skip/adapters)
	"offlinepacks":           true, // MUSIC-6 (ADR-0098 area 6): own Offline Packs + their fetch tokens
	"offlinepackestimate":    true, // CORE-4173: per-quality size estimate for an Offline Pack target (read only)
	"offlinepacklist":        true, // CORE-3620 C9: own Offline Packs with the owner's pack generation, one snapshot
	"mutes":                  true, // ENR-4 (ADR-0054 §2.8): own self-authored mute list
	"engagementcounter":      true, // ADULT-1 (ADR-0027 D1): own per-Profile engagement counter (count + history)
	"profilesessions":        true,
	"libraryhealth":          true,
	"trashedlibraries":       true, // CORE-1201: deleted Libraries that can still be restored
	"webhooks":               true, // CORE-1697: console-managed outbound notification endpoints
	"webhookdeliveries":      true, // CORE-1697: webhook delivery log
	"webhooksettings":        true, // CORE-1697: shared webhook options and choices
	"serverlogs":             true, // CORE-1716: recent redacted server log lines
	// agentCatalog and diagnosticsBundle are registered by registerAgentAPIFields
	// (CORE-4044), so a beamfall_noagent build never carries them.
	"stagedrestore":          true, // CORE-1720: the restore staged for the next start
	"backupkeystatus":        true, // CORE-2032: whether the backup key still has to be saved
	"backupstatus":           true, // CORE-0778: backup banners, update gate and last drill
	"libraryhealthissues":    true,
	"libraryhealthitems":     true,
	"libraryduplicategroups": true,
	"metadataexport":         true,
	"libraryindexstatus":     true,
	"pendingaitagqueue":      true,
	// ENR-7 (ADR-0048 Decision 3/6): operator read of the per-Library
	// skip-detection toggle (resolver in graph_skipdetect.go).
	"skipdetectionenabled": true,
	// CORE-3073: operator read of the per-Library sonic-analysis toggle.
	"sonicanalysisenabled": true,
	"notifications":        true,
	"extensionrequest":     true,
	// CORE-4256: item problem reports, own and admin reads.
	"myitemreports": true,
	"itemreports":   true,
	// ADR-0113 §2.2: per-title access request reads.
	"accessrequest":         true,
	"pendingaccessrequests": true,
	// ADR-0113 §2.3: per-title access grant read.
	"accessgrantsforprofile":  true,
	"remoteaccess":            true,
	"watcherstatus":           true,
	"mediafieldlocks":         true,
	"mediametadata":           true,
	"consoleconfig":           true,
	"pluginregistries":        true,
	"fetchpluginregistrykeys": true,
	"plugincatalog":           true,
	"plugindiagnostics":       true,
	"pluginconfig":            true,
	"pluginworker":            true,
	"updatestatus":            true,
	"transcodeconfig":         true,
	"livesessions":            true,
	"managedlivesessions":     true,
	"offlineowner":            true,
	"hostmetrics":             true,
	"playhistory":             true,
	"playstats":               true,
	"playbackstalls":          true,
	"playbackstallanalysis":   true,
	"devices":                 true,
	"setupstate":              true,
	"importers":               true,
	"importstatus":            true,
	"scanestimate":            true,
	"savedfilters":            true,
	"collections":             true,
	"collectionshares":        true, // CORE-2988: owner-only read of a private Collection's shares
	"smartcollections":        true,
	"channels":                true, // ADR-0158 CHAN-1: Library Channels (per-Profile + server-shared)
	"livesources":             true, // ADR-0244 D2: a live Library's lineup with now/next
	"livesourcepage":          true, // CORE-248: bounded keyset lineup page
	"liveschedule":            true, // ADR-0244 D2: bounded guide-window read
	"liveschedulepage":        true, // CORE-248: bounded visible-window guide page
	"livelibraries":           true, // CORE-4128: provider-neutral visible live Libraries
	"retentionrules":          true, // ADR-0051 RET-2; admin-gated (see adminFields)
	// Stations (MUSIC-5, ADR-0098 area 5): saved-Station reads + the read-only
	// generation preview (computes a rolling window, mutates nothing).
	"stations":        true,
	"stationgenerate": true,
	// Manage curation helpers: bounded reads and dry-run previews.
	"foldertree":                  true,
	"foldermetadata":              true,
	"mediamanagerfoldertree":      true,
	"mediamanageritems":           true,
	"fileplanpreview":             true,
	"recentbatches":               true,
	"parsefilenamespreview":       true,
	"filemanagementpolicy":        true,
	"libraryfilemanagementpolicy": true,
	"auditlibrarydiskhygiene":     true,
	"previewmanagedmediamove":     true,
	"batcheditpreview":            true,
	"bulkeditpreview":             true,
	"organizepreview":             true,
	// Setup folder picker: manager-gated, non-Library-scoped server
	// filesystem browse for the first-run wizard's root field.
	"browseserverfolders": true,
	"pathpicker":          true,
	"playerbinding":       true,
	"playercontrollers":   true,
	"playerdisplays":      true,
	"playerprofiles":      true,

	// CORE-2964: the seed-from-folder review list.
	"subscriptionseedfolders": true,
}

// mutationFields are the scoped top-level fields that write or command state.
var mutationFields = map[string]bool{
	// CORE-4256: item problem reports.
	"reportitemproblem":   true,
	"commentitemreport":   true,
	"setitemreportstatus": true,

	"setfollownotifications":              true,
	"setsubscriptionnotificationsettings": true,
	"setnotificationpreference":           true, // CORE-4257

	"switchprofile":                true,
	"precomputeplaybackrenditions": true,
	"evictplaybackrenditioncache":  true,
	"reveal":                       true,
	"relock":                       true,
	"setrevealpin":                 true,
	"reportplayback":               true,
	"replayofflineengagement":      true, // CORE-3182: offline engagement replay
	"endplayback":                  true, // CORE-2305: a closing player ends its live session
	"marknotificationread":         true,
	"registerdevicepushtoken":      true,
	"requestextension":             true,
	"respondextension":             true,
	"setextensionpreauthorization": true,
	// ADR-0113 §2.2: per-title access request mutations.
	"requestaccess":        true,
	"resolveaccessrequest": true,
	// ADR-0113 §2.3: per-title access grant mutation.
	"revokeaccessgrant":                  true,
	"setwatched":                         true,
	"setwatchlisted":                     true,
	"setitemfavorite":                    true,
	"setrating":                          true,
	"setcontinuewatchinghidden":          true,
	"setfavorite":                        true,
	"partystart":                         true,
	"partyend":                           true,
	"partyupdate":                        true,
	"partyrotatecode":                    true,
	"partyadd":                           true,
	"partyreview":                        true,
	"partymove":                          true,
	"partyremove":                        true,
	"partyskip":                          true,
	"partyrestore":                       true,
	"partyadvance":                       true,
	"partyplayback":                      true,
	"partyremoveparticipant":             true,
	"partyscreenregister":                true,
	"partyscreenreport":                  true,
	"partyscreenticker":                  true,
	"partyscreendisplay":                 true,
	"partyscreendrop":                    true,
	"partyscreenadddisplay":              true,
	"partyscreenlead":                    true,
	"queueaddmany":                       true,
	"queuemoveentry":                     true,
	"queueremoveentry":                   true,
	"queueplaynext":                      true,
	"queuesetcurrent":                    true,
	"queuesetshuffle":                    true,
	"queuesetrepeat":                     true,
	"queueadd":                           true,
	"queueremove":                        true,
	"queuemove":                          true,
	"queueclear":                         true,
	"stationstart":                       true, // MUSIC-5 (ADR-0098 area 5): materialize a Station window into the Play Queue (own Profile)
	"stationsave":                        true, // MUSIC-5 (ADR-0098 area 5): persist a saved Station (own Profile)
	"stationdelete":                      true, // MUSIC-5 (ADR-0098 area 5): delete a saved Station (own Profile)
	"linkscrobble":                       true, // SCROBBLE-1 (ADR-0049 §2.2): link own Profile to a scrobble service
	"unlinkscrobble":                     true, // SCROBBLE-1 (ADR-0049 §2.9): unlink own Profile from a scrobble service
	"setclientpref":                      true,
	"savetheme":                          true, // CORE-1178: create or replace an own-Profile theme
	"deletetheme":                        true, // CORE-1178: delete an own-Profile theme
	"createbookmark":                     true, // CORE-3671: bookmark a moment in a visible Media
	"updatebookmark":                     true, // CORE-3671: edit an own-Profile bookmark
	"deletebookmark":                     true, // CORE-3671: delete an own-Profile bookmark
	"setserverdefaulttheme":              true, // CORE-1178: owner sets the server default theme
	"savehomefocus":                      true, // CORE-3664: save modes and the schedule
	"switchhomefocus":                    true, // CORE-3664: switch the active mode
	"sethomemediaview":                   true, // CORE-3664: select the device's Home media view
	"sethomelayout":                      true, // CORE-1972: save the session Profile's Home layout
	"resethomelayout":                    true, // CORE-1972: clear the session Profile's Home layout
	"savehomeconfig":                     true, // Home customization: save session Profile's Home config
	"resethomeconfig":                    true, // Home customization: reset session Profile's Home config
	"savedefaulthometemplate":            true, // Home customization: save server-wide default Home template
	"resetdefaulthometemplate":           true, // Home customization: clear server-wide default Home template
	"setfollow":                          true,
	"setfollownewentryroute":             true, // CORE-2958: per-follow new-entry route (own Profile)
	"associatesubscriptionentry":         true,
	"seedsubscriptionfolder":             true, // CORE-2964: queue a seed of a folder of earlier downloads
	"acceptsubscriptionseedfolder":       true, // CORE-2964: accept a reviewed seed folder
	"skipsubscriptionseedfolder":         true, // CORE-2964: set a seed folder aside
	"setmute":                            true, // ENR-4 (ADR-0054 §2.8): set "Not interested" on an Entity/Tag (own Profile)
	"clearmute":                          true, // ENR-4 (ADR-0054 §2.8): unmute one target (own Profile)
	"clearallmutes":                      true, // ENR-4 (ADR-0054 §2.8): My-Data clear-all reset (own Profile)
	"fileplanapply":                      true,
	"parsefilenamesapply":                true,
	"setfilemanagementpolicy":            true,
	"setlibraryfilemanagementpolicy":     true,
	"recordengagement":                   true, // ADULT-1 (ADR-0027 D1): increment a per-Profile engagement counter (own Profile)
	"removelastengagement":               true, // ADULT-1 (ADR-0027 D1): remove-last correction (compensating event; own Profile)
	"deletemyengagement":                 true,
	"syncofflinepackprogress":            true,
	"operatordeleteprofiledata":          true,
	"transferprofileowner":               true,
	"createmarker":                       true,
	"updatemarker":                       true,
	"deletemarker":                       true,
	"restoremarker":                      true,
	"pinartworkcandidate":                true,
	"trashmedia":                         true,
	"restoremedia":                       true,
	"createtag":                          true,
	"updatetag":                          true,
	"deletetag":                          true,
	"restoretag":                         true,
	"assigntag":                          true,
	"unassigntag":                        true,
	"bulkassigntags":                     true,
	"purgetrash":                         true,
	"setmediafieldlock":                  true,
	"editmediametadata":                  true,
	"refreshmediametadata":               true,
	"batcheditapply":                     true,
	"bulkeditapply":                      true,
	"registerimportsource":               true, // admin-gated (see adminFields); apple ADR-0003 §3
	"importmanagedfile":                  true, // admin-gated (see adminFields); apple ADR-0003 §1
	"createmanagedfolder":                true,
	"renamemanagedpath":                  true,
	"batchrenamemanagedpaths":            true,
	"movemanagedpath":                    true,
	"movemanagedmedia":                   true,
	"setfoldermetadata":                  true,
	"deletemanagedpath":                  true,
	"restoremanagedpath":                 true,
	"organizeapply":                      true,
	"mergemedia":                         true,
	"mergeentities":                      true,
	"upsertentityrelation":               true,
	"linkmediarelation":                  true,
	"undobatch":                          true,
	"identifyapply":                      true,
	"fixmatch":                           true,
	"setmediarelation":                   true,
	"removemediarelation":                true,
	"combinemedia":                       true, // CORE-3137 (ADR-0068 amendment H): operator Part edits
	"splitmedia":                         true,
	"reorderparts":                       true,
	"clearmediaordinal":                  true,
	"setmediaordinal":                    true,
	"dismissunmatched":                   true,
	"createmediafromunmatched":           true, // METAPARITY-6 (ADR-0068 §A): hand-authored no-match Media
	"suppressunmatched":                  true, // METAPARITY-7 (ADR-0068 §A): one scoped suppression
	"resetunmatchedsuppression":          true, // METAPARITY-7 (ADR-0068 §A): lift one scope, siblings untouched
	"addmediaexternalid":                 true,
	"rotatemedia":                        true, // CORE-2991: per-Media photo orientation override
	"setnavoverride":                     true, // WEB-5J (ADR-0061 §Layout editor): apply partial override patch
	"resetnavoverride":                   true, // WEB-5J (ADR-0061 §Layout editor): clear all overrides
	"restorenavoverride":                 true, // WEB-5J (ADR-0061 §Layout editor): restore a history entry
	"createprofile":                      true,
	"updateprofile":                      true,
	"reorderprofiles":                    true, // CORE-2477: picker order
	"setprofileavatar":                   true, // CORE-1241: admin sets any Profile's avatar
	"setprofilelibraries":                true,
	"setcertificationceiling":            true,
	"setaccessschedule":                  true,
	"createlibrary":                      true,
	"setlibraryroots":                    true,
	"addpathpickerroot":                  true,
	"setlibrarypreviewclips":             true,
	"setlibraryshowonhome":               true,
	"setlibrarywatchhistory":             true,
	"setlibraryfollowexternalsymlinks":   true,
	"setlibrarybacking":                  true,
	"setlibraryrestricted":               true,
	"setqualitypolicy":                   true,
	"deletelibrary":                      true,
	"restorelibrary":                     true,
	"purgelibrary":                       true,
	"savewebhook":                        true, // CORE-1697: add or edit a webhook endpoint
	"deletewebhook":                      true, // CORE-1697: remove a webhook endpoint
	"testwebhook":                        true, // CORE-1697: send one test notification
	"setwebhooksettings":                 true, // CORE-1697: save shared webhook options
	"inspectbackup":                      true, // CORE-1720: decrypt a backup set and report its contents
	"stagerestore":                       true, // CORE-1720: stage a restore for the next start
	"cancelstagedrestore":                true, // CORE-1720: drop a staged restore
	"revealbackupkey":                    true, // CORE-2032: reveal the backup key to save
	"acknowledgebackupkey":               true, // CORE-2032: confirm the backup key is saved
	"acknowledgebackupbanner":            true, // CORE-0778: dismiss a backup failure banner
	"setbackupupgradegate":               true, // CORE-0778: soft or hard update gate
	"verifybackupnow":                    true, // CORE-0778: run the restore drill
	"scanlibrary":                        true,
	"refreshlibrarymetadata":             true, // CORE-1136: queue a Library-wide metadata refresh
	"scanpreview":                        true, // CORE-1054: plan a rescan and mint a single-use token
	"commitscanpreview":                  true, // CORE-1054: spend the token and enqueue the rescan
	"addsubscription":                    true,
	"removesubscription":                 true,
	"setsubscriptionretention":           true,
	"setsubscriptiondownloadpolicy":      true, // CORE-2957: manager-gated download policy
	"followfeed":                         true, // CORE-2953: adult or manager follows a public feed
	"previewfeed":                        true, // CORE-3672: adult previews a public feed and registers one entry stream, no Subscription
	"refreshsubscription":                true, // CORE-2955: follower manual feed refresh, rate-limited
	"refreshallsubscriptions":            true, // CORE-2955: Manager refresh of every feed
	"setfeedsettings":                    true, // CORE-2962: household feed defaults
	"setfeeddirectorycredential":         true, // CORE-2962: write-only directory key and secret
	"runjob":                             true,
	"runeventscompaction":                true,
	"jobcancel":                          true,
	"jobretry":                           true,
	"updateschedule":                     true,
	"backup":                             true,
	"verifybackup":                       true,
	"runimport":                          true,
	"verifyadminsession":                 true,
	"endadminsession":                    true,
	"createapikey":                       true,
	"revokeapikey":                       true,
	"createapitoken":                     true,
	"revokeapitoken":                     true,
	"setconsoleconfig":                   true,
	"setpluginactive":                    true,
	"uninstallplugindata":                true,
	"setpluginconfig":                    true,
	"approvepluginpermission":            true,
	"setpluginoutboundorigin":            true,
	"setpluginlocaloutboundorigin":       true,
	"setpluginupdatesource":              true,
	"runpluginlifecycleaction":           true,
	"setpluginregistries":                true,
	"installpluginfromcatalog":           true,
	"sideloadplugin":                     true,
	"removeinstalledplugin":              true,
	"rollbackplugin":                     true,
	"applystagedplugins":                 true,
	"invokepluginsurfaceaction":          true,
	"setscrapercredential":               true,
	"validatescrapercredential":          true,
	"disablescrapercredential":           true,
	"settranscodeconfig":                 true,
	"setremoteaccessportmapping":         true,
	"checkremoteaccessreachability":      true,
	"bulkrescanunmatched":                true,
	"bulktrashbroken":                    true,
	"bulkmergeduplicates":                true,
	"bulkrescrapescrapefailures":         true,
	"bulkfetchmissingartwork":            true,
	"bulkrescanunmatchedselected":        true,
	"bulktrashbrokenselected":            true,
	"bulkrescrapescrapefailuresselected": true,
	"bulkfetchmissingartworkselected":    true,
	"bulkmergeduplicatesselected":        true,
	"terminatesession":                   true,
	"revokedevice":                       true,
	"revokealldevices":                   true,
	"setdevicerole":                      true,
	"controlrenderersession":             true,
	"setdeviceplayerbinding":             true,
	"cleardeviceplayerbinding":           true,
	"setplayerwalkup":                    true,
	"setplayercontrollers":               true,
	"controlsession":                     true,
	// Ambient Group Conductor: session-scoped, same-Profile-
	// gated group lifecycle + sync. NOT admin-gated — like controlSession these
	// sit in the viewer's own scope, bounded by the same-Profile rule in the
	// resolvers. Membership is ephemeral (in-memory); no persisted state.
	"formgroup":       true,
	"joingroup":       true,
	"leavegroup":      true,
	"transitiongroup": true,
	"reportdrift":     true,
	// Watch Party: host-role transport authority +
	// cross-Profile formation with a Reveal intersection at accept. Session-
	// scoped like the Ambient Group fields (NOT admin-gated); the cross-Profile
	// gate is invite-acceptance + the per-session Reveal check in the resolvers.
	"createwatchparty":           true,
	"invitetowatchparty":         true,
	"acceptwatchparty":           true,
	"watchpartytransport":        true,
	"requestwatchpartytransport": true,
	// Auto-skip vs party precedence: a member's
	// client-side auto-skip routed through host authority — authoritative
	// broadcast (host/relaxed) or suppressed + re-sync (non-host strict). Session-
	// scoped like the other party fields; the host gate lives in the resolver.
	"watchpartyautoskip": true,
	// leaveWatchParty: cross-Profile leave (ADR-0111 §4 revocation propagation).
	// Does not assert same-Profile ownership — a party guest can leave without
	// knowing the host's Profile (unlike leaveGroup which is same-Profile only).
	"leavewatchparty":          true,
	"issuewatchpartyjoincode":  true,
	"joinwatchpartybycode":     true,
	"revokewatchpartyjoincode": true,
	"createsavedfilter":        true,
	"deletesavedfilter":        true,
	"createcollection":         true,
	"updatecollection":         true,
	"deletecollection":         true,
	"restorecollection":        true,
	"addcollectionmedia":       true,
	"removecollectionmedia":    true,
	"reordercollectionmedia":   true,
	"setcollectionshares":      true, // CORE-2988: owner shares a private Collection to Profiles / Ambient screens
	"createofflinepack":        true, // MUSIC-6 (ADR-0098 area 6): build an Offline Pack from an opaque (kind, ref) target
	"revokeofflinepack":        true, // MUSIC-6 (ADR-0098 area 6): revoke an owned Offline Pack (serving layer then denies bytes)
	"retryofflinepack":         true, // CORE-1743: retry an owned failed background pack build by its pack ID
	"deletemypacktokens":       true, // MUSIC-6 (ADR-0036 + ADR-0098 area 6): clear own outstanding pack-token ledger rows
	"createsmartcollection":    true,
	"updatesmartcollection":    true,
	"deletesmartcollection":    true,
	"restoresmartcollection":   true,
	"createchannel":            true, // ADR-0158 CHAN-1: Library Channels edited via the collection-editor surface
	"updatechannel":            true,
	"deletechannel":            true,

	"issueofflinepackdownloadgrant": true,

	// Retention rules: Console-authored leaving-soon policy.
	"createretentionrule":       true, // admin-gated (see adminFields)
	"updateretentionrule":       true, // admin-gated
	"deleteretentionrule":       true, // admin-gated
	"setretentioncandidatehold": true, // manager-tier viewer-writable keep flag
	"acceptpendingaitag":        true,
	"rejectpendingaitag":        true,
	"setlibraryaiindexing":      true,
	// ENR-7 (ADR-0048 Decision 3/6): operator write of the per-Library
	// skip-detection toggle (resolver in graph_skipdetect.go).
	"setskipdetectionenabled": true,
	// CORE-3073: operator write of the per-Library sonic-analysis toggle.
	"setsonicanalysisenabled": true,
	"setpreplayclips":         true,
	// Encrypted-Library key model: provision the DEK +
	// three wraps (Recovery Key once), and the Sealed/Unsealed lifecycle.
	"provisionencryptedlibrary": true,
	"unsealencryptedlibrary":    true,
	"sealencryptedlibrary":      true,
	"rewrapencryptedlibrary":    true,
	// CORE-3837: PIN enroll / unlock / remove for an Encrypted Library.
	"enrolllibrarypin":     true,
	"unlocklibrarywithpin": true,
	"removelibrarypin":     true,
	// Scrobble eligibility: per-Library opt-in is an
	// operator decision, admin-gated like the other Console mutations. Adult/
	// Restricted Libraries are never eligible by default.
	"setscrobbleeligibility": true,
}

// adminFields are the Console operations: the mutation class
// gated by the Admin Session tier, orthogonal to Device Role (ADR-0007 §2 —
// "Console operations are their own mutation class gated by admin session").
// Every field here MUST sit inside an `if !scope.Admin` guard in execute(); the
// H7 authz-tier test (TestConsoleFieldsRequireAdminSession) drives each one
// with a non-admin manager session and fails the build if any is reachable
// without an open Admin Session — so a new Console resolver can't silently
// ship at manager tier.
//
// The line follows the ADR's own split, not just operation sensitivity:
//   - §4 Admin/Console (here): Libraries (create/delete/roots/scan/schedules),
//     Plugins (activate/config + server settings), Identification *config*,
//     Profiles & access (CRUD + policies + scoped API keys/tokens), Operations
//     (job queue, live sessions + kill, HW transcode config, backups, remote
//     access + watcher + ingest status), Library Health, Enrichment review,
//     migration wizard.
//   - §3 Manage (NOT here — stays manager-tier): bulk edit, file operations,
//     merge/dedupe, Trash review, Unmatched queue/fix-match (identifySearch/
//     identifyApply — these are the per-item match flow, NOT scraper config),
//     markers, field locks, artwork candidates. These are routine curation and
//     ADR-0007 §4 does not enumerate them as Console.
//   - Subscriptions and Smart Collections are content/Library curation that §4
//     does not enumerate; left at manager tier to avoid over-gating (§4 is
//     declared v1-complete).
var adminFields = map[string]bool{
	// Item problem reports (CORE-4256)
	"itemreports":         true,
	"commentitemreport":   true,
	"setitemreportstatus": true,
	// Libraries (§4)
	"createlibrary":                    true,
	"libraries":                        true,
	"librarytypes":                     true,
	"setlibraryroots":                  true,
	"setlibrarypreviewclips":           true,
	"setlibraryshowonhome":             true,
	"setlibrarywatchhistory":           true,
	"setlibraryfollowexternalsymlinks": true,
	"setlibrarybacking":                true,
	"setlibraryrestricted":             true,
	"qualitypolicy":                    true,
	"setqualitypolicy":                 true,
	"deletelibrary":                    true,
	"trashedlibraries":                 true, // CORE-1201: list, restore and permanently remove deleted Libraries
	"restorelibrary":                   true,
	"purgelibrary":                     true,
	"scanlibrary":                      true,
	"refreshlibrarymetadata":           true, // CORE-1136: Library-wide metadata refresh job
	"scanpreview":                      true, // CORE-1054: rescan preview and its token-gated commit
	"commitscanpreview":                true,
	// Webhooks (CORE-1697): endpoint URLs and secrets are owner configuration.
	"webhooks":           true,
	"webhookdeliveries":  true,
	"webhooksettings":    true,
	"savewebhook":        true,
	"deletewebhook":      true,
	"testwebhook":        true,
	"setwebhooksettings": true,
	// Server logs (CORE-1716): recent redacted log lines for the console.
	"serverlogs": true,
	// Staged restore (CORE-1720): inspect a backup set and stage a restore.
	"inspectbackup":       true,
	"stagerestore":        true,
	"cancelstagedrestore": true,
	"stagedrestore":       true,
	// Backup key (CORE-2032): reveal and confirm the bootstrap backup key.
	"backupkeystatus":      true,
	"revealbackupkey":      true,
	"acknowledgebackupkey": true,
	// Backup operations (CORE-0778): banners, update gate and restore drill.
	"backupstatus":            true,
	"acknowledgebackupbanner": true,
	"setbackupupgradegate":    true,
	"verifybackupnow":         true,
	// Authorized native→server import transport (apple ADR-0003 §1/§3,
	// POWERTOOLS-6B): the Admin Session tier the loopback bearer authenticates as
	// — only the native Companion authority can register a source token or import.
	"registerimportsource": true,
	"importmanagedfile":    true,
	// Encrypted-Library key model: operator-only key
	// provisioning + Sealed/Unsealed lifecycle — a Console operation class like
	// the other Library management mutations.
	"provisionencryptedlibrary": true,
	"unsealencryptedlibrary":    true,
	"sealencryptedlibrary":      true,
	"rewrapencryptedlibrary":    true,
	// CORE-3837: PIN enroll / unlock / remove for an Encrypted Library.
	"enrolllibrarypin":       true,
	"unlocklibrarywithpin":   true,
	"removelibrarypin":       true,
	"encryptedlibrarystatus": true,
	// Plugins + server config (§4)
	"consoleconfig":                true,
	"setconsoleconfig":             true,
	"setserverdefaulttheme":        true, // CORE-1178
	"setpluginactive":              true,
	"uninstallplugindata":          true,
	"pluginconfig":                 true,
	"setpluginconfig":              true,
	"pluginworker":                 true,
	"approvepluginpermission":      true,
	"setpluginoutboundorigin":      true,
	"setpluginlocaloutboundorigin": true,
	"setpluginupdatesource":        true,
	"runpluginlifecycleaction":     true,
	"pluginregistries":             true,
	"fetchpluginregistrykeys":      true,
	"plugincatalog":                true,
	"plugindiagnostics":            true,
	"setpluginregistries":          true,
	"installpluginfromcatalog":     true,
	"sideloadplugin":               true,
	"removeinstalledplugin":        true,
	"rollbackplugin":               true,
	"applystagedplugins":           true,
	"setscrapercredential":         true,
	"validatescrapercredential":    true,
	"disablescrapercredential":     true,
	// Opt-in update awareness (ADR-0013 §7 — Console operation class)
	"updatestatus": true,
	// Profiles & access — CRUD + policies (§4)
	"createprofile":           true,
	"updateprofile":           true, // own track preferences only: ownTrackPreferenceWrite (CORE-1937)
	"reorderprofiles":         true,
	"setprofileavatar":        true,
	"setprofilelibraries":     true,
	"setplayerwalkup":         true,
	"playercontrollers":       true,
	"playerprofiles":          true,
	"setplayercontrollers":    true,
	"setcertificationceiling": true,
	"accessschedule":          true,
	"setaccessschedule":       true,
	// Parental extension pre-authorization toggle (ADR-0039 §2.4 — a managed
	// Profile policy an adult sets in the Console/Manager, like the schedule).
	"setextensionpreauthorization": true,
	// My-Data operator-delete + managed-Profile guardian path (ADR-0036
	// §2.5/§2.6): the Console parallel to the self-service deleteMyEngagement.
	"operatordeleteprofiledata": true,
	// Owner transfer: move the single owner flag between adult
	// Profiles. Admin-Session-gated Console op.
	"transferprofileowner": true,
	// Scoped API keys + admin tokens (§4 Profiles & access / Operations)
	"apikeys":        true,
	"createapikey":   true,
	"revokeapikey":   true,
	"apitokens":      true,
	"createapitoken": true,
	"revokeapitoken": true,
	// Operations — jobs, schedules, HW transcode, backups (§4)
	"jobs":                true,
	"job":                 true,
	"jobevents":           true,
	"operationsgovernor":  true,
	"governorstate":       true,
	"runjob":              true,
	"runeventscompaction": true,
	"jobcancel":           true,
	"jobretry":            true,
	"schedules":           true,
	"updateschedule":      true,
	"transcodeconfig":     true,
	"settranscodeconfig":  true,
	"backup":              true,
	"backuphistory":       true,
	"verifybackup":        true,
	"purgetrash":          true,
	// Server filesystem enumeration/root registration is an Admin-Session
	// surface: manager role alone must not list host paths.
	"browseserverfolders": true,
	"pathpicker":          true,
	"addpathpickerroot":   true,
	// Retention rules: Console-authored leaving-soon rules.
	"retentionrules":      true,
	"createretentionrule": true,
	"updateretentionrule": true,
	"deleteretentionrule": true,
	// Operations — live sessions dashboard + kill (§4)
	"livesessions":          true,
	"hostmetrics":           true,
	"playhistory":           true,
	"playstats":             true,
	"playbackstalls":        true,
	"playbackstallanalysis": true,
	"terminatesession":      true,
	// Operations — device-key revocation propagation
	"revokedevice": true,
	// Device administration — list + revoke-all
	"devices":                  true,
	"revokealldevices":         true,
	"setdevicerole":            true,
	"setdeviceplayerbinding":   true,
	"cleardeviceplayerbinding": true,
	// Operations — remote access / watcher / ingest status (§4 server settings
	// + §5 real-time monitoring)
	"remoteaccess":                  true,
	"setremoteaccessportmapping":    true,
	"checkremoteaccessreachability": true,
	"watcherstatus":                 true,
	// Scrobble eligibility: per-Library opt-in is an
	// operator decision, gated like the other Library/Console mutations.
	"setscrobbleeligibility": true,
	// Scrobble diagnostic status (ADR-0098 area 7, MUSIC-7): the dead-letter +
	// skip feeds expose cross-Profile ids, so the read is an Admin-Session
	// operator surface — the same tier as setScrobbleEligibility above.
	"scrobblestatus": true,
	// Migration wizard (ADR-0037; self-declared §4 Console mutation class)
	"importers":    true,
	"runimport":    true,
	"importstatus": true,
	// First-scan estimate (OPS-4, ADR-0013 §2 — Console / first-run setup flow)
	"scanestimate": true,
	// Library Health Dashboard (ADR-0042 §2.1 — Admin Session)
	"libraryhealth":                      true,
	"libraryhealthissues":                true,
	"libraryhealthitems":                 true,
	"libraryduplicategroups":             true,
	"bulkrescanunmatched":                true,
	"bulktrashbroken":                    true,
	"bulkmergeduplicates":                true,
	"bulkrescrapescrapefailures":         true,
	"bulkfetchmissingartwork":            true,
	"bulkrescanunmatchedselected":        true,
	"bulktrashbrokenselected":            true,
	"bulkrescrapescrapefailuresselected": true,
	"bulkfetchmissingartworkselected":    true,
	"bulkmergeduplicatesselected":        true,
	// Precomputed playback rendition cache (ADR-0057 — operator-only cache
	// controls: health snapshot, explicit generation, budget eviction)
	"playbackrenditioncache":       true,
	"precomputeplaybackrenditions": true,
	"evictplaybackrenditioncache":  true,
	// Full metadata JSON export (ADR-0005 §5 — operator portability, Admin Session)
	"metadataexport": true,
	// Console Enrichment panel (ADR-0041 #107 — Admin Session)
	"libraryindexstatus":   true,
	"pendingaitagqueue":    true,
	"acceptpendingaitag":   true,
	"rejectpendingaitag":   true,
	"setlibraryaiindexing": true,
	// Skip-segment detection per-Library toggle (ENR-7, ADR-0048 Decision
	// 3/6 — Admin Session, the same tier as setLibraryAIIndexing).
	"skipdetectionenabled":    true,
	"setskipdetectionenabled": true,
	// Sonic analysis per-Library toggle (CORE-3073), same tier.
	"sonicanalysisenabled":    true,
	"setsonicanalysisenabled": true,
	"preplayclips":            true, // CORE-1701: the Owner's pre-play clip list
	"setpreplayclips":         true,
}

// scopedFields are the top-level fields that need an authenticated session
// scope before execute runs. Everything but serverInfo: unknown fields fail
// as "unsupported query" without touching auth. It is the union of
// queryFields and mutationFields, assembled at init so the auth gate stays
// identical to the pre-split single map.
var scopedFields = map[string]bool{}

func init() {
	// The capability runtime-gating control surface is registered
	// here, BEFORE scopedFields is assembled, so its fields participate in the
	// auth gate and schema manifest. On an App Store binary (beamfall_appstore)
	// the registration is a no-op: the control fields are never added to the
	// registries, so they are not advertised in the manifest and are rejected as
	// unknown top-level fields — not advertised, not reachable (invariant 8).
	registerCapabilityControlFields()
	registerQBittorrentFields()
	registerLiveSourceConfigFields()
	registerJellyfinCompatFields()
	registerAgentAPIFields()
	for name := range queryFields {
		scopedFields[name] = true
	}
	for name := range mutationFields {
		if scopedFields[name] {
			panic("graph: field classified as both query and mutation: " + name)
		}
		scopedFields[name] = true
	}
	// Every Console (admin-tier) field must also be a known scoped field — its
	// tier classification is orthogonal to its read/write effect class.
	for name := range adminFields {
		if !scopedFields[name] {
			panic("graph: adminFields lists unknown scoped field: " + name)
		}
	}
	// A role-gated field with no scope classification was not registered on
	// this build (an App Store binary). Drop its dispatch entry too, so the
	// parser rejects it as an unknown top-level field and agentCatalog does not
	// advertise it, rather than leaving it to fail later at the role check.
	for name, handler := range fieldHandlerRegistry {
		if handler.roleGate != rolePublic && !scopedFields[name] {
			delete(fieldHandlerRegistry, name)
		}
	}
}

func requiresScope(fields map[string]bool) bool {
	for name := range fields {
		handler, ok := fieldHandlerRegistry[name]
		if ok && scopedFields[name] && handler.roleGate&roleSession != 0 {
			return true
		}
	}
	return false
}

// unknownTopLevelFields returns the sorted requested top-level fields (H23-C)
// that the dispatcher does not recognize — neither serverInfo nor a scope-
// registry entry. An empty result means every requested top-level field is
// known. The client audit (apple-ui, android-ui, core internal/web; the
// beamfall-web marketing site never calls /api/graphql) confirmed no shipped
// client sends a top-level field outside this set, so rejecting unknowns is
// safe to enable wholesale.
func unknownTopLevelFields(fields map[string]bool) []string {
	var unknown []string
	for name := range fields {
		if name == "serverinfo" || scopedFields[name] {
			continue
		}
		unknown = append(unknown, name)
	}
	slices.Sort(unknown)
	return unknown
}

// UnknownTopLevelFields exposes the dispatcher's unknown-field verdict so
// conformance can assert that a field is not reachable on a given build (e.g. the
// capability-control surface on an App Store binary, ADR-0124 §5 / invariant 8).
func UnknownTopLevelFields(fields map[string]bool) []string {
	return unknownTopLevelFields(fields)
}

// MutationFields returns the sorted lowercased names of every scoped
// top-level field that writes or commands state. It is the source of truth
// for the action-completeness conformance gate (every mutation must have a
// behavior test).
func MutationFields() []string {
	names := make([]string, 0, len(mutationFields))
	for name := range mutationFields {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// SchemaField is one entry in the committed schema manifest (H23-A): a
// top-level GraphQL field with its effect class and required authorization
// tier, both derived from the dispatcher's own registries.
type SchemaField struct {
	// Field is the lowercased top-level field name (topLevelFields normalization).
	Field string `json:"field"`
	// Effect is "read" (queryFields) or "write" (mutationFields). serverInfo, the
	// one unauthenticated field, is "read".
	Effect string `json:"effect"`
	// Tier is the required authorization tier: "public" (serverInfo only),
	// "admin" (adminFields — the ADR-0007 §4 Console mutation class), or
	// "session" (any other scoped field; finer manager-role gating is a
	// dispatcher-runtime concern not declared in these registries). A field
	// keeps its declared tier when the dispatcher grants a narrower runtime
	// exception: updateProfile stays "admin", although a session may write its
	// own Profile's audioLanguages, subtitleLanguages, subtitleMode and
	// preferSDH without an Admin Session (CORE-1937, ownTrackPreferenceWrite).
	Tier string `json:"tier"`
}

// SchemaManifest returns every dispatchable top-level field with its effect
// class and required tier, sorted by name — the committed source-of-truth
// artifact (H23-A). It is generated from queryFields/mutationFields/adminFields
// + the serverInfo exception, so the manifest can never silently diverge from
// what execute() actually dispatches and gates: the conformance gate
// regenerates this and byte-compares against the committed JSON.
func SchemaManifest() []SchemaField {
	fields := make([]SchemaField, 0, len(scopedFields)+1)
	tier := func(name string) string {
		if adminFields[name] {
			return "admin"
		}
		return "session"
	}
	// serverInfo is the single unauthenticated field (see scopedFields comment).
	fields = append(fields, SchemaField{Field: "serverinfo", Effect: "read", Tier: "public"})
	for name := range queryFields {
		fields = append(fields, SchemaField{Field: name, Effect: "read", Tier: tier(name)})
	}
	for name := range mutationFields {
		fields = append(fields, SchemaField{Field: name, Effect: "write", Tier: tier(name)})
	}
	slices.SortFunc(fields, func(a, b SchemaField) int {
		return strings.Compare(a.Field, b.Field)
	})
	return fields
}

type request struct {
	Query         string         `json:"query"`
	OperationName string         `json:"operationName,omitempty"`
	Variables     map[string]any `json:"variables,omitempty"`
}

type response struct {
	Data                 map[string]any             `json:"data,omitempty"`
	Errors               []graphError               `json:"errors,omitempty"`
	Extensions           *GraphQLResponseExtensions `json:"extensions,omitempty"`
	authorizationRefused bool                       `json:"-"`
	// refusalStatus, when set, is the HTTP status a scope refusal raised
	// during dispatch answers with in place of 200.
	refusalStatus      int                                   `json:"-"`
	privilegedOutcomes map[string]observability.AuditOutcome `json:"-"`
	// privilegedActors names, per privileged occurrence response key, the
	// actor whose scope that occurrence was authorized or run under: a
	// switchProfile earlier in the batch changes it (CORE-1937).
	privilegedActors map[string]observability.AuditActor `json:"-"`
}

// GraphQLResponseExtensions is the optional top-level GraphQL extensions object.
type GraphQLResponseExtensions struct {
	QueueAdds []QueueAddReceipt `json:"queueAdds,omitempty"`
}

// QueueAddReceipt identifies one committed queueAdd by its response key.
type QueueAddReceipt struct {
	ResponseKey string        `json:"responseKey"`
	MediaID     store.MediaID `json:"mediaID"`
	Position    *int          `json:"position,omitempty"`
}

type wireResponse struct {
	Data       *map[string]any            `json:"data,omitempty"`
	Errors     []graphError               `json:"errors,omitempty"`
	Extensions *GraphQLResponseExtensions `json:"extensions,omitempty"`
}

func (r response) wire() wireResponse {
	wire := wireResponse{Errors: r.Errors, Extensions: r.Extensions}
	if r.Data != nil {
		data := r.Data
		wire.Data = &data
	}
	return wire
}

// MarshalJSON distinguishes an intentionally empty successful data object
// (all selections excluded by directives) from an errors-only mutation, whose
// data member must be absent.
func (r response) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.wire())
}

type graphError struct {
	Message string `json:"message"`
	// Path names the top-level field this error belongs to in a partial
	// response. Whole-response errors and errors-only mutations omit it.
	Path []string `json:"path,omitempty"`
	// Extensions.Code is one of the closed ErrorCodes vocabulary (§7);
	// error_codes.go owns the mapping.
	Extensions graphErrorExtensions `json:"extensions"`
}

func writeGraphError(w http.ResponseWriter, status int, code ErrorCode, message string) {
	writeJSON(w, status, response{Errors: []graphError{newGraphError(code, message)}})
}

const maxPooledJSONBufferBytes = 256 << 10

var graphJSONBufferPool = sync.Pool{
	New: func() any {
		return new(bytes.Buffer)
	},
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	if resp, ok := value.(response); ok {
		value = resp.wire()
	}
	buf := graphJSONBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= maxPooledJSONBufferBytes {
			buf.Reset()
			graphJSONBufferPool.Put(buf)
		}
	}()
	if err := json.NewEncoder(buf).Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
