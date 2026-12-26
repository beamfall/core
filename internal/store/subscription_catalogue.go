package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// Feed catalogue and download policy (ADR-0238, CORE-2953).
//
// Grouping: a feed's entries are grouped by their subscription_entry rows
// (SubscriptionEntries lists them in feed order, SubscriptionEntryForMedia
// maps a Media back to its Subscription). Before the catalogue nothing grouped
// a feed's downloads: the scan import minted one ungrouped Media per file. The
// import binding in importMediaFileSQL now attaches a downloaded file to its
// entry's Media, so downloads share the same grouping as file-less entries.

// DownloadPolicy decides which catalogued feed entries the poller downloads.
type DownloadPolicy string

const (
	DownloadPolicyLatest     DownloadPolicy = "latest"
	DownloadPolicyNewOnly    DownloadPolicy = "new-only"
	DownloadPolicyEverything DownloadPolicy = "everything"
	DownloadPolicyStreamOnly DownloadPolicy = "stream-only"

	// DefaultDownloadLatestN is N for the `latest` policy.
	DefaultDownloadLatestN = 3
)

// SubscriptionPolicy is a Subscription's download policy.
type SubscriptionPolicy struct {
	Policy  DownloadPolicy
	LatestN int
}

// SubscriptionEntryDownloadState tracks a catalogued entry's download.
type SubscriptionEntryDownloadState string

const (
	EntryDownloadNone       SubscriptionEntryDownloadState = "none"
	EntryDownloadQueued     SubscriptionEntryDownloadState = "queued"
	EntryDownloadDownloaded SubscriptionEntryDownloadState = "downloaded"
	EntryDownloadFailed     SubscriptionEntryDownloadState = "failed"
)

// FeedCatalogEntry is one parsed feed entry the poller hands the store.
// EnclosureURL is secret class (invariant 5): never logged, never on the wire.
type FeedCatalogEntry struct {
	GUID            string
	Title           string
	Description     string
	PublishedAt     time.Time
	DurationSeconds int64
	EnclosureURL    string
	EnclosureType   string
	EnclosureLength int64
	// Position is the entry's index in the feed document (0 = first).
	Position int
	// FeedTitle is the channel title, used for the Media's grouping metadata.
	FeedTitle string
	// Link is the entry's public web page and FeedLink the channel website
	// (CORE-3671). The poller passes only links that already cleared the
	// public-share check, or ""; the store keeps them for mediaShareLinks.
	Link     string
	FeedLink string
}

// shareLinkColumnValue keeps a link inside the link_url column cap; a longer
// one is dropped rather than truncated into a different URL.
func shareLinkColumnValue(link string) string {
	link = strings.TrimSpace(link)
	if len(link) > maxShareLinkColumnBytes {
		return ""
	}
	return link
}

// maxShareLinkColumnBytes matches the link_url CHECK in catalog 0193.
const maxShareLinkColumnBytes = 2048

// SubscriptionEntry is a catalogued feed entry bound to its Media.
type SubscriptionEntry struct {
	SubscriptionID  SubscriptionID
	GUID            string
	MediaID         MediaID
	Title           string
	FeedPosition    int
	PublishedAt     time.Time
	FirstSeenAt     time.Time
	EnclosureURL    string // secret class: never logged, never on the wire
	EnclosureType   string
	EnclosureLength int64
	DownloadState   SubscriptionEntryDownloadState
	DownloadPath    string
	// Downloaded reports whether the Media has a live, non-provisional file.
	Downloaded bool
}

// SubscriptionEntryStreamKey is the proxy-tee registration GUID for an entry;
// its Media ID is ProvisionalMediaID(library, SubscriptionEntryStreamKey(...)).
func SubscriptionEntryStreamKey(id SubscriptionID, guid string) string {
	return string(id) + "\x00" + guid
}

// SubscriptionEntryMediaID is the file-less Media ID for a feed entry.
func SubscriptionEntryMediaID(libraryID LibraryID, id SubscriptionID, guid string) MediaID {
	return ProvisionalMediaID(libraryID, SubscriptionEntryStreamKey(id, guid))
}

const (
	opaqueFeedGUIDPrefix   = "urn:beamfall:feed-entry:"
	opaqueFeedOriginPrefix = "urn:beamfall:feed:"
)

func feedGUIDExternalID(guid string) string {
	if u, err := url.Parse(guid); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return fmt.Sprintf("%s%x", opaqueFeedGUIDPrefix, sha256.Sum256([]byte("guid\x00"+guid)))
	}
	return guid
}

// feedOriginExternalID derives an opaque, Library-scoped identifier for a
// Subscription's normalized FeedURL so retained downloads can be matched back
// to the same feed on re-follow without exposing the feed URL or its credentials.
func feedOriginExternalID(libraryID LibraryID, feedURL string) string {
	if libraryID == "" || feedURL == "" {
		return ""
	}
	return fmt.Sprintf("%s%x", opaqueFeedOriginPrefix, sha256.Sum256([]byte("feed\x00"+string(libraryID)+"\x00"+feedURL)))
}

