package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/migrate"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	archive "github.com/beamfall/plugin-archive"
	tagFolderPlugin "github.com/beamfall/plugin-audiobook"
	enrichment "github.com/beamfall/plugin-enrichment"
	filmtv "github.com/beamfall/plugin-filmtv"
	karaoke "github.com/beamfall/plugin-karaoke"
	music "github.com/beamfall/plugin-music"
	photos "github.com/beamfall/plugin-photos"
	feeds "github.com/beamfall/plugin-podcasts"
	sdk "github.com/beamfall/plugin-sdk"
	scrobble "github.com/beamfall/plugin-sdk/scrobble"
)

// Server setup credential refs the scrobble adapters read their operator app
// credentials from (CORE-4278). The filmtv and music plugins declare their
// optional server setup credential fields under these names. They are store
// names, not credentials.
const (
	traktClientIDRef   = "trakt-client-id"   // #nosec G101 -- secret-store ref name, not a credential.
	lastFMAPIKeyRef    = "lastfm-api-key"    // #nosec G101 -- secret-store ref name, not a credential.
	lastFMAPISecretRef = "lastfm-api-secret" // #nosec G101 -- secret-store ref name, not a credential.
)

func firstPartyHooksForBundles(bundles []plugin.Bundle) app.Hooks {
	active := map[string]bool{}
	for _, bundle := range bundles {
		active[string(bundle.ID)] = true
	}
	hooks := app.Hooks{
		Parsers:                  map[string]scanpkg.FilenameParser{},
		IdentifyScorers:          map[string]app.IdentifyScorerHook{},
		MigrationSourceFactories: map[app.MigrationSourceKey]app.MigrationSourceFactory{},
		LocalExtractors:          map[string][]scanpkg.LocalExtractor{},
		HydrationMappers:         map[string]app.HydrationMapper{},
		EnrichmentProvider: func(enabled bool) app.EnrichmentProvider {
			return enrichmentProvider{Provider: enrichment.New(enabled)}
		},
	}
	if active[filmtv.PluginID] {
		hooks.Parsers[filmtv.PluginID] = filmtv.New()
		hooks.HydrationMappers[filmtv.PluginID] = newFilmTVHydrationMapper()
		creditIdentity := scrape.CreditIdentity{
			Namespace: "tmdb:person", Kind: "person", IDPath: "id",
			Paths: []string{"credits.cast", "credits.crew"},
		}
		itemCreditIdentity := creditIdentity
		itemCreditIdentity.ItemLookupTemplate = "/tv/{id}/season/{sequence}/episode/{index}/credits"
		itemCreditIdentity.ItemPaths = map[string][]string{
			"credits.cast": {"cast", "guest_stars"},
			"credits.crew": {"crew"},
		}
		hooks.IdentifyScorers[filmtv.PluginID] = app.IdentifyScorerHook{
			CreditIdentities: map[string]scrape.CreditIdentity{
				"tmdb-movie": creditIdentity,
				"tmdb-tv":    itemCreditIdentity,
			},
			Scorer: filmtv.NewScorer(), Threshold: filmtv.AutoApplyThreshold,
			CandidateScorers: newFilmTVEpisodeOrder(),
			// A sidecar NFO's uniqueid in a scraper's own ID scheme picks the
			// candidate carrying it (CORE-0395).
			CandidateIDSchemes: map[string]string{
				"tmdb-movie":  filmtv.SchemeTMDB,
				"tmdb-tv":     filmtv.SchemeTMDB,
				"tvdb-series": filmtv.SchemeTVDB,
			},
		}
		hooks.EntityBrowseRules = append(hooks.EntityBrowseRules, filmTVCreditBrowseRule())
		addFilmTVMigrationSources(&hooks)
		addFilmTVPackResolvers(&hooks)
		hooks.ScrobbleAdapters = append(hooks.ScrobbleAdapters, app.ScrobbleAdapterHook{
			PluginID:  filmtv.PluginID,
			Service:   filmtv.ScrobbleServiceTrakt,
			Factory:   filmtv.TraktScrobbleFactory,
			SetupRefs: scrobble.AdapterConfig{ClientIDRef: traktClientIDRef},
		})
		hooks.PrePlayPolicy = filmtvPrePlayHook()
	}
	if active[tagFolderPlugin.PluginID] {
		hooks.Parsers[tagFolderPlugin.PluginID] = audiobookScanParser{tagFolderPlugin.New()}
		hooks.HydrationMappers[tagFolderPlugin.PluginID] = relationHydrationMapper{}
		hooks.EntityBrowseRules = append(hooks.EntityBrowseRules, bookAuthorBrowseRule())
		hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: tagFolderPlugin.PluginID, ImporterID: tagFolderPlugin.ImporterID}] = func(_ []string, path string) migrate.Source {
			return tagFolderPlugin.NewImportSource(path)
		}
		addBookPackResolvers(&hooks)
	}
	if active[archive.PluginID] {
		hooks.Parsers[archive.PluginID] = archive.New()
	}
	if active[karaoke.PluginID] {
		hooks.Parsers[karaoke.PluginID] = karaoke.New()
		hooks.LyricsProviders = append(hooks.LyricsProviders, app.LyricsProviderHook{
			PluginID: karaoke.PluginID,
			Provider: karaokeLyricsProvider{parser: karaoke.New()},
		})
	}
	if active[photos.PluginID] {
		hooks.LocalExtractors[photos.PluginID] = []scanpkg.LocalExtractor{photosLocalExtractor{inner: photos.New()}}
		hooks.HydrationMappers[photos.PluginID] = photosHydrationMapper{}
		hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: photos.PluginID, ImporterID: photos.ImmichImporterID}] = func(_ []string, path string) migrate.Source {
			return photos.NewImmichSource(path)
		}
	}
	if active[music.PluginID] {
		addMusicHooks(&hooks)
	}
	if active[feeds.PluginID] {
		hooks.Parsers[feeds.PluginID] = podcastScanParser{feeds.NewParser()}
		hooks.HydrationMappers[feeds.PluginID] = podcastHydrationMapper{}
		addPodcastHooks(&hooks)
	}
	return hooks
}

