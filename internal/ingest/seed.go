package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// Seed from folder (CORE-2964). A Library can start from files another app
// already downloaded: the seed job groups the files under a folder by their
// parent directory, matches each group to a feed, and associates the matched
// files with a Subscription before its first poll, so the poller never fetches
// them again. Matching runs in tiers:
//
//  1. the file's entry-GUID tag equals a feed entry GUID;
//  2. the file's name equals the entry's enclosure file name;
//  3. normalised titles agree and, where both sides know them, the date is
//     within two days and the duration within 3% or 10 seconds.
//
// A group whose files match by tier 1 or 2 at seedAutoAcceptRatio or better
// is accepted on its own; any other group waits as a pending review row until
// a Manager accepts a feed for it or skips it. Files are never moved, renamed
// or deleted, matched or not. Feed URLs (tags may carry private ones) are
// never logged or put in error text.

// SeedJobKind is the durable job that seeds one folder of one Library.
const SeedJobKind store.JobKind = "subscription-seed"

// seedAutoAcceptRatio is the share of a group's files that must match by
// GUID or enclosure file name for the group to be accepted without review.
const seedAutoAcceptRatio = 0.8

// seedSearchCandidates caps how many directory results are tried per group.
const seedSearchCandidates = 3

// SeedTagReader reads a file's container tags, keys lowercased.
type SeedTagReader func(ctx context.Context, path string) (map[string]string, error)

// SeedDirectorySearch returns feed URLs for a free-text query, best first.
type SeedDirectorySearch func(ctx context.Context, query string) ([]string, error)

// SeedHints names the tag keys the matcher reads. The Library's plugin owns
// the vocabulary; DefaultSeedHints mirrors the ID3 and MP4 keys it reads.
type SeedHints struct {
	FeedURL   []string
	EntryGUID []string
	Album     []string
	Title     []string
	Date      []string
}

// DefaultSeedHints are the ID3 (WFED, TGID) and MP4 (purl, egid) keys feed
// clients write, plus the plain album, title and date tags.
func DefaultSeedHints() SeedHints {
	return SeedHints{
		FeedURL:   []string{"wfed", "purl"},
		EntryGUID: []string{"tgid", "egid"},
		Album:     []string{"album"},
		Title:     []string{"title"},
		Date:      []string{"date", "tdrl", "tdrc", "release_date", "creation_time"},
	}
}

func (h SeedHints) keys() []string {
	var keys []string
	for _, group := range [][]string{h.FeedURL, h.EntryGUID, h.Album, h.Title, h.Date} {
		keys = append(keys, group...)
	}
	return keys
}

// SeedTagKeys lists every tag key DefaultSeedHints reads, for a tag reader
// that probes only the keys asked for.
func SeedTagKeys() []string { return DefaultSeedHints().keys() }

// Seeder runs the seed-from-folder matcher. It shares the Poller's store,
// fetch engine and in-flight guard, so a poll never races an association.
type Seeder struct {
	poller *Poller
	tags   SeedTagReader
	search SeedDirectorySearch
	hints  SeedHints
}

// NewSeeder builds a Seeder. tags may be nil: files then match by name,
// title and duration only.
func NewSeeder(poller *Poller, tags SeedTagReader) *Seeder {
	return &Seeder{poller: poller, tags: tags, hints: DefaultSeedHints()}
}

// SetDirectorySearch sets the directory used for groups whose files name no
// feed. nil leaves those groups for review.
func (s *Seeder) SetDirectorySearch(search SeedDirectorySearch) { s.search = search }

// SetHints replaces the tag keys the matcher reads.
func (s *Seeder) SetHints(hints SeedHints) { s.hints = hints }

// SeedReport summarises one Seed run. Folders lists every group evaluated in
// this run, by path; groups already accepted or skipped are counted in
// Settled and not evaluated again.
type SeedReport struct {
	Folders []store.SeedFolder
	Settled int
	// Associated counts files associated with a Subscription in this run.
	Associated int
	// Changed counts outcome rows written; a rerun over the same files
	// writes none.
	Changed int
}

