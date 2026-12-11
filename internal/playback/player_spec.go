package playback

import (
	"context"
	"errors"
	"log/slog"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

// PlayerSpecLayers is what composition knows about one item beyond the
// playback decision: the owning plugin (its trust and declared specs), the
// item's entity kind and class in that plugin's vocabulary, and the Library
// and Profile override layers (ADR-0246 §4.2 steps 1 to 3).
type PlayerSpecLayers struct {
	Plugin     *playerspec.Plugin
	EntityKind string
	MediaClass string
	Library    playerspec.LibraryLayer
	User       playerspec.UserLayer
	// UserOverrides are the Profile's stored per-spec overrides; the one for
	// the spec step 1 selects is laid over User.
	UserOverrides map[playerspec.SpecKey]playerspec.UserLayer
	// UserManaged reports that the Profile the user layer belongs to is
	// managed. On a player display that is the originator, not the display's
	// own Profile, and the managed clamp follows it (ADR-0246 §4.2 step 5,
	// ADR-0240 D5).
	UserManaged bool
}

// PlayerSpecSource supplies the layers for an item. It must not fail: an item
// it knows nothing about returns the zero value, which resolves to the
// stream-shape preset.
type PlayerSpecSource func(ctx context.Context, scope auth.Scope, media store.Media) PlayerSpecLayers

// SetPlayerSpecSource wires the plugin and override layers. Optional; nil (the
// default) resolves every play from the stream-shape preset and Profile policy.
func (s *Service) SetPlayerSpecSource(source PlayerSpecSource) {
	s.playerSpecs = source
}

// playerSpecInput builds the resolver input for a decision, main or next. Facts come
// from the decision itself, so the spec describes the stream the client will
// actually play.
func (s *Service) playerSpecInput(ctx context.Context, scope auth.Scope, req InfoRequest, policy store.Profile, main decision) playerspec.Input {
	in := playerspec.Input{
		Policy:                playerspec.Policy{Managed: policy.Kind == store.ProfileManaged, AutoplayAllowed: true},
		Facts:                 decisionFacts(main),
		RenderingCapabilities: req.RenderingCapabilities,
	}
	if main.media.ID == "" {
		return in
	}
	in.Facts.HasChapters = s.hasChapters(ctx, scope, main.media.ID)
	if layers, ok := s.playerSpecLayers(ctx, scope, main.media); ok {
		in.Plugin = layers.Plugin
		in.EntityKind = layers.EntityKind
		in.MediaClass = layers.MediaClass
		in.Library = layers.Library
		in.User = layers.User
		in.UserOverrides = layers.UserOverrides
		in.Policy.Managed = in.Policy.Managed || layers.UserManaged
	}
	return in
}

// OfflinePlayerSpec resolves an item's Player Spec for an offline pack
// manifest: without the user layer and without a capability filter, which the
// client applies when it renders (ADR-0246 §4.3). Facts come from the
// catalog, since no stream is negotiated: a pack holds one Version, and its
// track inventory is not known here, so track-dependent surfaces fall back to
// their guarantees.
func (s *Service) OfflinePlayerSpec(ctx context.Context, scope auth.Scope, media store.Media) playerspec.OfflineSpec {
	in := playerspec.Input{
		OmitUserLayer: true,
		Policy:        playerspec.Policy{Managed: scope.Profile == store.ProfileManaged, AutoplayAllowed: true},
		Facts: playerspec.Facts{
			HasVideo:    media.Class == store.MediaClassVideo,
			HasChapters: s.hasChapters(ctx, scope, media.ID),
		},
	}
	if layers, ok := s.playerSpecLayers(ctx, scope, media); ok {
		in.Plugin, in.EntityKind, in.MediaClass, in.Library = layers.Plugin, layers.EntityKind, layers.MediaClass, layers.Library
	}
	return playerspec.OfflineSpec{
		SchemaVersion:  playerspec.SchemaVersion,
		PresetsVersion: playerspec.PresetsVersion,
		Spec:           resolvePlayerSpec(in),
	}
}

// ResolvePlayerSpecRequest asks core to re-resolve the spec of an item another
// session is playing against this client's own rendering capabilities
// (ADR-0246 §4.3): a controller, Play on target or satellite display renders
// its own copy rather than the target's filtered one.
//
// Offline asks instead for the spec an offline pack would carry now: resolved
// without the user layer or a capability filter, with the Profile's user layer
// for that spec beside it. A client compares its digest with the pack's and
// swaps the spec in place, with no media download, then lays UserLayer over
// it locally (ADR-0246 §4.3).
type ResolvePlayerSpecRequest struct {
	MediaID               string   `json:"mediaID"`
	RenderingCapabilities []string `json:"renderingCapabilities,omitempty"`
	Offline               bool     `json:"offline,omitempty"`
}

// ResolvePlayerSpecResponse carries the controller's resolution. UserLayer is
// set only for an Offline request.
type ResolvePlayerSpecResponse struct {
	PlayerSpec playerspec.ResolvedPlayerSpec `json:"playerSpec"`
	UserLayer  *playerspec.UserLayer         `json:"userLayer,omitempty"`
}

// ResolvePlayerSpec re-resolves an item's spec without opening a playback
// session. Trust and revocation apply afresh. Facts come from the catalog, as
// for an offline pack. An item the scope cannot see resolves to the
// stream-shape preset, so the answer discloses nothing about it.
func (s *Service) ResolvePlayerSpec(ctx context.Context, scope auth.Scope, req ResolvePlayerSpecRequest) (ResolvePlayerSpecResponse, error) {
	policy, err := s.decisionLookup.Profile(ctx, scope.ProfileID)
	if err != nil {
		return ResolvePlayerSpecResponse{}, err
	}
	in := playerspec.Input{
		Policy:                playerspec.Policy{Managed: policy.Kind == store.ProfileManaged, AutoplayAllowed: true},
		RenderingCapabilities: req.RenderingCapabilities,
		OmitUserLayer:         req.Offline,
	}
	if req.Offline {
		in.RenderingCapabilities = nil
	}
	media, err := s.decisionLookup.Media(ctx, store.MediaID(req.MediaID), playerSpecFilter(scope))
	var validation store.ValidationError
	switch {
	case errors.As(err, &validation):
		return ResolvePlayerSpecResponse{PlayerSpec: resolvePlayerSpec(in)}, nil
	case err != nil:
		return ResolvePlayerSpecResponse{}, err
	}
	// A Sealed Library reads as unknown, as playback treats it (ADR-0098).
	if s.sealed != nil && s.sealed(media.LibraryID) {
		return ResolvePlayerSpecResponse{PlayerSpec: resolvePlayerSpec(in)}, nil
	}
	in.Facts = playerspec.Facts{
		HasVideo:    media.Class == store.MediaClassVideo,
		HasChapters: s.hasChapters(ctx, scope, media.ID),
	}
	if layers, ok := s.playerSpecLayers(ctx, scope, media); ok {
		in.Plugin, in.EntityKind, in.MediaClass = layers.Plugin, layers.EntityKind, layers.MediaClass
		in.Library, in.User, in.UserOverrides = layers.Library, layers.User, layers.UserOverrides
		in.Policy.Managed = in.Policy.Managed || layers.UserManaged
	}
	spec := resolvePlayerSpec(in)
	if !req.Offline {
		return ResolvePlayerSpecResponse{PlayerSpec: spec}, nil
	}
	user := in.ClientUserLayer(spec)
	return ResolvePlayerSpecResponse{PlayerSpec: spec, UserLayer: &user}, nil
}

// playerSpecLayers calls the configured source. A panic in it reads as no
// layers, so composition falls back to the preset and playback never fails
// on it (ADR-0246 §4.2).
func (s *Service) playerSpecLayers(ctx context.Context, scope auth.Scope, media store.Media) (layers PlayerSpecLayers, ok bool) {
	if s.playerSpecs == nil {
		return PlayerSpecLayers{}, false
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("player spec layer source panicked", "media", string(media.ID), "panic", r)
			layers, ok = PlayerSpecLayers{}, false
		}
	}()
	return s.playerSpecs(ctx, scope, media), true
}