func addFilmTVMigrationSources(hooks *app.Hooks) {
	add := func(importerID string, factory app.MigrationSourceFactory) {
		hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: filmtv.PluginID, ImporterID: importerID}] = factory
	}
	add("plex", func(_ []string, path string) migrate.Source { return filmtv.NewPlexSource(path) })
	add("emby", func(_ []string, path string) migrate.Source { return filmtv.NewEmbySource(path) })
	add("jellyfin", func(_ []string, path string) migrate.Source { return filmtv.NewJellyfinSource(path) })
	add("nfo", func(categories []string, path string) migrate.Source {
		return filmtv.NewNFOSourceForCategories(path, categories)
	})
	add(filmtv.TraktImporterID, func(_ []string, path string) migrate.Source { return filmtv.NewTraktSource(path) })
}

func addMusicHooks(hooks *app.Hooks) {
	// The parser treats an embedded TITLE tag as authoritative and falls back
	// to the filename for tag-poor rips; without it a scanned track keeps its
	// filename stem ("01 - Opening Light") as its title.
	hooks.Parsers[music.PluginID] = musicScanParser{music.NewParser()}
	hooks.HydrationMappers[music.PluginID] = musicHydrationMapper{}
	// Music candidates rank by the plugin's own scorer and auto-apply cut;
	// without it they fell to the default scorer (CORE-1206).
	// An embedded MusicBrainz recording ID decides which recording applies:
	// the musicbrainz scraper's candidate IDs are recording MBIDs (CORE-3027).
	hooks.IdentifyScorers[music.PluginID] = app.IdentifyScorerHook{
		Scorer:             music.NewScorer(),
		Threshold:          music.AutoApplyThreshold,
		CandidateIDSchemes: map[string]string{"musicbrainz": music.SchemeMusicBrainzRecording},
	}
	// With no provider artwork an album shows the cover of its first track
	// that has one, and an artist the cover of one of its albums, else of a
	// track it appears on. Albums come first so artists see this sweep's covers.
	hooks.EntityPosterRules = append(hooks.EntityPosterRules,
		app.EntityPosterRule{PluginID: music.PluginID, Kind: "album", Sources: []app.EntityPosterSource{{Relation: "album-track"}}},
		app.EntityPosterRule{PluginID: music.PluginID, Kind: "artist", Sources: []app.EntityPosterSource{
			{Relation: "album-artist", FromKind: "album"},
			{Relation: "appears-on"},
		}},
	)
	// In an Artist/Album/tracks layout the artist folder's artist.jpg (or
	// folder.jpg, poster.jpg, fanart.jpg) is the album artist's own artwork,
	// ahead of the album-cover fallback above (CORE-4264).
	hooks.FolderOwnerRules = append(hooks.FolderOwnerRules,
		app.FolderOwnerRule{PluginID: music.PluginID, ContainerKind: "album", Relation: "album-artist"},
	)
	hooks.EntityGroupRules = append(hooks.EntityGroupRules, musicReleaseTypeGroupRule())
	hooks.EntityBrowseRules = append(hooks.EntityBrowseRules, app.EntityBrowseRule{
		PluginID: music.PluginID, Kind: "artist", Sources: []app.EntityBrowseSource{
			{Relation: "album-artist", FromKind: "album"},
			{Relation: "appears-on", ExcludeMediaRelation: "album-track"},
		},
	})
	if spec, ok := music.AlbumGenreScraper(); ok {
		hooks.EntityEnrichments = append(hooks.EntityEnrichments, musicAlbumGenreEnrichment(spec))
	}
	hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: music.PluginID, ImporterID: music.LastfmImporterID}] = func(_ []string, path string) migrate.Source { return music.NewLastfmSource(path) }
	hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: music.PluginID, ImporterID: music.ListenBrainzImporterID}] = func(_ []string, path string) migrate.Source { return music.NewListenBrainzSource(path) }
	hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: music.PluginID, ImporterID: music.NavidromeImporterID}] = func(categories []string, path string) migrate.Source {
		return music.NewNavidromeSourceForCategories(path, categories)
	}
	hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: music.PluginID, ImporterID: music.LocalM3UImporterID}] = func(_ []string, path string) migrate.Source { return music.NewLocalM3USource(path) }
	hooks.ScrobbleAdapters = append(hooks.ScrobbleAdapters,
		app.ScrobbleAdapterHook{
			PluginID:  music.PluginID,
			Service:   music.ServiceLastFM,
			Factory:   music.LastFMScrobbleFactory,
			SetupRefs: scrobble.AdapterConfig{APIKeyRef: lastFMAPIKeyRef, APISecretRef: lastFMAPISecretRef},
		},
		app.ScrobbleAdapterHook{PluginID: music.PluginID, Service: music.ServiceListenBrainz, Factory: music.ListenBrainzScrobbleFactory},
	)
	for kind, resolver := range music.PackResolvers(nil) {
		kind, resolver := kind, resolver
		hooks.OfflinePackResolvers = append(hooks.OfflinePackResolvers, app.OfflinePackResolverHook{
			PluginID: music.PluginID,
			Kind:     kind,
			New: func(st *store.Store) offlinepack.TargetResolver {
				return musicPackResolver{store: st, inner: resolver}
			},
		})
	}
}

