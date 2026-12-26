package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log/slog"
	"time"
)

// DeviceSessionProtocol is the offline-ownership protocol level of sessions
// this binary issues (CORE-3618, C4). Levels are cumulative: 1 is the issue
// route and fixed sessions; 2 adds the history token, the reportPlayback
// eventID ledger and offlineOwner (CORE-3619); 3 adds the owner's pack
// generation, createOfflinePack's clientKey and expectedPackGeneration, and
// typed revoke answers (CORE-3620). Each level ships with a schema migration,
// so an older binary, which refuses the newer schema, never serves a session
// of a level it lacks.
const DeviceSessionProtocol = 3

// ErrDevicePlayerBound means a player-bound Device asked to enter another
// Profile; it only ever holds sessions for its bound Player Profile.
var ErrDevicePlayerBound = errors.New("bound player device cannot switch profiles")

// ErrDeviceSecretInvalid means the issue route's Device ID and secret do not
// name a Device: no such Device, no secret on it, or a different secret.
var ErrDeviceSecretInvalid = errors.New("invalid device credential")

// ErrProfileEntryThrottled means the target Profile's entry PIN lane for this
// Device is locked by earlier failures.
var ErrProfileEntryThrottled = errors.New("profile entry attempts throttled")

// IssueDeviceSessionRequest is one call of the device session issue route
// (CORE-3618, C2).
type IssueDeviceSessionRequest struct {
	DeviceID DeviceID
	// DeviceSecret is checked in the issue transaction, so a secret rotated
	// or revoked concurrently can never issue.
	DeviceSecret string
	NewID        SessionID
	ExpiresAt    time.Time
	// AttemptAt is the time recorded on the entry PIN lane.
	AttemptAt time.Time
	// Replaces, when set, must be the Device's current session ID.
	Replaces SessionID
	// EnterProfileID, when set, is the target Profile; it requires Replaces.
	// EnterPIN is that Profile's entry PIN, checked by the switchProfile rule.
	EnterProfileID ProfileID
	EnterPIN       string
}

// IssuedDeviceSession is the fixed session the issue route created.
type IssuedDeviceSession struct {
	Session    Session
	OwnerID    ProfileOwnerID
	DeviceRole DeviceRole
	// Replaced lists the Device's sessions the issue deleted, so the caller
	// can end their transcodes.
	Replaced []SessionID
}

