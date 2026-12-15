// Package manifest composes the generic Navigation Manifest served to clients.
package manifest

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Document is the client-facing Navigation Manifest and Layout payload.
type Document struct {
	ProfileID string `json:"profileID"`
	// Revealed mirrors the session's reveal state at evaluation time so clients
	// can apply the hidden-state-only at-rest rule from a property
	// of the document itself, not a racy separate session read.
	Revealed    bool             `json:"revealed"`
	GeneratedAt time.Time        `json:"generatedAt"`
	Libraries   []LibrarySummary `json:"libraries"`
	Navigation  []NavigationNode `json:"navigation"`
	Layouts     []Layout         `json:"layouts"`
	Theme       Theme            `json:"theme"`
}

// LibrarySummary is the top-level Library row clients may render.
type LibrarySummary struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	PluginID     *string `json:"pluginID"`
	PreviewClips bool    `json:"previewClips"`
	// Accent is the bound plugin's Library accent color ("#RRGGBB",
	// ADR-0003 §7 Theme Tokens): clients normalize it into tint/focus
	// variants (artwork-fallback tint, filter selection). Omitted when the
	// Library has no plugin or the plugin declares none, so existing
	// payloads keep their shape.
	Accent string `json:"accent,omitempty"`
	// StoreSensitivity mirrors the bound plugin's declared store-policy
	// category ("adult" or "acquisition-adjacent"); omitted when unrestricted.
	StoreSensitivity string `json:"storeSensitivity,omitempty"`
	// Icon names the Library's symbol from the fixed Library icon vocabulary
	// (store.LibraryIcons): the owner's choice, otherwise a default from the
	// bound plugin's media classes. Always set by this server; optional on
	// the wire so older payloads stay valid. A client draws its own
	// placeholder for a name it does not know.
	Icon string `json:"icon,omitempty"`
	// Surfaces forwards plugin-declared declarative surface templates mapped to
	// closed host primitives; omitted when empty.
	Surfaces []plugin.SurfaceSpec `json:"surfaces,omitempty"`
	// PluginProvenance reports loader-owned authorship provenance for the
	// bound plugin ("First-Party", "Third-Party", "Sideloaded"); omitted when
	// unbound or absent.
	PluginProvenance string `json:"pluginProvenance,omitempty"`
	// PluginTrustState reports loader-owned cryptographic trust standing for
	// the bound plugin ("Trusted", "Unsigned", "Unrecognized", "Revoked",
	// "Tampered"); omitted when unbound or absent.
	PluginTrustState string `json:"pluginTrustState,omitempty"`
	// OfficialSigned reports whether the bound plugin is a verified signed
	// official plugin (or compiled first-party builtin) supported on mobile
	// surfaces; omitted when the Library is not bound to an activated plugin.
	OfficialSigned *bool `json:"officialSigned,omitempty"`
	// SupportsPreviewClips reports whether the bound plugin declares support for
	// the Preview clips option and hover-preview clip generation; omitted when
	// the Library is not bound to an activated plugin.
	SupportsPreviewClips *bool `json:"supportsPreviewClips,omitempty"`
	// Calendar forwards the bound plugin's declarative Calendar configuration;
	// omitted when unbound or when the plugin disables Calendar.
	Calendar *LibraryCalendarSummary `json:"calendar,omitempty"`
}

// LibraryCalendarSummary carries a Library's plugin-declared Calendar
// configuration for clients (omitted when Calendar is nil or disabled).
type LibraryCalendarSummary struct {
	Enabled          bool                `json:"enabled"`
	DefaultSelected  bool                `json:"defaultSelected,omitempty"`
	GroupByContainer bool                `json:"groupByContainer,omitempty"`
	ArtworkSlot      string              `json:"artworkSlot,omitempty"`
	CardStyle        string              `json:"cardStyle,omitempty"`
	Label            plugin.LocaleString `json:"label,omitempty"`
	ExpectedLabel    plugin.LocaleString `json:"expectedLabel,omitempty"`
}

// NavigationNode is an allowlisted navigation entry. Title is a locale map
// on the wire: English-only entries serialize as the
// plain-string shorthand; entries carrying translations serialize as the
// full map, and clients resolve against the device locale with English as
// the universal fallback.
type NavigationNode struct {
	ID       string              `json:"id"`
	Title    plugin.LocaleString `json:"title"`
	View     string              `json:"view"`
	LayoutID string              `json:"layoutID"`
	// LibraryID scopes a library entry's Sources to that Library; empty on
	// aggregate entries (Home).
	LibraryID string `json:"libraryID,omitempty"`
}

