package app

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/chapters"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// Document fetch limits (CORE-2965): per-kind body caps and the fetches one
// poll may spend; the rest are picked up by later polls.
const (
	maxChaptersDocumentBytes   = 1 << 20
	maxTranscriptDocumentBytes = store.MaxMediaDocumentBytes
	maxDocumentFetchesPerPoll  = 24
	// maxTranscriptFieldBytes bounds the transcript text written to the
	// plugin's searchable field.
	maxTranscriptFieldBytes = 1 << 20
)

// documentStore is the store surface the document publisher needs;
// *store.Store satisfies it.
type documentStore interface {
	LibraryPluginID(ctx context.Context, id store.LibraryID) (string, error)
	SubscriptionDocumentEntries(ctx context.Context, id store.SubscriptionID) ([]store.SubscriptionEntry, error)
	RepairSubscriptionDocuments(ctx context.Context, id store.SubscriptionID, derive func(store.MediaDocument) ([]store.Marker, []store.MediaField)) error
	MediaDocumentSources(ctx context.Context, mediaID store.MediaID) (map[string]string, error)
	MediaFields(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.MediaField, error)
	UpsertMediaFieldsWithSource(ctx context.Context, id store.MediaID, fields []store.MediaField, source store.MutationSource) error
	PublishMediaDocument(ctx context.Context, doc store.MediaDocument, chapters []store.Marker, fields []store.MediaField) error
	MarkersForMedia(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.Marker, error)
	ReplaceDetectedMarkers(ctx context.Context, mediaID store.MediaID, method string, markers []store.Marker, filter store.LibraryFilter, now time.Time) error
}

type documentFetcher interface {
	FetchDocumentLimited(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64, admit func() error) ([]byte, *url.URL, error)
}

// errDocumentsIncomplete reports a document pass that left a fetch failed or
// budgeted out, so the poller retries on a full refetch.
var errDocumentsIncomplete = errors.New("item documents incomplete")

// subscriptionDocuments stores the remote documents a feed's items link for
// their Media (CORE-2965): chapters documents become detected chapter
// Markers, transcripts are kept for mediaLyrics and their text fills the
// plugin's declared field. Which item elements link which document kind
// comes from the Library plugin's scraper declarations, so core names no
// feed vocabulary. Chapter timestamps in an item's description fill in when
// the item links no chapters document.
type subscriptionDocuments struct {
	store   documentStore
	bundles interface {
		Bundle(id plugin.ID) (plugin.Bundle, bool)
	}
	fetcher documentFetcher
	logger  *slog.Logger
	now     func() time.Time
	// extensions reads a scraper's declarations (plugin.ScraperExtensionsOf);
	// tests may override it.
	extensions func(plugin.ScraperSpec) plugin.ScraperExtensions
}

func newSubscriptionDocuments(st documentStore, bundles interface {
	Bundle(id plugin.ID) (plugin.Bundle, bool)
}, fetcher documentFetcher, logger *slog.Logger) *subscriptionDocuments {
	return &subscriptionDocuments{
		store: st, bundles: bundles, fetcher: fetcher, logger: logger,
		now: time.Now, extensions: plugin.ScraperExtensionsOf,
	}
}

// documentFilter lets the poller write note chapters in hidden Libraries.
var documentFilter = store.LibraryFilter{AllLibraries: true, Revealed: true}

// DocumentsAvailable reports whether the Library's plugin is installed, so
// PublishDocuments can repair and publish for it.
func (p *subscriptionDocuments) DocumentsAvailable(ctx context.Context, subscription store.Subscription) bool {
	pluginID, err := p.store.LibraryPluginID(ctx, subscription.LibraryID)
	if err != nil || pluginID == "" {
		return false
	}
	_, ok := p.bundles.Bundle(plugin.ID(pluginID))
	return ok
}

