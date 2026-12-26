package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Guest links (CORE-5112). A guest link opens one Media or one Entity to a
// person with no Device and no Profile. The link address, the guest credential
// and the password are kept only as hashes. A guest session row's id is public
// inside signed Stream Tokens and is never a credential.

const (
	// GuestCredentialPrefix marks a guest credential. Every other credential
	// path refuses it by this prefix.
	GuestCredentialPrefix = "bfgl_"
	// GuestSessionIDPrefix marks a guest session id, which appears in Stream
	// Tokens where an auth session id otherwise would.
	GuestSessionIDPrefix = "guest-session-"

	GuestLinkDefaultLifetime = 48 * time.Hour
	GuestLinkMaxLifetime     = 30 * 24 * time.Hour
	GuestLinkMaxViewers      = 5
	GuestPasswordMinLength   = 8
	guestPasswordMaxLength   = 256

	// GuestLinkFinishWindow bounds how long after expiry a guest may finish
	// the Media they were watching.
	GuestLinkFinishWindow = 4 * time.Hour
	// guestFinishIdle is how long a guest may be away after expiry and still
	// count as watching.
	guestFinishIdle = 10 * time.Minute
	// guestViewerLease is how long a viewer's place lasts without activity.
	guestViewerLease = 90 * time.Second
	// guestLeaseRenewAt leaves a place unwritten while it has this long left.
	guestLeaseRenewAt = guestViewerLease - 20*time.Second

	// guestDisplayName stands in for the Device and Profile a guest lacks.
	guestDisplayName = "Guest link"

	guestLinkRetention      = 30 * 24 * time.Hour
	guestLinkMaxSessions    = 50
	guestSessionMinAge      = 10 * time.Minute
	guestLinkMaxActiveLinks = 200
)

var (
	// ErrGuestLinkRefused answers an unknown, expired or stopped link and a
	// wrong password alike.
	ErrGuestLinkRefused = errors.New("guest link or password not accepted")
	// ErrGuestSessionEnded means a guest credential no longer grants access.
	ErrGuestSessionEnded = errors.New("guest link has ended")
	// ErrGuestLinkInUse means every viewer place of the link is taken.
	ErrGuestLinkInUse = errors.New("guest link is in use")
	// ErrGuestMediaRefused means the Media is not the one the guest may play.
	ErrGuestMediaRefused = errors.New("media unavailable")
	// ErrGuestItemGone means the shared item no longer holds the Media.
	ErrGuestItemGone     = errors.New("shared item is gone")
	ErrGuestLinkNotFound = errors.New("guest link not found")
)

// GuestLink is one shared item. It never carries the address or the password.
type GuestLink struct {
	ID         string
	LibraryID  LibraryID
	MediaID    MediaID
	EntityID   EntityID
	Title      string
	CreatedBy  ProfileID
	MaxViewers int
	CreatedAt  time.Time
	ExpiresAt  time.Time
	StoppedAt  time.Time
	LastUsedAt time.Time
	// Watching counts the viewer places in use when the row was read.
	Watching int
}

// Target returns the shared item with the plugin-declared nesting an Entity
// target needs to reach its Media.
func (l GuestLink) Target(parentRelations []string, nests []ContainerNest) ItemTarget {
	return ItemTarget{MediaID: l.MediaID, EntityID: l.EntityID, ParentRelations: parentRelations, ContainerNests: nests}
}

// GuestSession is one opened guest link.
type GuestSession struct {
	ID           SessionID
	Link         GuestLink
	CurrentMedia MediaID
	LastActive   time.Time
}

// Filter admits the link's own Library and nothing restricted.
func (g GuestSession) Filter() LibraryFilter {
	return LibraryFilter{AllowedIDs: []LibraryID{g.Link.LibraryID}, PlaybackGate: true}
}

// Finishing reports whether the link has expired and only the Media in
// progress is left.
func (g GuestSession) Finishing(now time.Time) bool { return !now.Before(g.Link.ExpiresAt) }

// guestMaxConversions leaves room for a cast handover, where the browser and the
// receiver overlap, and keeps one guest from taking every conversion slot.
const guestMaxConversions = 2

