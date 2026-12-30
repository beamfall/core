package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type fakeDocumentStore struct {
	entries []store.SubscriptionEntry
	docs    map[store.MediaID]map[string]store.MediaDocument
	markers map[store.MediaID]map[string][]store.Marker
	fields  map[store.MediaID][]store.MediaField
	writes  int
}

func newFakeDocumentStore(entries ...store.SubscriptionEntry) *fakeDocumentStore {
	return &fakeDocumentStore{
		entries: entries,
		docs:    map[store.MediaID]map[string]store.MediaDocument{},
		markers: map[store.MediaID]map[string][]store.Marker{},
		fields:  map[store.MediaID][]store.MediaField{},
	}
}

func (f *fakeDocumentStore) LibraryPluginID(context.Context, store.LibraryID) (string, error) {
	return "test.feeds", nil
}
func (f *fakeDocumentStore) SubscriptionDocumentEntries(context.Context, store.SubscriptionID) ([]store.SubscriptionEntry, error) {
	return append([]store.SubscriptionEntry(nil), f.entries...), nil
}
func (f *fakeDocumentStore) RepairSubscriptionDocuments(context.Context, store.SubscriptionID, func(store.MediaDocument) ([]store.Marker, []store.MediaField)) error {
	return nil
}
func (f *fakeDocumentStore) MediaDocumentSources(_ context.Context, id store.MediaID) (map[string]string, error) {
	out := map[string]string{}
	for kind, doc := range f.docs[id] {
		out[kind] = doc.SourceURL
	}
	return out, nil
}
func (f *fakeDocumentStore) PublishMediaDocument(ctx context.Context, doc store.MediaDocument, markers []store.Marker, fields []store.MediaField) error {
	if markers != nil {
		if err := f.ReplaceDetectedMarkers(ctx, doc.MediaID, store.ChapterDocumentMarkerMethod, markers, documentFilter, doc.FetchedAt); err != nil {
			return err
		}
	}
	if len(fields) != 0 {
		f.fields[doc.MediaID] = append(f.fields[doc.MediaID], fields...)
	}
	if f.docs[doc.MediaID] == nil {
		f.docs[doc.MediaID] = map[string]store.MediaDocument{}
	}
	f.docs[doc.MediaID][doc.Kind] = doc
	return nil
}
func (f *fakeDocumentStore) MarkersForMedia(_ context.Context, id store.MediaID, _ store.LibraryFilter) ([]store.Marker, error) {
	var out []store.Marker
	for _, markers := range f.markers[id] {
		out = append(out, markers...)
	}
	return out, nil
}
func (f *fakeDocumentStore) ReplaceDetectedMarkers(_ context.Context, id store.MediaID, method string, markers []store.Marker, _ store.LibraryFilter, _ time.Time) error {
	f.writes++
	if f.markers[id] == nil {
		f.markers[id] = map[string][]store.Marker{}
	}
	stamped := make([]store.Marker, len(markers))
	for i, marker := range markers {
		marker.Provenance, marker.Method = store.ProvenanceDetected, method
		stamped[i] = marker
	}
	f.markers[id][method] = stamped
	return nil
}

type fakeDocumentFetcher struct {
	bodies map[string]string
	errs   map[string]error
	calls  []string
}

func (f *fakeDocumentFetcher) FetchDocumentLimited(_ context.Context, rawURL string, _ map[string]string, maxBytes int64, admit func() error) ([]byte, *url.URL, error) {
	f.calls = append(f.calls, rawURL)
	if err := admit(); err != nil {
		return nil, nil, err
	}
	if err := f.errs[rawURL]; err != nil {
		return nil, nil, err
	}
	body := f.bodies[rawURL]
	if int64(len(body)) > maxBytes {
		return nil, nil, scrape.ErrResponseTooLarge
	}
	parsed, _ := url.Parse(rawURL)
	return []byte(body), parsed, nil
}

