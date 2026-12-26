// Package store owns catalog state and typed read methods.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

var (
	// ErrPairingCodeExists means a pairing code collision occurred.
	ErrPairingCodeExists = errors.New("pairing code already exists")
	// ErrPairingCodeInvalid means the pairing code is missing, expired, or consumed.
	ErrPairingCodeInvalid = errors.New("pairing code invalid")
	// ErrPairingCodeRoleMismatch means the pairing code does not grant the required role.
	ErrPairingCodeRoleMismatch = errors.New("pairing code role mismatch")
	// ErrClosed means the store was closed; no operation may silently succeed afterwards.
	ErrClosed = errors.New("store is closed")
	// ErrProfileDisabled means the Profile refuses new sessions and enrollment.
	ErrProfileDisabled = errors.New("profile is disabled")
	// ErrBeamHandoffInvalid means a Beam handoff token is missing, expired, consumed, or otherwise unusable.
	ErrBeamHandoffInvalid = errors.New("beam handoff token invalid")
	// ErrSessionProfileFixed means the session is fixed to one Profile and may
	// never be rebound in place (CORE-3618, C3).
	ErrSessionProfileFixed = errors.New("fixed session cannot switch profiles")
	// ErrSessionReplaced means the caller's replaces session ID is not the
	// Device's current session (CORE-3618, C2).
	ErrSessionReplaced = errors.New("session has been replaced")
)

// ProfileEntryAttemptAction is the auth_attempt action shared by in-place
// switchProfile and POST /api/device/session entry-PIN checks (CORE-3618, C2).
const ProfileEntryAttemptAction = "profile-entry"

// ProfileEntryBackoff is the exponential-backoff policy shared by switchProfile
// and POST /api/device/session entry-PIN checks.
var ProfileEntryBackoff = AuthBackoff{
	Window:       5 * time.Minute,
	FreeAttempts: 5,
	BaseDelay:    2 * time.Second,
	MaxDelay:     5 * time.Minute,
}

// ProfileEntryAttemptKey names the per-(Profile, Device) throttle lane for
// entry-PIN attempts, independent of session ID.
func ProfileEntryAttemptKey(profile ProfileID, device DeviceID) string {
	return string(profile) + ":" + string(device)
}

// ProfileEntryGlobalAttemptKey names the per-Profile throttle lane shared by
// every Device, so rotating Devices cannot reset a PIN guess budget. The
// "profile:" prefix cannot collide with a "<profile>:<device>" lane.
func ProfileEntryGlobalAttemptKey(profile ProfileID) string {
	return "profile:" + string(profile)
}

// ProfileEntryAttemptKeys is every lane a PIN attempt from a Device must
// reserve: the per-(Profile, Device) lane and the global per-Profile lane.
func ProfileEntryAttemptKeys(profile ProfileID, device DeviceID) []string {
	return []string{ProfileEntryAttemptKey(profile, device), ProfileEntryGlobalAttemptKey(profile)}
}

// ValidationError rejects a caller-supplied value or reference: a bad
// argument, a missing required field, or an unknown row the caller named.
// The message is stable and safe to surface to clients verbatim — internal
// failures (SQL errors, I/O) must never use this type.
type ValidationError string

func (e ValidationError) Error() string { return string(e) }

// LibraryID is a stable Library identifier.
type LibraryID string

// ProfileID is a stable Profile identifier.
type ProfileID string

// ProfileOwnerID is the random, immutable offline-ownership identity assigned
// to a Profile at creation and never given to another Profile (CORE-3618, C1).
type ProfileOwnerID string

// SessionID is a stable Session identifier.
type SessionID string

// DeviceID is a stable Device identifier.
type DeviceID string

// MediaID is a stable Media identifier.
type MediaID string

// Library is a top-level set of folders bound to one optional Plugin.
type Library struct {
	ID           LibraryID
	Title        string
	PluginID     *string
	IsRestricted bool
	// PreviewClips is the per-Library preview-clip generation toggle;
	// default ON.
	PreviewClips bool
	// AIIndexing is the per-Library AI-indexing opt-out; default ON.
	// When false, the Enrichment Plugin must not index this Library's Media, so
	// semantic search is never available for it.
	AIIndexing bool
	// ShowOnHome is the per-Library Home surfacing policy; default ON. When
	// false, aggregate Source queries marked as Home queries (SourceQuery.Home)
	// skip this Library. Navigation, the Library's own Sections, search and
	// every other aggregate feed are unaffected.
	ShowOnHome bool
	// WatchHistory is the per-Library watch history policy; default ON. When
	// false, plays of this Library's Media are not recorded (CORE-5034).
	WatchHistory bool
	// FamilyScope is the plugin-declared Library family scope chosen at
	// creation: opaque plugin data core stores verbatim and
	// never interprets. Empty means no scope was chosen — the plugin's default
	// per-file behavior. Identification reads it to fix classification
	// deterministically for the Library.
	FamilyScope string
	// MinFileSize is the per-Library minimum file size in bytes; a scan leaves
	// out any file smaller than this, as a partial or junk download. Zero, the
	// default, means no minimum: every size is indexed.
	MinFileSize int64
	// FollowExternalSymlinks opts a Library in to following symlinked folders
	// whose resolved targets lie outside the resolved Library root (CORE-5153).
	// Default OFF.
	FollowExternalSymlinks bool
	// Custodial is the backing-model axis: false is a Scanned
	// Library (it indexes the operator's own files on disk; a vanished
	// fingerprint goes missing, never deleted), true is a Custodial Library —
	// Beamfall holds the canonical copy itself. A Custodial Library carries a
	// durability contract: losing a fingerprint is data loss, not a
	// health-report missing, so its trashed Media are never hard-purged
	// (PurgeTrashedBefore exempts them; invariant #6). Default false makes
	// every existing Library Scanned. Orthogonal to Encrypted.
	Custodial bool
	// Encrypted marks the at-rest encryption regime active for this Library
	// (ADR-0045 §2.2-2.3). ENC-1 models the attribute and the invariants it
	// implies only; the key model (ENC-2: DEK/KEK/Recovery Key) and at-rest
	// cipher (ENC-3: SQLCipher) land in later tickets — no crypto here. Default
	// false leaves every existing Library not-encrypted. Orthogonal to
	// Custodial; the two compose (Photo Backup = Custodial + Encrypted).
	Encrypted bool
	// Icon is the owner's choice from the Library icon vocabulary. Empty means
	// no choice: the Library follows the default for its media classes (see
	// EffectiveIcon).
	Icon string
}

// Profile is the user-facing Profile selected by a client session.
type Profile struct {
	ID ProfileID
	// OwnerID is the immutable random ownership identifier set when the Profile
	// is created and never reused across Profiles (CORE-3618, C1).
	OwnerID ProfileOwnerID
	Name    string
	Kind    ProfileKind
	Library []LibraryID
	// MaxConcurrentStreams caps the Profile's simultaneous streams; nil means
	// unlimited (stored as NULL).
	MaxConcurrentStreams *int
	// TranscodeAllowed gates the server HLS transcode rung: false
	// means playbackInfo only ever offers direct play.
	TranscodeAllowed bool
	// Disabled hides the Profile from pickers and refuses new sessions;
	// engagement history is preserved untouched.
	Disabled bool
	// AudioLanguages is the ordered audio-track language preference list.
	AudioLanguages []string
	// SubtitleLanguages is the ordered subtitle-track language preference list.
	SubtitleLanguages []string
	// SubtitleMode selects the subtitle policy for track pre-selection.
	SubtitleMode SubtitleMode
	// PreferSDH prefers SDH/hearing-impaired subtitle tracks when available.
	PreferSDH bool
	// CertificationCeilings are the Profile's per-plugin certification
	// ceilings: Media in the plugin's Libraries ranked above
	// the ceiling on the plugin's ordered scale is filtered from this
	// Profile's reads server-side.
	CertificationCeilings []ProfileCertificationCeiling
	// CreatedAtMs is the Profile's creation wall-clock time in epoch ms;
	// 0 for Profiles predating migration 0069 (seeded or
	// pre-0069 rows).
	CreatedAtMs int64
	// IsOwner marks the single owner Profile — the only
	// Profile permitted to open an Admin Session. At most one Profile holds it
	// (single-owner invariant); the flag is movable via SetProfileOwner.
	IsOwner bool
	// IntegrationSignIn is the explicit per-Profile opt-in for the weaker,
	// non-enrolled integration Session kind. It defaults off.
	IntegrationSignIn bool
	// RemoteMaxBitrate caps this Profile's playback, in bits per second,
	// when the request does not come from the LAN. 0 means no per-Profile
	// cap; the server-wide remote cap still applies.
	RemoteMaxBitrate int
	// WalkUpEnabled allows a player-bound display Session to browse and play
	// under this Player Profile's Library access list (ADR-0240 D7). Default false.
	WalkUpEnabled bool
}

// ProfileCertificationCeiling pins a Profile's ceiling on one plugin's
// ordered certification scale. AllowUnrated overrides the fail-closed
// default that blocks unrated Media under a ceiling. FilterVisibility
// sets the visibility mode for blocked Media: "hide" (default, absent
// from browse) or "locked" (visible-but-unplayable, byte gate denied).
type ProfileCertificationCeiling struct {
	PluginID         string
	Ceiling          string
	AllowUnrated     bool
	FilterVisibility string
}

// ProfileKind describes a Profile's policy class.
type ProfileKind string

const (
	// ProfileAdult can reveal restricted Libraries when the session has passed the PIN gate.
	ProfileAdult ProfileKind = "adult"
	// ProfileManaged has no reveal path.
	ProfileManaged ProfileKind = "managed"
	// ProfilePlayer is a satellite display policy class with no reveal path, no PIN,
	// no picker presence, and fixed kind (ADR-0240 D1).
	ProfilePlayer ProfileKind = "player"
)

// SubtitleMode is the closed subtitle-policy vocabulary for track pre-selection.
type SubtitleMode string

const (
	// SubtitleModeOff never pre-selects a subtitle track.
	SubtitleModeOff SubtitleMode = "off"
	// SubtitleModeSmart enables subtitles when the audio language misses the preference list.
	SubtitleModeSmart SubtitleMode = "smart"
	// SubtitleModeForcedOnly pre-selects forced subtitle tracks only.
	SubtitleModeForcedOnly SubtitleMode = "forced-only"
	// SubtitleModeAlways always pre-selects a subtitle track.
	SubtitleModeAlways SubtitleMode = "always"
)

func validSubtitleMode(mode SubtitleMode) bool {
	switch mode {
	case SubtitleModeOff, SubtitleModeSmart, SubtitleModeForcedOnly, SubtitleModeAlways:
		return true
	}
	return false
}

// ProfileSettings is a partial Profile policy write: nil fields are left
// unchanged. MaxConcurrentStreams 0 clears the cap back to unlimited
// (stored NULL); an empty language list clears that preference list.
type ProfileSettings struct {
	Name                 *string
	Kind                 *ProfileKind
	MaxConcurrentStreams *int
	TranscodeAllowed     *bool
	Disabled             *bool
	AudioLanguages       *[]string
	SubtitleLanguages    *[]string
	SubtitleMode         *SubtitleMode
	PreferSDH            *bool
	IntegrationSignIn    *bool
	RemoteMaxBitrate     *int
}

func (settings ProfileSettings) empty() bool {
	return settings.Name == nil &&
		settings.Kind == nil &&
		settings.MaxConcurrentStreams == nil &&
		settings.TranscodeAllowed == nil &&
		settings.Disabled == nil &&
		settings.AudioLanguages == nil &&
		settings.SubtitleLanguages == nil &&
		settings.SubtitleMode == nil &&
		settings.PreferSDH == nil &&
		settings.IntegrationSignIn == nil &&
		settings.RemoteMaxBitrate == nil
}

func (settings ProfileSettings) validate() error {
	if settings.Name != nil && strings.TrimSpace(*settings.Name) == "" {
		return ValidationError("profile name is required")
	}
	if settings.Kind != nil && *settings.Kind != ProfileAdult && *settings.Kind != ProfileManaged && *settings.Kind != ProfilePlayer {
		return ValidationError("profile kind must be adult, managed, or player")
	}
	if settings.MaxConcurrentStreams != nil && *settings.MaxConcurrentStreams < 0 {
		return ValidationError("maxConcurrentStreams must be non-negative")
	}
	if settings.RemoteMaxBitrate != nil {
		if err := ValidateRemoteMaxBitrate(*settings.RemoteMaxBitrate); err != nil {
			return err
		}
	}
	if settings.SubtitleMode != nil && !validSubtitleMode(*settings.SubtitleMode) {
		return ValidationError("subtitleMode must be off, smart, forced-only, or always")
	}
	for _, list := range []*[]string{settings.AudioLanguages, settings.SubtitleLanguages} {
		if list == nil {
			continue
		}
		for _, language := range *list {
			if strings.TrimSpace(language) == "" {
				return ValidationError("language entries cannot be empty")
			}
		}
	}
	return nil
}

// SessionKind is the closed authorization posture of a Session.
type SessionKind string

const (
	SessionKindEnrolled    SessionKind = "enrolled"
	SessionKindIntegration SessionKind = "integration"
)

// IntegrationScope is the closed compat authority vocabulary.
type IntegrationScope string

const (
	IntegrationScopeRead    IntegrationScope = "compat.read"
	IntegrationScopeRefresh IntegrationScope = "compat.refresh"
	// IntegrationScopeSetup marks the bounded admin setup session. Only the
	// admin setup sign-in may hold it: CreateIntegrationSession ties it to the
	// owner Profile, the admin throttle lane and IntegrationSetupTTL.
	IntegrationScopeSetup IntegrationScope = "compat.setup"
)

// IntegrationSetupTTL is the longest life of an admin setup Session.
const IntegrationSetupTTL = 15 * time.Minute

// ErrSessionNotFound reports that no session exists for the requested ID.
var ErrSessionNotFound = errors.New("session not found")

// ErrSessionExpired reports that the request's session has expired.
var ErrSessionExpired = errors.New("session expired")

// ErrDeviceNotFound reports that a Device lookup did not find its record.
var ErrDeviceNotFound = errors.New("device not found")

// IntegrationSetupAttemptKey names the throttle lane of an admin setup
// sign-in for the owner Profile.
func IntegrationSetupAttemptKey(owner ProfileID) string {
	return "admin:" + string(owner)
}

// Session is the server-side authorization context for a Profile.
type Session struct {
	ID                SessionID
	DeviceID          DeviceID
	ProfileID         ProfileID
	Kind              SessionKind
	IntegrationScopes []IntegrationScope
	Revealed          bool
	ExpiresAt         time.Time
	// AdminUntil is the Admin Session window stamped on this session.
	// Zero means no admin authorization; a
	// future timestamp means the session may invoke Console operations until
	// then. Orthogonal to the device's Role and the session's Reveal state.
	AdminUntil time.Time
	// ProfileFixed marks a session issued by POST /api/device/session whose
	// Profile binding is immutable for the life of the session (CORE-3618, C3).
	ProfileFixed bool
}

func validIntegrationScope(scope IntegrationScope) bool {
	return scope == IntegrationScopeRead || scope == IntegrationScopeRefresh || scope == IntegrationScopeSetup
}

func encodeIntegrationScopes(scopes []IntegrationScope) (string, error) {
	if len(scopes) == 0 {
		return "", ValidationError("integration session scopes are required")
	}
	seen := map[IntegrationScope]bool{}
	encoded := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if !validIntegrationScope(scope) {
			return "", ValidationError("unknown integration session scope")
		}
		if seen[scope] {
			continue
		}
		seen[scope] = true
		encoded = append(encoded, string(scope))
	}
	return strings.Join(encoded, ","), nil
}

func decodeIntegrationScopes(encoded string) ([]IntegrationScope, error) {
	if encoded == "" {
		return nil, errors.New("integration session scopes are missing")
	}
	parts := strings.Split(encoded, ",")
	scopes := make([]IntegrationScope, 0, len(parts))
	for _, part := range parts {
		scope := IntegrationScope(part)
		if !validIntegrationScope(scope) {
			return nil, errors.New("unknown integration session scope")
		}
		scopes = append(scopes, scope)
	}
	return scopes, nil
}

// Device is an enrolled client device.
type Device struct {
	ID                      DeviceID
	Name                    string
	Role                    DeviceRole
	DistributionClass       DeviceDistributionClass
	Surface                 DeviceSurface
	SecretHash              string
	Revoked                 bool
	PlayerProfileID         ProfileID
	PlayerDisplayName       string
	PlayerBindingGeneration int
	OIDCSubjectKey          string
}

// DeviceSurface is the persisted first-party client surface bound to a device.
// This store-owned subset mirrors the device surfaces in capabilities without
// importing that architecture leaf into store.
type DeviceSurface string

const (
	DeviceSurfaceCoreWebUI     DeviceSurface = "core-web-ui"
	DeviceSurfaceMacOSManager  DeviceSurface = "macos-manager"
	DeviceSurfaceIOSViewer     DeviceSurface = "ios-viewer"
	DeviceSurfaceIPadManager   DeviceSurface = "ipad-manager"
	DeviceSurfaceTVOSViewer    DeviceSurface = "tvos-viewer"
	DeviceSurfaceAndroidViewer DeviceSurface = "android-viewer"
)

// NormalizeDeviceSurface trims and validates a persisted device surface.
// Empty values retain the pre-rollout enrollment behavior by starting at the
// core-web-ui placeholder; a catalog-verified native handshake may bind that
// placeholder once to its native surface.
func NormalizeDeviceSurface(surface DeviceSurface) (DeviceSurface, error) {
	switch DeviceSurface(strings.TrimSpace(string(surface))) {
	case "", DeviceSurfaceCoreWebUI:
		return DeviceSurfaceCoreWebUI, nil
	case DeviceSurfaceMacOSManager:
		return DeviceSurfaceMacOSManager, nil
	case DeviceSurfaceIOSViewer:
		return DeviceSurfaceIOSViewer, nil
	case DeviceSurfaceIPadManager:
		return DeviceSurfaceIPadManager, nil
	case DeviceSurfaceTVOSViewer:
		return DeviceSurfaceTVOSViewer, nil
	case DeviceSurfaceAndroidViewer:
		return DeviceSurfaceAndroidViewer, nil
	default:
		return "", ValidationError("device surface is not a supported first-party surface")
	}
}

// DeviceRole describes the server-side capability class for an enrolled device.
type DeviceRole string

const (
	// DeviceRoleViewer is a playback-oriented client.
	DeviceRoleViewer DeviceRole = "viewer"
	// DeviceRoleManager can perform management and enrollment workflows.
	DeviceRoleManager DeviceRole = "manager"
)

// DeviceDistributionClass describes where an enrolled client binary may run.
type DeviceDistributionClass string

const (
	DeviceDistributionDirect   DeviceDistributionClass = "direct"
	DeviceDistributionAppStore DeviceDistributionClass = "appStore"
)

// NormalizeDeviceDistributionClass trims and validates class, defaulting an
// empty value to DeviceDistributionDirect; any value other than direct or
// appStore is rejected as a ValidationError.
func NormalizeDeviceDistributionClass(class DeviceDistributionClass) (DeviceDistributionClass, error) {
	switch DeviceDistributionClass(strings.TrimSpace(string(class))) {
	case "":
		return DeviceDistributionDirect, nil
	case DeviceDistributionDirect:
		return DeviceDistributionDirect, nil
	case DeviceDistributionAppStore:
		return DeviceDistributionAppStore, nil
	default:
		return "", ValidationError("device distribution class must be direct or appStore")
	}
}

// NarrowDeviceDistributionClass resolves claim against the enrolled session's
// distribution class: an empty claim keeps the session's class, otherwise the
// claim must normalize successfully and cannot widen an appStore session to
// direct (App Store distribution can only narrow toward itself, never relax).
func NarrowDeviceDistributionClass(session DeviceDistributionClass, claim string) (DeviceDistributionClass, error) {
	base, err := NormalizeDeviceDistributionClass(session)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(claim) == "" {
		return base, nil
	}
	requested, err := NormalizeDeviceDistributionClass(DeviceDistributionClass(claim))
	if err != nil {
		return "", err
	}
	if base == DeviceDistributionAppStore && requested != DeviceDistributionAppStore {
		return "", ValidationError("device distribution class cannot widen session")
	}
	return requested, nil
}

// MediaClass is the small fixed vocabulary of playback classes (ADR-0029:
// audio is the first non-video class; ADR-0043: image completes the set).
// Named by shape, never domain — "image" is the class, "Photo" is a plugin
// display label (invariant #1).
type MediaClass string

const (
	// MediaClassVideo resumes and renders video transport.
	MediaClassVideo MediaClass = "video"
	// MediaClassAudio never resumes (plays from the top) and counts plays
	// at the 80% threshold.
	MediaClassAudio MediaClass = "audio"
	// MediaClassImage is a still image: no duration, no timeline,
	// no transcode/HLS ladder, and none of the video/audio Generated Assets.
	// It is served as direct authenticated bytes, like a download.
	MediaClassImage MediaClass = "image"
)

// MutationSource is the provenance enum for descriptive-metadata writes
// (ADR-0041 §mutated_by): which agent last wrote title/summary/year to a
// Media row. The zero value is the empty string; readers treat "" and
// MutationSourceScan as equivalent (pre-migration rows and scan-imported rows).
type MutationSource string

const (
	// MutationSourceManual is a human free-text/bulk metadata edit — the
	// highest-precedence writer (the "user/manual" tier). A manual edit
	// auto-locks the field: nothing below it (identification, re-match, scan,
	// hydration, AI) may overwrite it.
	MutationSourceManual MutationSource = "manual"
	// MutationSourceLocal marks values a plugin read from sidecar files the
	// operator keeps beside the media. They are the operator's own curation, so
	// they rank above identification and read as locked; only a manual edit
	// outranks them. Releasing them (the sidecar went away) moves them to the
	// scan tier without clearing the values.
	MutationSourceLocal MutationSource = "local"
	// MutationSourceOperator means a human operator applied identification via
	// identifyApply (an explicit candidate choice) — the "identified" tier.
	MutationSourceOperator MutationSource = "operator"
	// MutationSourceScan means the title was derived from the filename by the
	// scanner — the "parsed" tier, the lowest-trust implicit assignment above
	// hydration.
	MutationSourceScan MutationSource = "scan"
	// MutationSourceHydrated marks plugin/tag entity-hydration fills — below
	// filename parse, above machine-derived (the "hydrated" tier).
	MutationSourceHydrated MutationSource = "hydrated"
	// MutationSourceAI marks machine-derived enrichment writes. It is the
	// lowest-precedence writer and must not clobber identified/user-authored
	// fields.
	MutationSourceAI MutationSource = "machine-derived"
)

func mutationSourceFromDB(source string) MutationSource {
	if source == "ai" {
		return MutationSourceAI
	}
	return MutationSource(source)
}

// metadataSourceRank is the total precedence order over metadata-field write
// sources: user/manual > local sidecar > identified > parsed > hydrated >
// machine-derived. A write of source S may overwrite a field last written by
// source T only when rank(S) >= rank(T); the provenance record of the winning
// source is authoritative over the legacy media.<field>_identified booleans.
// An empty/unknown source ranks as parsed — the same "" == scan reader rule the
// mutated_by column already uses (pre-migration and scan-imported rows).
// Library importers are behavioral-state-only and never write here; sidecar
// metadata read during a scan writes at the local tier.
func metadataSourceRank(source MutationSource) int {
	switch source {
	case MutationSourceManual:
		return 5
	case MutationSourceLocal:
		return 4
	case MutationSourceOperator:
		return 3
	case MutationSourceScan:
		return 2
	case MutationSourceHydrated:
		return 1
	case MutationSourceAI:
		return 0
	default:
		return 2 // "" / unknown == parsed (scan-equivalent)
	}
}

// Media is the core generic playable entity.
type Media struct {
	ID        MediaID
	LibraryID LibraryID
	Title     string
	// Summary is the identified descriptive summary ("" until identification
	// applies one — ADR-0003 §4).
	Summary string
	// Year is the identified release year (0 until identification applies one).
	Year            int
	DurationSeconds int
	// MultiPartDurationMillis is the scanned default Version's precise total.
	// Zero indicates that a precise grouped timeline has not been recorded.
	MultiPartDurationMillis int64 `json:"-"`
	Container               string
	Codec                   string
	Class                   MediaClass
	// VideoWidth/VideoHeight are the probed frame size in pixels; 0 for
	// audio-class Media or files scanned before probing captured dimensions.
	// The transcode ladder reads these to never advertise a rendition above
	// the source (ADR-0010 §8: honest ABR).
	VideoWidth  int
	VideoHeight int
	// MutatedBy records which agent last wrote descriptive metadata (title/
	// summary/year) — see MutationSource. "" means pre-migration or no
	// metadata has been written yet; treat as MutationSourceScan.
	MutatedBy MutationSource
}

// MediaMetadata is a partial descriptive-metadata write (manual
// identification, ADR-0003 §4): nil fields are left unchanged.
type MediaMetadata struct {
	Title   *string
	Summary *string
	Year    *int
	// SortTitle is the browse sort key. From a manual write "" clears it so
	// the item sorts by its title again; from a provider write "" retracts
	// only a sort title that same source tier supplied (see updateSortTitleTx).
	SortTitle *string
	// Source records who is making this write for provenance tracking. If
	// zero-value the store falls back to MutationSourceOperator (all
	// explicit identification writes are operator-initiated today).
	Source MutationSource
	// ClearLocks are field locks to clear in the same transaction as the write.
	ClearLocks []string
	// Identification-only manual tier edits, committed with the replacement.
	OperatorOrdinal *MediaOrdinal
	OrdinalActor    ProfileID
	ClearOrdinal    bool
	// Artwork maps an artwork slot to the source URL an identification will
	// fetch for it after the commit. Identification commits record each as a
	// pending artwork action in the same transaction; other writes ignore it.
	Artwork map[string]string
}

// ArtworkCandidate is one persisted scraped artwork alternative for a
// Media/slot pair. SourceURL is server-internal; clients receive preview URLs
// minted by API handlers instead of raw third-party URLs.
type ArtworkCandidate struct {
	ID        string
	MediaID   MediaID
	Slot      string
	SourceURL string
	PluginID  string
	ScraperID string
	Applied   bool
	CreatedAt time.Time
}

// MediaFile is the primary file backing one playable Media item.
type MediaFile struct {
	MediaID            MediaID
	Path               string
	ContentFingerprint string
	// VersionLabel names the Version (alternate encode) this file belongs to.
	// "" is the default Version — every single-file Media's lone
	// file. Files that share a (MediaID, VersionLabel) form one Version;
	// playback negotiates the best Version for the client before transcode.
	VersionLabel string
	// PartOrdinal orders the Parts of one Version into a single timeline
	// (0, 1, 2, …). 0 is the sole Part of a single-file Version.
	PartOrdinal int
	// PartRole is the Part's role in its Version (ADR-0045 amendment A.1):
	// "" for a primary or sequential-timeline Part, PartRoleMotion for the short
	// companion clip of a still at PartOrdinal 1, which no sequential timeline
	// includes.
	PartRole string
	// OSHash is the OpenSubtitles-style 64-bit content hash as a lowercase
	// 16-hex string; "" until a scan computes it.
	OSHash string
	// PHash is a 64-bit perceptual difference hash over one sampled frame,
	// same encoding; "" until a scan with frame extraction computes it.
	PHash      string
	MissingAt  time.Time
	LastSeenAt time.Time
	// SizeBytes and ModTime are the file's stat() size and modification time at
	// the scan that last hashed it (the cheap-triple scan fast-path). Zero means
	// "not recorded" and never matches a real stat.
	SizeBytes int64
	ModTime   time.Time
	// Device is the recorded stat_device (0 when unknown). Scans use it to tell
	// which files were last seen on the same drive.
	Device int64
}