// Search and browse skip credit entities left without links after refresh.
func filmTVCreditBrowseRule() app.EntityBrowseRule {
	rule := app.EntityBrowseRule{PluginID: filmtv.PluginID, Kind: "person"}
	for _, kind := range filmtv.Bundle().EntityKinds {
		for _, relation := range kind.Relations {
			if kind.Name == rule.Kind && relation.ToKind == sdk.MediaKindName {
				rule.Sources = append(rule.Sources, app.EntityBrowseSource{Relation: relation.Name})
			}
			if relation.ToKind == rule.Kind {
				rule.Sources = append(rule.Sources, app.EntityBrowseSource{Relation: relation.Name, FromKind: kind.Name})
			}
		}
	}
	return rule
}

// musicAlbumGenreEnrichment looks each album's release group up on
// MusicBrainz and classifies its tracks under the voted genres (CORE-2884),
// so albums whose files carry no usable genre tag still reach Categories.
func musicAlbumGenreEnrichment(spec plugin.ScraperSpec) app.EntityEnrichment {
	return app.EntityEnrichment{
		PluginID:        music.PluginID,
		Key:             "album-genres",
		Kind:            "album",
		MediaRelation:   "album-track",
		ContextRelation: "album-artist",
		TargetKind:      "genre",
		Relation:        music.AlbumGenreRelation,
		Spec:            spec,
		Query: func(s app.EnrichmentSubject) string {
			return music.AlbumGenreQuery(s.Title, s.Fields["musicbrainz-release-id"], s.Context)
		},
		Pick: func(s app.EnrichmentSubject, results []scrape.Result) (string, bool) {
			candidates := make([]music.AlbumCandidate, 0, len(results))
			for _, r := range results {
				candidates = append(candidates, music.AlbumCandidate{ID: r.ID, Title: resultText(r.Fields["title"]), Artist: resultText(r.Fields["artist"])})
			}
			return music.PickAlbumCandidate(s.Title, s.Fields["musicbrainz-release-id"], s.Context, candidates)
		},
		Names: func(r scrape.Result) []string {
			entities := make([]music.AlbumGenreEntity, 0, len(r.Entities))
			for _, e := range r.Entities {
				entities = append(entities, music.AlbumGenreEntity{Relation: e.Relation, Name: e.Name, Count: e.Fields["count"]})
			}
			return music.SelectAlbumGenres(music.AlbumGenreVotes(entities))
		},
	}
}

