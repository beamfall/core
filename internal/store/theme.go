package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/beamfall/core/internal/theme"
)

// Theme limits (ADR-0231 D6). A document is a handful of seeds, at most 36
// colour overrides and seven knobs, well under 2 KiB, so the byte cap only
// stops abuse; the count cap bounds one Profile's share of the catalog.
const (
	MaxThemeDocumentBytes = 8192
	MaxThemesPerProfile   = 50
)

// ThemeSelectedPrefKey is the client preference naming the Profile's active
// custom theme (ADR-0231 D6: the profile_client_prefs surface carries the
// selection). Its value is a theme ID the Profile owns; deleting that theme
// clears it. The 1.0 preset and accent keys (theme.preset, theme.accent) stay
// client-owned and unvalidated.
const ThemeSelectedPrefKey = "theme.selected"

// Theme is one stored custom theme document, kept as authored (compacted).
type Theme struct {
	ID        string
	ProfileID ProfileID
	Document  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ServerTheme is the owner's server default theme. A zero UpdatedAt and an
// empty Document mean none is set.
type ServerTheme struct {
	Document  string
	UpdatedAt time.Time
}

// prepareThemeDocument checks a document against the resolver's schema and
// the size limit and returns its compacted form. Contrast is not checked
// here: a document that fails contrast is stored as authored and repaired at
// resolution (D6).
func prepareThemeDocument(document string) (string, error) {
	if document == "" {
		return "", ValidationError("theme document is required")
	}
	if len(document) > 8*MaxThemeDocumentBytes {
		return "", ValidationError("theme document is too large")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(document)); err != nil {
		return "", ValidationError("theme document is not valid JSON")
	}
	if compact.Len() > MaxThemeDocumentBytes {
		return "", ValidationError("theme document is too large")
	}
	decoded, err := theme.Decode(compact.Bytes())
	if err != nil {
		return "", ValidationError("theme document is not valid JSON")
	}
	if err := theme.Validate(decoded); err != nil {
		var rej *theme.Rejection
		if errors.As(err, &rej) {
			return "", ValidationError("invalid theme: " + rej.Code + " at " + themePath(rej.Path))
		}
		return "", err
	}
	return compact.String(), nil
}

func themePath(path string) string {
	if path == "" {
		return "/"
	}
	return path
}

func newThemeID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "theme-" + hex.EncodeToString(raw[:]), nil
}

// SaveTheme creates a theme for the Profile when id is empty, or replaces
// the document of the Profile's theme id. Another Profile's theme reads as
// unknown.
func (s *Store) SaveTheme(ctx context.Context, profileID ProfileID, id, document string, now time.Time) (Theme, error) {
	if profileID == "" {
		return Theme{}, ValidationError("profile ID is required")
	}
	document, err := prepareThemeDocument(document)
	if err != nil {
		return Theme{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Theme{}, err
	}
	if exists, err := s.profileExistsSQL(ctx, profileID); err != nil {
		return Theme{}, err
	} else if !exists {
		return Theme{}, ValidationError("unknown profile")
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return Theme{}, err
	}
	defer func() { _ = tx.Rollback() }()
	nowMS := now.UTC().UnixMilli()
	out := Theme{ID: id, ProfileID: profileID, Document: document, UpdatedAt: time.UnixMilli(nowMS).UTC()}
	if id == "" {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile_theme WHERE profile_id = ?`, profileID).Scan(&count); err != nil {
			return Theme{}, err
		}
		if count >= MaxThemesPerProfile {
			return Theme{}, ValidationError("too many themes for this profile")
		}
		if out.ID, err = newThemeID(); err != nil {
			return Theme{}, err
		}
		out.CreatedAt = out.UpdatedAt
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO profile_theme(theme_id, profile_id, document, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?)
		`, out.ID, profileID, document, nowMS, nowMS); err != nil {
			return Theme{}, err
		}
	} else {
		var createdMS int64
		err := tx.QueryRowContext(ctx, `
			UPDATE profile_theme SET document = ?, updated_at_ms = ?
			WHERE theme_id = ? AND profile_id = ?
			RETURNING created_at_ms
		`, document, nowMS, id, profileID).Scan(&createdMS)
		if errors.Is(err, sql.ErrNoRows) {
			return Theme{}, ValidationError("unknown theme")
		}
		if err != nil {
			return Theme{}, err
		}
		out.CreatedAt = time.UnixMilli(createdMS).UTC()
	}
	return out, tx.Commit()
}

