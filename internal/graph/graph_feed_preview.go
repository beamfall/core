package graph

import (
	"context"
	"errors"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Feed preview (CORE-3672): list a feed's recent entries and stream one before
// the feed is followed. Nothing here creates a Subscription: the entry plays
// through the proxy-tee as a file-less Media and its progress follows the
// listener onto the Subscription's Media if they follow later.

// previewEntryLimit bounds how many recent entries a preview lists.
const previewEntryLimit = 25

// ErrPreviewEntryNotFound reports that a preview names an entry the feed no
// longer lists.
var ErrPreviewEntryNotFound = errors.New("feed entry not found")

// ErrPreviewLimit reports that the caller, or the server, has too many
// unplayed previews open or is previewing too fast.
var ErrPreviewLimit = errors.New("feed preview throttled")

// FeedPreviewEntry is one entry a feed preview lists.
type FeedPreviewEntry struct {
	EntryID         string
	Title           string
	PublishedAt     time.Time
	DurationSeconds int64
}

// FeedPreviewListing is what a previewer returns: the feed's title, its recent
// entries and, when an entry was selected, the Media it plays as.
type FeedPreviewListing struct {
	Author, Description string
	EntryCount          int
	Title               string
	Entries             []FeedPreviewEntry
	MediaID             store.MediaID
}

// FeedPreviewer fetches a public feed through the egress-guarded feed engine,
// lists its recent entries and, when entryID is set, registers that entry's
// origin stream. It stores no Subscription.
type FeedPreviewer interface {
	PreviewFeed(ctx context.Context, owner string, library store.LibraryID, feedURL, entryID string, limit int) (FeedPreviewListing, error)
}

// SetFeedPreviewer wires the previewer previewFeed uses.
func (h *Handler) SetFeedPreviewer(previewer FeedPreviewer) {
	h.feedPreviewer = previewer
}

// FeedPreviewEntryInfo is one previewed entry. The enclosure URL and the feed
// GUID never leave the server; EntryID is a hash of the GUID.
type FeedPreviewEntryInfo struct {
	EntryID         string `json:"entryID"`
	Title           string `json:"title"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	DurationSeconds int64  `json:"durationSeconds"`
}

// FeedPreviewInfo is a feed preview. MediaID is set only when an entry was
// selected; the client plays it through the ordinary playback decision.
type FeedPreviewInfo struct {
	Author      string                 `json:"author,omitempty"`
	Description string                 `json:"description,omitempty"`
	EntryCount  int                    `json:"entryCount"`
	Title       string                 `json:"title"`
	Entries     []FeedPreviewEntryInfo `json:"entries"`
	MediaID     string                 `json:"mediaID,omitempty"`
}

func (h *Handler) previewFeed(ctx context.Context, scope auth.Scope, req request) (FeedPreviewInfo, error) {
	if err := h.mayFollowFeeds(ctx, scope, "preview feeds"); err != nil {
		return FeedPreviewInfo{}, err
	}
	feedURL := strings.TrimSpace(stringVar(req, "feedURL"))
	if feedURL == "" {
		return FeedPreviewInfo{}, clientError("feedURL is required")
	}
	if !publicFeedURL(feedURL) {
		return FeedPreviewInfo{}, clientError("feedURL must be a public http or https address")
	}
	library, err := h.followLibrary(ctx, scope, trimmedVariable(req, "libraryID"))
	if err != nil {
		return FeedPreviewInfo{}, err
	}
	if h.feedPreviewer == nil {
		return FeedPreviewInfo{}, clientError("feed preview unavailable")
	}
	listing, err := h.feedPreviewer.PreviewFeed(ctx, previewOwner(scope), library, feedURL, trimmedVariable(req, "entryID"), previewEntryLimit)
	if errors.Is(err, ErrPreviewEntryNotFound) {
		return FeedPreviewInfo{}, clientError("feed entry not found")
	}
	if errors.Is(err, ErrPreviewLimit) {
		return FeedPreviewInfo{}, clientError("feed preview throttled")
	}
	if err != nil {
		return FeedPreviewInfo{}, clientError("feed could not be read: " + string(h.classifyFeedError(err)))
	}
	info := FeedPreviewInfo{Author: previewText(listing.Author, 200), Description: previewText(listing.Description, 3000), EntryCount: listing.EntryCount, Title: strings.TrimSpace(listing.Title), Entries: make([]FeedPreviewEntryInfo, 0, len(listing.Entries)), MediaID: string(listing.MediaID)}
	for _, entry := range listing.Entries {
		info.Entries = append(info.Entries, FeedPreviewEntryInfo{
			EntryID:         entry.EntryID,
			Title:           entry.Title,
			PublishedAt:     formatOptionalTime(entry.PublishedAt),
			DurationSeconds: max(0, entry.DurationSeconds),
		})
	}
	return info, nil
}

// previewOwner names who a preview counts against.
func previewOwner(scope auth.Scope) string {
	if scope.ProfileID != "" {
		return string(scope.ProfileID)
	}
	return "session"
}

// Feed summaries can contain publisher HTML. Keep only bounded text, never
// image sources, link targets, markup, or embedded scripts.
func previewText(raw string, limit int) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	for b.Len() < limit*4 {
		switch z.Next() {
		case html.ErrorToken:
			return trimPreviewText(b.String(), limit)
		case html.StartTagToken:
			tag, _ := z.TagName()
			switch string(tag) {
			case "script", "style":
				z.Next()
			case "p", "br", "li", "div":
				b.WriteByte(' ')
			}
		case html.TextToken:
			data := z.Text()
			b.Write(data[:min(len(data), limit*4-b.Len())])
		}
	}
	return trimPreviewText(b.String(), limit)
}

func trimPreviewText(value string, limit int) string {
	text := []rune(strings.Join(strings.Fields(value), " "))
	if len(text) > limit {
		return string(text[:limit-1]) + "…"
	}
	return string(text)
}
