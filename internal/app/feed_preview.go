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
	previewStreamCap  = 64
	previewOwnerCap   = 8
	previewRateMax    = 12
	previewRateWindow = time.Minute
	previewTitleFloor = "Untitled"
)

type feedPreviewer struct {
	poller *ingest.Poller
	store  *store.Store
	tee    *proxytee.Service
	now    func() time.Time

	mu      sync.Mutex
	streams map[store.MediaID]previewStreamEntry
	starts  map[string][]time.Time
}

type previewStreamEntry struct {
	stream  playback.PreviewStream
	owner   string
	expires time.Time
}

func newFeedPreviewer(poller *ingest.Poller, st *store.Store, tee *proxytee.Service) *feedPreviewer {
	return &feedPreviewer{poller: poller, store: st, tee: tee, now: time.Now, streams: map[store.MediaID]previewStreamEntry{}, starts: map[string][]time.Time{}}
}

func (p *feedPreviewer) PreviewFeed(ctx context.Context, owner string, library store.LibraryID, feedURL, entryID string, limit int) (graph.FeedPreviewListing, error) {
	doc, err := p.poller.PreviewFeed(ctx, feedURL, 0)
	if err != nil {
		return graph.FeedPreviewListing{}, err
	}
	entries := doc.Entries
	listing := graph.FeedPreviewListing{Title: doc.Title, Author: doc.Author, Description: doc.Description, EntryCount: len(entries)}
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
	stableID := store.ProvisionalMediaID(library, key)
	if err := p.admit(ctx, owner, stableID); err != nil {
		return graph.FeedPreviewListing{}, err
	}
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
		p.forget(stableID)
		return graph.FeedPreviewListing{}, err
	}
	p.remember(mediaID, owner, playback.PreviewStream{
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

// admit reserves a preview slot before anything is registered. An entry that is
// already live is reused. A new one is refused when the owner or the server
// holds too many unplayed previews, or the owner starts them too fast. Expired
// previews are retired first, so their slots free up.
func (p *feedPreviewer) admit(ctx context.Context, owner string, id store.MediaID) error {
	now := p.now()
	p.mu.Lock()
	expired := p.reapLocked(now)
	if entry, ok := p.streams[id]; ok {
		entry.expires = now.Add(previewStreamTTL)
		p.streams[id] = entry
		p.mu.Unlock()
		p.retire(ctx, expired)
		return nil
	}
	owned := 0
	for _, entry := range p.streams {
		if entry.owner == owner {
			owned++
		}
	}
	recent := p.starts[owner][:0]
	for _, at := range p.starts[owner] {
		if now.Sub(at) < previewRateWindow {
			recent = append(recent, at)
		}
	}
	var err error
	switch {
	case owned >= previewOwnerCap, len(p.streams) >= previewStreamCap, len(recent) >= previewRateMax:
		err = graph.ErrPreviewLimit
	default:
		p.starts[owner] = append(recent, now)
		p.streams[id] = previewStreamEntry{owner: owner, expires: now.Add(previewStreamTTL)}
	}
	p.mu.Unlock()
	p.retire(ctx, expired)
	return err
}

// forget releases a reservation whose registration failed.
func (p *feedPreviewer) forget(id store.MediaID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry, ok := p.streams[id]; ok && entry.stream.Key == "" {
		delete(p.streams, id)
	}
}

func (p *feedPreviewer) remember(mediaID store.MediaID, owner string, stream playback.PreviewStream) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams[mediaID] = previewStreamEntry{stream: stream, owner: owner, expires: p.now().Add(previewStreamTTL)}
}

// reapLocked removes expired previews from the table and returns their ids.
func (p *feedPreviewer) reapLocked(now time.Time) []store.MediaID {
	var expired []store.MediaID
	for id, entry := range p.streams {
		if !entry.expires.After(now) {
			delete(p.streams, id)
			expired = append(expired, id)
		}
	}
	return expired
}

// retire closes the proxy slot of each unused preview and trashes its Media
// row, so neither outlives the preview's lookup entry.
func (p *feedPreviewer) retire(ctx context.Context, ids []store.MediaID) {
	for _, id := range ids {
		p.tee.Retire(id)
		_ = p.store.TrashPreviewMedia(context.WithoutCancel(ctx), id, p.now())
	}
}

// PreviewStreamForMedia resolves a previewed Media's origin for playback.
func (p *feedPreviewer) PreviewStreamForMedia(_ context.Context, mediaID store.MediaID) (playback.PreviewStream, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.streams[mediaID]
	if !ok || entry.stream.Key == "" || !entry.expires.After(p.now()) {
		return playback.PreviewStream{}, false
	}
	return entry.stream, true
}
