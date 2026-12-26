// Package server wires the HTTP surface and records every mounted route.
package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/beam"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/moderation"
	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/web"
)

// maxControlBody caps the request body of the JSON control endpoints. These
// bodies are small (enrollment, pairing, playback-info, promote/logout), so a
// 1 MiB ceiling is generous while preventing an unauthenticated client from
// forcing unbounded allocation by streaming a giant body (DoS). It is NOT
// applied to byte/stream routes served through mediahttp.
const maxControlBody = 1 << 20 // 1 MiB

// Route is a mounted HTTP route.
type Route struct {
	Method      string
	Pattern     string
	RevealClass reveal.SurfaceClass
}

// Server is the HTTP handler for the Beamfall process.
type Server struct {
	mux           *http.ServeMux
	handler       http.Handler
	routes        []Route
	accessClasses map[string]AccessClass
	// lanAutoJoinEnv overrides the host lookups of the LAN Viewer auto-join
	// origin test (lan_auto_join.go); nil reads the real host. Tests only.
	lanAutoJoinEnv *lanAutoJoinEnv
	// audit records privileged route operations (route_audit.go); nil uses
	// the default logger.
	audit             observability.AuditRecorder
	manifest          *manifest.Service
	playback          *playback.Service
	beam              *beam.Service
	pairing           *pairing.Service
	graph             http.Handler
	unmatchedArtwork  unmatchedArtworkCreator
	media             *mediahttp.Handler
	auth              *auth.Service
	jobStats          JobStatsProvider
	jobQueue          JobQueueAgeProvider
	sessionTranscodes SessionTranscodeTerminator
	events            EventStore
	groupSyncHub      GroupSyncSubscriber
	streamObserver    EventStreamObserver
	pushNotifications PushNotificationStore
	v1                V1Store
	partyGuests       PartyGuestStore
	v1ScanEnqueue     V1ScanEnqueuer
	v1ProviderSchemes map[string][]store.MetadataScraper
	v1Progress        V1ProgressRecorder
	backupEncryptor   store.BackupIngestEncryptor
	// uploadGrants holds the short-lived per-session grants that authorize
	// backup upload chunk PUTs and finalize (CORE-4186).
	uploadGrants  *backupUploadGrants
	readiness     ReadinessProvider
	sessions      SessionCountProvider
	transcode     TranscodeCountProvider
	library       LibrarySizeProvider
	relayMetrics  RelayMetricsProvider
	publicMetrics bool
	// deviceGrants holds the upload-only grants an Admin Session mints for its
	// own Device and one Library, so a photo import outlives the admin window
	// (CORE-3807).
	deviceGrants *deviceUploadGrants
	// metricsScrapeDigest is the SHA-256 of this run's /metrics scrape
	// credential; nil means none was established, which refuses every bearer.
	metricsScrapeDigest []byte
	testFaults          atomic.Pointer[testFaults]
	buildIdentity       capabilities.Report
	buildSHA            string
	seedProfile         string
	seedVersion         string
	// capsMu guards capabilities and sourceOfferURL, which an operator flip
	// re-publishes while /health and /source read them.
	capsMu               sync.RWMutex
	capabilities         []string
	sourceOfferURL       string
	oidcStartLimiter     *fixedWindowLimiter
	moderationLimiter    *fixedWindowLimiter
	ffmpegSourceDir      string
	proxyTee             http.HandlerFunc
	liveTune             http.HandlerFunc
	liveRead             bool
	remoteArtwork        RemoteArtworkServer
	packAuthority        http.HandlerFunc
	packManifest         http.HandlerFunc
	packContent          http.HandlerFunc
	packKey              http.HandlerFunc
	packStatus           http.HandlerFunc
	packTransferMint     http.HandlerFunc
	packTransferGet      http.HandlerFunc
	packAttestChallenge  http.HandlerFunc
	packDeviceKey        http.HandlerFunc
	moderation           *moderation.Service
	observability        ObservabilityController
	baseURL              *url.URL
	knownProxies         *KnownProxies
	artworkImport        ArtworkImporter
	artworkApply         artworkApplyStore
	folderArtwork        folderArtworkStore
	mediaUploadPlanner   MediaUploadPlanner
	mediaUploads         mediaUploadStore
	subscriptionExport   subscriptionExportStore
	subscriptionSealed   func(store.LibraryID) bool
	profilePictures      profilePictureStore
	oidc                 *OIDCController
	compat               *compatState
	devBuilds            *devBuildsFile
	compatRefusalDir     string
	deviceSurfaces       deviceSurfaceStore
	deviceBuilds         deviceBuildStore
	playerCommanded      playerCommandedMediaStore
	prewarmConfigs       prewarmConfigStore
	prewarmEnvMode       string
	notificationServices notificationServiceStore
	serviceSignupLimit   *fixedWindowLimiter
	serviceSignupTotal   *fixedWindowLimiter
	servicePublishLimit  *fixedWindowLimiter
	// eventStreams counts open /api/events and /v1/events streams for the
	// per-principal cap and the open-streams gauge.
	eventStreams eventStreamState
	// requestMetrics counts every request by status class for /metrics.
	requestMetrics requestMetrics
	// authRefusals counts `auth refused` audit records by reason for /metrics.
	authRefusals authRefusalMetrics
	// lookPath resolves the FFmpeg binaries /health reports; nil means
	// exec.LookPath, the same PATH lookup internal/ffmpeg uses.
	lookPath func(string) (string, error)
}

// ContextWithRelayedRequest marks requests accepted by the relay-only backend
// listener. It is process-local; clients cannot spoof it with headers.
func ContextWithRelayedRequest(ctx context.Context) context.Context {
	return auth.WithRelayOrigin(ctx)
}

func requestFromRelay(r *http.Request) bool {
	return auth.RelayOrigin(r.Context())
}

// RequestFromRelay reports the process-local relay marker to separately
// mounted, removable route groups. Clients cannot forge the context value.
func RequestFromRelay(r *http.Request) bool {
	return requestFromRelay(r)
}

// requestIDKey is the per-request correlation ID stored in the request context.
// The ID is generated at the ServeHTTP boundary, written as X-Beamfall-Request-Id
// on the response, and included in every 5xx log line so operator log streams
// can correlate a server error with a specific client request.
type requestIDKey struct{}

// requestIDFromContext returns the correlation ID for the request, or "" when
// none has been attached (e.g. internal synthetic requests in tests).
func requestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

// requestIDHeader is the response header that carries the per-request correlation
// ID so clients can include it in support reports.
const requestIDHeader = "X-Beamfall-Request-Id"

// newRequestID generates a short opaque hex correlation ID. 8 bytes of randomness
// gives 1-in-2^64 collision odds per server restart — sufficient for local ops logs.
func newRequestID() string {
	return fmt.Sprintf("%016x", rand.Uint64()) // #nosec G404 -- request ID is a non-secret log correlation token
}

// JobStatsProvider supplies ops counters for /metrics.
type JobStatsProvider interface {
	JobStats(context.Context) ([]store.JobStatsRow, error)
}

type idempotentLogoutJobStats struct {
	JobStatsProvider
	revoker sessionRevoker
}

func (p idempotentLogoutJobStats) TerminateSession(ctx context.Context, id store.SessionID) error {
	err := p.revoker.TerminateSession(ctx, id)
	if errors.Is(err, store.ValidationError("session not found")) {
		return nil
	}
	return err
}

func makeLogoutIdempotent(provider JobStatsProvider) JobStatsProvider {
	revoker, ok := provider.(sessionRevoker)
	if !ok {
		return provider
	}
	return idempotentLogoutJobStats{JobStatsProvider: provider, revoker: revoker}
}

// JobQueueAgeProvider supplies the oldest-waiting-job age for ADR-0146 §8's
// job-queue-age SLI. A nil provider omits the gauge rather than fabricating one.
type JobQueueAgeProvider interface {
	OldestQueuedJobAgeMs(context.Context, time.Time) (int64, bool, error)
}

// ReadinessProvider answers the /health readiness probe: nil means the store is
// reachable and migrated, a non-nil error names why it is not.
type ReadinessProvider interface {
	Ready(context.Context) error
}

// SessionCountProvider supplies the active-playback-session gauge for /metrics.
type SessionCountProvider interface {
	ActiveSessionCount(context.Context, time.Time) (int, error)
}

// TranscodeCountProvider supplies the active-realtime-transcode gauge for
// /metrics (the resource governor's live count).
type TranscodeCountProvider interface {
	ActiveTranscodes() int
}

// LibrarySizeProvider supplies the total-Media gauge for /metrics.
type LibrarySizeProvider interface {
	LibraryMediaTotal(context.Context) (int, error)
}

// RelayMetricsProvider supplies relay carrier failure/cap counters for /metrics.
type RelayMetricsProvider interface {
	RelayMetrics() (backendDialFailures, streamCapRefusals uint64)
}

type ObservabilityController interface {
	RecordGauge(context.Context, string, int64, map[string]string) error
	PrometheusText(*http.Request) string
}

// Option configures a Server at construction.
type Option func(*Server)

// WithUnmatchedArtworkCreator supplies the command capability used by the
// unmatched-artwork upload route independently of the GraphQL HTTP transport.
func WithUnmatchedArtworkCreator(creator unmatchedArtworkCreator) Option {
	return func(s *Server) { s.unmatchedArtwork = creator }
}

// WithCompatRefusalJournalDir supplies the independent refusal-only journal
// directory used when the catalog cannot accept either invalidation write.
func WithCompatRefusalJournalDir(path string) Option {
	return func(s *Server) { s.compatRefusalDir = strings.TrimSpace(path) }
}

// WithSubscriptionLibrarySealed supplies the runtime seal state for Subscription exports.
func WithSubscriptionLibrarySealed(sealed func(store.LibraryID) bool) Option {
	return func(s *Server) { s.subscriptionSealed = sealed }
}

