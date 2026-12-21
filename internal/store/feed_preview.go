package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// previewStreamPrefix opens every feed-preview stream key. A key has no NUL
// byte, so the proxy-tee never mistakes its prefix for a Subscription ID and
// registers it without a Subscription (CORE-3672).
const previewStreamPrefix = "preview:"

// isPreviewKey reports whether a provisional registration key is a feed preview.
// Such a Media is registered as an Extra, which every browse, search, Home and
// resume funnel already excludes, and stays addressable by ID for playback.
func isPreviewKey(key string) bool { return strings.HasPrefix(key, previewStreamPrefix) }

// PreviewMediaTTL is how long an unfollowed preview Media is kept before the
// maintenance sweep moves it to the recoverable trash.
const PreviewMediaTTL = 24 * time.Hour

// TrashExpiredPreviewMedia moves preview Media last registered before cutoff to
// the recoverable trash, where the ordinary trash purge removes them. It
// returns the number moved.
func (s *Store) TrashExpiredPreviewMedia(ctx context.Context, cutoff, now time.Time) (int, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	// Queue writes reserve this same catalog writer before changing events.
	tx, release, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return 0, err
	}
	defer release()
	queued, err := s.queuedProvisional(ctx)
	if err != nil {
		return 0, err
	}
	if s.queuePreviews != nil {
		if err := s.queuePreviews.PrunePreviews(queued); err != nil {
			return 0, err
		}
	}
	ids, err := json.Marshal(slices.AppendSeq([]MediaID{}, maps.Keys(queued)))
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE media SET trashed_at_ms = ?
		WHERE trashed_at_ms IS NULL AND extra = 1
		  AND id IN (SELECT media_id FROM media_external_id WHERE scheme = ? AND value LIKE 'preview:%')
		  AND id NOT IN (SELECT value FROM json_each(?))
		  AND NOT EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = media.id AND f.last_seen_at_ms >= ?)
	`, timeToMillis(now.UTC()), ProvisionalExternalIDScheme, string(ids), timeToMillis(cutoff.UTC()))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(n), tx.Commit()
}

// TrashPreviewMedia moves one unused preview Media to the recoverable trash.
// A row that is not a preview (or is already trashed) is left alone.
func (s *Store) TrashPreviewMedia(ctx context.Context, id MediaID, now time.Time) error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queued bool
	if err := s.eventsR.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM play_queue WHERE media_id=?)", id).Scan(&queued); err != nil {
		return err
	}
	if queued {
		return nil
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE media SET trashed_at_ms = ?
		WHERE id = ? AND trashed_at_ms IS NULL AND extra = 1
		  AND id IN (SELECT media_id FROM media_external_id WHERE scheme = ? AND value LIKE 'preview:%')
	`, timeToMillis(now.UTC()), id, ProvisionalExternalIDScheme)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func previewFeedHash(feedURL string) string {
	sum := sha256.Sum256([]byte("feed\x00" + feedURL))
	return hex.EncodeToString(sum[:])[:16]
}

func previewGUIDHash(guid string) string {
	sum := sha256.Sum256([]byte("guid\x00" + guid))
	return hex.EncodeToString(sum[:])[:20]
}

// PreviewEntryID is the opaque id a client names a previewed feed entry by:
// a hash of the entry GUID, so the GUID itself never reaches the wire.
func PreviewEntryID(guid string) string { return previewGUIDHash(guid) }

// PreviewStreamKey is the proxy-tee registration GUID of an entry played from
// a feed preview before the feed is followed. It carries only hashes, so no
// feed URL (a secret-adjacent value) reaches the catalog.
func PreviewStreamKey(feedURL, guid string) string {
	return previewStreamPrefix + previewFeedHash(feedURL) + ":" + previewGUIDHash(guid)
}

// PreviewMediaID is the file-less Media a preview play of guid creates.
func PreviewMediaID(libraryID LibraryID, feedURL, guid string) MediaID {
	return ProvisionalMediaID(libraryID, PreviewStreamKey(feedURL, guid))
}

// adoptPreviewProgressLocked carries the listening progress a Profile made on
// previewed entries onto the Subscription's Media once the feed is followed.
// The caller holds s.mu for reading. A failure is logged by the caller's
// context only: the follow itself must not fail on it.
func (s *Store) adoptPreviewProgressLocked(ctx context.Context, subscription Subscription, created []SubscriptionEntry) error {
	if len(created) == 0 {
		return nil
	}
	prefix := previewStreamPrefix + previewFeedHash(subscription.FeedURL) + ":"
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT e.media_id, e.value FROM media_external_id e
		JOIN media m ON m.id = e.media_id
		WHERE e.scheme = ? AND e.value LIKE ? ESCAPE '\' AND m.library_id = ?
	`, ProvisionalExternalIDScheme, strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)+"%", subscription.LibraryID)
	if err != nil {
		return err
	}
	previews := map[string]MediaID{}
	for rows.Next() {
		var mediaID MediaID
		var value string
		if err := rows.Scan(&mediaID, &value); err != nil {
			_ = rows.Close()
			return err
		}
		previews[strings.TrimPrefix(value, prefix)] = mediaID
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(previews) == 0 {
		return nil
	}
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range created {
		from, ok := previews[previewGUIDHash(entry.GUID)]
		if !ok || from == entry.MediaID {
			continue
		}
		events, err := versionMergeProgressEventsTx(ctx, tx, from, entry.MediaID, false)
		if err != nil {
			return err
		}
		for _, event := range events {
			if err := recordVersionMergeProgressTx(ctx, tx, event); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