// Seed evaluates every group of files under folder. It is safe to rerun:
// accepted and skipped groups and already associated files are left alone.
func (s *Seeder) Seed(ctx context.Context, libraryID store.LibraryID, folder string) (SeedReport, error) {
	st := s.poller.store
	files, err := st.SeedFolderFiles(ctx, libraryID, folder)
	if err != nil {
		return SeedReport{}, err
	}
	groups := map[string][]store.SeedFile{}
	for _, file := range files {
		if file.Associated {
			continue
		}
		dir := filepath.Dir(file.Path)
		groups[dir] = append(groups[dir], file)
	}
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var report SeedReport
	feeds := map[string]*seedFeed{}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		existing, ok, err := st.SubscriptionSeedFolder(ctx, libraryID, dir)
		if err != nil {
			return report, err
		}
		if ok && existing.State != store.SeedFolderPending {
			report.Settled++
			continue
		}
		group, err := s.readGroup(ctx, groups[dir])
		if err != nil {
			return report, err
		}
		best := s.bestCandidate(ctx, group, feeds)
		outcome := store.SeedFolder{LibraryID: libraryID, Folder: dir, State: store.SeedFolderPending, FileCount: len(group)}
		if best != nil {
			outcome.ProposedFeedURL = best.feed.url
			outcome.ProposedTitle = best.feed.title
			outcome.StrongCount, outcome.MatchedCount, outcome.DuplicateCount = best.counts()
			if float64(outcome.StrongCount) >= seedAutoAcceptRatio*float64(len(group)) {
				associated, accepted, err := s.commit(ctx, libraryID, dir, best, false)
				if err != nil {
					return report, err
				}
				report.Associated += associated
				if accepted.State == store.SeedFolderAccepted {
					outcome = accepted
				}
			}
		}
		changed, err := st.RecordSubscriptionSeedFolder(ctx, outcome, s.poller.now())
		if err != nil {
			return report, err
		}
		if changed {
			report.Changed++
		}
		report.Folders = append(report.Folders, outcome)
	}
	return report, nil
}

// Accept commits a pending group to feedURL whatever its match ratio: the
// Manager's review decision. Only matched files are associated. The feed's
// Subscription may already hold entries (it was polled before the seed): the
// matched files are then recorded as those entries' downloads, so no poll
// fetches them again, and an entry already bound to another file keeps it.
func (s *Seeder) Accept(ctx context.Context, libraryID store.LibraryID, folder, feedURL string) (store.SeedFolder, error) {
	st := s.poller.store
	folder = filepath.Clean(folder)
	existing, ok, err := st.SubscriptionSeedFolder(ctx, libraryID, folder)
	if err != nil {
		return store.SeedFolder{}, err
	}
	if !ok || existing.State != store.SeedFolderPending {
		return store.SeedFolder{}, store.ValidationError("no pending seed folder at that path")
	}
	files, err := st.SeedFolderFiles(ctx, libraryID, folder)
	if err != nil {
		return store.SeedFolder{}, err
	}
	var direct []store.SeedFile
	for _, file := range files {
		if !file.Associated && filepath.Dir(file.Path) == folder {
			direct = append(direct, file)
		}
	}
	group, err := s.readGroup(ctx, direct)
	if err != nil {
		return store.SeedFolder{}, err
	}
	feed, err := s.fetch(ctx, feedURL, map[string]*seedFeed{})
	if err != nil {
		return store.SeedFolder{}, err
	}
	match := matchGroup(group, feed)
	_, outcome, err := s.commit(ctx, libraryID, folder, match, true)
	if err != nil {
		return store.SeedFolder{}, err
	}
	if outcome.State != store.SeedFolderAccepted {
		return store.SeedFolder{}, store.ValidationError("that feed's Subscription keeps its downloads in another folder")
	}
	outcome.FileCount = len(group)
	if _, err := st.RecordSubscriptionSeedFolder(ctx, outcome, s.poller.now()); err != nil {
		return store.SeedFolder{}, err
	}
	return outcome, nil
}

