package ingest

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// seedFeeds serves several feeds and counts every enclosure fetch.
type seedFeeds struct {
	server   *httptest.Server
	mu       sync.Mutex
	feeds    map[string]string
	fileHits map[string]int
}

func newSeedFeeds(t *testing.T) *seedFeeds {
	t.Helper()
	sf := &seedFeeds{feeds: map[string]string{}, fileHits: map[string]int{}}
	sf.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sf.mu.Lock()
		defer sf.mu.Unlock()
		if name, ok := strings.CutPrefix(r.URL.Path, "/files/"); ok {
			sf.fileHits[name]++
			_, _ = w.Write([]byte("downloaded"))
			return
		}
		feed, ok := sf.feeds[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(feed))
	}))
	t.Cleanup(sf.server.Close)
	return sf
}

type seedItem struct {
	guid, title, file string
	published         time.Time
	duration          int
}

func (sf *seedFeeds) setFeed(name, title string, items []seedItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>%s</title>`, title)
	for _, it := range items {
		fmt.Fprintf(&b, `<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate><itunes:duration>%d</itunes:duration><enclosure url="%s/files/%s" type="audio/mpeg"/></item>`,
			it.title, it.guid, it.published.Format(http.TimeFormat), it.duration, sf.server.URL, it.file)
	}
	b.WriteString(`</channel></rss>`)
	sf.mu.Lock()
	sf.feeds[name] = b.String()
	sf.mu.Unlock()
	return sf.server.URL + "/" + name
}

func (sf *seedFeeds) hits(name string) int {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	return sf.fileHits[name]
}

// seedFixture is a Library folder of 50 files across four shows.
type seedFixture struct {
	st       *store.Store
	root     string
	feeds    *seedFeeds
	tags     map[string]map[string]string
	urls     map[string]string
	matched  map[string][]string // show -> enclosure names the folder already holds
	extra    map[string]string   // show -> enclosure name only the feed lists
	snapshot map[string][]byte   // every fixture file's bytes
}

func newSeedFixture(t *testing.T) *seedFixture {
	t.Helper()
	ctx := context.Background()
	f := &seedFixture{
		st: storetest.Open(t), root: t.TempDir(), feeds: newSeedFeeds(t),
		tags: map[string]map[string]string{}, urls: map[string]string{},
		matched: map[string][]string{}, extra: map[string]string{}, snapshot: map[string][]byte{},
	}
	if err := f.st.SetLibraryRoots(ctx, "library-local", []string{f.root}); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	// alpha: 15 files tagged with feed URL and entry GUID (tier 1).
	// bravo: 12 files tagged with feed URL only, named as the enclosures (tier 2).
	// charlie: 11 GUID-tagged matches, one second copy of entry 3 (a
	// duplicate) and one file the feed never listed: 13 files, 11 strong.
	// delta: 10 untagged files whose names differ from the enclosures; only
	// title, date and duration match (tier 3), so the folder goes to review.
	shows := []struct {
		name  string
		count int
	}{{"alpha", 15}, {"bravo", 12}, {"charlie", 11}, {"delta", 10}}
	for _, show := range shows {
		var items []seedItem
		for i := range show.count {
			items = append(items, seedItem{
				guid: fmt.Sprintf("%s-guid-%d", show.name, i), title: fmt.Sprintf("%s Story %d", strings.ToUpper(show.name[:1])+show.name[1:], i),
				file: fmt.Sprintf("%s-%02d.mp3", show.name, i), published: base.AddDate(0, 0, 7*i), duration: 1800 + i,
			})
		}
		extra := seedItem{guid: show.name + "-guid-new", title: show.name + " newest", file: show.name + "-new.mp3", published: base.AddDate(1, 0, 0), duration: 1700}
		f.urls[show.name] = f.feeds.setFeed(show.name+".xml", show.name+" feed", append(items, extra))
		f.extra[show.name] = extra.file
		dir := filepath.Join(f.root, show.name)
		for i, it := range items {
			name := it.file
			tags := map[string]string{}
			switch show.name {
			case "alpha", "charlie":
				name = fmt.Sprintf("%02d %s.mp3", i, it.title)
				tags = map[string]string{"wfed": f.urls[show.name], "tgid": it.guid}
			case "bravo":
				tags = map[string]string{"wfed": f.urls[show.name]}
			case "delta":
				name = fmt.Sprintf("Delta %d.mp3", i)
				tags = map[string]string{"title": it.title, "date": it.published.Add(30 * time.Hour).Format(time.RFC3339)}
			}
			f.addFile(t, filepath.Join(dir, name), it.title, it.duration+5, tags)
			f.matched[show.name] = append(f.matched[show.name], it.file)
		}
		if show.name == "charlie" {
			f.addFile(t, filepath.Join(dir, "03 Charlie Story 3 (copy).mp3"), "Charlie Story 3 copy", items[3].duration,
				map[string]string{"wfed": f.urls["charlie"], "tgid": items[3].guid})
			f.addFile(t, filepath.Join(dir, "bonus interview.mp3"), "Bonus interview", 900, map[string]string{"wfed": f.urls["charlie"]})
		}
	}
	if len(f.snapshot) != 50 {
		t.Fatalf("fixture holds %d files, want 50", len(f.snapshot))
	}
	return f
}

func (f *seedFixture) addFile(t *testing.T, path, title string, duration int, tags map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	payload := []byte("audio " + path)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: title, Class: store.MediaClassAudio,
		Container: "mp3", Codec: "mp3", ContentFingerprint: fmt.Sprintf("seed-%03d", len(f.snapshot)), DurationSecondsHint: duration,
	}); err != nil {
		t.Fatalf("import %s: %v", filepath.Base(path), err)
	}
	f.tags[path] = tags
	f.snapshot[path] = payload
}

func (f *seedFixture) seeder() *Seeder {
	poller := NewPoller(f.st, scrape.New(scrape.WithInsecureLoopback()))
	seeder := NewSeeder(poller, func(_ context.Context, path string) (map[string]string, error) {
		return f.tags[path], nil
	})
	seeder.SetDirectorySearch(func(_ context.Context, query string) ([]string, error) {
		if query == "delta" {
			return []string{f.urls["delta"]}, nil
		}
		return nil, nil
	})
	return seeder
}

func (f *seedFixture) assertFilesUntouched(t *testing.T) {
	t.Helper()
	for path, want := range f.snapshot {
		got, err := os.ReadFile(path) //nolint:gosec // G304: fixture paths this test wrote.
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("fixture file %s changed or vanished: %v", filepath.Base(path), err)
		}
	}
}

// TestSeedFromFolderAcceptsMatchedShowsAndQueuesTheRest is CORE-2964's
// acceptance fixture: 50 files across four shows, one untagged. Three are
// accepted on their own and one goes to review; a later poll downloads none
// of the matched entries; duplicate and unmatched files stay where they are;
// and a rerun changes nothing.
func TestSeedFromFolderAcceptsMatchedShowsAndQueuesTheRest(t *testing.T) {
	ctx := context.Background()
	f := newSeedFixture(t)
	seeder := f.seeder()

	report, err := seeder.Seed(ctx, "library-local", f.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Folders) != 4 || report.Changed != 4 || report.Associated != 15+12+11 {
		t.Fatalf("report = %d folders, %d changed, %d associated; want 4, 4, 38",
			len(report.Folders), report.Changed, report.Associated)
	}
	want := map[string]struct {
		state                              store.SeedFolderState
		files, strong, matched, duplicates int
	}{
		"alpha":   {store.SeedFolderAccepted, 15, 15, 15, 0},
		"bravo":   {store.SeedFolderAccepted, 12, 12, 12, 0},
		"charlie": {store.SeedFolderAccepted, 13, 11, 11, 1},
		"delta":   {store.SeedFolderPending, 10, 0, 10, 0},
	}
	rows, err := f.st.SubscriptionSeedFolders(ctx, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		w := want[filepath.Base(row.Folder)]
		if row.State != w.state || row.FileCount != w.files || row.StrongCount != w.strong ||
			row.MatchedCount != w.matched || row.DuplicateCount != w.duplicates {
			t.Fatalf("%s = %+v, want %+v", filepath.Base(row.Folder), row, w)
		}
		if (row.State == store.SeedFolderAccepted) != (row.SubscriptionID != "") {
			t.Fatalf("%s subscription = %q", filepath.Base(row.Folder), row.SubscriptionID)
		}
		if row.ProposedFeedURL != f.urls[filepath.Base(row.Folder)] {
			t.Fatalf("%s proposed the wrong feed", filepath.Base(row.Folder))
		}
	}
	subscriptions, err := f.st.Subscriptions(ctx, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 3 {
		t.Fatalf("subscriptions = %d, want 3 (review folders create none)", len(subscriptions))
	}

	// A later poll that would download everything fetches only the entries
	// the folders never held.
	for _, subscription := range subscriptions {
		if err := f.st.SetSubscriptionDownloadPolicy(ctx, subscription.ID, store.SubscriptionPolicy{Policy: store.DownloadPolicyEverything}); err != nil {
			t.Fatal(err)
		}
	}
	runPoll(t, f.st, Handler(NewPoller(f.st, scrape.New(scrape.WithInsecureLoopback()))))
	for _, show := range []string{"alpha", "bravo", "charlie"} {
		for i, name := range f.matched[show] {
			if hits := f.feeds.hits(name); hits != 0 {
				t.Fatalf("%s entry %d was downloaded %d times after seeding", show, i, hits)
			}
		}
		if hits := f.feeds.hits(f.extra[show]); hits != 1 {
			t.Fatalf("%s newest entry fetched %d times, want 1", show, hits)
		}
	}
	f.assertFilesUntouched(t)

	// A rerun over the same files writes nothing and associates nothing.
	before, err := f.st.SubscriptionSeedFolders(ctx, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	again, err := seeder.Seed(ctx, "library-local", f.root)
	if err != nil {
		t.Fatal(err)
	}
	// alpha and bravo hold only associated files now; charlie's leftover
	// duplicate and unmatched files meet its accepted row and are settled.
	if again.Changed != 0 || again.Associated != 0 || again.Settled != 1 || len(again.Folders) != 1 {
		t.Fatalf("rerun = %+v, want nothing changed, charlie settled, delta re-evaluated", again)
	}
	after, err := f.st.SubscriptionSeedFolders(ctx, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("rerun changed the outcome rows:\n%v\n%v", before, after)
	}
	if count, err := f.st.Subscriptions(ctx, "library-local"); err != nil || len(count) != 3 {
		t.Fatalf("rerun subscriptions = %d, %v", len(count), err)
	}

	// The Manager accepts the review folder's proposed feed.
	accepted, err := seeder.Accept(ctx, "library-local", filepath.Join(f.root, "delta"), f.urls["delta"])
	if err != nil {
		t.Fatal(err)
	}
	if accepted.State != store.SeedFolderAccepted || accepted.MatchedCount != 10 || accepted.SubscriptionID == "" {
		t.Fatalf("accept = %+v", accepted)
	}
	seen, err := f.st.SubscriptionSeenGUIDs(ctx, accepted.SubscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 10 {
		t.Fatalf("delta seen entries = %d, want 10", len(seen))
	}
	f.assertFilesUntouched(t)
}

// TestSeedLeavesCataloguedSubscriptionForReview keeps a folder whose feed
// was already polled out of automatic association: its entries already have
// their own Media, so associating files now would duplicate them.
func TestSeedLeavesCataloguedSubscriptionForReview(t *testing.T) {
	ctx := context.Background()
	f := newSeedFixture(t)
	if _, err := f.st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local", FeedURL: f.urls["alpha"], Root: filepath.Join(f.root, "alpha"),
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	runPoll(t, f.st, Handler(NewPoller(f.st, scrape.New(scrape.WithInsecureLoopback()))))
	if _, err := f.seeder().Seed(ctx, "library-local", filepath.Join(f.root, "alpha")); err != nil {
		t.Fatal(err)
	}
	row, ok, err := f.st.SubscriptionSeedFolder(ctx, "library-local", filepath.Join(f.root, "alpha"))
	if err != nil || !ok || row.State != store.SeedFolderPending || row.StrongCount != 15 {
		t.Fatalf("alpha = %+v, %v, %v; want pending with 15 strong matches", row, ok, err)
	}
	f.assertFilesUntouched(t)
}

// TestSeedAcceptsReviewedCataloguedSubscription lets a Manager accept a
// folder whose feed was polled before the seed: the matched files become the
// entries' downloads and a later poll fetches none of them.
func TestSeedAcceptsReviewedCataloguedSubscription(t *testing.T) {
	ctx := context.Background()
	f := newSeedFixture(t)
	dir := filepath.Join(f.root, "alpha")
	if _, err := f.st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local", FeedURL: f.urls["alpha"], Root: dir,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	poll := Handler(NewPoller(f.st, scrape.New(scrape.WithInsecureLoopback())))
	runPoll(t, f.st, poll)
	seeder := f.seeder()
	if _, err := seeder.Seed(ctx, "library-local", dir); err != nil {
		t.Fatal(err)
	}
	accepted, err := seeder.Accept(ctx, "library-local", dir, f.urls["alpha"])
	if err != nil {
		t.Fatalf("accept catalogued folder: %v", err)
	}
	if accepted.State != store.SeedFolderAccepted || accepted.SubscriptionID == "" || accepted.FileCount != 15 {
		t.Fatalf("accept = %+v", accepted)
	}
	seen, err := f.st.SubscriptionSeenGUIDs(ctx, accepted.SubscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 15 {
		if guid := fmt.Sprintf("alpha-guid-%d", i); !seen[guid] {
			t.Fatalf("entry %s not marked seen after accept", guid)
		}
	}
	before := map[string]int{}
	for _, name := range f.matched["alpha"] {
		before[name] = f.feeds.hits(name)
	}
	runPoll(t, f.st, poll)
	for _, name := range f.matched["alpha"] {
		if got := f.feeds.hits(name); got != before[name] {
			t.Fatalf("poll after accept fetched %s (%d -> %d)", name, before[name], got)
		}
	}
	row, ok, err := f.st.SubscriptionSeedFolder(ctx, "library-local", dir)
	if err != nil || !ok || row.State != store.SeedFolderAccepted {
		t.Fatalf("alpha row = %+v, %v, %v; want accepted", row, ok, err)
	}
	f.assertFilesUntouched(t)
}

// A file name that several entries share does not identify one: the title and
// date decide, and without them the file stays unmatched.
func TestSeedMatchIgnoresAFileNameEveryEntryShares(t *testing.T) {
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	feed := &seedFeed{entries: []scrape.FeedEntry{
		{GUID: "new", Title: "Newest", EnclosureURL: "https://cdn.example/9/media.mp3", PublishedAt: day.AddDate(0, 1, 0)},
		{GUID: "old", Title: "Oldest", EnclosureURL: "https://cdn.example/1/media.mp3", PublishedAt: day},
	}}
	titled := seedFile{SeedFile: store.SeedFile{Path: "/feed/media.mp3"}, title: "Oldest", date: day}
	if pick := matchGroup([]seedFile{titled}, feed).picks[0]; pick.entry != 1 || pick.tier != 3 {
		t.Fatalf("titled file = %+v, want the entry with its title", pick)
	}
	untitled := seedFile{SeedFile: store.SeedFile{Path: "/feed/media.mp3"}, title: "media"}
	if pick := matchGroup([]seedFile{untitled}, feed).picks[0]; pick.entry != -1 {
		t.Fatalf("untitled file = %+v, want no match", pick)
	}
}