// ImportMediaFile is a file-plane import request resolved by content identity.
type ImportMediaFile struct {
	LibraryID LibraryID
	Path      string
	Title     string
	Container string
	Codec     string
	Class     MediaClass
	// Year is the parser's best-guess release year; 0 when unknown. Written to
	// the media.year column with an identification-wins / empty-never-clobbers
	// CASE, mirroring Title.
	Year int
	// Summary is an import-supplied descriptive summary; "" when the scan/import
	// carries none. Written with the same per-field preservation CASE as Title
	// (ADR-0009 §8 / migration 0028 summary_identified): an identified or
	// otherwise-set summary is never clobbered by a re-scan, and an empty import
	// summary never erases a stored one. The launch importers leave
	// it "" (they import behavioral state, not metadata); the field lets a
	// scan-side sidecar reader fill a gap without a re-scan wiping it.
	Summary             string
	ContentFingerprint  string
	DurationSecondsHint int
	// KeepProbeFacts marks an import that ran no successful probe: when the
	// file is still the first Version's content, its duration, container,
	// codec and frame size stay as they are instead of taking this import's
	// path-derived placeholders. New files still take the placeholders.
	KeepProbeFacts bool
	// KeepParsedTitle preserves the title of an unchanged tagged file when
	// this pass only has a filename fallback.
	KeepParsedTitle bool
	// TagHydrationMarker identifies a successful, authoritative tag parse.
	// Replacing the bytes reopens hydration in the file import transaction.
	TagHydrationMarker string
	// VideoWidthHint/VideoHeightHint carry the probed frame size; 0 when the
	// probe was unavailable (re-scans without FFmpeg keep the stored values).
	VideoWidthHint  int
	VideoHeightHint int
	// OSHash and PHash carry scan-computed fingerprint hashes (MediaFile's
	// fields). Empty values never clobber stored ones — a re-scan on a
	// machine without FFmpeg must not erase an earlier phash.
	OSHash string
	PHash  string
	// SizeBytes and ModTime are the file's stat() size and modification time,
	// recorded so a later scan can recognise an unchanged file by the cheap
	// (path, size, mtime) triple and skip re-hashing (ADR-0009 identity is
	// unaffected — the skip only avoids recompute). Zero values mean "not
	// recorded" and never match a real stat.
	SizeBytes int64
	ModTime   time.Time
	// Streams and FontAttachments are the per-stream inventory captured at the
	// probe. When non-nil, the import full-replaces the stored
	// inventory for this content fingerprint (a re-probe is a full rescan, no
	// partial backfill); a nil slice (a probe-less re-scan) leaves the stored
	// inventory untouched, like the empty-never-clobbers hashes above.
	Streams         []MediaFileStream
	FontAttachments []MediaFileFontAttachment
	// Sidecars are the .srt/.vtt sidecar caption tracks discovered next to this
	// media file at scan. Same full-replace posture as
	// Streams/FontAttachments: a non-nil slice full-replaces the stored sidecar
	// rows for this content fingerprint (a re-scan refreshes — a removed sidecar
	// drops, a new one appears), a nil slice (the probe-less cheap-triple
	// fast-path) leaves the stored sidecars untouched.
	Sidecars []MediaFileSidecarCaption
	// Extra marks this Media as an Extra: a typed child file
	// (detected at scan by folder/suffix convention) that is excluded BY
	// DEFAULT from the discovery surfaces — browse Sources, continue-watching,
	// dedupe, and stats — while staying directly addressable. This is the
	// generic SHAPE bit (invariant #1): the specific extra TYPE (trailer, BTS,
	// deleted clip, …) is plugin display vocabulary, never stored in Core. An
	// import that does not decide the bit (ExtraFromPath unset: uploads,
	// managed imports and converts) never clears it: once set it stays set.
	Extra bool
	// ExtraFromPath marks an import whose Extra bit the scan decided from the
	// file's path. The stored bit then follows Extra both ways, so a rescan
	// repairs a stale classification (CORE-2189).
	ExtraFromPath bool
	// managedAdmission marks a managed import or convert, which refuses
	// duplicates at another path or in another library instead of repointing them.
	managedAdmission bool
	// legacyFingerprint is the full staging digest used for duplicate checks
	// during managed admission. Only ContentFingerprint is persisted.
	legacyFingerprint string
}

// ImportMediaFilePart is one file in a parser-confirmed Parts group. The scan
// parser supplies SourceOrdinal; storage normalizes it to zero-based
// MediaFile.PartOrdinal inside the default Version.
type ImportMediaFilePart struct {
	File          ImportMediaFile
	SourceOrdinal int
}

// mediaExcludeExtrasClause is the default-applied negative predicate that hides
// Extras from a discovery Source's `media m` scan. Append it to
// the WHERE of any Source that should exclude Extras by default (browse,
// all-items, search). An explicit "extras of X" read (MediaRelationsOf with
// MediaRelationExtraOf) does NOT use it, so Extras remain directly addressable.
// It is a const string with no bound parameters, so appending it never disturbs
// a query's positional argument list.
const mediaExcludeExtrasClause = ` AND m.extra = 0`

// mediaPresentClause excludes Media whose media_file rows are all marked
// missing on disk, while keeping Media with no media_file rows (for example
// metadata-only or live items). Like mediaExcludeExtrasClause, it carries no
// bound parameters and assumes the media table is aliased m.
const mediaPresentClause = ` AND (NOT EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id)
       OR EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = m.id AND f.missing_at_ms IS NULL))`

// MediaFileStream is one stream of a media file's per-stream inventory.
// The fields mirror ffmpeg.ProbeStream; scan maps the probe
// onto these so the store stays free of an ffmpeg import. Generic container
// shape, never domain vocabulary (invariant #1).
type MediaFileStream struct {
	Index           int
	Type            string
	Codec           string
	Profile         string
	Level           int
	Language        string
	Default         bool
	Forced          bool
	HearingImpaired bool
	VisualImpaired  bool
	Commentary      bool
	Channels        int
	ChannelLayout   string
	BitDepth        int
	ColorTransfer   string
	ColorPrimaries  string
	HDR10Plus       bool
	DoViProfile     int
	DoViBLCompatID  int
	// SampleAspectRatio and FieldOrder are a video stream's ffprobe SAR
	// ("32:27") and field order ("tt", "progressive"); "" when unreported.
	// Playback deinterlaces and squares pixels from them (CORE-0410).
	SampleAspectRatio string
	FieldOrder        string
	// SampleRate, EncoderDelaySamples, EncoderPaddingSamples and
	// DecodedSamples are an audio stream's gapless facts (CORE-1626); zero
	// when the stream declared none.
	SampleRate            int
	EncoderDelaySamples   int
	EncoderPaddingSamples int
	DecodedSamples        int64
}

// MediaFileFontAttachment is one muxed font attachment captured at scan:
// libass renders ASS subtitles with these fonts.
type MediaFileFontAttachment struct {
	Filename string
	MimeType string
}

// MediaFileSidecarCaption is one sidecar file discovered next to a media file
// at scan: an external sibling file, not a
// muxed stream, so it carries its own path instead of a stream index. RelPath
// is relative to the media file's directory.
//
// Kind is the closed, GENERIC sidecar-type discriminator (invariant #1):
// SidecarKindCaption (a .srt/.vtt subtitle — Format is the 'srt'|'vtt'
// vocabulary, served as WebVTT, with the Language/Forced/SDH player track hints
// parsed from the filename) or SidecarKindInteractive (a plugin-recognised
// interactive-control track — Format is the bare extension, served as raw
// bytes, with no caption hints). The type name and Kind value are shape words;
// which extensions map to the interactive kind is plugin-declared data, never
// named in Core.
type MediaFileSidecarCaption struct {
	RelPath  string
	Kind     string
	Format   string
	Language string
	Forced   bool
	SDH      bool
	// ManagedLibraryID is set on a managed sidecar (CORE-3103): a subtitle the
	// server stored under its own data directory for this Library, not beside
	// the media file. RelPath is then "managed/<name>" and names a member of
	// that Library's managed subtitle store. Empty for a scanned sidecar.
	ManagedLibraryID LibraryID
}

// Managed reports whether the caption is a server-managed sidecar.
func (c MediaFileSidecarCaption) Managed() bool { return c.ManagedLibraryID != "" }

// Sidecar kind values — the closed GENERIC discriminator on
// MediaFileSidecarCaption.Kind (invariant #1). Empty (the 0059 zero value /
// 0065 column DEFAULT) reads as caption.
const (
	// SidecarKindCaption is the 0059 subtitle sidecar: served as WebVTT with
	// language/forced/SDH track hints.
	SidecarKindCaption = "caption"
	// SidecarKindInteractive is the plugin-recognised interactive-control
	// sidecar: served as raw bytes, no caption hints.
	SidecarKindInteractive = "interactive"
)

// MediaFingerprints are the content-identity values the scrape engine
// substitutes into scraper templates ({oshash}, {phash}, {duration} —
// ADR-0027 D2 §7), read off the Media row and its primary file.
type MediaFingerprints struct {
	OSHash          string
	PHash           string
	DurationSeconds int
}

// SourceQuery describes a bounded manifest Source request.
type SourceQuery struct {
	Kind      string
	Limit     int
	Offset    int
	ProfileID ProfileID
	// Query narrows the all-items Source into an explicit in-archive search.
	// Empty keeps the ordinary unfiltered catalog feed.
	Query string
	// EntityKind scopes an "entity-items" query to one declared kind.
	EntityKind string
	// Layout holds the optional filters and sort of the requesting Section.
	Layout LayoutSourceOptions
	// SectionAddressed binds a keyword search to the declaring Section's Source.
	SectionAddressed bool
	// EntityFieldFilters AND-composes registered, Filterable Entity field
	// equality predicates for an "entity-items" query. Ignored by other kinds.
	EntityFieldFilters []EntityField
	// EntityBrowseRules gives each Library plugin's eligible sources by Entity
	// kind. The store applies the rules for the effective EntityKind wherever
	// it reads entity-items, including the Source a smart Collection decodes
	// (CORE-2779). Libraries without a rule keep their existing eligibility.
	EntityBrowseRules map[string]map[string][]EntityBrowseSource
	// EntityID scopes an "entity-media" query to one context Entity (the
	// detail view's entity); required for that kind, empty for the rest.
	EntityID EntityID
	// ExcludeEditionGroupOf, when non-empty, folds edition groups to one visible
	// representative and excludes the context Media's group before paging an
	// entity-media Source. Empty preserves plain Entity contents. Ignored by
	// other Source kinds.
	ExcludeEditionGroupOf MediaID
	// ExcludeExtras leaves Extras (the Extra bit or the Extra side of an
	// extra-of relation) out of an "entity-media" query, for discovery reads
	// such as relatedMedia (CORE-2506). Ignored by other kinds.
	ExcludeExtras bool
	// LibraryID restricts results to one Library (a library nav entry's
	// Sections); empty means every visible Library.
	LibraryID LibraryID
	// Home marks an aggregate request (empty LibraryID) as one rendered on
	// Home: Libraries whose ShowOnHome is off are left out. Ignored when
	// LibraryID is set, so a hidden Library's own Sections are unaffected.
	Home bool
	// FieldFilters narrows the catalog feeds ("all-items",
	// "recently-added") by equality/range on plugin-declared Media field
	// values. The wire shape is the smallest backward-compatible one:
	// strings stay text equality, numbers and booleans stay typed equality,
	// and range objects use gte/lte. Ignored on every other kind — the
	// engagement and entity feeds carry their own scope, per the plugin
	// contract's filterable-source rule.
	FieldFilters map[string]any
	// EntityFilter narrows the catalog feeds to Media holding a relation row
	// from one named entity (declared kind + stored title) in a visible
	// Library. A missing entity — or one hidden behind the Reveal contract —
	// yields an empty feed, never an error (hidden and missing stay
	// indistinguishable). Ignored on every other kind, like FieldFilters.
	EntityFilter *EntityFilter
	// RollUp lists an "all-items" Media that sits in a nested container
	// hierarchy as its top container instead, not the member.
	// Nil lists every Media as itself. Ignored on every other kind.
	RollUp *ContainerRollUp
	// Seed parameterizes the "random" Source kind: the same seed yields the
	// same shuffle order across calls. Empty is a valid seed; ignored on every
	// other kind.
	Seed string
	// Value selects the band of a valued predicate Source:
	// the "resume-progress" band ("in-progress") or the "availability" band
	// ("archived"/"streamed-provisional"/"not-downloaded"). An unrecognized
	// value yields an empty feed (never an error), like a missing entity.
	// Ignored on every other kind.
	Value string
	// Played narrows the "recently-played" and "most-played" kinds by text and
	// last-played time (History search, CORE-3333). Ignored on every other kind.
	Played PlayedFilter
}

// ContainerRollUp names the plugin-declared relations an "all-items" feed
// climbs to list a Media as its top container: MemberRelations link a
// container Entity to a Media it holds, ParentRelations link that container
// to the container above it. Core names no relation (invariant #1).
type ContainerRollUp struct {
	MemberRelations []string
	ParentRelations []string
	// DirectRelations link a directly-browsed container Entity to a Media it
	// holds when that container does not climb into a parent container.
	DirectRelations []string
}

// EntityFilter names one entity by declared kind plus stored title (the same
// Library+kind+name key the deterministic entity-ID derivation uses).
type EntityFilter struct {
	Kind string
	Name string
}

// SourceItem is one generic item returned to hydrate a manifest Section.
//
// Restricted records whether the item's owning Library is restricted
// (ADR-0004 §4: Library-level granularity — there is no per-item secret flag).
// It is descriptive metadata on an item the store has ALREADY reveal-filtered
// in (libraryVisible), so it is only ever non-false for an item a Revealed
// scope is lawfully being served. An unrevealed scope never receives a
// restricted-Library item in the first place, so its items carry Restricted
// false. The graph layer additionally suppresses the field on the wire unless
// the scope is Revealed — the absence is the privacy enforcement.
type SourceItem struct {
	// BrowseTitleKey overrides the lowercased display title when merging sorted library pages.
	BrowseTitleKey string
	ID             MediaID
	// rollUpMembers are the matched Media a rolled-up container item stands
	// for (ContainerRollUp), so passive-rail mute filtering judges the
	// container by its members exactly as the unrolled rail would.
	rollUpMembers []MediaID
	// rollUp supplies the relation rules for rechecking those memberships.
	rollUp *ContainerRollUp
	// visibleMembers are the rollUpMembers the Profile's Mutes left, set by
	// the mute pass, so Hide watched judges the card by the same members
	// while the Muted badge still sees them all.
	visibleMembers []MediaID
	// layoutMembers holds the card membership resolved in the Source scope.
	// A non-nil empty slice is a resolved empty card.
	layoutMembers []MediaID
	Kind          string
	Title         string
	Summary       string
	Restricted    bool
	// MediaClass is a media-kind item's playback class ("audio", "video"),
	// set by AnnotateMediaClass; an entity item carries the class its linked
	// Media share (CORE-2362). Empty for unknown or mixed classes.
	MediaClass MediaClass
	// Year is a media-kind item's stored year or a Section Source Entity's
	// earliest visible linked Media year. Zero means no known year.
	Year int
	// DurationSeconds is a media-kind item's stored runtime, set by
	// AnnotateMediaClass in the same read so a list row can state it
	// (CORE-2386); 0 for entities and for Media with no known runtime.
	DurationSeconds int
	// Certification and AudienceScore are a media-kind item's display rating
	// and 0-10 audience score, set by AnnotateMediaClass in the same read;
	// empty and nil for entities and for Media without them (CORE-2398).
	Certification string
	AudienceScore *float64
	// AudienceScoreVotes is the vote count behind AudienceScore, set in the
	// same read; 0 without a score or a positive count. AudienceScoreLabel is
	// the Library plugin's label for the score field, set by the graph layer
	// after AnnotateMediaClass (CORE-2415); nil when there is none.
	AudienceScoreVotes int
	AudienceScoreLabel map[string]string
	// PlaysAlone is true when a media-kind item's Library plugin declares
	// that its Media play alone, set by the graph layer (CORE-3147).
	PlaysAlone bool
	// PlaceholderIcon is the Library icon a media-kind item's Library plugin
	// declares, drawn in place of missing artwork; set by the graph layer
	// (CORE-3336).
	PlaceholderIcon string
	// SelectPlays is true when a media-kind item's Library plugin declares
	// that its Media play on Select, set by the graph layer (CORE-3307).
	SelectPlays bool
	// StackCount is the number of photos a stacked photo-timeline card
	// stands for, its own included; 0 is an unstacked item (CORE-0308).
	StackCount int
	// Locked is true when the item is visible in browse but blocked by a
	// certification ceiling whose FilterVisibility is "locked" (ACCESS-1,
	// ADR-0113 §2.1). Set by annotateLockedLocked; absent means not-locked.
	Locked bool
	// Muted is true when the acting Profile's Per-Profile Mute reaches
	// this item — it is surfaced deliberately (explicit search, direct navigation)
	// or survives a passive rail via a positive signal (a Favorite-overridden
	// broad-category mute, §2.6/§2.7). Set by annotateMutedLocked; absent means
	// not-muted. Distinct from the mute *suppression* predicate
	// (applyMuteFilterLocked): a badged item still appears, marked-not-hidden so
	// the state is legible and reversible in place (§2.7).
	Muted bool
	// Engagement is the acting Profile's playback state for this item, set by
	// AnnotateEngagement; nil means no state.
	Engagement *SourceEngagement
	// Byline names the people a card credits under its title, set by the
	// graph from MediaEntityLinks (CORE-2362); nil means none.
	Byline []string
	// LibraryID is the owner from the catalog read that supplied Title.
	// It is empty for synthetic rows without a single owner.
	LibraryID LibraryID
	// Subtitle is the Library plugin's MediaSubtitle rendered per locale
	// (BCP-47 tag → text), set by the graph (CORE-1226); nil means none.
	Subtitle map[string]string
	// Sequence and Index are a media-kind item's stored structural ordinals,
	// set by the graph from MediaCardFieldValues; 0 means absent.
	Sequence float64
	Index    float64
	// ContainerID and ContainerTitle name the outermost container Entity
	// holding a media-kind item, set by the graph from the Library plugin's
	// container relations (CORE-2524); empty when none holds it.
	ContainerID    EntityID
	ContainerTitle string
	ContainerKind  string
}

// PairingCode is a short-lived enrollment grant.
type PairingCode struct {
	Code       string
	ProfileID  ProfileID
	DeviceRole DeviceRole
	ExpiresAt  time.Time
	ConsumedAt time.Time
}

// AuthAttempt records an authentication or enrollment attempt for throttling.
type AuthAttempt struct {
	OccurredAt time.Time
	Action     string
	Key        string
	Success    bool
}

// LibraryFilter is the store-level read policy for Library-scoped content.
//
// AllowedIDs contract — a populated slice means "only these Libraries". An
// empty/nil AllowedIDs means "no Libraries" and fails CLOSED (H4, 2026-06-16):
// a default-constructed filter is the EMPTY visibility set, not the full one.
// The single deliberate "all Libraries" grant is expressed by AllLibraries —
// the ops-class admin API token / admin-scoped key and every server-internal
// full scan (schedule registration, generated-asset/artwork passes, the
// migration wizard, subscription retention, profile creation) set it
// explicitly. A session-scoped Profile that resolves with zero Library grants
// therefore sees NOTHING, rather than every unrestricted Library.
//
// The restricted-Library guard below is an independent, additional
// confidentiality boundary: IsRestricted Libraries stay hidden unless Revealed,
// regardless of AllowedIDs/AllLibraries.
type LibraryFilter struct {
	// InboxDeviceID is set only for an enrolled, private client session.
	InboxDeviceID DeviceID
	writeScope    libraryWriteScope

	// AllowedIDs restricts visibility to the listed Libraries. Empty/nil means
	// "no Libraries" (fails closed); use AllLibraries for the all-Libraries
	// grant. A default-constructed filter is therefore the empty set.
	AllowedIDs []LibraryID
	// AllLibraries is the explicit "every Library" sentinel — the one safe way
	// to express full visibility with an empty AllowedIDs. Set only by the
	// ops-class token / admin-scoped key and server-internal full scans; never
	// by a Profile session (so a zero-grant session fails closed).
	AllLibraries bool
	Revealed     bool
	// SealedIDs lists Libraries that are currently Sealed (their at-rest DEK is
	// not in memory — ADR-0098 area 2 / ADR-0045 §2.2). A Sealed Library serves
	// NOTHING: any Library named here is hidden fail-closed by libraryVisible,
	// independent of AllowedIDs/AllLibraries, Revealed, and IsRestricted (Sealed
	// and IsRestricted are orthogonal — a sealed-but-unrestricted Library must
	// still be hidden). Sealed state is runtime, in-memory, and known only to the
	// encryption seam (internal/libencrypt), so the store cannot derive it: the
	// composition layer that holds the Sealed predicate stamps it here before any
	// data-plane read (offline-pack build/serve, Collection resolve). Empty/nil
	// means "nothing sealed", so deployments without library encryption pay
	// nothing and legitimate reads are unaffected.
	SealedIDs []LibraryID
	// Certification constraints filter Media above a Profile's
	// certification ceiling, composed with reveal filtering on every read
	// path.
	Certification []CertificationConstraint
	// PlaybackGate, when true, applies all certification constraints as hard
	// exclusions regardless of FilterVisibility.
	// Browse uses false so "locked" Media remains visible; the byte gate uses
	// true so the server denies the actual byte stream.
	PlaybackGate bool
	// GrantedMediaIDs lists media items for which the managed Profile holds an
	// active AccessGrant. These IDs bypass the cert
	// enforcement in both browse (annotateLockedLocked skips them) and the byte
	// gate (certificationFilterSQL adds an OR m.id IN (?) escape hatch).
	// Populated at scope resolution time for managed Profiles; nil for adults.
	GrantedMediaIDs []MediaID
	// ViewerProfileID is the Profile reading through this filter (CORE-2992).
	// A private Collection is visible only to its owner and the Profiles it is
	// shared with (CORE-2988); an empty viewer (server-internal scans, plugin
	// grants) never sees one.
	ViewerProfileID ProfileID
	// SharedScreen marks a read for a shared screen: a player-bound Device or
	// an Ambient queue (CORE-2988). It sees a private Collection only when the
	// owner shared it to Ambient, never through ownership or a Profile share,
	// so private photos never surface on a screen the household walks past.
	SharedScreen bool
	// PersonalScreen marks a SharedScreen read from a Device that is not
	// player-bound: an Ambient queue a Profile asks for from its own session.
	// It needs the Ambient share and the viewer's own access (owner or Profile
	// grantee), so the Ambient share never opens an album to a Profile outside
	// the share (CORE-2988).
	PersonalScreen bool
}

// CertificationConstraint is one resolved certification ceiling: inside
// Libraries bound to PluginID, only Media whose `certification` Media field
// holds one of the Allowed values is visible. Media with no certification
// value, or a value outside Allowed (above the ceiling, or unknown to the
// scale), is filtered fail-closed; AllowUnrated re-admits unrated Media
// only. The caller resolves Allowed from the plugin's ordered scale — the
// store never interprets scale values.
type CertificationConstraint struct {
	PluginID     string
	Allowed      []string
	AllowUnrated bool
	// Locked is true when the profile ceiling's FilterVisibility is "locked".
	// When Locked, blocked Media is visible in browse (not excluded
	// by certificationFilterSQL) but denied at the byte gate (excluded when
	// PlaybackGate is true).
	Locked bool
}