// Layout is an ordered set of Section primitives.
type Layout struct {
	Focus    *HomeFocusState `json:"focus,omitempty"`
	ID       string          `json:"id"`
	Sections []Section       `json:"sections"`
	// Role distinguishes the navigation-referenced browse Layout from
	// detail Layouts clients route to when an entity is opened; omitted
	// for the historical browse form so existing payloads keep their shape.
	Role string `json:"role,omitempty"`
	// EntityKind binds a detail Layout to one plugin-declared Entity Kind;
	// omitted on browse Layouts.
	EntityKind string `json:"entityKind,omitempty"`
	// SuppressAutoHero tells clients not to synthesize a fallback Hero banner
	// when the Profile explicitly disabled the Home Hero.
	SuppressAutoHero bool `json:"suppressAutoHero,omitempty"`
}

// Section is a compiled client rendering primitive parameterized by data.
// Title carries the same locale-map wire shape as NavigationNode.Title.
type Section struct {
	sourceLibraryID       store.LibraryID
	ID                    string              `json:"id"`
	Kind                  string              `json:"kind"`
	Title                 plugin.LocaleString `json:"title"`
	Subtitle              plugin.LocaleString `json:"subtitle,omitempty"`
	CardStyle             string              `json:"cardStyle,omitempty"`
	Limit                 int                 `json:"limit,omitempty"`
	HideWhenEmpty         bool                `json:"hideWhenEmpty,omitempty"`
	ArtworkSlot           string              `json:"artworkSlot"`
	Source                SourceSpec          `json:"source"`
	ProgressFilter        string              `json:"progressFilter,omitempty"`
	ProgressFilterOptions []string            `json:"progressFilterOptions,omitempty"`
	DefaultProgressFilter string              `json:"defaultProgressFilter,omitempty"`
	SortKey               string              `json:"sortKey,omitempty"`
	SortCreditRole        string              `json:"sortCreditRole,omitempty"`
	SortKeyOptions        []SortKeySpec       `json:"sortKeyOptions,omitempty"`
	DefaultSortKey        *SortKeySpec        `json:"defaultSortKey,omitempty"`
	// Filters carries a filter-bar Section's declared filter options:
	// selecting one narrows the adjacent Section's Source by equality on
	// the named Media field (clients merge it into that Source's
	// fieldFilters echo). Omitted on every other kind — and on filter-bars
	// declaring none — so existing payloads keep their shape.
	Filters []FilterOption `json:"filters,omitempty"`
	// PlaybackAffordances carries a playback-affordances Section's declared
	// controls (a subset of the fixed vocabulary: "resume", "direct-play",
	// "airplay"). Clients render the listed controls and derive each one's
	// enabled/disabled state from playbackInfo. Omitted on every other kind
	// so existing payloads keep their shape.
	PlaybackAffordances []string `json:"playbackAffordances,omitempty"`
}

// SortKeySpec is one declared grid sort, identified by its key and credit role.
type SortKeySpec struct {
	SortKey        string `json:"sortKey"`
	SortCreditRole string `json:"sortCreditRole,omitempty"`
}

// FilterOption is the wire form of one filter-bar affordance: a declared
// text Media field, the value selecting it applies, and the chip's display
// label (locale map; absent label falls back to the value).
type FilterOption struct {
	Field string              `json:"field"`
	Value string              `json:"value"`
	Label plugin.LocaleString `json:"label,omitempty"`
}

