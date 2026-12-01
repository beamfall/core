package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// maxItemArtworkPerPoll bounds the artwork fetches one poll spends on
// items; the rest are picked up by later polls.
const maxItemArtworkPerPoll = 40

// containerStore is the store surface the container publisher needs; *store.Store
// satisfies it.
type containerStore interface {
	LibraryPluginID(ctx context.Context, id store.LibraryID) (string, error)
	UpsertEntity(ctx context.Context, entity store.Entity) error
	UpsertHydratedEntityRelation(ctx context.Context, relation store.EntityRelation) error
	SubscriptionEntries(ctx context.Context, id store.SubscriptionID) ([]store.SubscriptionEntry, error)
	LibraryEncrypted(ctx context.Context, id store.LibraryID) (bool, error)
	Entity(ctx context.Context, id store.EntityID, filter store.LibraryFilter) (store.Entity, error)
}

type containerArtwork interface {
	HasEntityPoster(id store.EntityID) bool
	ImportEntityPoster(ctx context.Context, id store.EntityID, data []byte) error
	HasPoster(id store.MediaID) bool
	ImportPoster(ctx context.Context, id store.MediaID, data []byte) error
	HasArtwork(id store.MediaID, slot string) bool
	ImportArtwork(ctx context.Context, id store.MediaID, slot string, data []byte) error
}

type containerFetcher interface {
	FetchResource(ctx context.Context, rawURL string) ([]byte, error)
}

// subscriptionContainers publishes one container Entity per feed Subscription
// (CORE-3524): the outermost container kind of the Library's plugin that holds
// Media through a single-holder relation, titled by the feed, with the channel
// art as its poster and the feed's items as the held Media. Items
// without their own art inherit the container's. Kind and relation come from the
// plugin bundle, so core names no domain vocabulary; a plugin declaring no
// such kind gets no container.
type subscriptionContainers struct {
	store   containerStore
	bundles interface {
		Bundle(id plugin.ID) (plugin.Bundle, bool)
	}
	artwork containerArtwork
	fetcher containerFetcher
	logger  *slog.Logger
}

func newSubscriptionContainers(st containerStore, bundles interface {
	Bundle(id plugin.ID) (plugin.Bundle, bool)
}, art containerArtwork, fetcher containerFetcher, logger *slog.Logger) *subscriptionContainers {
	return &subscriptionContainers{store: st, bundles: bundles, artwork: art, fetcher: fetcher, logger: logger}
}

// feedContainerKind finds the container kind and holder relation a feed's
// items hang off, or "" when the bundle declares none.
func feedContainerKind(bundle plugin.Bundle) (kind plugin.EntityKind, relation string, ok bool) {
	return identify.SubscriptionContainerKind(bundle)
}

func containerEntityID(library store.LibraryID, kind string, id store.SubscriptionID) store.EntityID {
	return identify.SubscriptionContainerID(library, kind, id)
}

