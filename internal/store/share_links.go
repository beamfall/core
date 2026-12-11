package store

import (
	"context"
	"database/sql"
	"errors"
)

// MediaShareSource is the raw material for a Media's public share links
// (CORE-3671). Every field is unvetted feed or Subscription data: callers
// must pass each URL through the public-share check before it leaves the
// server. EnclosureURL and FeedURL are secret class (invariant 5); they are
// returned only so that check can run, never to be logged.
type MediaShareSource struct {
	// FeedEntry is false when the Media is not a feed entry; every other
	// field is then empty.
	FeedEntry bool
	// PrivateFeed is true when the Subscription carries a credential
	// reference: its feed URL and enclosure URLs are never shareable.
	PrivateFeed  bool
	FeedURL      string
	WebsiteLink  string
	ItemLink     string
	EnclosureURL string
}

// MediaShareSource reads what a Media's share links are built from. The Media
// must be visible through filter, including the parental ceiling; a hidden,
// absent or sealed Media returns the same "media not found" ValidationError.
func (s *Store) MediaShareSource(ctx context.Context, mediaID MediaID, filter LibraryFilter) (MediaShareSource, error) {
	if mediaID == "" {
		return MediaShareSource{}, ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaShareSource{}, err
	}
	if _, err := s.visibleMediaSQL(ctx, mediaID, filter); err != nil {
		return MediaShareSource{}, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return MediaShareSource{}, err
	}
	var out MediaShareSource
	var authRef string
	err = plane.reader.QueryRowContext(ctx, `
		SELECT se.link_url, se.enclosure_url, s.feed_url, s.auth_ref, s.link_url
		FROM subscription_entry se JOIN subscription s ON s.id = se.subscription_id
		WHERE se.media_id = ?
		ORDER BY se.first_seen_at_ms, se.subscription_id, se.guid
		LIMIT 1
	`, mediaID).Scan(&out.ItemLink, &out.EnclosureURL, &out.FeedURL, &authRef, &out.WebsiteLink)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaShareSource{}, nil
	}
	if err != nil {
		return MediaShareSource{}, err
	}
	out.FeedEntry = true
	out.PrivateFeed = authRef != ""
	return out, nil
}