// stampSubscriptionFeedOriginTx ensures every live Media still associated with
// subscription carries its opaque feed-origin external ID before the
// Subscription and its entry/receipt rows are deleted, so downloads created
// before a poll or reconciliation backfilled feed-origin can still be adopted
// when the same feed is followed again.
func stampSubscriptionFeedOriginTx(ctx context.Context, tx *sql.Tx, subscription Subscription) error {
	origin := feedOriginExternalID(subscription.LibraryID, subscription.FeedURL)
	if origin == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO media_external_id(media_id, scheme, value)
		SELECT m.id, ?, ?
		FROM (
			SELECT se.media_id AS id
			FROM subscription_entry se
			WHERE se.subscription_id = ?
			UNION
			SELECT mf.media_id AS id
			FROM subscription_seen_entry seen
			JOIN media_file mf ON mf.path = seen.path AND mf.missing_at_ms IS NULL AND mf.provisional = 0
			WHERE seen.subscription_id = ? AND seen.path <> ''
		) refs
		JOIN media m ON m.id = refs.id AND m.library_id = ? AND m.trashed_at_ms IS NULL
	`, subscriptionFeedOriginScheme, origin, subscription.ID, subscription.ID, subscription.LibraryID)
	return err
}

func feedEntryFallbackTitle(guid string) string {
	if u, err := url.Parse(guid); err == nil && (u.Host != "" || u.Scheme == "http" || u.Scheme == "https") {
		return "Untitled"
	}
	return guid
}

// UpsertSubscriptionCatalog records every entry of a parsed feed: new entries
// get a file-less Media, known entries refresh position, title and enclosure.
// It returns the entries created by this call.
//
// A new entry whose GUID was already downloaded before the catalogue existed
// (a subscription_seen_entry receipt whose path is a live file of the Library)
// binds to that file's Media instead of minting a second one. The back
// catalogue of a never-polled Subscription is stamped FirstSeenAt = AddedAt, so
// the new-only policy downloads only entries that arrive after the follow.
func (s *Store) UpsertSubscriptionCatalog(ctx context.Context, id SubscriptionID, entries []FeedCatalogEntry, now time.Time) ([]SubscriptionEntry, error) {
	return s.UpsertSubscriptionCatalogWithInitialDownloads(ctx, id, entries, now, nil)
}

// UpsertSubscriptionCatalogWithInitialDownloads records the initial download
// selection in the same transaction as the first catalogue. The selector runs
// only for an empty catalogue. It may be nil when no initial selection is needed.
func (s *Store) UpsertSubscriptionCatalogWithInitialDownloads(ctx context.Context, id SubscriptionID, entries []FeedCatalogEntry, now time.Time, selectInitial func() []string) ([]SubscriptionEntry, error) {
	created, _, err := s.upsertSubscriptionCatalog(ctx, id, entries, now, selectInitial, false, nil)
	return created, err
}

// UpsertPolledSubscriptionCatalog commits the catalogue and inbox events
// together, then returns the events eligible for best-effort push delivery.
func (s *Store) UpsertPolledSubscriptionCatalog(ctx context.Context, id SubscriptionID, entries []FeedCatalogEntry, now time.Time, selectInitial func() []string, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) ([]Notification, error) {
	_, pushes, err := s.upsertSubscriptionCatalog(ctx, id, entries, now, selectInitial, true, resolveCertification)
	return pushes, err
}

func (s *Store) upsertSubscriptionCatalog(ctx context.Context, id SubscriptionID, entries []FeedCatalogEntry, now time.Time, selectInitial func() []string, notify bool, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) ([]SubscriptionEntry, []Notification, error) {
	if id == "" {
		return nil, nil, errors.New("subscription ID is required")
	}
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return nil, nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, nil, err
	}
	subscription, plane, err := s.subscriptionOnPlaneLocked(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	// An Encrypted Library's catalogue stays on its plane (CORE-3811): no
	// inbox notification, shared media event or preview adoption names it.
	notify = notify && !plane.encrypted
	created, minted, pushes, err := s.upsertSubscriptionCatalogSQL(ctx, plane, subscription, entries, now.UTC(), selectInitial, notify, resolveCertification)
	if err != nil {
		return nil, nil, err
	}
	if plane.encrypted {
		return created, nil, nil
	}
	for _, mediaID := range minted {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventCreated, mediaID, nil, now.UTC()); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventCreated, "media", mediaID, "error", eventErr)
		}
	}
	// A preview play before the follow keeps its progress (CORE-3672).
	if adoptErr := s.adoptPreviewProgressLocked(ctx, subscription, created); adoptErr != nil {
		slog.Warn("feed preview progress not carried to the followed entries", "subscription", subscription.ID, "error", adoptErr)
	}
	return created, pushes, nil
}

func (s *Store) upsertSubscriptionCatalogSQL(ctx context.Context, plane catalogPlane, subscription Subscription, entries []FeedCatalogEntry, now time.Time, selectInitial func() []string, notify bool, resolveCertification func([]ProfileCertificationCeiling) []CertificationConstraint) ([]SubscriptionEntry, []MediaID, []Notification, error) {
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()

	known := map[string]MediaID{}
	rows, err := tx.QueryContext(ctx, `SELECT guid, media_id FROM subscription_entry WHERE subscription_id = ?`, subscription.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var guid string
		var mediaID MediaID
		if err := rows.Scan(&guid, &mediaID); err != nil {
			_ = rows.Close()
			return nil, nil, nil, err
		}
		known[guid] = mediaID
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	firstSeen := now
	initialSelection := len(known) == 0 && selectInitial != nil && len(entries) > 0
	var queued map[string]bool
	if initialSelection {
		queued = map[string]bool{}
		for _, guid := range selectInitial() {
			queued[guid] = true
		}
	}
	if len(known) == 0 && (subscription.LastPolledAt.IsZero() || initialSelection) {
		firstSeen = subscription.AddedAt
	} else if firstSeen.UnixMilli() <= subscription.AddedAt.UnixMilli() {
		firstSeen = subscription.AddedAt.Add(time.Millisecond)
	}

	created := []SubscriptionEntry{}
	minted := []MediaID{}
	feedTitle := ""
	feedLink, sawEntry := "", false
	// Insert oldest first so rowid DESC (the recently-added order) lists the
	// newest entry first; feeds publish newest-first, so ties keep feed order.
	ordered := slices.Clone(entries)
	slices.SortStableFunc(ordered, func(a, b FeedCatalogEntry) int {
		if c := a.PublishedAt.Compare(b.PublishedAt); c != 0 {
			return c
		}
		return b.Position - a.Position
	})
	for _, entry := range ordered {
		guid := strings.TrimSpace(entry.GUID)
		if guid == "" {
			continue
		}
		if feedTitle == "" {
			feedTitle = strings.TrimSpace(entry.FeedTitle)
		}
		if !sawEntry {
			feedLink, sawEntry = shareLinkColumnValue(entry.FeedLink), true
		}
		title := strings.TrimSpace(entry.Title)
		if mediaID, ok := known[guid]; ok {
			if mediaID == "" {
				continue // a duplicate GUID later in the same document
			}
			if err := refreshSubscriptionEntryTx(ctx, tx, subscription, guid, mediaID, title, entry); err != nil {
				return nil, nil, nil, err
			}
			known[guid] = ""
			continue
		}
		known[guid] = ""
		row := SubscriptionEntry{
			SubscriptionID:  subscription.ID,
			GUID:            guid,
			Title:           title,
			FeedPosition:    entry.Position,
			PublishedAt:     entry.PublishedAt,
			FirstSeenAt:     firstSeen,
			EnclosureURL:    entry.EnclosureURL,
			EnclosureType:   entry.EnclosureType,
			EnclosureLength: max(0, entry.EnclosureLength),
			DownloadState:   EntryDownloadNone,
		}
		archived, path, err := archivedSubscriptionMediaTx(ctx, tx, subscription, guid)
		if err != nil {
			return nil, nil, nil, err
		}
		rebound := false
		if archived == "" {
			if plane.encrypted {
				archived, path, err = unfollowedSubscriptionMediaTx(ctx, tx, subscription, guid)
			} else {
				archived, path, err = unfollowedDownloadTx(ctx, tx, subscription, guid)
			}
			if err != nil {
				return nil, nil, nil, err
			}
			rebound = archived != ""
		}
		if rebound && path == "" {
			row.MediaID = archived
			if queued[guid] {
				row.DownloadState = EntryDownloadQueued
			}
		} else if archived != "" {
			row.MediaID, row.DownloadState, row.DownloadPath, row.Downloaded = archived, EntryDownloadDownloaded, path, true
		} else {
			if queued[guid] {
				row.DownloadState = EntryDownloadQueued
			}
			row.MediaID = SubscriptionEntryMediaID(subscription.LibraryID, subscription.ID, guid)
			inserted, err := insertSubscriptionEntryMediaTx(ctx, tx, subscription, row, entry)
			if err != nil {
				return nil, nil, nil, err
			}
			if inserted {
				minted = append(minted, row.MediaID)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)
		`, row.MediaID, subscriptionFeedGUIDScheme, feedGUIDExternalID(guid)); err != nil {
			return nil, nil, nil, err
		}
		if origin := feedOriginExternalID(subscription.LibraryID, subscription.FeedURL); origin != "" {
			if _, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)
			`, row.MediaID, subscriptionFeedOriginScheme, origin); err != nil {
				return nil, nil, nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO subscription_entry(subscription_id, guid, media_id, feed_position, published_at_ms,
			  first_seen_at_ms, enclosure_url, enclosure_type, enclosure_length, download_state, download_path, link_url)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, row.SubscriptionID, row.GUID, row.MediaID, row.FeedPosition, unixMilliOrZero(row.PublishedAt),
			row.FirstSeenAt.UnixMilli(), row.EnclosureURL, row.EnclosureType, row.EnclosureLength,
			row.DownloadState, row.DownloadPath, shareLinkColumnValue(entry.Link)); err != nil {
			return nil, nil, nil, err
		}
		if rebound {
			if err := rebindUnfollowedSubscriptionMediaTx(ctx, tx, subscription, row, entry); err != nil {
				return nil, nil, nil, err
			}
		}
		created = append(created, row)
	}
	// Callers see the feed's own order regardless of insertion order.
	slices.SortStableFunc(created, func(a, b SubscriptionEntry) int { return a.FeedPosition - b.FeedPosition })
	if sawEntry {
		// The channel website follows the feed on every poll that lists an
		// entry, so a removed or newly credentialed link stops being shared.
		if _, err := tx.ExecContext(ctx, `UPDATE subscription SET link_url = ? WHERE id = ? AND link_url <> ?`, feedLink, subscription.ID, feedLink); err != nil {
			return nil, nil, nil, err
		}
	}
	if subscription.Title == "" && feedTitle != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE subscription SET title = ? WHERE id = ? AND title = ''`, feedTitle, subscription.ID); err != nil {
			return nil, nil, nil, err
		}
	}
	if initialSelection && len(created) > 0 {
		if err := recordInitialSubscriptionPollTx(ctx, tx, subscription.ID, now); err != nil {
			return nil, nil, nil, err
		}
	}
	var pushes []Notification
	var notified []ProfileID
	if notify {
		pushes, notified, err = s.recordSubscriptionNotifications(ctx, tx, subscription, created, minted, now, resolveCertification)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, nil, err
	}
	for _, recipient := range notified {
		if eventErr := s.appendNotificationEventLocked(ctx, recipient, now); eventErr != nil {
			slog.Warn("notification invalidation outbox event append failed", "profile", recipient, "error", eventErr)
		}
	}
	return created, minted, pushes, nil
}