// Store is the single SQL-backed catalog and events state owner.
type Store struct {
	mu sync.RWMutex
	// scanProbes backs ScanProbeCache.
	scanProbes sync.Map
	// health latches catalog/events corruption (CORE-0483); see sqliteHealth.
	health *sqliteHealth
	// liveIdentityMu serializes first-use key provisioning, lineup identity
	// resolution and key lifecycle operations. It is always acquired before mu.
	liveIdentityMu sync.Mutex
	// liveIdentityRetireHook fires after previous-generation aliases are staged
	// for deletion and before the secret file is replaced. Test-only: it makes
	// the cross-durability-boundary failure deterministic.
	liveIdentityRetireHook func()
	backupIngestMu         sync.Mutex
	// backupStagingMu serializes backups with sweeps of plaintext backup
	// staging, so a sweep never removes a live backup's staging directory.
	backupStagingMu sync.Mutex
	// backupUploadCreateMu serializes CORE-0087 session creation so the
	// per-profile cap and the quota reservation are checked atomically.
	backupUploadCreateMu sync.Mutex
	closed               bool
	catalogW             *sql.DB // single-conn writer, BEGIN IMMEDIATE
	catalogR             *sql.DB // read pool, WAL readers
	eventsW              *sql.DB
	eventsR              *sql.DB
	outbox               outboxNotifier // wakes event-outbox readers on commit
	now                  func() time.Time
	dataDir              string
	catalogPath          string
	eventsPath           string
	logger               *slog.Logger

	// jobEnqueueObserver runs after every committed job enqueue
	// (SetJobEnqueueObserver).
	jobEnqueueObserver atomic.Pointer[func()]

	certificationScales atomic.Pointer[map[string][]string]
	// entityReachKinds holds, by plugin ID, the reach kinds the plugin's
	// browse plan derives (SetEntityReachKinds).
	entityReachKinds atomic.Pointer[map[string]map[string][]string]
	// titleFolds is the title-fold index behind LiveFoldEqualEntities.
	titleFolds entityTitleFoldIndex
	// partySubtitler renders party entry subtitles from each Library
	// plugin's MediaSubtitle template; see SetPartySubtitler.
	partySubtitler atomic.Pointer[PartySubtitler]
	// fileMgmtResolver looks up what a plugin contributes to file management; see SetFileManagementResolver.
	fileMgmtResolver atomic.Pointer[FileManagementResolver]
	// embeddedTagWrites lets a tag write change a media file itself. It is off:
	// reviews keep finding ways a write can damage one, and a damaged file is
	// lost for good. Tags still go to separate files beside the media. Only a
	// test can turn it on, see AllowEmbeddedTagWritesForTest.
	embeddedTagWrites atomic.Bool
	// sessionBindMu holds Profile rebinds of every session (write lock) off
	// while a write bound to a session's Profile checks the binding and
	// commits (read lock); see RunWhileSessionBound. Take it before mu.
	sessionBindMu sync.RWMutex
	// convertStepHook, when non-nil, fires at each named ownership-succession
	// fence point inside ConvertManagedFile. Test-only: it lets a
	// deterministic interleaving test expire or hand over the job lease at an
	// exact fence, which wall-clock scheduling cannot express. Never set in
	// production wiring.
	convertStepHook func(step string)
	// managedImportStepHook, when non-nil, fires inside ImportManagedFile
	// between the on-disk admission and the managed catalog admission (step
	// "catalog"). Test-only, like convertStepHook: it lets a deterministic
	// test land a scan import in that exact window. Never set in production
	// wiring.
	managedImportStepHook func(step string)
	// offlinePackSealHook, when non-nil, fires inside CreateOfflinePack after
	// the items' Media were found and before the write transaction opens.
	// Test-only, like convertStepHook: it lets a deterministic test purge the
	// Media in that exact window. Never set in production wiring.
	offlinePackSealHook func()
	// offlinePackListHook, when non-nil, fires inside OfflinePackListForProfile
	// after the pack generation is read and before the builds and packs are.
	// Test-only: it lets a deterministic test start a deletion in that window.
	// Never set in production wiring.
	offlinePackListHook func()
	// libraryWriteCommitHook pauses a field lock immediately before commit in tests.
	libraryWriteCommitHook func()
	// unitFolderReadHook runs for each folder listed to resolve file units.
	unitFolderReadHook func(dir string)
	// operatorRelationWriteHook, when non-nil, fires inside an operator
	// Media relation write after the visibility pre-check and before the
	// write transaction opens. Test-only, like convertStepHook: it lets a
	// deterministic test restrict a Library in that exact window. Never set
	// in production wiring.
	operatorRelationWriteHook func()
	// entityIndexes holds the registered plugin-declared field index
	// postures: kind → field → spec (RegisterEntityFieldIndexes). Guarded by
	// mu like every other member.
	entityIndexes map[string]map[string]EntityFieldIndex
	// mediaFieldSearchPolicies holds the active plugin-scoped Media field
	// search postures. Guarded by mu and atomically replaced at activation.
	mediaFieldSearchPolicies map[string]map[string]bool
	// entityKindPolicies holds the registered kind-level Entity Kind policies:
	// kind → policy (RegisterEntityKindPolicies). These are the declarative
	// KIND-level seams (FullTextSearchable, OrphanPolicy:"gc", CursorPaginated)
	// the store honors, distinct from the per-FIELD index postures above.
	// Guarded by mu.
	entityKindPolicies map[string]EntityKindPolicy
	// trashDisabled mirrors the trash.enabled config toggle (set once at
	// Open, restart-scoped). While true, autonomous destruction paths skip
	// (hard invariant 6); interactive trash, restore, and expired-trash
	// purge are unaffected.
	trashDisabled bool
	// trashDisabledSweepSkips counts retention sweeps skipped because trash
	// is disabled (one per skipped sweep, not per item).
	trashDisabledSweepSkips    atomic.Int64
	encryptedDBRoot            string
	encryptedDBWorkingRoot     string
	encryptedDBLifecycleEnable bool
	encryptedDBStopping        bool
	encryptedDBs               map[LibraryID]*encryptedLibraryDB
	pendingSourceEnds          map[pendingSourceEnd]float64
	// encDerivativeReconciler is the app-injected seam (nil by default) invoked
	// at the unseal→register flip with the just-enumerable media inventory so the
	// app layer can purge/re-protect orphaned encrypted-Library derivatives
	// (ADR-0045 §reconcile). The store stays a storage leaf: it owns the
	// lifecycle timing, not the derivative filesystem layout. Guarded by mu.
	encDerivativeReconciler EncryptedDerivativeReconciler
	// artworkBackingMu serializes backing changes and preview cleanup with
	// journaled selections. Acquire it before artwork directory locks or mu.
	artworkBackingMu sync.RWMutex
	// encKeyEraser is the app-injected seam (nil by default) that destroys a
	// purged encrypted Library's key material. Without it an encrypted Library
	// cannot be purged. Guarded by mu; called only with mu released.
	encKeyEraser EncryptedLibraryKeyEraser
	// healthProfiler and healthArtworkProbe are the app-injected seams (nil by
	// default) that make Library health follow each Library's plugin
	// (CORE-2340, CORE-2383). Guarded by mu.
	healthProfiler     LibraryHealthProfiler
	healthArtworkProbe LibraryHealthArtworkProbe
	// muteParentRelations names the steps a direct Entity Mute follows down
	// to child Entities (app-injected from the active plugins; nil means a
	// direct Mute reaches only the Entity's own Media).
	muteParentRelations func() []MuteTreeEdge
	// encDerivativePurgers are the app-injected seams that remove a purged
	// encrypted Library's regenerable derivative ciphertext (CORE-2057).
	// Guarded by mu; called only with mu released.
	encDerivativePurgers []EncryptedLibraryDerivativePurger
	// liveRenditionGenerations names the playback rendition generations this
	// process has started and not yet published or failed. The stale-generation
	// sweep fails every other generating row: those runs died with an earlier
	// process or could not record their failure while their Library was Sealed
	// (CORE-2054). Guarded by mu.
	liveRenditionGenerations map[PlaybackRenditionID]int64
	// snapshotSealer is the app-injected Backup Set encryption/verification
	// seam. The store owns snapshot consistency and publication, while the
	// backup package owns envelope cryptography. Set once at composition.
	snapshotSealer                  SnapshotSealer
	testEncryptedMediaID            MediaID
	testLocalExtractAfterFieldsHook func() error
	allowedRoots                    []string
	mountCapabilityProbe            *mountCapabilityProbe
	// role is the process authority posture, set once at Open.
	// Main (the zero value) authors freely; Attached refuses catalog-identity
	// authoring and engagement-projection writes via guardAuthority.
	role serverrole.Role
	// importTokens is the session-scoped server-side import-token registry
	// (apple ADR-0003 §1): it maps an opaque server-minted token to the
	// registered out-of-Library source reference, the session that minted it
	// and its expiry. RegisterImportSource mints a token; ImportManagedFile
	// consumes it once and refuses any token the store did not vend, another
	// session's token, a spent token and an expired one. Guarded by
	// importTokenMu (a dedicated mutex so token registration never contends on
	// s.mu). Lazily allocated.
	importTokens  map[string]managedImportToken
	importTokenMu sync.Mutex
	// managedInflight counts the holds on each Library path an
	// ImportManagedFile or ConvertManagedFile has put on disk but not yet
	// cataloged. The ordinary scan imports refuse such a path with
	// ErrManagedAdmissionInFlight, so a scan cannot catalog a managed import or
	// conversion ahead of its own admission. Guarded by managedInflightMu (never
	// s.mu); lazily allocated.
	managedInflight   map[string]int
	managedInflightMu sync.Mutex
}

// managedImportToken is the stable-reference record a server-minted import
// token resolves to (apple ADR-0003 §1). sourcePath is the registered locator
// the native layer couriered to the server; ImportManagedFile binds it to an fd
// at import time so a path-level symlink swap after registration is inert.
// sessionID is the session that minted the token, the only one that may spend
// it, and expiresAt bounds how long an unspent token stays valid.
type managedImportToken struct {
	sourcePath string
	sessionID  SessionID
	expiresAt  time.Time
}

// importTokenTTL bounds an unspent import token. Registration and import are
// one native drag-in flow, so a token that waits longer than this was
// abandoned; the expiry also purges tokens of sessions that lapsed without
// logging out.
const importTokenTTL = 10 * time.Minute

// errUnknownImportToken is the one refusal for every token that cannot be
// spent: never minted, minted for another session, already spent or expired.
// A single message keeps the import surface from being an oracle for another
// session's tokens.
const errUnknownImportToken = ValidationError("unknown import token")

// RegisterImportSource mints an unforgeable opaque token (crypto/rand) bound to
// an out-of-Library source locator and to the calling session, and records it
// in the import-token registry (apple ADR-0003 §1). The native authority calls
// this (over the authorized loopback bearer, ADR-0003 §3) AFTER it resolves its
// security-scoped URL: it hands the SERVER the locator and gets back the opaque
// token the JS realm uses. The JS realm never sees a path and cannot self-mint
// a token. ImportManagedFile is the only consumer: it spends the token once,
// for the same session, before importTokenTTL elapses. The map is lazily
// allocated under importTokenMu so a nil-map access is impossible regardless of
// constructor path.
func (s *Store) RegisterImportSource(sessionID SessionID, sourcePath string) (string, error) {
	if sessionID == "" {
		return "", ValidationError("session ID is required")
	}
	token, err := newManagedTrashID()
	if err != nil {
		return "", err
	}
	now := s.serverNow()
	s.importTokenMu.Lock()
	defer s.importTokenMu.Unlock()
	if s.importTokens == nil {
		s.importTokens = map[string]managedImportToken{}
	}
	// Abandoned tokens never reach ImportManagedFile, so registration sweeps
	// them; the registry stays bounded by what was minted within one TTL.
	for key, entry := range s.importTokens {
		if !now.Before(entry.expiresAt) {
			delete(s.importTokens, key)
		}
	}
	s.importTokens[token] = managedImportToken{sourcePath: sourcePath, sessionID: sessionID, expiresAt: now.Add(importTokenTTL)}
	return token, nil
}

// InvalidateImportTokens clears the import-token registry (Admin Session end):
// every previously minted token is afterward refused by ImportManagedFile, so a
// locator can never be replayed across sessions.
func (s *Store) InvalidateImportTokens() {
	s.importTokenMu.Lock()
	defer s.importTokenMu.Unlock()
	s.importTokens = nil
}

// invalidateSessionImportTokens drops every import token the session minted.
// TerminateSession calls it, so logout leaves nothing of the session's to
// spend.
func (s *Store) invalidateSessionImportTokens(sessionID SessionID) {
	s.importTokenMu.Lock()
	defer s.importTokenMu.Unlock()
	for key, entry := range s.importTokens {
		if entry.sessionID == sessionID {
			delete(s.importTokens, key)
		}
	}
}

// consumeImportToken spends a server-minted token and returns its registered
// source locator. It refuses with errUnknownImportToken a token the store did
// not vend (the ADR's server-side provenance refusal), one minted for another
// session, an expired one, and a spent one: the lookup and the delete happen
// under one importTokenMu hold, so two concurrent imports cannot both spend a
// token. Another session's token is left in place, so a guessed or leaked token
// cannot be burned by a session that does not own it.
func (s *Store) consumeImportToken(sessionID SessionID, token string) (string, error) {
	now := s.serverNow()
	s.importTokenMu.Lock()
	defer s.importTokenMu.Unlock()
	entry, ok := s.importTokens[token]
	if !ok || sessionID == "" || entry.sessionID != sessionID {
		return "", errUnknownImportToken
	}
	delete(s.importTokens, token)
	if !now.Before(entry.expiresAt) {
		return "", errUnknownImportToken
	}
	return entry.sourcePath, nil
}

// guardAuthority returns serverrole.ErrAttachedAuthorityRefused when this store
// runs in an Attached Origin Node for the given authority face,
// and nil on a Main server. It is the one gate the catalog-identity and
// engagement-projection author methods consult.
func (s *Store) guardAuthority(face serverrole.Face) error {
	return s.role.GuardAuthority(face)
}

func (s *Store) serverNow() time.Time {
	if s.now != nil {
		if now := s.now(); !now.IsZero() {
			return now
		}
	}
	return time.Now()
}

// guardLocked reports ErrClosed; callers must hold s.mu (read or write).
func (s *Store) guardLocked() error {
	if s.closed {
		return ErrClosed
	}
	return nil
}

type catalogPlane struct {
	libraryID LibraryID
	encrypted bool
	writer    *sql.DB
	reader    *sql.DB
}

func (s *Store) catalogPlaneForLibraryLocked(ctx context.Context, libraryID LibraryID) (catalogPlane, error) {
	var encrypted int
	err := s.catalogR.QueryRowContext(ctx, `SELECT encrypted FROM library WHERE id = ?`, libraryID).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, errors.New("library not found")
	}
	if err != nil {
		return catalogPlane{}, err
	}
	if encrypted == 0 {
		return catalogPlane{libraryID: libraryID, writer: s.catalogW, reader: s.catalogR}, nil
	}
	db := s.encryptedDBs[libraryID]
	if db == nil || db.state != "unsealed-registered" || db.writer == nil || db.reader == nil {
		return catalogPlane{}, ErrEncryptedLibraryDBDisabled
	}
	return catalogPlane{libraryID: libraryID, encrypted: true, writer: db.writer, reader: db.reader}, nil
}

// unsealedEncryptedPlanesLocked returns every registered Encrypted Library
// plane in Library ID order. libraryID is that Library's ID.
func (s *Store) unsealedEncryptedPlanesLocked() []catalogPlane {
	planes := make([]catalogPlane, 0, len(s.encryptedDBs))
	for id, db := range s.encryptedDBs {
		if db == nil || db.state != "unsealed-registered" || db.writer == nil || db.reader == nil {
			continue
		}
		planes = append(planes, catalogPlane{libraryID: id, encrypted: true, writer: db.writer, reader: db.reader})
	}
	slices.SortFunc(planes, func(a, b catalogPlane) int { return strings.Compare(string(a.libraryID), string(b.libraryID)) })
	return planes
}

// plaintextLibrarySQL restricts a catalog.db query on table rows with a
// library_id column to plaintext Libraries. Rows an Encrypted Library left in
// catalog.db before its plane owned them stay hidden until unseal moves them.
const plaintextLibrarySQL = `library_id NOT IN (SELECT id FROM library WHERE encrypted != 0)`

// expressionPlaneLocked finds the plane holding row id of a saved filter,
// smart Collection, saved Station or Channel table (CORE-0769, ADR-0045):
// catalog.db for a plaintext Library, or an unsealed Encrypted Library's
// protected DB. A row of a Sealed Library reads as notFound, the same answer
// as an unknown ID. table is a closed literal from the callers.
func (s *Store) expressionPlaneLocked(ctx context.Context, table, id string, notFound error) (catalogPlane, error) {
	var libraryID LibraryID
	// #nosec G202 -- table is a closed literal from the callers.
	err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM `+table+` WHERE id = ? AND `+plaintextLibrarySQL, id).Scan(&libraryID)
	if err == nil {
		return catalogPlane{libraryID: libraryID, writer: s.catalogW, reader: s.catalogR}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, err
	}
	for _, plane := range s.unsealedEncryptedPlanesLocked() {
		// #nosec G202 -- table is a closed literal from the callers.
		err := plane.reader.QueryRowContext(ctx, `SELECT library_id FROM `+table+` WHERE id = ?`, id).Scan(&libraryID)
		if err == nil {
			plane.libraryID = libraryID
			return plane, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return catalogPlane{}, err
		}
	}
	return catalogPlane{}, notFound
}

// expressionReadPlanesLocked returns catalog.db, restricted by
// plaintextLibrarySQL, and then every unsealed Encrypted Library plane, for
// reads that span Libraries (My Data, export, Source resolution).
func (s *Store) expressionReadPlanesLocked() []catalogPlane {
	return append([]catalogPlane{{writer: s.catalogW, reader: s.catalogR}}, s.unsealedEncryptedPlanesLocked()...)
}

// planeFilterSQL returns plaintextLibrarySQL for catalog.db and an always-true
// condition for a protected plane, which holds only its own Library's rows.
func (p catalogPlane) planeFilterSQL() string {
	if p.encrypted {
		return "1 = 1"
	}
	return plaintextLibrarySQL
}

// requireProfileLocked stands in for the profile foreign key that catalog.db
// enforces but a protected plane cannot, since the profile table stays in
// catalog.db.
func (s *Store) requireProfileLocked(ctx context.Context, id ProfileID) error {
	ok, err := s.profileExistsSQL(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ValidationError("profile not found")
	}
	return nil
}

// MediaDerivativeKey describes one Media's derivative addresses for unseal.
// MediaID keys artwork and precomputed renditions, Fingerprints key generated
// assets and subtitle sidecars, and UploadedCandidateIDs key upload previews.
// The store resolves these associations across both catalogs under its lock so
// the reconciler can purge without calling back into the store.
type MediaDerivativeKey struct {
	MediaID              MediaID
	Fingerprints         []string
	UploadedCandidateIDs []string
}

// EncryptedDerivativeReconciler is the app-layer seam that re-establishes
// protected-plane derivative invariants for an Encrypted Library at the exact
// moment its media inventory becomes enumerable (ADR-0045 §reconcile). The store
// enumerates the inventory (snapshot-before-flip) and hands the derivative
// key set to the reconciler; the reconciler owns the derivative filesystem layout
// (thumbnails, HLS, artwork, renditions) and purges any orphaned plaintext
// derivative — for an Encrypted Library, generation is fail-closed,
// so ANY plaintext derivative on the shared plane is a crash-stranded leak and
// must be removed. It runs while the store holds its lock, so the snapshot cannot
// drift under it; it must not call back into the store (a re-entrant read would
// deadlock on the held write lock).
type EncryptedDerivativeReconciler interface {
	ReconcileEncryptedDerivatives(ctx context.Context, libraryID LibraryID, keys []MediaDerivativeKey) error
}

// SetEncryptedDerivativeReconciler installs the unseal→register derivative
// reconcile seam (ADR-0045 §reconcile). Injected once at wiring time, mirroring
// SetSealed / SetEncryptedBytes. Nil (the default) makes the unseal lifecycle a
// no-op for derivative reconcile, so the store primitive is safe to land ahead of
// the app-layer purge implementation.
func (s *Store) SetEncryptedDerivativeReconciler(r EncryptedDerivativeReconciler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.encDerivativeReconciler = r
}

// SetSnapshotSealer installs the Backup Set encryption and public-structure
// verification seam. The composition root supplies it once during startup.
func (s *Store) SetSnapshotSealer(sealer SnapshotSealer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotSealer = sealer
}

// snapshotEncryptedLibraryMediaLocked inventories derivative keys for every
// Media in the Library, including trash and rows still in the shared catalog.
// Only uploaded previews are purged here because their source is private.
// The caller holds s.mu through reconciliation, before readers can reach the
// unsealed plane. Media without files still need per-Media derivative cleanup.
func (s *Store) snapshotEncryptedLibraryMediaLocked(ctx context.Context, db *encryptedLibraryDB) ([]MediaDerivativeKey, error) {
	const inventory = `
		SELECT m.id, f.content_fingerprint
		FROM media m
		LEFT JOIN media_file f ON f.media_id = m.id
		WHERE m.library_id = ?
		ORDER BY m.rowid, f.rowid
	`
	keys := []MediaDerivativeKey{}
	index := map[MediaID]int{}
	var mediaIDs []MediaID
	readers := []*sql.DB{db.reader, s.catalogR}
	for _, reader := range readers {
		err := func() error {
			rows, err := reader.QueryContext(ctx, inventory, db.libraryID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id MediaID
				var fingerprint sql.NullString
				if err := rows.Scan(&id, &fingerprint); err != nil {
					return err
				}
				pos, seen := index[id]
				if !seen {
					pos = len(keys)
					index[id] = pos
					keys = append(keys, MediaDerivativeKey{MediaID: id})
					mediaIDs = append(mediaIDs, id)
				}
				if fingerprint.Valid && fingerprint.String != "" && !slices.Contains(keys[pos].Fingerprints, fingerprint.String) {
					keys[pos].Fingerprints = append(keys[pos].Fingerprints, fingerprint.String)
				}
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	// A shared candidate can outlive its shared Media row until evacuation.
	// Look up the complete set of Media IDs in both catalogs.
	for _, reader := range readers {
		for batch := range slices.Chunk(mediaIDs, bulkWriteChunkSize) {
			if err := collectUploadedDerivativeCandidates(ctx, reader, batch, keys, index); err != nil {
				return nil, err
			}
		}
	}
	return keys, nil
}

func collectUploadedDerivativeCandidates(ctx context.Context, reader *sql.DB, mediaIDs []MediaID, keys []MediaDerivativeKey, index map[MediaID]int) error {
	placeholders, args := mediaIDPlaceholders(mediaIDs)
	args = append(args, UploadedArtworkSourcePrefix+"*")
	//nolint:gosec // G202: only generated placeholders are interpolated; IDs and source prefix are bound args.
	rows, err := reader.QueryContext(ctx, `SELECT media_id, id FROM artwork_candidate
		WHERE media_id IN (`+placeholders+`) AND source_url GLOB ? ORDER BY id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var mediaID MediaID
		var candidateID string
		if err := rows.Scan(&mediaID, &candidateID); err != nil {
			return err
		}
		key := &keys[index[mediaID]]
		if !slices.Contains(key.UploadedCandidateIDs, candidateID) {
			key.UploadedCandidateIDs = append(key.UploadedCandidateIDs, candidateID)
		}
	}
	return rows.Err()
}

func (s *Store) catalogPlaneForMediaLocked(ctx context.Context, id MediaID) (catalogPlane, error) {
	var libraryID LibraryID
	err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, id).Scan(&libraryID)
	if err == nil {
		return catalogPlane{libraryID: libraryID, writer: s.catalogW, reader: s.catalogR}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, err
	}
	for libraryID, db := range s.encryptedDBs {
		if db == nil || db.state != "unsealed-registered" || db.reader == nil || db.writer == nil {
			continue
		}
		err = db.reader.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, id).Scan(&libraryID)
		if err == nil {
			return catalogPlane{libraryID: libraryID, encrypted: true, writer: db.writer, reader: db.reader}, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return catalogPlane{}, err
		}
	}
	return catalogPlane{}, errPlaneMediaNotFound
}

// errPlaneMediaNotFound is what catalogPlaneForMediaLocked reports for a
// Media that is absent, purged, or held by a sealed Encrypted Library.
const errPlaneMediaNotFound = ValidationError("media not found")