// startupEnv reads and validates the environment-derived server settings.
func startupEnv() (*url.URL, *KnownProxies, error) {
	baseURL, err := parseBaseURL(os.Getenv("BEAMFALL_BASE_URL"))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid BEAMFALL_BASE_URL: %w", err)
	}
	knownProxies, err := ParseKnownProxies(
		os.Getenv("BEAMFALL_KNOWN_PROXIES"),
		strings.EqualFold(strings.TrimSpace(os.Getenv("BEAMFALL_ALLOW_BROAD_KNOWN_PROXIES")), "true"),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid BEAMFALL_KNOWN_PROXIES: %w", err)
	}
	return baseURL, knownProxies, nil
}

// ValidateStartupEnv reports an invalid BEAMFALL_BASE_URL or
// BEAMFALL_KNOWN_PROXIES as an error so the caller can fail startup cleanly
// before New, which would otherwise panic on the same input.
func ValidateStartupEnv() error {
	_, _, err := startupEnv()
	return err
}

// New creates an HTTP server with every route mounted through the recording helper.
func New(manifests *manifest.Service, playbackInfo *playback.Service, beamService *beam.Service, pairingService *pairing.Service, graphHandler http.Handler, mediaHandler *mediahttp.Handler, authService *auth.Service, jobStats JobStatsProvider, opts ...Option) *Server {
	baseURL, knownProxies, err := startupEnv()
	if err != nil {
		panic(err)
	}
	firstPartyBuilds, err := capabilities.FirstPartyBuildCatalog()
	if err != nil {
		panic(fmt.Errorf("invalid release first-party build catalog: %w", err))
	}
	defaultCapabilities := capabilities.EnabledIDs(nil)
	report := capabilities.Current()
	if playbackInfo != nil && authService != nil {
		playbackInfo.SetAuth(authService)
	}
	if mediaHandler != nil && playbackInfo != nil {
		mediaHandler.SetPlayback(playbackInfo)
	}
	s := &Server{
		mux:             http.NewServeMux(),
		accessClasses:   make(map[string]AccessClass),
		uploadGrants:    newBackupUploadGrants(time.Now),
		deviceGrants:    newDeviceUploadGrants(time.Now),
		ffmpegSourceDir: ffmpegSourceDir,
		manifest:        manifests,
		playback:        playbackInfo,
		beam:            beamService,
		pairing:         pairingService,
		graph:           graphHandler,
		media:           mediaHandler,
		auth:            authService,
		jobStats:        jobStats,
		buildSHA:        detectBuildSHA(),
		buildIdentity: capabilities.Report{
			Version:   report.Version,
			Commit:    report.Commit,
			BuildDate: report.BuildDate,
			BuildTags: report.BuildTags,
		},
		capabilities: append([]string{}, defaultCapabilities...),
		baseURL:      baseURL,
		knownProxies: knownProxies,
	}
	for _, opt := range opts {
		opt(s)
	}
	s.compat = newCompatState(s.buildSHA, s.capabilities, firstPartyBuilds)
	s.devBuilds = newDevBuildsFile(os.Getenv(devBuildsFileEnv), s.compat)
	s.devBuilds.refresh()
	s.bindCompatStreamTokens()
	s.jobStats = makeLogoutIdempotent(s.jobStats)
	if knownProxies != nil {
		slog.Info("known proxies enabled", "cidrs", knownProxies.String())
	}
	// The GraphQL endpoint is wired in as an opaque http.Handler (no
	// server→graph import, ARCHITECTURE.md §4 "no transport leaks"); this
	// structural assertion recovers just the one exported capability the
	// artwork upload route needs. graph.Handler
	// already satisfies it via PrepareUploadedArtwork.
	if importer, ok := graphHandler.(ArtworkImporter); ok {
		s.artworkImport = importer
	}
	if applyStore, ok := jobStats.(artworkApplyStore); ok {
		s.artworkApply = applyStore
	}
	if faStore, ok := jobStats.(folderArtworkStore); ok {
		s.folderArtwork = faStore
	}
	if subscriptions, ok := jobStats.(subscriptionExportStore); ok {
		s.subscriptionExport = subscriptions
	}
	if pictures, ok := jobStats.(profilePictureStore); ok {
		s.profilePictures = pictures
	}
	if deviceSurfaces, ok := jobStats.(deviceSurfaceStore); ok {
		s.deviceSurfaces = deviceSurfaces
	}
	if deviceBuilds, ok := jobStats.(deviceBuildStore); ok {
		s.deviceBuilds = deviceBuilds
	}
	if uploads, ok := jobStats.(mediaUploadStore); ok {
		s.mediaUploads = uploads
	}
	if commanded, ok := jobStats.(playerCommandedMediaStore); ok {
		s.playerCommanded = commanded
	}
	s.notificationServices, _ = jobStats.(notificationServiceStore)
	if prewarmCfg, ok := jobStats.(prewarmConfigStore); ok {
		s.prewarmConfigs = prewarmCfg
	}
	s.handle(http.MethodGet, "/health", "", s.health)
	s.handle(http.MethodGet, "/metrics", reveal.Aggregate, s.metrics)
	// AGPL §13 source offer for the exact running release. The redirect target
	// is injected at build time through capabilities.SourceOfferURL and is never
	// accepted from a request. Development builds with no offer fail closed.
	s.handle(http.MethodGet, "/source", "", s.sourceOffer)
	// GPL corresponding source for the FFmpeg build the container image ships
	// (CORE-2497), served from the archive the image carries.
	s.handle(http.MethodGet, "/source/ffmpeg", "", s.ffmpegSource)
	// RFC 9116 vulnerability disclosure contact (GCR-037-C, ADR-0167 §4).
	s.handle(http.MethodGet, securityTxtPath, "", s.securityTxt)
	s.handle(http.MethodGet, apiDocsPath, "", s.apiDocsReference)
	s.handle(http.MethodGet, apiDocsOpenAPIPath, "", s.apiDocsOpenAPI)
	s.handle(http.MethodPost, "/api/graphql", reveal.ContentJSON, s.graphQL)
	s.handle(http.MethodPost, compatHandshakePath, reveal.ContentJSON, s.compatHandshake)
	s.handle(http.MethodPost, createMediaArtworkRoutePattern, reveal.ContentJSON, s.createMediaWithArtwork)
	s.handle(http.MethodGet, "/api/manifest", reveal.ContentJSON, s.manifestDocument)
	s.handle(http.MethodGet, subscriptionExportPath, reveal.ContentBytes, s.exportSubscriptions)
	s.handle(http.MethodPost, "/api/playback-info", reveal.ContentJSON, s.playbackInfo)
	s.handle(http.MethodPost, "/api/playback-prewarm", reveal.ContentJSON, s.playbackPrewarm)
	s.registerPrewarmConfigRoutes()
	s.handle(http.MethodPost, "/api/preview-info", reveal.ContentJSON, s.previewInfo)
	s.handle(http.MethodPost, "/api/player-spec/resolve", reveal.ContentJSON, s.resolvePlayerSpec)
	s.handle(http.MethodPost, "/api/beam/offers", reveal.ContentJSON, s.createBeamOffer)
	s.handle(http.MethodPost, "/api/beam/claims", reveal.ContentJSON, s.claimBeamOffer)
	s.handle(http.MethodPost, "/api/pairing-codes", reveal.ContentJSON, s.createPairingCode)
	s.handle(http.MethodPost, "/api/enroll", reveal.ContentJSON, s.enrollDevice)
	s.handle(http.MethodPost, "/api/admin-signin", reveal.ContentJSON, s.adminSignInNativeDevice)
	s.handle(http.MethodPost, "/api/pairing-requests", reveal.ContentJSON, s.requestDevicePairing)
	s.handle(http.MethodPost, "/api/pairing-requests/poll", reveal.ContentJSON, s.pollDevicePairing)
	s.handle(http.MethodPost, "/api/pairing-requests/regenerate", reveal.ContentJSON, s.regenerateDevicePairing)
	s.handle(http.MethodPost, "/api/pairing-requests/cancel", reveal.ContentJSON, s.cancelDevicePairing)
	s.handle(http.MethodGet, "/api/pairing-requests", reveal.ContentJSON, s.listDevicePairingRequests)
	s.handle(http.MethodPost, "/api/pairing-requests/approve", reveal.ContentJSON, s.approveDevicePairingRequest)
	s.handle(http.MethodPost, "/api/pairing-requests/deny", reveal.ContentJSON, s.denyDevicePairingRequest)
	s.handle(http.MethodPost, "/api/party/join", reveal.ContentJSON, s.partyJoin)
	s.handle(http.MethodGet, "/api/party/guest", reveal.ContentJSON, s.partyGuestView)
	s.handle(http.MethodGet, "/api/party/guest/search", reveal.ContentJSON, s.partyGuestSearch)
	s.handle(http.MethodPost, "/api/party/guest/request", reveal.ContentJSON, s.partyGuestRequest)
	s.handle(http.MethodPost, "/api/party/guest/cancel", reveal.ContentJSON, s.partyGuestCancel)
	// Guideline 1.2 UGC moderation (NATIVEMGR-4, apple ADR-0004 §4): in-app
	// content reporting + per-Profile content blocking for the self-hosted
	// client. These are VIEWER content-safety surfaces consumed by the client
	// (like /api/playback-info), NOT management/Console routes, so they are
	// deliberately absent from tools/mgmt-manifest managementHTTPRoutes. The
	// JSON write routes carry the ContentJSON Reveal class; /api/moderation/
	// contact returns only the published contact (no content) so it has no
	// Reveal class and is allowlisted in conformance/route_test.go.
	s.handle(http.MethodPost, "/api/moderation/report", reveal.ContentJSON, s.moderationReport)
	s.handle(http.MethodPost, "/api/moderation/block", reveal.ContentJSON, s.moderationBlock)
	s.handle(http.MethodGet, "/api/moderation/blocks", reveal.ContentJSON, s.moderationBlocks)
	s.handle(http.MethodGet, "/api/moderation/contact", "", s.moderationContact)
	s.handle(http.MethodGet, "/api/notifications/targets", reveal.ContentJSON, s.notificationTargets)
	s.handle(http.MethodPost, "/api/notifications/send", reveal.ContentJSON, s.sendNotification)
	s.handle(http.MethodGet, "/api/push/notifications/{id}", reveal.ContentJSON, s.pushNotification)
	s.handle(http.MethodGet, "/api/media/direct/", reveal.ContentBytes, s.media.Direct)
	s.handle(http.MethodGet, "/api/media/artwork-candidate/", reveal.ContentBytes, s.media.ArtworkCandidate)
	s.handle(http.MethodGet, "/api/media/artwork/", reveal.ContentBytes, s.media.Artwork)
	// Create-Media artwork upload for a hand-authored, no-match Media
	//: the binary-upload seam Core lacked —
	// artwork previously entered only by sourceURL. Session/CSRF/manager-gated
	// like the other web-Console write routes; the multipart body is excluded
	// from the JSON-Content-Type check below, mirroring "/v1/backups/media".
	s.handle(http.MethodPost, artworkUploadPattern, reveal.ContentJSON, s.uploadArtwork)
	s.handle(http.MethodPost, folderArtworkUploadPattern, reveal.ContentJSON, s.uploadFolderArtwork)
	s.handle(http.MethodGet, folderArtworkServePattern, reveal.ContentBytes, s.serveFolderArtwork)
	s.registerNotificationServiceRoutes()
	s.registerMediaUploadRoutes()
	s.registerDeviceUploadGrantRoutes()
	s.handle(http.MethodPost, profilePictureUploadPattern, reveal.ContentJSON, s.uploadProfilePicture)
	s.handle(http.MethodDelete, profilePicturePattern, reveal.ContentJSON, s.deleteProfilePicture)
	s.handle(http.MethodGet, profilePicturePattern, reveal.ContentBytes, s.profilePicture)
	s.handle(http.MethodGet, "/api/entity/artwork/", reveal.ContentBytes, s.media.EntityArtwork)
	// Directory artwork served through the server (CORE-2966) so clients never
	// load a third-party image host. Session-authenticated like entity artwork;
	// always mounted and 503 until wired (remoteArtworkRoute).
	s.handle(http.MethodGet, remoteArtworkPattern, reveal.ContentBytes, s.remoteArtworkRoute)
	s.handle(http.MethodGet, "/api/media/hls/", reveal.ContentBytes, s.media.HLS)
	s.handle(http.MethodGet, "/api/media/assets/", reveal.ContentBytes, s.media.Assets)
	s.handle(http.MethodGet, "/api/media/subtitle/", reveal.ContentBytes, s.media.Subtitles)
	// Sidecar caption track: an external .srt/.vtt file
	// discovered next to the media file, served as a WebVTT sidecar under its own
	// Stream-Token target. Serves media bytes, so it joins the ContentBytes
	// Reveal class like the muxed-subtitle route above.
	s.handle(http.MethodGet, "/api/media/sidecar/", reveal.ContentBytes, s.media.Sidecars)
	// The subtitle MUTATION surface: the write halves of the
	// pinned subtitle choice and the offset nudge, whose read halves are the
	// playback pre-selection and the sidecar route's server-side cue shift.
	// Unlike the byte routes above these are Profile-SESSION writes carrying
	// JSON, not Stream-Token byte reads, so they take the ContentJSON Reveal
	// class like the other per-Profile command routes. They live on the media
	// handler because the nudge is keyed on the sidecar's own track fingerprint,
	// which only that package derives.
	s.handle(http.MethodPost, "/api/media/subtitle-pin", reveal.ContentJSON, s.media.SetSubtitlePin)
	s.handle(http.MethodPost, "/api/media/subtitle-offset", reveal.ContentJSON, s.media.SetSubtitleOffset)
	// Online subtitle search (CORE-1690): opt-in provider search and a download
	// that lands as a sidecar caption. Profile-session JSON like the writes above.
	s.handle(http.MethodGet, "/api/media/subtitle-search", reveal.ContentJSON, s.media.SubtitleSearchStatus)
	s.handle(http.MethodPost, "/api/media/subtitle-search", reveal.ContentJSON, s.media.SearchSubtitles)
	s.handle(http.MethodPost, "/api/media/subtitle-download", reveal.ContentJSON, s.media.DownloadSubtitle)
	// Removal of a downloaded subtitle kept in the managed store (CORE-3103).
	s.handle(http.MethodPost, "/api/media/subtitle-remove", reveal.ContentJSON, s.media.RemoveSubtitle)
	// Proxy-tee stream of a provisional Media: the server ranges
	// the origin enclosure to the client through this Stream-Token'd endpoint and
	// tees the bytes to disk, then promotes the copy in place on completion. It
	// serves media bytes, so it joins the ContentBytes Reveal class like Direct.
	// Always mounted; an unwired proxy-tee service degrades to 503 (proxyStream).
	s.handle(http.MethodGet, "/api/media/proxy/", reveal.ContentBytes, s.proxyStream)
	s.handle(http.MethodGet, "/api/media/live/", reveal.ContentBytes, s.liveStream)
	// Offline Pack manifest + server-delivered key material (ADR-0098 area 6):
	// Pack-subject Stream Token routes. They serve pack bytes/material, so they
	// join the ContentBytes Reveal class. Always mounted; an unwired offlinepack
	// service degrades to 503. The handlers run the dual check (token verify +
	// live pack-state/Reveal re-check) before serving, so a revoked/relocked/
	// sealed pack is denied even when the token still verifies.
	s.handle(http.MethodGet, "/api/pack/authority", reveal.ContentJSON, s.packAuthorityDocument)
	s.handle(http.MethodGet, "/api/pack/manifest/", reveal.ContentBytes, s.packManifestStream)
	s.handle(http.MethodGet, "/api/pack/content/", reveal.ContentBytes, s.packContentStream)
	s.handle(http.MethodGet, "/api/pack/key/", reveal.ContentBytes, s.packKeyStream)
	s.handle(http.MethodGet, "/api/pack/status/", reveal.ContentJSON, s.packStatusStream)
	// Range-resumable download leases (CORE-5053): an enrolled device session mints a
	// grant for one Part, and a background transfer presents it in the path.
	s.handle(http.MethodPost, "/api/pack/transfer", reveal.ContentJSON, s.packTransferMintStream)
	s.handle(http.MethodGet, "/api/pack/transfer/", reveal.ContentBytes, s.packTransferStream)
	s.handle(http.MethodPost, "/api/pack/attestation-challenge", reveal.ContentJSON, s.packAttestationChallengeStream)
	s.handle(http.MethodPost, "/api/pack/device-key", reveal.ContentJSON, s.packDeviceKeyStream)
	// Process-root convenience redirect: exact-root only. First-run
	// setup branching remains inside the Core Web UI after GET /api/setup.
	s.handle(http.MethodGet, "/{$}", "", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/web/", http.StatusTemporaryRedirect)
	})
	// The embedded web app shell: the React SPA (Viewer / Manage /
	// Console), static bytes identical for every session — content only ever
	// arrives through the API surfaces above. An SPA fallback serves the shell
	// for client-routed deep links (BrowserRouter resolves the route).
	s.handle(http.MethodGet, "/web/", reveal.ContentBytes, webAppHandler(baseURL))
	s.mountWebPrivateHandlers()
	// Reveal-filtered SSE event stream: a long-lived delivery
	// channel, so it joins the Reveal registry as an EventFanout surface — a
	// restricted-Media event never reaches an unrevealed session.
	s.handle(http.MethodGet, "/api/events", reveal.EventFanout, func(w http.ResponseWriter, r *http.Request) {
		s.eventStream(w, r, s.compatEventGuard(r), "no-store")
	})
	// Ambient Group Conductor latency calibration: the
	// LAN-only four-timestamp NTP handshake a device runs when it joins an
	// Ambient Group. Session-authenticated and LAN-gated in the handler
	// (requestIsLAN), so the conductor is never reachable over the relay/remote
	// path. It returns only server-clock timestamps — no library content — so it
	// joins the ContentJSON Reveal class like the other control endpoints.
	s.handle(http.MethodPost, "/api/group/calibrate", reveal.ContentJSON, s.groupCalibrate)
	// The ADR-0040 /v1/ stable developer contract: per-route scope-gated REST
	// endpoints over existing reveal-filtered store reads, plus a /v1/events
	// alias of the SSE stream. Always mounted; an unwired V1Store degrades to
	// 503 on the read routes (mountV1).
	s.mountV1()
	s.handler = recoverPanics(s.mux)
	return s
}

