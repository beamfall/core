package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/proxytee"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// Feed preview (CORE-3672). The feed is read with the same egress-guarded
// engine the follow probe uses, and a selected entry streams through the same
// proxy-tee, whose origin opener runs the SSRF gate on every enclosure fetch.
// No Subscription is created: the enclosure URL waits in a bounded in-memory
// table (server-only, never persisted) until playback resolves the Media.

const (
	previewStreamTTL  = 4 * time.Hour
	previewStreamCap  = 256
	previewTitleFloor = "Untitled"
)

type feedPreviewer struct {
	poller *ingest.Poller
	tee    *proxytee.Service
	now    func() time.Time

	mu      sync.Mutex
	streams map[store.MediaID]previewStreamEntry
}

type previewStreamEntry struct {
	stream  playback.PreviewStream
	expires time.Time
}

func newFeedPreviewer(poller *ingest.Poller, tee *proxytee.Service) *feedPreviewer {
	return &feedPreviewer{poller: poller, tee: tee, now: time.Now, streams: map[store.MediaID]previewStreamEntry{}}
}

func (p *feedPreviewer) PreviewFeed(ctx context.Context, library store.LibraryID, feedURL, entryID string, limit int) (graph.FeedPreviewListing, error) {
	title, entries, err := p.poller.PreviewFeed(ctx, feedURL, 0)
	if err != nil {
		return graph.FeedPreviewListing{}, err
	}
	listing := graph.FeedPreviewListing{Title: title}
	var selected *scrape.FeedEntry
	for i := range entries {
		entry := &entries[i]
		id := store.PreviewEntryID(entry.GUID)
		if entryID != "" && id == entryID {
			selected = entry
		}
		if limit <= 0 || len(listing.Entries) < limit {
			listing.Entries = append(listing.Entries, graph.FeedPreviewEntry{
				EntryID:         id,
				Title:           strings.TrimSpace(entry.Title),
				PublishedAt:     entry.PublishedAt,
				DurationSeconds: entry.DurationSeconds,
			})
		}
	}
	if entryID == "" {
		return listing, nil
	}
	if selected == nil {
		return graph.FeedPreviewListing{}, graph.ErrPreviewEntryNotFound
	}
	mediaTitle := strings.TrimSpace(selected.Title)
	if mediaTitle == "" {
		mediaTitle = previewTitleFloor
	}
	container, codec := playback.EnclosureFormat(selected.EnclosureType)
	key := store.PreviewStreamKey(feedURL, selected.GUID)
	mediaID, err := p.tee.EnsureRegistered(ctx, proxytee.Registration{
		LibraryID: library,
		GUID:      key,
		Title:     mediaTitle,
		Container: container,
		Codec:     codec,
		Class:     store.MediaClassAudio,
		OriginURL: selected.EnclosureURL,
		FeedURL:   feedURL,
	})
	if err != nil {
		return graph.FeedPreviewListing{}, err
	}
	p.remember(mediaID, playback.PreviewStream{
		FeedStream: playback.FeedStream{
			LibraryID: library,
			Key:       key,
			OriginURL: selected.EnclosureURL,
			FeedURL:   feedURL,
		},
		EnclosureType: selected.EnclosureType,
	})
	listing.MediaID = mediaID
	return listing, nil
}

func (p *feedPreviewer) remember(mediaID store.MediaID, stream playback.PreviewStream) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, entry := range p.streams {
		if !entry.expires.After(now) {
			delete(p.streams, id)
		}
	}
	for len(p.streams) >= previewStreamCap {
		var oldest store.MediaID
		var oldestAt time.Time
		for id, entry := range p.streams {
			if oldest == "" || entry.expires.Before(oldestAt) {
				oldest, oldestAt = id, entry.expires
			}
		}
		delete(p.streams, oldest)
	}
	p.streams[mediaID] = previewStreamEntry{stream: stream, expires: now.Add(previewStreamTTL)}
}

// PreviewStreamForMedia resolves a previewed Media's origin for playback.
func (p *feedPreviewer) PreviewStreamForMedia(_ context.Context, mediaID store.MediaID) (playback.PreviewStream, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.streams[mediaID]
	if !ok || !entry.expires.After(p.now()) {
		delete(p.streams, mediaID)
		return playback.PreviewStream{}, false
	}
	return entry.stream, true
}