// resultText reads a scraped field as text; absent or non-text values are "".
func resultText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func addPodcastHooks(hooks *app.Hooks) {
	pluginID := string(feeds.Bundle().ID)
	add := func(importerID string, factory app.MigrationSourceFactory) {
		hooks.MigrationSourceFactories[app.MigrationSourceKey{PluginID: pluginID, ImporterID: importerID}] = factory
	}
	add(feeds.OPMLImporterID, func(_ []string, path string) migrate.Source { return feeds.NewOPMLSource(path) })
	add(feeds.OvercastImporterID, func(categories []string, path string) migrate.Source {
		return feeds.NewOvercastSource(path, categories)
	})
	add(feeds.AntennaPodImporterID, func(categories []string, path string) migrate.Source {
		return feeds.NewAntennaPodSource(path, categories)
	})
	hooks.FeedSearcher = &app.FeedSearcherHook{
		PluginID:          pluginID,
		RequiredScraperID: "itunes-directory",
		New: func(engine *scrape.Engine, secrets app.SecretSource, budgetFile string, opts app.FeedSearcherOptions) graph.FeedSearcher {
			endpoint, template, _ := feedDirectoryScraper("itunes-directory")
			searcher := newFeedDirectorySearcher(engine, secrets, endpoint, template, budgetFile, time.Now)
			searcher.pluginID = string(pluginID)
			searcher.lookup = func(ctx context.Context, link *url.URL) ([]graph.FeedSearchResult, bool, error) {
				found, matched, err := feeds.ResolveDirectoryLink(ctx, searcher, link)
				return feedSearchResults(found), matched, err
			}
			searcher.trending = newTrendingState(opts.AppleChart)
			return searcher
		},
	}
}

type photosLocalExtractor struct{ inner *photos.LocalExtractor }

func (e photosLocalExtractor) ExtractLocal(ctx context.Context, class, root, path string) (scanpkg.LocalMetadata, error) {
	result, err := e.inner.ExtractLocal(ctx, class, root, path)
	if err != nil {
		return scanpkg.LocalMetadata{}, err
	}
	entities := make([]scanpkg.LocalEntity, 0, len(result.Entities))
	for _, entity := range result.Entities {
		entities = append(entities, scanpkg.LocalEntity{
			Kind: entity.Kind, Title: entity.Title, Relation: entity.Relation,
			Cardinality: entity.Cardinality, SortOrder: entity.SortOrder,
		})
	}
	return scanpkg.LocalMetadata{Fields: result.Fields, ImpliedMediaFields: result.ImpliedMediaFields, Entities: entities}, nil
}

