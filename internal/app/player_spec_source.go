package app

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// playerSpecPluginStore is the store surface the Player Spec source reads.
type playerSpecPluginStore interface {
	LibraryPluginID(ctx context.Context, id store.LibraryID) (string, error)
	MediaHolderLinks(ctx context.Context, libraryID store.LibraryID, mediaID store.MediaID) ([]store.EntityLink, error)
}

// newPlayerSpecSource builds the production ADR-0246 layer source: the
// plugin that owns the item's Library, with its declared specs, vocabulary
// and trust (§4.1), plus the item's entity kind and media class in that
// vocabulary (§4.2). A package variable so tests can swap the registry.
var newPlayerSpecSource = func(st playerSpecPluginStore, plugins *plugin.Registry) playback.PlayerSpecSource {
	return func(ctx context.Context, _ auth.Scope, media store.Media) playback.PlayerSpecLayers {
		layers := playback.PlayerSpecLayers{MediaClass: string(media.Class)}
		if st == nil || plugins == nil || media.LibraryID == "" {
			return layers
		}
		pluginID, err := st.LibraryPluginID(ctx, media.LibraryID)
		if err != nil || pluginID == "" {
			return layers
		}
		id := plugin.ID(pluginID)
		bundle, ok := plugins.Bundle(id)
		if !ok {
			return layers
		}
		layers.Plugin = playerSpecPlugin(bundle, playerSpecTrust(plugins, id))
		layers.EntityKind = playerSpecHolderKind(ctx, st, bundle, media)
		return layers
	}
}

// playerSpecTrust maps a plugin's standing to the ADR-0246 §4.1 trust names.
// Compiled-in plugins are Bundled; installed ones carry their verified trust
// state, and anything but Trusted is refused by the resolver.
func playerSpecTrust(plugins *plugin.Registry, id plugin.ID) string {
	if plugins.Builtin(id) {
		return playerspec.TrustBundled
	}
	standing, ok := plugins.Standing(id)
	if !ok {
		return string(plugin.PluginUnrecognized)
	}
	return string(standing.TrustState)
}

func playerSpecPlugin(bundle plugin.Bundle, trust string) *playerspec.Plugin {
	out := &playerspec.Plugin{
		ID:      string(bundle.ID),
		Version: bundle.Version,
		Trust:   trust,
		// A Bundled or Trusted plugin's handlers run, so its action: entries
		// stand; the resolver drops the whole plugin layer otherwise.
		ActionsAllowed: trust == playerspec.TrustBundled || trust == playerspec.TrustTrusted,
		MediaClasses:   append([]string(nil), bundle.MediaClasses...),
	}
	for _, action := range bundle.Actions {
		out.Actions = append(out.Actions, action.ID)
	}
	for _, kind := range bundle.EntityKinds {
		out.EntityKinds = append(out.EntityKinds, kind.Name)
	}
	for _, spec := range bundle.PlayerSpecs {
		raw, err := json.Marshal(spec)
		if err != nil {
			continue
		}
		out.Specs = append(out.Specs, raw)
	}
	return out
}

// playerSpecHolderKind returns the kind of the Entity that holds the Media as
// its container: a bundle-declared relation to Media with cardinality "one"
// (a series holding its items). Credits and other many-relations do not decide
// how an item plays. No container leaves the kind empty, which selects the
// plugin's media-class or catch-all spec.
func playerSpecHolderKind(ctx context.Context, st playerSpecPluginStore, bundle plugin.Bundle, media store.Media) string {
	links, err := st.MediaHolderLinks(ctx, media.LibraryID, media.ID)
	if err != nil {
		return ""
	}
	var kinds []string
	for _, link := range links {
		if holdsMediaOne(bundle, link.Kind, link.Relation) && !slices.Contains(kinds, link.Kind) {
			kinds = append(kinds, link.Kind)
		}
	}
	slices.Sort(kinds)
	if len(kinds) == 0 {
		return ""
	}
	return kinds[0]
}

func holdsMediaOne(bundle plugin.Bundle, kind, relation string) bool {
	for _, declared := range bundle.EntityKinds {
		if declared.Name != kind {
			continue
		}
		for _, rel := range declared.Relations {
			if rel.Name == relation && rel.ToKind == plugin.MediaKindName && rel.Cardinality == "one" {
				return true
			}
		}
	}
	return false
}