// GuestPlaybackProfile is the fixed playback policy guests play under. No row
// backs it.
func GuestPlaybackProfile(id ProfileID) Profile {
	limit := guestMaxConversions
	return Profile{ID: id, Kind: ProfileAdult, TranscodeAllowed: true, MaxConcurrentStreams: &limit}
}

// GuestLinkInput describes a link to create. TokenHash is the hash of the
// address secret, which the caller returns to the admin once.
type GuestLinkInput struct {
	MediaID    MediaID
	EntityID   EntityID
	TokenHash  string
	Password   string
	CreatedBy  ProfileID
	Lifetime   time.Duration
	MaxViewers int
	Filter     LibraryFilter
}

// NewGuestSecret returns 256 random bits under prefix, and their stored hash.
func NewGuestSecret(prefix string) (secret, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	secret = prefix + hex.EncodeToString(raw)
	return secret, GuestSecretHash(secret), nil
}

// GuestSecretHash is the stored form of a link address secret or credential.
// Both hold 256 random bits, so a fast hash is enough.
func GuestSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newGuestID(prefix string) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(raw), nil
}

func newGuestPasswordVerifier(ctx context.Context, password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := deriveCredentialKeyBounded(ctx, password, salt, revealArgon2Time, revealArgon2Memory, revealArgon2Threads, revealArgon2KeyLen)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(salt) + "$" + hex.EncodeToString(key), nil
}

func checkGuestPassword(ctx context.Context, verifier, password string) error {
	saltHex, keyHex, _ := strings.Cut(verifier, "$")
	salt, saltErr := hex.DecodeString(saltHex)
	want, keyErr := hex.DecodeString(keyHex)
	if saltErr != nil || keyErr != nil || len(want) != int(revealArgon2KeyLen) {
		return errors.New("guest link password verifier is malformed")
	}
	got, err := deriveCredentialKeyBounded(ctx, password, salt, revealArgon2Time, revealArgon2Memory, revealArgon2Threads, revealArgon2KeyLen)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrGuestLinkRefused
	}
	return nil
}