const documentFeed = `<rss xmlns:p="urn:test"><channel><title>Feed</title>
<item><guid>a</guid><title>A</title><pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate>
  <description>00:00 Ignored intro&lt;br&gt;05:00 Ignored</description>
  <p:chapters url="https://cdn.example/a.json"/>
  <p:transcript url="https://cdn.example/a.txt" type="text/plain"/>
  <p:transcript url="https://cdn.example/a.srt"/>
</item>
<item><guid>b</guid><title>B</title><pubDate>Sun, 01 Jan 2006 15:04:05 GMT</pubDate>
  <description>&lt;p&gt;00:00 Intro&lt;br&gt;05:30 Interview&lt;/p&gt;</description>
</item>
</channel></rss>`

func documentPublisher(st documentStore, fetcher *fakeDocumentFetcher) *subscriptionDocuments {
	bundle := plugin.Bundle{
		Scrapers:    []plugin.ScraperSpec{{}},
		MediaFields: []plugin.FieldSpec{{Name: "transcript", Type: "text", Searchable: true}},
	}
	p := newSubscriptionDocuments(st, fakeBundles{bundle: bundle}, fetcher, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.extensions = func(plugin.ScraperSpec) plugin.ScraperExtensions {
		return plugin.ScraperExtensions{Documents: map[string]plugin.DocumentMapping{
			plugin.DocumentKindChapters:   {Element: "p:chapters"},
			plugin.DocumentKindTranscript: {Element: "p:transcript", TextField: "transcript"},
		}}
	}
	return p
}

func TestPollRepairsLegacyDocumentsAfterRestartWithValidators(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const etag = `"unchanged"`
	const lastModified = "Mon, 02 Jan 2006 15:04:05 GMT"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastModified)
		if r.Header.Get("If-None-Match") == etag || r.Header.Get("If-Modified-Since") == lastModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `<rss><channel><title>Feed</title></channel></rss>`)
	}))
	t.Cleanup(server.Close)
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	library, err := st.CreateLibrary(ctx, "Feed library", false, "test.feeds", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	sub, err := st.AddSubscription(ctx, store.Subscription{LibraryID: library.ID, FeedURL: server.URL, Root: t.TempDir()}, now)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, []store.FeedCatalogEntry{{GUID: "expired", Title: "Expired", EnclosureURL: "https://feed.example/item.mp3"}}, now)
	if err != nil || len(entries) != 1 {
		t.Fatalf("seed catalogue: %v, %v", entries, err)
	}
	mediaID := entries[0].MediaID
	doc := store.MediaDocument{MediaID: mediaID, Kind: store.MediaDocumentChapters, SourceURL: "https://feed.example/chapters.json",
		Body: []byte(`{"chapters":[{"startTime":0,"title":"Opening"}]}`), FetchedAt: now}
	transcript := store.MediaDocument{MediaID: mediaID, Kind: store.MediaDocumentTranscript, SourceURL: "https://feed.example/transcript.txt",
		Body: []byte("Stored transcript"), MediaType: "text/plain", FetchedAt: now}
	storetest.SeedUnpublishedMediaDocument(t, dataDir, doc)
	storetest.SeedUnpublishedMediaDocument(t, dataDir, transcript)
	if sources, err := st.MediaDocumentSources(ctx, mediaID); err != nil || len(sources) != 0 {
		t.Fatalf("legacy document already published: %v, %v", sources, err)
	}
	if err := st.RecordSubscriptionPollSuccessWithState(ctx, sub, etag, lastModified, &store.SubscriptionPollState{DocumentsPublished: true}, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	state, found, err := st.SubscriptionPollState(ctx, sub.ID)
	if err != nil || !found || !state.DocumentsPublished || state.ETag != etag || state.LastModified != lastModified {
		t.Fatalf("persisted poll state = %+v, found %t, error %v", state, found, err)
	}
	jobNow := time.Now().UTC()
	job, err := ingest.NewPollJob(jobNow)
	if err != nil {
		t.Fatal(err)
	}
	job, err = st.EnqueueJob(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimNextJob(ctx, "document-test", nil, jobNow)
	if err != nil || claimed.ID != job.ID {
		t.Fatalf("claim poll job = %v, %v", claimed.ID, err)
	}
	fetcher := &fakeDocumentFetcher{}
	poller := ingest.NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	poller.SetDocumentPublisher(documentPublisher(st, fetcher))
	if _, err := ingest.Handler(poller)(ctx, claimed); !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("poll job = %v, want yielded after processing the subscription", err)
	}
	if sources, err := st.MediaDocumentSources(ctx, mediaID); err != nil || sources[doc.Kind] != doc.SourceURL ||
		sources[transcript.Kind] != transcript.SourceURL || len(fetcher.calls) != 0 {
		t.Fatalf("repair sources = %v, error = %v, network calls = %v", sources, err, fetcher.calls)
	}
	markers, err := st.MarkersForMedia(ctx, mediaID, documentFilter)
	if err != nil || len(markers) != 1 || markers[0].Title != "Opening" || !markers[0].CreatedAt.Equal(now) {
		t.Fatalf("repaired chapters = %+v, %v", markers, err)
	}
	fields, err := st.MediaFields(ctx, mediaID, documentFilter)
	if err != nil || len(fields) != 1 || fields[0].Name != "transcript" || fields[0].Text != string(transcript.Body) {
		t.Fatalf("repaired transcript fields = %+v, %v", fields, err)
	}
}

