package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/beamfall/core/internal/graph"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// TestFeedPreviewPlaysWithoutSubscription is the CORE-3672 integration test:
// a previewed item streams through proxy-tee, no Subscription row is created,
// and a private address is still refused by the egress guard.
func TestFeedPreviewPlaysWithoutSubscription(t *testing.T) {
	const body = "PREVIEW-ENCLOSURE-AUDIO-BYTES-0123456789"

	prevScrape := newScrapeEngine
	newScrapeEngine = func(opts ...scrape.Option) *scrape.Engine {
		return scrape.New(append([]scrape.Option{scrape.WithInsecureLoopback()}, opts...)...)
	}
	t.Cleanup(func() { newScrapeEngine = prevScrape })

	var origin *httptest.Server
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Preview Feed</title><itunes:author>Studio</itunes:author><description><![CDATA[<p>About <b>this</b> show.</p><img src="https://example.org/x">]]></description>`+
				`<item><title>First</title><guid>guid-1</guid><enclosure url="%s/files/one.mp3" type="audio/mpeg" length="%d"/></item>`+
				`</channel></rss>`, origin.URL, len(body))
		case "/files/one.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			http.ServeContent(w, r, "one.mp3", time.Unix(0, 0), strings.NewReader(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(origin.Close)

	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })

	authorize := func(req *http.Request) {
		req.Header.Set("X-Beamfall-Session", "session-manager")
		req.Header.Set("X-Beamfall-Device", "device-mac")
		req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
	}
	preview := func(feedURL, entryID string) (data struct {
		PreviewFeed struct {
			Author, Description string
			EntryCount          int
			Title               string `json:"title"`
			MediaID             string `json:"mediaID"`
			Entries             []struct {
				EntryID string `json:"entryID"`
				Title   string `json:"title"`
			} `json:"entries"`
		} `json:"previewFeed"`
	}, errs []json.RawMessage) {
		t.Helper()
		vars := map[string]any{"feedURL": feedURL, "libraryID": "library-local"}
		if entryID != "" {
			vars["entryID"] = entryID
		}
		raw, _ := json.Marshal(map[string]any{
			"query": `mutation($feedURL: String!, $libraryID: String, $entryID: String) {
				previewFeed(feedURL: $feedURL, libraryID: $libraryID, entryID: $entryID) { title author description entryCount mediaID entries { entryID title } }
			}`,
			"variables": vars,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		authorize(req)
		rec := httptest.NewRecorder()
		beamfall.Handler().ServeHTTP(rec, req)
		var out struct {
			Data   json.RawMessage   `json:"data"`
			Errors []json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		if len(out.Data) > 0 {
			_ = json.Unmarshal(out.Data, &data)
		}
		return data, out.Errors
	}

	listing, errs := preview(origin.URL+"/feed.xml", "")
	if len(errs) != 0 || len(listing.PreviewFeed.Entries) != 1 || listing.PreviewFeed.Author != "Studio" || listing.PreviewFeed.Description != "About this show." || listing.PreviewFeed.EntryCount != 1 {
		t.Fatalf("listing = %+v errors %s", listing, errs)
	}
	picked, errs := preview(origin.URL+"/feed.xml", listing.PreviewFeed.Entries[0].EntryID)
	if len(errs) != 0 || picked.PreviewFeed.MediaID == "" {
		t.Fatalf("pick = %+v errors %s", picked, errs)
	}

	id := store.MediaID(picked.PreviewFeed.MediaID)
	ctx := t.Context()
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if _, ok := beamfall.feedPreviews.PreviewStreamForMedia(ctx, "other", id); ok {
		t.Fatal("another profile used a live preview")
	}
	sourcePath := filepath.Join(cfg.DataDir, "queued-preview-sources", string(id))
	if _, err := os.Stat(sourcePath); !os.IsNotExist(err) {
		t.Fatal("unqueued preview persisted")
	}
	auth := store.QueueWriteAuthorization{ProfileID: "profile-default", SessionID: "session-manager", Filter: filter, Now: time.Now, ResolveCertification: func([]store.ProfileCertificationCeiling) []store.CertificationConstraint { return nil }}
	if _, err := beamfall.store.QueueAddMany(ctx, auth, []store.MediaID{id}, store.QueueEnd); err != nil {
		t.Fatal(err)
	}
	if stat, err := os.Stat(sourcePath); err != nil || stat.Mode().Perm() != 0600 {
		t.Fatalf("private source: %v %v", stat, err)
	}
	later := time.Now().Add(48 * time.Hour)
	beamfall.feedPreviews.now = func() time.Time { return later }
	if err := beamfall.feedPreviews.admit(ctx, "other", "other"); err != nil {
		t.Fatal(err)
	}
	if n, err := beamfall.store.TrashExpiredPreviewMedia(ctx, later.Add(-store.PreviewMediaTTL), later); err != nil || n != 0 {
		t.Fatalf("queued expiry: %d %v", n, err)
	}
	if err := beamfall.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	beamfall = reopened
	if _, ok := beamfall.feedPreviews.PreviewStreamForMedia(ctx, "other", id); ok {
		t.Fatal("restored another profile's source")
	}
	infoPayload, _ := json.Marshal(map[string]any{
		"mediaID": picked.PreviewFeed.MediaID,
		"capabilityProfile": map[string]any{
			"client": "core-3672-test", "containers": []string{"mp3"}, "directCodecs": []string{"mp3"},
		},
	})
	infoReq := httptest.NewRequest(http.MethodPost, "/api/playback-info", bytes.NewReader(infoPayload))
	infoReq.Header.Set("Content-Type", "application/json")
	authorize(infoReq)
	infoRec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(infoRec, infoReq)
	var info playback.InfoResponse
	if err := json.Unmarshal(infoRec.Body.Bytes(), &info); err != nil || info.Decision != "direct-play" || len(info.Streams) != 1 {
		t.Fatalf("playback-info = %d %s (%v)", infoRec.Code, infoRec.Body.String(), err)
	}
	proxyRec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(proxyRec, httptest.NewRequest(http.MethodGet, info.Streams[0].URL, nil))
	if proxyRec.Code != http.StatusOK || proxyRec.Body.String() != body {
		t.Fatalf("proxy = %d %q, want %q", proxyRec.Code, proxyRec.Body.String(), body)
	}

	subs, err := beamfall.store.Subscriptions(t.Context(), "library-local")
	if err != nil || len(subs) != 0 {
		t.Fatalf("subscriptions after preview = %+v, %v; want none", subs, err)
	}

	if err := beamfall.store.QueueRemove(ctx, "profile-default", id, filter); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sourcePath); !os.IsNotExist(err) {
		t.Fatal("removed queue source still present")
	}
	// Progress made on the preview carries to the catalogue Media on follow.
	resume := true
	previewMedia := store.MediaID(picked.PreviewFeed.MediaID)
	if err := beamfall.store.UpsertPlaybackProgress(t.Context(), store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: previewMedia, PositionSeconds: 17, DurationSeconds: 40,
	}, false, store.ResumePolicy{Class: store.MediaClassAudio, Override: &resume}); err != nil {
		t.Fatalf("UpsertPlaybackProgress: %v", err)
	}
	sub, err := beamfall.store.AddSubscription(t.Context(), store.Subscription{
		LibraryID: "library-local", FeedURL: origin.URL + "/feed.xml", Root: t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	pollJob, err := ingest.NewPollJob(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := beamfall.store.EnqueueJob(t.Context(), pollJob); err != nil {
		t.Fatal(err)
	}
	if _, err := beamfall.RunPendingJobs(t.Context()); err != nil {
		t.Fatalf("RunPendingJobs: %v", err)
	}
	entries, err := beamfall.store.SubscriptionEntries(t.Context(), sub.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	// Following promotes the item: the catalogue Media is browsable, the preview row is not.
	browse, err := beamfall.store.LibraryBrowse(t.Context(), store.LibraryFilter{AllLibraries: true, Revealed: true},
		store.LibraryBrowseQuery{LibraryID: "library-local", ProfileID: "profile-default", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	var sawEntry, sawPreview bool
	for _, item := range browse.Items {
		sawEntry = sawEntry || item.ID == entries[0].MediaID
		sawPreview = sawPreview || item.ID == previewMedia
	}
	if !sawEntry || sawPreview {
		t.Fatalf("library after follow: entry listed=%v preview listed=%v", sawEntry, sawPreview)
	}
	got, ok, err := beamfall.store.PlaybackProgressFor(t.Context(), "profile-default", entries[0].MediaID)
	if err != nil || !ok || got.PositionSeconds != 17 {
		t.Fatalf("adopted progress = %+v ok=%v err=%v; want position 17", got, ok, err)
	}
}

// TestFeedPreviewRefusesPrivateAddress runs with the production egress guard.
func TestFeedPreviewRefusesPrivateAddress(t *testing.T) {
	var hit bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		http.NotFound(w, nil)
	}))
	t.Cleanup(origin.Close)

	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })

	raw, _ := json.Marshal(map[string]any{
		"query":     `mutation($u: String!) { previewFeed(feedURL: $u, libraryID: "library-local") { title } }`,
		"variables": map[string]any{"u": origin.URL + "/feed.xml"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Beamfall-Session", "session-manager")
	req.Header.Set("X-Beamfall-Device", "device-mac")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
	rec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"errors"`) || hit {
		t.Fatalf("private preview not refused (origin hit=%v): %s", hit, rec.Body.String())
	}
	subs, _ := beamfall.store.Subscriptions(t.Context(), "library-local")
	if len(subs) != 0 {
		t.Fatalf("subscriptions = %+v", subs)
	}
}

