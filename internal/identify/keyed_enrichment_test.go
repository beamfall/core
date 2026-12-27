package identify

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const keyedPlugin = "enrich-fixture"

// keyedJobStore is the real catalog with the job lease and checkpoint writes
// stubbed: the handler runs outside the job runner.
type keyedJobStore struct{ *store.Store }

func (keyedJobStore) RenewJobLease(context.Context, store.JobID, string, time.Time) (time.Time, error) {
	return time.Now().Add(time.Minute), nil
}

func (keyedJobStore) UpdateJobCheckpoint(context.Context, store.JobID, string, []byte, store.JobProgress, time.Time) error {
	return nil
}

// fixtureSecrets reports an absent secret as the server's secret files do.
type fixtureSecrets map[string]string

func (s fixtureSecrets) Secret(ref string) (string, error) {
	if secret, ok := s[ref]; ok {
		return secret, nil
	}
	return "", fmt.Errorf("secret %q: %w", ref, fs.ErrNotExist)
}

// keyedProvider is a fake image provider: lookup documents by key under
// /v3/<kind>/<key>, images under /img/. It counts every request by path.
type keyedProvider struct {
	*httptest.Server
	mu       sync.Mutex
	requests map[string]int
	queries  []string
}

func newKeyedProvider(t *testing.T) *keyedProvider {
	p := &keyedProvider{requests: map[string]int{}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.requests[r.URL.Path]++
		p.queries = append(p.queries, r.URL.RawQuery)
		p.mu.Unlock()
		if name, ok := strings.CutPrefix(r.URL.Path, "/img/"); ok {
			// The image body names its fixture path, so a test can tell
			// which provider image landed in a slot.
			_, _ = w.Write([]byte("image /img/" + name)) // #nosec G705 -- test fixture image bytes, never rendered as HTML.
			return
		}
		switch r.URL.Path {
		case "/v3/music/mbid-1":
			fmt.Fprintf(w, `{"name": "Artist", "country": "GB",
				"artistthumb": [{"url": "/img/a/thumb.jpg"}],
				"artistbackground": [{"url": "/img/a/background.jpg"}],
				"hdmusiclogo": [{"url": "/img/a/logo.png"}]}`)
		case "/v3/photos/mbid-1":
			fmt.Fprint(w, `{"photo": "/img/b/photo.jpg"}`)
		case "/v3/tv/81189":
			fmt.Fprint(w, `{"tvbanner": [{"url": "/img/c/banner.jpg"}], "clearart": [{"url": "/img/c/clearart.png"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *keyedProvider) count(prefix string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for path, c := range p.requests {
		if strings.HasPrefix(path, prefix) {
			n += c
		}
	}
	return n
}

func keyedEnricher(endpoint, id, kind, key, lookup string, rank int, artworkMap, fieldMap map[string]string) KeyedEnricher {
	return KeyedEnricher{
		PluginID: keyedPlugin,
		Spec: plugin.ScraperSpec{
			ID: id, Kind: "http-json", Endpoint: endpoint,
			AuthRef: id + "-project", AuthStyle: "query:api_key", OptionalAuth: true,
			ClientAuth:     &plugin.ClientAuthSpec{AuthRef: id + "-client", AuthStyle: "query:client_key"},
			LookupTemplate: lookup, ArtworkBaseURL: endpoint,
			EntityEnrichment: &plugin.EntityEnrichmentSpec{
				Kind: kind, KeyField: key, FieldMap: fieldMap, ArtworkMap: artworkMap, ArtworkPrecedence: rank,
			},
		},
		FieldTypes: map[string]string{"musicbrainz-id": "text", "country": "text", "tvdb-id": "number"},
	}
}

// TestKeyedEnrichmentFillsSlotsInPrecedence (CORE-4265) runs entity-keyed
// enrichers through the enrichment job against a fake provider: an artist
// gains poster, backdrop and logo plus an absent field, a ranked enricher
// beats an unranked one whatever the run order, a locked local slot and
// identification artwork beat the unranked fallback, a show container is
// enriched the same way by a numeric key, an enricher without its key is
// skipped without failing, and a rescan before the refresh interval makes no
// request at all.
func TestKeyedEnrichmentFillsSlotsInPrecedence(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	provider := newKeyedProvider(t)
	engine := scrape.New(scrape.WithInsecureLoopback(), scrape.WithCredentials(fixtureSecrets{
		"images-project": "project-key", "images-client": "personal-key",
		"photos-project": "project-key", "shows-project": "project-key",
	}))

	lib, err := st.CreateLibrary(ctx, "Fixture", false, keyedPlugin, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.Entity{
		{ID: "artist-1", LibraryID: lib.ID, Kind: "artist", Title: "Artist",
			Fields: []store.EntityField{{Name: "musicbrainz-id", Type: store.EntityFieldText, Text: "mbid-1"}}},
		{ID: "artist-unknown", LibraryID: lib.ID, Kind: "artist", Title: "Unknown",
			Fields: []store.EntityField{{Name: "musicbrainz-id", Type: store.EntityFieldText, Text: "mbid-404"}}},
		{ID: "artist-unkeyed", LibraryID: lib.ID, Kind: "artist", Title: "Unkeyed"},
		{ID: "show-1", LibraryID: lib.ID, Kind: "show", Title: "Show",
			Fields: []store.EntityField{{Name: "tvdb-id", Type: store.EntityFieldNumber, Number: 81189}}},
	} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	// Local artist-folder art is locked (CORE-4264); identification already
	// filled the show's banner.
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "fanart.jpg")
	if err := os.WriteFile(local, jpegBytes.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := art.ImportEntityLocalArtwork(ctx, "artist-1", artwork.SlotBackdrop, filepath.Dir(local), local); err != nil {
		t.Fatal(err)
	}
	if err := art.ImportEntityArtwork(ctx, "show-1", artwork.SlotBanner, []byte("identified banner")); err != nil {
		t.Fatal(err)
	}

	images := keyedEnricher(provider.URL, "images", "artist", "musicbrainz-id", "/v3/music/{id}", 0,
		map[string]string{"poster": "artistthumb.0.url", "backdrop": "artistbackground.0.url", "logo": "hdmusiclogo.0.url"},
		map[string]string{"country": "country", "musicbrainz-id": "name"})
	photos := keyedEnricher(provider.URL, "photos", "artist", "musicbrainz-id", "/v3/photos/{id}", 1,
		map[string]string{"poster": "photo"}, nil)
	shows := keyedEnricher(provider.URL, "shows", "show", "tvdb-id", "/v3/tv/{id}", 0,
		map[string]string{"banner": "tvbanner.0.url", "clearart": "clearart.0.url"}, nil)
	keyless := keyedEnricher(provider.URL, "keyless", "artist", "musicbrainz-id", "/v3/keyless/{id}", 2,
		map[string]string{"thumb": "photo"}, nil)
	// The unranked enricher runs first: the ranked one must still win.
	passes := KeyedEnrichmentPasses(st, engine, engine, art, []KeyedEnricher{images, keyless, photos, shows}, nil)
	run := func() {
		t.Helper()
		handler := EnrichmentHandler(keyedJobStore{st}, engine, nil, nil, passes...)
		if _, err := handler(ctx, store.Job{ID: "job", LeaseOwner: "owner"}); err != nil {
			t.Fatalf("enrichment handler: %v", err)
		}
	}
	run()

	slot := func(id store.EntityID, slot string) string {
		t.Helper()
		data, err := os.ReadFile(art.EntityArtworkPath(id, slot))
		if err != nil {
			return ""
		}
		return string(data)
	}
	for _, check := range []struct {
		id         store.EntityID
		slot, want string
	}{
		{"artist-1", artwork.SlotPoster, "image /img/b/photo.jpg"},
		{"artist-1", artwork.SlotLogo, "image /img/a/logo.png"},
		{"artist-1", artwork.SlotBackdrop, jpegBytes.String()},
		{"show-1", artwork.SlotBanner, "identified banner"},
		{"show-1", artwork.SlotClearart, "image /img/c/clearart.png"},
	} {
		if got := slot(check.id, check.slot); got != check.want {
			t.Errorf("%s %s = %q, want %q", check.id, check.slot, got, check.want)
		}
	}
	if got := provider.count("/img/a/background.jpg") + provider.count("/img/c/banner.jpg"); got != 0 {
		t.Errorf("fetched %d images for slots the precedence refused, want none", got)
	}
	if due, err := passes[1].Due(ctx, "", time.Now(), 10); err != nil || len(due) != 0 {
		t.Errorf("keyless enricher due = %v, %v; want it skipped whole", due, err)
	}
	if got := provider.count("/v3/keyless/"); got != 0 {
		t.Errorf("an enricher without its key made %d requests", got)
	}
	if got := provider.count("/v3/music/mbid-404"); got != 1 {
		t.Errorf("unknown key lookups = %d, want 1", got)
	}
	sawClientKey := false
	for _, query := range provider.queries {
		if strings.Contains(query, "client_key=personal-key") && strings.Contains(query, "api_key=project-key") {
			sawClientKey = true
		}
	}
	if !sawClientKey {
		t.Errorf("no lookup carried both the project and the personal key: %v", provider.queries)
	}
	artist, err := st.Entity(ctx, "artist-1", serverFilter)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{}
	for _, field := range artist.Fields {
		fields[field.Name] = field.Text
	}
	if fields["country"] != "GB" || fields["musicbrainz-id"] != "mbid-1" || artist.Title != "Artist" {
		t.Errorf("artist = %q %v, want the country added and the key and title kept", artist.Title, fields)
	}

	// A rescan before the refresh interval makes no request at all.
	before := provider.count("/")
	run()
	if got := provider.count("/") - before; got != 0 {
		t.Fatalf("a rescan with no refresh due made %d requests", got)
	}

	// Once the refresh is due the lookups run again, but an image whose URL
	// did not change is not fetched again.
	old := time.Now().Add(-KeyedEnrichmentRefreshAfter - time.Hour)
	for _, enricher := range []KeyedEnricher{images, photos} {
		if err := st.RecordEntityEnrichment(ctx, "artist-1", enricher.RecordKey(), true, old); err != nil {
			t.Fatal(err)
		}
	}
	lookups, fetched := provider.count("/v3/"), provider.count("/img/")
	run()
	if got := provider.count("/v3/") - lookups; got != 2 {
		t.Errorf("refresh lookups = %d, want 2", got)
	}
	if got := provider.count("/img/") - fetched; got != 0 {
		t.Errorf("refresh fetched %d unchanged images, want none", got)
	}
}

// TestKeyedEnrichmentStopsOnRejectedKey (CORE-4265): a provider that rejects
// the key ends that enricher's pass without recording the Entities, so they
// run again once the key is fixed, and the job itself succeeds.
func TestKeyedEnrichmentStopsOnRejectedKey(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	art := artwork.NewService(st, nil, dataDir)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		http.Error(w, "invalid key", http.StatusUnauthorized)
	}))
	defer server.Close()
	engine := scrape.New(scrape.WithInsecureLoopback(), scrape.WithCredentials(fixtureSecrets{"images-project": "bad"}))
	lib, err := st.CreateLibrary(ctx, "Fixture", false, keyedPlugin, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []store.EntityID{"artist-a", "artist-b"} {
		if err := st.UpsertEntity(ctx, store.Entity{ID: id, LibraryID: lib.ID, Kind: "artist", Title: string(id),
			Fields: []store.EntityField{{Name: "musicbrainz-id", Type: store.EntityFieldText, Text: string(id)}}}); err != nil {
			t.Fatal(err)
		}
	}
	images := keyedEnricher(server.URL, "images", "artist", "musicbrainz-id", "/v3/music/{id}", 0,
		map[string]string{"poster": "thumb"}, nil)
	handler := EnrichmentHandler(keyedJobStore{st}, engine, nil, nil,
		KeyedEnrichmentPasses(st, engine, engine, art, []KeyedEnricher{images}, nil)...)
	result, err := handler(ctx, store.Job{ID: "job", LeaseOwner: "owner"})
	if err != nil || result.Checkpoint != nil || !result.RunAfter.IsZero() {
		t.Fatalf("handler = %+v, %v; want a finished job", result, err)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want the pass stopped after the first rejection", requests)
	}
	due, err := st.EntitiesDueForKeyedEnrichment(ctx, keyedPlugin, "artist", "musicbrainz-id", images.RecordKey(), "",
		time.Now().Add(-EnrichmentRetryAfter), time.Now().Add(-KeyedEnrichmentRefreshAfter), 10)
	if err != nil || len(due) != 2 {
		t.Errorf("due after a rejected key = %v, %v; want both artists still due", due, err)
	}
}
