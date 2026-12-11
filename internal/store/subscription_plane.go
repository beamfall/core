package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
)

// subscriptionPlaneLocked finds the plane holding Subscription id (CORE-3811):
// catalog.db for a plaintext Library, or an unsealed Encrypted Library's
// protected DB. A Subscription of a Sealed Library, or one an Encrypted
// Library left in catalog.db before its plane owned it, reads as
// ErrSubscriptionNotFound, so no read or write of it reaches catalog.db.
func (s *Store) subscriptionPlaneLocked(ctx context.Context, id SubscriptionID) (catalogPlane, error) {
	return s.expressionPlaneLocked(ctx, "subscription", string(id), ErrSubscriptionNotFound)
}

// subscriptionLibraryPlaneLocked admits a new Subscription into an existing
// Library and returns the plane that will hold it. A Sealed Encrypted Library
// refuses with ErrEncryptedLibraryDBDisabled.
func (s *Store) subscriptionLibraryPlaneLocked(ctx context.Context, libraryID LibraryID) (catalogPlane, error) {
	var one int
	err := s.catalogR.QueryRowContext(ctx, `SELECT 1 FROM library WHERE id = ?`, libraryID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, ValidationError("library not found")
	}
	if err != nil {
		return catalogPlane{}, err
	}
	return s.catalogPlaneForLibraryLocked(ctx, libraryID)
}

// encryptedSubscriptionDir is the store-managed folder that holds an
// Encrypted Library Subscription's downloads, as ciphertext only. It is
// named by the Subscription's opaque stage owner, never its feed.
func (s *Store) encryptedSubscriptionDir(libraryID LibraryID, id SubscriptionID) string {
	return filepath.Join(s.dataDir, "subscriptions", safeLibraryPathComponent(libraryID), SubscriptionStageOwner(id))
}

// subscriptionOnPlaneLocked reads Subscription id from the plane that holds it.
func (s *Store) subscriptionOnPlaneLocked(ctx context.Context, id SubscriptionID) (Subscription, catalogPlane, error) {
	plane, err := s.subscriptionPlaneLocked(ctx, id)
	if err != nil {
		return Subscription{}, catalogPlane{}, err
	}
	subscription, err := scanSubscription(plane.reader.QueryRowContext(ctx, subscriptionColumns+` WHERE id = ?`, id))
	subscription.Encrypted = plane.encrypted
	return subscription, plane, err
}

// queryPlaneSubscriptions reads Subscriptions from one plane. The catalog.db
// plane hides rows an Encrypted Library left there (planeFilterSQL); where is
// the caller's condition, joined to that filter.
func (s *Store) queryPlaneSubscriptions(ctx context.Context, plane catalogPlane, where, order string, args ...any) ([]Subscription, error) {
	// #nosec G202 -- where and order are closed literals from the callers.
	query := subscriptionColumns + ` WHERE (` + where + `) AND ` + plane.planeFilterSQL() + ` ORDER BY ` + order
	rows, err := plane.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subscriptions := []Subscription{}
	for rows.Next() {
		subscription, err := scanSubscriptionRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		subscription.Encrypted = plane.encrypted
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, rows.Err()
}

// subscriptionByFeedLocked reads the Library's Subscription to feedURL.
func (s *Store) subscriptionByFeedLocked(ctx context.Context, plane catalogPlane, libraryID LibraryID, feedURL string) (Subscription, error) {
	subscription, err := scanSubscription(plane.reader.QueryRowContext(ctx, subscriptionColumns+` WHERE library_id = ? AND feed_url = ?`, libraryID, feedURL))
	subscription.Encrypted = plane.encrypted
	return subscription, err
}

// assignNewSubscriptionLocked gives a new Subscription its ID and Root. A
// plaintext Library defaults Root to its first persisted root. An Encrypted
// Library always uses the store-managed ciphertext folder: a Library folder
// would hold the enclosure in plaintext.
func (s *Store) assignNewSubscriptionLocked(ctx context.Context, plane catalogPlane, subscription *Subscription) error {
	id, err := randomSubscriptionID()
	if err != nil {
		return err
	}
	subscription.ID = id
	subscription.Encrypted = plane.encrypted
	if plane.encrypted {
		subscription.Root = s.encryptedSubscriptionDir(subscription.LibraryID, id)
		return nil
	}
	if subscription.Root != "" {
		return nil
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, subscription.LibraryID)
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		return ValidationError("subscription root folder is required because the library has no persisted roots")
	}
	subscription.Root = roots[0]
	return nil
}
