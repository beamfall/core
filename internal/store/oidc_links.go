package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

const oidcSubjectLinkPrefix = "oidc.subject."

var (
	// ErrOIDCSubjectNotFound means no Profile is linked to the verified OIDC subject key.
	ErrOIDCSubjectNotFound = errors.New("oidc subject link not found")
	// ErrOIDCSubjectAlreadyLinked means the OIDC subject key is already linked to a different Profile.
	ErrOIDCSubjectAlreadyLinked = errors.New("oidc subject is already linked to another profile")
)

func validateOIDCSubjectKey(subjectKey string) (string, error) {
	trimmed := strings.TrimSpace(subjectKey)
	if len(trimmed) < 16 || len(trimmed) > 128 {
		return "", ValidationError("invalid OIDC subject key")
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != ':' && c != '_' && c != '-' {
			return "", ValidationError("invalid OIDC subject key")
		}
	}
	return trimmed, nil
}

func validateOIDCProfileTx(ctx context.Context, q sqlReader, profileID ProfileID) (Profile, error) {
	if strings.TrimSpace(string(profileID)) == "" {
		return Profile{}, ValidationError("profile ID is required")
	}
	profile, err := readProfile(ctx, q, profileID)
	if err != nil {
		return Profile{}, err
	}
	if profile.Disabled {
		return Profile{}, ErrProfileDisabled
	}
	return profile, nil
}

// LinkOIDCSubject binds a canonical OIDC subjectKey (from oidc.SubjectKey) to profileID.
// Linking an already-linked subject to the same profile is idempotent; linking it to a
// different profile returns ErrOIDCSubjectAlreadyLinked.
func (s *Store) LinkOIDCSubject(ctx context.Context, subjectKey string, profileID ProfileID) error {
	key, err := validateOIDCSubjectKey(subjectKey)
	if err != nil {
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

	if _, err := validateOIDCProfileTx(ctx, tx, profileID); err != nil {
		return err
	}

	rowKey := oidcSubjectLinkPrefix + key
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, rowKey).Scan(&existing)
	switch {
	case err == nil:
		if existing == string(profileID) {
			return nil
		}
		return ErrOIDCSubjectAlreadyLinked
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO server_config (key, value) VALUES (?, ?)`, rowKey, string(profileID)); err != nil {
		return err
	}
	return tx.Commit()
}

// UnlinkOIDCSubject removes an OIDC subject binding and reports whether a row was removed.
func (s *Store) UnlinkOIDCSubject(ctx context.Context, subjectKey string) (bool, error) {
	key, err := validateOIDCSubjectKey(subjectKey)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}

	res, err := s.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, oidcSubjectLinkPrefix+key)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// LookupOIDCSubjectProfile resolves an OIDC subject key to its enabled Profile.
func (s *Store) LookupOIDCSubjectProfile(ctx context.Context, subjectKey string) (Profile, error) {
	key, err := validateOIDCSubjectKey(subjectKey)
	if err != nil {
		return Profile{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, err
	}

	var rawProfileID string
	err = s.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, oidcSubjectLinkPrefix+key).Scan(&rawProfileID)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrOIDCSubjectNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	profile, err := readProfile(ctx, s.catalogR, ProfileID(rawProfileID))
	if err != nil {
		var validationErr ValidationError
		if errors.As(err, &validationErr) {
			return Profile{}, ErrOIDCSubjectNotFound
		}
		return Profile{}, err
	}
	if profile.Disabled {
		return Profile{}, ErrProfileDisabled
	}
	return profile, nil
}

// OIDCSubjectsForProfile returns all OIDC subject keys linked to profileID in sorted order.
func (s *Store) OIDCSubjectsForProfile(ctx context.Context, profileID ProfileID) ([]string, error) {
	if strings.TrimSpace(string(profileID)) == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}

	rows, err := s.catalogR.QueryContext(ctx, `SELECT key FROM server_config WHERE key LIKE ? AND value = ?`, oidcSubjectLinkPrefix+"%", string(profileID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subjects []string
	for rows.Next() {
		var rowKey string
		if err := rows.Scan(&rowKey); err != nil {
			return nil, err
		}
		if trimmed, ok := strings.CutPrefix(rowKey, oidcSubjectLinkPrefix); ok {
			subjects = append(subjects, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(subjects)
	return subjects, nil
}

// EnrollOIDCSignInDevice atomically resolves a linked OIDC subject to an enabled
// Profile and enrolls a new device+session on it with the owner-matched device role
// and zero AdminUntil (requiring explicit password promotion for Admin Sessions).
func (s *Store) EnrollOIDCSignInDevice(ctx context.Context, subjectKey string, device Device, sessionID SessionID, now time.Time) (Profile, Session, error) {
	key, err := validateOIDCSubjectKey(subjectKey)
	if err != nil {
		return Profile{}, Session{}, err
	}
	if strings.TrimSpace(string(sessionID)) == "" {
		return Profile{}, Session{}, ValidationError("session ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Profile{}, Session{}, err
	}

	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, Session{}, err
	}
	defer tx.Rollback()

	var rawProfileID string
	err = tx.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, oidcSubjectLinkPrefix+key).Scan(&rawProfileID)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, Session{}, ErrOIDCSubjectNotFound
	}
	if err != nil {
		return Profile{}, Session{}, err
	}

	profile, err := readProfile(ctx, tx, ProfileID(rawProfileID))
	if err != nil {
		var validationErr ValidationError
		if errors.As(err, &validationErr) {
			return Profile{}, Session{}, ErrOIDCSubjectNotFound
		}
		return Profile{}, Session{}, err
	}
	if profile.Disabled {
		return Profile{}, Session{}, ErrProfileDisabled
	}

	if profile.IsOwner && profile.Kind == ProfileAdult {
		device.Role = DeviceRoleManager
	} else {
		device.Role = DeviceRoleViewer
	}

	cfg, err := sessionConfigTx(ctx, tx)
	if err != nil {
		return Profile{}, Session{}, err
	}
	normDevice, normSession, err := normalizeEnrollment(device, Session{
		ID:        sessionID,
		DeviceID:  device.ID,
		ProfileID: profile.ID,
		ExpiresAt: cfg.SessionExpiry(now),
	})
	if err != nil {
		return Profile{}, Session{}, err
	}
	if err := insertDeviceSessionTx(ctx, tx, normDevice, normSession); err != nil {
		return Profile{}, Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, Session{}, err
	}
	return profile, normSession, nil
}