// refreshSubscriptionEntryTx updates a known entry's feed-sourced fields. The
// Media title follows the feed unless identification locked it; probe facts
// of a downloaded file are never overwritten by the feed's guesses.
func refreshSubscriptionEntryTx(ctx context.Context, tx *sql.Tx, subscription Subscription, guid string, mediaID MediaID, title string, entry FeedCatalogEntry) error {
	id := subscription.ID
	pubMS := unixMilliOrZero(entry.PublishedAt)
	if _, err := tx.ExecContext(ctx, `
		UPDATE subscription_entry
		SET feed_position = ?,
		    published_at_ms = CASE WHEN ? > 0 THEN ? ELSE published_at_ms END,
		    enclosure_url = ?, enclosure_type = ?, enclosure_length = ?, link_url = ?
		WHERE subscription_id = ? AND guid = ?
	`, entry.Position, pubMS, pubMS, entry.EnclosureURL, entry.EnclosureType,
		max(0, entry.EnclosureLength), shareLinkColumnValue(entry.Link), id, guid); err != nil {
		return err
	}
	if title != "" {
		displayTitle := titleOrFeedFallback(title, guid)
		if _, err := tx.ExecContext(ctx, `
			UPDATE media SET title = ?
			WHERE id = ? AND title <> ? AND title_identified = 0 AND trashed_at_ms IS NULL
		`, displayTitle, mediaID, displayTitle); err != nil {
			return err
		}
	}
	if origin := feedOriginExternalID(subscription.LibraryID, subscription.FeedURL); origin != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)
		`, mediaID, subscriptionFeedOriginScheme, origin); err != nil {
			return err
		}
	}
	return repairLegacyFeedIdentity(ctx, tx, id, guid, mediaID)
}

func repairLegacyFeedIdentity(ctx context.Context, tx *sql.Tx, id SubscriptionID, guid string, mediaID MediaID) error {
	if title := feedEntryFallbackTitle(guid); title != guid {
		if _, err := tx.ExecContext(ctx, `UPDATE media SET title = ? WHERE id = ? AND title = ?`, title, mediaID, guid); err != nil {
			return err
		}
	}
	if opaque := feedGUIDExternalID(guid); opaque != guid {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO media_external_id(media_id, scheme, value)
			SELECT media_id, scheme, CASE WHEN scheme = ? THEN ? ELSE ? END
			FROM media_external_id WHERE media_id = ? AND ((scheme = ? AND value = ?) OR (scheme = ? AND value = ?))
		`, subscriptionFeedGUIDScheme, opaque, SubscriptionEntryStreamKey(id, opaque),
			mediaID, subscriptionFeedGUIDScheme, guid, ProvisionalExternalIDScheme, SubscriptionEntryStreamKey(id, guid)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			DELETE FROM media_external_id
			WHERE media_id = ? AND ((scheme = ? AND value = ?) OR (scheme = ? AND value = ?))
		`, mediaID, subscriptionFeedGUIDScheme, guid, ProvisionalExternalIDScheme, SubscriptionEntryStreamKey(id, guid))
		return err
	}
	return nil
}

func titleOrFeedFallback(title, guid string) string {
	if title == "" || title == guid {
		return feedEntryFallbackTitle(guid)
	}
	return title
}

// SubscriptionBackCatalogue is the set of skipped initial GUIDs recorded for
// a Library that cannot hold file-less Media.
func (s *Store) SubscriptionBackCatalogue(ctx context.Context, id SubscriptionID) (map[string]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT guid FROM subscription_seen_entry
		WHERE subscription_id = ? AND path = '' AND seen_at_ms = 0
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	skipped := map[string]bool{}
	for rows.Next() {
		var guid string
		if err := rows.Scan(&guid); err != nil {
			return nil, err
		}
		skipped[guid] = true
	}
	return skipped, rows.Err()
}

// RecordInitialSubscriptionDownloads commits the initial selection before
// downloading any bytes. When the Library has no catalogue, it records
// excluded GUIDs with a blank path and zero time instead of queuing Media.
func (s *Store) RecordInitialSubscriptionDownloads(ctx context.Context, id SubscriptionID, queued, skipped []string, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, guid := range queued {
		if _, err := tx.ExecContext(ctx, `
			UPDATE subscription_entry SET download_state = ?
			WHERE subscription_id = ? AND guid = ? AND download_state = ?
		`, EntryDownloadQueued, id, guid, EntryDownloadNone); err != nil {
			return err
		}
	}
	for _, guid := range skipped {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO subscription_seen_entry(subscription_id, guid, seen_at_ms, path)
			VALUES (?, ?, 0, '')
		`, id, guid); err != nil {
			return err
		}
	}
	if err := recordInitialSubscriptionPollTx(ctx, tx, id, now); err != nil {
		return err
	}
	return tx.Commit()
}

