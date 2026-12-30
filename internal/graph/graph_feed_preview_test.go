package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/store"
)

type fakeFeedPreviewer struct {
	calls   int
	lastURL string
	err     error
}

func (f *fakeFeedPreviewer) PreviewFeed(_ context.Context, _ string, _ store.LibraryID, feedURL, entryID string, _ int) (FeedPreviewListing, error) {
	f.calls++
	f.lastURL = feedURL
	if f.err != nil {
		return FeedPreviewListing{}, f.err
	}
	listing := FeedPreviewListing{Title: "Show", Entries: []FeedPreviewEntry{{EntryID: "e1", Title: "One"}}}
	if entryID != "" {
		listing.MediaID = "media-preview"
	}
	return listing, nil
}

const previewFeedMutation = `mutation($feedURL: String!, $libraryID: String, $entryID: String) {
	previewFeed(feedURL: $feedURL, libraryID: $libraryID, entryID: $entryID) { title mediaID entries { entryID title } }
}`

func TestPreviewFeedGatesAndPassesThrough(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)
	previewer := &fakeFeedPreviewer{}
	fx.handler.SetFeedPreviewer(previewer)

	_, resp := rawGraph(t, fx.handler, authorizeManagedProfile, previewFeedMutation,
		map[string]any{"feedURL": "https://example.test/feed.xml", "libraryID": "library-local"})
	wantGraphError(t, resp, ErrorCodeForbidden, "adult profile required to preview feeds")

	for _, bad := range []string{"ftp://example.test/feed.xml", "https://user:pw@example.test/feed.xml", "not a url"} {
		_, resp = rawGraph(t, fx.handler, authorizeManager, previewFeedMutation,
			map[string]any{"feedURL": bad, "libraryID": "library-local"})
		if len(resp.Errors) == 0 {
			t.Fatalf("feedURL %q accepted", bad)
		}
	}
	if previewer.calls != 0 {
		t.Fatalf("previewer called %d times for refused requests", previewer.calls)
	}

	var got FeedPreviewInfo
	execGraph(t, fx.handler, authorizeManager, previewFeedMutation,
		map[string]any{"feedURL": "https://example.test/feed.xml", "libraryID": "library-local", "entryID": "e1"}, "previewFeed", &got)
	if got.MediaID != "media-preview" || len(got.Entries) != 1 || previewer.calls != 1 {
		t.Fatalf("previewFeed = %+v calls %d", got, previewer.calls)
	}
}
