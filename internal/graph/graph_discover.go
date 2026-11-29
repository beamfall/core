package graph

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
)

// Discover provenance (CORE-2966), extending the trending vocabulary:
// directory-search labels a keyless directory genre search, local a feed
// already on this server suggested from on-box relations.
const (
	TrendingSourceSearch  = "directory-search"
	SuggestionSourceLocal = "local"
)

// ErrUnknownFeedCategory is returned by a FeedCategorizer for a category ID it
// does not list.
var ErrUnknownFeedCategory = errors.New("unknown feed category")

// FeedCategory is one browsable directory category with a label in the
// requested language.
type FeedCategory struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// FeedCategorizer is implemented by a FeedSearcher that can browse directory
// categories. region and language are validated two-letter codes.
type FeedCategorizer interface {
	FeedCategories(language string) []FeedCategory
	CategoryFeeds(ctx context.Context, category, region, language string) ([]FeedTrendingResult, error)
}

// FeedSuggestionGroup is a set of feeds on this server related to one feed
// the Profile follows: AnchorTitle names that feed and Via the related
// Entities they share.
type FeedSuggestionGroup struct {
	AnchorTitle string           `json:"anchorTitle"`
	Via         []string         `json:"via"`
	Items       []FeedSuggestion `json:"items"`
}

// FeedSuggestion is a feed already on this server, named by its Subscription
// id so a viewer follows it with setFollow. It never carries the stored feed
// address: a private feed's address can hold its credentials.
type FeedSuggestion struct {
	SubscriptionID string `json:"subscriptionID"`
	Title          string `json:"title"`
	ArtworkURL     string `json:"artworkURL"`
	Source         string `json:"source"`
}

const (
	defaultSuggestionsPerGroup = 8
	maxSuggestionsPerGroup     = 20
	maxSuggestionGroups        = 6
)

func canDiscoverFeeds(scope auth.Scope) bool {
	return scope.DeviceRole == store.DeviceRoleManager || scope.Profile == store.ProfileAdult
}

// feedCategories lists the directory categories the installed adapter can
// browse; none installed is an empty list.
func (h *Handler) feedCategories(_ context.Context, scope auth.Scope, req request) ([]FeedCategory, error) {
	if !canDiscoverFeeds(scope) {
		return nil, clientError("adult profile or manager role required")
	}
	categorizer, ok := h.feedSearcher.(FeedCategorizer)
	if !ok {
		return []FeedCategory{}, nil
	}
	categories := categorizer.FeedCategories(TrendingCode(stringVar(req, "language"), "en"))
	if categories == nil {
		return []FeedCategory{}, nil
	}
	return categories, nil
}

// categoryFeeds lists feeds for one directory category, deduplicated by feed
// address.
func (h *Handler) categoryFeeds(ctx context.Context, scope auth.Scope, req request) ([]FeedTrendingResult, error) {
	if !canDiscoverFeeds(scope) {
		return nil, clientError("adult profile or manager role required")
	}
	category := strings.TrimSpace(stringVar(req, "category"))
	if category == "" {
		return nil, clientError("category is required")
	}
	categorizer, ok := h.feedSearcher.(FeedCategorizer)
	if !ok {
		return nil, clientError("unknown category")
	}
	results, err := categorizer.CategoryFeeds(ctx, category, TrendingCode(stringVar(req, "region"), "us"), TrendingCode(stringVar(req, "language"), "en"))
	if errors.Is(err, ErrUnknownFeedCategory) {
		return nil, clientError("unknown category")
	}
	if err != nil {
		return nil, err
	}
	deduped := dedupeFeedResults(results)
	for i := range deduped {
		deduped[i].ArtworkURL = h.serverArtworkURL(deduped[i].ArtworkURL)
	}
	return deduped, nil
}

// RemoteArtworkRegistrar hands out a server-relative path serving a remote
// image address, or "" when the egress guard refuses it (CORE-2966).
type RemoteArtworkRegistrar interface {
	Register(rawURL string) string
}

// serverArtworkURL rewrites a directory's artwork address to the server's
// artwork proxy so a client never loads a third-party image directly, which
// would hand the directory the client's address. A server-relative path passes
// through; with no proxy wired, or an address the proxy refuses, the result
// has no artwork rather than a remote one.
func (h *Handler) serverArtworkURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw
	}
	if h.remoteArtwork == nil || raw == "" {
		return ""
	}
	return h.remoteArtwork.Register(raw)
}

func dedupeFeedResults(results []FeedTrendingResult) []FeedTrendingResult {
	seen := map[string]bool{}
	out := make([]FeedTrendingResult, 0, len(results))
	for _, result := range results {
		if strings.TrimSpace(result.FeedURL) == "" || seen[result.FeedURL] {
			continue
		}
		seen[result.FeedURL] = true
		out = append(out, result)
	}
	return out
}

