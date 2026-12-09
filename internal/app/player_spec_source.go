package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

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
	LibraryPlaybackOverride(ctx context.Context, id store.LibraryID) (store.LibraryPlaybackOverride, bool, error)
	PlayerSpecOverrides(ctx context.Context, profileID store.ProfileID) ([]store.PlayerSpecOverride, error)
	ClientPrefs(ctx context.Context, profileID store.ProfileID) ([]store.ClientPref, error)
	ActiveGrantOriginatorForSession(ctx context.Context, sessionID store.SessionID, mediaID store.MediaID, now time.Time) (store.ProfileID, bool)
	Profile(ctx context.Context, id store.ProfileID) (store.Profile, error)
}

// autoSkipIntroPref is the Profile-wide "Skip intros" switch (ADR-0048), the
// All media default a per-spec override beats.
const autoSkipIntroPref = "autoskip.intro"

// newPlayerSpecSource builds the production ADR-0246 layer source: the
// plugin that owns the item's Library, with its declared specs, vocabulary
// and trust (§4.1), plus the item's entity kind and media class in that
// vocabulary (§4.2), and the Library and Profile override layers (§4.2 steps 2
// and 3). A package variable so tests can swap the registry.
var newPlayerSpecSource = func(st playerSpecPluginStore, plugins *plugin.Registry) playback.PlayerSpecSource {
	return func(ctx context.Context, scope auth.Scope, media store.Media) playback.PlayerSpecLayers {
		layers := playback.PlayerSpecLayers{MediaClass: string(media.Class)}
		if st == nil {
			return layers
		}
		userProfile := playerSpecUserProfile(ctx, st, scope, media)
		layers.User, layers.UserOverrides = playerSpecUserLayers(ctx, st, userProfile)
		if userProfile != "" && userProfile != scope.ProfileID {
			layers.UserManaged = playerSpecProfileManaged(ctx, st, userProfile)
		}
		if media.LibraryID == "" {
			return layers
		}
		layers.Library = playerSpecLibraryLayer(ctx, st, media.LibraryID)
		if plugins == nil {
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

// playerSpecUserProfile is the Profile whose overrides apply. On a player
// display it is the originator of the active playback grant (ADR-0240 D5); a
// walk-up, ambient or party play has none, so no user layer applies.
func playerSpecUserProfile(ctx context.Context, st playerSpecPluginStore, scope auth.Scope, media store.Media) store.ProfileID {
	if !scope.IsPlayerBound() {
		return scope.ProfileID
	}
	if scope.SessionID == "" || media.ID == "" {
		return ""
	}
	originator, ok := st.ActiveGrantOriginatorForSession(ctx, scope.SessionID, media.ID, time.Now())
	if !ok {
		return ""
	}
	return originator
}

// playerSpecProfileManaged reports whether a Profile other than the scope's
// is managed. A read failure counts as managed: the clamp only ever restricts
// (ADR-0246 §4.2 step 5).
func playerSpecProfileManaged(ctx context.Context, st playerSpecPluginStore, id store.ProfileID) bool {
	profile, err := st.Profile(ctx, id)
	if err != nil {
		slog.Warn("player spec: originator profile unavailable; applying the managed clamp", "profile", string(id), "err", err)
		return true
	}
	return profile.Kind == store.ProfileManaged
}

// playerSpecUserLayers reads the Profile's overrides: the All media layer (the
// legacy skip interval and the Skip intros switch) and one layer per spec. A
// read error drops the layer it was reading, so playback never fails on it.
func playerSpecUserLayers(ctx context.Context, st playerSpecPluginStore, profileID store.ProfileID) (playerspec.UserLayer, map[playerspec.SpecKey]playerspec.UserLayer) {
	var user playerspec.UserLayer
	if profileID == "" {
		return user, nil
	}
	if prefs, err := st.ClientPrefs(ctx, profileID); err != nil {
		slog.Warn("player spec: client prefs unavailable", "profile", string(profileID), "err", err)
	} else {
		for _, p := range prefs {
			if p.Key == autoSkipIntroPref {
				on := p.Value == "on"
				user.AutoSkipIntro = &on
			}
		}
	}
	rows, err := st.PlayerSpecOverrides(ctx, profileID)
	if err != nil {
		slog.Warn("player spec: profile overrides unavailable", "profile", string(profileID), "err", err)
		return user, nil
	}
	var overrides map[playerspec.SpecKey]playerspec.UserLayer
	for _, row := range rows {
		if row.SpecID == store.PlayerSpecVideoStageSpecID {
			user.LegacySkipInterval = row.SkipForward
			continue
		}
		if overrides == nil {
			overrides = map[playerspec.SpecKey]playerspec.UserLayer{}
		}
		layer := playerspec.UserLayer{
			SpeedDefault:  row.SpeedDefault,
			AutoplayNext:  row.AutoplayNext,
			AutoSkipIntro: row.AutoSkipIntro,
		}
		if row.SkipBack != nil || row.SkipForward != nil {
			layer.Skip = &playerspec.SkipOverride{Back: row.SkipBack, Forward: row.SkipForward}
		}
		overrides[playerspec.SpecKey{PluginID: row.PluginID, SpecID: row.SpecID}] = layer
	}
	return user, overrides
}

// playerSpecLibraryLayer reads Manage > Library > Playback.
func playerSpecLibraryLayer(ctx context.Context, st playerSpecPluginStore, id store.LibraryID) playerspec.LibraryLayer {
	o, ok, err := st.LibraryPlaybackOverride(ctx, id)
	if err != nil {
		slog.Warn("player spec: library override unavailable", "library", string(id), "err", err)
		return playerspec.LibraryLayer{}
	}
	if !ok {
		return playerspec.LibraryLayer{}
	}
	layer := playerspec.LibraryLayer{SpeedDefault: o.SpeedDefault, AutoplayNext: o.AutoplayNext}
	switch {
	case o.PinPreset != "":
		layer.Pin = &playerspec.LibraryPin{Preset: o.PinPreset}
	case o.PinSpecID != "":
		layer.Pin = &playerspec.LibraryPin{SpecID: o.PinSpecID}
	}
	if o.SkipBack != nil || o.SkipForward != nil {
		layer.Skip = &playerspec.SkipOverride{Back: o.SkipBack, Forward: o.SkipForward}
	}
	return layer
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