// commit creates or reuses the feed's Subscription rooted at dir and
// associates every matched file. It holds the poll guard so no poll runs in
// between. Unless reviewed, it accepts only a Subscription rooted at dir whose
// feed was never catalogued: cataloguing first gave every entry its own
// file-less Media, so that case waits for a Manager. A reviewed commit takes a
// catalogued Subscription too, provided dir lies inside its root. Otherwise
// the returned outcome stays pending.
func (s *Seeder) commit(ctx context.Context, libraryID store.LibraryID, dir string, match *seedMatch, reviewed bool) (int, store.SeedFolder, error) {
	st := s.poller.store
	strong, matched, duplicates := match.counts()
	outcome := store.SeedFolder{
		LibraryID: libraryID, Folder: dir, State: store.SeedFolderPending,
		ProposedFeedURL: match.feed.url, ProposedTitle: match.feed.title,
		FileCount: len(match.files), StrongCount: strong, MatchedCount: matched, DuplicateCount: duplicates,
	}
	subscription, _, err := st.GetOrCreateSubscription(ctx, store.Subscription{
		LibraryID: libraryID, FeedURL: match.feed.url, Root: dir, Title: match.feed.title,
	}, s.poller.now())
	if err != nil {
		return 0, outcome, err
	}
	if !s.claimSeed(subscription.ID) {
		return 0, outcome, nil
	}
	defer s.poller.continuePoll(subscription.ID, false)
	entries, err := st.SubscriptionEntries(ctx, subscription.ID)
	if err != nil {
		return 0, outcome, err
	}
	if reviewed {
		if !seedFolderWithin(subscription.Root, dir) {
			return 0, outcome, nil
		}
	} else if len(entries) > 0 || filepath.Clean(subscription.Root) != dir {
		return 0, outcome, nil
	}
	associated := 0
	for i, file := range match.files {
		pick := match.picks[i]
		if pick.entry < 0 || pick.duplicate {
			continue
		}
		guid := match.feed.entries[pick.entry].GUID
		_, err := st.AssociateSubscriptionEntryMedia(ctx, subscription.ID, guid, file.MediaID, s.poller.now())
		if errors.Is(err, store.ErrSubscriptionEntryCollision) {
			continue
		}
		if err != nil {
			return associated, outcome, err
		}
		associated++
	}
	outcome.State = store.SeedFolderAccepted
	outcome.SubscriptionID = subscription.ID
	return associated, outcome, nil
}

// seedFolderWithin reports whether dir is root or lies below it.
func seedFolderWithin(root, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// seedFile is a SeedFile with the hints its tags carry.
type seedFile struct {
	store.SeedFile
	feedURL   string
	entryGUID string
	album     string
	title     string
	date      time.Time
}

func (s *Seeder) readGroup(ctx context.Context, files []store.SeedFile) ([]seedFile, error) {
	group := make([]seedFile, 0, len(files))
	for _, file := range files {
		hinted := seedFile{SeedFile: file, title: file.Title}
		if s.tags != nil {
			tags, err := s.tags(ctx, file.Path)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				tags = nil // an unreadable file still matches by name and title
			}
			hinted.feedURL = firstTag(tags, s.hints.FeedURL)
			hinted.entryGUID = firstTag(tags, s.hints.EntryGUID)
			hinted.album = firstTag(tags, s.hints.Album)
			if title := firstTag(tags, s.hints.Title); title != "" {
				hinted.title = title
			}
			hinted.date = parseSeedDate(firstTag(tags, s.hints.Date))
		}
		group = append(group, hinted)
	}
	return group, nil
}

func firstTag(tags map[string]string, keys []string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(tags[key]); value != "" {
			return value
		}
	}
	return ""
}