func detectBuildSHA() string {
	if sha := strings.TrimSpace(os.Getenv("BEAMFALL_BUILD_SHA")); sha != "" {
		return sha
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value
			}
		}
	}
	return "development"
}

// SetBackupIngestEncryptor wires the ENC-4 upload byte encryptor at composition
// time. The server keeps only the store-owned interface so libencrypt remains a
// leaf package and encrypted bytes are written by the approved cipher seam.
func (s *Server) SetBackupIngestEncryptor(encryptor store.BackupIngestEncryptor) {
	s.backupEncryptor = encryptor
}

func init() {
	// Go's mime database has no built-in entry for .webmanifest, so
	// http.ServeContent would content-sniff the PWA manifest as text/plain.
	// Register the spec-correct type once at startup (process-global) so the
	// embedded file server serves it with the right Content-Type.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// webAppHandler serves the embedded React bundle (web.AppAssets) at /web/.
// Real asset requests are served from the bundle; any other path under the
// prefix returns index.html so the client-side router (BrowserRouter) can
// resolve the route — the SPA deep-link fallback. The bundle is static bytes;
// all content still arrives only through the API surfaces.
func webAppHandler(configuredBase ...*url.URL) http.HandlerFunc {
	var base *url.URL
	if len(configuredBase) != 0 {
		base = configuredBase[0]
	}
	return webAppHandlerFS(web.AppAssets(), base)
}

// castSenderScriptSources are the CSP script sources of the Google Cast sender
// SDK (CORE-1679): the cast_sender.js loader, the CAF sender framework it loads
// on desktop Chromium, and the Android Chrome loader it delegates to. Path
// prefixes keep the allowance off the rest of the host.
const castSenderScriptSources = "https://www.gstatic.com/cv/js/sender/ " +
	"https://www.gstatic.com/cast/sdk/libs/sender/ " +
	"https://www.gstatic.com/eureka/clank/"

func webAppHandlerFS(assets fs.FS, base *url.URL) http.HandlerFunc {
	fileServer := http.StripPrefix("/web/", http.FileServerFS(assets))
	index, _ := fs.ReadFile(assets, "index.html")
	rewrittenText := make(map[string][]byte)
	if base != nil && base.Path != "" {
		_ = fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !textWebAsset(name) {
				return nil
			}
			body, readErr := fs.ReadFile(assets, name)
			if readErr == nil {
				rewrittenText[name] = rewriteWebBasePaths(body, base)
			}
			return nil
		})
		if rewritten, ok := rewrittenText["index.html"]; ok {
			index = rewritten
		}
	}
	cache := newWebAssetCache(assets, rewrittenText)
	serveShell := func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		// The shell is the only un-hashed entry point: a cached copy after a
		// binary upgrade references chunk hashes the new server no longer has,
		// so it must never be stored by the browser (the worker precaches its
		// own content-versioned copy for offline). A <meta http-equiv> cannot
		// express this — browsers ignore it — so the header is the contract.
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// CSP: an XSS backstop for the embedded React surface, whose
		// CSRF model relies on same-origin script. All scripts/styles/assets load
		// from same-origin /web/, so default-src 'self' is the base. Provable
		// additions the bundle needs (verified against app-dist): the Vite vendor
		// chunks inject runtime <style> elements and inline element styles that no
		// static hash can cover (style-src 'unsafe-inline'); HLS.js runs its demuxer
		// in a blob: Worker and assigns a blob: MediaSource URL to <video>.src
		// (worker-src/media-src blob:). No inline SCRIPT is allowed — the XSS
		// backstop stays intact. The one script exception is the Google Cast
		// sender SDK (CORE-1679), which the player loads on demand in a
		// Cast-capable browser: its loader and the framework it pulls, scoped
		// to their gstatic paths. 'wasm-unsafe-eval' lets the audio visualizer
		// compile the same-origin Oscillux WebAssembly core (CORE-1309); it
		// permits WebAssembly compilation only, never JavaScript eval.
		// img-src adds data: for the stylesheet's inline SVG icons (the select
		// chevron, CORE-2323) and blob: for zero-copy cached artwork object
		// URLs; an image source cannot run script.
		h.Set("Content-Security-Policy",
			"default-src 'self'; "+
				"script-src 'self' 'wasm-unsafe-eval' "+castSenderScriptSources+"; "+
				"style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data: blob:; "+
				"worker-src 'self' blob:; "+
				"media-src 'self' blob:; "+
				"object-src 'none'; "+
				"base-uri 'self'; "+
				"form-action 'self'; "+
				"frame-ancestors 'self'")
		_, _ = w.Write(index)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/web/")
		if rel == "sw.js" {
			// The worker script is also un-hashed: revalidate on every update
			// check so a new build's worker installs on the next navigation.
			w.Header().Set("Cache-Control", "no-cache")
		}
		if rel == "" || rel == "index.html" {
			serveShell(w, r)
			return
		}
		if _, err := fs.Stat(assets, rel); err != nil {
			if strings.HasPrefix(rel, "assets/") {
				http.NotFound(w, r)
				return
			}
			serveShell(w, r) // unknown client route → SPA shell
			return
		}
		body, rewritten := rewrittenText[rel]
		// Hashed bundle files are fully determined by the build, so they are
		// immutable — unless this server rewrote their bytes for a configured
		// base path: that content depends on runtime config, and a later
		// restart under another base would reuse the same URL.
		immutable := !rewritten && hashedWebAsset(rel)
		switch {
		case immutable:
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case rewritten:
			// Rewritten once at startup and served with a strong validator
			// below: the browser keeps the file and revalidates it, so a
			// repeat load costs a 304 instead of the whole bundle.
			w.Header().Set("Cache-Control", "no-cache")
		}
		asset := cache[rel]
		if asset == nil { // not compressible: images and fonts
			fileServer.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Add("Vary", "Accept-Encoding")
		var gz []byte
		var etag string
		if r.Header.Get("Range") == "" && acceptsGzip(r) {
			gz, etag = asset.gzip()
		}
		// Un-hashed files (sw.js, the manifest, icons, rewritten bundles)
		// revalidate, so each representation carries a strong validator.
		if !immutable {
			if gz == nil {
				etag = asset.etag()
			}
			h.Set("ETag", etag)
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if gz != nil {
			if contentType := mime.TypeByExtension(path.Ext(rel)); contentType != "" {
				h.Set("Content-Type", contentType)
			}
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(gz)))
			_, _ = w.Write(gz)
			return
		}
		if rewritten {
			if contentType := mime.TypeByExtension(path.Ext(rel)); contentType != "" {
				h.Set("Content-Type", contentType)
			}
			_, _ = w.Write(body)
			return
		}
		fileServer.ServeHTTP(w, r)
	}
}