func recordInitialSubscriptionPollTx(ctx context.Context, tx *sql.Tx, id SubscriptionID, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE subscription SET last_polled_at_ms = ?, etag = '', last_modified = '' WHERE id = ?
	`, now.UnixMilli(), id)
	return err
}

// archivedSubscriptionMediaTx resolves a pre-catalogue download of guid: the
// receipt's path when it is a live, untrashed file of the Library.
func archivedSubscriptionMediaTx(ctx context.Context, tx *sql.Tx, subscription Subscription, guid string) (MediaID, string, error) {
	var mediaID MediaID
	var path string
	err := tx.QueryRowContext(ctx, `
		SELECT mf.media_id, mf.path
		FROM subscription_seen_entry se
		JOIN media_file mf ON mf.path = se.path
		JOIN media m ON m.id = mf.media_id
		WHERE se.subscription_id = ? AND se.guid = ? AND se.path <> ''
		  AND m.library_id = ? AND m.trashed_at_ms IS NULL
		  AND mf.missing_at_ms IS NULL AND mf.provisional = 0
		LIMIT 1
	`, subscription.ID, guid, subscription.LibraryID).Scan(&mediaID, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return mediaID, path, err
}

// unfollowedSubscriptionMediaTx finds the Media an earlier follow of this
// Library left for guid on an Encrypted Library's plane (CORE-3045): the plane
// has no trash, so an unfollow keeps the entry Media, file-less or not, with
// its play state, and a re-follow rebinds it instead of minting a duplicate.
// The match is the entry's feed-guid External ID on a Media of this Library
// that no catalogue entry names; it is read inside the plane transaction and
// never leaves the plane. path is the Media's live file, or "" for none.
func unfollowedSubscriptionMediaTx(ctx context.Context, tx *sql.Tx, subscription Subscription, guid string) (MediaID, string, error) {
	var mediaID MediaID
	var path string
	err := tx.QueryRowContext(ctx, `
		SELECT m.id, COALESCE((SELECT mf.path FROM media_file mf
		    WHERE mf.media_id = m.id AND mf.missing_at_ms IS NULL AND mf.provisional = 0
		    ORDER BY mf.path LIMIT 1), '') AS live_path
		FROM media_external_id x JOIN media m ON m.id = x.media_id
		WHERE x.scheme = ? AND x.value = ? AND m.library_id = ? AND m.trashed_at_ms IS NULL
		  AND NOT EXISTS (SELECT 1 FROM subscription_entry se WHERE se.media_id = m.id)
		ORDER BY live_path = '', m.id
		LIMIT 1
	`, subscriptionFeedGUIDScheme, feedGUIDExternalID(guid), subscription.LibraryID).Scan(&mediaID, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return mediaID, path, err
}

// unfollowedDownloadTx finds the download an earlier follow of this feed left
// for an entry in a plaintext Library. An unfollow trashes that feed's file-less
// Media but keeps its downloads, so following the same feed again binds them
// instead of listing and downloading each a second time.
//
// Matching requires both the entry's feed-guid and the opaque feed-origin
// identifier stamped from the Subscription's normalized FeedURL, plus the
// Subscription's root folder and a unique unbound candidate, so a different
// feed that happens to reuse a GUID and title never takes over another feed's
// download.
func unfollowedDownloadTx(ctx context.Context, tx *sql.Tx, subscription Subscription, guid string) (MediaID, string, error) {
	origin := feedOriginExternalID(subscription.LibraryID, subscription.FeedURL)
	if origin == "" || subscription.Root == "" {
		return "", "", nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT m.id, mf.path
		FROM media_external_id x
		JOIN media_external_id o ON o.media_id = x.media_id AND o.scheme = ? AND o.value = ?
		JOIN media m ON m.id = x.media_id
		JOIN media_file mf ON mf.media_id = m.id AND mf.missing_at_ms IS NULL AND mf.provisional = 0
		WHERE x.scheme = ? AND x.value = ? AND m.library_id = ? AND m.trashed_at_ms IS NULL
		  AND NOT EXISTS (SELECT 1 FROM subscription_entry se WHERE se.media_id = m.id)
		ORDER BY m.id, mf.path
	`, subscriptionFeedOriginScheme, origin, subscriptionFeedGUIDScheme, feedGUIDExternalID(guid), subscription.LibraryID)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var found MediaID
	var foundPath string
	for rows.Next() {
		var mediaID MediaID
		var path string
		if err := rows.Scan(&mediaID, &path); err != nil {
			return "", "", err
		}
		// The poller puts a download directly in its Subscription's root.
		if filepath.Dir(path) != filepath.Clean(subscription.Root) || mediaID == found {
			continue
		}
		if found != "" {
			return "", "", nil
		}
		found, foundPath = mediaID, path
	}
	return found, foundPath, rows.Err()
}