func decisionFacts(d decision) playerspec.Facts {
	f := playerspec.Facts{
		// A composed picture delivers video for an audio item.
		HasVideo:            d.media.Class == store.MediaClassVideo || d.sourceVideo != nil || d.reason == "composed-picture",
		HasMultipleAudio:    len(d.audioTracks) > 1,
		HasSubtitles:        len(d.captionTracks) > 0,
		HasMultipleVersions: len(d.versions) > 1,
	}
	for _, track := range d.audioTracks {
		if track.VisualImpaired {
			f.HasAudioDescription = true
			f.AudioDescriptionSelected = f.AudioDescriptionSelected || track.Selected
		}
	}
	return f
}

// hasChapters reports whether the item has a chapter Marker (no skip-segment
// kind), read the way the offline pack manifest reads them. A lookup error reads as no chapters: the spec
// then drops chapter surfaces, which is safe, and playback never fails on it.
func (s *Service) hasChapters(ctx context.Context, scope auth.Scope, id store.MediaID) bool {
	markers, err := s.store.MarkersForMedia(ctx, id, playerSpecFilter(scope))
	if err != nil {
		return false
	}
	for _, m := range store.PreferredChapterMarkers(markers) {
		if m.SegmentKind == "" {
			return true
		}
	}
	return false
}

// resolvePlayerSpec resolves and logs a resolver fallback (ADR-0246 §4.2),
// which means a bug in core rather than a bad declaration.
func resolvePlayerSpec(in playerspec.Input) playerspec.ResolvedPlayerSpec {
	result := playerspec.Resolve(in)
	if result.Fallback {
		pluginID := ""
		if in.Plugin != nil {
			pluginID = in.Plugin.ID
		}
		slog.Warn("player spec resolver fell back to the stream-shape preset", "plugin", pluginID)
	}
	return result.Spec
}

// playerSpecFilter is the Library filter a decision reads under: a player
// display reads through its playback grant.
func playerSpecFilter(scope auth.Scope) store.LibraryFilter {
	if scope.IsPlayerBound() {
		return scope.PlaybackFilter()
	}
	return scope.LibraryFilter()
}
