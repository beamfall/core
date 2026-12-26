package app

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/genassets"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/migrate"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/qbittorrent"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/skipdetect"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/subtitlesearch"
	"github.com/beamfall/core/internal/webhook"
	sdk "github.com/beamfall/plugin-sdk"
	scrobble "github.com/beamfall/plugin-sdk/scrobble"
)

// Hooks contains compiled plugin-module behavior supplied by the executable
// composition root. Core validates and activates these contributions against
// the post-override plugin registry before use.
type Hooks struct {
	HostEncoder func(ffmpeg.HardwareEncode)
	// HostScanResult is a process-local observer supplied only by the host executable.
	HostScanResult                 func(success bool)
	Parsers                        map[string]scan.FilenameParser
	IdentifyScorers                map[string]IdentifyScorerHook
	MigrationSourceFactories       map[MigrationSourceKey]MigrationSourceFactory
	LocalExtractors                map[string][]scan.LocalExtractor
	HydrationMappers               map[string]HydrationMapper
	EntityPosterRules              []EntityPosterRule
	FolderOwnerRules               []FolderOwnerRule
	EntityBrowseRules              []EntityBrowseRule
	EntityGroupRules               []EntityGroupRule
	EntityEnrichments              []EntityEnrichment
	OfflinePackResolvers           []OfflinePackResolverHook
	OfflinePackAttestationVerifier offlinepack.DeviceKeyAttestationVerifier
	EnrichmentProvider             EnrichmentProviderFactory
	ScrobbleAdapters               []ScrobbleAdapterHook
	FeedSearcher                   *FeedSearcherHook
	PrePlayPolicy                  *PrePlayPolicyHook
	SubtitleProviders              []SubtitleProviderHook
	LyricsProviders                []LyricsProviderHook
	WebhookFormatters              []WebhookFormatterHook
	PushBackends                   []PushBackendHook
	SkipDetectors                  []SkipDetectorHook
	ImageAnalyzers                 []ImageAnalyzerHook
	SonicAnalyzers                 []SonicAnalyzerHook
	PostScanHooks                  []PostScanHook
	DownloadSources                []DownloadSourceHook
	EmbeddingProviders             []EmbeddingProviderHook
	// LiveSourceProviders build a live Library's guide provider, keyed by
	// plugin ID (ADR-0244 D2). One is used only while its plugin is active and
	// its Bundle declares the live-source feature.
	LiveSourceProviders map[string]LiveSourceProviderFactory
	// LiveSourceProviderBuilders are executable-owned constructors for an
	// optional live-source module. Core supplies opaque secret configuration
	// and its existing SSRF-gated document fetcher; only the builder interprets
	// plugin-domain fields. App Store builds compile no such builder.
	LiveSourceProviderBuilders map[string]LiveSourceProviderBuilder
	// LibrarySetupHooks are compiled plugin values keyed by plugin ID. Core
	// finds an optional sdk.LibrarySetupValidator and sdk.LibrarySetupApplier
	// on each by type assertion (ADR-0248 D3). One is used only while its
	// plugin is active.
	LibrarySetupHooks map[string]any
}

// SubtitleProviderHook contributes an online subtitle search provider.
type SubtitleProviderHook struct {
	PluginID     string
	Registration subtitlesearch.ProviderRegistration
}

// LyricsProviderHook contributes a lyrics resolver evaluated ahead of built-in readers.
type LyricsProviderHook struct {
	PluginID string
	Provider lyrics.Provider
}

// WebhookFormatterHook contributes a custom outbound webhook formatter.
type WebhookFormatterHook struct {
	PluginID  string
	Formatter webhook.Formatter
}

// PushBackendHook contributes a custom push-notification transport backend.
type PushBackendHook struct {
	PluginID string
	Platform push.PushPlatform
	New      func(secrets SecretSource, logger *slog.Logger) (push.Backend, error)
}

// SkipDetectorHook contributes a custom segment detector to skip detection.
type SkipDetectorHook struct {
	PluginID string
	Detector skipdetect.SegmentDetector
}

// ImageAnalyzerHook contributes a pluggable still-image analyzer for image enrichment.
type ImageAnalyzerHook struct {
	PluginID string
	New      func(cfg config.Config, logger *slog.Logger) (genassets.ImageAnalyzer, error)
}

