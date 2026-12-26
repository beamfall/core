//go:build !beamfall_appstore

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/identify"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	books "github.com/beamfall/plugin-audiobook"
)

// bookCatalog serves the three providers the audiobook bundle searches, in
// their own response shapes, and records every request.
type bookCatalog struct {
	mu       sync.Mutex
	requests []string
	// search is the iTunes result list; the lookup answers from it by id.
	search []map[string]any
	// works maps an Open Library id query to the work it resolves to.
	works map[string]string
}

func (c *bookCatalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.requests = append(c.requests, r.URL.RequestURI())
	c.mu.Unlock()
	answer := func(body any) { _ = json.NewEncoder(w).Encode(body) }
	query := r.URL.Query()
	switch {
	case r.URL.Path == "/search":
		answer(map[string]any{"results": append([]map[string]any{}, c.search...)})
	case r.URL.Path == "/lookup":
		for _, book := range c.search {
			if book["collectionId"] == query.Get("id") {
				answer(map[string]any{"results": []any{book}})
				return
			}
		}
		answer(map[string]any{"results": []any{}})
	case r.URL.Path == "/search.json":
		key := "isbn:" + query.Get("isbn")
		if q := query.Get("q"); q != "" {
			key = q
		}
		docs := []any{}
		if work := c.works[key]; work != "" {
			docs = append(docs, map[string]any{"key": work})
		}
		answer(map[string]any{"docs": docs})
	case strings.HasPrefix(r.URL.Path, "/works/"):
		answer(map[string]any{"title": "Work " + strings.TrimSuffix(filepath.Base(r.URL.Path), ".json"), "description": "From the work record."})
	default:
		http.NotFound(w, r)
	}
}

func (c *bookCatalog) requested(prefix string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.requests, func(uri string) bool { return strings.HasPrefix(uri, prefix) })
}

// bookIdentifier runs scan's identification through the identify service.
type bookIdentifier struct {
	audiobookCoverIdentifier
	service  *identify.Service
	outcomes []identify.AutoOutcome
}

func (b *bookIdentifier) AutoIdentify(ctx context.Context, id store.MediaID, pluginID, fingerprint string, parsed scanpkg.ParsedMedia) error {
	outcome, err := b.service.AutoIdentify(ctx, id, pluginID, fingerprint, parsed)
	b.outcomes = append(b.outcomes, outcome)
	return err
}

// taggedProber reports the same embedded tags for every file.
type taggedProber map[string]string

func (p taggedProber) Probe(context.Context, string) (ffmpeg.Probe, error) {
	return ffmpeg.Probe{AudioCodec: "aac", DurationSeconds: 60, Tags: p}, nil
}