// photosHydrationMarkerField is the completion marker the hydration seam
// requires of every mapper. Photos declares no flag field and its mapper never
// marks a Media complete: its plan is always empty, because the embedded EXIF,
// XMP and IPTC values reach Core through the local extractor. The marker only
// lets a backfill scan visit Media imported before the mapper existed, so
// their .xmp sidecars are applied once (CORE-0307).
const photosHydrationMarkerField = "photos-hydrated"

// photosHydrationMapper applies a photo's .xmp sidecar (caption, keywords and
// rating) at the locked local tier through Core's sidecar seam. The seam
// records the plugin's xmp-signature field, so an unchanged sidecar is not
// read again, and the store never changes a value an operator set or locked
// (CORE-0307).
type photosHydrationMapper struct{}

func (photosHydrationMapper) MarkerField() string         { return photosHydrationMarkerField }
func (photosHydrationMapper) ExternalIDSchemes() []string { return nil }

// MapHydration states nothing: photo facts come from the local extractor.
func (photosHydrationMapper) MapHydration(map[string]string, string) app.HydrationPlan {
	return app.HydrationPlan{}
}

// HydratedMediaFields names none, so the scan knows hydration writes no
// scan-tier Media field here.
func (photosHydrationMapper) HydratedMediaFields() []string { return nil }

func (photosHydrationMapper) SidecarSignatureField() string { return photos.SidecarSignatureField }

func (photosHydrationMapper) SidecarSignature(path string) (string, error) {
	return photos.SidecarSignature(path)
}

// MapSidecar parses the photo's .xmp sidecar: nil when it has none,
// Unreadable when it cannot be read now. A sidecar's values are text fields
// the Photos bundle declares.
func (photosHydrationMapper) MapSidecar(path string) *app.HydrationLocal {
	sidecar := photos.LocalSidecarHydration(path)
	if sidecar.Unreadable {
		return &app.HydrationLocal{Unreadable: true}
	}
	if sidecar.Signature == "" {
		return nil
	}
	local := &app.HydrationLocal{Signature: sidecar.Signature}
	for _, field := range sidecar.MediaFields {
		local.MediaFields = append(local.MediaFields, store.MediaField{Name: field.Name, Type: store.EntityFieldText, Text: field.Text})
	}
	return local
}

// musicScanParser is the music plugin's parser. It reads the title and year
// from embedded tags, so scan probes an unchanged track before retrying its
// auto-identification (CORE-3026).
type musicScanParser struct{ *music.Parser }

func (musicScanParser) ReadsEmbeddedTags() {}

type musicHydrationMapper struct{}

func (musicHydrationMapper) MarkerField() string { return music.HydratedField }

func (musicHydrationMapper) HydrationTag() app.HydrationTag {
	return app.HydrationTag{
		Field: music.ReleaseTypeField,
		Keys: []string{
			"releasetype", "musicbrainz_albumtype", "musicbrainz album type", "release type",
			"compilation", "tcmp", "cpil", "album_artist", "albumartist",
		},
		Read: func(tags map[string]string) string {
			return music.MapHydration(tags, "").ReleaseType
		},
	}
}

func (musicHydrationMapper) ExternalIDSchemes() []string {
	return []string{music.SchemeMusicBrainzRecording}
}

// FingerprintField names the field recording the content fingerprint a
// track's tags were last hydrated from, so a re-tagged file is re-hydrated.
func (musicHydrationMapper) FingerprintField() string { return music.HydratedFingerprintField }