// SonicAnalyzerHook contributes a pluggable audio sonic feature analyzer.
type SonicAnalyzerHook struct {
	PluginID string
	New      func(cfg config.Config, logger *slog.Logger) (genassets.SonicAnalyzer, error)
}

// PostScanHook runs best-effort after a successful library scan job completes.
type PostScanHook struct {
	PluginID string
	Run      func(ctx context.Context, st *store.Store, job store.Job, logger *slog.Logger) error
}

// DownloadSourceHook contributes a completed-download source for ingest fallback.
type DownloadSourceHook struct {
	PluginID string
	Name     string
	New      func(ctx context.Context, cfg config.Config, secrets SecretSource, logger *slog.Logger) (qbittorrent.Source, []string, error)
}

// EmbeddingProviderHook contributes a semantic embedding provider candidate.
type EmbeddingProviderHook struct {
	PluginID string
	New      EnrichmentProviderFactory
}

// LiveSourceProviderFactory returns the live source provider for one Library
// bound to the hook's plugin.
type LiveSourceProviderFactory func(libraryID store.LibraryID) (plugin.LiveSourceProvider, error)

// LiveSourceDocumentFetcher is the bounded public-egress document seam shared
// with scrapers. Every redirect and resolved address stays under its SSRF gate.
type LiveSourceDocumentFetcher interface {
	FetchDocumentLimited(context.Context, string, map[string]string, int64, func() error) ([]byte, *url.URL, error)
}

// LiveSourceProviderBuilder interprets one plugin's opaque secret config.
// Implementations live at the executable composition root, never in Core.
type LiveSourceProviderBuilder func(config []byte, fetcher LiveSourceDocumentFetcher) (plugin.LiveSourceProvider, error)

type IdentifyScorerHook struct {
	Scorer    identify.MatchScorer
	Threshold float64
	// CandidateIDSchemes maps a scraper ID to the external ID scheme its
	// candidate IDs belong to. An ID in that scheme recorded on the Media,
	// such as one embedded in the file's tags, then decides the auto-applied
	// candidate (CORE-3027).
	CandidateIDSchemes map[string]string
	// CandidateScorers, when set, picks the scorer for each search candidate
	// (CORE-0362: the Film & TV scorer given the series' absolute order).
	CandidateScorers identify.CandidateScorerSource
	// ProviderIDs, when set, lists the provider IDs the plugin can read for a
	// file beyond the ones its parser carried, most trusted first, such as
	// those in embedded tags or a sidecar beside it (CORE-5110). path is the
	// Media's primary file. It runs once per identification, so a sidecar is
	// read when it is needed and not for every scanned file.
	ProviderIDs func(path string, parsed identify.ParsedMedia) []identify.ProviderIDHints
}

// NewProviderIDSource adapts the hooks' ProviderIDs functions to
// identify.ProviderIDSource, reading each Media's primary file path from st.
func NewProviderIDSource(st *store.Store, hooks map[string]IdentifyScorerHook) identify.ProviderIDSource {
	return hookProviderIDs{store: st, hooks: hooks}
}

type hookProviderIDs struct {
	store *store.Store
	hooks map[string]IdentifyScorerHook
}

func (p hookProviderIDs) MediaProviderIDs(ctx context.Context, mediaID store.MediaID, pluginID string, parsed identify.ParsedMedia) ([]identify.ProviderIDHints, error) {
	hook := p.hooks[pluginID].ProviderIDs
	if hook == nil {
		return nil, nil
	}
	file, err := p.store.PrimaryMediaFile(ctx, mediaID, metadataLibraryFilter)
	if err != nil {
		return nil, err
	}
	return hook(file.Path, parsed), nil
}

type MigrationSourceKey struct {
	PluginID   string
	ImporterID string
}

type MigrationSourceFactory func(categories []string, sourcePath string) migrate.Source

type OfflinePackResolverHook struct {
	PluginID string
	Kind     string
	New      func(*store.Store) offlinepack.TargetResolver
}

type EnrichmentProvider interface {
	Available() bool
	Kind() store.EmbeddingKind
	EmbedQuery(context.Context, string) ([]float32, error)
	EmbedDocument(context.Context, string) ([]float32, error)
}

type EnrichmentProviderFactory func(enabled bool) EnrichmentProvider