// identifyScannedBook scans one book through the registered audiobook hooks
// and the compiled bundle's scrapers, served by catalog, and returns the
// identification outcome with the stored Media.
func identifyScannedBook(t *testing.T, catalog *bookCatalog, tags map[string]string, folder string, sidecar string) (identify.AutoOutcome, store.Media, bool) {
	t.Helper()
	ctx := t.Context()
	server := httptest.NewServer(catalog)
	t.Cleanup(server.Close)
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Books", false, books.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := filepath.Join(root, folder, "book.m4b")
	writeSidecarFixture(t, path, "fixture audio")
	// An old file needs no settling wait.
	settled := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, settled, settled); err != nil {
		t.Fatal(err)
	}
	if sidecar != "" {
		writeSidecarFixture(t, filepath.Join(root, folder, "metadata.json"), sidecar)
	}

	bundle := books.Bundle()
	bundle.Scrapers = slices.Clone(bundle.Scrapers)
	for i := range bundle.Scrapers {
		bundle.Scrapers[i].Endpoint = server.URL
		bundle.Scrapers[i].MinRequestIntervalMS = 0
	}
	hooks := firstPartyHooks()
	service := identify.NewService(scrape.New(scrape.WithInsecureLoopback()), absoluteBundles{books.PluginID: bundle}, st)
	service.SetEntities(st)
	service.SetAutoStores(st, st)
	service.SetExternalIDStore(st)
	service.SetProviderIDSource(app.NewProviderIDSource(st, hooks.IdentifyScorers))
	if hook, ok := hooks.IdentifyScorers[books.PluginID]; ok {
		service.RegisterScorer(books.PluginID, hook.Scorer, hook.Threshold)
		service.SetCandidateScorerSource(books.PluginID, hook.CandidateScorers)
	}
	identifier := &bookIdentifier{service: service}
	if _, err := scanpkg.Scan(ctx, st, taggedProber(tags), nil, hooks.Parsers, nil, identifier,
		scanpkg.Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	files, err := st.MediaFilesForLibrary(ctx, lib.ID)
	if err != nil || len(files) != 1 || len(identifier.outcomes) != 1 {
		t.Fatalf("scan left %d files and %d outcomes, %v; want one of each", len(files), len(identifier.outcomes), err)
	}
	media, err := st.Media(ctx, files[0].MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	unmatched, err := st.IsUnmatched(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	return identifier.outcomes[0], media, unmatched
}

func earthsea(id, author string) map[string]any {
	return map[string]any{
		"collectionId": id, "collectionName": "A Wizard of Earthsea", "artistName": author,
		"description": "A boy learns magic.", "releaseDate": "1968-11-01T00:00:00Z",
	}
}

var earthseaTags = map[string]string{"album": "A Wizard of Earthsea", "album_artist": "Ursula K. Le Guin"}

// CORE-5110: scanning a book identifies it through the registered scorer when
// the title and author are clear, and leaves it in the Unmatched queue when
// they are not.
func TestAudiobookScanIdentifiesClearMatchesOnly(t *testing.T) {
	for _, tc := range []struct {
		name    string
		search  []map[string]any
		applied bool
	}{
		{"title and author", []map[string]any{earthsea("2", "Someone Else"), earthsea("1", "Ursula K. Le Guin")}, true},
		{"same title by another author", []map[string]any{earthsea("2", "Someone Else")}, false},
		{"two equal records", []map[string]any{earthsea("1", "Ursula K. Le Guin"), earthsea("3", "Ursula K. Le Guin")}, false},
		{"no candidate", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, media, unmatched := identifyScannedBook(t, &bookCatalog{search: tc.search}, earthseaTags, "Le Guin/A Wizard of Earthsea", "")
			if outcome.Applied != tc.applied || outcome.Queued == tc.applied || unmatched == tc.applied {
				t.Fatalf("outcome = %+v, unmatched = %v; want applied %v, else queued", outcome, unmatched, tc.applied)
			}
			if tc.applied != (media.Summary == "A boy learns magic.") {
				t.Fatalf("summary = %q with applied = %v", media.Summary, outcome.Applied)
			}
		})
	}
}

// CORE-5110: a title alone, a shared first name, a relative or a longer title is
// not a clear match, so the book is left for review; how a name is written or an
// edition note does not stand in the way of one.
func TestAudiobookScanLeavesDoubtfulMatchesForReview(t *testing.T) {
	tags := func(title, author string) map[string]string {
		return map[string]string{"album": title, "album_artist": author}
	}
	for _, tc := range []struct {
		name          string
		tags          map[string]string
		title, author string
		applied       bool
	}{
		{"no author on disk", nil, "A Wizard of Earthsea", "Someone Else", false},
		{"no author in the record", earthseaTags, "A Wizard of Earthsea", "", false},
		{"shared first name", tags("The Return", "John Smith"), "The Return", "John Grisham", false},
		{"shared first name, surname first", tags("The Return", "Smith, John"), "The Return", "John Grisham", false},
		{"shared surname", tags("Dune", "Frank Herbert"), "Dune", "Brian Herbert", false},
		{"a sequel", tags("Dune", "Frank Herbert"), "Dune Messiah", "Frank Herbert", false},
		{"edition note", tags("Dune", "Frank Herbert"), "Dune (Unabridged)", "Frank Herbert", true},
		{"surname first", tags("Dune", "Herbert, Frank"), "Dune", "Frank Herbert", true},
		{"compound surname first", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "Ursula K. Le Guin", true},
		{"compound surname first reversed", tags("A Wizard of Earthsea", "Ursula K. Le Guin"), "A Wizard of Earthsea", "Le Guin, Ursula K.", true},
		{"compound surname first initials", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "U. K. Le Guin", true},
		{"compound surname first without middle", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "Ursula Le Guin", true},
		{"compound surname first wrong first name", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "Brian Le Guin", false},
		{"compound surname first wrong middle initial", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "Ursula M. Le Guin", false},
		{"compound surname first wrong surname", tags("A Wizard of Earthsea", "Le Guin, Ursula K."), "A Wizard of Earthsea", "Ursula K. Smith", false},
		{"multi-author with compound surname", tags("A Wizard of Earthsea", "Le Guin, Ursula K.; Neil Gaiman"), "A Wizard of Earthsea", "Ursula K. Le Guin", true},
		{"multi-author comma mismatch crossed", tags("Good Omens", "Terry Pratchett, Neil Gaiman"), "Good Omens", "Neil Pratchett", false},
		{"one of two authors", tags("Good Omens", "Terry Pratchett, Neil Gaiman"), "Good Omens", "Neil Gaiman & Terry Pratchett", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := earthsea("1", tc.author)
			record["collectionName"] = tc.title
			outcome, media, unmatched := identifyScannedBook(t, &bookCatalog{search: []map[string]any{record}}, tc.tags, "x/A Wizard of Earthsea", "")
			if outcome.Applied != tc.applied || unmatched == tc.applied {
				t.Fatalf("outcome = %+v, unmatched = %v, title %q; want applied %v, else queued", outcome, unmatched, media.Title, tc.applied)
			}
		})
	}
}

