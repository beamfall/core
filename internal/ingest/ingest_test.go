package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// feedServer serves a mutable RSS document plus enclosure payloads; the
// handler counts feed and enclosure fetches so conditional-GET behavior and
// download idempotence are observable. Counter access is mutex-guarded so
// concurrent-poll tests stay race-clean.
type feedServer struct {
	server     *httptest.Server
	mu         sync.Mutex
	feed       string
	feedHits   int
	feedAuth   string
	fileAuth   string
	enclosures map[string][]byte
	fileHits   map[string]int
	// onRequest, when set, runs before each feed or enclosure response,
	// outside mu.
	onRequest func(r *http.Request)
}

func newFeedServer(t *testing.T) *feedServer {
	t.Helper()
	fs := &feedServer{enclosures: map[string][]byte{}, fileHits: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/feed.xml", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.feedHits++
		fs.feedAuth = r.Header.Get("Authorization")
		feed, onRequest := fs.feed, fs.onRequest
		fs.mu.Unlock()
		if onRequest != nil {
			onRequest(r)
		}
		w.Header().Set("ETag", fmt.Sprintf("W/\"v%d\"", len(feed)))
		if r.Header.Get("If-None-Match") == fmt.Sprintf("W/\"v%d\"", len(feed)) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(feed))
	})
	mux.HandleFunc("/files/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/files/")
		fs.mu.Lock()
		fs.fileAuth = r.Header.Get("Authorization")
		fs.fileHits[name]++
		payload, ok := fs.enclosures[name]
		onRequest := fs.onRequest
		fs.mu.Unlock()
		if onRequest != nil {
			onRequest(r)
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	})
	fs.server = httptest.NewServer(mux)
	t.Cleanup(fs.server.Close)
	return fs
}

// hits reports how many times one enclosure was fetched.
func (fs *feedServer) hits(name string) int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.fileHits[name]
}

// fakeCredentials resolves AuthRefs to secrets the way the app's 0600
// secretFiles store does, so the poll path exercises the real
// ref → secure-store → header resolution (invariant #5) without touching disk.
type fakeCredentials map[string]string

func (c fakeCredentials) Secret(ref string) (string, error) {
	secret, ok := c[ref]
	if !ok {
		return "", fmt.Errorf("no secret for ref %q", ref)
	}
	return secret, nil
}

func TestPollSendsSubscriptionAuthorizationHeader(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	// The credential lives in the secure store keyed by a ref; only the ref is
	// persisted on the Subscription (never the literal header).
	creds := fakeCredentials{"feed-auth-ref": "Bearer secret"}
	added, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSubscriptionAuthRef(ctx, added.ID, "feed-auth-ref"); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback(), scrape.WithCredentials(creds)))
	runPoll(t, st, Handler(poller))
	if fs.feedAuth != "Bearer secret" || fs.fileAuth != "Bearer secret" {
		t.Fatalf("auth headers = feed %q file %q, want both", fs.feedAuth, fs.fileAuth)
	}
}