type ScrobbleAdapterHook struct {
	PluginID string
	Service  scrobble.Service
	Factory  scrobble.AdapterFactory
	// SetupRefs names the operator app credentials the adapter reads from its
	// plugin's server setup credentials, as the plugin declares them
	// (unscoped): ClientIDRef, or APIKeyRef with APISecretRef. Only these ref
	// fields are read. When scrobble-adapters.json does not list Service and
	// every named ref is saved, the adapter activates from the store
	// (CORE-4278). Empty means the adapter has no operator app credential.
	SetupRefs scrobble.AdapterConfig
}

type SecretSource interface {
	Secret(ref string) (string, error)
}

// FeedSearcherOptions carries operator opt-ins into the searcher hook.
type FeedSearcherOptions struct {
	// AppleChart enables the Apple top-shows chart as a trending source.
	AppleChart bool
}

type FeedSearcherHook struct {
	PluginID          string
	RequiredScraperID string
	New               func(engine *scrape.Engine, secrets SecretSource, budgetFile string, opts FeedSearcherOptions) graph.FeedSearcher
}

// PrePlayPolicyHook contributes the graph.PrePlayPolicy behind prePlayQueue
// (CORE-1701). It is used only while PluginID's bundle is active.
type PrePlayPolicyHook struct {
	PluginID string
	New      func(*store.Store) graph.PrePlayPolicy
}

// HydrationPlan is a shape-neutral write intent supplied by a compiled plugin
// contribution. Core validates every field and relation against the active
// bundle before executing it.
type HydrationPlan struct {
	MediaFields  []store.MediaField
	Relations    []HydrationRelation
	ExternalIDs  []HydrationExternalID
	MarkComplete bool
}

// HydrationLocal is one parse of a Media's local sidecar: the built-in title,
// sort title, summary and year (empty or zero leaves one as it is), declared
// Media fields, and Media-target relations, all applied at the locked local
// tier (store.MutationSourceLocal) in one transaction. OwnedRelations names
// the relations the sidecar format owns: the Media's local rows of each are
// replaced by Relations, so an owned relation with no rows is emptied, while
// rows an operator or another writer owns stay. Signature identifies the
// bytes that were parsed. Unreadable reports a sidecar that exists but could
// not be read or parsed: nothing is written or released and the next scan
// retries.
type HydrationLocal struct {
	Title          string
	SortTitle      string
	Summary        string
	Year           int
	MediaFields    []store.MediaField
	Relations      []HydrationRelation
	OwnedRelations []store.WrittenRelation
	Signature      string
	Unreadable     bool
}

// HydrationSidecarMapper is implemented by a HydrationMapper that also reads
// local sidecars kept beside the media. SidecarSignature identifies the
// sidecar of a media path: "" only when there is none, and an error when the
// lookup failed, which the seam treats as an unreadable sidecar, never a
// removed one. The seam records the selected media path with the signature of
// each applied parse in the declared text Media field SidecarSignatureField,
// so a scan re-reads an unchanged file whose sidecar changed. MapSidecar
// parses the sidecar of a path, nil when there is none; a readable sidecar
// with no values is a signed, empty parse that still states its owned
// relations. When the sidecar is gone, the Media's local values are released
// to the scan tier and its local relation rows to an unowned writer: kept,
// but unlocked.
type HydrationSidecarMapper interface {
	SidecarSignatureField() string
	SidecarSignature(path string) (string, error)
	MapSidecar(path string) *HydrationLocal
}

func (h HydrationPlan) Empty() bool {
	if h.MarkComplete {
		return false
	}
	if len(h.MediaFields) != 0 {
		return false
	}
	if len(h.Relations) != 0 {
		return false
	}
	return len(h.ExternalIDs) == 0
}

type HydrationEntity struct {
	Kind  string
	Title string
	// Scope makes Title unique only within it: the same Kind and Title under
	// two scopes are two Entities. Empty keeps the title-only identity. A
	// mapper that sets it must declare the kind through HydrationScopeMapper.
	Scope  string
	Fields []store.EntityField
}

// HydrationEntityScope declares that Entities of Kind are scoped, and that the
// entity→entity Relation from them records the scope: its target is the
// unscoped Entity whose title is HydrationEntity.Scope. The adapter reads that
// relation to keep using a title-only Entity written before the kind was
// scoped instead of creating a twin.
type HydrationEntityScope struct {
	Kind     string
	Relation string
}