// TestFeedPreviewAdmissionReuseAndRetire covers CORE-3672 admission limits:
// distinct selections past the per-profile cap are refused without creating
// rows or slots, the same entry reuses one row, and expiry retires the slot
// and trashes the unused row.
func TestFeedPreviewAdmissionReuseAndRetire(t *testing.T) {
	prevScrape := newScrapeEngine
	newScrapeEngine = func(opts ...scrape.Option) *scrape.Engine {
		return scrape.New(append([]scrape.Option{scrape.WithInsecureLoopback()}, opts...)...)
	}
	t.Cleanup(func() { newScrapeEngine = prevScrape })

	const total = previewOwnerCap + 2
	var origin *httptest.Server
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/feed.xml" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		var items strings.Builder
		for i := 0; i < total; i++ {
			fmt.Fprintf(&items, `<item><title>Ep %d</title><guid>guid-%d</guid><enclosure url="%s/files/%d.mp3" type="audio/mpeg" length="10"/></item>`, i, i, origin.URL, i)
		}
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Many</title>%s</channel></rss>`, items.String())
	}))
	t.Cleanup(origin.Close)

	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })

	feedURL := origin.URL + "/feed.xml"
	pick := func(i int) (store.MediaID, error) {
		listing, err := beamfall.feedPreviews.PreviewFeed(t.Context(), "profile-default", "library-local", feedURL, store.PreviewEntryID(fmt.Sprintf("guid-%d", i)), 50)
		return listing.MediaID, err
	}
	rowExists := func(id store.MediaID) bool {
		_, err := beamfall.store.Media(t.Context(), id, store.LibraryFilter{AllLibraries: true, Revealed: true})
		return err == nil
	}

	var ids []store.MediaID
	for i := 0; i < previewOwnerCap; i++ {
		id, err := pick(i)
		if err != nil {
			t.Fatalf("pick %d: %v", i, err)
		}
		ids = append(ids, id)
	}
	again, err := pick(0)
	if err != nil || again != ids[0] {
		t.Fatalf("same entry again = %q, %v; want reuse of %q", again, err, ids[0])
	}
	refusedID := store.ProvisionalMediaID("library-local", store.PreviewStreamKey(feedURL, fmt.Sprintf("guid-%d", previewOwnerCap)))
	if _, err := pick(previewOwnerCap); !errors.Is(err, graph.ErrPreviewLimit) {
		t.Fatalf("pick past the cap = %v; want ErrPreviewLimit", err)
	}
	if rowExists(refusedID) || beamfall.proxyTee.Registered(refusedID) {
		t.Fatal("a refused preview created a row or a proxy slot")
	}
	if got := len(beamfall.feedPreviews.streams); got != previewOwnerCap {
		t.Fatalf("live previews = %d, want %d", got, previewOwnerCap)
	}

	// Expiry: after the TTL the next admission retires slots and trashes rows.
	later := time.Now().Add(previewStreamTTL + time.Minute)
	beamfall.feedPreviews.now = func() time.Time { return later }
	if _, err := pick(previewOwnerCap); err != nil {
		t.Fatalf("pick after expiry: %v", err)
	}
	for _, id := range ids {
		if beamfall.proxyTee.Registered(id) {
			t.Fatalf("expired preview %s kept its proxy slot", id)
		}
		if rowExists(id) {
			t.Fatalf("expired preview %s kept its Media row", id)
		}
	}
}

func TestFeedPreviewRateLimit(t *testing.T) {
	now := time.Now()
	p := &feedPreviewer{now: func() time.Time { return now }, streams: map[store.MediaID]previewStreamEntry{}, starts: map[string][]time.Time{}}
	for i := 0; i < previewRateMax; i++ {
		id := store.MediaID(fmt.Sprintf("m%d", i))
		if err := p.admit(t.Context(), "o", id); err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
		delete(p.streams, id)
	}
	if err := p.admit(t.Context(), "o", "extra"); !errors.Is(err, graph.ErrPreviewLimit) {
		t.Fatalf("admit past the rate = %v; want ErrPreviewLimit", err)
	}
	now = now.Add(previewRateWindow + time.Second)
	if err := p.admit(t.Context(), "o", "extra"); err != nil {
		t.Fatalf("admit after the window: %v", err)
	}
}