// DecideHydrationWrite delegates the Fresh/Skip/Replace rule to the plugin.
func (musicHydrationMapper) DecideHydrationWrite(recorded, current string) app.HydrationWrite {
	switch music.DecideHydrationWrite(recorded, current) {
	case music.HydrationWriteSkip:
		return app.HydrationWriteSkip
	case music.HydrationWriteReplace:
		return app.HydrationWriteReplace
	default:
		return app.HydrationWriteFresh
	}
}

// EntityScopes declares that an album is scoped by its album artist.
func (musicHydrationMapper) EntityScopes() []app.HydrationEntityScope {
	return []app.HydrationEntityScope{{Kind: "album", Relation: "album-artist"}}
}

func (musicHydrationMapper) MapHydration(tags map[string]string, path string) app.HydrationPlan {
	hydration := music.MapHydration(tags, path)
	plan := app.HydrationPlan{}
	addMediaField := func(field store.MediaField) {
		plan.MarkComplete = true
		plan.MediaFields = append(plan.MediaFields, field)
	}
	if hydration.Title != "" {
		addMediaField(store.MediaField{Name: "title", Type: store.EntityFieldText, Text: hydration.Title})
	}
	if hydration.Album != "" {
		addMediaField(store.MediaField{Name: "album", Type: store.EntityFieldText, Text: hydration.Album})
	}
	if hydration.TrackNumber > 0 {
		addMediaField(store.MediaField{Name: "track-number", Type: store.EntityFieldNumber, Number: float64(hydration.TrackNumber)})
	} else if hydration.TrackNumber != 0 {
		plan.MarkComplete = true
	}
	if hydration.DiscNumber > 0 {
		addMediaField(store.MediaField{Name: "disc-number", Type: store.EntityFieldNumber, Number: float64(hydration.DiscNumber)})
	} else if hydration.DiscNumber != 0 {
		plan.MarkComplete = true
	}
	if hydration.ReleaseYear > 0 {
		addMediaField(store.MediaField{Name: "release-year", Type: store.EntityFieldNumber, Number: float64(hydration.ReleaseYear)})
	} else if hydration.ReleaseYear != 0 {
		plan.MarkComplete = true
	}
	if !hydration.ReleaseDate.IsZero() {
		addMediaField(store.MediaField{Name: "release-date", Type: store.EntityFieldDate, Date: hydration.ReleaseDate.UTC()})
	}
	if hydration.RecordingMBID != "" {
		addMediaField(store.MediaField{Name: "musicbrainz-recording-id", Type: store.EntityFieldText, Text: hydration.RecordingMBID})
		plan.ExternalIDs = append(plan.ExternalIDs, app.HydrationExternalID{Scheme: music.SchemeMusicBrainzRecording, Value: hydration.RecordingMBID})
	}
	if hydration.ReleaseMBID != "" {
		addMediaField(store.MediaField{Name: "musicbrainz-release-id", Type: store.EntityFieldText, Text: hydration.ReleaseMBID})
	}
	if hydration.ReleaseGroupMBID != "" {
		addMediaField(store.MediaField{Name: "musicbrainz-release-group-id", Type: store.EntityFieldText, Text: hydration.ReleaseGroupMBID})
	}
	if hydration.Composer != "" {
		addMediaField(store.MediaField{Name: "composer", Type: store.EntityFieldText, Text: hydration.Composer})
	}

	if len(hydration.Credits) != 0 {
		plan.MarkComplete = true
	}
	seenCredits := map[string]bool{}
	for _, credit := range hydration.Credits {
		if credit.Artist == "" || seenCredits[credit.Artist] {
			continue
		}
		seenCredits[credit.Artist] = true
		attributes := map[string]string{}
		if credit.CreditedAs != "" {
			attributes["credited-as"] = credit.CreditedAs
		}
		plan.Relations = append(plan.Relations, app.HydrationRelation{
			From:       app.HydrationEntity{Kind: "artist", Title: credit.Artist},
			Name:       "appears-on",
			Attributes: attributes,
		})
	}

	if hydration.AlbumArtist != "" {
		plan.MarkComplete = true
	}
	if hydration.Album != "" {
		// An album is its album artist plus its title: two artists' same-titled
		// albums are two albums, and a compilation under one album artist is one.
		// A track with no album artist falls back to its first credited artist.
		albumArtist := hydration.AlbumArtist
		for _, credit := range hydration.Credits {
			if albumArtist != "" {
				break
			}
			albumArtist = credit.Artist
		}
		album := app.HydrationEntity{
			Kind: "album", Title: hydration.Album, Scope: albumArtist,
		}
		if !hydration.ReleaseDate.IsZero() {
			album.Fields = append(album.Fields, store.EntityField{Name: "release-date", Type: store.EntityFieldDate, Date: hydration.ReleaseDate.UTC()})
		}
		if hydration.ReleaseMBID != "" {
			album.Fields = append(album.Fields, store.EntityField{Name: "musicbrainz-release-id", Type: store.EntityFieldText, Text: hydration.ReleaseMBID})
		}
		if hydration.ReleaseGroupMBID != "" {
			album.Fields = append(album.Fields, store.EntityField{Name: "musicbrainz-release-group-id", Type: store.EntityFieldText, Text: hydration.ReleaseGroupMBID})
		}
		plan.Relations = append(plan.Relations, app.HydrationRelation{
			From:        album,
			Name:        "album-track",
			Cardinality: "one",
			SortOrder:   musicTrackSortOrder(hydration.DiscNumber, hydration.TrackNumber),
		})
		if albumArtist != "" {
			plan.Relations = append(plan.Relations, app.HydrationRelation{
				From:             album,
				Name:             "album-artist",
				RequiresRelation: "album-track",
				ToEntity:         &app.HydrationEntity{Kind: "artist", Title: albumArtist},
			})
		}
	}

	if len(hydration.Genres) != 0 {
		plan.MarkComplete = true
	}
	seenGenres := map[string]bool{}
	for _, genre := range hydration.Genres {
		if genre == "" || seenGenres[genre] {
			continue
		}
		seenGenres[genre] = true
		plan.Relations = append(plan.Relations, app.HydrationRelation{
			From: app.HydrationEntity{Kind: "genre", Title: genre},
			Name: "classifies",
		})
	}
	if hydration.ArtistMBID != "" {
		plan.MarkComplete = true
	}
	return plan
}