// TestAuditFeedAuth pins CORE-0745: a private feed's credential reaches only
// the feed origin. The feed lists a same-origin enclosure, an enclosure on
// another port (an unrelated origin), and a same-origin enclosure that
// redirects to that other port; the other origin must never see the
// credential, and the redirect must never reach it at all.
func TestAuditFeedAuth(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	const secret = "Bearer secret"

	var mu sync.Mutex
	feedOriginAuth := map[string]string{}
	otherAuth := map[string][]string{}

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth[r.URL.Path] = append(otherAuth[r.URL.Path], r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte("other-origin-payload"))
	}))
	t.Cleanup(other.Close)

	mux := http.NewServeMux()
	feedOrigin := httptest.NewServer(mux)
	t.Cleanup(feedOrigin.Close)
	mux.HandleFunc("/feed.xml", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		feedOriginAuth[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Feed</title>`+
			`<item><title>Same</title><guid>g-same</guid><enclosure url="%[1]s/files/one.mp3" type="audio/mpeg"/></item>`+
			`<item><title>Cross</title><guid>g-cross</guid><enclosure url="%[2]s/files/two.mp3" type="audio/mpeg"/></item>`+
			`<item><title>Hop</title><guid>g-hop</guid><enclosure url="%[1]s/redirect/three.mp3" type="audio/mpeg"/></item>`+
			`</channel></rss>`, feedOrigin.URL, other.URL)
	})
	mux.HandleFunc("/files/one.mp3", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		feedOriginAuth[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("same-origin-payload"))
	})
	mux.HandleFunc("/redirect/three.mp3", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		feedOriginAuth[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		http.Redirect(w, r, other.URL+"/files/three.mp3", http.StatusFound)
	})

	root := t.TempDir()
	added, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   feedOrigin.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSubscriptionAuthRef(ctx, added.ID, "feed-auth-ref"); err != nil {
		t.Fatal(err)
	}
	creds := fakeCredentials{"feed-auth-ref": secret}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback(), scrape.WithCredentials(creds)))
	runPoll(t, st, Handler(poller))

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/feed.xml", "/files/one.mp3", "/redirect/three.mp3"} {
		if got := feedOriginAuth[path]; got != secret {
			t.Errorf("feed-origin %s auth = %q, want the feed credential", path, got)
		}
	}
	for path, headers := range otherAuth {
		for _, header := range headers {
			if header != "" {
				t.Errorf("other origin %s received Authorization %q", path, header)
			}
		}
	}
	if got := len(otherAuth["/files/two.mp3"]); got != 1 {
		t.Errorf("cross-origin enclosure fetched %d times, want 1 anonymous fetch", got)
	}
	if got := len(otherAuth["/files/three.mp3"]); got != 0 {
		t.Errorf("redirect target fetched %d times, want 0 (cross-origin redirect refused)", got)
	}
	// The refused redirect leaves only an abandoned partial for the next
	// poll to delete; the other two entries publish.
	for name, want := range map[string]string{"Same.mp3": "same-origin-payload", "Cross.mp3": "other-origin-payload"} {
		got, err := readTestFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Hop.mp3")); !os.IsNotExist(err) {
		t.Errorf("redirected enclosure published (stat err %v), want refused", err)
	}
}

func (fs *feedServer) setFeed(items string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.feed = `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Feed</title>` + items + `</channel></rss>`
}

func (fs *feedServer) item(guid, title, file string) string {
	return fmt.Sprintf(
		`<item><title>%s</title><guid>%s</guid><enclosure url="%s/files/%s" type="audio/mpeg"/></item>`,
		title, guid, fs.server.URL, file)
}

func (fs *feedServer) guidlessItem(title, file string) string {
	return fmt.Sprintf(
		`<item><title>%s</title><pubDate>Tue, 10 Nov 2026 12:00:00 GMT</pubDate><enclosure url="%s/files/%s" type="audio/mpeg"/></item>`,
		title, fs.server.URL, file)
}

// runPoll makes every Subscription due, then drives the claimed poll job
// through the yield loop until it completes, the way the registry would.
func runPoll(t *testing.T, st *store.Store, handler jobs.Handler) {
	t.Helper()
	if _, err := st.RequestAllSubscriptionsRefresh(context.Background(), store.LibraryFilter{AllLibraries: true}, time.Now().UTC(), 0); err != nil {
		t.Fatal(err)
	}
	drivePoll(t, st, handler)
}

// drivePoll runs one poll job without touching Subscription due times.
func drivePoll(t *testing.T, st *store.Store, handler jobs.Handler) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	job, err := NewPollJob(now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.EnqueueJob(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	// Earlier polls may have left scan jobs queued; drain until the poll job
	// comes up (this harness has no scan handler).
	var claimed store.Job
	for {
		claimed, err = st.ClaimNextJob(ctx, "test-worker", nil, now)
		if err != nil {
			t.Fatal(err)
		}
		if claimed.ID == created.ID {
			break
		}
		if err := st.CompleteJob(ctx, claimed.ID, claimed.LeaseOwner, now); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; ; i++ {
		if i > 100 {
			t.Fatal("poll job did not complete after 100 yields")
		}
		result, err := handler(ctx, claimed)
		if errors.Is(err, jobs.ErrYielded) {
			claimed.Checkpoint = result.Checkpoint
			continue
		}
		if err != nil {
			t.Fatalf("poll handler returned error: %v", err)
		}
		if err := st.CompleteJob(ctx, claimed.ID, claimed.LeaseOwner, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		return
	}
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

// readTestFile reads a file under a test-owned root; the single gosec
// suppression lives here instead of at every call site.
func readTestFile(path string) ([]byte, error) {
	return os.ReadFile(path) // #nosec G304 -- test-owned temp path
}

func TestPollDownloadsNewEntriesAndEnqueuesScan(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	runPoll(t, st, Handler(poller))

	// The enclosure landed under the Subscription root, named from the title.
	target := filepath.Join(root, "First Entry.mp3")
	data, err := readTestFile(target)
	if err != nil {
		t.Fatalf("downloaded file: %v (dir: %v)", err, dirEntries(t, root))
	}
	if string(data) != "first-payload" {
		t.Fatalf("downloaded content = %q", data)
	}
	// No temp file left behind.
	for _, name := range dirEntries(t, root) {
		if strings.HasSuffix(name, ".partial") {
			t.Fatalf("leftover temp file %q", name)
		}
	}

	// The GUID is marked seen and the poll bookkeeping advanced.
	seen, err := st.SubscriptionSeenGUIDs(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !seen["guid-1"] {
		t.Fatalf("seen = %v, want guid-1", seen)
	}
	polled, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if polled.LastPolledAt.IsZero() || polled.ETag == "" {
		t.Fatalf("poll bookkeeping missing: %+v", polled)
	}

	// The standard Library scan was enqueued over the Subscription root.
	jobsList, err := st.ListJobs(ctx, store.JobStatusQueued)
	if err != nil {
		t.Fatal(err)
	}
	scanJobs := 0
	for _, job := range jobsList {
		if job.Kind == scan.JobKind {
			scanJobs++
			if !strings.Contains(string(job.Payload), `"library-local"`) || !strings.Contains(string(job.Payload), root) {
				t.Fatalf("scan payload = %s", job.Payload)
			}
		}
	}
	if scanJobs != 1 {
		t.Fatalf("scan jobs queued = %d, want 1", scanJobs)
	}
}

func TestPollRetentionKeepsFirstEntriesFromSamePollAfterRestart(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	fs := newFeedServer(t)
	root := t.TempDir()
	titles := []string{"Newest", "Middle", "Oldest"}
	fingerprints := []string{"z-retention-newest", "m-retention-middle", "a-retention-oldest"}
	var items strings.Builder
	for i, title := range titles {
		file := fmt.Sprintf("item-%d.mp3", i)
		fs.enclosures[file] = []byte(title)
		items.WriteString(fs.item(file, title, file))
	}
	fs.setFeed(items.String())
	keep := 2
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: root,
		RetentionKind: store.RetentionKeepLastN, RetentionN: &keep,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	runPoll(t, st, Handler(NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))))
	media := make([]store.MediaID, len(titles))
	for i, title := range titles {
		path := filepath.Join(root, title+".mp3")
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: sub.LibraryID, Path: path, Title: title, Class: store.MediaClassAudio,
			Container: "mp3", Codec: "mp3", ContentFingerprint: fingerprints[i],
		})
		if err != nil {
			t.Fatal(err)
		}
		media[i] = item.ID
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	if moved, skipped, err := st.ApplySubscriptionRetentionPolicies(ctx); err != nil || skipped || moved != 1 {
		t.Fatalf("retention sweep = %d, %v, %v, want 1, false, nil", moved, skipped, err)
	}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{sub.LibraryID}}
	for _, id := range media[:keep] {
		if _, err := st.Media(ctx, id, filter); err != nil {
			t.Fatalf("retained Media %s is missing: %v", id, err)
		}
	}
	trash, err := st.TrashedMediaList(ctx, filter)
	if err != nil || len(trash) != 1 || trash[0].ID != media[keep] {
		t.Fatalf("Trash = %+v, want only %s: %v", trash, media[keep], err)
	}
}

func TestPollRecoversFromStalePartialDownload(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("fresh-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "First Entry.mp3.partial"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	runPoll(t, st, Handler(NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))))

	data, err := readTestFile(filepath.Join(root, "First Entry-2.mp3"))
	if err != nil {
		t.Fatalf("download beside stale partial: %v (dir: %v)", err, dirEntries(t, root))
	}
	if string(data) != "fresh-payload" {
		t.Fatalf("downloaded content = %q, want fresh payload", data)
	}
}

func TestPollDedupesByGUIDAcrossPolls(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	root := t.TempDir()
	if _, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	handler := Handler(poller)
	runPoll(t, st, handler)
	if got := len(dirEntries(t, root)); got != 1 {
		t.Fatalf("files after first poll = %d, want 1", got)
	}

	// Same GUID, rewritten enclosure URL (ad-insertion style): no re-download.
	fs.enclosures["one-rewritten.mp3"] = []byte("restuffed-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one-rewritten.mp3") + `<extra/>`)
	advancePollClock(poller)
	runPoll(t, st, handler)
	if entries := dirEntries(t, root); len(entries) != 1 {
		t.Fatalf("files after second poll = %v, want the original only", entries)
	}

	// A genuinely new GUID downloads — alongside, not over, the old file.
	fs.enclosures["two.mp3"] = []byte("second-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one-rewritten.mp3") + fs.item("guid-2", "First Entry", "two.mp3"))
	advancePollClock(poller)
	runPoll(t, st, handler)
	entries := dirEntries(t, root)
	if len(entries) != 2 {
		t.Fatalf("files after third poll = %v, want 2", entries)
	}
	// The duplicate title got a suffix instead of clobbering.
	data, err := readTestFile(filepath.Join(root, "First Entry-2.mp3"))
	if err != nil {
		t.Fatalf("suffixed file: %v (dir: %v)", err, entries)
	}
	if string(data) != "second-payload" {
		t.Fatalf("suffixed content = %q", data)
	}
}

func TestPollDedupesGUIDLessEntryWhenEnclosureRotates(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	fs := newFeedServer(t)
	fs.enclosures["original.mp3"] = []byte("original")
	fs.enclosures["replacement.mp3"] = []byte("replacement")
	fs.setFeed(fs.guidlessItem("First Entry", "original.mp3"))

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 1 {
		t.Fatalf("initial poll = %d, %v, want one download", count, err)
	}
	sub, err = st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs.setFeed(fs.guidlessItem("First Entry", "replacement.mp3"))

	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("poll after rotation = %d, %v, want no download", count, err)
	}
	if hits := fs.hits("replacement.mp3"); hits != 0 {
		t.Errorf("rotated enclosure requested %d times", hits)
	}
	if entries := dirEntries(t, root); len(entries) != 1 || entries[0] != "First Entry.mp3" {
		t.Errorf("published files = %v, want only the original", entries)
	}
}

func TestPollPreservesLegacyEnclosureIdentityAcrossRestartAndRotation(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	fs := newFeedServer(t)
	fs.enclosures["original.mp3"] = []byte("original")
	fs.enclosures["replacement.mp3"] = []byte("replacement")
	fs.setFeed(fs.guidlessItem("First Entry", "original.mp3"))

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	legacyGUID := fs.server.URL + "/files/original.mp3"
	target := filepath.Join(root, "First Entry.mp3")
	if err := os.WriteFile(target, []byte("previously ingested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          sub.LibraryID,
		Path:               target,
		Title:              "First Entry",
		Container:          "mp3",
		Codec:              "mp3",
		Class:              store.MediaClassAudio,
		ContentFingerprint: "legacy-entry-fingerprint",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSubscriptionEntrySeen(ctx, sub.ID, legacyGUID, target, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("legacy poll = %d, %v, want no download", count, err)
	}
	if hits := fs.hits("original.mp3"); hits != 0 {
		t.Errorf("legacy enclosure requested %d times", hits)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st = storetest.OpenAt(t, dataDir)
	sub, err = st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs.setFeed(fs.guidlessItem("First Entry", "replacement.mp3"))
	poller = NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("poll after restart and rotation = %d, %v, want no download", count, err)
	}
	if hits := fs.hits("replacement.mp3"); hits != 0 {
		t.Errorf("rotated enclosure requested %d times", hits)
	}
	if entries := dirEntries(t, root); len(entries) != 1 || entries[0] != "First Entry.mp3" {
		t.Errorf("published files = %v, want only the original", entries)
	}
	// The catalogue already bound the derived GUID to the existing Media
	// (CORE-3038), so only the original enclosure-URL GUID is left to add.
	if resolved, skipped, err := st.ReconcileSubscriptionSeenEntries(ctx); err != nil || resolved != 1 || skipped != 0 {
		t.Errorf("reconciling the original GUID with existing Media = %d, %d, %v, want 1, 0, nil",
			resolved, skipped, err)
	}
}

// A download an older poller recorded under its enclosure URL binds the
// derived-GUID catalogue entry to its Media instead of minting a second,
// file-less one (CORE-3038).
func TestPollBindsLegacyEnclosureDownloadToItsMedia(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	fs := newFeedServer(t)
	fs.enclosures["original.mp3"] = []byte("original")
	fs.setFeed(fs.guidlessItem("First Entry", "original.mp3"))

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "First Entry.mp3")
	if err := os.WriteFile(target, []byte("previously ingested"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          sub.LibraryID,
		Path:               target,
		Title:              "First Entry",
		Container:          "mp3",
		Codec:              "mp3",
		Class:              store.MediaClassAudio,
		ContentFingerprint: "legacy-entry-fingerprint",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSubscriptionEntrySeen(ctx, sub.ID, fs.server.URL+"/files/original.mp3", target, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("legacy poll = %d, %v, want no download", count, err)
	}
	entries, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].MediaID != media.ID || !entries[0].Downloaded {
		t.Fatalf("catalogue = %+v, want one downloaded entry bound to the legacy Media %s", entries, media.ID)
	}
}

func TestPollHonorsConditionalGet(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	handler := Handler(poller)
	runPoll(t, st, handler)
	first, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Unchanged feed: the server answers 304 and the poll still counts.
	advancePollClock(poller)
	runPoll(t, st, handler)
	second, err := st.Subscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !second.LastPolledAt.After(first.LastPolledAt) && !second.LastPolledAt.Equal(first.LastPolledAt) {
		t.Fatalf("second poll did not update LastPolledAt: %v vs %v", second.LastPolledAt, first.LastPolledAt)
	}
	if second.ETag != first.ETag {
		t.Fatalf("304 poll changed the stored ETag: %q vs %q", second.ETag, first.ETag)
	}
	if fs.feedHits != 2 {
		t.Fatalf("feed hits = %d, want 2", fs.feedHits)
	}
	if got := len(dirEntries(t, root)); got != 1 {
		t.Fatalf("files after 304 poll = %d, want 1", got)
	}
}

// TestPollIgnoresUpgradedValidatorsWithoutCatalogue covers a Subscription
// polled before the feed catalogue existed (migration 0130 kept its ETag):
// it has validators but no poll state and no catalogue rows. The poll must
// ignore those validators once, so an unchanged feed cannot answer 304 and
// leave the catalogue empty forever (CORE-3037).
func TestPollIgnoresUpgradedValidatorsWithoutCatalogue(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("first-payload")
	fs.setFeed(fs.item("guid-1", "First Entry", "one.mp3"))

	now := time.Now().UTC()
	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      t.TempDir(),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	etag := fmt.Sprintf("W/\"v%d\"", len(fs.feed))
	fs.mu.Unlock()
	// The pre-catalogue poller stored validators without any poll state.
	if err := st.RecordSubscriptionPollSuccess(ctx, sub, etag, "", now, now); err != nil {
		t.Fatal(err)
	}
	if sub, err = st.Subscription(ctx, sub.ID); err != nil || sub.ETag != etag {
		t.Fatalf("upgraded Subscription = %+v, %v; want ETag %q", sub, err, etag)
	}
	if _, found, err := st.SubscriptionPollState(ctx, sub.ID); err != nil || found {
		t.Fatalf("upgraded poll state found = %v, %v; want none", found, err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if _, err := poller.pollSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	entries, err := st.SubscriptionEntries(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].GUID != "guid-1" {
		t.Fatalf("catalogue after the upgraded poll = %+v, want guid-1", entries)
	}
	if _, found, err := st.SubscriptionPollState(ctx, sub.ID); err != nil || !found {
		t.Fatalf("poll state after the full fetch found = %v, %v; want bound state", found, err)
	}
}

// TestPolicyChangeDuringPollIsAppliedAfterIt changes the download policy while
// a poll under the old policy is downloading the one entry it selected. The
// follow-up poll request finds that poll in flight; it must still run once the
// old poll finishes, with no validators, so the new policy downloads the
// other entry (CORE-3041).
func TestPolicyChangeDuringPollIsAppliedAfterIt(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["new.mp3"] = []byte("new-payload")
	fs.enclosures["old.mp3"] = []byte("old-payload")
	fs.setFeed(fs.item("guid-new", "New Entry", "new.mp3") + fs.item("guid-old", "Old Entry", "old.mp3"))
	entered, release := make(chan struct{}), make(chan struct{})
	var conditional []string
	fs.onRequest = func(r *http.Request) {
		if r.URL.Path == "/files/new.mp3" {
			close(entered)
			<-release
			return
		}
		if r.URL.Path == "/feed.xml" {
			fs.mu.Lock()
			conditional = append(conditional, r.Header.Get("If-None-Match"))
			fs.mu.Unlock()
		}
	}

	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      t.TempDir(),
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyLatest, LatestN: 1}); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if err := poller.PollSubscriptionNow(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	<-entered
	if err := st.SetSubscriptionDownloadPolicy(ctx, sub.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
		t.Fatal(err)
	}
	if err := poller.PollSubscriptionNow(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	poller.background.Wait()

	if hits := fs.hits("old.mp3"); hits != 1 {
		t.Errorf("old entry fetched %d times after the policy change, want 1", hits)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(conditional) != 2 || conditional[1] != "" {
		t.Errorf("feed requests' If-None-Match = %q, want a second, unconditional request", conditional)
	}
}

func TestPollSurvivesADeadFeed(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("payload")
	fs.setFeed(fs.item("guid-1", "Entry", "one.mp3"))

	deadRoot := t.TempDir()
	liveRoot := t.TempDir()
	// The dead feed sorts first by ID order only by luck; add both and let
	// the poller visit whichever order IDs land in — the point is the live
	// one downloads either way.
	if _, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/missing-feed.xml",
		Root:      deadRoot,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      liveRoot,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	runPoll(t, st, Handler(poller))

	if got := len(dirEntries(t, liveRoot)); got != 1 {
		t.Fatalf("live subscription files = %d, want 1", got)
	}
	if got := len(dirEntries(t, deadRoot)); got != 0 {
		t.Fatalf("dead subscription files = %d, want 0", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"Plain Title":            "Plain Title",
		"../../etc/passwd":       "etc-passwd",
		"a/b\\c:d*e":             "a-b-c-d-e",
		"  trimmed  ":            "trimmed",
		"":                       "",
		"dots...and---dashes":    "dots.and-dashes",
		"Café":                   "Café",
		"日本語テスト":                 "日本語テスト",
		"Подкаст №1":             "Подкаст -1",
		"🎬":                      "",
		strings.Repeat("x", 200): strings.Repeat("x", 120),
	}
	for input, want := range cases {
		if got := sanitizeFilename(input); got != want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestEnclosureExtension(t *testing.T) {
	cases := []struct {
		entry scrape.FeedEntry
		want  string
	}{
		{scrape.FeedEntry{EnclosureType: "audio/mpeg"}, "mp3"},
		{scrape.FeedEntry{EnclosureType: "audio/mp4; charset=binary"}, "m4a"},
		{scrape.FeedEntry{EnclosureURL: "https://cdn.example.com/x/file.OGG?token=secret"}, "ogg"},
		{scrape.FeedEntry{EnclosureURL: "https://cdn.example.com/file"}, "bin"},
		{scrape.FeedEntry{EnclosureURL: "https://cdn.example.com/file.with-long-ext.something"}, "bin"},
	}
	for _, tc := range cases {
		if got := enclosureExtension(tc.entry); got != tc.want {
			t.Errorf("enclosureExtension(%+v) = %q, want %q", tc.entry, got, tc.want)
		}
	}
}

func TestPollFillsOnlyEmptySubscriptionTitles(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	fs := newFeedServer(t)
	fs.setFeed("")
	now := time.Now().UTC()
	untitled, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml?token=test-only", Root: t.TempDir(),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	titled, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local", FeedURL: fs.server.URL + "/feed.xml", Root: t.TempDir(), Title: "Kept",
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	runPoll(t, st, Handler(NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))))

	listed, err := st.Subscriptions(ctx, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	titles := map[store.SubscriptionID]string{}
	for _, sub := range listed {
		titles[sub.ID] = sub.Title
	}
	if titles[untitled.ID] != "Feed" || titles[titled.ID] != "Kept" {
		t.Fatalf("titles after one poll = %#v, want the feed title only for the untitled Subscription", titles)
	}
}

// TestPollKeepsEveryEnclosureOnlyEntry: entries with only an enclosure (no
// guid, link, title or date) each download once, and a later poll of the same
// feed downloads nothing new (CORE-0701).
func TestPollKeepsEveryEnclosureOnlyEntry(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	fs := newFeedServer(t)
	fs.enclosures["one.mp3"] = []byte("one")
	fs.enclosures["two.mp3"] = []byte("two")
	enclosureOnly := func(file string, length int) string {
		return fmt.Sprintf(`<item><enclosure url="%s/files/%s" length="%d" type="audio/mpeg"/></item>`, fs.server.URL, file, length)
	}
	feed := enclosureOnly("one.mp3", 3) + enclosureOnly("two.mp3", 3) + enclosureOnly("one.mp3", 3)
	fs.setFeed(feed)

	root := t.TempDir()
	sub, err := addDownloadAllSubscription(ctx, st, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   fs.server.URL + "/feed.xml",
		Root:      root,
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(st, scrape.New(scrape.WithInsecureLoopback()))
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 2 {
		t.Fatalf("first poll = %d, %v, want both distinct enclosures downloaded", count, err)
	}
	if entries := dirEntries(t, root); len(entries) != 2 {
		t.Fatalf("published files = %v, want one per distinct enclosure", entries)
	}
	if sub, err = st.Subscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	fs.setFeed(feed + "<!-- changed -->")
	if count, err := poller.pollSubscription(ctx, sub); err != nil || count != 0 {
		t.Fatalf("second poll = %d, %v, want no re-download", count, err)
	}
	if hits := fs.hits("one.mp3") + fs.hits("two.mp3"); hits != 2 {
		t.Errorf("enclosure requests = %d, want 2", hits)
	}
}