// HydrationScopeMapper is implemented by a HydrationMapper whose plans carry
// scoped Entities.
type HydrationScopeMapper interface {
	EntityScopes() []HydrationEntityScope
}

// HydrationTitleFoldMapper is implemented by a HydrationMapper whose Entity
// titles come from file names, where one title can be spelled in different
// case or punctuation. For each listed kind, a Media hydrated again that moves
// from one Entity of the kind to another whose title folds equal
// (store.FoldEntityTitle) merges the old Entity into the new one, with its
// item state, through the recoverable entity merge. Listed kinds that are not
// scoped also get a one-time startup repair that reopens the Media of
// fold-equal Entities, so a library hydrated before the mapper settled one
// spelling is merged by the next scan.
type HydrationTitleFoldMapper interface {
	TitleFoldKinds() []string
}

// HydrationMediaFieldsMapper is implemented by a HydrationMapper that names
// every Media field its HydrationPlan may carry; a plan with any other Media
// field is rejected. The scan then knows which older scan-tier values the
// hydrator cannot have written, so the filename parser may reconcile them
// (CORE-2554). A mapper without it may write any declared Media field.
type HydrationMediaFieldsMapper interface {
	HydratedMediaFields() []string
}

// HydrationTag is an independent text field on Media, supplied by compiled
// plugin glue. Read selects and normalizes the tag from container metadata.
type HydrationTag struct {
	Field string
	Keys  []string
	Read  func(map[string]string) string
}

// HydrationTagMapper opts into a field that can be backfilled independently
// of the mapper's Entity and relation plan.
type HydrationTagMapper interface {
	HydrationTag() HydrationTag
}

// HydrationRelation targets the current Media when ToEntity is nil.
type HydrationRelation struct {
	From             HydrationEntity
	Name             string
	RequiresRelation string
	ToEntity         *HydrationEntity
	Attributes       map[string]string
	Cardinality      string
	SortOrder        *int
}

type HydrationExternalID struct {
	Scheme string
	Value  string
}

type HydrationMapper interface {
	MapHydration(tags map[string]string, path string) HydrationPlan
	MarkerField() string
	// ExternalIDSchemes is the immutable composition-time allowlist for
	// HydrationPlan.ExternalIDs. Core snapshots it when activating the mapper.
	ExternalIDSchemes() []string
}

func resolveHooks(values []Hooks) (Hooks, error) {
	if len(values) > 1 {
		return Hooks{}, errors.New("app.New accepts at most one Hooks value")
	}
	if len(values) == 0 {
		return Hooks{}, nil
	}
	return values[0], nil
}

func activeFeedSearcher(registry *plugin.Registry, hook *FeedSearcherHook, engine *scrape.Engine, secrets SecretSource, budgetFile string, opts FeedSearcherOptions) graph.FeedSearcher {
	if hook == nil || hook.New == nil {
		return nil
	}
	bundle, ok := activeBundle(registry, hook.PluginID)
	if !ok || !declaresScraper(bundle, hook.RequiredScraperID) {
		return nil
	}
	// The hook reads and writes its refs scoped to its plugin, the entries the
	// graph's setup and scraper credential paths use (CORE-4277).
	return hook.New(engine, pluginSecrets{pluginID: plugin.ID(hook.PluginID), source: secrets}, budgetFile, opts)
}

func activePrePlayPolicy(registry *plugin.Registry, hook *PrePlayPolicyHook, st *store.Store) graph.PrePlayPolicy {
	if hook == nil || hook.New == nil || st == nil {
		return nil
	}
	if _, ok := activeBundle(registry, hook.PluginID); !ok {
		return nil
	}
	return hook.New(st)
}

func declaresScraper(bundle plugin.Bundle, scraperID string) bool {
	for _, scraper := range bundle.Scrapers {
		if scraper.ID == scraperID {
			return true
		}
	}
	return false
}

func registerOfflinePackResolvers(service *offlinepack.Service, st *store.Store, registry *plugin.Registry, hooks []OfflinePackResolverHook) {
	if service == nil || st == nil {
		return
	}
	seen := map[string]bool{}
	for _, hook := range hooks {
		if hook.Kind == "" || hook.New == nil || seen[hook.Kind] {
			continue
		}
		if _, ok := activeBundle(registry, hook.PluginID); !ok {
			continue
		}
		resolver := hook.New(st)
		if resolver == nil {
			continue
		}
		service.RegisterResolver(hook.Kind, resolver)
		seen[hook.Kind] = true
	}
}