// CreateGuestLink stores a link to an item the caller can see. Restricted and
// encrypted Libraries are refused: a guest can neither Reveal nor unseal, and
// the link would keep an encrypted item's title in the plain catalog.
func (s *Store) CreateGuestLink(ctx context.Context, input GuestLinkInput, now time.Time) (GuestLink, error) {
	if length := utf8.RuneCountInString(input.Password); length < GuestPasswordMinLength || len(input.Password) > guestPasswordMaxLength {
		return GuestLink{}, ValidationError("password must have 8 to 256 characters")
	}
	if input.Lifetime == 0 {
		input.Lifetime = GuestLinkDefaultLifetime
	}
	if input.Lifetime < time.Hour || input.Lifetime > GuestLinkMaxLifetime {
		return GuestLink{}, ValidationError("expiry must be between 1 hour and 30 days")
	}
	if input.MaxViewers == 0 {
		input.MaxViewers = 1
	}
	if input.MaxViewers < 1 || input.MaxViewers > GuestLinkMaxViewers {
		return GuestLink{}, ValidationError("viewers must be between 1 and 5")
	}
	if input.TokenHash == "" {
		return GuestLink{}, errors.New("guest link token hash is required")
	}
	if _, _, err := (ItemTarget{MediaID: input.MediaID, EntityID: input.EntityID}).kindAndID(); err != nil {
		return GuestLink{}, err
	}
	link := GuestLink{
		MediaID: input.MediaID, EntityID: input.EntityID, CreatedBy: input.CreatedBy, MaxViewers: input.MaxViewers,
		CreatedAt: millisToTime(timeToMillis(now)), ExpiresAt: millisToTime(timeToMillis(now.Add(input.Lifetime))),
	}
	filter := input.Filter
	filter.Revealed = false
	if input.MediaID != "" {
		media, err := s.Media(ctx, input.MediaID, filter)
		if err != nil {
			return GuestLink{}, err
		}
		if media.Class != MediaClassVideo && media.Class != MediaClassAudio {
			return GuestLink{}, ValidationError("this item cannot be shared with a guest link")
		}
		stored, err := s.guestStoredMedia(ctx, []MediaID{media.ID})
		if err != nil {
			return GuestLink{}, err
		}
		if !stored[media.ID] {
			return GuestLink{}, ValidationError("this item has no file on the server, so it cannot be shared with a guest link")
		}
		link.LibraryID, link.Title = media.LibraryID, media.Title
	} else {
		entity, err := s.Entity(ctx, input.EntityID, filter)
		if err != nil {
			return GuestLink{}, err
		}
		// Only a container is one item with parts. Other Entities, such as a
		// person, would open everything they are linked to.
		if policy, ok := s.EntityKindPolicy(entity.Kind); !ok || !policy.Container {
			return GuestLink{}, ValidationError("this item cannot be shared with a guest link")
		}
		link.LibraryID, link.Title = entity.LibraryID, entity.Title
	}
	encrypted, err := s.LibraryEncrypted(ctx, link.LibraryID)
	if err != nil {
		return GuestLink{}, err
	}
	if encrypted {
		return GuestLink{}, ValidationError("items in an encrypted library cannot be shared with a guest link")
	}
	verifier, err := newGuestPasswordVerifier(ctx, input.Password)
	if err != nil {
		return GuestLink{}, err
	}
	if link.ID, err = newGuestID("guest-link-"); err != nil {
		return GuestLink{}, err
	}
	nowMS := timeToMillis(now)
	err = s.guestWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM guest_link WHERE expires_at_ms < ?`, nowMS-guestLinkRetention.Milliseconds()); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM guest_link WHERE stopped_at_ms IS NULL AND expires_at_ms > ?`, nowMS).Scan(&active); err != nil {
			return err
		}
		if active >= guestLinkMaxActiveLinks {
			return ValidationError("too many active guest links; stop one first")
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO guest_link(id, token_hash, password_verifier, library_id, media_id, entity_id, title,
				created_by_profile_id, max_viewers, created_at_ms, expires_at_ms)
			VALUES (?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?)`,
			link.ID, input.TokenHash, verifier, link.LibraryID, link.MediaID, link.EntityID, link.Title,
			link.CreatedBy, link.MaxViewers, nowMS, timeToMillis(link.ExpiresAt))
		return err
	})
	if err != nil {
		return GuestLink{}, err
	}
	return link, nil
}

func (s *Store) guestWrite(ctx context.Context, fn func(tx *sql.Tx) error) error {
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
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const guestLinkColumns = `k.id, k.library_id, COALESCE(k.media_id, ''), COALESCE(k.entity_id, ''), k.title,
	k.created_by_profile_id, k.max_viewers, k.created_at_ms, k.expires_at_ms,
	COALESCE(k.stopped_at_ms, 0), COALESCE(k.last_used_at_ms, 0),
	(SELECT COUNT(*) FROM guest_session v WHERE v.link_id = k.id AND v.watching_until_ms > ?)`

func scanGuestLink(scan func(...any) error, more ...any) (GuestLink, error) {
	var link GuestLink
	var created, expires, stopped, used int64
	if err := scan(append([]any{&link.ID, &link.LibraryID, &link.MediaID, &link.EntityID, &link.Title,
		&link.CreatedBy, &link.MaxViewers, &created, &expires, &stopped, &used, &link.Watching}, more...)...); err != nil {
		return GuestLink{}, err
	}
	link.CreatedAt, link.ExpiresAt = millisToTime(created), millisToTime(expires)
	link.StoppedAt, link.LastUsedAt = millisToTime(stopped), millisToTime(used)
	return link, nil
}

// guestVisibleLibraries names the Libraries whose link titles filter may see.
func guestVisibleLibraries(ctx context.Context, q rowsQueryer, filter LibraryFilter) (map[LibraryID]bool, error) {
	libraries, err := loadLibraries(ctx, q)
	if err != nil {
		return nil, err
	}
	visible := make(map[LibraryID]bool, len(libraries))
	for _, library := range libraries {
		visible[library.ID] = libraryVisible(library, filter)
	}
	return visible, nil
}

// GuestLinks lists links newest first. A link into a Library outside filter
// keeps its row, so it can still be stopped, but loses its title.
func (s *Store) GuestLinks(ctx context.Context, filter LibraryFilter, now time.Time) ([]GuestLink, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := guestVisibleLibraries(ctx, s.catalogR, filter)
	if err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT `+guestLinkColumns+` FROM guest_link k ORDER BY k.created_at_ms DESC, k.id`, timeToMillis(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []GuestLink{}
	for rows.Next() {
		link, err := scanGuestLink(rows.Scan)
		if err != nil {
			return nil, err
		}
		if !visible[link.LibraryID] {
			link.Title = ""
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

// StopGuestLink ends a link for good and returns its guest sessions, whose
// streams the caller must cut. Stopping twice is not an error.
func (s *Store) StopGuestLink(ctx context.Context, id string, filter LibraryFilter, now time.Time) (GuestLink, []SessionID, error) {
	var link GuestLink
	var sessions []SessionID
	err := s.guestWrite(ctx, func(tx *sql.Tx) error {
		nowMS := timeToMillis(now)
		if _, err := tx.ExecContext(ctx, `UPDATE guest_link SET stopped_at_ms = ? WHERE id = ? AND stopped_at_ms IS NULL`, nowMS, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE guest_session SET watching_until_ms = 0 WHERE link_id = ?`, id); err != nil {
			return err
		}
		var err error
		link, err = scanGuestLink(tx.QueryRowContext(ctx, `SELECT `+guestLinkColumns+` FROM guest_link k WHERE k.id = ?`, nowMS, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGuestLinkNotFound
		}
		if err != nil {
			return err
		}
		visible, err := guestVisibleLibraries(ctx, tx, filter)
		if err != nil {
			return err
		}
		if !visible[link.LibraryID] {
			link.Title = ""
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM guest_session WHERE link_id = ?`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var session SessionID
			if err := rows.Scan(&session); err != nil {
				return err
			}
			sessions = append(sessions, session)
		}
		return rows.Err()
	})
	return link, sessions, err
}

// OpenGuestLink checks the password and records a guest session under
// secretHash. It costs one password derivation whatever the answer. A refusal
// of a live link's password returns that link, for the activity log only.
func (s *Store) OpenGuestLink(ctx context.Context, tokenHash, password, secretHash string, now time.Time) (GuestLink, GuestSession, error) {
	if secretHash == "" {
		return GuestLink{}, GuestSession{}, errors.New("guest credential hash is required")
	}
	if len(password) > guestPasswordMaxLength {
		password = ""
	}
	link, verifier, err := s.openableGuestLink(ctx, tokenHash, now)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkCredentialDecoy(ctx, password); err != nil {
			return GuestLink{}, GuestSession{}, err
		}
		return GuestLink{}, GuestSession{}, ErrGuestLinkRefused
	}
	if err != nil {
		return GuestLink{}, GuestSession{}, err
	}
	if err := checkGuestPassword(ctx, verifier, password); err != nil {
		return link, GuestSession{}, err
	}
	id, err := newGuestID(GuestSessionIDPrefix)
	if err != nil {
		return GuestLink{}, GuestSession{}, err
	}
	generation := make([]byte, 16)
	if _, err := rand.Read(generation); err != nil {
		return GuestLink{}, GuestSession{}, err
	}
	nowMS := timeToMillis(now)
	err = s.guestWrite(ctx, func(tx *sql.Tx) error {
		// The link may have been stopped while the password was checked.
		result, err := tx.ExecContext(ctx, `UPDATE guest_link SET last_used_at_ms = ?
			WHERE id = ? AND stopped_at_ms IS NULL AND expires_at_ms > ?`, nowMS, link.ID, nowMS)
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil || changed != 1 {
			return errors.Join(err, ErrGuestLinkRefused)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO guest_session(id, link_id, secret_hash, stream_generation, created_at_ms)
			VALUES (?, ?, ?, ?, ?)`, id, link.ID, secretHash, generation, nowMS); err != nil {
			return err
		}
		// Drop the longest-idle sessions nobody is watching on. A new one stays a
		// while, so quick opens cannot push out a guest who has yet to press play.
		_, err = tx.ExecContext(ctx, `DELETE FROM guest_session WHERE link_id = ? AND watching_until_ms <= ? AND created_at_ms <= ? AND id NOT IN (
			SELECT id FROM guest_session WHERE link_id = ?
			ORDER BY MAX(last_active_ms, created_at_ms) DESC, id = ? DESC LIMIT ?)`,
			link.ID, nowMS, timeToMillis(now.Add(-guestSessionMinAge)), link.ID, id, guestLinkMaxSessions)
		return err
	})
	if err != nil {
		return link, GuestSession{}, err
	}
	link.LastUsedAt = millisToTime(nowMS)
	return link, GuestSession{ID: SessionID(id), Link: link}, nil
}

// GuestLinkIssued reports whether an address belongs to a stored link, even one
// that has ended. Callers must not disclose the answer.
func (s *Store) GuestLinkIssued(ctx context.Context, tokenHash string) (issued bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	err = s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_link WHERE token_hash = ?)`, tokenHash).Scan(&issued)
	return issued, err
}

func (s *Store) openableGuestLink(ctx context.Context, tokenHash string, now time.Time) (GuestLink, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return GuestLink{}, "", err
	}
	var verifier string
	nowMS := timeToMillis(now)
	link, err := scanGuestLink(s.catalogR.QueryRowContext(ctx, `SELECT `+guestLinkColumns+`, k.password_verifier
		FROM guest_link k JOIN library l ON l.id = k.library_id AND l.is_restricted = 0 AND l.encrypted = 0
		WHERE k.token_hash = ? AND k.stopped_at_ms IS NULL AND k.expires_at_ms > ?`, nowMS, tokenHash, nowMS).Scan, &verifier)
	return link, verifier, err
}

// GuestSessionBySecret resolves a guest credential's hash to its live session.
func (s *Store) GuestSessionBySecret(ctx context.Context, secretHash string, now time.Time) (GuestSession, error) {
	return s.guestSession(ctx, "g.secret_hash", secretHash, now)
}

// GuestSessionByID resolves the session id a verified Stream Token carries.
func (s *Store) GuestSessionByID(ctx context.Context, id SessionID, now time.Time) (GuestSession, error) {
	return s.guestSession(ctx, "g.id", string(id), now)
}

func (s *Store) guestSession(ctx context.Context, column, value string, now time.Time) (GuestSession, error) {
	if value == "" {
		return GuestSession{}, ErrGuestSessionEnded
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return GuestSession{}, err
	}
	var session GuestSession
	var active int64
	var err error
	// #nosec G202 -- column is one of two constants above.
	session.Link, err = scanGuestLink(s.catalogR.QueryRowContext(ctx, `SELECT `+guestLinkColumns+`,
		g.id, COALESCE(g.current_media_id, ''), g.last_active_ms
		FROM guest_session g JOIN guest_link k ON k.id = g.link_id
		JOIN library l ON l.id = k.library_id AND l.is_restricted = 0 AND l.encrypted = 0
		WHERE `+column+` = ? AND k.stopped_at_ms IS NULL`, timeToMillis(now), value).Scan,
		&session.ID, &session.CurrentMedia, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return GuestSession{}, ErrGuestSessionEnded
	}
	if err != nil {
		return GuestSession{}, err
	}
	session.LastActive = millisToTime(active)
	if session.Finishing(now) && !session.mayFinish(now) {
		return GuestSession{}, ErrGuestSessionEnded
	}
	return session, nil
}

// mayFinish reports whether an expired link still lets this guest finish the
// Media they were watching.
func (g GuestSession) mayFinish(now time.Time) bool {
	return g.CurrentMedia != "" && now.Before(g.Link.ExpiresAt.Add(GuestLinkFinishWindow)) &&
		now.Sub(g.LastActive) <= guestFinishIdle
}

// Admits reports whether the guest may play mediaID now, apart from whether
// the item belongs to the link.
func (g GuestSession) Admits(mediaID MediaID, now time.Time) bool {
	return mediaID != "" && (!g.Finishing(now) || g.mayFinish(now) && mediaID == g.CurrentMedia)
}

// ClaimGuestPlace takes or renews the session's viewer place for mediaID,
// which becomes the only Media its streams may serve. The caller must first
// have checked that mediaID belongs to the link.
func (s *Store) ClaimGuestPlace(ctx context.Context, session GuestSession, mediaID MediaID, now time.Time) error {
	return s.takeGuestPlace(ctx, session, mediaID, now, false)
}

// takeGuestPlace claims a place, or with renew keeps one only while mediaID is
// still the Media claimed, so a late request for the previous item cannot take
// the place back from the next.
func (s *Store) takeGuestPlace(ctx context.Context, session GuestSession, mediaID MediaID, now time.Time, renew bool) error {
	if !session.Admits(mediaID, now) {
		return ErrGuestMediaRefused
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	nowMS, untilMS := timeToMillis(now), timeToMillis(now.Add(guestViewerLease))
	// One statement on the single catalog writer, so two guests cannot both
	// take the last place.
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE guest_session SET current_media_id = ?, last_active_ms = ?, watching_until_ms = ?
		WHERE id = ? AND (NOT ? OR current_media_id = ?) AND EXISTS (SELECT 1 FROM guest_link k WHERE k.id = guest_session.link_id
			AND k.stopped_at_ms IS NULL
			AND k.max_viewers > (SELECT COUNT(*) FROM guest_session o
				WHERE o.link_id = k.id AND o.id <> guest_session.id AND o.watching_until_ms > ?))`,
		mediaID, nowMS, untilMS, session.ID, renew, mediaID, nowMS)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 1 {
		return err
	}
	var live bool
	if err := s.catalogW.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_session g
		JOIN guest_link k ON k.id = g.link_id WHERE g.id = ? AND k.stopped_at_ms IS NULL)`, session.ID).Scan(&live); err != nil {
		return err
	}
	if !live {
		return ErrGuestSessionEnded
	}
	return ErrGuestLinkInUse
}

// TouchGuestPlace admits one byte request for mediaID and keeps the viewer's
// place alive. Only the Media last claimed is served.
func (s *Store) TouchGuestPlace(ctx context.Context, id SessionID, mediaID MediaID, now time.Time) (GuestSession, error) {
	session, err := s.GuestSessionByID(ctx, id, now)
	if err != nil {
		return GuestSession{}, err
	}
	if mediaID == "" || mediaID != session.CurrentMedia || !session.Admits(mediaID, now) {
		return GuestSession{}, ErrGuestMediaRefused
	}
	// The shared item, or the part of it that is playing, may be in the trash.
	holds, err := s.GuestTargetHolds(ctx, s.GuestTarget(session.Link), mediaID, session.Filter())
	if err != nil {
		return GuestSession{}, err
	}
	if !holds {
		return GuestSession{}, ErrGuestItemGone
	}
	if idle := now.Sub(session.LastActive); idle >= 0 && idle < guestViewerLease-guestLeaseRenewAt && session.Link.Watching > 0 {
		held, err := s.guestPlaceHeld(ctx, id, now.Add(guestLeaseRenewAt))
		if err != nil || held {
			return session, err
		}
	}
	return session, s.takeGuestPlace(ctx, session, mediaID, now, true)
}

// SetGuestLinkNesting names the relations that lead from a shared Entity to
// the Media of its nested Entities, as the active plugins declare them.
func (s *Store) SetGuestLinkNesting(parentRelations []string, nests []ContainerNest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guestParentRelations, s.guestContainerNests = parentRelations, nests
}

// GuestTarget returns the item a guest link shares.
func (s *Store) GuestTarget(link GuestLink) ItemTarget {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return link.Target(s.guestParentRelations, s.guestContainerNests)
}

func (s *Store) guestPlaceHeld(ctx context.Context, id SessionID, until time.Time) (held bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	err = s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_session WHERE id = ? AND watching_until_ms >= ?)`, id, timeToMillis(until)).Scan(&held)
	return held, err
}

// ReleaseGuestPlace gives up the session's viewer place at once, if mediaID still
// holds it: a late release must not free the place of an item started since.
func (s *Store) ReleaseGuestPlace(ctx context.Context, id SessionID, mediaID MediaID) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `UPDATE guest_session SET watching_until_ms = 0 WHERE id = ? AND current_media_id = ?`, id, mediaID)
	return err
}

// guestStreamGeneration binds Stream Tokens to one live guest session.
func (s *Store) guestStreamGeneration(ctx context.Context, id SessionID, profileID ProfileID, deviceID DeviceID, restricted bool) ([]byte, error) {
	if restricted || string(deviceID) != string(id) || string(profileID) != string(id) {
		return nil, ErrGuestSessionEnded
	}
	var generation []byte
	err := s.catalogR.QueryRowContext(ctx, `SELECT g.stream_generation FROM guest_session g
		JOIN guest_link k ON k.id = g.link_id WHERE g.id = ? AND k.stopped_at_ms IS NULL`, id).Scan(&generation)
	return generation, err
}

// GuestItem is one playable Media of a guest link, in play order. Group names
// the nested Entity that holds it, such as one part of a longer whole.
type GuestItem struct {
	Media Media
	Group string
	// Ordinal is the Media's declared place in its Entity, when HasOrdinal.
	Ordinal    int64
	HasOrdinal bool
}

type guestItemPlace struct {
	entity     EntityID
	order      sql.NullInt64
	title      string
	groupOrder sql.NullInt64
}

// GuestItems lists what a guest link shares right now. Entity links are read
// live, so Media added later is included.
func (s *Store) GuestItems(ctx context.Context, target ItemTarget, filter LibraryFilter) ([]GuestItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if target.MediaID != "" {
		media, err := s.visibleMediaSQL(ctx, target.MediaID, filter)
		if err != nil {
			return nil, err
		}
		stored, err := s.guestStoredMediaLocked(ctx, []MediaID{target.MediaID})
		if err != nil || !stored[target.MediaID] {
			return nil, err
		}
		return []GuestItem{{Media: media}}, nil
	}
	places, ids, err := s.guestPlacesLocked(ctx, target, filter)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	media, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	stored, err := s.guestStoredMediaLocked(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]GuestItem, 0, len(ids))
	for _, id := range ids {
		if item, ok := media[id]; ok && stored[id] {
			place := places[id]
			items = append(items, GuestItem{Media: item, Group: place.title, Ordinal: place.order.Int64, HasOrdinal: place.order.Valid})
		}
	}
	slices.SortStableFunc(items, func(a, b GuestItem) int {
		left, right := places[a.Media.ID], places[b.Media.ID]
		if left.entity != right.entity {
			// Media the shared Entity holds itself comes before its parts.
			if (left.entity == target.EntityID) != (right.entity == target.EntityID) {
				if left.entity == target.EntityID {
					return -1
				}
				return 1
			}
			if c := compareNullOrder(left.groupOrder, right.groupOrder); c != 0 {
				return c
			}
			if c := naturalCompare(left.title, right.title); c != 0 {
				return c
			}
			return strings.Compare(string(left.entity), string(right.entity))
		}
		if c := compareNullOrder(left.order, right.order); c != 0 {
			return c
		}
		if c := naturalCompare(a.Media.Title, b.Media.Title); c != 0 {
			return c
		}
		return strings.Compare(string(a.Media.ID), string(b.Media.ID))
	})
	return items, nil
}

// compareNullOrder sorts a missing order last.
func compareNullOrder(a, b sql.NullInt64) int {
	switch {
	case a.Valid != b.Valid:
		if a.Valid {
			return -1
		}
		return 1
	case a.Int64 < b.Int64:
		return -1
	case a.Int64 > b.Int64:
		return 1
	}
	return 0
}

// guestPlacesLocked picks one place in the tree for each Media: an ordered
// place over an unordered one, then a nested Entity over the shared one.
func (s *Store) guestPlacesLocked(ctx context.Context, target ItemTarget, filter LibraryFilter) (map[MediaID]guestItemPlace, []MediaID, error) {
	reader, tree, args, err := s.entityTreeQueryLocked(ctx, target.EntityID, target.ParentRelations, target.ContainerNests, filter)
	if err != nil || reader == nil {
		return nil, nil, err
	}
	places := map[MediaID]guestItemPlace{}
	var ids []MediaID
	if err := func() error {
		rows, err := reader.QueryContext(ctx, tree.links(), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id MediaID
			var place guestItemPlace
			if err := rows.Scan(&id, &place.entity, &place.order); err != nil {
				return err
			}
			held, ok := places[id]
			if !ok {
				ids = append(ids, id)
			}
			better := place.order.Valid && !held.order.Valid ||
				place.order.Valid == held.order.Valid && held.entity == target.EntityID && place.entity != target.EntityID
			if !ok || better {
				places[id] = place
			}
		}
		return rows.Err()
	}(); err != nil {
		return nil, nil, err
	}
	groups := map[EntityID]guestItemPlace{}
	for id, place := range places {
		if place.entity == target.EntityID {
			continue
		}
		group, ok := groups[place.entity]
		if !ok {
			err := reader.QueryRowContext(ctx, `SELECT e.title, (SELECT MIN(r.sort_order) FROM entity_relation r
				WHERE r.from_entity_id = e.id AND r.to_entity_id = ?) FROM entity e WHERE e.id = ?`,
				target.EntityID, place.entity).Scan(&group.title, &group.groupOrder)
			if err != nil {
				return nil, nil, err
			}
			groups[place.entity] = group
		}
		place.title, place.groupOrder = group.title, group.groupOrder
		places[id] = place
	}
	return places, ids, nil
}

// GuestTargetHolds reports whether mediaID is part of target right now.
func (s *Store) GuestTargetHolds(ctx context.Context, target ItemTarget, mediaID MediaID, filter LibraryFilter) (bool, error) {
	if target.MediaID != "" && target.MediaID != mediaID {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	if target.MediaID != "" {
		if _, err := s.visibleMediaSQL(ctx, mediaID, filter); err != nil {
			return false, err
		}
	} else {
		// This runs on every byte request, so it asks about the one Media.
		reader, tree, args, err := s.entityTreeQueryLocked(ctx, target.EntityID, target.ParentRelations, target.ContainerNests, filter)
		if err != nil || reader == nil {
			return false, err
		}
		var holds bool
		if err := reader.QueryRowContext(ctx, tree.holds(), append(args, mediaID)...).Scan(&holds); err != nil || !holds {
			return false, err
		}
	}
	stored, err := s.guestStoredMediaLocked(ctx, []MediaID{mediaID})
	return stored[mediaID], err
}

// guestStoredMedia reports which of ids have a file of their own on the server.
// Anything else, such as a live source or an entry never downloaded, plays
// through the server's connection to its origin, which guests may not use.
func (s *Store) guestStoredMedia(ctx context.Context, ids []MediaID) (map[MediaID]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.guestStoredMediaLocked(ctx, ids)
}

func (s *Store) guestStoredMediaLocked(ctx context.Context, ids []MediaID) (map[MediaID]bool, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT DISTINCT media_id FROM media_file
		WHERE media_id IN (SELECT value FROM json_each(?)) AND missing_at_ms IS NULL
			AND content_fingerprint NOT LIKE 'provisional:%'`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := make(map[MediaID]bool, len(ids))
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		stored[id] = true
	}
	return stored, rows.Err()
}

// GuestLinkAdmits reports whether an address names a link that still serves
// anyone: it can be opened, or a guest is finishing what they were watching.
// Callers must not disclose the answer to a request it refuses.
func (s *Store) GuestLinkAdmits(ctx context.Context, tokenHash string, now time.Time) (admits bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	nowMS := timeToMillis(now)
	err = s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_link k
		JOIN library l ON l.id = k.library_id AND l.is_restricted = 0 AND l.encrypted = 0
		WHERE k.token_hash = ? AND k.stopped_at_ms IS NULL AND (k.expires_at_ms > ? OR k.expires_at_ms > ? AND EXISTS (
			SELECT 1 FROM guest_session g WHERE g.link_id = k.id AND g.current_media_id IS NOT NULL AND g.last_active_ms >= ?)))`,
		tokenHash, nowMS, nowMS-GuestLinkFinishWindow.Milliseconds(), nowMS-guestFinishIdle.Milliseconds()).Scan(&admits)
	return admits, err
}

// GuestCredentialIssued reports whether this server issued a guest credential,
// even one whose link has since ended. It grants nothing.
func (s *Store) GuestCredentialIssued(ctx context.Context, secretHash string) (issued bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	err = s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM guest_session WHERE secret_hash = ?)`, secretHash).Scan(&issued)
	return issued, err
}