func publishDocumentFeed(t *testing.T, p *subscriptionDocuments, feed string) error {
	t.Helper()
	document, err := scrape.ParseFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	return p.PublishDocuments(context.Background(), store.Subscription{ID: "sub", LibraryID: "lib"}, []byte(feed), document)
}

func TestPublishDocumentsStoresChaptersTranscriptAndNotes(t *testing.T) {
	t.Parallel()
	st := newFakeDocumentStore(
		store.SubscriptionEntry{GUID: "a", MediaID: "m-a", PublishedAt: time.Unix(200, 0)},
		store.SubscriptionEntry{GUID: "b", MediaID: "m-b", PublishedAt: time.Unix(100, 0)},
		store.SubscriptionEntry{GUID: "c"},
	)
	fetcher := &fakeDocumentFetcher{bodies: map[string]string{
		"https://cdn.example/a.json": `{"chapters":[{"startTime":0,"title":"Open"},{"startTime":61,"title":"Talk"},{"startTime":90,"title":"Hidden","toc":false}]}`,
		"https://cdn.example/a.srt":  "1\n00:00:01,000 --> 00:00:02,000\nHello\n\n2\n00:00:03,000 --> 00:00:04,000\nWorld\n",
	}}
	p := documentPublisher(st, fetcher)
	if err := publishDocumentFeed(t, p, documentFeed); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fetcher.calls) != "[https://cdn.example/a.json https://cdn.example/a.srt]" {
		t.Fatalf("fetches = %v (the SRT outranks the plain transcript)", fetcher.calls)
	}
	if doc := st.docs["m-a"][store.MediaDocumentTranscript]; doc.MediaType != "application/x-subrip" || doc.SourceURL != "https://cdn.example/a.srt" {
		t.Fatalf("transcript = %+v", doc)
	}
	if got := st.markers["m-a"][store.ChapterDocumentMarkerMethod]; len(got) != 2 || got[1].Title != "Talk" || got[1].StartSeconds != 61 {
		t.Fatalf("document chapters = %+v", got)
	}
	if got := st.markers["m-a"][store.ChapterNotesMarkerMethod]; got != nil {
		t.Fatalf("an item with a chapters document must not get note chapters: %+v", got)
	}
	if got := st.fields["m-a"]; len(got) != 1 || got[0].Name != "transcript" || got[0].Text != "Hello\nWorld" {
		t.Fatalf("transcript field = %+v", got)
	}
	if got := st.markers["m-b"][store.ChapterNotesMarkerMethod]; len(got) != 2 || got[0].Title != "Intro" || got[1].StartSeconds != 330 {
		t.Fatalf("note chapters = %+v", got)
	}

	// A second poll with unchanged URLs fetches nothing and rewrites nothing.
	writes := st.writes
	fetcher.calls = nil
	if err := publishDocumentFeed(t, p, documentFeed); err != nil {
		t.Fatal(err)
	}
	if len(fetcher.calls) != 0 || st.writes != writes {
		t.Fatalf("unchanged poll fetched %v and wrote %d times", fetcher.calls, st.writes-writes)
	}
}