func (p *subscriptionDocuments) PublishDocuments(ctx context.Context, subscription store.Subscription, data []byte, document scrape.FeedDocument) error {
	pluginID, err := p.store.LibraryPluginID(ctx, subscription.LibraryID)
	if err != nil || pluginID == "" {
		return err
	}
	bundle, ok := p.bundles.Bundle(plugin.ID(pluginID))
	if !ok {
		return nil
	}
	mappings := p.documentMappings(bundle)
	textFields := declaredTextMediaFields(bundle)
	if err := p.store.RepairSubscriptionDocuments(ctx, subscription.ID, func(doc store.MediaDocument) ([]store.Marker, []store.MediaField) {
		return deriveDocumentData(doc, mappings[doc.Kind].TextField, textFields)
	}); err != nil {
		return err
	}
	var links map[string]map[string][]scrape.FeedDocumentLink
	if len(mappings) > 0 {
		if links, err = scrape.FeedItemDocuments(data, mappings); err != nil {
			return err
		}
	}
	entries, err := p.store.SubscriptionDocumentEntries(ctx, subscription.ID)
	if err != nil {
		return err
	}
	itemFields, err := p.itemMediaFields(data, bundle)
	if err != nil {
		return err
	}
	descriptions := make(map[string]string, len(document.Entries))
	for _, entry := range document.Entries {
		descriptions[entry.GUID] = entry.Description
	}
	// Newest items first: they are the ones listened to next.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].PublishedAt.After(entries[j].PublishedAt) })
	pass := documentPass{publisher: p, textFields: textFields, mappings: mappings, complete: true}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		description, inFeed := descriptions[entry.GUID]
		if entry.MediaID == "" || !inFeed {
			continue
		}
		if err := p.writeItemFields(ctx, entry.MediaID, itemFields[entry.GUID]); err != nil {
			return err
		}
		if err := pass.entry(ctx, entry, links[entry.GUID], description); err != nil {
			return err
		}
	}
	if !pass.complete {
		return errDocumentsIncomplete
	}
	return nil
}

// itemMediaFields types, per item GUID, the values the bundle's rss scrapers
// map onto declared Media fields ("media.date", "media.duration", ...), which the
// poll writes onto each item's Media (CORE-3860). The first scraper mapping a
// field wins.
func (p *subscriptionDocuments) itemMediaFields(data []byte, bundle plugin.Bundle) (map[string][]store.MediaField, error) {
	out := map[string][]store.MediaField{}
	for _, scraper := range bundle.Scrapers {
		if scraper.Kind != "rss" {
			continue
		}
		results, err := scrape.FeedItemResults(data, scraper)
		if err != nil {
			return nil, err
		}
		for guid, result := range results {
			have := map[string]bool{}
			for _, field := range out[guid] {
				have[field.Name] = true
			}
			for _, field := range identify.ScrapedMediaFields(bundle, scraper.ID, result) {
				if !have[field.Name] {
					out[guid] = append(out[guid], field)
				}
			}
		}
	}
	return out, nil
}