// hashedWebAsset reports whether rel is a Vite content-hashed bundle file
// (assets/<name>-<hash>.<ext>).
func hashedWebAsset(rel string) bool {
	return strings.HasPrefix(rel, "assets/") && webAssetHashName.MatchString(path.Base(rel))
}

var webAssetHashName = regexp.MustCompile(`-[A-Za-z0-9_-]{8,}\.[A-Za-z0-9]+$`)

// compressibleWebAsset reports whether the embedded file is a text type worth
// compressing; images and fonts are already compressed.
func compressibleWebAsset(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".js", ".mjs", ".css", ".html", ".json", ".webmanifest", ".svg", ".map":
		return true
	default:
		return false
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		weight, ok := strings.CutPrefix(strings.TrimSpace(params), "q=")
		if !ok {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(weight), 64)
		return err != nil || q > 0
	}
	return false
}

// webAsset holds the derived forms of one compressible embedded file, each
// computed at most once on first use. Entries are independent, so a browser's
// parallel first requests after a restart compress different files
// concurrently instead of queueing behind one lock. The bundle is static, so
// entries never go stale.
type webAsset struct {
	etag func() string           // strong validator of the identity bytes
	gzip func() ([]byte, string) // encoded bytes and their validator; nil on failure
}

// newWebAssetCache indexes every compressible file up front, so the map is
// read-only while serving; load reads the served (possibly base-rewritten)
// bytes, only on a cache miss.
func newWebAssetCache(assets fs.FS, rewrittenText map[string][]byte) map[string]*webAsset {
	cache := make(map[string]*webAsset)
	_ = fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !compressibleWebAsset(name) {
			return nil
		}
		load := func() []byte {
			if body, ok := rewrittenText[name]; ok {
				return body
			}
			body, _ := fs.ReadFile(assets, name)
			return body
		}
		cache[name] = &webAsset{
			etag: sync.OnceValue(func() string { return strongETag(load()) }),
			gzip: sync.OnceValues(func() ([]byte, string) {
				var buf bytes.Buffer
				zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
				if _, err := zw.Write(load()); err != nil || zw.Close() != nil {
					return nil, ""
				}
				return buf.Bytes(), strongETag(buf.Bytes())
			}),
		}
		return nil
	})
	return cache
}

func strongETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// etagMatches applies If-None-Match's weak comparison (RFC 9110 §13.1.2).
func etagMatches(ifNoneMatch, etag string) bool {
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

func textWebAsset(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".js", ".css", ".json", ".webmanifest":
		return true
	default:
		return false
	}
}

func rewriteWebBasePaths(body []byte, base *url.URL) []byte {
	if base == nil || base.Path == "" {
		return body
	}
	result := bytes.Clone(body)
	for _, root := range []string{"web", "api", "v1"} {
		for _, lead := range []string{"\"", "'", "`", "url("} {
			old := []byte(lead + "/" + root)
			replacement := []byte(lead + base.Path + "/" + root)
			result = bytes.ReplaceAll(result, old, replacement)
		}
	}
	return result
}

// SetProxyTee wires the proxy-tee stream handler. The
// /api/media/proxy/ route is always mounted; until this is set it degrades to
// 503 (an unwired service, like the V1 read routes), so New keeps its signature
// and the proxy-tee stays an optional, podcast-plugin-driven capability.
func (s *Server) SetProxyTee(h http.HandlerFunc) {
	s.proxyTee = h
}

// SetModeration wires the Guideline 1.2 moderation service. The
// /api/moderation/ routes are always mounted; until this is set the write/read
// routes degrade to 503, so New keeps its signature.
func (s *Server) SetModeration(m *moderation.Service) {
	s.moderation = m
}

// moderationScope resolves a session-bound moderation scope from the request, or
// writes the appropriate error and returns ok=false. Report/block/blocks are
// session-only UI surfaces: a real Profile session is required, and an admin
// token or scoped developer API key is rejected — moderation state is per-Profile
// and not part of the scoped-key closed vocabulary.
func (s *Server) moderationScope(w http.ResponseWriter, r *http.Request) (moderation.Scope, bool) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return moderation.Scope{}, false
	}
	if scope.APITokenID != "" || scope.APIKeyID != "" || scope.ProfileID == "" {
		writeError(w, r, http.StatusForbidden, "moderation requires a Profile session")
		return moderation.Scope{}, false
	}
	return moderation.Scope{ProfileID: scope.ProfileID, DeviceID: scope.DeviceID}, true
}

func (s *Server) moderationReport(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if s.moderation == nil {
		writeError(w, r, http.StatusServiceUnavailable, "moderation unavailable")
		return
	}
	scope, ok := s.moderationScope(w, r)
	if !ok {
		return
	}
	if !s.allowModerationRequest(scope.ProfileID) {
		writeError(w, r, http.StatusTooManyRequests, "moderation rate limit exceeded")
		return
	}
	var req moderation.ReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if err := s.moderation.Report(scope, req); err != nil {
		if errors.Is(err, moderation.ErrInvalidRequest) {
			writeError(w, r, http.StatusBadRequest, "invalid report")
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "report failed", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"reported": true})
}