// rebindUnfollowedSubscriptionMediaTx refreshes a rebound Media from the feed,
// attaches the new Subscription's stream key so a later missing download can
// stream through the proxy, and when it holds a downloaded file records the
// receipt so the new Subscription treats the entry as already downloaded.
func rebindUnfollowedSubscriptionMediaTx(ctx context.Context, tx *sql.Tx, subscription Subscription, row SubscriptionEntry, entry FeedCatalogEntry) error {
	id := subscription.ID
	if err := refreshSubscriptionEntryTx(ctx, tx, subscription, row.GUID, row.MediaID, row.Title, entry); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)
	`, row.MediaID, ProvisionalExternalIDScheme, provisionalGUIDExternalID(SubscriptionEntryStreamKey(id, row.GUID))); err != nil {
		return err
	}
	if row.DownloadPath == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO subscription_seen_entry(subscription_id, guid, seen_at_ms, path, feed_position)
		VALUES (?, ?, ?, ?, ?)
	`, id, row.GUID, row.FirstSeenAt.UnixMilli(), row.DownloadPath, row.FeedPosition)
	return err
}

// insertSubscriptionEntryMediaTx creates the entry's file-less Media and its
// stream key. inserted is false when the Media row already existed.
func insertSubscriptionEntryMediaTx(ctx context.Context, tx *sql.Tx, subscription Subscription, row SubscriptionEntry, entry FeedCatalogEntry) (bool, error) {
	container, codec, class := enclosureMediaFacts(entry.EnclosureType)
	title := titleOrFeedFallback(row.Title, row.GUID)
	result, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, summary, duration_seconds, container, codec, media_class, mutated_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'scan')
		ON CONFLICT(id) DO NOTHING
	`, row.MediaID, subscription.LibraryID, title, strings.TrimSpace(entry.Description),
		max(0, int(entry.DurationSeconds)), container, codec, class)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO media_external_id(media_id, scheme, value) VALUES (?, ?, ?)
	`, row.MediaID, ProvisionalExternalIDScheme, provisionalGUIDExternalID(SubscriptionEntryStreamKey(subscription.ID, row.GUID))); err != nil {
		return false, err
	}
	return affected > 0, nil
}