// SourceSpec is the bounded data-source vocabulary consumed by a Section.
type SourceSpec struct {
	Kind string `json:"kind"`
	// EntityKind scopes an "entity-items" Source to one plugin-declared
	// Entity Kind; omitted for every other kind.
	EntityKind string `json:"entityKind,omitempty"`
	// CreditRole selects a bundle-declared person credit on a Section Source.
	CreditRole string `json:"creditRole,omitempty"`
	// FieldFilters narrows a catalog feed by equality/range on plugin-
	// declared Media fields. The wire shape is intentionally minimal and
	// backward-compatible: plain strings stay text equality, numbers and
	// booleans stay typed equality, and range objects use gte/lte.
	// Clients echo it back on sourceItems, like Kind and EntityKind;
	// omitted when the Section declares none, so filterless payloads keep
	// their historical shape.
	FieldFilters map[string]any `json:"fieldFilters,omitempty"`
	// EntityFilter narrows a catalog feed to the Media related to one named
	// entity of a plugin-declared Entity Kind (the declarative per-category
	// shelf). Clients echo it back on sourceItems like FieldFilters; omitted
	// when the Section declares none.
	EntityFilter *EntityFilter `json:"entityFilter,omitempty"`
	// Seed pins a "random" Source's shuffle order: the same seed
	// yields the same order. Clients echo it back on sourceItems like the other
	// Source parameters, and may substitute a fresh seed to reshuffle. Omitted
	// for non-random Sources and for the empty default seed.
	Seed string `json:"seed,omitempty"`
	// Value selects the closed vocabulary entry for a valued Source: a predicate
	// band or directory query shape. Clients echo it back on sourceItems like
	// the other Source parameters; omitted for kinds that take no value.
	Value string `json:"value,omitempty"`
}

// EntityFilter is the wire form of a Source's entity-relation filter: one
// entity named by declared Kind plus stored name.
type EntityFilter struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// DefaultAccentColor is the theme accent served when the owner has not set
// one: the design-system brand accent (the Cinema `--accent`, which resolves to
// `--beam-gold-500`). It is applied at read time, never written into the stored
// override, so an explicit owner choice always wins. A conformance test pins
// it to internal/web/app/src/styles/tokens.css and the web default.
const DefaultAccentColor = "#e6be68"

// Theme contains the small style token set controlled by the platform contract.
type Theme struct {
	AccentColor string `json:"accentColor"`
}

// Service serves a manifest view for the current Profile scope.
type Service struct {
	store   *store.Store
	clock   func() time.Time
	plugins *plugin.Registry
}

// NewService creates a manifest service. A nil registry means no plugins.
func NewService(st *store.Store, clock func() time.Time, plugins *plugin.Registry) *Service {
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: st, clock: clock, plugins: plugins}
}

// Document returns the current generic manifest.
func (s *Service) Document(ctx context.Context, scope auth.Scope) (Document, error) {
	return s.DocumentInZone(ctx, scope, time.Local)
}