// followSuggestions groups, per followed feed, other feeds already in a
// visible Library whose container Entity shares a related Entity with the
// followed feed's container. On-box data only: no directory is consulted.
func (h *Handler) followSuggestions(ctx context.Context, scope auth.Scope, req request) ([]FeedSuggestionGroup, error) {
	if !canDiscoverFeeds(scope) {
		return nil, clientError("adult profile or manager role required")
	}
	groups := []FeedSuggestionGroup{}
	if scope.ProfileID == "" {
		return groups, nil
	}
	perGroup := boundedIntVar(req, "limit", defaultSuggestionsPerGroup, maxSuggestionsPerGroup)
	followed, err := h.store.FollowedSubscriptions(ctx, scope.ProfileID)
	if err != nil || len(followed) == 0 {
		return groups, err
	}
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return nil, err
	}
	followedSet := make(map[store.SubscriptionID]bool, len(followed))
	for _, id := range followed {
		followedSet[id] = true
	}
	for _, library := range libraries {
		libraryGroups, err := h.librarySuggestions(ctx, library.ID, followed, followedSet, filter, perGroup)
		if err != nil {
			return nil, err
		}
		groups = append(groups, libraryGroups...)
		if len(groups) >= maxSuggestionGroups {
			return groups[:maxSuggestionGroups], nil
		}
	}
	return groups, nil
}

func (h *Handler) librarySuggestions(ctx context.Context, libraryID store.LibraryID, followed []store.SubscriptionID, followedSet map[store.SubscriptionID]bool, filter store.LibraryFilter, perGroup int) ([]FeedSuggestionGroup, error) {
	if h.plugins == nil {
		return nil, nil
	}
	bundle, ok := h.libraryBundle(ctx, libraryID)
	if !ok {
		return nil, nil
	}
	kind, _, ok := identify.SubscriptionContainerKind(bundle)
	if !ok {
		return nil, nil
	}
	subscriptions, err := h.store.Subscriptions(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	byContainer := make(map[store.EntityID]store.Subscription, len(subscriptions))
	exclude := map[store.EntityID]bool{}
	for _, subscription := range subscriptions {
		id := identify.SubscriptionContainerID(libraryID, kind.Name, subscription.ID)
		byContainer[id] = subscription
		if followedSet[subscription.ID] {
			exclude[id] = true
		}
	}
	anchors := []store.EntityID{}
	for _, id := range followed {
		container := identify.SubscriptionContainerID(libraryID, kind.Name, id)
		if _, inLibrary := byContainer[container]; inLibrary {
			anchors = append(anchors, container)
		}
	}
	if len(anchors) == 0 {
		return nil, nil
	}
	matches, err := h.store.EntitiesSharingNeighbors(ctx, libraryID, anchors, exclude, filter, perGroup)
	if err != nil {
		return nil, err
	}
	index := map[store.EntityID]int{}
	groups := []FeedSuggestionGroup{}
	for _, match := range matches {
		candidate, isFeed := byContainer[match.Candidate.ID]
		if !isFeed {
			continue
		}
		at, seen := index[match.Anchor]
		if !seen {
			anchor := byContainer[match.Anchor]
			at = len(groups)
			index[match.Anchor] = at
			groups = append(groups, FeedSuggestionGroup{AnchorTitle: subscriptionDisplayTitle(anchor, ""), Via: []string{}, Items: []FeedSuggestion{}})
		}
		group := &groups[at]
		for _, via := range match.Via {
			if title := strings.TrimSpace(via.Title); title != "" && !containsString(group.Via, title) {
				group.Via = append(group.Via, title)
			}
		}
		group.Items = append(group.Items, FeedSuggestion{
			SubscriptionID: string(candidate.ID),
			Title:          subscriptionDisplayTitle(candidate, match.Candidate.Title),
			ArtworkURL:     h.entityArtworkSlots(match.Candidate.ID)[artwork.SlotPoster],
			Source:         SuggestionSourceLocal,
		})
	}
	return groups, nil
}

// subscriptionDisplayTitle names a Subscription for any viewer. The stored
// feed address can carry a private feed's credentials (userinfo, a token in
// the path or query), so it is never returned: without a title the name is
// the feed's host alone.
func subscriptionDisplayTitle(subscription store.Subscription, fallback string) string {
	feedURL := strings.TrimSpace(subscription.FeedURL)
	for _, title := range []string{subscription.Title, fallback} {
		if title = strings.TrimSpace(title); title != "" && title != feedURL {
			return title
		}
	}
	if parsed, err := url.Parse(feedURL); err == nil {
		return parsed.Hostname()
	}
	return ""
}