func TestPublishDocumentsFailureModes(t *testing.T) {
	t.Parallel()
	st := newFakeDocumentStore(store.SubscriptionEntry{GUID: "a", MediaID: "m-a"})
	fetcher := &fakeDocumentFetcher{
		bodies: map[string]string{"https://cdn.example/a.json": string(make([]byte, maxChaptersDocumentBytes+1))},
		errs:   map[string]error{"https://cdn.example/a.srt": errors.New("refused private address")},
	}
	p := documentPublisher(st, fetcher)
	err := publishDocumentFeed(t, p, documentFeed)
	if !errors.Is(err, errDocumentsIncomplete) {
		t.Fatalf("a failed fetch must report incomplete, got %v", err)
	}
	if len(st.docs["m-a"]) != 0 {
		t.Fatalf("nothing should be stored: %+v", st.docs)
	}

	// Oversized alone is not a retry.
	fetcher.errs = nil
	fetcher.bodies["https://cdn.example/a.srt"] = "plain words"
	if err := publishDocumentFeed(t, p, documentFeed); err != nil {
		t.Fatalf("oversized chapters must not force a retry: %v", err)
	}
	if _, ok := st.docs["m-a"][store.MediaDocumentChapters]; ok {
		t.Fatal("oversized chapters stored")
	}
}

func TestPublishDocumentsBudgetAndNoDeclaration(t *testing.T) {
	t.Parallel()
	var entries []store.SubscriptionEntry
	feed := `<rss xmlns:p="urn:test"><channel><title>F</title>`
	fetcher := &fakeDocumentFetcher{bodies: map[string]string{}}
	for i := range maxDocumentFetchesPerPoll + 2 {
		guid := fmt.Sprintf("g%d", i)
		u := fmt.Sprintf("https://cdn.example/%d.vtt", i)
		feed += fmt.Sprintf(`<item><guid>%s</guid><p:transcript url="%s"/></item>`, guid, u)
		fetcher.bodies[u] = "WEBVTT\n\n00:01.000 --> 00:02.000\nhi\n"
		entries = append(entries, store.SubscriptionEntry{GUID: guid, MediaID: store.MediaID("m-" + guid), PublishedAt: time.Unix(int64(i), 0)})
	}
	feed += `</channel></rss>`
	st := newFakeDocumentStore(entries...)
	p := documentPublisher(st, fetcher)
	if err := publishDocumentFeed(t, p, feed); !errors.Is(err, errDocumentsIncomplete) {
		t.Fatalf("budgeted-out poll = %v", err)
	}
	if len(fetcher.calls) != maxDocumentFetchesPerPoll || fetcher.calls[0] != fmt.Sprintf("https://cdn.example/%d.vtt", maxDocumentFetchesPerPoll+1) {
		t.Fatalf("fetches = %d, first %q (newest first)", len(fetcher.calls), fetcher.calls[0])
	}
	if err := publishDocumentFeed(t, p, feed); err != nil {
		t.Fatalf("second poll = %v", err)
	}

	bare := newFakeDocumentStore(store.SubscriptionEntry{GUID: "a", MediaID: "m-a"})
	bareFetcher := &fakeDocumentFetcher{}
	p = documentPublisher(bare, bareFetcher)
	p.extensions = plugin.ScraperExtensionsOf
	if err := publishDocumentFeed(t, p, documentFeed); err != nil || len(bareFetcher.calls) != 0 {
		t.Fatalf("no declaration fetched %v, err %v", bareFetcher.calls, err)
	}
}