func (s *Server) moderationBlock(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if s.moderation == nil {
		writeError(w, r, http.StatusServiceUnavailable, "moderation unavailable")
		return
	}
	scope, ok := s.moderationScope(w, r)
	if !ok {
		return
	}
	if !s.allowModerationRequest(scope.ProfileID) {
		writeError(w, r, http.StatusTooManyRequests, "moderation rate limit exceeded")
		return
	}
	var req moderation.BlockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if err := s.moderation.Block(scope, req); err != nil {
		switch {
		case errors.Is(err, moderation.ErrInvalidRequest):
			writeError(w, r, http.StatusBadRequest, "invalid block")
		case errors.Is(err, moderation.ErrBlockLimit):
			writeError(w, r, http.StatusConflict, "block limit reached")
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "block failed", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"blocked": true})
}

func (s *Server) moderationBlocks(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if s.moderation == nil {
		writeError(w, r, http.StatusServiceUnavailable, "moderation unavailable")
		return
	}
	scope, ok := s.moderationScope(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"blocks": s.moderation.Blocks(scope)})
}

// moderationContact returns the published moderation/contact path. It is public
// (no session) and carries no content, so it has no Reveal surface class.
func (s *Server) moderationContact(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if s.moderation == nil {
		writeError(w, r, http.StatusServiceUnavailable, "moderation unavailable")
		return
	}
	writeJSON(w, http.StatusOK, s.moderation.Contact())
}

// proxyStream dispatches the proxy-tee route, degrading to 503 when no proxy-tee
// service is wired (the same honest-degrade posture as the V1 read routes).
func (s *Server) proxyStream(w http.ResponseWriter, r *http.Request) {
	// Proxy bytes live outside mediahttp, so join its token-response boundary
	// before either this dispatcher or the proxy-tee handler can commit headers.
	w = mediahttp.MarkStreamTokenResponseNonStorable(w)
	if s.proxyTee == nil {
		writeError(w, r, http.StatusServiceUnavailable, "proxy-tee unavailable")
		return
	}
	s.proxyTee(w, r)
}

// SetLiveTune wires the live tune stream handler (ADR-0244 D4). The
// /api/media/live/ route is always mounted and degrades to 503 until this is
// set, like the proxy-tee route.
func (s *Server) SetLiveTune(h http.HandlerFunc) {
	s.liveTune = h
}

// SetLiveRead records whether the composition wired the live read surface: a
// live-source provider, the live tuner behind playback and the visible live
// Library projection (CORE-4128). /health advertises live-read-v1 only while
// this is set, the live HLS route has a handler and FFmpeg resolves.
func (s *Server) SetLiveRead(wired bool) {
	s.liveRead = wired
}

// liveStream dispatches the Stream-Token-gated live HLS route.
func (s *Server) liveStream(w http.ResponseWriter, r *http.Request) {
	w = mediahttp.MarkStreamTokenResponseNonStorable(w)
	if s.liveTune == nil {
		writeError(w, r, http.StatusServiceUnavailable, "live tune unavailable")
		return
	}
	s.liveTune(w, r)
}

// SetPackHandlers wires the Offline Pack authority and artifact-serving
// handlers. The routes are always mounted and degrade to 503 until wired.
func (s *Server) SetPackHandlers(authority, manifest, content, key, status http.HandlerFunc) {
	s.packAuthority = authority
	s.packManifest = manifest
	s.packContent = content
	s.packKey = key
	s.packStatus = status
}

func (s *Server) packAuthorityDocument(w http.ResponseWriter, r *http.Request) {
	if s.packAuthority == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packAuthority(w, r)
}

func (s *Server) packManifestStream(w http.ResponseWriter, r *http.Request) {
	if s.packManifest == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packManifest(w, r)
}

func (s *Server) packContentStream(w http.ResponseWriter, r *http.Request) {
	if s.packContent == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packContent(w, r)
}

func (s *Server) packKeyStream(w http.ResponseWriter, r *http.Request) {
	if s.packKey == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packKey(w, r)
}

// SetPackTransferHandlers wires the Offline Pack download-lease and attestation
// challenge routes: the mint (POST /api/pack/transfer), the lease read
// (GET|HEAD /api/pack/transfer/<grant>), the attestation challenge nonce issuer
// (POST /api/pack/attestation-challenge), and verified device key registration
// (POST /api/pack/device-key). Like SetPackHandlers, the routes are always
// mounted and answer 503 until wired.
func (s *Server) SetPackTransferHandlers(mint, transfer, attestationChallenge, deviceKey http.HandlerFunc) {
	s.packTransferMint = mint
	s.packTransferGet = transfer
	s.packAttestChallenge = attestationChallenge
	s.packDeviceKey = deviceKey
}

func (s *Server) packTransferMintStream(w http.ResponseWriter, r *http.Request) {
	if s.packTransferMint == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packTransferMint(w, r)
}

func (s *Server) packTransferStream(w http.ResponseWriter, r *http.Request) {
	if s.packTransferGet == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packTransferGet(w, r)
}

func (s *Server) packAttestationChallengeStream(w http.ResponseWriter, r *http.Request) {
	if s.packAttestChallenge == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packAttestChallenge(w, r)
}

func (s *Server) packDeviceKeyStream(w http.ResponseWriter, r *http.Request) {
	if s.packDeviceKey == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packDeviceKey(w, r)
}