// enclosureMediaFacts guesses container, codec and class from an enclosure
// MIME type until a download is probed. mp3 is the default, matching
// provisional Media.
func enclosureMediaFacts(mimeType string) (container, codec string, class MediaClass) {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.IndexByte(mimeType, ';'); i >= 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	switch mimeType {
	case "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/mp4a-latm":
		return "m4a", "aac", MediaClassAudio
	case "audio/aac", "audio/aacp", "audio/x-aac":
		return "aac", "aac", MediaClassAudio
	case "audio/ogg", "audio/vorbis":
		return "ogg", "vorbis", MediaClassAudio
	case "audio/opus":
		return "opus", "opus", MediaClassAudio
	case "audio/flac", "audio/x-flac":
		return "flac", "flac", MediaClassAudio
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav", "pcm_s16le", MediaClassAudio
	case "video/mp4", "video/x-m4v":
		return "mp4", "h264", MediaClassVideo
	case "video/quicktime":
		return "mov", "h264", MediaClassVideo
	case "video/webm":
		return "webm", "vp9", MediaClassVideo
	}
	return "mp3", "mp3", MediaClassAudio
}

const subscriptionEntryColumns = `
	SELECT se.subscription_id, se.guid, se.media_id, m.title, se.feed_position, se.published_at_ms,
	  se.first_seen_at_ms, se.enclosure_url, se.enclosure_type, se.enclosure_length,
	  se.download_state, se.download_path,
	  EXISTS (SELECT 1 FROM media_file mf WHERE mf.media_id = se.media_id
	    AND mf.missing_at_ms IS NULL AND mf.provisional = 0)
	FROM subscription_entry se JOIN media m ON m.id = se.media_id`