func (f *fakeDocumentStore) MediaFields(_ context.Context, id store.MediaID, _ store.LibraryFilter) ([]store.MediaField, error) {
	return append([]store.MediaField(nil), f.fields[id]...), nil
}
func (f *fakeDocumentStore) UpsertMediaFieldsWithSource(_ context.Context, id store.MediaID, fields []store.MediaField, _ store.MutationSource) error {
	f.writes++
	for _, field := range fields {
		kept := f.fields[id][:0:0]
		for _, have := range f.fields[id] {
			if have.Name != field.Name {
				kept = append(kept, have)
			}
		}
		f.fields[id] = append(kept, field)
	}
	return nil
}

// TestPublishDocumentsPersistsFeedItemMediaFields is the CORE-3860 regression:
// the rss scraper's media.* item mappings land on each episode's Media.
func TestPublishDocumentsPersistsFeedItemMediaFields(t *testing.T) {
	t.Parallel()
	const feed = `<rss xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>Feed</title>
<item><guid>a</guid><title>A</title><pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate>
  <itunes:duration>01:02:03</itunes:duration><itunes:season>2</itunes:season><itunes:episode>4</itunes:episode></item>
<item><guid>b</guid><title>B</title><pubDate>Sun, 01 Jan 2006 15:04:05 GMT</pubDate></item>
</channel></rss>`
	bundle := plugin.Bundle{
		MediaFields: []plugin.FieldSpec{
			{Name: "date", Type: "date"}, {Name: "duration", Type: "number"},
			{Name: "season", Type: "number"}, {Name: "episode-number", Type: "number"},
		},
		Scrapers: []plugin.ScraperSpec{{
			ID: "feed", Kind: "rss",
			FieldMap: map[string]string{
				"title":                "item.title",
				"media.date":           "item.pubDate",
				"media.duration":       "item.itunes:duration",
				"media.season":         "item.itunes:season",
				"media.episode-number": "item.itunes:episode",
			},
			Transforms: map[string]string{"media.date": "date-from-rfc822", "media.duration": "seconds-from-clock"},
		}},
	}
	st := newFakeDocumentStore(
		store.SubscriptionEntry{GUID: "a", MediaID: "m-a", PublishedAt: time.Unix(200, 0)},
		store.SubscriptionEntry{GUID: "b", MediaID: "m-b", PublishedAt: time.Unix(100, 0)},
	)
	p := newSubscriptionDocuments(st, fakeBundles{bundle: bundle}, &fakeDocumentFetcher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for range 2 {
		if err := publishDocumentFeed(t, p, feed); err != nil {
			t.Fatal(err)
		}
	}
	byName := func(id store.MediaID) map[string]store.MediaField {
		out := map[string]store.MediaField{}
		for _, field := range st.fields[id] {
			out[field.Name] = field
		}
		return out
	}
	a := byName("m-a")
	if got := a["date"].Date.Format("2006-01-02"); got != "2006-01-02" || a["duration"].Number != 3723 || a["season"].Number != 2 || a["episode-number"].Number != 4 {
		t.Fatalf("episode a fields = %+v", st.fields["m-a"])
	}
	if b := byName("m-b"); len(b) != 1 || b["date"].Date.Format("2006-01-02") != "2006-01-01" {
		t.Fatalf("episode b fields = %+v", st.fields["m-b"])
	}
	if st.writes != 2 {
		t.Fatalf("writes = %d, want 2 (the second poll must not rewrite unchanged values)", st.writes)
	}
}