// registeredEncryptedPlanesLocked lists every open Encrypted Library plane in
// stable Library order. Callers hold s.mu.
func (s *Store) registeredEncryptedPlanesLocked() []catalogPlane {
	ids := make([]LibraryID, 0, len(s.encryptedDBs))
	for id, db := range s.encryptedDBs {
		if db != nil && db.state == "unsealed-registered" && db.reader != nil && db.writer != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	planes := make([]catalogPlane, 0, len(ids))
	for _, id := range ids {
		db := s.encryptedDBs[id]
		planes = append(planes, catalogPlane{libraryID: id, encrypted: true, writer: db.writer, reader: db.reader})
	}
	return planes
}

// allCatalogPlanesLocked is the shared catalog followed by every open
// Encrypted Library plane.
func (s *Store) allCatalogPlanesLocked() []catalogPlane {
	return append([]catalogPlane{{writer: s.catalogW, reader: s.catalogR}}, s.registeredEncryptedPlanesLocked()...)
}

func (s *Store) catalogPlaneForEntityLocked(ctx context.Context, id EntityID) (catalogPlane, error) {
	var libraryID LibraryID
	err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM entity WHERE id = ?`, id).Scan(&libraryID)
	if err == nil {
		return catalogPlane{libraryID: libraryID, writer: s.catalogW, reader: s.catalogR}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, err
	}
	for libraryID, db := range s.encryptedDBs {
		if db == nil || db.state != "unsealed-registered" || db.reader == nil || db.writer == nil {
			continue
		}
		err = db.reader.QueryRowContext(ctx, `SELECT library_id FROM entity WHERE id = ?`, id).Scan(&libraryID)
		if err == nil {
			return catalogPlane{libraryID: libraryID, encrypted: true, writer: db.writer, reader: db.reader}, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return catalogPlane{}, err
		}
	}
	// The same sentinel a hidden Entity reports, so callers that drop missing
	// targets also drop one that was purged or whose Library is sealed.
	return catalogPlane{}, errVisibleEntityNotFound
}

// EnrollDevice inserts an enrolled Device and its initial hidden Session atomically.
func (s *Store) EnrollDevice(ctx context.Context, device Device, session Session) error {
	device, session, err := normalizeEnrollment(device, session)
	if err != nil {
		return err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	profile, err := s.profileSQL(ctx, session.ProfileID)
	if err != nil {
		return err
	}
	if profile.Disabled {
		return ErrProfileDisabled
	}
	if device.PlayerProfileID != "" && profile.Kind != ProfilePlayer {
		return ValidationError("player binding requires a player profile")
	}
	if device.PlayerProfileID == "" && profile.Kind == ProfilePlayer {
		return ValidationError("player profile requires device player binding")
	}
	return s.insertDeviceSession(ctx, device, session)
}

// normalizeEnrollment validates an enrollment's Device and initial Session and
// returns them with normalized distribution class, surface and session kind.
func normalizeEnrollment(device Device, session Session) (Device, Session, error) {
	if device.ID == "" {
		return Device{}, Session{}, errors.New("device ID is required")
	}
	if device.Name == "" {
		return Device{}, Session{}, errors.New("device name is required")
	}
	if device.Role == "" {
		return Device{}, Session{}, errors.New("device role is required")
	}
	distributionClass, err := NormalizeDeviceDistributionClass(device.DistributionClass)
	if err != nil {
		return Device{}, Session{}, err
	}
	device.DistributionClass = distributionClass
	deviceSurface, err := NormalizeDeviceSurface(device.Surface)
	if err != nil {
		return Device{}, Session{}, err
	}
	device.Surface = deviceSurface
	if device.SecretHash == "" {
		return Device{}, Session{}, errors.New("device secret hash is required")
	}
	if session.ID == "" {
		return Device{}, Session{}, errors.New("session ID is required")
	}
	if session.DeviceID != device.ID {
		return Device{}, Session{}, errors.New("session device mismatch")
	}
	if device.PlayerProfileID != "" {
		// A bound device's Session always issues on its bound Player Profile.
		session.ProfileID = device.PlayerProfileID
		session.Revealed = false
		session.AdminUntil = time.Time{}
		if device.PlayerBindingGeneration <= 0 {
			device.PlayerBindingGeneration = 1
		}
		if strings.TrimSpace(device.PlayerDisplayName) == "" {
			device.PlayerDisplayName = device.Name
		} else {
			device.PlayerDisplayName = strings.TrimSpace(device.PlayerDisplayName)
		}
	}
	if session.ProfileID == "" {
		return Device{}, Session{}, errors.New("session profile is required")
	}
	if session.Kind != "" && session.Kind != SessionKindEnrolled {
		return Device{}, Session{}, errors.New("pairing may mint only enrolled sessions")
	}
	session.Kind = SessionKindEnrolled
	return device, session, nil
}

// VerifyDeviceSecret returns a Device only when the provided one-time-visible secret matches.
func (s *Store) VerifyDeviceSecret(ctx context.Context, id DeviceID, secret string) (Device, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Device{}, err
	}
	device, err := s.deviceSQL(ctx, id)
	if err != nil {
		return Device{}, err
	}
	if device.SecretHash == "" || secret == "" {
		return Device{}, errors.New("invalid device credential")
	}
	if subtle.ConstantTimeCompare([]byte(device.SecretHash), []byte(HashDeviceSecret(secret))) != 1 {
		return Device{}, errors.New("invalid device credential")
	}
	return device, nil
}

// Device returns a Device by identifier.
func (s *Store) Device(ctx context.Context, id DeviceID) (Device, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Device{}, err
	}
	return s.deviceSQL(ctx, id)
}

// RevokeDevice marks a Device revoked.
func (s *Store) RevokeDevice(ctx context.Context, id DeviceID) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.updateDeviceRevoked(ctx, id, true); err != nil {
		return err
	}
	// Retire the packs sealed to the Device (CORE-5052). The revoke itself has
	// committed, so a failure here is left to the pack service's sweep.
	_ = s.bumpOfflinePacksForDevice(ctx, id)
	return nil
}

// SetDeviceRole changes an active Device's capability class.
func (s *Store) SetDeviceRole(ctx context.Context, id DeviceID, role DeviceRole) (Device, error) {
	if role != DeviceRoleViewer && role != DeviceRoleManager {
		return Device{}, ValidationError("device role must be viewer or manager")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Device{}, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx,
		"UPDATE device SET role = ? WHERE id = ? AND revoked = 0",
		role, id,
	)
	if err != nil {
		return Device{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Device{}, err
	}
	if affected == 0 {
		return Device{}, ValidationError("device not found or revoked")
	}
	if role == DeviceRoleViewer {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_session SET admin_until_ms = NULL WHERE device_id = ?`, id); err != nil {
			return Device{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Device{}, err
	}
	return s.deviceSQL(ctx, id)
}

// ListDevices returns every enrolled Device (ADR-0081 device administration),
// ordered by name for a stable Console list. The SecretHash is loaded but the
// caller (the admin-gated `devices` resolver) never serializes it — it is a
// device credential.
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx,
		"SELECT id, name, role, distribution_class, device_surface, secret_hash, revoked, COALESCE(player_profile_id, ''), player_display_name, player_binding_generation FROM device ORDER BY name, id",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var devices []Device
	for rows.Next() {
		var d Device
		var revoked int
		var playerProfileID string
		if err := rows.Scan(&d.ID, &d.Name, &d.Role, &d.DistributionClass, &d.Surface, &d.SecretHash, &revoked, &playerProfileID, &d.PlayerDisplayName, &d.PlayerBindingGeneration); err != nil {
			return nil, err
		}
		d.PlayerProfileID = ProfileID(playerProfileID)
		d.Revoked = revoked != 0
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

// BindDeviceSurface promotes the migration/default core-web-ui placeholder to
// a catalog-verified native surface, or confirms an existing identical binding.
// A device already bound to another native surface cannot be rebound.
func (s *Store) BindDeviceSurface(ctx context.Context, id DeviceID, surface DeviceSurface) error {
	normalized, err := NormalizeDeviceSurface(surface)
	if err != nil {
		return err
	}
	if normalized == DeviceSurfaceCoreWebUI {
		return ValidationError("native device surface is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE device SET device_surface = ?
		WHERE id = ? AND (device_surface = ? OR device_surface = ?)
	`, normalized, id, DeviceSurfaceCoreWebUI, normalized)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("device surface is already bound to another surface")
	}
	return nil
}

// CreatePairingCode stores a one-time enrollment grant.
func (s *Store) CreatePairingCode(ctx context.Context, code PairingCode) error {
	if code.Code == "" {
		return errors.New("pairing code is required")
	}
	if code.ProfileID == "" {
		return errors.New("pairing profile is required")
	}
	if code.DeviceRole == "" {
		return errors.New("pairing device role is required")
	}
	if code.ExpiresAt.IsZero() {
		return errors.New("pairing expiry is required")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if exists, err := s.profileExistsSQL(ctx, code.ProfileID); err != nil {
		return err
	} else if !exists {
		return ValidationError("profile not found")
	}
	if disabled, err := profileDisabled(ctx, s.catalogR, code.ProfileID); err != nil {
		return err
	} else if disabled {
		return ErrProfileDisabled
	}
	return s.insertPairingCode(ctx, code)
}

// ConsumePairingCode marks a one-time enrollment grant consumed.
func (s *Store) ConsumePairingCode(ctx context.Context, code string, now time.Time) (PairingCode, error) {
	if code == "" {
		return PairingCode{}, errors.New("pairing code is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PairingCode{}, err
	}
	return s.consumePairingCodeSQL(ctx, code, now.UTC())
}

// PairingCode returns an unconsumed, unexpired pairing code without consuming it.
func (s *Store) PairingCode(ctx context.Context, code string, now time.Time) (PairingCode, error) {
	if code == "" {
		return PairingCode{}, errors.New("pairing code is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PairingCode{}, err
	}
	return s.validPairingCode(ctx, code, now)
}

// RedeemPairingCode atomically consumes a pairing code and inserts the enrolled device/session.
func (s *Store) RedeemPairingCode(ctx context.Context, code string, now time.Time, device Device, session Session) (PairingCode, error) {
	if device.ID == "" {
		return PairingCode{}, errors.New("device ID is required")
	}
	if device.Name == "" {
		return PairingCode{}, errors.New("device name is required")
	}
	if device.Role == "" {
		return PairingCode{}, errors.New("device role is required")
	}
	if device.SecretHash == "" {
		return PairingCode{}, errors.New("device secret hash is required")
	}
	if session.ID == "" {
		return PairingCode{}, errors.New("session ID is required")
	}
	if session.DeviceID != device.ID {
		return PairingCode{}, errors.New("session device mismatch")
	}
	if session.Kind != "" && session.Kind != SessionKindEnrolled {
		return PairingCode{}, errors.New("pairing may mint only enrolled sessions")
	}
	session.Kind = SessionKindEnrolled

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PairingCode{}, err
	}
	return s.redeemPairingCode(ctx, code, now.UTC(), device, session)
}

// RedeemPairingCodeForDevice atomically consumes a pairing code granting the
// given role and applies that role to an already-enrolled, unrevoked device —
// the device-promotion path: per-device, deliberate, and still
// revocable through RevokeDevice. A code granting a different role is left
// unconsumed and the device untouched.
func (s *Store) RedeemPairingCodeForDevice(ctx context.Context, code string, now time.Time, deviceID DeviceID, role DeviceRole, oldSessionID SessionID, newSession Session, newSecretHash string) (PairingCode, error) {
	if code == "" {
		return PairingCode{}, errors.New("pairing code is required")
	}
	if deviceID == "" {
		return PairingCode{}, errors.New("device ID is required")
	}
	if role == "" {
		return PairingCode{}, errors.New("device role is required")
	}
	if oldSessionID == "" {
		return PairingCode{}, errors.New("old session ID is required")
	}
	if newSession.ID == "" {
		return PairingCode{}, errors.New("new session ID is required")
	}
	if newSession.DeviceID != deviceID {
		return PairingCode{}, errors.New("new session device mismatch")
	}
	if newSession.Kind != "" && newSession.Kind != SessionKindEnrolled {
		return PairingCode{}, errors.New("pairing may mint only enrolled sessions")
	}
	newSession.Kind = SessionKindEnrolled
	if newSession.ProfileID == "" {
		return PairingCode{}, errors.New("new session profile is required")
	}
	if newSecretHash == "" {
		return PairingCode{}, errors.New("device secret hash is required")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PairingCode{}, err
	}
	return s.redeemPairingCodeForDevice(ctx, code, now.UTC(), deviceID, role, oldSessionID, newSession, newSecretHash)
}

// RecordAuthAttempt appends an auth-related attempt used for throttling.
func (s *Store) RecordAuthAttempt(ctx context.Context, attempt AuthAttempt) error {
	if attempt.Action == "" {
		return errors.New("auth attempt action is required")
	}
	if attempt.Key == "" {
		return errors.New("auth attempt key is required")
	}
	if attempt.OccurredAt.IsZero() {
		return errors.New("auth attempt time is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return s.insertAuthAttempt(ctx, attempt)
}

// Close flushes pending source observations and releases the durable store
// handles. A failed flush keeps the store open for retry; after a successful
// close every later operation returns ErrClosed.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.flushSourceEndsLocked(ctx, ""); err != nil {
		return err
	}
	s.closed = true
	var err error
	for _, db := range []*sql.DB{s.catalogR, s.eventsR} {
		if db != nil {
			err = errors.Join(err, db.Close())
		}
	}
	for _, db := range s.encryptedDBs {
		if db.reader != nil {
			err = errors.Join(err, db.reader.Close())
			db.reader = nil
		}
	}
	healthy := s.health == nil || s.health.corruption() == nil
	for _, db := range []*sql.DB{s.catalogW, s.eventsW} {
		if db != nil {
			if healthy {
				_, _ = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
			}
			err = errors.Join(err, db.Close())
		}
	}
	for _, db := range s.encryptedDBs {
		if db.writer != nil {
			if healthy {
				_, _ = db.writer.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
			}
			err = errors.Join(err, db.writer.Close())
		}
		db.writer = nil
	}
	s.catalogW, s.catalogR, s.eventsW, s.eventsR = nil, nil, nil, nil
	return err
}

// Session returns a session by identifier.
func (s *Store) Session(ctx context.Context, id SessionID) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Session{}, err
	}
	return s.sessionSQL(ctx, id)
}

// IntegrationSessionID derives a public handle from a random 256-bit bearer.
// Domain separation keeps the verifier out of scopes, listings and audits.
func IntegrationSessionID(token string) SessionID {
	id := sha256.Sum256([]byte("beamfall/integration-session-id/v1\x00" + token))
	return SessionID("int_" + hex.EncodeToString(id[:]))
}

// VerifyIntegrationSession checks the verifier from the same row as the
// session metadata. The caller still checks expiry and authorization.
func (s *Store) VerifyIntegrationSession(ctx context.Context, token string) (Session, error) {
	if len(token) != 64 {
		return Session{}, ErrSessionNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Session{}, err
	}
	var stored []byte
	session, err := readSessionWithHash(ctx, s.catalogR, IntegrationSessionID(token), &stored)
	if err != nil {
		return Session{}, err
	}
	digest := sha256.Sum256([]byte(token))
	if session.Kind != SessionKindIntegration || subtle.ConstantTimeCompare(stored, digest[:]) != 1 {
		return Session{}, ErrSessionNotFound
	}
	return session, nil
}

// CreateIntegrationSession rechecks Profile eligibility, inserts a keyless,
// non-renewable integration Session, and settles its throttle reservation in
// one transaction. Bounded admin setup sessions may be created before opt-in;
// now is read inside that transaction so a setup window that closed while
// waiting for the writer refuses the insert.
func (s *Store) CreateIntegrationSession(ctx context.Context, session Session, token string, requireOptIn bool, reservation AuthAttemptReservation, now func() time.Time) error {
	if len(token) != 64 || session.ID != IntegrationSessionID(token) || session.ProfileID == "" {
		return ValidationError("integration session identity is required")
	}
	if session.Kind != SessionKindIntegration || session.DeviceID != "" {
		return ValidationError("integration session must be keyless")
	}
	if session.ExpiresAt.IsZero() {
		return ValidationError("integration session expiry is required")
	}
	if reservation.action != IntegrationAttemptAction || len(reservation.rows) == 0 {
		return ValidationError("integration auth attempt reservation is required")
	}
	// Skipping opt-in and holding the setup scope go together: only the admin
	// setup sign-in does either, for the owner, inside the setup window.
	setup := slices.Contains(session.IntegrationScopes, IntegrationScopeSetup)
	if setup == requireOptIn {
		return ValidationError("integration setup scope requires the admin setup sign-in")
	}
	if setup {
		if !slices.ContainsFunc(reservation.rows, func(row reservedAuthAttempt) bool {
			return row.key == IntegrationSetupAttemptKey(session.ProfileID)
		}) {
			return ValidationError("integration setup session requires the admin sign-in reservation")
		}
		if timeToMillis(session.ExpiresAt) > reservation.atMS+IntegrationSetupTTL.Milliseconds() {
			return ValidationError("integration setup session outlives the setup window")
		}
	}
	scopes, err := encodeIntegrationScopes(session.IntegrationScopes)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind ProfileKind
	var disabled, optIn, owner int
	err = tx.QueryRowContext(ctx, "SELECT kind, disabled, integration_sign_in, is_owner FROM profile WHERE id = ?", session.ProfileID).
		Scan(&kind, &disabled, &optIn, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("profile not found")
	}
	if err != nil {
		return err
	}
	if kind != ProfileAdult || disabled != 0 {
		return ErrProfileDisabled
	}
	if requireOptIn && optIn == 0 {
		return ValidationError("integration sign-in is disabled")
	}
	if setup && owner == 0 {
		return ValidationError("integration setup session requires the owner profile")
	}
	if setup && !now().Before(session.ExpiresAt) {
		return ValidationError("integration setup window has closed")
	}
	var inserted SessionID
	digest := sha256.Sum256([]byte(token))
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO auth_session(id, device_id, profile_id, revealed, expires_at_ms, admin_until_ms, kind, integration_scopes, integration_token_hash)
		VALUES (?, NULL, ?, 0, ?, NULL, ?, ?, ?) RETURNING id`,
		session.ID, session.ProfileID, timeToMillis(session.ExpiresAt), SessionKindIntegration, scopes, digest[:]).Scan(&inserted); err != nil {
		return err
	}
	for _, row := range reservation.rows {
		// Mark the original rows in place so later failures keep their order.
		var id int64
		if err := tx.QueryRowContext(ctx, `
			UPDATE auth_attempt SET success = 1
			WHERE id = ? AND action = ? AND key = ? AND occurred_at_ms = ? AND success = 0
			RETURNING id`, row.id, reservation.action, row.key, reservation.atMS).Scan(&id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RevokeIntegrationSession deletes one integration Session for its Profile.
func (s *Store) RevokeIntegrationSession(ctx context.Context, id SessionID, profileID ProfileID) error {
	if id == "" || profileID == "" {
		return ValidationError("integration session identity is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		`DELETE FROM auth_session WHERE id = ? AND profile_id = ? AND kind = ?`,
		id, profileID, SessionKindIntegration)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ValidationError("integration session not found")
	}
	return nil
}

// ProfileByName resolves an exact, case-insensitive Profile display name.
func (s *Store) ProfileByName(ctx context.Context, name string) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	var id ProfileID
	err := s.catalogR.QueryRowContext(ctx,
		`SELECT id FROM profile WHERE lower(name) = lower(?) ORDER BY id LIMIT 1`, strings.TrimSpace(name)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ValidationError("profile not found")
	}
	if err != nil {
		return Profile{}, err
	}
	return s.profileSQL(ctx, id)
}

// ErrNoOwnerProfile means no Profile is designated owner yet. It wraps
// sql.ErrNoRows so existing callers keep matching it.
var ErrNoOwnerProfile = fmt.Errorf("no owner profile: %w", sql.ErrNoRows)

// OwnerProfile returns the single designated owner Profile, or
// ErrNoOwnerProfile.
func (s *Store) OwnerProfile(ctx context.Context) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	var id ProfileID
	err := s.catalogR.QueryRowContext(ctx, `SELECT id FROM profile WHERE is_owner = 1 LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrNoOwnerProfile
	}
	if err != nil {
		return Profile{}, err
	}
	return s.profileSQL(ctx, id)
}

// Profile returns a Profile by identifier.
func (s *Store) Profile(ctx context.Context, id ProfileID) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	return s.profileSQL(ctx, id)
}

// Profiles returns every Profile in picker order (name, then id for stable
// ties). Disabled Profiles are included — hiding them from pickers is the
// caller's read policy, not the store's.
func (s *Store) Profiles(ctx context.Context) ([]Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT id FROM profile ORDER BY sort_order, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []ProfileID
	for rows.Next() {
		var id ProfileID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	profiles := make([]Profile, 0, len(ids))
	for _, id := range ids {
		profile, err := s.profileSQL(ctx, id)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	return profiles, nil
}

// SetSessionProfile rebinds a session to another Profile and always relocks it
// in the same write: every read re-derives scope from this row, so the switch
// takes effect immediately and neither Reveal nor Admin Session authority
// survives a Profile switch.
// Disabled Profiles refuse the rebind like they refuse new sessions.
func (s *Store) SetSessionProfile(ctx context.Context, id SessionID, profileID ProfileID) error {
	s.sessionBindMu.Lock()
	defer s.sessionBindMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var boundProfileID string
	var profileFixed int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT COALESCE(d.player_profile_id, ''), s.profile_fixed
		FROM auth_session s
		LEFT JOIN device d ON d.id = s.device_id
		WHERE s.id = ?`, id).Scan(&boundProfileID, &profileFixed)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("session not found")
	}
	if err != nil {
		return err
	}
	if profileFixed != 0 {
		return ErrSessionProfileFixed
	}
	if boundProfileID != "" {
		return ValidationError("bound player device cannot switch profiles")
	}
	profile, err := s.profileSQL(ctx, profileID)
	if err != nil {
		return err
	}
	if profile.Kind == ProfilePlayer {
		return ValidationError("profile not found")
	}
	if profile.Disabled {
		return ErrProfileDisabled
	}
	result, err := s.catalogW.ExecContext(ctx, setSessionProfileSQL, profileID, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("session not found")
	}
	_, _ = s.eventsW.ExecContext(ctx, `DELETE FROM stream_token_ledger WHERE session_id = ?`, id)
	_, _ = s.eventsW.ExecContext(ctx, `UPDATE party_screen SET profile_id = ? WHERE auth_session_id = ? AND dropped_at_ms IS NULL`, profileID, id)
	return nil
}

// setSessionProfileSQL is the only statement that changes a session's Profile.
// It never matches a fixed session (CORE-3618, C3); migration 0143's trigger
// refuses any other statement that tries.
const setSessionProfileSQL = `UPDATE auth_session
	SET profile_id = ?, revealed = 0, admin_until_ms = NULL, reveal_generation = randomblob(32)
	WHERE id = ? AND profile_fixed = 0`

// Libraries returns Libraries visible under the provided filter.
func (s *Store) Libraries(ctx context.Context, filter LibraryFilter) ([]Library, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	all, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	libraries := make([]Library, 0, len(all))
	for _, library := range all {
		if !libraryVisible(library, filter) {
			continue
		}
		libraries = append(libraries, library)
	}
	return libraries, nil
}

// LibraryVisible reports whether the named Library is visible under filter (the
// single libraryVisible chokepoint: the AllowedIDs allow-list AND the
// restricted-Library reveal guard). It is the deletion-event delivery gate: a
// media.deleted carries its gone Media's LibraryID, and the SSE surface
// reveal-filters the event by that Library's visibility instead of a live Media
// read that would resolve the now-trashed row to not-found. An empty or unknown
// LibraryID is hidden fail-closed (no event reaches a session that cannot see
// the Library), so the deletion stream can never be an existence oracle for a
// restricted Library a session has not revealed.
func (s *Store) LibraryVisible(ctx context.Context, id LibraryID, filter LibraryFilter) (bool, error) {
	if id == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return false, err
	}
	for _, library := range libraries {
		if library.ID == id {
			return libraryVisible(library, filter), nil
		}
	}
	return false, nil // names a Library that no longer exists — fail closed
}

// LibraryPluginID returns the plugin a Library is bound to, or "" when the
// Library is unbound or unknown.
func (s *Store) LibraryPluginID(ctx context.Context, id LibraryID) (string, error) {
	if id == "" {
		return "", errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var pluginID sql.NullString
	err := s.catalogR.QueryRowContext(ctx, "SELECT plugin_id FROM library WHERE id = ?", id).Scan(&pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return CanonicalPluginID(pluginID.String), nil
}

// LibraryFamilyScope returns the plugin-declared family scope a Library was
// created with, or "" when the Library is unknown or its scope
// is unset. Identification reads this to fix media classification
// deterministically for the Library; the value is opaque plugin data core
// never interprets.
func (s *Store) LibraryFamilyScope(ctx context.Context, id LibraryID) (string, error) {
	if id == "" {
		return "", errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var scope string
	err := s.catalogR.QueryRowContext(ctx, "SELECT family_scope FROM library WHERE id = ?", id).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return scope, nil
}

// LibraryRestricted reports whether a Library is flagged restricted.
func (s *Store) LibraryRestricted(ctx context.Context, id LibraryID) (bool, error) {
	if id == "" {
		return false, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var restricted int
	err := s.catalogR.QueryRowContext(ctx, "SELECT is_restricted FROM library WHERE id = ?", id).Scan(&restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("library not found")
	}
	if err != nil {
		return false, err
	}
	return restricted != 0, nil
}

// LibraryLive reports whether a Library exists and is not in the trash. A job
// queued before its Library was deleted uses it to exit without work
// (CORE-1279).
func (s *Store) LibraryLive(ctx context.Context, id LibraryID) (bool, error) {
	if id == "" {
		return false, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var live int
	err := s.catalogR.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM library WHERE id = ? AND trashed_at_ms IS NULL)", id).Scan(&live)
	if err != nil {
		return false, err
	}
	return live != 0, nil
}

// LibraryPreviewClips reports the Library's preview-clip toggle.
func (s *Store) LibraryPreviewClips(ctx context.Context, id LibraryID) (bool, error) {
	if id == "" {
		return false, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var enabled int
	err := s.catalogR.QueryRowContext(ctx, "SELECT preview_clips_enabled FROM library WHERE id = ?", id).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("library not found")
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

// LibraryEncrypted reports whether the Library is Encrypted,
// regardless of whether it is currently Sealed or Unsealed. A plaintext
// derivative generator (HLS precompute, managed convert) uses it to fail closed
// for Encrypted Libraries, since no encrypted-plane write path exists yet.
func (s *Store) LibraryEncrypted(ctx context.Context, id LibraryID) (bool, error) {
	if id == "" {
		return false, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var encrypted int
	err := s.catalogR.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ?", id).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("library not found")
	}
	if err != nil {
		return false, err
	}
	return encrypted != 0, nil
}

// SetLibraryPreviewClips flips the Library's preview-clip toggle.
func (s *Store) SetLibraryPreviewClips(ctx context.Context, id LibraryID, enabled bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET preview_clips_enabled = ? WHERE id = ?", boolToInt(enabled), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// SetLibraryShowOnHome sets whether the Library's Media appear on Home.
func (s *Store) SetLibraryShowOnHome(ctx context.Context, id LibraryID, enabled bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET show_on_home = ? WHERE id = ? AND trashed_at_ms IS NULL", boolToInt(enabled), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// SetLibraryWatchHistory sets whether plays of the Library's Media are recorded.
// Turning it off keeps the history already recorded (CORE-5034).
func (s *Store) SetLibraryWatchHistory(ctx context.Context, id LibraryID, enabled bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET watch_history = ? WHERE id = ? AND trashed_at_ms IS NULL", boolToInt(enabled), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// LibraryMinFileSize returns the Library's minimum file size in bytes, or 0
// when it is unset or the Library is unknown. The scan reads it once per run.
func (s *Store) LibraryMinFileSize(ctx context.Context, id LibraryID) (int64, error) {
	if id == "" {
		return 0, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	var size int64
	err := s.catalogR.QueryRowContext(ctx, "SELECT min_file_size FROM library WHERE id = ?", id).Scan(&size)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return size, err
}

// LibraryFollowExternalSymlinks returns whether a scan of id follows symlinked
// folders whose resolved targets lie outside the resolved Library root.
func (s *Store) LibraryFollowExternalSymlinks(ctx context.Context, id LibraryID) (bool, error) {
	if id == "" {
		return false, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var flag int
	err := s.catalogR.QueryRowContext(ctx, "SELECT follow_external_symlinks FROM library WHERE id = ?", id).Scan(&flag)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return flag != 0, err
}

// SetLibraryFollowExternalSymlinks sets whether scans of id follow symlinked
// folders pointing outside the Library root (CORE-5153). Operator-only; the
// graph layer gates the call.
func (s *Store) SetLibraryFollowExternalSymlinks(ctx context.Context, id LibraryID, enabled bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET follow_external_symlinks = ? WHERE id = ? AND trashed_at_ms IS NULL", boolToInt(enabled), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// SetLibraryMinFileSize sets the Library's minimum file size in bytes; zero
// removes the minimum. Operator-only; the graph layer gates the call.
func (s *Store) SetLibraryMinFileSize(ctx context.Context, id LibraryID, bytes int64) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	if bytes < 0 {
		return ValidationError("minimum file size cannot be negative")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET min_file_size = ? WHERE id = ?", bytes, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// SetLibraryAIIndexing flips the Library's AI-indexing opt-out. When
// disabled, the Enrichment Plugin must skip this Library and semantic search is
// never available for it. Operator-only; the graph layer gates the call.
func (s *Store) SetLibraryAIIndexing(ctx context.Context, id LibraryID, enabled bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET ai_indexing_enabled = ? WHERE id = ?", boolToInt(enabled), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// SetLibraryBacking sets the two orthogonal Library attributes:
// custodial (the backing-model axis — true means Beamfall holds the canonical
// copy and the durability contract applies, so the Library's trashed Media are
// never hard-purged) and encrypted (the at-rest regime is active). ENC-1 models
// the attributes and their invariants only — no key management, cipher, or
// sealing here (those are ENC-2/ENC-3). Operator-only; the graph layer gates
// the call.
func (s *Store) SetLibraryBacking(ctx context.Context, id LibraryID, custodial, encrypted bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.artworkBackingMu.Lock()
	defer s.artworkBackingMu.Unlock()
	if encrypted {
		if err := s.finishArtworkPublications(ctx, id); err != nil {
			return fmt.Errorf("reconciling artwork publications: %w", err)
		}
	}
	// The write lock also excludes uploaded candidate previews, which hold
	// the read lock from their plaintext check through the last write.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if !encrypted {
		var wasEncrypted int
		err := s.catalogR.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ?", id).Scan(&wasEncrypted)
		if errors.Is(err, sql.ErrNoRows) {
			return ValidationError("library not found")
		}
		if err != nil {
			return err
		}
		// A failed or interrupted purge must not become visible when an
		// operator backs out of an encryption change.
		if wasEncrypted != 0 {
			if err := s.reconcileArtworkCandidatePreviewsLocked(ctx); err != nil {
				return err
			}
		}
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !encrypted {
		// Polls without a catalogue may have treated documents as inapplicable.
		// When the catalogue becomes available, force a fresh feed and document pass.
		if _, err := tx.ExecContext(ctx, `
			UPDATE subscription SET etag = '', last_modified = '',
				refresh_requested_at_ms = max(refresh_requested_at_ms + 1, ?)
			WHERE library_id = ? AND EXISTS (SELECT 1 FROM library WHERE id = ? AND encrypted = 1)
		`, s.now().UnixMilli(), id, id); err != nil {
			return err
		}
	}
	if encrypted {
		live, err := liveSourcesExistTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if live {
			return ErrEncryptedLiveLibrary
		}
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE library SET custodial = ?, encrypted = ? WHERE id = ?",
		boolToInt(custodial), boolToInt(encrypted), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if encrypted {
		// Backing is durable before disposable caches and plaintext upload
		// and feed download staging are removed. A retry, startup or the
		// periodic sweeps reconcile again if this process is interrupted here.
		return errors.Join(
			s.reconcileArtworkCandidatePreviewsLocked(context.WithoutCancel(ctx)),
			s.discardEncryptedMediaUploadStagingLocked(context.WithoutCancel(ctx)),
			s.discardEncryptedLibrarySubscriptionStagingLocked(context.WithoutCancel(ctx), id),
		)
	}
	return nil
}

// UpdateLibraryRestricted toggles a Library's restriction flag. The
// caller (graph.setLibraryRestricted) has already established that the acting
// session may see and reveal the Library; this is the bare write. An unknown
// (or already-purged) Library is a ValidationError, mirroring SetLibraryBacking.
func (s *Store) UpdateLibraryRestricted(ctx context.Context, id LibraryID, restricted bool) error {
	if id == "" {
		return errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx,
		"UPDATE library SET is_restricted = ? WHERE id = ?",
		boolToInt(restricted), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ValidationError("library not found")
	}
	return nil
}

// ProfilesGrantedLibrary lists the (enabled) Profiles that hold a grant to the
// Library. It is the fan-out set for a restriction-change
// invalidation: a restriction toggle changes the visible set for exactly these
// Profiles, so each gets one Profile-gated client.invalidate. Disabled Profiles
// are excluded — their sessions are auth-rejected anyway, so an event for them
// would only ever be dropped.
func (s *Store) ProfilesGrantedLibrary(ctx context.Context, libraryID LibraryID) ([]ProfileID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.profilesGrantedLibraryLocked(ctx, libraryID)
}

func (s *Store) profilesGrantedLibraryLocked(ctx context.Context, libraryID LibraryID) ([]ProfileID, error) {
	rows, err := s.catalogR.QueryContext(ctx,
		`SELECT pl.profile_id FROM profile_library pl
		   JOIN profile p ON p.id = pl.profile_id
		  WHERE pl.library_id = ? AND p.disabled = 0
		  ORDER BY pl.profile_id`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var profiles []ProfileID
	for rows.Next() {
		var id ProfileID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		profiles = append(profiles, id)
	}
	return profiles, rows.Err()
}

// LibraryIndexStatus is one Library's embedding/enrichment progress for a given
// embedding kind (ADR-0041 §enrichment + ADR-0042-style operator view). Indexed
// is the count of live, non-trashed Media in the Library that have an embedding
// of the requested kind; Total is the count of live Media. AIIndexing reflects
// the per-Library opt-out — when false the Library is excluded from indexing
// regardless of counts. State is a derived label (off/empty/partial/complete).
type LibraryIndexStatus struct {
	LibraryID  LibraryID
	Title      string
	Indexed    int
	Total      int
	Failures   int
	AIIndexing bool
	State      string
}

// Index-status state labels (ADR-0041 §search-mode 4-state UX). off = the
// operator opted the Library out; empty = no Media indexed yet; partial = some
// but not all indexed; complete = every live Media has an embedding.
const (
	IndexStateOff      = "off"
	IndexStateEmpty    = "empty"
	IndexStatePartial  = "partial"
	IndexStateComplete = "complete"
)

// LibraryIndexStatuses reports per-Library embedding coverage for the given
// kind, reveal-and-Library filtered like every other read. Only Libraries
// visible under filter are returned, so a restricted Library's index progress
// is never an existence oracle for an unrevealed caller. Counts are computed in
// SQL; the candidate scope is the visible set established BEFORE counting.
func (s *Store) LibraryIndexStatuses(ctx context.Context, filter LibraryFilter, kind EmbeddingKind) ([]LibraryIndexStatus, error) {
	if kind == "" {
		return nil, ValidationError("embedding kind is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	out := []LibraryIndexStatus{}
	for _, library := range libraries {
		if !libraryVisible(library, filter) {
			continue
		}
		var total, indexed, failures int
		if err := s.catalogR.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM media WHERE library_id = ? AND trashed_at_ms IS NULL`,
			library.ID).Scan(&total); err != nil {
			return nil, err
		}
		if err := s.catalogR.QueryRowContext(ctx, `
			SELECT COUNT(DISTINCT m.id)
			FROM media m
			JOIN media_file mf ON mf.media_id = m.id
			JOIN media_embedding e ON e.media_fingerprint = mf.content_fingerprint
			WHERE m.library_id = ?
			  AND m.trashed_at_ms IS NULL
			  AND mf.missing_at_ms IS NULL
			  AND e.embedding_kind = ?`,
			library.ID, string(kind)).Scan(&indexed); err != nil {
			return nil, err
		}
		if err := s.catalogR.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM failed_enrichment f
			JOIN media m ON m.id = f.media_id
			WHERE m.library_id = ?
			  AND m.trashed_at_ms IS NULL
			  AND f.embedding_kind = ?`,
			library.ID, string(kind)).Scan(&failures); err != nil {
			return nil, err
		}
		out = append(out, LibraryIndexStatus{
			LibraryID:  library.ID,
			Title:      library.Title,
			Indexed:    indexed,
			Total:      total,
			Failures:   failures,
			AIIndexing: library.AIIndexing,
			State:      indexState(library.AIIndexing, indexed, total),
		})
	}
	return out, nil
}

// HasHiddenRestrictedLibraries reports whether any Library is hidden from the
// caller by the reveal contract (a restricted Library the filter excludes). It
// is the leak-safe signal behind search's restrictedResultsPresent (ADR-0041
// §106 / #106): a plain boolean meaning "you have locked content," never a
// title, id, or count. It says nothing about whether the current query would
// have matched hidden Media — only that hidden restricted Libraries exist.
func (s *Store) HasHiddenRestrictedLibraries(ctx context.Context, filter LibraryFilter) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return false, err
	}
	for _, library := range libraries {
		if library.IsRestricted && !libraryVisible(library, filter) {
			return true, nil
		}
	}
	return false, nil
}

// indexState derives the 4-state label from the opt-out flag and coverage.
func indexState(aiIndexing bool, indexed, total int) string {
	if !aiIndexing {
		return IndexStateOff
	}
	if indexed == 0 {
		return IndexStateEmpty
	}
	if indexed >= total {
		return IndexStateComplete
	}
	return IndexStatePartial
}

// Media returns a Media row only when it is visible under the provided filter.
func (s *Store) Media(ctx context.Context, id MediaID, filter LibraryFilter) (Media, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Media{}, err
	}
	return s.visibleMediaSQL(ctx, id, filter)
}

// MediaByIDs resolves a batch of Media ids through the caller's visibility
// filter, returning only the ids the caller can currently see, keyed by id.
// Hidden / restricted-unrevealed / out-of-filter ids are simply absent from the
// map (no error, no oracle). Used by the Station generator to resolve Collection
// seed members through the sealed-free music filter so non-music or hidden
// members never enter the candidate pool.
func (s *Store) MediaByIDs(ctx context.Context, ids []MediaID, filter LibraryFilter) (map[MediaID]Media, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.visibleMediaBatchSQL(ctx, ids, filter)
}

// MediaLibrary returns the Library a Media row belongs to, unfiltered.
// Server-internal callers only (identification's entity hydration scopes
// hydrated Entities to the identified Media's Library); reveal-filtered
// reads go through Media/SourceItems.
func (s *Store) MediaLibrary(ctx context.Context, id MediaID) (LibraryID, error) {
	if id == "" {
		return "", errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", err
	}
	return plane.libraryID, nil
}

// MediaClass returns a Media row's playback class without reveal filtering.
// Server-internal callers use it when they already resolved authority through a
// separate path; reveal-filtered reads go through Media/SourceItems.
func (s *Store) MediaClass(ctx context.Context, id MediaID) (MediaClass, error) {
	if id == "" {
		return "", errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", err
	}
	var class MediaClass
	err = plane.reader.QueryRowContext(ctx, `SELECT media_class FROM media WHERE id = ?`, id).Scan(&class)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("media not found")
	}
	return class, err
}

// MediaLibraryID returns the Library a Media belongs to, without reveal
// filtering. The Migration Wizard uses it to scope a path-matched item to the
// operator-chosen target Library (ADR-0037 §2.2 Profile/Library mapping): a
// match whose owning Library differs from the chosen one is treated as
// unmatched for that run, so an operator can route one server's history to one
// Library rather than the whole catalog. Server-internal, like MediaClass.
func (s *Store) MediaLibraryID(ctx context.Context, id MediaID) (LibraryID, error) {
	if id == "" {
		return "", errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var libraryID LibraryID
	err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, id).Scan(&libraryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("media not found")
	}
	return libraryID, err
}

// MediaFileExistsByFingerprint reports whether a live (non-missing) Media File
// already carries the given content fingerprint, returning the owning Media ID.
// Server-internal read for the ingest exact-duplicate skip: a
// byte-identical payload already in the catalog is never re-linked. Visibility
// gating is the caller's concern — this is a fingerprint identity check, not a
// content read.
func (s *Store) MediaFileExistsByFingerprint(ctx context.Context, fingerprint string) (MediaID, bool, error) {
	if fingerprint == "" {
		return "", false, errors.New("content fingerprint is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", false, err
	}
	var mediaID MediaID
	err := s.catalogR.QueryRowContext(ctx,
		"SELECT media_id FROM media_file WHERE content_fingerprint = ? AND missing_at_ms IS NULL",
		fingerprint,
	).Scan(&mediaID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return mediaID, true, nil
}

// LiveMediaFileExistsByFingerprint returns a public catalog match for either
// fingerprint. Missing files, trashed Media and trashed Libraries are excluded.
func (s *Store) LiveMediaFileExistsByFingerprint(ctx context.Context, sample, full string) (MediaID, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", false, err
	}
	return liveMediaFileByFingerprint(ctx, s.catalogR, sample, full)
}

func liveMediaFileByFingerprint(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sample, full string) (MediaID, bool, error) {
	var id MediaID
	err := db.QueryRowContext(ctx, `
		SELECT f.media_id
		FROM media_file f
		JOIN media m ON m.id = f.media_id
		JOIN library l ON l.id = m.library_id
		WHERE f.content_fingerprint IN (NULLIF(?, ''), NULLIF(?, ''))
		  AND f.missing_at_ms IS NULL AND m.trashed_at_ms IS NULL AND l.trashed_at_ms IS NULL
		ORDER BY f.content_fingerprint = ? DESC
		LIMIT 1
	`, sample, full, sample).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// SetMatchPinned sets the ADR-0009 §7 import match-pin on the
// media_file identified by content fingerprint (the file's stable identity,
// catalog 0053). A pinned match is operator/import-authoritative: a later rescan
// must leave it alone rather than re-identify it. This is the minimal set path
// of the schema reservation — the column (catalog 0055 / match_pinned) is SHARED
// with PIPE-1, which wires the "Fix match" mutation on top of it; FREEZE-3 owns
// the column and this set/read pair, PIPE-1 just consumes them. The bool reports
// whether a media_file carried the fingerprint (false = no such file, nothing
// updated), mirroring MediaFileExistsByFingerprint's found-convention.
func (s *Store) SetMatchPinned(ctx context.Context, fingerprint string, pinned bool) (bool, error) {
	if fingerprint == "" {
		return false, errors.New("content fingerprint is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	// Fix Match pins rows in the Media's own plane, so a fingerprint can live
	// in the shared catalog or in an unlocked Encrypted Library's plane.
	updated := false
	for _, plane := range s.allCatalogPlanesLocked() {
		result, err := plane.writer.ExecContext(ctx,
			"UPDATE media_file SET match_pinned = ? WHERE content_fingerprint = ?",
			boolToInt(pinned), fingerprint,
		)
		if err != nil {
			return false, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		updated = updated || affected > 0
	}
	return updated, nil
}

// PinMediaMatch pins the fingerprint of every file on a visible Media item,
// including missing Parts or Versions that might be rediscovered by a scan.
func (s *Store) PinMediaMatch(ctx context.Context, id MediaID, filter LibraryFilter) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, filter); err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx,
		"UPDATE media_file SET match_pinned = 1 WHERE media_id = ? AND content_fingerprint <> ''", id)
	return err
}

// SetMediaFileDecodeBroken records the result of a decode-verify pass over one
// Media item's available bytes (FEAT-8 / ADR-0009 §9 / catalog 0064). broken=1
// means the decode-verify sampling job hit a decode error or truncation on this
// Media's playable file(s); broken=0 clears the flag when a later pass decodes
// cleanly (self-healing after a re-encode/repair). decode_checked_at_ms is set
// to checkedAt on every pass so the Console can distinguish "checked, sound"
// from "never checked" (NULL). The flag is written to every available
// (non-missing) file of the Media — a Media with a missing file is already
// broken on the "bytes are gone" branch, so a stale flag on a missing row never
// matters. Returns whether any file row was updated (false = no available file).
func (s *Store) SetMediaFileDecodeBroken(ctx context.Context, id MediaID, broken bool, checkedAt time.Time) (bool, error) {
	if id == "" {
		return false, errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return false, err
	}
	result, err := plane.writer.ExecContext(ctx,
		"UPDATE media_file SET decode_broken = ?, decode_checked_at_ms = ? WHERE media_id = ? AND missing_at_ms IS NULL",
		boolToInt(broken), checkedAt.UTC().UnixMilli(), id,
	)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// SetMediaFileDecodeBrokenFile records a decode-verify verdict on the single
// available file of a Media item identified by its content fingerprint, so
// each Version/Part keeps its own result (CORE-0751). The bool reports whether
// a file was updated.
func (s *Store) SetMediaFileDecodeBrokenFile(ctx context.Context, id MediaID, fingerprint string, broken bool, checkedAt time.Time) (bool, error) {
	if id == "" || fingerprint == "" {
		return false, errors.New("media ID and content fingerprint are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return false, err
	}
	result, err := plane.writer.ExecContext(ctx,
		"UPDATE media_file SET decode_broken = ?, decode_checked_at_ms = ? WHERE media_id = ? AND content_fingerprint = ? AND missing_at_ms IS NULL",
		boolToInt(broken), checkedAt.UTC().UnixMilli(), id, fingerprint,
	)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// MatchPinned reports whether the media_file identified by content fingerprint
// carries the FREEZE-3 import match-pin (catalog 0055). Read side of the
// reservation PIPE-1's "Fix match" mutation consumes. The second bool reports
// whether a media_file carried the fingerprint (false = no such file).
func (s *Store) MatchPinned(ctx context.Context, fingerprint string) (bool, bool, error) {
	if fingerprint == "" {
		return false, false, errors.New("content fingerprint is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, false, err
	}
	// Read the plane Fix Match writes: the shared catalog or an unlocked
	// Encrypted Library's own DB. Any pinned row for the fingerprint wins.
	found := false
	for _, plane := range s.allCatalogPlanesLocked() {
		var pinned int
		err := plane.reader.QueryRowContext(ctx,
			"SELECT COALESCE(MAX(match_pinned), 0) FROM media_file WHERE content_fingerprint = ? HAVING COUNT(*) > 0",
			fingerprint,
		).Scan(&pinned)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, false, err
		}
		if pinned != 0 {
			return true, true, nil
		}
		found = true
	}
	return false, found, nil
}

// AllMediaIDs returns every Media ID, unfiltered. Server-internal callers only
// (background generation); reveal-filtered reads go through Media/SourceItems.
func (s *Store) AllMediaIDs(ctx context.Context) ([]MediaID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT id FROM media ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []MediaID
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// MediaIDsAfter returns at most limit Media IDs after the previous checkpoint
// ID. It is the keyset-paginated form used by resumable background sweeps. An
// empty after starts at the first ID, since every ID sorts after "".
func (s *Store) MediaIDsAfter(ctx context.Context, after MediaID, limit int) ([]MediaID, error) {
	if limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT id FROM media
		WHERE id > ?
		ORDER BY id
		LIMIT ?
	`, string(after), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]MediaID, 0, limit)
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// MaxMediaInsertSeq returns the durable insertion watermark, or zero before the
// first insertion. Deleting Media never lowers it. Like MediaIDsAfter, it reads
// the shared catalog plane; encrypted libraries have independent sequences.
func (s *Store) MaxMediaInsertSeq(ctx context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	var seq int64
	err := s.catalogR.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'media_insert_seq'), 0)`).Scan(&seq)
	return seq, err
}

// MediaInsertRef identifies a Media row and its insertion-order checkpoint.
type MediaInsertRef struct {
	ID        MediaID
	InsertSeq int64
}

// MediaIDsAfterInsertSeq returns at most limit Media rows above the exclusive insertion
// watermark, ordered by sequence, for post-scan Generated Assets catch-up.
func (s *Store) MediaIDsAfterInsertSeq(ctx context.Context, afterInsertSeq int64, limit int) ([]MediaInsertRef, error) {
	if limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT media_id, seq FROM media_insert_seq WHERE seq > ? ORDER BY seq LIMIT ?
	`, afterInsertSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := make([]MediaInsertRef, 0, limit)
	for rows.Next() {
		var ref MediaInsertRef
		if err := rows.Scan(&ref.ID, &ref.InsertSeq); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

// MediaIDsForLibrary lists every Media id in one Library from the Library's
// own catalog plane: the global catalog for a plaintext
// Library, or the per-Library encrypted DB when the Library is Custodial +
// Encrypted and Unsealed. It is a server-internal full-Library walk (the bulk
// photo-export job, ADR-0045 §2.9 mode 2), so it carries no reveal filtering —
// the caller owns visibility. A Sealed Encrypted Library has no readable plane
// and returns ErrEncryptedLibraryDBDisabled, which the export treats as "absent
// until Unsealed". IDs are returned in stable rowid order so re-runs and
// checkpoints see a deterministic sequence.
func (s *Store) MediaIDsForLibrary(ctx context.Context, libraryID LibraryID) ([]MediaID, error) {
	if libraryID == "" {
		return nil, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT id FROM media
		WHERE library_id = ? AND trashed_at_ms IS NULL
		ORDER BY rowid
	`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []MediaID{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// LibraryMediaIDsAfter lists up to limit live (not trashed) Media ids in one
// Library with an id greater than after, in id order, from the Library's own
// catalog plane. It is the keyset form of MediaIDsForLibrary for a durable job
// that checkpoints by Media id; like that walk it carries no reveal filtering.
func (s *Store) LibraryMediaIDsAfter(ctx context.Context, libraryID LibraryID, after MediaID, limit int) ([]MediaID, error) {
	if libraryID == "" {
		return nil, errors.New("library ID is required")
	}
	if limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT id FROM media
		WHERE library_id = ? AND trashed_at_ms IS NULL AND (? = '' OR id > ?)
		ORDER BY id
		LIMIT ?
	`, libraryID, string(after), string(after), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]MediaID, 0, limit)
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetPrimaryMediaFile records the current file path backing a Media item.
func (s *Store) SetPrimaryMediaFile(ctx context.Context, id MediaID, path string) error {
	if id == "" {
		return errors.New("media ID is required")
	}
	if path == "" {
		return errors.New("media file path is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if _, err := s.catalogPlaneForMediaLocked(ctx, id); err != nil {
		return err
	}
	fingerprint, err := HashMediaFileContent(path)
	if err != nil {
		return err
	}
	file := MediaFile{MediaID: id, Path: path, ContentFingerprint: fingerprint}
	return s.upsertMediaFile(ctx, file, time.Now().UTC())
}

// SetMultiPartMediaDuration updates a grouped multi-Part Media row's runtime
// to the summed duration across all Parts when that total differs.
func (s *Store) SetMultiPartMediaDuration(ctx context.Context, id MediaID, seconds int) (bool, error) {
	if seconds <= 0 || id == "" {
		return false, nil
	}
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return false, err
	}
	result, err := plane.writer.ExecContext(ctx, `
		UPDATE media SET duration_seconds = ?
		WHERE id = ? AND duration_seconds <> ? AND trashed_at_ms IS NULL
		  AND EXISTS (SELECT 1 FROM media_file mf WHERE mf.media_id = media.id AND mf.missing_at_ms IS NULL AND mf.part_ordinal > 0 AND mf.part_role = '')
	`, seconds, id, seconds)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	if !plane.encrypted {
		s.emitMediaUpdated(ctx, id)
	}
	return true, nil
}

// StoredFingerprint is the cheap-triple identity a scan reuses when a file is
// unchanged: the content fingerprint last computed for the file at Path, plus
// the (size, mtime) that hash was taken at. OK is false when no available
// (non-missing) row exists for the path.
type StoredFingerprint struct {
	// MediaID is the Media the stored file belongs to (CORE-0369).
	MediaID            MediaID
	ContentFingerprint string
	SizeBytes          int64
	ModTime            time.Time
	// Identity is the file-system identity the last scan recorded for the
	// file; zero when none was recorded (CORE-0701).
	Identity FileIdentity
	// FromCopy reports whether the lookup fell back to media_file_copy
	// (CORE-4297).
	FromCopy bool
	OK       bool
}

// FileIdentity is a scanned file's file-system identity: its device and inode
// numbers and its inode change time in nanoseconds, as raw 64-bit values. A
// zero Inode means unknown (a platform without inode numbers, or a row no
// scan has recorded one for since catalog 0185), and a scan then falls back to
// size and mtime alone (CORE-0701).
type FileIdentity struct {
	Device  int64
	Inode   int64
	CtimeNS int64
}

// Known reports whether the identity carries an inode number.
func (i FileIdentity) Known() bool { return i.Inode != 0 }

// Unchanged reports whether observed may be the same, unchanged file that i
// was recorded for. Device, inode and ctime must all match when both sides
// are known; any write to the file, a replacement at its path or a metadata
// change moves its ctime. An unknown side gives no evidence, so it leaves the
// decision to size and mtime.
func (i FileIdentity) Unchanged(observed FileIdentity) bool {
	return !i.Known() || !observed.Known() || i == observed
}

// MediaFileFingerprintByPath reads the stored fingerprint and file stats for
// an available path in the public catalog.
func (s *Store) MediaFileFingerprintByPath(ctx context.Context, path string) (StoredFingerprint, error) {
	return s.mediaFileFingerprintByPath(ctx, path, "")
}

// SetProbedMediaDuration fills a missing runtime from the primary single-Part
// Version's active file. A scan may have replaced the file or filled the runtime
// while playback was probing it. The result reports whether a row changed.
func (s *Store) SetProbedMediaDuration(ctx context.Context, libraryID LibraryID, id MediaID, fingerprint, path string, seconds int) (bool, error) {
	if seconds <= 0 {
		return false, nil
	}
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	// Keep the chosen catalog writable only under the backing and unlock state
	// observed here, including while a Library's backing is being changed.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return false, err
	}
	var trashed bool
	if err := s.catalogR.QueryRowContext(ctx, `SELECT trashed_at_ms IS NOT NULL FROM library WHERE id = ?`, libraryID).Scan(&trashed); err != nil {
		return false, err
	}
	if trashed {
		return false, nil
	}
	result, err := plane.writer.ExecContext(ctx, `
		WITH primary_file AS (
			SELECT content_fingerprint, path, version_label, missing_at_ms
			FROM media_file
			WHERE media_id = ? AND part_ordinal = 0
			ORDER BY version_label, missing_at_ms IS NOT NULL LIMIT 1
		)
		UPDATE media SET duration_seconds = ?
		WHERE id = ? AND library_id = ? AND duration_seconds = 0 AND trashed_at_ms IS NULL
		  AND EXISTS (
			SELECT 1 FROM primary_file f
			WHERE f.content_fingerprint = ? AND f.path = ? AND f.missing_at_ms IS NULL
			  AND NOT EXISTS (
				SELECT 1 FROM media_file p
				WHERE p.media_id = media.id AND p.version_label = f.version_label AND p.part_ordinal > 0 AND p.part_role = ''
			  )
		  )
	`, id, seconds, id, libraryID, fingerprint, path)
	if err != nil {
		return false, err
	}
	updated, err := result.RowsAffected()
	return updated > 0, err
}

// LibraryFilePathsWithoutFieldOrAttempt returns the available first-part file
// paths of the Library's Media of class (or any class when empty) that hold no
// field value or provenance/attempt marker for field.
func (s *Store) LibraryFilePathsWithoutFieldOrAttempt(ctx context.Context, libraryID LibraryID, class MediaClass, field string) (map[string]struct{}, error) {
	if libraryID == "" || field == "" {
		return nil, errors.New("library ID and field are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT f.path
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL AND f.part_ordinal = 0
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
		  AND (? = '' OR m.media_class = ?)
		  AND NOT EXISTS (SELECT 1 FROM media_field_date d WHERE d.media_id = m.id AND d.field = ?)
		  AND NOT EXISTS (SELECT 1 FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?)
		  AND NOT EXISTS (SELECT 1 FROM media_field_int i WHERE i.media_id = m.id AND i.field = ?)
		  AND NOT EXISTS (SELECT 1 FROM media_field_real r WHERE r.media_id = m.id AND r.field = ?)
		  AND NOT EXISTS (SELECT 1 FROM media_field_provenance p WHERE p.media_id = m.id AND p.field = ?)
	`, libraryID, string(class), string(class), field, field, field, field, field)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out[path] = struct{}{}
	}
	return out, rows.Err()
}

// MarkMediaFieldAttempted records a scan-tier attempt marker for field on id
// when no provenance record already exists, so unchanged files without that
// field are not re-probed on every rescan while preserving any stronger source.
func (s *Store) MarkMediaFieldAttempted(ctx context.Context, id MediaID, field string) error {
	if id == "" || field == "" {
		return errors.New("media ID and field are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO media_field_provenance(media_id, field, source) VALUES (?, ?, ?)
		ON CONFLICT(media_id, field) DO NOTHING
	`, id, field, string(MutationSourceScan))
	return err
}

// MediaFileFingerprintInLibrary reads the available path from the library's
// catalog, including an encrypted catalog while it is unsealed.
func (s *Store) MediaFileFingerprintInLibrary(ctx context.Context, libraryID LibraryID, path string) (StoredFingerprint, error) {
	if libraryID == "" {
		return StoredFingerprint{}, errors.New("library ID is required")
	}
	return s.mediaFileFingerprintByPath(ctx, path, libraryID)
}

func (s *Store) mediaFileFingerprintByPath(ctx context.Context, path string, libraryID LibraryID) (StoredFingerprint, error) {
	if path == "" {
		return StoredFingerprint{}, errors.New("path is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return StoredFingerprint{}, err
	}
	var fp StoredFingerprint
	var mtimeMS int64
	reader := s.catalogR
	query := `
		SELECT media_id, content_fingerprint, size_bytes, mtime_ms, stat_device, stat_inode, stat_ctime_ns
		FROM media_file
		WHERE path = ? AND missing_at_ms IS NULL
	`
	args := []any{path}
	if libraryID != "" {
		plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
		if err != nil {
			return StoredFingerprint{}, err
		}
		reader = plane.reader
		query += " AND (SELECT library_id FROM media WHERE id = media_file.media_id) = ?"
		args = append(args, libraryID)
	}
	err := reader.QueryRowContext(ctx, query, args...).Scan(&fp.MediaID, &fp.ContentFingerprint, &fp.SizeBytes, &mtimeMS,
		&fp.Identity.Device, &fp.Identity.Inode, &fp.Identity.CtimeNS)
	if errors.Is(err, sql.ErrNoRows) {
		copyQuery := `
			SELECT f.media_id, c.content_fingerprint, c.size_bytes, c.mtime_ms
			FROM media_file_copy c
			JOIN media_file f ON f.content_fingerprint = c.content_fingerprint AND f.missing_at_ms IS NULL
			WHERE c.path = ?
		`
		if libraryID != "" {
			copyQuery += " AND (SELECT library_id FROM media WHERE id = f.media_id) = ?"
		}
		err = reader.QueryRowContext(ctx, copyQuery, args...).Scan(&fp.MediaID, &fp.ContentFingerprint, &fp.SizeBytes, &mtimeMS)
		if errors.Is(err, sql.ErrNoRows) {
			return StoredFingerprint{}, nil
		}
		if err != nil {
			return StoredFingerprint{}, err
		}
		fp.ModTime = mediaFileMillisToTime(mtimeMS)
		fp.FromCopy = true
		fp.OK = true
		return fp, nil
	}
	if err != nil {
		return StoredFingerprint{}, err
	}
	fp.ModTime = mediaFileMillisToTime(mtimeMS)
	fp.OK = true
	return fp, nil
}

// MovedMediaFile is a catalogued file whose recorded device and inode match a
// file a scan found at another path: the candidate for a rename or move.
type MovedMediaFile struct {
	Path   string
	Stored StoredFingerprint
}

// MovedMediaFileByIdentity returns the Library's one non-provisional file row,
// live or missing, recorded with identity's device and inode at a path other
// than path, taking the newest row at each path. OK is false when there is
// none, or rows at more than one path (hard links leave the move ambiguous). The caller still checks size, mtime and content
// and that the old path is gone before relinking (CORE-0701).
func (s *Store) MovedMediaFileByIdentity(ctx context.Context, libraryID LibraryID, path string, identity FileIdentity) (MovedMediaFile, error) {
	if libraryID == "" {
		return MovedMediaFile{}, errors.New("library ID is required")
	}
	if !identity.Known() {
		return MovedMediaFile{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MovedMediaFile{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return MovedMediaFile{}, err
	}
	// An in-place edit leaves the superseded row at the same path with the
	// same inode, so only the most recently seen row per path is a candidate.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT path, media_id, content_fingerprint, size_bytes, mtime_ms, stat_device, stat_inode, stat_ctime_ns
		FROM (
		  SELECT f.*, ROW_NUMBER() OVER (
		    PARTITION BY f.path ORDER BY f.last_seen_at_ms DESC, f.missing_at_ms IS NULL DESC, f.rowid DESC
		  ) AS newest
		  FROM media_file f JOIN media m ON m.id = f.media_id
		  WHERE f.stat_device = ? AND f.stat_inode = ? AND f.stat_inode <> 0 AND f.path <> ?
		    AND f.provisional = 0 AND m.library_id = ? AND m.trashed_at_ms IS NULL
		)
		WHERE newest = 1
		LIMIT 2
	`, identity.Device, identity.Inode, path, libraryID)
	if err != nil {
		return MovedMediaFile{}, err
	}
	defer rows.Close()
	var found []MovedMediaFile
	for rows.Next() {
		var moved MovedMediaFile
		var mtimeMS int64
		if err := rows.Scan(&moved.Path, &moved.Stored.MediaID, &moved.Stored.ContentFingerprint, &moved.Stored.SizeBytes, &mtimeMS,
			&moved.Stored.Identity.Device, &moved.Stored.Identity.Inode, &moved.Stored.Identity.CtimeNS); err != nil {
			return MovedMediaFile{}, err
		}
		moved.Stored.ModTime = mediaFileMillisToTime(mtimeMS)
		moved.Stored.OK = true
		found = append(found, moved)
	}
	if err := rows.Err(); err != nil {
		return MovedMediaFile{}, err
	}
	if len(found) != 1 {
		return MovedMediaFile{}, nil
	}
	return found[0], nil
}

// relinkMovedMediaFileSQL seeks one row by fingerprint and checks its Library
// through that row's Media, so its cost does not grow with the Library.
const relinkMovedMediaFileSQL = `
	UPDATE media_file
	SET path = ?, missing_at_ms = NULL, last_seen_at_ms = ?,
	    mtime_ms = CASE WHEN ? THEN 0 ELSE mtime_ms END,
	    stat_device = ?, stat_inode = ?, stat_ctime_ns = ?
	WHERE content_fingerprint = ? AND path = ? AND provisional = 0
	  AND EXISTS (SELECT 1 FROM media WHERE media.id = media_file.media_id
	    AND media.library_id = ? AND media.trashed_at_ms IS NULL)
	  AND NOT EXISTS (SELECT 1 FROM media_file live WHERE live.path = ? AND live.missing_at_ms IS NULL)
	  AND (missing_at_ms IS NULL OR NOT EXISTS (
	    SELECT 1 FROM media_file live
	    WHERE live.media_id = media_file.media_id AND live.version_label = media_file.version_label
	      AND live.missing_at_ms IS NULL
	      AND (live.part_ordinal = media_file.part_ordinal
	        OR (live.part_role = 'motion' AND media_file.part_role = 'motion'))
	  ))
	`

// RelinkMovedMediaFile moves the Library's file row for fingerprint from from
// to to, keeping its Media and Version/Part slot, so the Media's user state
// and metadata stay with the renamed or moved file instead of a new Media
// taking its bytes. A missing row comes back live. It reports false, changing
// nothing, when the row is gone, its Media is trashed, another live file holds
// to, or another live file has since taken the row's slot (CORE-0701).
func (s *Store) RelinkMovedMediaFile(ctx context.Context, libraryID LibraryID, fingerprint, from, to string, identity FileIdentity, seenAt time.Time, refreshTags bool) (bool, error) {
	if libraryID == "" {
		return false, errors.New("library ID is required")
	}
	if fingerprint == "" || from == "" || to == "" {
		return false, errors.New("fingerprint and both paths are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return false, err
	}
	// Invalidate the stat fast path in the same write as a tag-aware move.
	// If interrupted before import, the next scan must parse the new path.
	result, err := plane.writer.ExecContext(ctx, relinkMovedMediaFileSQL, to, timeToMillis(seenAt), refreshTags, identity.Device, identity.Inode, identity.CtimeNS,
		fingerprint, from, libraryID, to)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return changed == 1, nil
}

// recordMediaFileIdentitySQL runs once per scanned file. It seeks one row and
// checks the Library through that row's Media; listing the Library's Media here
// would make a scan quadratic in Library size.
const recordMediaFileIdentitySQL = `
	UPDATE media_file
	SET stat_device = ?, stat_inode = ?, stat_ctime_ns = ?
	WHERE path = ? AND content_fingerprint = ? AND missing_at_ms IS NULL
	  AND EXISTS (SELECT 1 FROM media WHERE media.id = media_file.media_id AND media.library_id = ?)
	  AND (stat_device, stat_inode, stat_ctime_ns) <> (?, ?, ?)
	`

// RecordMediaFileIdentity stores the file-system identity a scan observed for
// the Library's live file row at path with fingerprint, once the scan has
// verified or imported those bytes. A row that already carries identity, or
// none at all, is left unchanged (CORE-0701).
func (s *Store) RecordMediaFileIdentity(ctx context.Context, libraryID LibraryID, path, fingerprint string, identity FileIdentity) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if path == "" || fingerprint == "" || !identity.Known() {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, recordMediaFileIdentitySQL, identity.Device, identity.Inode, identity.CtimeNS, path, fingerprint, libraryID,
		identity.Device, identity.Inode, identity.CtimeNS)
	return err
}

// The media_file column uses zero for unknown mtimes. Reserve an otherwise
// unused value for the epoch so a verified timestamp survives a reopen.
const mediaFileEpochMillis int64 = -1 << 63

// MediaFileModTimeMatches compares recorded and observed mtimes with the
// original writer's millisecond rounding, including timestamps before 1970.
func MediaFileModTimeMatches(recorded, observed time.Time) bool {
	return !recorded.IsZero() && !observed.IsZero() && timeToMillis(recorded) == timeToMillis(observed)
}

func mediaFileTimeToMillis(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	millis := timeToMillis(value)
	if millis == 0 {
		return mediaFileEpochMillis
	}
	return millis
}

func mediaFileMillisToTime(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	if value == mediaFileEpochMillis {
		value = 0
	}
	return time.UnixMilli(value).UTC()
}

// PrimaryMediaFile returns the file backing a visible Media item. With 1:N
// files (ADR-0009 §2 Versions/Parts) this is the first available file in
// (VersionLabel, PartOrdinal) order — the default Version's first Part. It is
// the backstop for callers that don't negotiate a Version (fingerprint lookups,
// asset routing); playback uses MediaFilesForMedia to pick the best Version.
func (s *Store) PrimaryMediaFile(ctx context.Context, id MediaID, filter LibraryFilter) (MediaFile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaFile{}, err
	}
	if _, err := s.visibleMediaSQL(ctx, id, filter); err != nil {
		return MediaFile{}, err
	}
	return s.primaryMediaFileSQL(ctx, id)
}

// MediaFilesForMedia returns every available file backing a visible Media item,
// ordered by (VersionLabel, PartOrdinal) — so files group into Versions and the
// Parts of each Version are in timeline order. A single-file
// Media returns one file (default Version "", PartOrdinal 0), identical to
// PrimaryMediaFile. Playback negotiates the best Version for the client over
// this set before deciding direct-play vs transcode.
func (s *Store) MediaFilesForMedia(ctx context.Context, id MediaID, filter LibraryFilter) ([]MediaFile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.visibleMediaSQL(ctx, id, filter); err != nil {
		return nil, err
	}
	return s.mediaFilesForMediaSQL(ctx, id)
}

// MediaFactsFingerprint names the file whose probe facts the Media row holds:
// the first Version in label order (part 0), counting files marked missing.
// Frame size is stored only on the row, so playback trusts it for this file
// alone. While that file is missing every live Version is judged as one of
// unknown frame size. versioned reports whether the Media holds two or more
// Versions, counting missing files, so playback keeps treating it as
// multi-Version while only one Version is live.
func (s *Store) MediaFactsFingerprint(ctx context.Context, id MediaID) (fingerprint string, versioned bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", false, err
	}
	if fingerprint, err = firstVersionFingerprintSQL(ctx, plane.reader, id); err != nil {
		return "", false, err
	}
	var labels int
	if err := plane.reader.QueryRowContext(ctx,
		"SELECT COUNT(DISTINCT version_label) FROM media_file WHERE media_id = ? AND part_ordinal = 0", id,
	).Scan(&labels); err != nil {
		return "", false, err
	}
	return fingerprint, labels > 1, nil
}

// MediaFilesForLibrary returns every live file in a Library, unfiltered. This
// is a server-internal scan/maintenance read; caller-owned reveal-filtered
// reads go through SourceItems/MediaFilesForMedia.
func (s *Store) MediaFilesForLibrary(ctx context.Context, libraryID LibraryID) ([]MediaFile, error) {
	if libraryID == "" {
		return nil, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	return s.mediaFilesForLibrarySQL(ctx, plane.reader, libraryID)
}

// ForEachMediaFileForLibrary streams every live file in a Library without
// materializing the whole result set.
func (s *Store) ForEachMediaFileForLibrary(ctx context.Context, libraryID LibraryID, yield func(MediaFile) error) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if yield == nil {
		return errors.New("yield is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	return s.forEachMediaFileForLibrarySQL(ctx, plane.reader, libraryID, yield)
}

// dirPrefix is dir followed by one path separator: the prefix every path under
// dir starts with. A filesystem or drive root ("/" or `D:\`) already ends in a
// separator, so it is not doubled.
func dirPrefix(dir string) string {
	if strings.HasSuffix(dir, string(filepath.Separator)) {
		return dir
	}
	return dir + string(filepath.Separator)
}

// MarkMissingMediaFilesNotSeenSince marks live files under root missing when a
// completed full scan did not refresh them.
func (s *Store) MarkMissingMediaFilesNotSeenSince(ctx context.Context, libraryID LibraryID, root string, since time.Time) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if root == "" {
		return errors.New("scan root is required")
	}
	if since.IsZero() {
		return errors.New("scan start is required")
	}
	root = filepath.Clean(root)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	prefix := dirPrefix(root)
	likePrefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Copies the scan did not see are gone; a file that is gone moves onto a
	// copy that remains before the rest is marked missing (CORE-2775).
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM media_file_copy_sidecar
		WHERE path IN (
		  SELECT c.path FROM media_file_copy c
		  WHERE c.last_seen_at_ms < ?
		    AND (c.path = ? OR c.path LIKE ? ESCAPE '\')
		    AND c.content_fingerprint IN (SELECT f.content_fingerprint FROM media_file f
		      JOIN media m ON m.id = f.media_id WHERE m.library_id = ?)
		)
	`, timeToMillis(since), root, likePrefix, libraryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM media_file_copy
		WHERE last_seen_at_ms < ?
		  AND (path = ? OR path LIKE ? ESCAPE '\')
		  AND content_fingerprint IN (SELECT f.content_fingerprint FROM media_file f
		    JOIN media m ON m.id = f.media_id WHERE m.library_id = ?)
	`, timeToMillis(since), root, likePrefix, libraryID); err != nil {
		return err
	}
	if err := promoteMediaFileCopiesTx(ctx, tx, libraryID, timeToMillis(since),
		`f.path = ? OR f.path LIKE ? ESCAPE '\'`, root, likePrefix); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE media_file
		SET missing_at_ms = ?
		WHERE missing_at_ms IS NULL
		  AND last_seen_at_ms < ?
		  AND (path = ? OR path LIKE ? ESCAPE '\')
		  AND media_id IN (SELECT id FROM media WHERE library_id = ?)
	`, timeToMillis(time.Now().UTC()), timeToMillis(since), root, likePrefix, libraryID); err != nil {
		return err
	}
	return tx.Commit()
}

// mediaFileCopyPromotionSQL selects the copy that takes over each unseen live
// file. pathClause is one of two fixed clauses in this file; values stay bound.
func mediaFileCopyPromotionSQL(pathClause string) string {
	return `
	SELECT f.content_fingerprint, c.path, c.size_bytes, c.mtime_ms, c.last_seen_at_ms
	FROM media_file f
	JOIN media_file_copy c ON c.path = (
	  SELECT cc.path FROM media_file_copy cc
	  WHERE cc.content_fingerprint = f.content_fingerprint
	    AND NOT EXISTS (SELECT 1 FROM media_file o WHERE o.path = cc.path AND o.missing_at_ms IS NULL)
	  ORDER BY cc.last_seen_at_ms DESC, cc.path LIMIT 1)
	WHERE f.missing_at_ms IS NULL AND f.last_seen_at_ms < ? AND (` + pathClause + `)
	  AND EXISTS (SELECT 1 FROM media m WHERE m.id = f.media_id AND m.library_id = ?)
	`
}

// promoteMediaFileCopiesTx moves each live file of the Library not seen since
// sinceMS whose path matches pathClause (over media_file f) onto its most
// recently seen copy, so its Media stays playable from a copy that remains
// (CORE-2775). A copy whose path a live file already holds is left alone.
func promoteMediaFileCopiesTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID, sinceMS int64, pathClause string, pathArgs ...any) error {
	args := append([]any{sinceMS}, pathArgs...)
	args = append(args, libraryID)
	rows, err := tx.QueryContext(ctx, mediaFileCopyPromotionSQL(pathClause), args...)
	if err != nil {
		return err
	}
	type promotion struct {
		fingerprint, path       string
		size, mtime, lastSeenMS int64
	}
	var promotions []promotion
	for rows.Next() {
		var p promotion
		if err := rows.Scan(&p.fingerprint, &p.path, &p.size, &p.mtime, &p.lastSeenMS); err != nil {
			_ = rows.Close()
			return err
		}
		promotions = append(promotions, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range promotions {
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_file_sidecar_caption WHERE content_fingerprint = ? AND managed_library_id = ''`, p.fingerprint); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO media_file_sidecar_caption(
			  content_fingerprint, rel_path, kind, format, language, is_forced, is_sdh)
			SELECT ?, rel_path, kind, format, language, is_forced, is_sdh
			FROM media_file_copy_sidecar
			WHERE path = ?
		`, p.fingerprint, p.path); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_file_copy_sidecar WHERE path = ?`, p.path); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_file_copy WHERE path = ?`, p.path); err != nil {
			return err
		}
		// Keep the copy's stat but reopen path-derived tag hydration.
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_field_int
		    WHERE media_id = (SELECT media_id FROM media_file WHERE content_fingerprint = ?)
		      AND EXISTS (SELECT 1 FROM media_field_provenance p
		        WHERE p.media_id = media_field_int.media_id AND p.field = ? || media_field_int.field AND p.source = ?)
		      AND NOT EXISTS (SELECT 1 FROM media_field_provenance p
		        WHERE p.media_id = media_field_int.media_id AND p.field = media_field_int.field
		          AND p.source IN (?, ?, ?))`, p.fingerprint, tagMarkerPrefix, MutationSourceScan,
			MutationSourceManual, MutationSourceLocal, MutationSourceOperator); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file
			SET path = ?, size_bytes = ?, mtime_ms = ?, last_seen_at_ms = ?,
			  stat_device = 0, stat_inode = 0, stat_ctime_ns = 0
			WHERE content_fingerprint = ?
		`, p.path, p.size, p.mtime, p.lastSeenMS, p.fingerprint); err != nil {
			return err
		}
	}
	return nil
}

// The per-path statements behind MarkMediaFileMissing each seek by path and
// check the Library through that one row.
const deletePathCopySidecarsSQL = `
	DELETE FROM media_file_copy_sidecar
	WHERE path IN (
	  SELECT c.path FROM media_file_copy c
	  WHERE c.path = ?
	    AND EXISTS (SELECT 1 FROM media_file f JOIN media m ON m.id = f.media_id
	      WHERE f.content_fingerprint = c.content_fingerprint AND m.library_id = ?)
	)
	`

const deletePathCopySQL = `
	DELETE FROM media_file_copy
	WHERE path = ?
	  AND EXISTS (SELECT 1 FROM media_file f JOIN media m ON m.id = f.media_id
	    WHERE f.content_fingerprint = media_file_copy.content_fingerprint AND m.library_id = ?)
	`

const markMediaFileMissingSQL = `
	UPDATE media_file
	SET missing_at_ms = ?
	WHERE missing_at_ms IS NULL
	  AND path = ?
	  AND EXISTS (SELECT 1 FROM media WHERE media.id = media_file.media_id AND media.library_id = ?)
	`

// MarkMediaFileMissing marks one live file of a Library missing. A scan calls
// it for a catalogued file it now deliberately leaves out, so that file leaves
// the catalog even when the missing-ratio guard holds back the end-of-scan
// missing pass, and it never counts toward that guard (CORE-1833).
func (s *Store) MarkMediaFileMissing(ctx context.Context, libraryID LibraryID, path string) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if path == "" {
		return errors.New("path is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A copy at path just stops being one; a file at path moves onto a copy
	// that remains (CORE-2775).
	if _, err := tx.ExecContext(ctx, deletePathCopySidecarsSQL, path, libraryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, deletePathCopySQL, path, libraryID); err != nil {
		return err
	}
	if err := promoteMediaFileCopiesTx(ctx, tx, libraryID, math.MaxInt64, `f.path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, markMediaFileMissingSQL, timeToMillis(time.Now().UTC()), path, libraryID); err != nil {
		return err
	}
	return tx.Commit()
}

// LiveFingerprintPath returns the current primary path for these bytes
// within one library. A move across filesystems cannot use inode identity.
func (s *Store) LiveFingerprintPath(ctx context.Context, libraryID LibraryID, fingerprint string) (string, error) {
	return s.fingerprintPath(ctx, libraryID, fingerprint, false)
}

// RecoverableFingerprintPath includes missing files. Even a renamed
// restore can recover its original Media ID from the fingerprint alone.
func (s *Store) RecoverableFingerprintPath(ctx context.Context, libraryID LibraryID, fingerprint string) (string, error) {
	return s.fingerprintPath(ctx, libraryID, fingerprint, true)
}

func (s *Store) fingerprintPath(ctx context.Context, libraryID LibraryID, fingerprint string, includeMissing bool) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return "", err
	}
	var path string
	err = plane.reader.QueryRowContext(ctx, `SELECT f.path FROM media_file f JOIN media m ON m.id=f.media_id
        WHERE f.content_fingerprint=? AND (f.missing_at_ms IS NULL OR (? AND NOT EXISTS (
            SELECT 1 FROM media_file live WHERE live.media_id = f.media_id AND live.missing_at_ms IS NULL
              AND live.version_label = f.version_label AND live.part_ordinal = f.part_ordinal)))
          AND m.library_id=? AND m.trashed_at_ms IS NULL`, fingerprint, includeMissing, libraryID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return path, err
}

// The statements behind KeepMediaFilesPresentUnder run once per file a scan
// could not judge. They seek the path and the half-open range beneath it, since
// LIKE cannot use the path index. Each OR branch repeats missing_at_ms IS NULL,
// without which SQLite cannot use the partial path index.
const keepMediaFilesPresentSQL = `
	UPDATE media_file
	SET last_seen_at_ms = MAX(last_seen_at_ms, ?)
	WHERE ((missing_at_ms IS NULL AND path = ?) OR (missing_at_ms IS NULL AND path >= ? AND path < ?))
	  AND EXISTS (SELECT 1 FROM media WHERE media.id = media_file.media_id AND media.library_id = ?)
	`

const keepMediaFileCopiesPresentSQL = `
	UPDATE media_file_copy
	SET last_seen_at_ms = MAX(last_seen_at_ms, ?)
	WHERE (path = ? OR (path >= ? AND path < ?))
	  AND EXISTS (SELECT 1 FROM media_file f JOIN media m ON m.id = f.media_id
	    WHERE f.content_fingerprint = media_file_copy.content_fingerprint AND m.library_id = ?)
	`

// KeepMediaFilesPresentUnder refreshes last_seen for the live files of a
// Library at path or beneath it, so the end-of-scan missing pass leaves them
// alone. A scan calls it for a path it could not judge this time (an
// unreadable directory or file, or one still being written): the file is
// still there, it was just not verified (CORE-0701).
func (s *Store) KeepMediaFilesPresentUnder(ctx context.Context, libraryID LibraryID, path string, seenAt time.Time) error {
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if path == "" {
		return errors.New("path is required")
	}
	if seenAt.IsZero() {
		return errors.New("seen time is required")
	}
	path = filepath.Clean(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	low := dirPrefix(path)
	high := low[:len(low)-1] + string(filepath.Separator+1)
	if _, err := plane.writer.ExecContext(ctx, keepMediaFilesPresentSQL, timeToMillis(seenAt.UTC()), path, low, high, libraryID); err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, keepMediaFileCopiesPresentSQL, timeToMillis(seenAt.UTC()), path, low, high, libraryID)
	return err
}

// FastPathSnapshot holds the read-only catalog state needed by the scan's
// fast path to decide whether an unchanged file can skip ImportMediaFile.
type FastPathSnapshot struct {
	Media           Media
	TitleIdentified bool
	YearIdentified  bool
	Extra           bool
	VersionLabel    string
	Sidecars        []MediaFileSidecarCaption
	OK              bool
	// PartOrdinal is the file's place among its Media's Parts, and PartCount
	// the number of live Parts in the default Version.
	PartOrdinal int
	PartCount   int
	// CopyOf is the path of the file row that a further copy belongs to.
	CopyOf string
}

// FastPathMediaSnapshot reads the current Media, file VersionLabel, and
// recorded sidecars for an unchanged fast-path file without opening a write
// transaction.
func (s *Store) FastPathMediaSnapshot(ctx context.Context, libraryID LibraryID, mediaID MediaID, path, fingerprint string, fromCopy bool) (FastPathSnapshot, error) {
	if libraryID == "" || mediaID == "" || path == "" || fingerprint == "" {
		return FastPathSnapshot{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FastPathSnapshot{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return FastPathSnapshot{}, err
	}
	var snap FastPathSnapshot
	var summary sql.NullString
	var year sql.NullInt64
	var titleID, yearID, extra int
	err = plane.reader.QueryRowContext(ctx, `
		SELECT id, library_id, title, summary, year, duration_seconds, container, codec, video_width, video_height, media_class, title_identified, year_identified, extra, multipart_duration_ms
		FROM media
		WHERE id = ? AND library_id = ? AND trashed_at_ms IS NULL
	`, mediaID, libraryID).Scan(
		&snap.Media.ID, &snap.Media.LibraryID, &snap.Media.Title, &summary, &year,
		&snap.Media.DurationSeconds, &snap.Media.Container, &snap.Media.Codec,
		&snap.Media.VideoWidth, &snap.Media.VideoHeight, &snap.Media.Class,
		&titleID, &yearID, &extra, &snap.Media.MultiPartDurationMillis,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return FastPathSnapshot{}, nil
	}
	if err != nil {
		return FastPathSnapshot{}, err
	}
	snap.Media.Summary = summary.String
	if year.Valid {
		snap.Media.Year = int(year.Int64)
	}
	snap.TitleIdentified = titleID != 0
	snap.YearIdentified = yearID != 0
	snap.Extra = extra != 0

	if fromCopy {
		err = plane.reader.QueryRowContext(ctx, `
			SELECT f.path FROM media_file_copy c
			JOIN media_file f ON f.content_fingerprint = c.content_fingerprint AND f.missing_at_ms IS NULL
			WHERE c.path = ? AND c.content_fingerprint = ? AND f.media_id = ?
		`, path, fingerprint, mediaID).Scan(&snap.CopyOf)
		if errors.Is(err, sql.ErrNoRows) {
			return FastPathSnapshot{}, nil
		}
		if err != nil {
			return FastPathSnapshot{}, err
		}
		sidecars, err := s.mediaFileCopySidecarsSQL(ctx, path)
		if err != nil {
			return FastPathSnapshot{}, err
		}
		snap.Sidecars = sidecars
		snap.OK = true
		return snap, nil
	}

	err = plane.reader.QueryRowContext(ctx, `
		SELECT version_label, part_ordinal,
		  (SELECT COUNT(*) FROM media_file p WHERE p.media_id = f.media_id AND p.version_label = '' AND p.missing_at_ms IS NULL)
		FROM media_file f
		WHERE media_id = ? AND path = ? AND content_fingerprint = ? AND missing_at_ms IS NULL
	`, mediaID, path, fingerprint).Scan(&snap.VersionLabel, &snap.PartOrdinal, &snap.PartCount)
	if errors.Is(err, sql.ErrNoRows) {
		return FastPathSnapshot{}, nil
	}
	if err != nil {
		return FastPathSnapshot{}, err
	}
	sidecars, err := s.mediaFileSidecarCaptionsSQL(ctx, mediaID, fingerprint)
	if err != nil {
		return FastPathSnapshot{}, err
	}
	snap.Sidecars = sidecars
	snap.OK = true
	return snap, nil
}

// TouchMediaFilesLastSeen batches last_seen_at_ms updates for unchanged
// fast-path files in a single catalog transaction without rewriting media,
// provenance, FTS5, or events.db.
func (s *Store) TouchMediaFilesLastSeen(ctx context.Context, libraryID LibraryID, paths []string, seenAt time.Time) error {
	if len(paths) == 0 {
		return nil
	}
	if libraryID == "" {
		return errors.New("library ID is required")
	}
	if seenAt.IsZero() {
		return errors.New("seen time is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	seenMS := timeToMillis(seenAt.UTC())
	const batchSize = 400
	for start := 0; start < len(paths); start += batchSize {
		end := min(start+batchSize, len(paths))
		batch := paths[start:end]
		placeholders := strings.Repeat("?,", len(batch)-1) + "?"

		args := make([]any, 0, len(batch)+2)
		args = append(args, seenMS)
		for _, p := range batch {
			args = append(args, filepath.Clean(p))
		}
		args = append(args, libraryID)

		// #nosec G202 -- only fixed '?' markers are interpolated; all paths are bound.
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file
			SET last_seen_at_ms = MAX(last_seen_at_ms, ?)
			WHERE missing_at_ms IS NULL
			  AND path IN (`+placeholders+`)
			  AND media_id IN (SELECT id FROM media WHERE library_id = ?)
		`, args...); err != nil {
			return err
		}
		// #nosec G202 -- only fixed '?' markers are interpolated; all paths are bound.
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file_copy
			SET last_seen_at_ms = MAX(last_seen_at_ms, ?)
			WHERE path IN (`+placeholders+`)
			  AND content_fingerprint IN (SELECT f.content_fingerprint FROM media_file f
			    JOIN media m ON m.id = f.media_id WHERE m.library_id = ?)
		`, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MediaFingerprints returns the content-identity values for one Media item's
// primary file (scraper variable substitution, ADR-0027 D2 §7). This is a
// server-internal read like MediaLibrary — visibility gating belongs to the
// caller. A Media item whose file went missing still resolves, with empty
// hashes.
func (s *Store) MediaFingerprints(ctx context.Context, id MediaID) (MediaFingerprints, error) {
	if id == "" {
		return MediaFingerprints{}, errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaFingerprints{}, err
	}
	return s.mediaFingerprintsSQL(ctx, id)
}

// MediaFileStreams returns the persisted per-stream inventory for one content
// fingerprint, in ffprobe stream order. The inventory is a
// property of the bytes, keyed by fingerprint, so this is a server-internal
// read like MediaFingerprints — visibility gating belongs to the caller. An
// empty fingerprint, or one with no recorded streams, returns an empty slice.
func (s *Store) MediaFileStreams(ctx context.Context, fingerprint string) ([]MediaFileStream, error) {
	if fingerprint == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.mediaFileStreamsSQL(ctx, fingerprint)
}

// MediaFileSidecarCaptions returns the sidecar caption tracks recorded for one
// content fingerprint of mediaID, ordered by relative path so the
// track list is stable across reads. Like MediaFileStreams, the sidecars are a
// property of the bytes keyed by fingerprint, so this is a server-internal read
// — visibility gating belongs to the caller. mediaID picks the plane and the
// Library whose managed sidecars (CORE-3103) join the list; see
// mediaFileSidecarCaptionsSQL. An empty fingerprint, or one with no recorded
// sidecars, returns an empty slice.
func (s *Store) MediaFileSidecarCaptions(ctx context.Context, mediaID MediaID, fingerprint string) ([]MediaFileSidecarCaption, error) {
	if fingerprint == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.mediaFileSidecarCaptionsSQL(ctx, mediaID, fingerprint)
}

// MediaFileCopySidecars returns the sidecar tracks recorded for one copy path
// in media_file_copy_sidecar, ordered by relative path so the track list is
// stable across reads. Like MediaFileSidecarCaptions, this is a server-internal
// read — visibility gating belongs to the caller. An empty path, or one with
// no recorded sidecars, returns an empty slice.
func (s *Store) MediaFileCopySidecars(ctx context.Context, path string) ([]MediaFileSidecarCaption, error) {
	if path == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.mediaFileCopySidecarsSQL(ctx, path)
}

// FingerprintOwnedByOtherLibraryError reports the incoming paths refused
// because their content or available path belongs to another Library.
type FingerprintOwnedByOtherLibraryError struct {
	Paths        []string
	retained     bool
	pathConflict bool
	// occupiedPaths names the Paths refused for an occupied target path, when a
	// group mixes those with fingerprint conflicts.
	occupiedPaths map[string]bool
}

// ForPath is the refusal for one rejected path alone, carrying that path's own
// reason (target path occupied, or content owned by another Library).
func (e *FingerprintOwnedByOtherLibraryError) ForPath(path string) *FingerprintOwnedByOtherLibraryError {
	occupied := e.pathConflict
	if e.occupiedPaths != nil {
		occupied = e.occupiedPaths[path]
	}
	return &FingerprintOwnedByOtherLibraryError{Paths: []string{path}, retained: e.retained, pathConflict: occupied}
}

func (e *FingerprintOwnedByOtherLibraryError) Error() string { return e.Unwrap().Error() }

// Unwrap preserves the managed file admission validation errors.
func (e *FingerprintOwnedByOtherLibraryError) Unwrap() error {
	if e.pathConflict {
		return ValidationError("import target already exists")
	}
	if e.retained {
		return ValidationError("a file with the same content is retained in a library's trash or missing files")
	}
	return ValidationError("a file with the same content is already in a library")
}

// ImportMediaFile upserts a Media row and primary Media File by content fingerprint.
func (s *Store) ImportMediaFile(ctx context.Context, imported ImportMediaFile) (Media, MediaFile, error) {
	// Authority face: an Attached node identifies its bytes
	// locally but never authors the catalog Media row — it index-pushes instead.
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return Media{}, MediaFile{}, err
	}
	if err := validateImportMediaFile(imported); err != nil {
		return Media{}, MediaFile{}, err
	}
	if !imported.managedAdmission {
		if err := s.refuseManagedAdmissionInFlight(imported.Path); err != nil {
			return Media{}, MediaFile{}, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Media{}, MediaFile{}, err
	}
	return s.importMediaFileLocked(ctx, imported)
}

// admitManagedMediaFileLocked is ImportManagedFile's catalog admission: the
// same authority and validation checks as ImportMediaFile, for a caller that
// already holds s.mu (read). sync.RWMutex read locks are not reentrant, so the
// admission must not take s.mu again (CORE-1832).
func (s *Store) admitManagedMediaFileLocked(ctx context.Context, imported ImportMediaFile) (Media, MediaFile, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return Media{}, MediaFile{}, err
	}
	if err := validateImportMediaFile(imported); err != nil {
		return Media{}, MediaFile{}, err
	}
	return s.importMediaFileLocked(ctx, imported)
}

// importMediaFileLocked writes one imported file to its Library's catalog
// plane and emits the realtime event. Caller holds s.mu (read) and has checked
// authority, validation and the managed-admission reservation.
func (s *Store) importMediaFileLocked(ctx context.Context, imported ImportMediaFile) (Media, MediaFile, error) {
	now := time.Now().UTC()
	plane, err := s.catalogPlaneForLibraryLocked(ctx, imported.LibraryID)
	if err != nil {
		return Media{}, MediaFile{}, err
	}
	media, file, created, displaced, err := s.importMediaFileSQL(ctx, plane, imported, now)
	if err != nil {
		return Media{}, MediaFile{}, err
	}
	if plane.encrypted {
		return media, file, nil
	}
	s.emitImportLocked(ctx, imported.LibraryID, media.ID, created, displaced, now)
	return media, file, nil
}

func (s *Store) emitImportLocked(ctx context.Context, library LibraryID, media MediaID, created bool, displaced []MediaID, now time.Time) {
	for _, id := range displaced {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventDeleted, id, mediaDeletedPayload(library), now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventDeleted, "media", id, "error", eventErr)
		}
	}
	// Emit the realtime event AFTER the catalog write committed (cross-DB
	// ordering: see appendMediaEventLocked). A failed outbox write must not fail
	// the import — the Media is already persisted; the worst case is a missed
	// live push that the next read reconciles.
	kind := MediaEventUpdated
	if created {
		kind = MediaEventCreated
	}
	if eventErr := s.appendMediaEventLocked(ctx, kind, media, nil, now); eventErr != nil {
		slog.Warn("media outbox event append failed", "kind", kind, "media", media, "error", eventErr)
	}
}

// ImportMediaFileParts upserts one logical Media backed by many ordered Parts
// in the default Version. Server-internal scan path only: parser-confirmed
// grouping resolves the authority; caller-owned reads remain reveal-filtered.
// While Trash is on, another Media of the Library that the Parts moved away
// from and that is left with no file goes to Trash (CORE-3092).
func (s *Store) ImportMediaFileParts(ctx context.Context, parts []ImportMediaFilePart) (Media, []MediaFile, error) {
	return s.ImportMediaFilePartsResettingMarkers(ctx, parts, nil)
}

// ImportMediaFilePartsResettingMarkers is ImportMediaFileParts that, when an
// existing Media's ordered default-version Part membership changes, also drops
// its detected Markers of resetMethods in the same transaction (CORE-3093).
// Markers derived from the whole Part list go stale with a regroup; clearing
// them atomically means a scan that stops before rewriting them leaves an empty
// set, which the next scan rebuilds, never a stale one it would keep.
func (s *Store) ImportMediaFilePartsResettingMarkers(ctx context.Context, parts []ImportMediaFilePart, resetMethods []string) (Media, []MediaFile, error) {
	// Authority face: catalog Media-row authoring is main-only.
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return Media{}, nil, err
	}
	if len(parts) == 0 {
		return Media{}, nil, errors.New("media file parts are required")
	}
	ordinals := map[int]bool{}
	for _, part := range parts {
		if part.SourceOrdinal <= 0 {
			return Media{}, nil, errors.New("part source ordinal is required")
		}
		if ordinals[part.SourceOrdinal] {
			return Media{}, nil, errors.New("part source ordinals must be unique")
		}
		ordinals[part.SourceOrdinal] = true
		if err := validateImportMediaFile(part.File); err != nil {
			return Media{}, nil, err
		}
		if err := s.refuseManagedAdmissionInFlight(part.File.Path); err != nil {
			return Media{}, nil, err
		}
		if part.File.LibraryID != parts[0].File.LibraryID {
			return Media{}, nil, errors.New("media file parts must belong to one library")
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Media{}, nil, err
	}
	now := time.Now().UTC()
	plane, err := s.catalogPlaneForLibraryLocked(ctx, parts[0].File.LibraryID)
	if err != nil {
		return Media{}, nil, err
	}
	// Trash is a shared-plane soft delete, and an autonomous one only while
	// Trash is on (hard invariant 6), like the other scan-side merges.
	trashEmptied := !s.trashDisabled && !plane.encrypted
	media, files, created, trashed, err := s.importMediaFilePartsSQL(ctx, plane, parts, resetMethods, trashEmptied, now)
	if err != nil {
		return Media{}, nil, err
	}
	if plane.encrypted {
		return media, files, nil
	}
	kind := MediaEventUpdated
	if created {
		kind = MediaEventCreated
	}
	if eventErr := s.appendMediaEventLocked(ctx, kind, media.ID, nil, now); eventErr != nil {
		slog.Warn("media outbox event append failed", "kind", kind, "media", media.ID, "error", eventErr)
	}
	// The catalog write committed; like the events, a failed audit entry must
	// not fail the import.
	deleted := mediaDeletedPayload(media.LibraryID)
	for _, id := range trashed {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventDeleted, id, deleted, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventDeleted, "media", id, "error", eventErr)
		}
		if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
			OccurredAt: now,
			Action:     ActivityMediaTrash,
			TargetType: "media",
			TargetID:   string(id),
			LibraryID:  media.LibraryID,
		}); err != nil {
			slog.Warn("emptied media trash activity append failed", "media", id, "error", err)
		}
	}
	return media, files, nil
}

func validateImportMediaFile(imported ImportMediaFile) error {
	if imported.LibraryID == "" {
		return errors.New("library ID is required")
	}
	if imported.Path == "" {
		return errors.New("media file path is required")
	}
	if imported.ContentFingerprint == "" {
		return errors.New("content fingerprint is required")
	}
	if imported.Title == "" {
		return errors.New("media title is required")
	}
	if imported.Container == "" {
		return errors.New("media container is required")
	}
	// A still image has no video/audio codec — it is served as direct
	// bytes, never probed for streams — so an empty codec is valid for it. Every
	// other class must carry a codec.
	if imported.Codec == "" && imported.Class != MediaClassImage {
		return errors.New("media codec is required")
	}
	return nil
}

// AddMediaFileVersion attaches an additional file to an existing Media as a
// Version and/or Part: file.VersionLabel names the alternate
// encode (a non-"" label is a distinct Version to negotiate), file.PartOrdinal
// orders it within that Version's timeline. The default (VersionLabel "",
// PartOrdinal 0) slot belongs to ImportMediaFile's primary file; this is the
// write path for the second-and-later files of a 1:N Media. streams is the
// optional per-stream inventory for the file's bytes (nil leaves none).
// Server-internal like ImportMediaFile: the caller resolves visibility.
func (s *Store) AddMediaFileVersion(ctx context.Context, mediaID MediaID, file MediaFile, streams []MediaFileStream) error {
	if mediaID == "" {
		return errors.New("media ID is required")
	}
	if file.Path == "" {
		return errors.New("media file path is required")
	}
	if file.ContentFingerprint == "" {
		return errors.New("content fingerprint is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	file.MediaID = mediaID
	if file.LastSeenAt.IsZero() {
		file.LastSeenAt = time.Now().UTC()
	}
	return s.addMediaFileVersionSQL(ctx, file, streams)
}

// UpdateMediaMetadata applies a partial descriptive-metadata write to one
// Media row. Server-internal (like ImportMediaFile): visibility gating
// belongs to the calling surface, which must have already resolved the Media
// through a reveal-filtered read.
func (s *Store) UpdateMediaMetadata(ctx context.Context, id MediaID, metadata MediaMetadata) error {
	if err := validateMediaMetadata(id, metadata); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.updateMediaMetadataSQL(ctx, id, metadata); err != nil {
		return err
	}
	s.emitMediaUpdated(ctx, id)
	return nil
}

func validateMediaMetadata(id MediaID, metadata MediaMetadata) error {
	if id == "" {
		return errors.New("media ID is required")
	}
	if metadata.Title == nil && metadata.Summary == nil && metadata.Year == nil && metadata.SortTitle == nil {
		return errors.New("no metadata fields to update")
	}
	if metadata.Title != nil && strings.TrimSpace(*metadata.Title) == "" {
		return errors.New("media title cannot be empty")
	}
	return nil
}

const defaultSourceItemsLimit = 50

// SourceItems returns visible Media rows for a bounded manifest Source.
func (s *Store) SourceItems(ctx context.Context, filter LibraryFilter, query SourceQuery) ([]SourceItem, error) {
	switch query.Kind {
	case "", "recently-added", "all-items", "on-this-day", "continue-watching", "next-up", "recently-played", "most-played", "top-tracks", "top-artists", "top-albums", "listening-summary", "queue", "entity-items", "entity-media", "random", "resume-progress", "availability", "watched-by-any-profile", "directory", "smart-collection", "collection", "watchlist", "rated", "favorites", "subscription-new":
	default:
		return []SourceItem{}, nil
	}

	// A library-scoped request narrows the visible set to that Library; a
	// Library outside the session's allowlist yields nothing.
	if query.LibraryID != "" {
		// A zero-grant filter (empty allow-list, not the all-Libraries sentinel)
		// admits nothing — a library-scoped query must not widen it (H4).
		if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
			return []SourceItem{}, nil
		}
		if len(filter.AllowedIDs) > 0 && !slices.Contains(filter.AllowedIDs, query.LibraryID) {
			return []SourceItem{}, nil
		}
		filter.AllowedIDs = []LibraryID{query.LibraryID}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = defaultSourceItemsLimit
	}
	if limit > 200 {
		limit = 200
	}
	offset := query.Offset
	if offset < 0 {
		offset = 0
	}
	if query.Home && query.LibraryID == "" {
		narrowed, err := s.homeLibraryFilterLocked(ctx, filter)
		if err != nil {
			return nil, err
		}
		if !narrowed.AllLibraries && len(narrowed.AllowedIDs) == 0 {
			return []SourceItem{}, nil
		}
		filter = narrowed
	}
	if query.RollUp != nil {
		// A card can outlive the query that supplied its membership rules.
		rollUp := *query.RollUp
		rollUp.MemberRelations = slices.Clone(rollUp.MemberRelations)
		rollUp.ParentRelations = slices.Clone(rollUp.ParentRelations)
		rollUp.DirectRelations = slices.Clone(rollUp.DirectRelations)
		query.RollUp = &rollUp
	}
	items, err := s.layoutSourceItemsLocked(ctx, filter, query, limit, offset)
	if err != nil {
		return nil, err
	}
	if query.ProfileID != "" && query.Layout.progressPredicate() == "" && !layoutSortUsesMemberProgress(query.Layout.SortKey) {
		if err := s.loadCardMembersLocked(ctx, filter, query.ProfileID, query.Layout.Containers, items); err != nil {
			return nil, err
		}
	}
	if err := s.annotateRestrictedLocked(ctx, nil, items); err != nil {
		return nil, err
	}
	if !filter.PlaybackGate {
		if err := s.annotateLockedLocked(ctx, filter.Certification, items, filter.GrantedMediaIDs); err != nil {
			return nil, err
		}
	}
	if err := s.annotateEntityYearsLocked(ctx, filter, items); err != nil {
		return nil, err
	}
	return items, nil
}

// homeLibraryFilterLocked narrows filter to the Libraries shown on Home. With
// no hidden Library it returns filter unchanged; otherwise it replaces the
// AllLibraries sentinel with the explicit list of shown Libraries, or drops the
// hidden ones from AllowedIDs. It never widens filter.
func (s *Store) homeLibraryFilterLocked(ctx context.Context, filter LibraryFilter) (LibraryFilter, error) {
	rows, err := s.catalogR.QueryContext(ctx,
		"SELECT id, show_on_home FROM library WHERE trashed_at_ms IS NULL ORDER BY rowid")
	if err != nil {
		return filter, err
	}
	defer rows.Close()
	var shown []LibraryID
	hidden := map[LibraryID]bool{}
	for rows.Next() {
		var id LibraryID
		var showOnHome int
		if err := rows.Scan(&id, &showOnHome); err != nil {
			return filter, err
		}
		if showOnHome != 0 {
			shown = append(shown, id)
		} else {
			hidden[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return filter, err
	}
	if len(hidden) == 0 {
		return filter, nil
	}
	if filter.AllLibraries {
		filter.AllLibraries = false
		filter.AllowedIDs = shown
		return filter, nil
	}
	allowed := make([]LibraryID, 0, len(filter.AllowedIDs))
	for _, id := range filter.AllowedIDs {
		if !hidden[id] {
			allowed = append(allowed, id)
		}
	}
	filter.AllowedIDs = allowed
	return filter, nil
}

// sourceItemsForKind dispatches one bounded manifest Source kind to its SQL
// projection under the read lock SourceItems holds.
func (s *Store) sourceItemsForKind(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	switch query.Kind {
	case "smart-collection":
		return s.smartCollectionSourceItemsLocked(ctx, filter, query, limit, offset)
	case "collection":
		return s.collectionSourceItemsLocked(ctx, filter, query, limit, offset)
	case "continue-watching", "resume-progress", "recently-played", "most-played":
		return s.engagementSourcePageLocked(ctx, filter, query, limit, offset, nil)
	case "next-up":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		// The value names one media class (CORE-3331): Home's Up Next reads
		// video and Continue Listening audio. No value offers every class.
		class := MediaClass(query.Value)
		switch class {
		case "", MediaClassVideo, MediaClassAudio:
		default:
			return []SourceItem{}, nil
		}
		return s.nextUpSQL(ctx, query.ProfileID, filter, class, limit, offset)
	case "watchlist":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.watchlistItemsSQL(ctx, query.ProfileID, filter, limit, offset)
	case "favorites":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.favoriteItemsSQL(ctx, query.ProfileID, filter, limit, offset)
	case "subscription-new":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.subscriptionNewSQL(ctx, query.ProfileID, filter, limit, offset)
	case "rated":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.ratedItemsSQL(ctx, query.ProfileID, filter, limit, offset)
	case "top-tracks", "top-artists", "top-albums", "listening-summary":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.listeningStatsSourceItems(ctx, query.ProfileID, filter, query, limit, offset)
	case "queue":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		return s.queueItemsSQL(ctx, query.ProfileID, filter, limit, offset)
	case "all-items":
		if text := strings.TrimSpace(query.Query); text != "" {
			return s.archiveSearchMediaLocked(ctx, filter, text, archiveSearchScope{}, limit, offset)
		}
		return s.allItemsSQL(ctx, filter, query, limit, offset)
	case "on-this-day":
		return s.onThisDayItemsSQL(ctx, filter, limit, offset)
	case "random":
		return s.randomItemsSQL(ctx, filter, query.Seed, limit, offset)
	case "availability":
		return s.availabilitySQL(ctx, query.Value, filter, limit, offset)
	case "watched-by-any-profile":
		return s.watchedByAnyProfileSQL(ctx, query.Value, filter, limit, offset)
	case "directory":
		return []SourceItem{}, nil
	case "entity-items":
		if query.EntityKind == "" {
			return []SourceItem{}, nil
		}
		return s.entityItemsSQL(ctx, filter, query, limit, offset)
	case "entity-media":
		if query.EntityID == "" {
			return []SourceItem{}, nil
		}
		if text := strings.TrimSpace(query.Query); text != "" {
			return s.entityMediaSearchLocked(ctx, filter, query.EntityID, text, limit, offset)
		}
		return s.mediaForEntitySQL(ctx, query.EntityID, filter, limit, offset, &query)
	}
	return s.sourceItemsSQL(ctx, filter, query.FieldFilters, query.EntityFilter, limit, offset)
}

func (s *Store) smartCollectionSourceItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	id := SmartCollectionID(strings.TrimSpace(query.Value))
	if id == "" {
		return []SourceItem{}, nil
	}
	// An Encrypted Library's smart Collection resolves only while its protected
	// plane is unsealed; a Sealed one reads as empty, like a missing id.
	_, collection, err := s.smartCollectionLocked(ctx, id)
	if err != nil {
		return []SourceItem{}, nil
	}
	if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
		return []SourceItem{}, nil
	}
	if len(filter.AllowedIDs) > 0 && !slices.Contains(filter.AllowedIDs, collection.LibraryID) {
		return []SourceItem{}, nil
	}
	filter.AllowedIDs = []LibraryID{collection.LibraryID}
	filter.AllLibraries = false
	if isSmartRuleSourceExpr(collection.SourceExpr) {
		return s.smartRuleItemsLocked(ctx, filter, collection.LibraryID, query.ProfileID, collection.ID, collection.SourceExpr, collection.SortExpr, limit, offset)
	}
	source, err := decodeSmartCollectionSourceExpr(collection.SourceExpr)
	if err != nil {
		return nil, err
	}
	if source.LibraryID != "" && source.LibraryID != collection.LibraryID {
		return nil, ValidationError("smart collection source libraryID must match collection library")
	}
	source.LibraryID = collection.LibraryID
	source.ProfileID = query.ProfileID
	source.EntityBrowseRules = query.EntityBrowseRules
	return s.sourceItemsForKind(ctx, filter, source, limit, offset)
}

// libraryVisible is the single Library-visibility chokepoint. Two independent
// gates, evaluated in order:
//
//  1. AllowedIDs allow-list: a populated slice admits only its members. An
//     empty/nil AllowedIDs admits nothing UNLESS AllLibraries is set (the
//     explicit "every Library" sentinel — see the LibraryFilter type doc). This
//     gate fails CLOSED on an empty, non-sentinel filter (H4): a zero-grant
//     session sees no Libraries.
//  2. restricted-Library guard: a restricted Library is hidden unless the
//     filter is Revealed. This gate is fail-CLOSED and is the actual reveal
//     boundary; it holds independently of gate 1.
//  3. Sealed-Library guard: a Library named in SealedIDs is hidden
//     unconditionally (ADR-0098 area 2 — "a Sealed Library serves NOTHING").
//     This gate is fail-CLOSED and independent of gates 1 and 2: it hides a
//     sealed Library even when AllowedIDs/AllLibraries admit it, even when the
//     filter is Revealed, and even when the Library is NOT restricted (Sealed
//     and IsRestricted are orthogonal). Sealed state is runtime/in-memory, so
//     the caller stamps SealedIDs from the encryption seam before the read.
func libraryVisible(library Library, filter LibraryFilter) bool {
	if len(filter.AllowedIDs) == 0 {
		if !filter.AllLibraries {
			return false
		}
	} else if !slices.Contains(filter.AllowedIDs, library.ID) {
		return false
	}
	if library.IsRestricted && !filter.Revealed {
		return false
	}
	if len(filter.SealedIDs) > 0 && slices.Contains(filter.SealedIDs, library.ID) {
		return false
	}
	return true
}

// restrictedLibraryIDs returns the set of restricted-Library IDs. Library
// metadata (including is_restricted) lives in the catalog plane even for
// encrypted Libraries, so a single catalog read is authoritative.
func restrictedLibraryIDs(ctx context.Context, q rowsQueryer) (map[LibraryID]bool, error) {
	libraries, err := loadLibraries(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make(map[LibraryID]bool)
	for _, library := range libraries {
		if library.IsRestricted {
			out[library.ID] = true
		}
	}
	return out, nil
}

// annotateRestrictedLocked stamps SourceItem.Restricted from the owning
// Library's is_restricted flag. It is the single shared tail-pass used by every
// store method that returns []SourceItem to a browse/search path
// (SourceItems, SearchMedia, SearchEntities, MediaForEntity), so no emitter is
// missed. Items are resolved to their Library across ALL planes (catalog +
// encrypted) in at most two queries per plane (one entity batch plus one media
// batch), so encrypted-Library items are covered without a per-item plane-router
// lookup. It is additive: it never changes which items are returned (reveal
// filtering already happened upstream in libraryVisible) — it only annotates
// items the caller is already lawfully serving. Pass a pre-loaded restricted
// set when the caller already has one; pass nil to load it here.
func (s *Store) annotateRestrictedLocked(ctx context.Context, restricted map[LibraryID]bool, items []SourceItem) error {
	if len(items) == 0 {
		return nil
	}
	if restricted == nil {
		var err error
		restricted, err = restrictedLibraryIDs(ctx, s.catalogR)
		if err != nil {
			return err
		}
	}
	if len(restricted) == 0 {
		return nil
	}
	pending := make(map[sourceItemIdentity][]int, len(items))
	for i := range items {
		kind := "media"
		if items[i].Kind == "entity" {
			kind = "entity"
		}
		key := sourceItemIdentity{kind: kind, id: items[i].ID}
		pending[key] = append(pending[key], i)
	}
	if err := annotateRestrictedFromPlane(ctx, s.catalogR, restricted, items, pending); err != nil {
		return err
	}
	for _, db := range s.encryptedDBs {
		if len(pending) == 0 {
			break
		}
		if db == nil || db.state != "unsealed-registered" || db.reader == nil {
			continue
		}
		if err := annotateRestrictedFromPlane(ctx, db.reader, restricted, items, pending); err != nil {
			return err
		}
	}
	return nil
}

type sourceItemIdentity struct {
	kind string
	id   MediaID
}

type sourceItemLibraryQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// annotateRestrictedFromPlane resolves every still-pending item against one
// catalog plane. An item missing from this plane stays pending for the next
// one; a query, scan or iteration failure is returned, because treating an
// unresolved item as unrestricted would serve a restricted Library unmarked.
func annotateRestrictedFromPlane(ctx context.Context, db sourceItemLibraryQueryer, restricted map[LibraryID]bool, items []SourceItem, pending map[sourceItemIdentity][]int) error {
	for _, kind := range []string{"entity", "media"} {
		ids := make([]MediaID, 0, len(pending))
		for key := range pending {
			if key.kind == kind {
				ids = append(ids, key.id)
			}
		}
		// Bounded chunks keep a large candidate set (CORE-2525) under
		// SQLite's bound-variable limit.
		for start := 0; start < len(ids); start += engagementChunkSize {
			chunk := ids[start:min(start+engagementChunkSize, len(ids))]
			if err := annotateRestrictedChunk(ctx, db, kind, chunk, restricted, items, pending); err != nil {
				return err
			}
		}
	}
	return nil
}

// annotateRestrictedChunk resolves one chunk of pending ids of one kind.
func annotateRestrictedChunk(ctx context.Context, db sourceItemLibraryQueryer, kind string, ids []MediaID, restricted map[LibraryID]bool, items []SourceItem, pending map[sourceItemIdentity][]int) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, library_id FROM `+kind+` WHERE id IN (`+sqlPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return fmt.Errorf("resolve %s libraries for restriction: %w", kind, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id MediaID
		var libraryID LibraryID
		if err := rows.Scan(&id, &libraryID); err != nil {
			return fmt.Errorf("resolve %s libraries for restriction: %w", kind, err)
		}
		key := sourceItemIdentity{kind: kind, id: id}
		for _, index := range pending[key] {
			if restricted[libraryID] {
				items[index].Restricted = true
			}
		}
		delete(pending, key)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("resolve %s libraries for restriction: %w", kind, err)
	}
	return nil
}

// mediaDurationSummary is the card line for a Media item's running time.
// Anything shorter than a minute is given in seconds so a 44 s clip does not
// read as "1 min"; from a minute up it is whole minutes, rounded up.
func mediaDurationSummary(seconds int) string {
	if seconds <= 0 {
		return ""
	}
	if seconds < 60 {
		return strconv.Itoa(seconds) + " sec"
	}
	minutes := seconds / 60
	if seconds%60 != 0 {
		minutes++
	}
	return strconv.Itoa(minutes) + " min"
}

// mediaIDForFingerprint derives the durable Media ID from a content fingerprint.
// Both content schemes retain 17 hex digits (68 digest bits). The truncated
// form is persisted, so keep the limit stable for each scheme.
func mediaIDForFingerprint(fingerprint string) MediaID {
	safe := strings.ToLower(fingerprint)
	safe = strings.NewReplacer(":", "-", "/", "-", "\\", "-", " ", "-").Replace(safe)
	limit := 24
	if strings.HasPrefix(fingerprint, "sample1:") {
		limit = len("sample1-") + 17
	}
	return MediaID("media-" + safe[:min(len(safe), limit)])
}

func (s *Store) allocateEncryptedMediaIDLocked(ctx context.Context) (MediaID, error) {
	for attempt := 0; attempt < 32; attempt++ {
		id, err := s.randomEncryptedMediaIDLocked()
		if err != nil {
			return "", err
		}
		exists, err := s.mediaIDExistsAnywhereLocked(ctx, id)
		if err != nil {
			return "", err
		}
		if !exists {
			return id, nil
		}
	}
	return "", errors.New("could not allocate encrypted media ID")
}

func (s *Store) randomEncryptedMediaIDLocked() (MediaID, error) {
	if s.testEncryptedMediaID != "" {
		id := s.testEncryptedMediaID
		s.testEncryptedMediaID = ""
		return id, nil
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return MediaID("media-enc-" + hex.EncodeToString(raw[:])), nil
}

func (s *Store) mediaIDExistsAnywhereLocked(ctx context.Context, id MediaID) (bool, error) {
	var one int
	err := s.catalogR.QueryRowContext(ctx, `SELECT 1 FROM media WHERE id = ?`, id).Scan(&one)
	if err == nil {
		return true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	for _, db := range s.encryptedDBs {
		if db == nil || db.state != "unsealed-registered" || db.reader == nil {
			continue
		}
		err = db.reader.QueryRowContext(ctx, `SELECT 1 FROM media WHERE id = ?`, id).Scan(&one)
		if err == nil {
			return true, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

// HashDeviceSecret converts a device secret into its stored verifier.
func HashDeviceSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// HashMediaFilePath returns a deterministic fingerprint derived from a path,
// not from file content. It exists for catalog-only fixtures; managed import
// and convert fingerprint the admitted bytes instead.
func HashMediaFilePath(path string) string {
	sum := sha256.Sum256([]byte(path))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// HashMediaFileContent returns the legacy full SHA-256 content fingerprint.
func HashMediaFileContent(path string) (string, error) {
	return HashMediaFileContentContext(context.Background(), path)
}

// HashMediaFileContentContext returns the same fingerprint, checking ctx between
// reads so cancellation stops hashing after the current file read returns.
func HashMediaFileContentContext(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := openRegularMediaFileFollowing(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return HashMediaFileContentReader(ctx, file)
}

// HashMediaFileContentReader hashes bytes through an already-open reader.
// The caller owns the reader and positions it at the start of the file.
func HashMediaFileContentReader(ctx context.Context, file io.Reader) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, 128*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
		}
		if err == io.EOF {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// SearchMedia returns Media whose titles match the FTS query, reveal-filtered
// (ADR-0011: FTS results never name restricted content to unrevealed scopes).
// The query is matched as a prefix of each word so type-ahead search works.
func (s *Store) SearchMedia(ctx context.Context, filter LibraryFilter, query string, limit int) ([]SourceItem, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []SourceItem{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	items, err := s.fuzzySearchMediaLocked(ctx, filter, query, limit)
	if err != nil {
		return nil, err
	}
	if err := s.annotateRestrictedLocked(ctx, nil, items); err != nil {
		return nil, err
	}
	if !filter.PlaybackGate {
		if err := s.annotateLockedLocked(ctx, filter.Certification, items, filter.GrantedMediaIDs); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// CreateLibrary inserts a Library and grants it to the creating Profile so it
// appears in that Profile's scope immediately. The identifier derives from
// the title; collisions get a numeric suffix.
func (s *Store) CreateLibrary(ctx context.Context, title string, restricted bool, pluginID string, grantTo ProfileID) (Library, error) {
	return s.CreateLibraryWithRoots(ctx, title, restricted, pluginID, grantTo, nil, "")
}

// CreateLibraryWithRoots inserts a Library plus its persisted scan roots in
// one catalog transaction. Roots are manager-only state and never ride the
// Navigation Manifest. familyScope is the plugin-declared family scope chosen
// at creation, stored verbatim — "" leaves it unset.
func (s *Store) CreateLibraryWithRoots(ctx context.Context, title string, restricted bool, pluginID string, grantTo ProfileID, roots []string, familyScope string) (Library, error) {
	if grantTo == "" {
		return Library{}, ValidationError("profile ID is required")
	}
	return s.createLibraryWithRoots(ctx, title, restricted, pluginID, grantTo, false, roots, familyScope)
}

// CreateOwnerLibraryWithRoots is CreateLibraryWithRoots for a caller with no
// Profile (an admin API token, CORE-2921): the Library is granted to the
// designated owner's Profile, resolved inside the creating transaction so an
// ownership transfer cannot leave the grant with the former owner. It returns
// ErrNoOwnerProfile, writing nothing, when no owner is designated.
func (s *Store) CreateOwnerLibraryWithRoots(ctx context.Context, title string, restricted bool, pluginID string, roots []string, familyScope string) (Library, error) {
	return s.createLibraryWithRoots(ctx, title, restricted, pluginID, "", true, roots, familyScope)
}

// CreateUngrantedLibraryWithRoots is CreateLibraryWithRoots for a server that
// has no Profile yet (offline `beamfall apply-config` before first-run setup).
// It writes the same Library, roots and default scan schedule but no Profile
// grant, and refuses once any Profile exists: BootstrapOwner grants every
// existing Library to the owner it creates, so nothing is left unreachable.
func (s *Store) CreateUngrantedLibraryWithRoots(ctx context.Context, title string, restricted bool, pluginID string, roots []string, familyScope string) (Library, error) {
	return s.createLibraryWithRoots(ctx, title, restricted, pluginID, "", false, roots, familyScope)
}

// createLibraryWithRoots is the shared creation path. grantOwner grants the
// designated owner's Profile; otherwise an empty grantTo means "no grant" and
// is only valid while the server has no Profile at all.
func (s *Store) createLibraryWithRoots(ctx context.Context, title string, restricted bool, pluginID string, grantTo ProfileID, grantOwner bool, roots []string, familyScope string) (Library, error) {
	// Authority face: Library catalog rows are main-only (a Library
	// is bound to its home node, but the binding is main-authored — decision 4).
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return Library{}, err
	}
	pluginID = CanonicalPluginID(pluginID)
	title = strings.TrimSpace(title)
	if title == "" {
		return Library{}, ValidationError("library title is required")
	}
	normalizedRoots, err := normalizeLibraryRoots(roots)
	if err != nil {
		return Library{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Library{}, err
	}
	switch {
	case grantOwner:
		// Resolved and granted inside the transaction below.
	case grantTo != "":
		if exists, err := s.profileExistsSQL(ctx, grantTo); err != nil {
			return Library{}, err
		} else if !exists {
			return Library{}, ValidationError("profile not found")
		}
	default:
		var profiles int
		if err := s.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile`).Scan(&profiles); err != nil {
			return Library{}, err
		}
		if profiles != 0 {
			return Library{}, ValidationError("profile ID is required once a profile exists")
		}
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Library{}, err
	}
	defer tx.Rollback()
	base := libraryIDForTitle(title)
	id := base
	for suffix := 2; ; suffix++ {
		var count int
		// A purged Library's id stays retired (see libraryPurgedConfigPrefix).
		if err := tx.QueryRowContext(ctx, `
			SELECT (SELECT COUNT(*) FROM library WHERE id = ?)
			     + (SELECT COUNT(*) FROM server_config WHERE key = ?)`,
			id, libraryPurgedConfigPrefix+string(id)).Scan(&count); err != nil {
			return Library{}, err
		}
		if count == 0 {
			break
		}
		id = LibraryID(string(base) + "-" + strconv.Itoa(suffix))
	}
	var pluginValue any
	if pluginID != "" {
		pluginValue = pluginID
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO library(id, title, plugin_id, is_restricted, family_scope) VALUES (?, ?, ?, ?, ?)`,
		id, title, pluginValue, boolToInt(restricted), familyScope); err != nil {
		return Library{}, err
	}
	if grantOwner {
		result, err := tx.ExecContext(ctx, `
		INSERT INTO profile_library(profile_id, library_id, position)
		SELECT p.id, ?, COALESCE((SELECT MAX(pl.position) + 1 FROM profile_library AS pl WHERE pl.profile_id = p.id), 0)
		FROM profile AS p WHERE p.is_owner = 1
	`, id)
		if err != nil {
			return Library{}, err
		}
		if granted, err := result.RowsAffected(); err != nil {
			return Library{}, err
		} else if granted == 0 {
			return Library{}, ErrNoOwnerProfile
		}
	} else if grantTo != "" {
		if _, err := tx.ExecContext(ctx, `
		INSERT INTO profile_library(profile_id, library_id, position)
		VALUES (?, ?, COALESCE((SELECT MAX(position) + 1 FROM profile_library WHERE profile_id = ?), 0))
	`, grantTo, id, grantTo); err != nil {
			return Library{}, err
		}
	}
	for _, root := range normalizedRoots {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_roots(library_id, root) VALUES (?, ?)`, id, root); err != nil {
			return Library{}, err
		}
	}
	schedule := defaultScanSchedule(id, time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO schedules(id, job_kind, trigger_kind, every_n, every_unit, enabled, orphaned, last_completed_enqueue_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, schedule.ID, schedule.JobKind, schedule.Trigger.Kind, schedule.Trigger.N, schedule.Trigger.Unit,
		boolToInt(schedule.Enabled), boolToInt(schedule.Orphaned), timeToMillis(schedule.LastCompletedEnqueue)); err != nil {
		return Library{}, err
	}
	if err := tx.Commit(); err != nil {
		return Library{}, err
	}
	// PreviewClips, ShowOnHome, WatchHistory and AIIndexing echo the schema defaults (ON);
	// FamilyScope echoes the value just written.
	library := Library{ID: id, Title: title, IsRestricted: restricted, PreviewClips: true, ShowOnHome: true, WatchHistory: true, AIIndexing: true, FamilyScope: familyScope}
	if pluginID != "" {
		library.PluginID = &pluginID
	}
	return library, nil
}

// DeleteLibrary soft-deletes a Library by stamping trashed_at_ms (master #42).
// The Library is hidden from all loadLibraries queries immediately; its media
// rows, scan schedule and profile grants are kept, so RestoreLibrary undoes it
// until PurgeLibrary or the retention sweep removes it for good.
// Returns an error when the library does not exist or is already trashed.
func (s *Store) DeleteLibrary(ctx context.Context, id LibraryID) error {
	if id == "" {
		return ValidationError("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	res, err := s.catalogW.ExecContext(ctx,
		`UPDATE library SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL`,
		time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ValidationError("library not found or already deleted")
	}
	return nil
}

// libraryIDForTitle slugs a title into a stable library identifier.
func libraryIDForTitle(title string) LibraryID {
	var b strings.Builder
	b.WriteString("library-")
	lastDash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return LibraryID(strings.TrimSuffix(b.String(), "-"))
}

// CreateProfile inserts a Profile and grants it Libraries from the creating
// scope: adult Profiles inherit every Library the creator can currently see;
// managed Profiles get only the unrestricted ones (ADR-0004 — no reveal path
// means restricted Libraries must never be granted to managed Profiles).
func (s *Store) CreateProfile(ctx context.Context, name string, kind ProfileKind, creator LibraryFilter) (Profile, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Profile{}, ValidationError("profile name is required")
	}
	if kind != ProfileAdult && kind != ProfileManaged && kind != ProfilePlayer {
		return Profile{}, ValidationError("profile kind must be adult, managed, or player")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return Profile{}, err
	}
	var grants []LibraryID
	for _, library := range libraries {
		if !libraryVisible(library, creator) {
			continue
		}
		if (kind == ProfileManaged || kind == ProfilePlayer) && library.IsRestricted {
			continue
		}
		grants = append(grants, library.ID)
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	profile, err := insertProfileTx(ctx, tx, name, kind, grants)
	if err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

func newProfileOwnerID() (ProfileOwnerID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return ProfileOwnerID("owner-" + hex.EncodeToString(raw[:])), nil
}

// insertProfileTx inserts a Profile with the given Library grants under a
// unique id derived from name, skipping both live and retired Profile IDs
// (CORE-3618, C1), assigns a random immutable owner ID, and echoes the schema
// defaults so callers see the stored truth without a re-read.
func insertProfileTx(ctx context.Context, tx *sql.Tx, name string, kind ProfileKind, grants []LibraryID) (Profile, error) {
	base := profileIDForName(name)
	id := base
	for suffix := 2; ; suffix++ {
		var taken int
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM profile WHERE id = ?)
			    OR EXISTS(SELECT 1 FROM retired_profile_id WHERE profile_id = ?)
		`, id, id).Scan(&taken); err != nil {
			return Profile{}, err
		}
		if taken == 0 {
			break
		}
		id = ProfileID(string(base) + "-" + strconv.Itoa(suffix))
	}
	ownerID, err := newProfileOwnerID()
	if err != nil {
		return Profile{}, err
	}
	createdAt := time.Now().UTC().UnixMilli()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO profile(id, owner_id, name, kind, created_at_ms, sort_order)
		VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM profile))
	`, id, ownerID, name, kind, createdAt); err != nil {
		return Profile{}, err
	}
	for position, libraryID := range grants {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO profile_library(profile_id, library_id, position) VALUES (?, ?, ?)
		`, id, libraryID, position); err != nil {
			return Profile{}, err
		}
	}
	return Profile{ID: id, OwnerID: ownerID, Name: name, Kind: kind, Library: grants, TranscodeAllowed: true, SubtitleMode: SubtitleModeOff, CreatedAtMs: createdAt}, nil
}

// SetProfileOwner designates id as the single owner Profile: it
// clears is_owner on every other Profile and sets it on id, atomically, so the
// single-owner invariant holds through a transfer. id must name an existing
// adult Profile — managed Profiles have no admin path and can never own. Both
// first-run designation (pairing.Bootstrap) and ownership transfer route here;
// the operation is idempotent.
func (s *Store) SetProfileOwner(ctx context.Context, id ProfileID) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind ProfileKind
	err = tx.QueryRowContext(ctx, `SELECT kind FROM profile WHERE id = ?`, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("profile not found")
	}
	if err != nil {
		return err
	}
	if kind != ProfileAdult {
		return ValidationError("only an adult profile may be the owner")
	}
	// Clear the prior owner first so setting id never collides with the
	// partial-unique index within the transaction.
	if _, err := tx.ExecContext(ctx, `UPDATE profile SET is_owner = 0 WHERE is_owner = 1 AND id <> ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile SET is_owner = 1 WHERE id = ?`, id); err != nil {
		return err
	}
	// Admin authority is derived from admin_until_ms alone, so a transfer must
	// end every Admin Session not bound to the new owner — the outgoing owner's
	// and, on a first designation, any adult's held under the no-owner fallback.
	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_session SET admin_until_ms = NULL WHERE admin_until_ms IS NOT NULL AND profile_id <> ?`, id); err != nil {
		return err
	}
	// A setup Session carries its authority in its scopes, so the outgoing
	// owner's ends here too.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM auth_session WHERE kind = ? AND profile_id <> ?
			AND ',' || COALESCE(integration_scopes, '') || ',' LIKE ?`,
		SessionKindIntegration, id, "%,"+string(IntegrationScopeSetup)+",%"); err != nil {
		return err
	}
	return tx.Commit()
}

// GrantAdminWindow opens the Admin Session window on session id only while the
// session is still bound to profile and that Profile may hold admin: the
// designated owner or, with no owner designated (the lockout-safety fallback),
// any adult. The authority check and the write are one statement, so an
// ownership transfer cannot commit between them and leave the outgoing owner
// with a fresh window. It reports false, writing nothing, when the session no
// longer qualifies or does not exist.
func (s *Store) GrantAdminWindow(ctx context.Context, id SessionID, profile ProfileID, until time.Time) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE auth_session SET admin_until_ms = ?
		WHERE id = ? AND profile_id = ? AND profile_id IN (
			SELECT id FROM profile WHERE kind = ?
				AND (is_owner = 1 OR NOT EXISTS (SELECT 1 FROM profile WHERE is_owner = 1)))
	`, timeToMillis(until), id, profile, ProfileAdult)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// FirstRunSetupComplete reports whether first-run setup has finished: an adult
// Profile exists and at least one Device has been enrolled. Devices are revoked
// by flag and never deleted, so once setup completes this stays true. A store
// holding Profiles but no Device was left by a setup that stopped after its
// Profile write, and still needs setup.
func (s *Store) FirstRunSetupComplete(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var complete int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM profile WHERE kind = ?) AND EXISTS(SELECT 1 FROM device)
	`, ProfileAdult).Scan(&complete)
	if err != nil {
		return false, err
	}
	return complete != 0, nil
}

// BootstrapOwner commits first-run setup in one transaction: the owner Profile,
// its owner designation (ADR-0007 §2/§4), the first Device and its Session.
// A failure at any step stores none of them. session.ProfileID is ignored and
// bound to the owner Profile, which is returned.
//
// When no Device has ever been enrolled, any existing Profile can only be left
// by an earlier setup that stopped after its Profile write. That Profile is
// reused as the owner (the designated owner first, else the oldest adult
// Profile) and renamed to profileName, so a retry never adds a second owner.
// mode is the owner's sign-in security choice (CORE-1110); empty means Home.
//
// A non-empty adminPassword is set as the server admin password in the same
// transaction (CORE-0633), with the same random-salt verifier and Admin Session
// reset as SetAdminPassword, so a failed setup never leaves a password behind
// with no owner. Empty leaves the admin credential untouched. The plaintext
// never leaves this function.
func (s *Store) BootstrapOwner(ctx context.Context, profileName string, device Device, session Session, mode SignInSecurityMode, adminPassword string) (Profile, error) {
	profileName = strings.TrimSpace(profileName)
	if profileName == "" {
		return Profile{}, ValidationError("profile name is required")
	}
	mode, err := ParseSignInSecurityMode(string(mode))
	if err != nil {
		return Profile{}, err
	}
	var credential *adminCredential
	if adminPassword != "" {
		derived, err := newAdminCredential(ctx, adminPassword)
		if err != nil {
			return Profile{}, err
		}
		credential = &derived
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return Profile{}, err
	}
	grants := make([]LibraryID, 0, len(libraries))
	for _, library := range libraries {
		grants = append(grants, library.ID)
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	// Written before the Session insert: the write clears every Admin Session
	// window, and the new Session's own window must survive it.
	if credential != nil {
		if err := credential.writeTx(ctx, tx, s.serverNow()); err != nil {
			return Profile{}, err
		}
	}
	profileID, err := partialOwnerTx(ctx, tx)
	if err != nil {
		return Profile{}, err
	}
	if profileID == "" {
		profile, err := insertProfileTx(ctx, tx, profileName, ProfileAdult, grants)
		if err != nil {
			return Profile{}, err
		}
		profileID = profile.ID
	} else if _, err := tx.ExecContext(ctx, `UPDATE profile SET name = ? WHERE id = ?`, profileName, profileID); err != nil {
		return Profile{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile SET is_owner = 0 WHERE is_owner = 1 AND id <> ?`, profileID); err != nil {
		return Profile{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile SET is_owner = 1 WHERE id = ?`, profileID); err != nil {
		return Profile{}, err
	}
	session.ProfileID = profileID
	device, session, err = normalizeEnrollment(device, session)
	if err != nil {
		return Profile{}, err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO device(id, name, role, distribution_class, device_surface, secret_hash, revoked) VALUES (?, ?, ?, ?, ?, ?, ?)",
		device.ID, device.Name, device.Role, device.DistributionClass, device.Surface, device.SecretHash, boolInt(device.Revoked),
	); err != nil {
		return Profile{}, err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO auth_session(id, device_id, profile_id, revealed, expires_at_ms, admin_until_ms, kind) VALUES (?, ?, ?, ?, ?, ?, ?)",
		session.ID, session.DeviceID, session.ProfileID, boolInt(session.Revealed), nullableMillis(session.ExpiresAt), nullableMillis(session.AdminUntil), SessionKindEnrolled,
	); err != nil {
		return Profile{}, err
	}
	if err := upsertSignInSecurityModeTx(ctx, tx, mode, s.serverNow()); err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	// The setup is stored: neither a cancelled request nor a failed read-back
	// may turn it into a retryable failure, because a retry would find the
	// enrolled Device, enroll a second owner and demote this one.
	profile, err := s.profileSQL(context.WithoutCancel(ctx), profileID)
	if err != nil {
		return Profile{ID: profileID, Name: profileName, Kind: ProfileAdult, IsOwner: true}, nil
	}
	return profile, nil
}

// partialOwnerTx returns the Profile an interrupted first-run setup left
// behind, or "" when there is none. It reports one only while no Device has
// ever been enrolled: the designated owner if any, else the oldest adult Profile.
func partialOwnerTx(ctx context.Context, tx *sql.Tx) (ProfileID, error) {
	var devices int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM device)`).Scan(&devices); err != nil {
		return "", err
	}
	if devices != 0 {
		return "", nil
	}
	var id ProfileID
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM profile WHERE kind = ?
		ORDER BY is_owner DESC, created_at_ms, id LIMIT 1
	`, ProfileAdult).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ProfileIsOwner reports whether id is the designated owner Profile. An unknown
// Profile reports false (not an error): the caller is the admin gate, which
// must fail closed on a missing Profile.
func (s *Store) ProfileIsOwner(ctx context.Context, id ProfileID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var isOwner int
	err := s.catalogR.QueryRowContext(ctx, `SELECT is_owner FROM profile WHERE id = ?`, id).Scan(&isOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return isOwner != 0, nil
}

// OwnerDesignated reports whether any Profile holds the owner flag. The admin
// gate uses this for its lockout-safety fallback: a server with
// no designated owner — e.g. one upgraded across migration 0069 — admits any
// adult Profile + admin password exactly as before, so the upgrade can never
// brick Admin access.
func (s *Store) OwnerDesignated(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var count int
	if err := s.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile WHERE is_owner = 1`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// UpdateProfileSettings applies a partial Profile policy write (admission,
// transcode, and track-preference fields) and returns the updated Profile.
// Disabling a Profile never touches its engagement history — only future
// session admission and pickers are affected.
func (s *Store) UpdateProfileSettings(ctx context.Context, id ProfileID, settings ProfileSettings) (Profile, error) {
	if id == "" {
		return Profile{}, ValidationError("profile ID is required")
	}
	if settings.empty() {
		return Profile{}, ValidationError("no profile settings to update")
	}
	if err := settings.validate(); err != nil {
		return Profile{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	profile, err := s.profileSQL(ctx, id)
	if err != nil {
		return Profile{}, err
	}
	if settings.Name != nil {
		profile.Name = strings.TrimSpace(*settings.Name)
	}
	if settings.Kind != nil {
		if profile.Kind == ProfilePlayer && *settings.Kind != ProfilePlayer {
			return Profile{}, ValidationError("player profile kind cannot be changed")
		}
		if profile.Kind != ProfilePlayer && *settings.Kind == ProfilePlayer {
			return Profile{}, ValidationError("profile kind cannot be changed to player")
		}
		if *settings.Kind != ProfileAdult && profile.IsOwner {
			return Profile{}, ValidationError("cannot change owner profile to managed; transfer ownership to another adult profile first")
		}
		profile.Kind = *settings.Kind
	}
	if settings.MaxConcurrentStreams != nil {
		if *settings.MaxConcurrentStreams == 0 {
			profile.MaxConcurrentStreams = nil // 0 clears the cap back to unlimited
		} else {
			limit := *settings.MaxConcurrentStreams
			profile.MaxConcurrentStreams = &limit
		}
	}
	if settings.TranscodeAllowed != nil {
		profile.TranscodeAllowed = *settings.TranscodeAllowed
	}
	if settings.Disabled != nil {
		// Lockout-safety: the owner Profile is the only Profile that
		// can open an Admin Session once one is designated; a disabled Profile
		// refuses new sessions, so disabling the owner would strand Admin once its
		// sessions lapse (no profile delete exists, and the gate still denies
		// non-owner adults). Refuse — ownership must be transferred first.
		if *settings.Disabled && profile.IsOwner {
			return Profile{}, ValidationError("cannot disable the owner profile; transfer ownership to another adult profile first")
		}
		profile.Disabled = *settings.Disabled
	}
	if settings.AudioLanguages != nil {
		profile.AudioLanguages = trimmedLanguages(*settings.AudioLanguages)
	}
	if settings.SubtitleLanguages != nil {
		profile.SubtitleLanguages = trimmedLanguages(*settings.SubtitleLanguages)
	}
	if settings.SubtitleMode != nil {
		profile.SubtitleMode = *settings.SubtitleMode
	}
	if settings.PreferSDH != nil {
		profile.PreferSDH = *settings.PreferSDH
	}
	if settings.IntegrationSignIn != nil {
		profile.IntegrationSignIn = *settings.IntegrationSignIn
	}
	if settings.RemoteMaxBitrate != nil {
		profile.RemoteMaxBitrate = *settings.RemoteMaxBitrate
	}
	if err := s.updateProfileSettingsSQL(ctx, profile, settings); err != nil {
		return Profile{}, err
	}
	return s.profileSQL(ctx, id)
}

// SetProfileLibraries replaces a Profile's Library grants. Managed Profiles
// cannot receive restricted Libraries because they have no Reveal path.
func (s *Store) SetProfileLibraries(ctx context.Context, id ProfileID, libraryIDs []LibraryID) (Profile, error) {
	if id == "" {
		return Profile{}, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}
	profile, err := s.profileSQL(ctx, id)
	if err != nil {
		return Profile{}, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return Profile{}, err
	}
	byID := make(map[LibraryID]Library, len(libraries))
	for _, library := range libraries {
		byID[library.ID] = library
	}
	for _, libraryID := range libraryIDs {
		library, ok := byID[libraryID]
		if !ok {
			return Profile{}, ValidationError("library not found")
		}
		if profile.Kind == ProfileManaged && library.IsRestricted {
			return Profile{}, ValidationError("managed profile cannot be granted restricted libraries")
		}
		if profile.Kind == ProfilePlayer && library.IsRestricted {
			return Profile{}, ValidationError("player profile cannot be granted restricted libraries")
		}
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_library WHERE profile_id = ?`, id); err != nil {
		return Profile{}, err
	}
	seen := map[LibraryID]bool{}
	position := 0
	for _, libraryID := range libraryIDs {
		if seen[libraryID] {
			continue
		}
		seen[libraryID] = true
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO profile_library(profile_id, library_id, position) VALUES (?, ?, ?)`,
			id, libraryID, position); err != nil {
			return Profile{}, err
		}
		position++
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	return s.profileSQL(ctx, id)
}

// trimmedLanguages normalizes a validated language list; empty lists store as nil.
func trimmedLanguages(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	trimmed := make([]string, len(list))
	for i, language := range list {
		trimmed[i] = strings.TrimSpace(language)
	}
	return trimmed
}

// profileIDForName slugs a display name into a stable profile identifier.
func profileIDForName(name string) ProfileID {
	return ProfileID("profile-" + strings.TrimPrefix(string(libraryIDForTitle(name)), "library-"))
}
