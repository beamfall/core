package scan

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// pinAwareIdentifier is a test double for the PIPE-1 auto-identify pipeline at
// scan's seam. It mirrors the real pipeline's rescan contract: it reads the
// FREEZE-3 match-pin for the scanned file and, when the match is pinned, leaves
// it alone (records a skip) instead of re-identifying. It records every call so
// the test can assert scan triggers identification on each imported item with
// the right (mediaID, fingerprint).
type pinAwareIdentifier struct {
	st          *store.Store
	reidentify  []store.MediaID // items it re-identified (unpinned)
	skipped     []store.MediaID // items it left alone (pinned)
	fingerprint map[store.MediaID]string
}

func (p *pinAwareIdentifier) AutoIdentify(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed ParsedMedia) error {
	if p.fingerprint == nil {
		p.fingerprint = map[store.MediaID]string{}
	}
	p.fingerprint[mediaID] = fingerprint
	pinned, found, err := p.st.MatchPinned(ctx, fingerprint)
	if err != nil {
		return err
	}
	if found && pinned {
		p.skipped = append(p.skipped, mediaID)
		return nil
	}
	p.reidentify = append(p.reidentify, mediaID)
	return nil
}

// TestScanTriggersIdentificationAndPinSurvivesRescan covers PIPE-1 test (c): a
// scan triggers identification on each imported item, and once a match is pinned
// (the "Fix match" pin, FREEZE-3) a later rescan does NOT re-identify it — the
// pin survives the rescan. It also exercises the scan→Identifier wiring: the
// Identifier is invoked with the file's content fingerprint, the pin's key.
func TestScanTriggersIdentificationAndPinSurvivesRescan(t *testing.T) {
	// feature:scan-pipeline
	root := t.TempDir()
	writeScanFile(t, root, "movie.mp4", []byte("video bytes"))
	st := storetest.Open(t)
	ctx := context.Background()
	// A plugin-bound Library: scan resolves the plugin ID that keys the
	// auto-identify pipeline (an unbound Library has no plugin, so nothing to
	// auto-identify against).
	library, err := st.CreateLibrary(ctx, "Films", false, "filmtv", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	identifier := &pinAwareIdentifier{st: st}
	req := Request{LibraryID: library.ID, Root: root}

	// First scan: the item is unpinned, so the pipeline re-identifies it.
	first, err := Scan(ctx, st, nil, nil, nil, nil, identifier, req)
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if len(first.Files) != 1 {
		t.Fatalf("first scan imported %d files, want 1", len(first.Files))
	}
	mediaID := first.Files[0].MediaID
	fingerprint := first.Files[0].ContentFingerprint
	if len(identifier.reidentify) != 1 || identifier.reidentify[0] != mediaID {
		t.Fatalf("first scan did not trigger identification on the import: reidentify=%v", identifier.reidentify)
	}
	if identifier.fingerprint[mediaID] != fingerprint {
		t.Fatalf("identifier saw fingerprint %q, want the scanned %q", identifier.fingerprint[mediaID], fingerprint)
	}

	// Pin the match — the "Fix match" mutation does this so the corrected match
	// survives rescans.
	if ok, err := st.SetMatchPinned(ctx, fingerprint, true); err != nil || !ok {
		t.Fatalf("SetMatchPinned: ok=%v err=%v", ok, err)
	}

	// Bump the file's mtime (content unchanged → same fingerprint, same pin) so
	// the rescan misses the unchanged-file fast-path and fully re-processes the
	// item — the case where the pipeline WOULD re-identify if the pin did not
	// protect it. This is the meaningful rescan: a fast-path skip leaves the
	// match untouched trivially; the pin must hold even when the file is re-walked.
	// A changed but settled mtime (past the ADR-0032 §4 stability window) so the
	// file is re-processed rather than skipped as still-streaming.
	bumped := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(filepath.Join(root, "movie.mp4"), bumped, bumped); err != nil {
		t.Fatal(err)
	}

	// Rescan. The scan triggers identification on the re-processed item, but
	// because it is now pinned the pipeline leaves it alone — the pin survives the
	// rescan rather than being overwritten.
	identifier.reidentify, identifier.skipped = nil, nil
	if _, err := Scan(ctx, st, nil, nil, nil, nil, identifier, req); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if len(identifier.reidentify) != 0 {
		t.Fatalf("rescan re-identified a PINNED match (%v) — the pin must survive", identifier.reidentify)
	}
	if len(identifier.skipped) != 1 || identifier.skipped[0] != mediaID {
		t.Fatalf("rescan did not leave the pinned match alone: skipped=%v", identifier.skipped)
	}

	// The pin is still set after the rescan.
	if pinned, _, err := st.MatchPinned(ctx, fingerprint); err != nil || !pinned {
		t.Fatalf("pin cleared by rescan: pinned=%v err=%v", pinned, err)
	}
}

func TestRescanRetriesAutoIdentifyUntilTheItemIsIdentified(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Summer Picnic/clip01.mov", []byte("family archive bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(context.Background(), "Family Archive", false, "familyarchive", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	// The recording identifier writes nothing, which is what a failed attempt
	// (for example a missing provider credential) leaves behind.
	identifier := &recordingIdentifier{}
	scan := func() Result {
		t.Helper()
		result, err := Scan(context.Background(), st, nil, nil, map[string]FilenameParser{"familyarchive": familyArchiveParser{}}, nil, identifier, Request{
			LibraryID: library.ID,
			Root:      root,
		})
		if err != nil {
			t.Fatalf("Scan returned error: %v", err)
		}
		return result
	}
	result := scan()
	scan()
	if identifier.calls != 2 {
		t.Fatalf("identifier calls after rescan = %d, want 2 (an unidentified item is retried)", identifier.calls)
	}
	if err := st.UpsertMediaFieldsWithSource(context.Background(), result.Files[0].MediaID,
		[]store.MediaField{{Name: "class", Type: store.EntityFieldText, Text: "home-video"}}, store.MutationSourceOperator); err != nil {
		t.Fatal(err)
	}
	scan()
	if identifier.calls != 2 {
		t.Fatalf("identifier calls after identified rescan = %d, want 2 (an identified item is left alone)", identifier.calls)
	}
}

type searchHintIdentifier struct {
	hints []string
}

func (i *searchHintIdentifier) AutoIdentify(_ context.Context, _ store.MediaID, _, _ string, parsed ParsedMedia) error {
	i.hints = append(i.hints, parsed.Hints["collection"])
	return nil
}

func (*searchHintIdentifier) PluginEmbeddedTagHints(string) map[string]string {
	return map[string]string{"collection_tag": "collection"}
}

func TestRescanRetryRecoversEmbeddedSearchHints(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "Summer Picnic/clip01.mov", []byte("archive bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Archive", false, "familyarchive", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	prober := poolProbeFunc(func(context.Context, string) (ffmpeg.Probe, error) {
		return ffmpeg.Probe{HasVideo: true, DurationSeconds: 30, Tags: map[string]string{"collection_tag": "Summer"}}, nil
	})
	parsers := map[string]FilenameParser{"familyarchive": familyArchiveParser{}}
	for _, wantUnchanged := range []bool{false, true} {
		identifier := &searchHintIdentifier{}
		result, err := Scan(ctx, st, prober, nil, parsers, nil, identifier, Request{LibraryID: library.ID, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if unchanged := result.FilesAdded == 0 && result.FilesChanged == 0; unchanged != wantUnchanged {
			t.Fatalf("scan unchanged = %t, want %t", unchanged, wantUnchanged)
		}
		if len(identifier.hints) != 1 || identifier.hints[0] != "Summer" {
			t.Fatalf("scan unchanged = %t, got hints %q, want [Summer]", wantUnchanged, identifier.hints)
		}
	}
}

// tagTitleParser titles an item from its embedded title tag when the probe
// has one, as a music parser does, and from the filename otherwise.
type tagTitleParser struct{}

func (tagTitleParser) Parse(_ string, probe ParseProbe) (ParsedMedia, bool) {
	if title := probe.Tags["title"]; title != "" {
		return ParsedMedia{Title: title, Class: "home-video"}, true
	}
	return ParsedMedia{Title: "Opening Light", Class: "home-video"}, true
}

type titleRecordingIdentifier struct{ searchHintIdentifier }

func (i *titleRecordingIdentifier) AutoIdentify(_ context.Context, _ store.MediaID, _, _ string, parsed ParsedMedia) error {
	i.hints = append(i.hints, parsed.Title)
	return nil
}

// A fast-path retry that probes the file again scores the title the probe
// gives, as the first import did, not the filename-only title (CORE-3866).
func TestRescanRetryScoresTheProbedTitle(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "Concert/01 - Opening Light.mov", []byte("concert bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Archive", false, "familyarchive", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	prober := poolProbeFunc(func(context.Context, string) (ffmpeg.Probe, error) {
		return ffmpeg.Probe{HasVideo: true, DurationSeconds: 30, Tags: map[string]string{"title": "Opening Light (Live)", "collection_tag": "Concert"}}, nil
	})
	parsers := map[string]FilenameParser{"familyarchive": tagTitleParser{}}
	for _, wantUnchanged := range []bool{false, true} {
		identifier := &titleRecordingIdentifier{}
		result, err := Scan(ctx, st, prober, nil, parsers, nil, identifier, Request{LibraryID: library.ID, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if unchanged := result.FilesAdded == 0 && result.FilesChanged == 0; unchanged != wantUnchanged {
			t.Fatalf("scan unchanged = %t, want %t", unchanged, wantUnchanged)
		}
		if len(identifier.hints) != 1 || identifier.hints[0] != "Opening Light (Live)" {
			t.Fatalf("scan unchanged = %t, scored titles %q, want [Opening Light (Live)]", wantUnchanged, identifier.hints)
		}
	}
}

// TestRetryUnmatchedRescanRescoresQueuedItems covers CORE-3866: an unchanged
// file whose last auto-identify attempt left it in the Unmatched queue (here a
// score from an older scorer) is left alone by a normal rescan, but a rescan
// requested to retry the unmatched backlog re-runs identification on it, so a
// scorer that has since improved can match it.
func TestRetryUnmatchedRescanRescoresQueuedItems(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "Summer Picnic/clip01.mov", []byte("family archive bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Family Archive", false, "familyarchive", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	identifier := &recordingIdentifier{}
	scan := func(retry bool) {
		t.Helper()
		if _, err := Scan(ctx, st, nil, nil, map[string]FilenameParser{"familyarchive": familyArchiveParser{}}, nil, identifier, Request{
			LibraryID: library.ID, Root: root, RetryUnmatched: retry,
		}); err != nil {
			t.Fatalf("Scan(retry=%t): %v", retry, err)
		}
	}
	scan(false)
	if identifier.calls != 1 {
		t.Fatalf("identifier calls after first scan = %d, want 1", identifier.calls)
	}
	if err := st.QueueUnmatched(ctx, store.UnmatchedItem{
		MediaID: identifier.mediaID, PluginID: "familyarchive", ScraperID: "archive-search",
		Confidence: 0.53, Threshold: 0.75, CandidateTitle: "Summer Picnic",
	}); err != nil {
		t.Fatal(err)
	}
	scan(false)
	if identifier.calls != 1 {
		t.Fatalf("identifier calls after normal rescan = %d, want 1 (a queued item waits for review)", identifier.calls)
	}
	scan(true)
	if identifier.calls != 2 {
		t.Fatalf("identifier calls after retry-unmatched rescan = %d, want 2 (the queued item is re-scored)", identifier.calls)
	}
}

// TestRetryUnmatchedJobPayloadRoundTrips checks the retry flag survives the
// durable job payload and gets its own dedupe key, so a queued normal scan of
// the same root never swallows a retry request (CORE-3866).
func TestRetryUnmatchedJobPayloadRoundTrips(t *testing.T) {
	root := t.TempDir()
	normal, err := NewJob(JobRequest{LibraryID: "library-tv", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := NewJob(JobRequest{LibraryID: "library-tv", Root: root, RetryUnmatched: true})
	if err != nil {
		t.Fatal(err)
	}
	if normal.DedupeKey == retry.DedupeKey {
		t.Fatalf("retry dedupe key %q equals the normal scan's", retry.DedupeKey)
	}
	req, err := requestFromJobPayload(retry.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !req.RetryUnmatched || req.Backfill {
		t.Fatalf("decoded request = %+v, want RetryUnmatched only", req)
	}
	req, err = requestFromJobPayload(normal.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if req.RetryUnmatched {
		t.Fatalf("normal scan decoded with RetryUnmatched")
	}
}

// trackTagParser reads the title and year from the embedded tags, as the
// music parser does, and falls back to the bare filename. It declares no
// embedded tag hints.
type trackTagParser struct{}

func (trackTagParser) ReadsEmbeddedTags() {}

func (trackTagParser) Parse(path string, probe ParseProbe) (ParsedMedia, bool) {
	if title := probe.Tags["title"]; title != "" {
		year, _ := strconv.Atoi(probe.Tags["date"])
		return ParsedMedia{Title: title, Year: year, Class: "audio"}, true
	}
	return ParsedMedia{Title: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), Class: "audio"}, true
}

// A track first scanned before its plugin's scorer was registered gets its
// auto-identify retry on an unchanged rescan. The fast path skips the probe,
// so the retry probes again and scores the tag title and year, never the
// filename "07" that contradicts them, even for a plugin with no embedded
// tag hints (CORE-3026).
func TestRescanRetryScoresTagTitleNotContradictingFilename(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "Album/07.flac", []byte("track bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	prober := poolProbeFunc(func(context.Context, string) (ffmpeg.Probe, error) {
		return ffmpeg.Probe{AudioCodec: "flac", DurationSeconds: 241, Tags: map[string]string{"title": "Northern Lights", "date": "1998"}}, nil
	})
	parsers := map[string]FilenameParser{"music": trackTagParser{}}
	if _, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: library.ID, Root: root}); err != nil {
		t.Fatal(err)
	}
	identifier := &recordingIdentifier{}
	result, err := Scan(ctx, st, prober, nil, parsers, nil, identifier, Request{LibraryID: library.ID, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if result.FilesAdded != 0 || result.FilesChanged != 0 {
		t.Fatalf("rescan added %d, changed %d files; want an unchanged file", result.FilesAdded, result.FilesChanged)
	}
	if identifier.calls != 1 {
		t.Fatalf("auto-identify calls = %d, want 1", identifier.calls)
	}
	if got := identifier.parsed; got.Title != "Northern Lights" || got.Year != 1998 {
		t.Fatalf("retry scored title %q year %d, want the tag title %q and year 1998", got.Title, got.Year, "Northern Lights")
	}
}