func scanSubscriptionEntryRow(scan func(...any) error) (SubscriptionEntry, error) {
	var entry SubscriptionEntry
	var publishedMS, firstSeenMS int64
	var downloaded int
	if err := scan(&entry.SubscriptionID, &entry.GUID, &entry.MediaID, &entry.Title, &entry.FeedPosition,
		&publishedMS, &firstSeenMS, &entry.EnclosureURL, &entry.EnclosureType, &entry.EnclosureLength,
		&entry.DownloadState, &entry.DownloadPath, &downloaded); err != nil {
		return SubscriptionEntry{}, err
	}
	entry.PublishedAt = optionalUnixMilli(publishedMS)
	entry.FirstSeenAt = time.UnixMilli(firstSeenMS).UTC()
	entry.Downloaded = downloaded != 0
	if entry.Title == entry.GUID {
		entry.Title = feedEntryFallbackTitle(entry.GUID)
	}
	return entry, nil
}

// SubscriptionSummary is the manager overview's download policy and catalogue totals.
type SubscriptionSummary struct {
	Policy          SubscriptionPolicy
	EntryCount      int
	DownloadedCount int
	CatalogBytes    int64
}

// SubscriptionSummaries reads one authorized Library on its own catalogue plane.
// As in SubscriptionEntries, trashed entries count, and only a live file counts as downloaded.
func (s *Store) SubscriptionSummaries(ctx context.Context, libraryID LibraryID) (map[SubscriptionID]SubscriptionSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.subscriptionLibraryPlaneLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}

	// SQLite SUM errors on signed overflow. Sum high and low words separately and
	// combine them in Go to retain the previous int64 addition semantics.
	// #nosec G202 -- the plane filter is a closed store constant.
	rows, err := plane.reader.QueryContext(ctx, `
        SELECT s.id, s.download_policy, s.download_latest_n, COUNT(se.guid),
          SUM(EXISTS (SELECT 1 FROM media_file mf WHERE mf.media_id = se.media_id
            AND mf.missing_at_ms IS NULL AND mf.provisional = 0)),
          SUM(CASE WHEN se.enclosure_length > 0 THEN se.enclosure_length >> 32 ELSE 0 END),
          SUM(CASE WHEN se.enclosure_length > 0 THEN se.enclosure_length & 4294967295 ELSE 0 END)
        FROM subscription s LEFT JOIN subscription_entry se ON se.subscription_id = s.id
        WHERE s.library_id = ? AND `+plane.planeFilterSQL()+`
        GROUP BY s.id`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	summaries := make(map[SubscriptionID]SubscriptionSummary)
	for rows.Next() {
		var id SubscriptionID
		var summary SubscriptionSummary
		var high, low int64
		if err := rows.Scan(&id, &summary.Policy.Policy, &summary.Policy.LatestN, &summary.EntryCount, &summary.DownloadedCount, &high, &low); err != nil {
			return nil, err
		}
		if summary.Policy.LatestN <= 0 {
			summary.Policy.LatestN = DefaultDownloadLatestN
		}
		summary.CatalogBytes = high<<32 + low
		summaries[id] = summary
	}
	return summaries, rows.Err()
}

// SubscriptionEntries lists a Subscription's catalogued entries in feed order.
func (s *Store) SubscriptionEntries(ctx context.Context, id SubscriptionID) ([]SubscriptionEntry, error) {
	return s.subscriptionEntries(ctx, id, true)
}

// SubscriptionDocumentEntries excludes trashed Media from document ingest.
func (s *Store) SubscriptionDocumentEntries(ctx context.Context, id SubscriptionID) ([]SubscriptionEntry, error) {
	return s.subscriptionEntries(ctx, id, false)
}