func musicTrackSortOrder(disc, track int) *int {
	if disc <= 0 && track <= 0 {
		return nil
	}
	if disc <= 0 {
		disc = 1
	}
	order := disc*1000 + track
	return &order
}

type enrichmentProvider struct{ *enrichment.Provider }

func (enrichmentProvider) Kind() store.EmbeddingKind {
	return store.EmbeddingKind(enrichment.KindString)
}
func (p enrichmentProvider) EmbedDocument(ctx context.Context, text string) ([]float32, error) {
	return p.EmbedQuery(ctx, text)
}

type packStore interface {
	MediaForEntity(context.Context, store.EntityID, store.LibraryFilter) ([]store.SourceItem, error)
	CollectionMemberMediaIDs(context.Context, store.CollectionID, store.LibraryFilter) ([]store.MediaID, error)
	VisibleMediaBatch(context.Context, []store.MediaID, store.LibraryFilter) (map[store.MediaID]store.Media, error)
}

type packMediaReader struct {
	store  packStore
	filter store.LibraryFilter
}

func (r packMediaReader) EntityMembers(ctx context.Context, ref string) ([]string, error) {
	items, err := r.store.MediaForEntity(ctx, store.EntityID(ref), r.filter)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, string(item.ID))
	}
	return ids, nil
}

func (r packMediaReader) CollectionMembers(ctx context.Context, ref string) ([]string, error) {
	mediaIDs, err := r.store.CollectionMemberMediaIDs(ctx, store.CollectionID(ref), r.filter)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(mediaIDs))
	for i, id := range mediaIDs {
		ids[i] = string(id)
	}
	return ids, nil
}