// ContainerMissing reports whether the Subscription's plugin declares a
// container kind and its container Entity does not exist (CORE-3555). An
// encrypted Library never gets a container (its catalogue is not written by
// the poller), so it is never reported missing.
func (p *subscriptionContainers) ContainerMissing(ctx context.Context, subscription store.Subscription) (bool, error) {
	pluginID, err := p.store.LibraryPluginID(ctx, subscription.LibraryID)
	if err != nil || pluginID == "" {
		return false, err
	}
	bundle, ok := p.bundles.Bundle(plugin.ID(pluginID))
	if !ok {
		return false, nil
	}
	kind, _, ok := feedContainerKind(bundle)
	if !ok {
		return false, nil
	}
	encrypted, err := p.store.LibraryEncrypted(ctx, subscription.LibraryID)
	if err != nil || encrypted {
		return false, err
	}
	id := containerEntityID(subscription.LibraryID, kind.Name, subscription.ID)
	_, err = p.store.Entity(ctx, id, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if store.IsEntityNotFound(err) {
		return true, nil
	}
	return false, err
}

func (p *subscriptionContainers) PublishContainer(ctx context.Context, subscription store.Subscription, document scrape.FeedDocument, _ []scrape.FeedEntry) error {
	pluginID, err := p.store.LibraryPluginID(ctx, subscription.LibraryID)
	if err != nil || pluginID == "" {
		return err
	}
	bundle, ok := p.bundles.Bundle(plugin.ID(pluginID))
	if !ok {
		return nil
	}
	kind, relation, ok := feedContainerKind(bundle)
	if !ok {
		return nil
	}
	title := strings.TrimSpace(document.Title)
	if title == "" {
		title = strings.TrimSpace(subscription.Title)
	}
	if title == "" {
		return nil
	}
	id := containerEntityID(subscription.LibraryID, kind.Name, subscription.ID)
	entity := store.Entity{ID: id, LibraryID: subscription.LibraryID, Kind: kind.Name, Title: title}
	declared := map[string]string{}
	for _, field := range kind.Fields {
		declared[field.Name] = field.Type
	}
	addText := func(name, value string) {
		value = strings.TrimSpace(value)
		if value == "" || declared[name] == "" {
			return
		}
		fieldType := store.EntityFieldText
		if declared[name] == "url" {
			fieldType = store.EntityFieldURL
		}
		entity.Fields = append(entity.Fields, store.EntityField{Name: name, Type: fieldType, Text: value})
	}
	addText("summary", document.Description)
	addText("website", document.Link)
	addText("publisher", document.Author)
	if declared["serial"] != "" && document.Serial {
		entity.Fields = append(entity.Fields, store.EntityField{Name: "serial", Type: store.EntityFieldFlag, Flag: true})
	}
	if err := p.store.UpsertEntity(ctx, entity); err != nil {
		return fmt.Errorf("upsert container: %w", err)
	}
	entries, err := p.store.SubscriptionEntries(ctx, subscription.ID)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := p.store.UpsertHydratedEntityRelation(ctx, store.EntityRelation{
			FromEntityID: id, Name: relation, ToMediaID: entry.MediaID, Cardinality: "one",
		}); err != nil {
			return fmt.Errorf("link item: %w", err)
		}
	}
	if !p.applyArtwork(store.WithArtworkOwner(ctx, subscription.LibraryID), id, document, entries) {
		return errArtworkIncomplete
	}
	return nil
}

// errArtworkIncomplete reports a best-effort artwork pass that fetched or
// imported less than it wanted, so the poller retries on a full refetch.
var errArtworkIncomplete = errors.New("container artwork incomplete")

// applyArtwork is best-effort: a failed fetch is logged and the next poll
// retries, because artwork already present is never refetched. It reports
// false when an attempted or budgeted-out fetch left something unfinished.
func (p *subscriptionContainers) applyArtwork(ctx context.Context, id store.EntityID, document scrape.FeedDocument, entries []store.SubscriptionEntry) bool {
	complete := true
	if p.artwork == nil || p.fetcher == nil {
		return true
	}
	var showArt []byte
	if url := document.ArtworkURL; url != "" && !p.artwork.HasEntityPoster(id) {
		data, err := p.fetcher.FetchResource(ctx, url)
		if err == nil {
			err = p.artwork.ImportEntityPoster(ctx, id, data)
		}
		if err != nil {
			p.logger.Debug("container artwork failed", "entity", string(id), "error", err.Error())
			complete = false
		} else {
			showArt = data
		}
	}
	itemArt := map[string]string{}
	for _, entry := range document.Entries {
		if entry.ArtworkURL != "" {
			itemArt[entry.GUID] = entry.ArtworkURL
		}
	}
	pending := make([]store.SubscriptionEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.MediaID != "" && !p.artwork.HasPoster(entry.MediaID) {
			pending = append(pending, entry)
		}
	}
	// Newest items first: they are the ones on the shelves.
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].PublishedAt.After(pending[j].PublishedAt) })
	if showArt == nil && document.ArtworkURL != "" && len(pending) > 0 {
		if data, err := p.fetcher.FetchResource(ctx, document.ArtworkURL); err == nil {
			showArt = data
		}
	}
	fetched := 0
	for _, entry := range pending {
		data := showArt
		own := false
		if url := itemArt[entry.GUID]; url != "" && url != document.ArtworkURL {
			if fetched >= maxItemArtworkPerPoll {
				complete = false
				continue
			}
			fetched++
			fetchedData, err := p.fetcher.FetchResource(ctx, url)
			if err != nil {
				// Never fall back to the container art for an item that has its own:
				// the fallback would be kept as the poster and stop the retry.
				complete = false
				continue
			}
			data, own = fetchedData, true
		}
		if len(data) == 0 {
			continue
		}
		err := p.artwork.ImportPoster(ctx, entry.MediaID, data)
		if err == nil && own && !p.artwork.HasArtwork(entry.MediaID, artwork.SlotThumb) {
			err = p.artwork.ImportArtwork(ctx, entry.MediaID, artwork.SlotThumb, data)
		}
		var locked *artwork.SlotLockedError
		if err != nil && !errors.As(err, &locked) {
			p.logger.Debug("item artwork failed", "error", err.Error())
			complete = false
		}
	}
	return complete
}