func (s *Store) subscriptionEntries(ctx context.Context, id SubscriptionID, includeTrashed bool) ([]SubscriptionEntry, error) {
	if id == "" {
		return nil, errors.New("subscription ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, subscriptionEntryColumns+`
		WHERE se.subscription_id = ? AND (? OR m.trashed_at_ms IS NULL)
		ORDER BY se.feed_position, se.first_seen_at_ms, se.guid`, id, includeTrashed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []SubscriptionEntry{}
	for rows.Next() {
		entry, err := scanSubscriptionEntryRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// SubscriptionEntryPollDates reads only the GUIDs and publication timestamps
// needed for adaptive polling cadence and dormancy decisions.
func (s *Store) SubscriptionEntryPollDates(ctx context.Context, id SubscriptionID) ([]SubscriptionEntry, error) {
	if id == "" {
		return nil, errors.New("subscription ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT guid, published_at_ms, first_seen_at_ms
		FROM subscription_entry
		WHERE subscription_id = ?
		ORDER BY published_at_ms DESC, first_seen_at_ms DESC, guid
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []SubscriptionEntry{}
	for rows.Next() {
		var guid string
		var publishedMS, firstSeenMS int64
		if err := rows.Scan(&guid, &publishedMS, &firstSeenMS); err != nil {
			return nil, err
		}
		entries = append(entries, SubscriptionEntry{
			GUID:        guid,
			PublishedAt: optionalUnixMilli(publishedMS),
			FirstSeenAt: optionalUnixMilli(firstSeenMS),
		})
	}
	return entries, rows.Err()
}

// SubscriptionEntryForMedia returns the entry and Subscription a Media
// represents; ok is false when the Media is not a feed entry.
func (s *Store) SubscriptionEntryForMedia(ctx context.Context, mediaID MediaID) (SubscriptionEntry, Subscription, bool, error) {
	if mediaID == "" {
		return SubscriptionEntry{}, Subscription{}, false, errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return SubscriptionEntry{}, Subscription{}, false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if errors.Is(err, errPlaneMediaNotFound) {
		return SubscriptionEntry{}, Subscription{}, false, nil
	}
	if err != nil {
		return SubscriptionEntry{}, Subscription{}, false, err
	}
	entry, err := scanSubscriptionEntryRow(plane.reader.QueryRowContext(ctx, subscriptionEntryColumns+`
		WHERE se.media_id = ? ORDER BY se.first_seen_at_ms, se.subscription_id, se.guid LIMIT 1`, mediaID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return SubscriptionEntry{}, Subscription{}, false, nil
	}
	if err != nil {
		return SubscriptionEntry{}, Subscription{}, false, err
	}
	subscription, err := scanSubscription(plane.reader.QueryRowContext(ctx, subscriptionColumns+` WHERE id = ?`, entry.SubscriptionID))
	subscription.Encrypted = plane.encrypted
	if err != nil {
		return SubscriptionEntry{}, Subscription{}, false, err
	}
	return entry, subscription, true, nil
}

// SetSubscriptionEntryDownload records an entry's download state and target
// path. A path recorded here binds the scan import of that file to the
// entry's Media.
func (s *Store) SetSubscriptionEntryDownload(ctx context.Context, id SubscriptionID, guid string, state SubscriptionEntryDownloadState, path string) error {
	if id == "" {
		return errors.New("subscription ID is required")
	}
	if strings.TrimSpace(guid) == "" {
		return errors.New("entry GUID is required")
	}
	switch state {
	case EntryDownloadNone, EntryDownloadQueued, EntryDownloadDownloaded, EntryDownloadFailed:
	default:
		return ValidationError("download state is invalid")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return err
	}
	result, err := plane.writer.ExecContext(ctx, `
		UPDATE subscription_entry SET download_state = ?, download_path = ?
		WHERE subscription_id = ? AND guid = ?
	`, state, strings.TrimSpace(path), id, guid)
	if err != nil {
		return err
	}
	return requireOneRow(result, ValidationError("subscription entry not found"))
}

// SubscriptionDownloadPolicy reads the catalogue download policy for a Subscription.
func (s *Store) SubscriptionDownloadPolicy(ctx context.Context, id SubscriptionID) (SubscriptionPolicy, error) {
	if id == "" {
		return SubscriptionPolicy{}, errors.New("subscription ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return SubscriptionPolicy{}, err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return SubscriptionPolicy{}, err
	}
	var policy SubscriptionPolicy
	err = plane.reader.QueryRowContext(ctx, `
		SELECT download_policy, download_latest_n FROM subscription WHERE id = ?
	`, id).Scan(&policy.Policy, &policy.LatestN)
	if errors.Is(err, sql.ErrNoRows) {
		return SubscriptionPolicy{}, ErrSubscriptionNotFound
	}
	if err != nil {
		return SubscriptionPolicy{}, err
	}
	if policy.LatestN <= 0 {
		policy.LatestN = DefaultDownloadLatestN
	}
	return policy, nil
}

// SetSubscriptionDownloadPolicy changes the policy. latestN <= 0 keeps the
// default. An active Subscription becomes due now. Clearing its conditional-GET
// validators makes the next poll apply the policy to the full
// feed rather than to an unchanged (304) response. Advancing the refresh stamp
// stops a poll already in flight under the old policy from restoring the
// validators or the next poll time when it records success (CORE-3041).
func (s *Store) SetSubscriptionDownloadPolicy(ctx context.Context, id SubscriptionID, policy SubscriptionPolicy) error {
	if id == "" {
		return errors.New("subscription ID is required")
	}
	switch policy.Policy {
	case DownloadPolicyLatest, DownloadPolicyNewOnly, DownloadPolicyEverything, DownloadPolicyStreamOnly:
	default:
		return ValidationError("download policy is invalid")
	}
	latestN := policy.LatestN
	if latestN <= 0 {
		latestN = DefaultDownloadLatestN
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return err
	}
	result, err := plane.writer.ExecContext(ctx, `
		UPDATE subscription
		SET download_policy = ?, download_latest_n = ?, etag = '', last_modified = '',
		    next_poll_at_ms = CASE WHEN retired_at_ms = 0 THEN 0 ELSE next_poll_at_ms END,
		    refresh_requested_at_ms = max(refresh_requested_at_ms + 1, ?)
		WHERE id = ?
	`, policy.Policy, latestN, s.now().UTC().UnixMilli(), id)
	if err != nil {
		return err
	}
	return requireOneRow(result, ErrSubscriptionNotFound)
}

func requireOneRow(result sql.Result, notFound error) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return notFound
	}
	return nil
}

func unixMilliOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixMilli()
}