// DocumentInZone evaluates the Profile's Focus windows in the client's zone.
func (s *Service) DocumentInZone(ctx context.Context, scope auth.Scope, zone *time.Location) (Document, error) {
	now := s.clock()
	libraries, err := s.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return Document{}, err
	}
	librarySummaries := make([]LibrarySummary, len(libraries))
	navigation := []NavigationNode{
		{
			ID:       "home",
			Title:    catalogTitle(l10n.ManifestNavHome),
			View:     "layout",
			LayoutID: "layout-home",
		},
		// The Ambient entry: one fixed-vocabulary top-level
		// posture, named by shape, not domain. Its "ambient" View is a compiled
		// client vocabulary value (invariant #3); clients that don't support
		// the Ambient Display posture silently ignore it. It carries no
		// LayoutID — the ambient session assembles its Ambient Queue live from
		// a Source, it does not browse a Layout.
		{
			ID:    "ambient",
			Title: catalogTitle(l10n.ManifestNavAmbient),
			View:  "ambient",
		},
	}
	pluginLayouts := map[string]Layout{}
	// legacyNodeIDs maps the node ID a Library carried before CORE-2343 to the
	// one it carries now, so a stored override naming the old ID still applies.
	legacyNodeIDs := map[string]string{}
	for i, library := range libraries {
		summary := LibrarySummary{
			ID:           string(library.ID),
			Title:        library.Title,
			PluginID:     library.PluginID,
			PreviewClips: library.PreviewClips,
		}
		var declaredIcon string
		var mediaClasses []string
		if library.PluginID != nil && s.plugins != nil {
			pid := plugin.ID(*library.PluginID)
			if bundle, ok := s.plugins.Bundle(pid); ok {
				summary.Accent = bundle.Accent
				summary.StoreSensitivity = bundle.StoreSensitivity
				if len(bundle.Surfaces) > 0 {
					summary.Surfaces = append([]plugin.SurfaceSpec(nil), bundle.Surfaces...)
				}
				if standing, hasStanding := s.plugins.Standing(pid); hasStanding {
					summary.PluginProvenance = string(standing.Provenance)
					summary.PluginTrustState = string(standing.TrustState)
				}
				official := s.plugins.IsOfficialSigned(pid)
				summary.OfficialSigned = &official
				supports := bundle.SupportsPreviewClips
				summary.SupportsPreviewClips = &supports
				summary.PreviewClips = library.PreviewClips && supports
				if bundle.Calendar != nil && bundle.Calendar.Enabled {
					cal := &LibraryCalendarSummary{
						Enabled:          true,
						DefaultSelected:  bundle.Calendar.DefaultSelected,
						GroupByContainer: bundle.Calendar.GroupByContainer,
						ArtworkSlot:      bundle.Calendar.ArtworkSlot,
						CardStyle:        bundle.Calendar.CardStyle,
						Label:            bundle.Calendar.Label,
					}
					if bundle.Calendar.Projection != nil {
						cal.ExpectedLabel = bundle.Calendar.Projection.ExpectedLabel
					}
					summary.Calendar = cal
				}
				declaredIcon = bundle.LibraryDefaults.Icon
				mediaClasses = bundle.MediaClasses
				for _, layout := range BundleLayouts(bundle) {
					pluginLayouts[layout.ID] = layout
				}
			}
		}
		summary.Icon = library.EffectiveIcon(declaredIcon, mediaClasses)
		librarySummaries[i] = summary
		layoutID := "layout-home"
		if library.PluginID != nil && s.plugins != nil {
			if _, ok := s.plugins.Bundle(plugin.ID(*library.PluginID)); ok {
				layoutID = "layout-" + *library.PluginID
			}
		}
		nodeID := libraryNodeID(library.ID)
		if legacy := libraryNodePrefix + string(library.ID); legacy != nodeID {
			legacyNodeIDs[legacy] = nodeID
		}
		navigation = append(navigation, NavigationNode{
			ID: nodeID,
			// A Library title is user data, not a contract display string —
			// it travels as the single-locale shorthand.
			Title:     plugin.L(library.Title),
			View:      "layout",
			LayoutID:  layoutID,
			LibraryID: string(library.ID),
		})
	}
	home, err := s.composedHome(ctx, libraries)
	if err != nil {
		return Document{}, err
	}
	layouts := []Layout{home}
	for _, layout := range pluginLayouts {
		layouts = append(layouts, layout)
	}
	sortLayouts(layouts)

	// Apply server-level Navigation + Layout overrides (WEB-5J / ADR-0061 §Layout editor).
	// A missing or empty override is the zero value — no-op for all steps below.
	override, err := s.store.NavOverride(ctx, "server", nil)
	if err != nil {
		return Document{}, err
	}
	// Reserve current IDs even when their Libraries are hidden or recoverable
	// from trash. A scoped manifest must not apply their overrides elsewhere.
	var candidates []store.LibraryID
	for id := range legacyNodeIDs {
		if _, labeled := override.NodeLabelOverrides[id]; labeled ||
			slices.Contains(override.HiddenNodeIDs, id) || slices.Contains(override.NodeOrder, id) {
			candidates = append(candidates, store.LibraryID(id))
		}
	}
	reserved, err := s.store.LibraryIDsInUse(ctx, candidates)
	if err != nil {
		return Document{}, err
	}
	for _, id := range reserved {
		delete(legacyNodeIDs, string(id))
	}
	navigation = applyNavOverride(navigation, resolveLegacyNodeIDs(override, legacyNodeIDs))
	layouts = applyLayoutOverride(layouts, override)
	profile, err := s.profileNavOverride(ctx, scope)
	if err != nil {
		return Document{}, err
	}
	focusPreference, focus := resolveHomeFocus(profile.HomeFocus, scope.DeviceID, now.In(zone))
	activeFocus := focus != nil && focus.ActiveMode != nil
	preference := profile.LayoutSectionOverrides[HomeLayoutID]
	cfg, err := s.configuredHome(ctx, scope)
	if err != nil {
		return Document{}, err
	}
	if cfg != nil || customized(preference) || activeFocus {
		layouts, navigation = splitLibraryHomeLayout(layouts, navigation)
	}
	for i, layout := range layouts {
		if layout.ID != HomeLayoutID {
			continue
		}
		if cfg != nil {
			layout, err = s.compileHomeConfigLayout(ctx, scope, *cfg, activeFocus)
			if err != nil {
				return Document{}, err
			}
		}
		if activeFocus {
			layout = applyHomePreference(focusLayout(layout, libraries, override), focusPreference)
		} else if cfg == nil {
			layout = applyHomePreference(layout, preference)
		}
		if focus != nil && focus.MediaView != HomeMediaAll {
			classes := s.focusSectionClasses(layout.Sections, libraries, cfg)
			layout.Sections = slices.DeleteFunc(slices.Clone(layout.Sections), func(section Section) bool {
				return !HomeMediaAllowsClass(focus.MediaView, classes[section.ID])
			})
		}
		layout.Focus = focus
		layouts[i] = layout
	}

	accentColor := DefaultAccentColor
	if override.ThemeAccentColor != "" {
		accentColor = override.ThemeAccentColor
	}

	return Document{
		ProfileID:   string(scope.ProfileID),
		Revealed:    scope.Revealed,
		GeneratedAt: now.UTC(),
		Libraries:   librarySummaries,
		Navigation:  navigation,
		Layouts:     layouts,
		Theme: Theme{
			AccentColor: accentColor,
		},
	}, nil
}