// CORE-5110: an ISBN or ASIN in the tags, a sidecar or the folder name is
// resolved to the provider's own record, applied through that provider's
// scraper with no search, and recorded under that record's ID.
func TestAudiobookScanResolvesISBNAndASIN(t *testing.T) {
	const isbn, asin = "9780547722023", "B008FRJ1ZY"
	const isbnWork, asinWork = "/works/OL1W", "/works/OL2W"
	works := map[string]string{"isbn:" + isbn: isbnWork, "id_amazon:" + asin: asinWork,
		"isbn:9780140328721": "/works/OL3W", "id_amazon:B001ABCDE2": "/works/OL4W"}
	withTag := func(name, value string) map[string]string {
		return map[string]string{"album": "A Wizard of Earthsea", "album_artist": "Ursula K. Le Guin", name: value}
	}
	const plain = "Le Guin/A Wizard of Earthsea"
	for _, tc := range []struct {
		name, folder, sidecar string
		tags                  map[string]string
		title, source         string
	}{
		{"ISBN tag", plain, "", withTag("isbn", "978-0-547-72202-3"), "Work OL1W", "hint:tag"},
		{"ASIN tag", plain, "", withTag("asin", asin), "Work OL2W", "hint:tag"},
		{"ISBN sidecar", plain, `{"isbn":"` + isbn + `"}`, earthseaTags, "Work OL1W", "hint:sidecar"},
		{"ASIN sidecar", plain, `{"asin":"` + asin + `"}`, earthseaTags, "Work OL2W", "hint:sidecar"},
		{"sidecar before tag", plain, `{"asin":"` + asin + `"}`, withTag("isbn", isbn), "Work OL2W", "hint:sidecar"},
		{"ISBN tag before folder", plain + " [9780140328721]", "", withTag("isbn", isbn), "Work OL1W", "hint:tag"},
		{"ASIN tag before folder", plain + " [B001ABCDE2]", "", withTag("asin", asin), "Work OL2W", "hint:tag"},
		{"ISBN sidecar before tag and folder", plain + " [9780140328721]", `{"isbn":"` + isbn + `"}`, withTag("isbn", "9780140328721"), "Work OL1W", "hint:sidecar"},
		{"ASIN folder", plain + " [B001ABCDE2]", "", earthseaTags, "Work OL4W", "hint:filename"},
		{"ISBN folder", plain + " [" + isbn + "]", "", earthseaTags, "Work OL1W", "hint:filename"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &bookCatalog{works: works}
			outcome, media, unmatched := identifyScannedBook(t, catalog, tc.tags, tc.folder, tc.sidecar)
			if !outcome.Applied || outcome.ScraperID != "open-library" || outcome.MatchSource != tc.source || unmatched {
				t.Fatalf("outcome = %+v, unmatched = %v; want applied by open-library from %s", outcome, unmatched, tc.source)
			}
			if media.Title != tc.title || media.Summary != "From the work record." {
				t.Fatalf("Media = %q, %q; want the work record %q", media.Title, media.Summary, tc.title)
			}
			if catalog.requested("/search?") {
				t.Fatalf("a resolved ID still searched: %v", catalog.requests)
			}
		})
	}

	// An ID no provider knows, or one that is no ISBN, falls back to search.
	for name, value := range map[string]string{"unknown": "9780306406157", "malformed": "title:anything"} {
		t.Run(name+" ISBN searches", func(t *testing.T) {
			catalog := &bookCatalog{works: works, search: []map[string]any{earthsea("1", "Ursula K. Le Guin")}}
			outcome, _, _ := identifyScannedBook(t, catalog, withTag("isbn", value), plain, "")
			if !outcome.Applied || outcome.MatchSource != identify.MatchSourceSearch {
				t.Fatalf("outcome = %+v, want a search match", outcome)
			}
			if name == "malformed" && catalog.requested("/search.json") {
				t.Fatalf("a malformed ISBN reached a provider: %v", catalog.requests)
			}
		})
	}
}

// CORE-5110: a book scanned before the scorer existed has no Unmatched row, so
// the next rescan retries it; that retry must read the tags.
func TestAudiobookScanParserReadsTagsOnRetry(t *testing.T) {
	if _, ok := firstPartyHooks().Parsers[books.PluginID].(interface{ ReadsEmbeddedTags() }); !ok {
		t.Fatal("a rescan would retry a book without its embedded tags")
	}
}

func TestAudiobookDirectLookupDifferentTagAndFolder(t *testing.T) {
	parsed := identify.ParsedMedia{Hints: map[string]string{"isbn": "9780547722023", "asin": "B008FRJ1ZY"}, ProviderIDs: map[string]string{"isbn": "9780140328721", "asin": "B001ABCDE2"}}
	sources := bookProviderIDs(filepath.Join(t.TempDir(), "book.m4b"), parsed)
	for _, source := range sources {
		if source.Source == "tag" && source.IDs["isbn"] == parsed.Hints["isbn"] && source.IDs["asin"] == parsed.Hints["asin"] {
			return
		}
	}
	t.Fatalf("missing embedded IDs: %+v", sources)
}