// IssueDeviceSession replaces the Device's sessions with one new fixed session
// in one catalog transaction (CORE-3618, C2). The Device secret is checked in
// that transaction (ErrDeviceSecretInvalid), then revocation, then that the
// Device has a session (ErrNoDeviceSession). When Replaces is set and is not
// the Device's current session it answers ErrSessionReplaced before any PIN
// lane check. With EnterProfileID the target is that Profile, admitted by the
// switchProfile entry rule (a Player Profile or a missing one is "profile not
// found"; an adult target reserves a failure on its per-Device and global
// entry PIN lanes first, answering ErrProfileEntryThrottled when either is
// locked, and one with an entry PIN needs it, answering
// ErrProfileEntryPINMismatch otherwise);
// without it the target is the current session's Profile. A player-bound
// Device always targets its bound Player Profile. The new session has a new
// ID, no Reveal and no admin window; an earlier session is never handed back.
// The source-address secret throttle is the caller's.
func (s *Store) IssueDeviceSession(ctx context.Context, req IssueDeviceSessionRequest) (IssuedDeviceSession, error) {
	if req.DeviceID == "" || req.NewID == "" {
		return IssuedDeviceSession{}, ValidationError("session identity is required")
	}
	if req.ExpiresAt.IsZero() {
		return IssuedDeviceSession{}, ValidationError("session expiry is required")
	}
	if req.EnterProfileID != "" && req.Replaces == "" {
		return IssuedDeviceSession{}, ValidationError("enter requires replaces")
	}
	if req.EnterProfileID != "" && req.AttemptAt.IsZero() {
		return IssuedDeviceSession{}, ValidationError("enter requires an attempt time")
	}
	s.sessionBindMu.Lock()
	defer s.sessionBindMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return IssuedDeviceSession{}, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return IssuedDeviceSession{}, err
	}
	defer tx.Rollback()

	var (
		revoked              int
		boundPlayerProfileID string
		secretHash           string
		role                 DeviceRole
	)
	err = tx.QueryRowContext(ctx, `SELECT revoked, COALESCE(player_profile_id, ''), COALESCE(secret_hash, ''), role FROM device WHERE id = ?`, req.DeviceID).Scan(&revoked, &boundPlayerProfileID, &secretHash, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return IssuedDeviceSession{}, ErrDeviceSecretInvalid
	}
	if err != nil {
		return IssuedDeviceSession{}, err
	}
	if secretHash == "" || req.DeviceSecret == "" ||
		subtle.ConstantTimeCompare([]byte(secretHash), []byte(HashDeviceSecret(req.DeviceSecret))) != 1 {
		return IssuedDeviceSession{}, ErrDeviceSecretInvalid
	}
	if revoked != 0 {
		return IssuedDeviceSession{}, ErrDeviceRevoked
	}
	if err := s.checkSessionExpiryTx(ctx, tx, req.DeviceID); err != nil {
		return IssuedDeviceSession{}, err
	}
	rows, err := deviceEnrolledSessions(ctx, tx, req.DeviceID)
	if err != nil {
		return IssuedDeviceSession{}, err
	}
	// A Device with no session enrols again, bound or not.
	if len(rows) == 0 {
		return IssuedDeviceSession{}, ErrNoDeviceSession
	}
	bound := boundPlayerProfileID != ""
	// The replaces comparison runs before the PIN check, so a request that
	// lost a race to another issue counts no PIN attempt.
	if req.Replaces != "" && rows[0].ID != req.Replaces {
		return IssuedDeviceSession{}, ErrSessionReplaced
	}

	var target ProfileID
	switch {
	case bound:
		if req.EnterProfileID != "" && req.EnterProfileID != ProfileID(boundPlayerProfileID) {
			return IssuedDeviceSession{}, ErrDevicePlayerBound
		}
		target = ProfileID(boundPlayerProfileID)
	case req.EnterProfileID != "":
		target = req.EnterProfileID
	default:
		target = rows[0].ProfileID
	}
	entered := req.EnterProfileID != "" && !bound
	admitted, err := readIssueTargetTx(ctx, tx, target, entered)
	if err != nil {
		return IssuedDeviceSession{}, err
	}
	// The PIN lanes are reserved under sessionBindMu, after every guard and
	// before the PIN check, so parallel issues cannot all pass a lane that
	// has one attempt left, and a request refused earlier counts nothing.
	// The reservation is a failure until the success row below.
	var pinLanes []string
	if entered && admitted.kind == ProfileAdult {
		pinLanes = ProfileEntryAttemptKeys(target, req.DeviceID)
		_, locked, err := s.reserveAuthAttemptLocked(ctx, ProfileEntryAttemptAction, pinLanes, req.AttemptAt.UTC(), ProfileEntryBackoff)
		if err != nil {
			return IssuedDeviceSession{}, err
		}
		if !locked.IsZero() {
			return IssuedDeviceSession{}, ErrProfileEntryThrottled
		}
		if admitted.verifier != "" {
			if err := s.checkProfileEntryPIN(ctx, target, req.DeviceID, admitted.verifier, req.EnterPIN); err != nil {
				if errors.Is(err, ErrCredentialKDFBusy) || errors.Is(err, ErrProfileEntryThrottled) {
					return IssuedDeviceSession{}, err
				}
				return IssuedDeviceSession{}, ErrProfileEntryPINMismatch
			}
		}
	}

	var replaced []SessionID
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, `DELETE FROM auth_session WHERE id = ?`, row.ID); err != nil {
			return IssuedDeviceSession{}, err
		}
		replaced = append(replaced, row.ID)
	}
	session := Session{
		ID:           req.NewID,
		DeviceID:     req.DeviceID,
		ProfileID:    target,
		ExpiresAt:    req.ExpiresAt,
		Kind:         SessionKindEnrolled,
		ProfileFixed: true,
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO auth_session(id, device_id, profile_id, revealed, expires_at_ms, kind, profile_fixed) VALUES (?, ?, ?, 0, ?, ?, 1)",
		session.ID, session.DeviceID, session.ProfileID, nullableMillis(session.ExpiresAt), SessionKindEnrolled,
	); err != nil {
		return IssuedDeviceSession{}, err
	}
	if err := tx.Commit(); err != nil {
		return IssuedDeviceSession{}, err
	}
	if len(pinLanes) > 0 && admitted.verifier != "" {
		s.storePINGrid(ctx, target, admitted.verifier, req.EnterPIN)
	}
	for _, pinLane := range pinLanes {
		if err := s.insertAuthAttempt(ctx, AuthAttempt{OccurredAt: req.AttemptAt.UTC(), Action: ProfileEntryAttemptAction, Key: pinLane, Success: true}); err != nil {
			slog.Error("profile entry success attempt append failed", "profile", string(target), "error", err)
		}
	}
	// The replaced sessions have ended: drop their stream tokens, playback
	// grants and party screens as session termination does (best-effort).
	s.cleanupEndedSessionRows(ctx, replaced)
	return IssuedDeviceSession{Session: session, OwnerID: admitted.ownerID, DeviceRole: role, Replaced: replaced}, nil
}

// issueTarget is the issue target's row: its owner ID, kind and entry PIN
// verifier (empty when it has none).
type issueTarget struct {
	ownerID  ProfileOwnerID
	kind     ProfileKind
	verifier string
}

// readIssueTargetTx checks that the issue target exists and may hold a
// session. An entered target follows the switchProfile rule: a Player Profile
// is not found.
func readIssueTargetTx(ctx context.Context, tx *sql.Tx, target ProfileID, entered bool) (issueTarget, error) {
	var (
		out      issueTarget
		disabled int
		verifier sql.NullString
	)
	err := tx.QueryRowContext(ctx, `
		SELECT p.owner_id, p.kind, p.disabled, c.value
		FROM profile p
		LEFT JOIN server_config c ON c.key = ?
		WHERE p.id = ?
	`, profileEntryPINConfigKey(target), target).Scan(&out.ownerID, &out.kind, &disabled, &verifier)
	if errors.Is(err, sql.ErrNoRows) {
		return issueTarget{}, ValidationError("profile not found")
	}
	if err != nil {
		return issueTarget{}, err
	}
	if entered && out.kind == ProfilePlayer {
		return issueTarget{}, ValidationError("profile not found")
	}
	if disabled != 0 {
		return issueTarget{}, ErrProfileDisabled
	}
	if out.ownerID == "" {
		return issueTarget{}, errors.New("profile has no owner ID")
	}
	out.verifier = verifier.String
	return out, nil
}