func parseSeedDate(value string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// bestCandidate tries the feed the group's tags name most often, else the
// directory's top results for the album or folder name, and keeps the feed
// with the most strong, then most total, matches. nil means no feed matched.
func (s *Seeder) bestCandidate(ctx context.Context, group []seedFile, feeds map[string]*seedFeed) *seedMatch {
	var best *seedMatch
	for _, candidate := range s.candidates(ctx, group) {
		feed, err := s.fetch(ctx, candidate, feeds)
		if err != nil {
			continue // unreachable candidates leave the group for review
		}
		match := matchGroup(group, feed)
		strong, matched, _ := match.counts()
		if matched == 0 {
			continue
		}
		if best == nil {
			best = match
			continue
		}
		bestStrong, bestMatched, _ := best.counts()
		if strong > bestStrong || (strong == bestStrong && matched > bestMatched) {
			best = match
		}
	}
	return best
}

func (s *Seeder) candidates(ctx context.Context, group []seedFile) []string {
	if tagged := majority(group, func(f seedFile) string { return f.feedURL }); tagged != "" {
		return []string{tagged}
	}
	if s.search == nil || len(group) == 0 {
		return nil
	}
	query := majority(group, func(f seedFile) string { return f.album })
	if query == "" {
		query = filepath.Base(filepath.Dir(group[0].Path))
	}
	urls, err := s.search(ctx, query)
	if err != nil {
		return nil
	}
	return urls[:min(len(urls), seedSearchCandidates)]
}

func majority(group []seedFile, value func(seedFile) string) string {
	counts := map[string]int{}
	best, bestCount := "", 0
	for _, file := range group {
		v := value(file)
		if v == "" {
			continue
		}
		counts[v]++
		if counts[v] > bestCount || (counts[v] == bestCount && v < best) {
			best, bestCount = v, counts[v]
		}
	}
	return best
}

// seedFeed is a fetched candidate feed. A Seed run fetches each URL once.
type seedFeed struct {
	url     string
	title   string
	entries []scrape.FeedEntry
	err     error
}

func (s *Seeder) fetch(ctx context.Context, feedURL string, feeds map[string]*seedFeed) (*seedFeed, error) {
	if cached, ok := feeds[feedURL]; ok {
		return cached, cached.err
	}
	feed := &seedFeed{url: feedURL}
	result, err := s.poller.engine.FetchFeed(ctx, feedURL, "", "", "")
	if err == nil {
		var document scrape.FeedDocument
		document, err = scrape.ParseFeed(result.Data)
		if err == nil {
			feed.title = document.Title
			feed.entries = catalogueEntries(document)
		}
	}
	if err != nil {
		// The engine's error may quote the URL, which is secret class.
		feed.err = errors.New("seed candidate feed could not be read")
	}
	feeds[feedURL] = feed
	return feed, feed.err
}

// seedPick is one file's match: the feed entry index (-1 for none), its tier
// (1 strongest) and whether another file already claimed that entry.
type seedPick struct {
	entry     int
	tier      int
	duplicate bool
}

type seedMatch struct {
	feed  *seedFeed
	files []seedFile
	picks []seedPick
}

// counts reports strong (tier 1 or 2) and total matches, duplicates excluded,
// and the duplicates.
func (m *seedMatch) counts() (strong, matched, duplicates int) {
	for _, pick := range m.picks {
		switch {
		case pick.entry < 0:
		case pick.duplicate:
			duplicates++
		default:
			matched++
			if pick.tier <= 2 {
				strong++
			}
		}
	}
	return strong, matched, duplicates
}

// matchGroup gives each file its best entry, then lets each entry go to one
// file: the strongest tier first, then path order. A losing file is a
// duplicate and stays a plain Library file.
func matchGroup(group []seedFile, feed *seedFeed) *seedMatch {
	match := &seedMatch{feed: feed, files: group, picks: make([]seedPick, len(group))}
	byGUID := map[string]int{}
	// A host that names every file alike (".../42/media.mp3") says nothing by
	// name, so a name several entries share maps to none of them (-1).
	byName := map[string]int{}
	byTitle := map[string][]int{}
	for i, entry := range feed.entries {
		if _, ok := byGUID[entry.GUID]; !ok && entry.GUID != "" {
			byGUID[entry.GUID] = i
		}
		if name := enclosureName(entry.EnclosureURL); name != "" {
			if _, ok := byName[name]; ok {
				byName[name] = -1
			} else {
				byName[name] = i
			}
		}
		if title := normalizeSeedTitle(entry.Title); title != "" {
			byTitle[title] = append(byTitle[title], i)
		}
	}
	for i, file := range group {
		pick := seedPick{entry: -1}
		if at, ok := byGUID[file.entryGUID]; ok && file.entryGUID != "" {
			pick = seedPick{entry: at, tier: 1}
		} else if at, ok := byName[strings.ToLower(filepath.Base(file.Path))]; ok && at >= 0 {
			pick = seedPick{entry: at, tier: 2}
		} else {
			for _, at := range byTitle[normalizeSeedTitle(file.title)] {
				if closeEnough(file, feed.entries[at]) {
					pick = seedPick{entry: at, tier: 3}
					break
				}
			}
		}
		match.picks[i] = pick
	}
	order := make([]int, len(group))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, pb := match.picks[order[a]], match.picks[order[b]]
		if pa.tier != pb.tier {
			return pa.tier < pb.tier
		}
		return group[order[a]].Path < group[order[b]].Path
	})
	claimed := map[int]bool{}
	for _, i := range order {
		pick := &match.picks[i]
		if pick.entry < 0 {
			continue
		}
		if claimed[pick.entry] {
			pick.duplicate = true
			continue
		}
		claimed[pick.entry] = true
	}
	return match
}