// libraryNodePrefix names a Library's navigation node.
const libraryNodePrefix = "library-"

// libraryNodeID is the navigation node ID for a Library. Library IDs are
// minted with the node prefix already ("library-films"), so the prefix is
// added only to an ID that lacks it; prefixing unconditionally produced
// "library-library-films" (CORE-2343).
func libraryNodeID(id store.LibraryID) string {
	if strings.HasPrefix(string(id), libraryNodePrefix) {
		return string(id)
	}
	return libraryNodePrefix + string(id)
}

// resolveLegacyNodeIDs rewrites node IDs in a stored override from their
// legacy form to the current one, so an override saved before CORE-2343
// keeps hiding, ordering and relabelling the same nodes. Where an override
// names a node both ways, the current ID wins. The stored blob is untouched;
// the next save from the Layout editor writes whatever IDs it sends.
func resolveLegacyNodeIDs(o store.NavOverrideData, legacy map[string]string) store.NavOverrideData {
	if len(legacy) == 0 {
		return o
	}
	resolveList := func(ids []string) []string {
		if len(ids) == 0 {
			return ids
		}
		out := make([]string, 0, len(ids))
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			if to, ok := legacy[id]; ok {
				if slices.Contains(ids, to) {
					continue
				}
				id = to
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		return out
	}
	o.HiddenNodeIDs = resolveList(o.HiddenNodeIDs)
	o.NodeOrder = resolveList(o.NodeOrder)
	if len(o.NodeLabelOverrides) > 0 {
		labels := make(map[string]map[string]string, len(o.NodeLabelOverrides))
		for id, label := range o.NodeLabelOverrides {
			if _, isLegacy := legacy[id]; !isLegacy {
				labels[id] = label
			}
		}
		for id, label := range o.NodeLabelOverrides {
			if to, isLegacy := legacy[id]; isLegacy {
				if _, taken := labels[to]; !taken {
					labels[to] = label
				}
			}
		}
		o.NodeLabelOverrides = labels
	}
	return o
}

// applyNavOverride filters, reorders, and relabels navigation nodes according
// to the server-level override. Hidden nodes are removed first; then any
// explicit order is applied (unlisted IDs are appended in their current order);
// finally per-node label overrides replace the default locale map.
func applyNavOverride(nodes []NavigationNode, o store.NavOverrideData) []NavigationNode {
	if len(o.HiddenNodeIDs) == 0 && len(o.NodeOrder) == 0 && len(o.NodeLabelOverrides) == 0 {
		return nodes
	}
	// Build hidden set for O(1) lookup.
	hidden := make(map[string]bool, len(o.HiddenNodeIDs))
	for _, id := range o.HiddenNodeIDs {
		hidden[id] = true
	}
	// Filter hidden nodes.
	visible := make([]NavigationNode, 0, len(nodes))
	for _, n := range nodes {
		if !hidden[n.ID] {
			visible = append(visible, n)
		}
	}
	// Apply explicit node order: listed IDs first (in order), then remainder.
	if len(o.NodeOrder) > 0 {
		byID := make(map[string]NavigationNode, len(visible))
		for _, n := range visible {
			byID[n.ID] = n
		}
		ordered := make([]NavigationNode, 0, len(visible))
		seen := make(map[string]bool, len(o.NodeOrder))
		for _, id := range o.NodeOrder {
			if n, ok := byID[id]; ok {
				ordered = append(ordered, n)
				seen[id] = true
			}
		}
		for _, n := range visible {
			if !seen[n.ID] {
				ordered = append(ordered, n)
			}
		}
		visible = ordered
	}
	// Apply per-node label overrides.
	if len(o.NodeLabelOverrides) > 0 {
		for i, n := range visible {
			if localeMap, ok := o.NodeLabelOverrides[n.ID]; ok && len(localeMap) > 0 {
				lm := make(plugin.LocaleString, len(localeMap))
				for lang, label := range localeMap {
					lm[lang] = label
				}
				visible[i].Title = lm
			}
		}
	}
	return visible
}

// applyLayoutOverride applies per-layout section visibility and order overrides.
func applyLayoutOverride(layouts []Layout, o store.NavOverrideData) []Layout {
	if len(o.LayoutSectionOverrides) == 0 {
		return layouts
	}
	out := make([]Layout, len(layouts))
	for i, layout := range layouts {
		sec, ok := o.LayoutSectionOverrides[layout.ID]
		if !ok || (len(sec.HiddenSectionIDs) == 0 && len(sec.SectionOrder) == 0) {
			out[i] = layout
			continue
		}
		hidden := make(map[string]bool, len(sec.HiddenSectionIDs))
		for _, id := range sec.HiddenSectionIDs {
			hidden[id] = true
		}
		visible := make([]Section, 0, len(layout.Sections))
		for _, s := range layout.Sections {
			if !hidden[s.ID] {
				visible = append(visible, s)
			}
		}
		if len(sec.SectionOrder) > 0 {
			byID := make(map[string]Section, len(visible))
			for _, s := range visible {
				byID[s.ID] = s
			}
			ordered := make([]Section, 0, len(visible))
			seen := make(map[string]bool, len(sec.SectionOrder))
			for _, id := range sec.SectionOrder {
				if s, ok := byID[id]; ok {
					ordered = append(ordered, s)
					seen[id] = true
				}
			}
			for _, s := range visible {
				if !seen[s.ID] {
					ordered = append(ordered, s)
				}
			}
			visible = ordered
		}
		layout.Sections = visible
		out[i] = layout
	}
	return out
}

// catalogTitle renders a catalog key into every shipped locale, so a title
// added after CORE-2102 carries its translations on the wire.
func catalogTitle(key l10n.Key) plugin.LocaleString {
	title := plugin.LocaleString{}
	for _, locale := range l10n.Shipped() {
		title[locale] = l10n.Text(locale, key, nil)
	}
	return title
}

// homeLayout is the generic core layout for Libraries with no plugin bound.
func homeLayout() Layout {
	return Layout{
		ID: "layout-home",
		Sections: []Section{
			{
				ID:          "continue",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfContinueWatching),
				ArtworkSlot: "poster",
				Source:      SourceSpec{Kind: "continue-watching"},
			},
			// The next unwatched item of each recently engaged ordered
			// container (ADR-0028 §9, CORE-2822). A separate shelf, not merged
			// into Continue Watching: next-up yields nothing for a container
			// whose frontier is resumable, so each container shows once.
			{
				ID:          "next-up",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfNextUp),
				ArtworkSlot: "poster",
				// Video only: tracks get their own shelf below (CORE-3331).
				Source: SourceSpec{Kind: "next-up", Value: "video"},
			},
			{
				ID:          "continue-listening",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfContinueListening),
				ArtworkSlot: "poster",
				Source:      SourceSpec{Kind: "next-up", Value: "audio"},
			},
			{
				ID:          "watchlist",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfWatchlist),
				ArtworkSlot: "poster",
				Source:      SourceSpec{Kind: "watchlist"},
			},
			{
				ID:          "recent",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfRecentlyAdded),
				ArtworkSlot: "poster",
				Source:      SourceSpec{Kind: "recently-added"},
			},
			{
				ID:          "your-most-played",
				Kind:        "shelf",
				Title:       catalogTitle(l10n.ManifestShelfMostPlayed),
				ArtworkSlot: "poster",
				Source:      SourceSpec{Kind: "most-played"},
			},
		},
	}
}