func (s *Server) packStatusStream(w http.ResponseWriter, r *http.Request) {
	if s.packStatus == nil {
		writeError(w, r, http.StatusServiceUnavailable, "offline pack unavailable")
		return
	}
	s.packStatus(w, r)
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	tracked, w := trackResponseWriter(w)
	// Attach a per-request correlation ID before anything can refuse the
	// request, so every response header, 5xx log line and access line carries
	// the same token (ADR-0013 §5 ops log correlation).
	reqID := newRequestID()
	w.Header().Set(requestIDHeader, reqID)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	r = r.WithContext(auth.WithRefusalNote(context.WithValue(r.Context(), requestIDKey{}, reqID)))
	// The locale for server-rendered text (CORE-2102): Accept-Language, then
	// the source locale. GraphQL puts the Profile's stored interface language
	// ahead of it once the session is known (CORE-2124).
	r = r.WithContext(l10n.WithLocale(r.Context(), l10n.Negotiate("", r.Header.Get("Accept-Language"))))
	// r is reassigned below; the deferred access line reads its final value,
	// whose Pattern the mux fills in place.
	defer func() {
		status := tracked.statusCode()
		elapsed := time.Since(started)
		s.recordAccess(r, reqID, status, tracked.firstByte(started, elapsed), elapsed)
		s.recordAuthRefusal(r, reqID, status)
	}()
	r = s.resolveProxyRequest(r)
	if requestIsHTTPS(r) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
	var ok bool
	w, r, ok = s.applyBaseURL(w, r)
	if !ok {
		return
	}
	if !backupUploadPathCanonical(r) {
		writeError(w, r, http.StatusNotFound, "route not found")
		return
	}
	if r.Method == http.MethodOptions && apiPath(r.URL.Path) {
		class, ok := s.requestAccessClass(r, strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
		if !ok || class == AccessClassUnclassified {
			writeError(w, r, http.StatusNotFound, "route not found")
			return
		}
		if !applyAccessPolicy(w, r, class) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if class, matched := s.requestAccessClass(r, r.Method); matched {
		if !applyAccessPolicy(w, r, class) {
			return
		}
	}
	ctx := r.Context()
	if !requestIsHTTPS(r) && !requestIsLAN(r) {
		ctx = auth.WithPlainHTTPPublicWarning(ctx)
	}
	r = r.WithContext(ctx)
	s.handler.ServeHTTP(w, r)
}

// Routes returns a copy of the mounted route table.
func (s *Server) Routes() []Route {
	routes := make([]Route, len(s.routes))
	copy(routes, s.routes)
	return routes
}

// Surfaces returns route-level Reveal surfaces derived from the mounted routes.
func (s *Server) Surfaces() []reveal.Surface {
	surfaces := make([]reveal.Surface, 0, len(s.routes))
	for _, route := range s.routes {
		if route.RevealClass == "" {
			continue
		}
		surfaces = append(surfaces, reveal.Surface{
			ID:    route.Method + " " + route.Pattern,
			Class: route.RevealClass,
		})
	}
	return surfaces
}

func (s *Server) handle(method, pattern string, class reveal.SurfaceClass, h http.HandlerFunc) {
	s.routes = append(s.routes, Route{Method: method, Pattern: pattern, RevealClass: class})
	s.accessClasses[method+" "+pattern] = routeAccessClass(method, pattern)
	handler := h
	h = func(w http.ResponseWriter, r *http.Request) {
		if s.applyTestFault(w, r) {
			return
		}
		multipartRequest := pattern == "/v1/backups/media" ||
			pattern == createMediaArtworkRoutePattern ||
			pattern == artworkUploadPattern ||
			pattern == folderArtworkUploadPattern ||
			pattern == profilePictureUploadPattern
		if method == http.MethodPost && class == reveal.ContentJSON && !multipartRequest && !requireJSONContentType(w, r) {
			return
		}
		handler(w, r)
	}
	next := h
	h = func(w http.ResponseWriter, r *http.Request) {
		if compatRouteExempt(method, pattern) {
			next(w, r)
			return
		}
		s.requireCompatDecision(next)(w, r)
	}
	if routeAudited(method, pattern) {
		h = s.auditRoute(auditRouteOperation(method, pattern), h)
	}
	s.mux.HandleFunc(method+" "+pattern, h)
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeError(w, r, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	return true
}

// SetMetricsSources wires the ops observability providers: the
// store's readiness probe and active-session/library-size reads, and the
// resource governor's live transcode count. /health and /metrics are always
// mounted; a nil provider degrades honestly (readiness reports "ready" on
// liveness alone, a gauge whose source is unwired is simply omitted) rather than
// fabricating a number. Following SetEvents, this is a composition-root setter so
// New keeps its existing signature (the conformance harness calls it directly).
func (s *Server) SetMetricsSources(readiness ReadinessProvider, sessions SessionCountProvider, transcode TranscodeCountProvider, library LibrarySizeProvider) {
	s.readiness = readiness
	s.sessions = sessions
	s.transcode = transcode
	s.library = library
}

// SetJobQueueSource wires the oldest-waiting-job age SLI. Like the
// other metrics sources this is a composition-root setter so New keeps its
// signature; a nil source simply omits the queue-age gauge.
func (s *Server) SetJobQueueSource(jobQueue JobQueueAgeProvider) {
	s.jobQueue = jobQueue
}

// SetRelayMetricsSource wires relay carrier failure/cap counters for /metrics.
func (s *Server) SetRelayMetricsSource(relay RelayMetricsProvider) {
	s.relayMetrics = relay
}

func (s *Server) SetBuildMetadata(buildSHA, seedProfile, seedVersion string) {
	if buildSHA = strings.TrimSpace(buildSHA); buildSHA != "" {
		s.buildSHA = buildSHA
	}
	s.seedProfile = strings.TrimSpace(seedProfile)
	s.seedVersion = strings.TrimSpace(seedVersion)
	s.refreshCompatPolicy()
}

// SetCapabilities publishes the advertised capability list and re-resolves the
// client-compat policy against it. It is safe to call while the server runs, so
// an operator flip re-publishes through the same path boot uses.
func (s *Server) SetCapabilities(capabilities []string) {
	s.capsMu.Lock()
	s.capabilities = append([]string{}, capabilities...)
	s.capsMu.Unlock()
	s.refreshCompatPolicy()
}

// advertisedCapabilities returns a copy of the published capability list.
func (s *Server) advertisedCapabilities() []string {
	s.capsMu.RLock()
	defer s.capsMu.RUnlock()
	return append([]string{}, s.capabilities...)
}

// SetSourceOfferURL wires the release-injected, version-specific
// corresponding-source offer into the public /source redirect.
func (s *Server) SetSourceOfferURL(offerURL string) {
	s.capsMu.Lock()
	s.sourceOfferURL = strings.TrimSpace(offerURL)
	s.capsMu.Unlock()
}

// SetPublicMetrics allows /metrics to be scraped from non-loopback clients.
// The default is false: internet-exposed metrics require an explicit operator
// opt-in and should sit behind the hardened reverse-proxy path.
func (s *Server) SetPublicMetrics(public bool) {
	s.publicMetrics = public
}

func (s *Server) SetObservability(observability ObservabilityController) {
	s.observability = observability
}

// serverFeatures names optional server endpoints a client may probe for
// before enabling a control. They are protocol features, not power-tool
// capabilities, so they stay out of the capability registry and compat policy.
// "scan-preview" is the Graph scanPreview/commitScanPreview pair (CORE-1054).
var serverFeatures = []string{"scan-preview"}

// liveReadFeature is the CORE-243 store-normalized live read feature. It is
// never a static entry: healthFeatures adds it per response only when the
// running composition wired the live surface (CORE-4128).
const liveReadFeature = "live-read-v1"

// healthFeatures returns the features this response advertises without
// mutating serverFeatures. live-read-v1 needs the wired live read surface, a
// live HLS handler and FFmpeg on PATH; any missing piece omits it, so a client
// keeps its live surface closed.
func (s *Server) healthFeatures(ffmpegResolves bool) []string {
	features := slices.Clone(serverFeatures)
	if s.liveRead && s.liveTune != nil && ffmpegResolves {
		features = append(features, liveReadFeature)
	}
	return features
}

// health answers liveness and readiness in one document. Liveness
// is implicit: the handler responding at all proves the process is up, so live
// is always true. Readiness reflects store/DB reachability plus migrations
// applied — when the store reports not-ready (or no readiness source is wired and
// we can only attest liveness), ready is false. A not-ready result returns 503 so
// a Docker HEALTHCHECK / uptime probe sheds the instance until the store recovers,
// while a live-but-not-ready process is still distinguishable in the body.
// status follows ready ("ok" or "not_ready"). A not-ready body also carries
// reason, a stable code that never echoes the readiness error (which can name
// databases and paths): "store_not_ready" when the store probe failed and
// "readiness_unwired" when no readiness source is wired. ffmpeg and ffprobe report whether
// each binary resolves on PATH; they are informational and never gate
// readiness, because a server without FFmpeg still serves direct play.
// features lists the optional endpoints this server offers (healthFeatures).
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ready := false
	reason := "readiness_unwired"
	if s.readiness != nil {
		err := s.readiness.Ready(r.Context())
		ready = err == nil
		reason = "store_not_ready"
		// A corrupt database is named apart from a transient not-ready so a
		// probe can tell the operator to restore (CORE-0483). The path and
		// restore command stay in the server log; this probe is public.
		var corrupt *store.DatabaseCorruptedError
		if errors.As(err, &corrupt) {
			reason = "database_corrupt"
		}
	}
	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	summary := "ok"
	if !ready {
		summary = "not_ready"
	}
	lookPath := s.lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	_, ffmpegErr := lookPath("ffmpeg")
	_, ffprobeErr := lookPath("ffprobe")
	body := map[string]any{
		"status":       summary,
		"live":         true,
		"ready":        ready,
		"ffmpeg":       ffmpegErr == nil,
		"ffprobe":      ffprobeErr == nil,
		"buildSHA":     s.buildSHA,
		"seedProfile":  s.seedProfile,
		"seedVersion":  s.seedVersion,
		"capabilities": s.advertisedCapabilities(),
		"features":     s.healthFeatures(ffmpegErr == nil),
		"version":      s.buildIdentity.Version,
		"commit":       s.buildIdentity.Commit,
	}
	if !ready {
		body["reason"] = reason
	}
	// buildDate is omitted, never invented, when the binary carries none.
	if s.buildIdentity.BuildDate != "" {
		body["buildDate"] = s.buildIdentity.BuildDate
	}
	writeJSON(w, status, body)
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if !s.metricsScrapeAllowed(r) {
		// One constant refusal for every failing shape: a host-local client, an
		// off-host one, a relayed one, an absent bearer, and a wrong bearer are
		// all answered identically, so the response carries no signal a caller
		// could probe.
		writeError(w, r, http.StatusForbidden, "metrics require the scrape credential")
		return
	}
	var body strings.Builder
	body.WriteString("beamfall_up 1\n")
	if s.jobStats != nil {
		stats, err := s.jobStats.JobStats(r.Context())
		if err != nil {
			body.WriteString("beamfall_jobs_stats_error 1\n")
		} else {
			queueDepth := int64(0)
			for _, row := range stats {
				_, _ = fmt.Fprintf(&body, "beamfall_jobs{class=%q,status=%q} %d\n", row.Class, row.Status, row.Count)
				s.recordGauge(r.Context(), "beamfall_observability_jobs", int64(row.Count), map[string]string{
					"class":  string(row.Class),
					"status": string(row.Status),
				})
				if row.Status == store.JobStatusQueued || row.Status == store.JobStatusYielded {
					queueDepth += int64(row.Count)
				}
			}
			// ADR-0146 §8 job-queue-depth SLI: total jobs waiting to run, the
			// low-cardinality aggregate operators alert on (derived from the
			// stats already fetched — no extra query).
			_, _ = fmt.Fprintf(&body, "beamfall_jobs_queue_depth %d\n", queueDepth)
			s.recordGauge(r.Context(), "beamfall_observability_job_queue_depth", queueDepth, nil)
		}
	}
	if s.jobQueue != nil {
		if ageMs, ok, err := s.jobQueue.OldestQueuedJobAgeMs(r.Context(), time.Now().UTC()); err != nil {
			body.WriteString("beamfall_jobs_queue_oldest_age_ms_error 1\n")
		} else if ok {
			// ADR-0146 §8 job-queue-age SLI: age of the oldest waiting job, so a
			// stalled queue is visible even when depth alone looks healthy.
			_, _ = fmt.Fprintf(&body, "beamfall_jobs_queue_oldest_age_ms %d\n", ageMs)
			s.recordGauge(r.Context(), "beamfall_observability_job_queue_oldest_age_ms", ageMs, nil)
		}
	}
	if s.sessions != nil {
		if count, err := s.sessions.ActiveSessionCount(r.Context(), time.Now().UTC()); err != nil {
			body.WriteString("beamfall_sessions_active_error 1\n")
		} else {
			_, _ = fmt.Fprintf(&body, "beamfall_sessions_active %d\n", count)
			s.recordGauge(r.Context(), "beamfall_observability_sessions_active", int64(count), nil)
		}
	}
	if s.transcode != nil {
		count := s.transcode.ActiveTranscodes()
		_, _ = fmt.Fprintf(&body, "beamfall_transcode_active %d\n", count)
		s.recordGauge(r.Context(), "beamfall_observability_transcode_sessions_active", int64(count), nil)
	}
	if s.library != nil {
		if total, err := s.library.LibraryMediaTotal(r.Context()); err != nil {
			body.WriteString("beamfall_library_media_total_error 1\n")
		} else {
			_, _ = fmt.Fprintf(&body, "beamfall_library_media_total %d\n", total)
			s.recordGauge(r.Context(), "beamfall_observability_library_media_total", int64(total), nil)
		}
	}
	// Open SSE event streams: in-process, so always reported. A climbing value
	// with no matching client activity points at orphaned streams.
	openStreams := s.eventStreams.openStreams()
	_, _ = fmt.Fprintf(&body, "beamfall_events_streams_open %d\n", openStreams)
	s.recordGauge(r.Context(), "beamfall_observability_events_streams_open", int64(openStreams), nil)
	if s.relayMetrics != nil {
		dialFailures, capRefusals := s.relayMetrics.RelayMetrics()
		_, _ = fmt.Fprintf(&body, "beamfall_relay_backend_dial_failures_total %d\n", dialFailures)
		s.recordGauge(r.Context(), "beamfall_observability_relay_backend_dial_failures", int64(dialFailures), nil) //nolint:gosec // G115: counter fits int64.
		_, _ = fmt.Fprintf(&body, "beamfall_relay_stream_cap_refusals_total %d\n", capRefusals)
		s.recordGauge(r.Context(), "beamfall_observability_relay_stream_cap_refusals", int64(capRefusals), nil) //nolint:gosec // G115: counter fits int64.
	}
	// Request counters: in-process, so always reported. They make the 5xx
	// ratio alert computable from the server's own scrape.
	s.requestMetrics.writePrometheus(&body)
	s.authRefusals.writePrometheus(&body)
	if s.observability != nil {
		body.WriteString(s.observability.PrometheusText(r))
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body.String()))
}

func (s *Server) recordGauge(ctx context.Context, name string, value int64, labels map[string]string) {
	if s.observability != nil {
		_ = s.observability.RecordGauge(ctx, name, value, labels)
	}
}

// requestIsLoopback reports whether the request came from a client on this host
// with nothing in between — the condition the test-fault control gates on. The
// TCP peer address alone cannot answer it: the default bind is 127.0.0.1:2326,
// so a reverse proxy in the documented topology necessarily runs on this same
// host and presents a loopback peer address for traffic it relays from the
// internet. requestRelayedByProxy therefore disqualifies a relayed request on
// signals the remote client cannot set in its own favour — the operator's
// declared known-proxies allowlist, and the forwarding headers a relaying proxy
// adds. A proxy that is neither declared nor adds any forwarding header stays
// indistinguishable from a local client at this layer, so a false positive here
// is possible: this predicate narrows an unauthenticated surface, it does not
// close it. /metrics no longer consults it at all — GCR-012-H requires the
// scrape credential in metrics_credential.go unconditionally, precisely because
// that residual cannot be removed. The test-fault control keeps it because it
// is armed only by an explicit SetTestFaults opt-in that production never
// takes, so its exposure is bounded by the operator's own decision to arm it.
func requestIsLoopback(r *http.Request) bool {
	return !requestFromRelay(r) && !requestRelayedByProxy(r) && loopbackRemote(r.RemoteAddr)
}

func loopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

var graphQLGzipPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	zw          *gzip.Writer
	wroteHeader bool
	skip        bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if code == http.StatusNoContent || code == http.StatusNotModified || g.Header().Get("Content-Encoding") != "" {
		g.skip = true
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.Header().Del("Content-Length")
	g.Header().Set("Content-Encoding", "gzip")
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.skip {
		return g.ResponseWriter.Write(p)
	}
	if g.zw == nil {
		zw := graphQLGzipPool.Get().(*gzip.Writer)
		zw.Reset(g.ResponseWriter)
		g.zw = zw
	}
	return g.zw.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.zw != nil {
		_ = g.zw.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) Close() {
	if g.zw == nil && g.wroteHeader && !g.skip {
		zw := graphQLGzipPool.Get().(*gzip.Writer)
		zw.Reset(g.ResponseWriter)
		g.zw = zw
	}
	if g.zw != nil {
		_ = g.zw.Close()
		g.zw.Reset(io.Discard)
		graphQLGzipPool.Put(g.zw)
		g.zw = nil
	}
}

func (s *Server) graphQL(w http.ResponseWriter, r *http.Request) {
	// Household-only surfaces (Watch Party, CORE-0531) refuse a caller that is
	// not on the home network; the LAN test lives here at the edge, so the
	// graph reads only the marker.
	if !requestIsLAN(r) {
		r = r.WithContext(auth.WithRemoteOrigin(r.Context()))
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if acceptsGzip(r) {
		gzw := &gzipResponseWriter{ResponseWriter: w}
		defer gzw.Close()
		s.graph.ServeHTTP(gzw, r)
		return
	}
	s.graph.ServeHTTP(w, r)
}

type playerCommandedMediaStore interface {
	IsPlayerCommandedMedia(context.Context, store.SessionID, store.MediaID, time.Time) (bool, error)
}

type playerPartyMediaStore interface {
	IsPlayerPartyCurrentMedia(context.Context, store.SessionID, store.MediaID) (bool, error)
}

func (s *Server) rejectMissingPlayerDisplayCapability(w http.ResponseWriter, r *http.Request, scope auth.Scope) bool {
	if !scope.IsPlayerBound() || scope.HasClientCapability(string(capabilities.CapabilityPlayerDisplay)) {
		return false
	}
	if _, hasCtxCaps := auth.ClientCapabilitiesFromContext(r.Context()); !hasCtxCaps && s.compat != nil {
		if allowed, _, record := s.compatAuthorize(r, scope); allowed && record.DecisionID != "" &&
			slices.Contains(record.Contract.RequestedCapabilities, string(capabilities.CapabilityPlayerDisplay)) {
			return false
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":  "update required",
		"reason": "UPDATE_REQUIRED",
	})
	return true
}

func (s *Server) playerCommandedAllowed(ctx context.Context, scope auth.Scope, mediaID store.MediaID) bool {
	if !scope.IsPlayerBound() || scope.WalkUpEnabled {
		return true
	}
	if s.playerCommanded == nil || scope.SessionID == "" || mediaID == "" {
		return false
	}
	ok, err := s.playerCommanded.IsPlayerCommandedMedia(ctx, scope.SessionID, mediaID, time.Now().UTC())
	if err == nil && ok {
		return true
	}
	if partyStore, ok := s.playerCommanded.(playerPartyMediaStore); ok {
		if allowed, perr := partyStore.IsPlayerPartyCurrentMedia(ctx, scope.SessionID, mediaID); perr == nil && allowed {
			return true
		}
	}
	return false
}

func (s *Server) manifestDocument(w http.ResponseWriter, r *http.Request) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	// The manifest is part of the UI surface; a scoped developer key reads the
	// catalog through /v1 only.
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "the navigation manifest is not available to API keys")
		return
	}
	if s.rejectMissingPlayerDisplayCapability(w, r, scope) {
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	zone, err := manifest.LoadHomeTimeZone(r.URL.Query().Get("timeZone"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	document, err := s.manifest.DocumentInZone(r.Context(), scope, zone)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "manifest unavailable", err)
		return
	}
	writeJSON(w, http.StatusOK, ManifestResponse{
		Document:                document,
		SystemSurfaceDisclosure: s.manifestSystemSurfaceDisclosure(r.Context(), scope, document),
	})
}

func (s *Server) playbackInfo(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePlaybackScopeError(w, r, err)
		return
	}
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "playback is not available to API keys")
		return
	}
	if s.rejectMissingPlayerDisplayCapability(w, r, scope) {
		return
	}

	var req playback.InfoRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		if !s.playerCommandedAllowed(r.Context(), scope, store.MediaID(req.MediaID)) {
			writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
			return
		}
		if req.NextMediaID != "" && !s.playerCommandedAllowed(r.Context(), scope, store.MediaID(req.NextMediaID)) {
			req.NextMediaID = ""
		}
	}
	// Proximity comes from the connection, never the body: an off-LAN request
	// is held to the admin's remote bitrate cap (CORE-1717).
	req.RemoteClient = !requestIsLAN(r)
	resp, err := s.playback.Info(r.Context(), scope, req)
	if err != nil {
		writePlaybackError(w, r, "playback info unavailable", err)
		return
	}
	writeJSON(w, http.StatusOK, PlaybackInfoResponse{
		InfoResponse:            resp,
		SystemSurfaceDisclosure: s.mediaSystemSurfaceDisclosure(r.Context(), scope, store.MediaID(req.MediaID)),
	})
}