func (r packMediaReader) VisibleSubset(ctx context.Context, ids []string) ([]string, error) {
	mediaIDs := make([]store.MediaID, len(ids))
	for i, id := range ids {
		mediaIDs[i] = store.MediaID(id)
	}
	visible, err := r.store.VisibleMediaBatch(ctx, mediaIDs, r.filter)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := visible[store.MediaID(id)]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

type musicPackResolver struct {
	store packStore
	inner music.PackResolver
}

func (r musicPackResolver) Resolve(ctx context.Context, ref string, filter store.LibraryFilter) (offlinepack.ResolvedTarget, error) {
	resolved, err := r.inner.Resolve(ctx, ref, packMediaReader{store: r.store, filter: filter})
	if err != nil {
		return offlinepack.ResolvedTarget{}, err
	}
	mediaIDs := make([]store.MediaID, len(resolved.MediaIDs))
	for i, id := range resolved.MediaIDs {
		mediaIDs[i] = store.MediaID(id)
	}
	return offlinepack.ResolvedTarget{MediaIDs: mediaIDs, Label: resolved.Label}, nil
}

func feedDirectoryScraper(id string) (string, string, bool) {
	for _, scraper := range feeds.Bundle().Scrapers {
		if scraper.ID == id {
			return scraper.Endpoint, scraper.SearchTemplate, true
		}
	}
	return "", "", false
}

func (s *feedDirectorySearcher) searchExtendedDirectory(ctx context.Context, query string) ([]graph.FeedSearchResult, error) {
	key, secret, ok := s.indexCredentials()
	if !ok {
		return nil, nil
	}
	results, err := feeds.NewClient(key, secret, s).Search(ctx, query)
	s.noteIndexResult(key, secret, err)
	if err != nil {
		return nil, err
	}
	return feedSearchResults(results), nil
}

func feedSearchResults(found []feeds.Feed) []graph.FeedSearchResult {
	out := make([]graph.FeedSearchResult, 0, len(found))
	for _, feed := range found {
		out = append(out, graph.FeedSearchResult{Title: feed.Title, FeedURL: feed.FeedURL, ArtworkURL: feed.ArtworkURL, Description: feed.Description})
	}
	return out
}

// musicReleaseTypeGroupRule splits an Entity's related albums by release type,
// with the plugin's headings in its order (CORE-2769).
func musicReleaseTypeGroupRule() app.EntityGroupRule {
	groups := music.ReleaseTypeGroups()
	values := make([]app.EntityGroupValue, 0, len(groups))
	for _, g := range groups {
		values = append(values, app.EntityGroupValue{Value: g.Value, Label: g.Label})
	}
	return app.EntityGroupRule{PluginID: music.PluginID, Kind: "album", Field: music.ReleaseTypeField, Groups: values}
}

type karaokeLyricsProvider struct {
	parser *karaoke.Parser
}

func (p karaokeLyricsProvider) ResolveLyrics(_ context.Context, primaryPath, _ string) (lyrics.Document, string, bool) {
	if p.parser == nil || primaryPath == "" {
		return lyrics.Document{}, "", false
	}
	kl, ok := p.parser.TimedLyrics(primaryPath, sdk.ParseProbe{})
	if !ok || len(kl.Lines) == 0 {
		return lyrics.Document{}, "", false
	}
	if kl.Source == karaoke.LyricsSourceLRC || kl.Source == karaoke.LyricsSourceEmbeddedLRC {
		return lyrics.Document{}, "", false
	}
	lines := make([]lyrics.Line, 0, min(len(kl.Lines), lyrics.MaxLines))
	for _, line := range kl.Lines {
		if len(lines) >= lyrics.MaxLines {
			break
		}
		text := strings.TrimSpace(line.Text)
		if text == "" {
			continue
		}
		ms := max(0, int(line.Start.Milliseconds()))
		lines = append(lines, lyrics.Line{StartMs: &ms, Text: text})
	}
	if len(lines) == 0 {
		return lyrics.Document{}, "", false
	}
	source := strings.TrimSpace(kl.Source)
	if source == "" {
		source = karaoke.PluginID
	}
	return lyrics.Document{Synced: true, Lines: lines}, source, true
}
