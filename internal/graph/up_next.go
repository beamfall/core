package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// NextItemDescription decorates playbackInfo's declared next item for an Up
// Next card (CORE-3350): its stored artwork, as the same serve URL party
// entries carry, and its artist. The artist is the first Entity linked by the
// Library plugin's declared artist relation (ScrobbleMatch.ArtistConfirm), so
// core names no music relation itself and items whose plugin declares none get
// no artist. Reads use the caller's Library filter. It decorates, never gates:
// any miss leaves the field empty.
func (h *Handler) NextItemDescription(ctx context.Context, scope auth.Scope, id store.MediaID) playback.NextDescription {
	return playback.NextDescription{
		Artist:     h.mediaArtist(ctx, scope, id),
		ArtworkURL: h.partyArtworkURL(id),
	}
}

func (h *Handler) mediaArtist(ctx context.Context, scope auth.Scope, id store.MediaID) string {
	if h.store == nil || h.plugins == nil {
		return ""
	}
	libraryID, err := h.store.MediaLibrary(ctx, id)
	if err != nil {
		return ""
	}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return ""
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok || bundle.ScrobbleMatch == nil {
		return ""
	}
	for _, relation := range bundle.ScrobbleMatch.ArtistConfirm {
		if relation == "" {
			continue
		}
		related, err := h.store.EntitiesForMedia(ctx, id, relation, scope.LibraryFilter())
		if err != nil {
			continue
		}
		for _, item := range related {
			if item.Entity.Title != "" {
				return item.Entity.Title
			}
		}
	}
	return ""
}