// closeEnough is tier 3's date and duration check. Each side counts only when
// both know it, and at least one must be known: a title alone is too weak.
func closeEnough(file seedFile, entry scrape.FeedEntry) bool {
	checked := false
	if !file.date.IsZero() && !entry.PublishedAt.IsZero() {
		gap := file.date.Sub(entry.PublishedAt)
		if gap < 0 {
			gap = -gap
		}
		if gap > 48*time.Hour {
			return false
		}
		checked = true
	}
	if file.DurationSeconds > 0 && entry.DurationSeconds > 0 {
		gap := int64(file.DurationSeconds) - entry.DurationSeconds
		if gap < 0 {
			gap = -gap
		}
		tolerance := max(10, entry.DurationSeconds*3/100)
		if gap > tolerance {
			return false
		}
		checked = true
	}
	return checked
}

func enclosureName(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Path == "" {
		return ""
	}
	name := path.Base(parsed.Path)
	if unescaped, err := url.PathUnescape(name); err == nil {
		name = unescaped
	}
	if name == "/" || name == "." {
		return ""
	}
	return strings.ToLower(name)
}

func normalizeSeedTitle(title string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(title) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
			continue
		}
		space = true
	}
	return b.String()
}

type seedPayload struct {
	Version   int    `json:"version"`
	LibraryID string `json:"libraryID"`
	Folder    string `json:"folder"`
}

// NewSeedJob builds the job that seeds folder of a Library. One job per
// folder may be queued at a time.
func NewSeedJob(libraryID store.LibraryID, folder string, createdAt time.Time) (store.Job, error) {
	folder = filepath.Clean(folder)
	payload, err := json.Marshal(seedPayload{Version: 1, LibraryID: string(libraryID), Folder: folder})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      SeedJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(SeedJobKind) + ":" + string(libraryID) + ":" + folder,
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// SeedHandler runs a seed job. A rerun is cheap: settled groups are skipped.
func SeedHandler(s *Seeder) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload seedPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return jobs.Result{}, err
		}
		if payload.LibraryID == "" || payload.Folder == "" {
			return jobs.Result{}, errors.New("seed job needs a Library and a folder")
		}
		report, err := s.Seed(ctx, store.LibraryID(payload.LibraryID), payload.Folder)
		if err != nil {
			return jobs.Result{}, err
		}
		pending := 0
		for _, folder := range report.Folders {
			if folder.State == store.SeedFolderPending {
				pending++
			}
		}
		s.poller.logger.InfoContext(ctx, "subscription seed finished",
			"folders", len(report.Folders), "settled", report.Settled, "pending", pending, "associated", report.Associated)
		return jobs.Result{}, nil
	}
}

// claimSeed takes the poller's in-flight guard for id without asking a poll
// that holds it to run again; continuePoll(id, false) releases it.
func (s *Seeder) claimSeed(id store.SubscriptionID) bool {
	p := s.poller
	p.inflightMu.Lock()
	defer p.inflightMu.Unlock()
	if _, busy := p.inflight[id]; busy {
		return false
	}
	if p.inflight == nil {
		p.inflight = map[store.SubscriptionID]bool{}
	}
	p.inflight[id] = false
	return true
}