func (s *Service) smartCollectionHomeSections(ctx context.Context, libraries []store.Library) ([]Section, error) {
	var sections []Section
	for _, library := range libraries {
		collections, err := s.store.SmartCollections(ctx, library.ID, false)
		if err != nil {
			return nil, err
		}
		for _, collection := range collections {
			sections = append(sections, Section{
				sourceLibraryID: library.ID,
				ID:              "smart-" + string(collection.ID),
				Kind:            "shelf",
				Title:           plugin.L(collection.Name),
				ArtworkSlot:     "poster",
				Source:          SourceSpec{Kind: "smart-collection", Value: string(collection.ID)},
			})
		}
	}
	return sections, nil
}

// BundleLayouts converts a bundle's declared Layouts into wire Layouts.
// The browse Layout keeps the historical "layout-<plugin>" wire ID library
// navigation entries reference; additional Layouts are emitted under the
// stable "layout-<plugin>-<layoutID>" form — unreferenced by navigation,
// addressable for detail views, and silently ignorable by clients that
// don't use them. Validation already happened at activation; conversion is
// mechanical.
func BundleLayouts(bundle plugin.Bundle) []Layout {
	layouts := make([]Layout, 0, len(bundle.Layouts))
	for _, spec := range bundle.Layouts {
		id := "layout-" + string(bundle.ID)
		layout := Layout{ID: id}
		if spec.Role != "browse" {
			layout.ID += "-" + spec.ID
			layout.Role = spec.Role
			layout.EntityKind = spec.EntityKind
		}
		for _, section := range spec.Sections {
			wire := Section{
				ID:                    section.ID,
				Kind:                  section.Kind,
				Title:                 section.Title,
				Subtitle:              section.Subtitle,
				CardStyle:             section.CardStyle,
				Limit:                 section.Limit,
				HideWhenEmpty:         section.HideWhenEmpty,
				ArtworkSlot:           section.ArtworkSlot,
				ProgressFilter:        section.ProgressFilter,
				ProgressFilterOptions: section.ProgressFilterOptions,
				DefaultProgressFilter: section.DefaultProgressFilter,
				SortKey:               section.SortKey,
				SortCreditRole:        section.SortCreditRole,
				Source: SourceSpec{
					Kind:         section.Source.Kind,
					EntityKind:   section.Source.EntityKind,
					CreditRole:   section.Source.CreditRole,
					FieldFilters: section.Source.FieldFilters,
					EntityFilter: wireEntityFilter(section.Source.EntityFilter),
					Seed:         section.Source.Seed,
					Value:        section.Source.Value,
				},
				Filters:             wireFilterOptions(section.FilterOptions),
				PlaybackAffordances: section.PlaybackAffordances,
			}
			for _, option := range section.SortKeyOptions {
				wire.SortKeyOptions = append(wire.SortKeyOptions, SortKeySpec(option))
			}
			if section.DefaultSortKey != nil {
				value := SortKeySpec(*section.DefaultSortKey)
				wire.DefaultSortKey = &value
			}
			layout.Sections = append(layout.Sections, wire)
		}
		layouts = append(layouts, layout)
	}
	return layouts
}