// DeleteTheme removes one of the Profile's themes and, in the same
// transaction, clears the selection when it named that theme.
func (s *Store) DeleteTheme(ctx context.Context, profileID ProfileID, id string) error {
	if profileID == "" {
		return ValidationError("profile ID is required")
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
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM profile_theme WHERE theme_id = ? AND profile_id = ?`, id, profileID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ValidationError("unknown theme")
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM profile_client_prefs WHERE profile_id = ? AND key = ? AND value = ?
	`, profileID, ThemeSelectedPrefKey, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Themes lists the Profile's themes, oldest first.
func (s *Store) Themes(ctx context.Context, profileID ProfileID) ([]Theme, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT theme_id, document, created_at_ms, updated_at_ms
		FROM profile_theme WHERE profile_id = ?
		ORDER BY created_at_ms, theme_id
	`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	themes := []Theme{}
	for rows.Next() {
		t := Theme{ProfileID: profileID}
		var createdMS, updatedMS int64
		if err := rows.Scan(&t.ID, &t.Document, &createdMS, &updatedMS); err != nil {
			return nil, err
		}
		t.CreatedAt, t.UpdatedAt = time.UnixMilli(createdMS).UTC(), time.UnixMilli(updatedMS).UTC()
		themes = append(themes, t)
	}
	return themes, rows.Err()
}

// SelectedTheme returns the Profile's selected theme, or false when none is
// selected.
func (s *Store) SelectedTheme(ctx context.Context, profileID ProfileID) (Theme, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Theme{}, false, err
	}
	t := Theme{ProfileID: profileID}
	var createdMS, updatedMS int64
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT t.theme_id, t.document, t.created_at_ms, t.updated_at_ms
		FROM profile_client_prefs p
		JOIN profile_theme t ON t.theme_id = p.value AND t.profile_id = p.profile_id
		WHERE p.profile_id = ? AND p.key = ?
	`, profileID, ThemeSelectedPrefKey).Scan(&t.ID, &t.Document, &createdMS, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return Theme{}, false, nil
	}
	if err != nil {
		return Theme{}, false, err
	}
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(createdMS).UTC(), time.UnixMilli(updatedMS).UTC()
	return t, true, nil
}

// validateThemeSelection refuses a theme.selected value that does not name
// one of the Profile's themes. It runs inside the preference write so a
// concurrent delete cannot leave the selection dangling.
func validateThemeSelection(ctx context.Context, tx *sql.Tx, profileID ProfileID, id string) error {
	var one int
	err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM profile_theme WHERE theme_id = ? AND profile_id = ?`, id, profileID,
	).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("unknown theme")
	}
	return err
}

// ServerDefaultTheme returns the owner's server default theme.
func (s *Store) ServerDefaultTheme(ctx context.Context) (ServerTheme, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ServerTheme{}, err
	}
	var out ServerTheme
	var updatedMS int64
	err := s.catalogR.QueryRowContext(ctx,
		`SELECT document, updated_at_ms FROM server_theme_default WHERE id = 1`,
	).Scan(&out.Document, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return ServerTheme{}, nil
	}
	if err != nil {
		return ServerTheme{}, err
	}
	out.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return out, nil
}

// SetServerDefaultTheme stores the server default theme; an empty document
// clears it so Profiles fall back to the built-in base and operator accent.
func (s *Store) SetServerDefaultTheme(ctx context.Context, document string, now time.Time) (ServerTheme, error) {
	if document != "" {
		var err error
		if document, err = prepareThemeDocument(document); err != nil {
			return ServerTheme{}, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ServerTheme{}, err
	}
	if document == "" {
		_, err := s.catalogW.ExecContext(ctx, `DELETE FROM server_theme_default WHERE id = 1`)
		return ServerTheme{}, err
	}
	nowMS := now.UTC().UnixMilli()
	if _, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO server_theme_default(id, document, updated_at_ms) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET document = excluded.document, updated_at_ms = excluded.updated_at_ms
	`, document, nowMS); err != nil {
		return ServerTheme{}, err
	}
	return ServerTheme{Document: document, UpdatedAt: time.UnixMilli(nowMS).UTC()}, nil
}