func hookPluginActive(registry *plugin.Registry, pluginID string) bool {
	if strings.TrimSpace(pluginID) == "" {
		return true
	}
	_, ok := activeBundle(registry, pluginID)
	return ok
}

func activeSubtitleProviders(registry *plugin.Registry, hooks []SubtitleProviderHook) []subtitlesearch.ProviderRegistration {
	var out []subtitlesearch.ProviderRegistration
	for _, hook := range hooks {
		if !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook.Registration)
	}
	return out
}

func activeLibrarySetupHooks(registry *plugin.Registry, hooks map[string]any) map[string]any {
	out := map[string]any{}
	for pluginID, hook := range hooks {
		_, validates := hook.(sdk.LibrarySetupValidator)
		_, applies := hook.(sdk.LibrarySetupApplier)
		if (!validates && !applies) || !hookPluginActive(registry, pluginID) {
			continue
		}
		out[pluginID] = hook
	}
	return out
}

func activeLyricsProviders(registry *plugin.Registry, hooks []LyricsProviderHook) []lyrics.Provider {
	var out []lyrics.Provider
	for _, hook := range hooks {
		if hook.Provider == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook.Provider)
	}
	return out
}

func activeWebhookFormatters(registry *plugin.Registry, hooks []WebhookFormatterHook) []webhook.Formatter {
	var out []webhook.Formatter
	for _, hook := range hooks {
		if hook.Formatter == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook.Formatter)
	}
	return out
}

func activePushBackends(registry *plugin.Registry, hooks []PushBackendHook) []PushBackendHook {
	var out []PushBackendHook
	for _, hook := range hooks {
		if hook.Platform == "" || hook.New == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook)
	}
	return out
}

func activeSkipDetectors(registry *plugin.Registry, hooks []SkipDetectorHook) []skipdetect.SegmentDetector {
	var out []skipdetect.SegmentDetector
	for _, hook := range hooks {
		if hook.Detector == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook.Detector)
	}
	return out
}

func activeImageAnalyzer(registry *plugin.Registry, hooks []ImageAnalyzerHook, cfg config.Config, logger *slog.Logger) genassets.ImageAnalyzer {
	for _, hook := range hooks {
		if hook.New == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		analyzer, err := hook.New(cfg, logger)
		if err != nil {
			if logger != nil {
				logger.Warn("custom image analyzer initialization failed", "plugin", hook.PluginID, "error", err)
			}
			continue
		}
		if analyzer != nil {
			return analyzer
		}
	}
	return nil
}

func activeSonicAnalyzer(registry *plugin.Registry, hooks []SonicAnalyzerHook, cfg config.Config, logger *slog.Logger) genassets.SonicAnalyzer {
	for _, hook := range hooks {
		if hook.New == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		analyzer, err := hook.New(cfg, logger)
		if err != nil {
			if logger != nil {
				logger.Warn("custom sonic analyzer initialization failed", "plugin", hook.PluginID, "error", err)
			}
			continue
		}
		if analyzer != nil {
			return analyzer
		}
	}
	return nil
}

func activeDownloadSources(registry *plugin.Registry, hooks []DownloadSourceHook) []DownloadSourceHook {
	var out []DownloadSourceHook
	for _, hook := range hooks {
		if hook.New == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		out = append(out, hook)
	}
	return out
}

func activeEmbeddingProvider(registry *plugin.Registry, hooks []EmbeddingProviderHook, enabled bool) EnrichmentProvider {
	var fallback EnrichmentProvider
	for _, hook := range hooks {
		if hook.New == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		candidate := hook.New(enabled)
		if candidate == nil {
			continue
		}
		if candidate.Available() {
			return candidate
		}
		if fallback == nil {
			fallback = candidate
		}
	}
	return fallback
}

func runPostScanHooks(ctx context.Context, st *store.Store, registry *plugin.Registry, hooks []PostScanHook, job store.Job, logger *slog.Logger) {
	for _, hook := range hooks {
		if hook.Run == nil || !hookPluginActive(registry, hook.PluginID) {
			continue
		}
		if err := hook.Run(ctx, st, job, logger); err != nil && logger != nil {
			logger.Warn("post-scan hook failed", "plugin", hook.PluginID, "error", err)
		}
	}
}