func (s *Server) playbackPrewarm(w http.ResponseWriter, r *http.Request) {
	if s.media == nil {
		writeError(w, r, http.StatusServiceUnavailable, "playback prewarm unavailable")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePlaybackScopeError(w, r, err)
		return
	}
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "playback prewarm is not available to API keys")
		return
	}
	if s.rejectMissingPlayerDisplayCapability(w, r, scope) {
		return
	}
	s.media.ServePlaybackPrewarm(w, r, scope, !requestIsLAN(r), func(mediaID store.MediaID) bool {
		return !scope.IsPlayerBound() || scope.WalkUpEnabled || s.playerCommandedAllowed(r.Context(), scope, mediaID)
	})
}

// resolvePlayerSpec re-resolves the Player Spec of an item another session is
// playing against the caller's own rendering capabilities (ADR-0246 §4.3).
// It opens no playback session and issues no Stream Token.
func (s *Server) resolvePlayerSpec(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePlaybackScopeError(w, r, err)
		return
	}
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "playback is not available to API keys")
		return
	}
	if s.rejectMissingPlayerDisplayCapability(w, r, scope) {
		return
	}
	var req playback.ResolvePlayerSpecRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if strings.TrimSpace(req.MediaID) == "" {
		writeError(w, r, http.StatusBadRequest, "mediaID is required")
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled && !s.playerCommandedAllowed(r.Context(), scope, store.MediaID(req.MediaID)) {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	resp, err := s.playback.ResolvePlayerSpec(r.Context(), scope, req)
	if err != nil {
		writePlaybackError(w, r, "player spec unavailable", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) previewInfo(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePlaybackScopeError(w, r, err)
		return
	}
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "playback is not available to API keys")
		return
	}
	if s.rejectMissingPlayerDisplayCapability(w, r, scope) {
		return
	}

	var req playback.PreviewInfoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		if !s.playerCommandedAllowed(r.Context(), scope, store.MediaID(req.MediaID)) {
			writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
			return
		}
	}
	resp, err := s.playback.PreviewInfo(r.Context(), scope, req)
	if err != nil {
		writePlaybackError(w, r, "preview info unavailable", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func writePlaybackError(w http.ResponseWriter, r *http.Request, internalMessage string, err error) {
	switch {
	case errors.Is(err, playback.ErrInvalidRequest):
		writeError(w, r, http.StatusBadRequest, err.Error())
	case errors.Is(err, playback.ErrInvalidSelector):
		writeError(w, r, http.StatusBadRequest, "invalid selector")
	case errors.Is(err, playback.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "media unavailable")
	default:
		writeErrorCause(w, r, http.StatusInternalServerError, internalMessage, err)
	}
}

func (s *Server) createBeamOffer(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if s.beam == nil {
		writeError(w, r, http.StatusServiceUnavailable, "beam handoff unavailable")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}

	var req beam.OfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	resp, err := s.beam.CreateOffer(r.Context(), scope, req)
	if err != nil {
		switch {
		case errors.Is(err, beam.ErrInvalidRequest):
			writeError(w, r, http.StatusBadRequest, "invalid beam handoff request")
		case errors.Is(err, beam.ErrMediaUnavailable):
			writeError(w, r, http.StatusNotFound, "media unavailable")
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "beam handoff failed", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) claimBeamOffer(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if s.beam == nil {
		writeError(w, r, http.StatusServiceUnavailable, "beam handoff unavailable")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}

	var req beam.ClaimRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	resp, err := s.beam.ClaimOffer(r.Context(), scope, req)
	if err != nil {
		if errors.Is(err, beam.ErrInvalidToken) {
			writeError(w, r, http.StatusUnauthorized, "invalid handoff token")
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "beam handoff failed", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) createPairingCode(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}

	var req pairing.CodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	resp, err := s.pairing.CreateCode(r.Context(), scope, req)
	if err != nil {
		switch {
		case errors.Is(err, pairing.ErrForbidden):
			writeError(w, r, http.StatusForbidden, "pairing forbidden")
		case errors.Is(err, pairing.ErrInvalidRequest):
			writeError(w, r, http.StatusBadRequest, "invalid pairing request")
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "pairing failed", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) enrollDevice(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	if sentByWebApp(r) {
		writeError(w, r, http.StatusForbidden, "browsers enroll with /api/web/enroll")
		return
	}
	var body enrollDeviceRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	req := body.EnrollRequest
	req.RemoteAddr = r.RemoteAddr
	req.IsLAN = requestIsLAN(r)
	resp, err := s.pairing.Enroll(r.Context(), req)
	if err != nil {
		notePairingRefusal(r, refusalOperationEnroll, err)
		switch {
		case errors.Is(err, pairing.ErrThrottled):
			writeError(w, r, http.StatusTooManyRequests, "pairing attempts throttled")
		case errors.Is(err, pairing.ErrInvalidCode):
			writeError(w, r, http.StatusUnauthorized, "invalid pairing code")
		case errors.Is(err, pairing.ErrInvalidRequest):
			writeError(w, r, http.StatusBadRequest, "invalid enrollment request")
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "enrollment failed", err)
		}
		return
	}
	if body.ClientContract != nil {
		// The device and its session already exist and the pairing code is
		// spent, so a failed mapping must not turn into an error that withholds
		// the device secret. The device stays enrolled without a mapped build,
		// exactly as if its build had not verified.
		if err := s.bindEnrolledBuild(r.Context(), resp, *body.ClientContract); err != nil {
			slog.WarnContext(r.Context(), "enrollment build mapping failed", "device", resp.DeviceID, "surface", body.ClientContract.Surface, "build", body.ClientContract.BuildID, "err", err)
		}
	}
	writeJSON(w, http.StatusCreated, resp)
}

// requestIsHTTPS reports whether the request reached the server over an
// effectively-HTTPS connection. The server terminates TLS directly (ADR-0012 §1
// direct HTTPS via ACME), so r.TLS is set for the direct-TLS path and nil for a
// plain-HTTP LAN listener. The server does not trust X-Forwarded-Proto or any
// forwarded header anywhere, so this deliberately does NOT consult them — a
// reverse-proxy recipe that terminates TLS speaks plain HTTP to this server, and
// inventing a forwarded-header trust model here would be a new (and unguarded)
// trust surface.
func requestIsHTTPS(r *http.Request) bool {
	resolution, ok := ProxyResolutionFromRequest(r)
	return r.TLS != nil || ok && resolution.Trusted && resolution.Scheme == "https"
}

// requestIsLAN reports whether the request originated on the local network: the
// source IP is loopback or RFC1918/ULA/link-local private. This is the
// distinction ADR-0046 §2.1 turns on — only a LAN enrollment captures the
// server's SPKI pin. A relay-fronted remote enrollment arrives over the
// outbound carrier and presents a public source address, so it reads as
// non-LAN and never (re-)pins. This reads r.RemoteAddr post-resolution
// (resolveProxyRequest may have rewritten it from X-Forwarded-For), which is
// the real peer unless a KnownProxies-trusted proxy supplied a single
// unambiguous forwarded address: singleForwardedAddress requires exactly one
// X-Forwarded-For header containing exactly one valid address, so a standard
// appending proxy ($proxy_add_x_forwarded_for) defeats header injection — a
// proxy misconfigured to pass a client's X-Forwarded-For through verbatim is
// the residual trust surface, not a spoof of this check itself. When a declared
// proxy relays a request whose forwarded address does not reduce to exactly one
// value, no client address was resolved at all and the address left on the
// request is the proxy's own; requestForwardedUnresolved makes that read as
// non-LAN rather than letting an ambiguous input inherit the proxy's proximity.
// A request that carries forwarding evidence but was not relayed through a
// declared known proxy is read the same way: r.RemoteAddr is then some
// upstream hop's own address (for example the shipped reverse proxy's private
// container address when the operator never set BEAMFALL_KNOWN_PROXIES), not
// the client's, so it must not stand in for the client's proximity either.
func requestIsLAN(r *http.Request) bool {
	if requestFromRelay(r) || requestForwardedUnresolved(r) {
		return false
	}
	resolution, ok := ProxyResolutionFromRequest(r)
	viaDeclaredProxy := ok && resolution.ViaKnownProxy
	if requestWasForwarded(r) && !viaDeclaredProxy {
		return false
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}
	if zone := strings.LastIndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// setWebCredentialCookie issues a browser credential cookie. The
// Secure flag mirrors the connection's effective scheme: true over direct TLS so
// the cookie is HTTPS-only when exposed remotely, false over plain-HTTP LAN so
// the common first-run/LAN case can actually receive the cookie and log in.
// HttpOnly and SameSite=Strict are unconditional.
func setWebCredentialCookie(w http.ResponseWriter, r *http.Request, name, value string, expires time.Time) {
	path := "/"
	if base := baseURLFromRequest(r); base != nil && base.Path != "" {
		path = base.Path + "/"
	}
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure follows the request scheme so plain-HTTP LAN setups still work
		Name:     name,
		Value:    value,
		Path:     path,
		Expires:  expires,
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	// Marshal before WriteHeader: once the status is committed, an encode
	// failure can no longer be reported cleanly (http.Error after a partial
	// body would append plaintext to truncated JSON and double-write the header).
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
	_, _ = w.Write([]byte("\n"))
}

func logRequestFailure(ctx context.Context, r *http.Request, status int, message string, cause error) {
	attrs := []any{"status", status, "error", message}
	if r != nil {
		// URL.Path never contains the query string so tokens/secrets in ?query
		// params are not logged here. The request ID correlates this log line
		// with the X-Beamfall-Request-Id response header.
		attrs = append(attrs, "method", r.Method, "path", redactTokenPath(r.URL))
		if reqID := requestIDFromContext(ctx); reqID != "" {
			attrs = append(attrs, "requestID", reqID)
		}
	}
	if cause != nil {
		attrs = append(attrs, "cause", cause)
	}
	if clientCanceled(ctx, cause) {
		slog.DebugContext(ctx, "http request ended by client", attrs...)
		return
	}
	slog.ErrorContext(ctx, "http request failed", attrs...)
}

// statusClientClosedRequest is the nginx convention for a request the client
// abandoned before the response: recorded as 4xx, never as a server failure.
const statusClientClosedRequest = 499

// clientCanceled reports whether err is the request's own context ending —
// the client disconnected or aborted (the web UI cancels superseded requests
// on purpose) — rather than a server failure.
func clientCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// writePlaybackScopeError answers a playback request whose credential did not
// resolve to a scope. An enrolled session's access-schedule refusal is a
// distinct 403 carrying the ACCESS_SCHEDULE_ENDED reason in both the
// X-Beamfall-Denial-Reason header and the body's reason field; every other
// failure, a Profile-bound scoped key's schedule refusal included, stays the
// generic 401 "invalid session" (CORE-2950).
func writePlaybackScopeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, auth.ErrProfileMismatch) {
		writeProfileMismatch(w, r)
		return
	}
	if auth.AccessScheduleReasonVisible(err, nil) {
		w.Header().Set(auth.DenialReasonHeader, auth.DenialReasonAccessScheduleEnded)
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error":  "access schedule ended",
			"reason": auth.DenialReasonAccessScheduleEnded,
		})
		return
	}
	writeError(w, r, http.StatusUnauthorized, "invalid session")
}

func writeError(w http.ResponseWriter, r *http.Request, status int, message string) {
	writeErrorCause(w, r, status, message, nil)
}

func writeErrorCause(w http.ResponseWriter, r *http.Request, status int, message string, cause error) {
	if status >= http.StatusInternalServerError {
		ctx := context.Background()
		if r != nil {
			ctx = r.Context()
		}
		if clientCanceled(ctx, cause) {
			status = statusClientClosedRequest
		}
		logRequestFailure(ctx, r, status, message, cause)
	}
	writeJSON(w, status, map[string]string{"error": message})
}

// writeDecodeError reports a JSON-body decode failure: a body that exceeded the
// http.MaxBytesReader cap becomes 413 Request Entity Too Large, an unknown JSON
// field becomes a 400 naming the field, and anything else becomes a generic 400.
func writeDecodeError(w http.ResponseWriter, r *http.Request, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, r, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	if err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			writeError(w, r, http.StatusBadRequest, "unknown JSON field "+field)
			return
		}
	}
	writeError(w, r, http.StatusBadRequest, "invalid JSON body")
}
