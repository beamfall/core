package graph

import (
	"context"
	"errors"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// BookmarkInfo is one saved moment in a Media (CORE-3671). Bookmarks belong to
// the session Profile; no field reads or writes another Profile's.
type BookmarkInfo struct {
	ID              string  `json:"id"`
	MediaID         string  `json:"mediaID"`
	PositionSeconds float64 `json:"positionSeconds"`
	Note            string  `json:"note"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// BookmarkPageInfo is one page of the session Profile's bookmarks; total
// counts every visible bookmark the query matches.
type BookmarkPageInfo struct {
	Items []BookmarkInfo `json:"items"`
	Total int            `json:"total"`
}

// MediaShareLinksInfo carries the links a Media may be shared by. Each is null
// unless it is a public, credential-free URL: a private feed's address, a
// signed enclosure and any LAN or loopback link are never returned.
type MediaShareLinksInfo struct {
	// FeedURL is the Subscription's feed, for following the source.
	FeedURL *string `json:"feedURL"`
	// WebsiteURL is the feed's own website.
	WebsiteURL *string `json:"websiteURL"`
	// ItemURL is the item's web page, or its public enclosure when the feed
	// names no page.
	ItemURL *string `json:"itemURL"`
}

const (
	bookmarksDefaultLimit = 50
	bookmarksMaxLimit     = 500
)

func bookmarkInfo(row store.Bookmark) BookmarkInfo {
	return BookmarkInfo{
		ID:              row.ID,
		MediaID:         string(row.MediaID),
		PositionSeconds: row.PositionSeconds,
		Note:            row.Note,
		CreatedAt:       row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// bookmarkError maps the store's not-found to one client message, so an
// unknown id and another Profile's id read the same.
func bookmarkError(err error) error {
	if errors.Is(err, store.ErrBookmarkNotFound) {
		return clientError("bookmark not found")
	}
	return err
}

// bookmarks lists the session Profile's bookmarks: one Media's in position
// order when mediaID is given, otherwise every visible one, newest first.
func (h *Handler) bookmarks(ctx context.Context, scope auth.Scope, req request) (BookmarkPageInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	limit := boundedIntVar(req, "limit", bookmarksDefaultLimit, bookmarksMaxLimit)
	offset := nonNegativeIntVar(req, "offset")
	rows, total, err := h.store.Bookmarks(ctx, scope.ProfileID, mediaID, scope.LibraryFilter(), limit, offset)
	if err != nil {
		return BookmarkPageInfo{}, bookmarkError(err)
	}
	page := BookmarkPageInfo{Items: make([]BookmarkInfo, 0, len(rows)), Total: total}
	for _, row := range rows {
		page.Items = append(page.Items, bookmarkInfo(row))
	}
	return page, nil
}

func (h *Handler) createBookmark(ctx context.Context, scope auth.Scope, req request) (BookmarkInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return BookmarkInfo{}, clientError("mediaID is required")
	}
	v := newVars(req)
	position, ok := v.Number("positionSeconds")
	note, _ := v.String("note")
	if err := v.Err(); err != nil {
		return BookmarkInfo{}, err
	}
	if !ok {
		return BookmarkInfo{}, clientError("positionSeconds is required")
	}
	row, err := h.store.CreateBookmark(ctx, scope.ProfileID, mediaID, position, note, scope.LibraryFilter(), time.Now())
	if err != nil {
		return BookmarkInfo{}, bookmarkError(err)
	}
	return bookmarkInfo(row), nil
}

func (h *Handler) updateBookmark(ctx context.Context, scope auth.Scope, req request) (BookmarkInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return BookmarkInfo{}, clientError("id is required")
	}
	v := newVars(req)
	var patch store.BookmarkPatch
	if position, ok := v.Number("positionSeconds"); ok {
		patch.PositionSeconds = &position
	}
	if note, ok := v.String("note"); ok {
		patch.Note = &note
	}
	if err := v.Err(); err != nil {
		return BookmarkInfo{}, err
	}
	if patch.PositionSeconds == nil && patch.Note == nil {
		return BookmarkInfo{}, clientError("positionSeconds or note is required")
	}
	row, err := h.store.UpdateBookmark(ctx, scope.ProfileID, id, patch, scope.LibraryFilter(), time.Now())
	if err != nil {
		return BookmarkInfo{}, bookmarkError(err)
	}
	return bookmarkInfo(row), nil
}

func (h *Handler) deleteBookmark(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return false, clientError("id is required")
	}
	if err := h.store.DeleteBookmark(ctx, scope.ProfileID, id, scope.LibraryFilter()); err != nil {
		return false, bookmarkError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityBookmarkDelete, "bookmark", id, ""); err != nil {
		return false, err
	}
	return true, nil
}

// mediaShareLinks returns a visible Media's public share links. Media that is
// not a feed entry has none. A private feed (one with a stored credential)
// never shares its feed URL or an enclosure, only page links that pass the
// public-share check on their own.
func (h *Handler) mediaShareLinks(ctx context.Context, scope auth.Scope, req request) (MediaShareLinksInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return MediaShareLinksInfo{}, clientError("mediaID is required")
	}
	source, err := h.store.MediaShareSource(ctx, mediaID, scope.PlaybackFilter())
	if err != nil {
		var invalid store.ValidationError
		if errors.As(err, &invalid) {
			return MediaShareLinksInfo{}, clientError("unknown media")
		}
		return MediaShareLinksInfo{}, err
	}
	return shareLinksFrom(source), nil
}

func shareLinksFrom(source store.MediaShareSource) MediaShareLinksInfo {
	var info MediaShareLinksInfo
	if !source.FeedEntry {
		return info
	}
	public := !source.PrivateFeed && scrape.PublicShareLink(source.FeedURL) != ""
	if public {
		info.FeedURL = optionalShareLink(source.FeedURL)
	}
	info.WebsiteURL = optionalShareLink(source.WebsiteLink)
	info.ItemURL = optionalShareLink(source.ItemLink)
	if info.ItemURL == nil && public {
		info.ItemURL = optionalShareLink(source.EnclosureURL)
	}
	return info
}

func optionalShareLink(raw string) *string {
	link := scrape.PublicShareLink(raw)
	if link == "" {
		return nil
	}
	return &link
}