// wireFilterOptions converts a filter-bar's declared options to wire form;
// an empty declaration stays nil so optionless Sections keep their
// historical shape.
func wireFilterOptions(options []plugin.FilterOption) []FilterOption {
	if len(options) == 0 {
		return nil
	}
	wire := make([]FilterOption, len(options))
	for i, option := range options {
		wire[i] = FilterOption{Field: option.Field, Value: option.Value, Label: option.Label}
	}
	return wire
}

// wireEntityFilter converts a declared entity filter to its wire form; nil
// stays nil so filterless Sources keep their historical shape.
func wireEntityFilter(filter *plugin.EntityFilter) *EntityFilter {
	if filter == nil {
		return nil
	}
	return &EntityFilter{Kind: filter.Kind, Name: filter.Name}
}

// sortLayouts keeps layout order deterministic: layout-home first, then by ID.
func sortLayouts(layouts []Layout) {
	for i := 1; i < len(layouts); i++ {
		for j := i; j > 0 && layoutLess(layouts[j], layouts[j-1]); j-- {
			layouts[j], layouts[j-1] = layouts[j-1], layouts[j]
		}
	}
}

func layoutLess(a, b Layout) bool {
	if a.ID == "layout-home" {
		return true
	}
	if b.ID == "layout-home" {
		return false
	}
	return a.ID < b.ID
}