// writeItemFields persists fields at the hydrated tier, so a manual or
// identified value survives, and skips the write when the stored values
// already match.
func (p *subscriptionDocuments) writeItemFields(ctx context.Context, mediaID store.MediaID, fields []store.MediaField) error {
	if len(fields) == 0 {
		return nil
	}
	stored, err := p.store.MediaFields(ctx, mediaID, documentFilter)
	if err != nil {
		return err
	}
	var changed []store.MediaField
	for _, field := range fields {
		if !hasEqualField(stored, field) {
			changed = append(changed, field)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return p.store.UpsertMediaFieldsWithSource(ctx, mediaID, changed, store.MutationSourceHydrated)
}

func hasEqualField(stored []store.MediaField, want store.MediaField) bool {
	for _, have := range stored {
		if have.Name == want.Name && have.Type == want.Type && have.Text == want.Text &&
			have.Number == want.Number && have.Flag == want.Flag && have.Date.Equal(want.Date) {
			return true
		}
	}
	return false
}

// documentMappings merges the document mappings of the bundle's scrapers;
// the first scraper mapping a kind wins.
func (p *subscriptionDocuments) documentMappings(bundle plugin.Bundle) map[string]plugin.DocumentMapping {
	out := map[string]plugin.DocumentMapping{}
	for _, scraper := range bundle.Scrapers {
		for kind, mapping := range p.extensions(scraper).Documents {
			if kind != store.MediaDocumentChapters && kind != store.MediaDocumentTranscript {
				continue
			}
			if _, taken := out[kind]; !taken && strings.TrimSpace(mapping.Element) != "" {
				out[kind] = mapping
			}
		}
	}
	return out
}

func declaredTextMediaFields(bundle plugin.Bundle) map[string]bool {
	out := map[string]bool{}
	for _, field := range bundle.MediaFields {
		if field.Type == "text" {
			out[field.Name] = true
		}
	}
	return out
}

// documentPass carries one poll's fetch budget across its items.
type documentPass struct {
	publisher  *subscriptionDocuments
	textFields map[string]bool
	mappings   map[string]plugin.DocumentMapping
	fetched    int
	complete   bool
}

// entry handles one item. A store error aborts the poll; a failed or
// budgeted-out fetch only marks the pass incomplete.
func (d *documentPass) entry(ctx context.Context, entry store.SubscriptionEntry, links map[string][]scrape.FeedDocumentLink, description string) error {
	p := d.publisher
	var sources map[string]string
	if len(links) > 0 {
		var err error
		if sources, err = p.store.MediaDocumentSources(ctx, entry.MediaID); err != nil {
			return err
		}
	}
	for _, kind := range []string{store.MediaDocumentChapters, store.MediaDocumentTranscript} {
		link, ok := bestDocumentLink(kind, links[kind])
		if !ok || sources[kind] == link.URL {
			continue
		}
		if d.fetched >= maxDocumentFetchesPerPoll {
			d.complete = false
			continue
		}
		d.fetched++
		if err := p.fetchDocument(ctx, entry.MediaID, kind, link, d.mappings[kind].TextField, d.textFields); err != nil {
			switch {
			case errors.Is(err, scrape.ErrResponseTooLarge):
				// Retried only on the next full feed fetch, not forced.
				p.logger.Info("item document over its size cap", "media", string(entry.MediaID), "kind", kind)
			case errors.Is(err, errDocumentStore):
				return err
			default:
				p.logger.Debug("item document fetch failed", "media", string(entry.MediaID), "kind", kind, "error", err.Error())
				d.complete = false
			}
		}
	}
	if len(links[store.MediaDocumentChapters]) == 0 {
		return p.applyNoteChapters(ctx, entry.MediaID, description)
	}
	return nil
}

// errDocumentStore marks a store failure inside a document fetch, which
// aborts the poll rather than counting as a failed fetch.
var errDocumentStore = errors.New("store item document")

func (p *subscriptionDocuments) fetchDocument(ctx context.Context, mediaID store.MediaID, kind string, link scrape.FeedDocumentLink, textField string, textFields map[string]bool) error {
	limit := int64(maxTranscriptDocumentBytes)
	if kind == store.MediaDocumentChapters {
		limit = maxChaptersDocumentBytes
	}
	body, _, err := p.fetcher.FetchDocumentLimited(ctx, link.URL, nil, limit, func() error { return nil })
	if err != nil {
		return err
	}
	mediaType := link.MediaType
	if mediaType == "" {
		mediaType = mediaTypeFromURL(link.URL)
	}
	doc := store.MediaDocument{
		MediaID: mediaID, Kind: kind, SourceURL: link.URL, MediaType: mediaType, Body: body, FetchedAt: p.now().UTC(),
	}
	markers, fields := deriveDocumentData(doc, textField, textFields)
	if err := p.store.PublishMediaDocument(ctx, doc, markers, fields); err != nil {
		return errors.Join(errDocumentStore, err)
	}
	return nil
}

func deriveDocumentData(doc store.MediaDocument, textField string, textFields map[string]bool) ([]store.Marker, []store.MediaField) {
	var markers []store.Marker
	var fields []store.MediaField
	switch doc.Kind {
	case store.MediaDocumentChapters:
		markers = chapterMarkers(chapters.ParseDocument(doc.Body))
	case store.MediaDocumentTranscript:
		if textField != "" && textFields[textField] {
			text := truncateUTF8(lyrics.PlainText(lyrics.ParseTranscript(doc.Body, doc.MediaType)), maxTranscriptFieldBytes)
			fields = []store.MediaField{{Name: textField, Type: store.EntityFieldText, Text: text}}
		}
	}
	return markers, fields
}

// applyNoteChapters writes the chapter timestamps found in an item's
// description as chapter-notes Markers, touching the store only when they
// differ from the stored ones.
func (p *subscriptionDocuments) applyNoteChapters(ctx context.Context, mediaID store.MediaID, description string) error {
	want := chapterMarkers(chapters.ParseNotes(description))
	existing, err := p.store.MarkersForMedia(ctx, mediaID, documentFilter)
	if err != nil {
		return err
	}
	var have []store.Marker
	for _, marker := range existing {
		if marker.Provenance == store.ProvenanceDetected && marker.Method == store.ChapterNotesMarkerMethod {
			have = append(have, marker)
		}
	}
	if sameChapterMarkers(have, want) {
		return nil
	}
	return p.store.ReplaceDetectedMarkers(ctx, mediaID, store.ChapterNotesMarkerMethod, want, documentFilter, p.now().UTC())
}

func chapterMarkers(list []chapters.Chapter) []store.Marker {
	out := make([]store.Marker, 0, len(list))
	for _, chapter := range list {
		out = append(out, store.Marker{Title: chapter.Title, StartSeconds: chapter.StartSeconds, EndSeconds: chapter.EndSeconds})
	}
	return out
}

// sameChapterMarkers compares stored Markers (start order) with wanted ones.
func sameChapterMarkers(have, want []store.Marker) bool {
	if len(have) != len(want) {
		return false
	}
	sort.SliceStable(have, func(i, j int) bool { return have[i].StartSeconds < have[j].StartSeconds })
	for i := range have {
		if have[i].Title != want[i].Title || have[i].StartSeconds != want[i].StartSeconds || (have[i].EndSeconds == nil) != (want[i].EndSeconds == nil) ||
			(have[i].EndSeconds != nil && *have[i].EndSeconds != *want[i].EndSeconds) {
			return false
		}
	}
	return true
}

// bestDocumentLink picks the link to fetch for kind: the first chapters
// link, or the transcript in the richest format (timed JSON, then WebVTT,
// SRT, HTML, plain text); ties keep feed order.
func bestDocumentLink(kind string, links []scrape.FeedDocumentLink) (scrape.FeedDocumentLink, bool) {
	if len(links) == 0 {
		return scrape.FeedDocumentLink{}, false
	}
	if kind != store.MediaDocumentTranscript {
		return links[0], true
	}
	best, bestRank := links[0], -1
	for _, link := range links {
		if rank := transcriptRank(link); rank > bestRank {
			best, bestRank = link, rank
		}
	}
	return best, true
}

func transcriptRank(link scrape.FeedDocumentLink) int {
	mediaType := link.MediaType
	if mediaType == "" {
		mediaType = mediaTypeFromURL(link.URL)
	}
	mediaType, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	switch {
	case strings.HasSuffix(mediaType, "json"):
		return 5
	case mediaType == "text/vtt":
		return 4
	case strings.Contains(mediaType, "subrip"), strings.HasSuffix(mediaType, "/srt"):
		return 3
	case mediaType == "text/html":
		return 2
	case mediaType == "text/plain":
		return 1
	}
	return 0
}

// mediaTypeFromURL names the media type a document URL's extension implies,
// or "" for an unknown one.
func mediaTypeFromURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".json":
		return "application/json"
	case ".vtt":
		return "text/vtt"
	case ".srt":
		return "application/x-subrip"
	case ".html", ".htm":
		return "text/html"
	case ".txt":
		return "text/plain"
	}
	return ""
}

func truncateUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
