package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/serverrole"
)

// AddMediaFileSidecarCaption records one caption sidecar for a content
// fingerprint without a rescan (CORE-1690): a subtitle downloaded beside the
// media file plays at once. It upserts on (fingerprint, rel_path), the same key
// replaceMediaFileSidecarsTx uses, so the next scan, which finds the same file
// on disk, replaces the row with what it discovers rather than duplicating it.
// The write goes to the default catalog plane, so it records only scanned
// sidecars of plaintext Libraries; a server-managed sidecar, including every
// one of an Encrypted Library, goes through AddManagedSidecarCaption.
func (s *Store) AddMediaFileSidecarCaption(ctx context.Context, fingerprint string, caption MediaFileSidecarCaption) error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	if strings.TrimSpace(fingerprint) == "" {
		return ValidationError("content fingerprint is required")
	}
	if caption.RelPath == "" || strings.ContainsAny(caption.RelPath, "/\\") {
		return ValidationError("sidecar path must be a file name beside the media file")
	}
	if caption.Format == "" {
		return ValidationError("sidecar format is required")
	}
	kind := caption.Kind
	if kind == "" {
		kind = SidecarKindCaption
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO media_file_sidecar_caption(
		  content_fingerprint, rel_path, kind, format, language, is_forced, is_sdh)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(content_fingerprint, rel_path) DO UPDATE SET
		  kind = excluded.kind, format = excluded.format, language = excluded.language,
		  is_forced = excluded.is_forced, is_sdh = excluded.is_sdh
	`, fingerprint, caption.RelPath, kind, caption.Format, caption.Language, boolInt(caption.Forced), boolInt(caption.SDH))
	return err
}

// ManagedSidecarPrefix starts the rel_path of every managed sidecar
// (CORE-3103). A scan records base names only, so no scanned sidecar can carry
// it, and a managed row can never be mistaken for a file beside the media.
const ManagedSidecarPrefix = "managed/"

// ManagedSidecarName returns the member name of a managed sidecar rel_path,
// or false when relPath is not one: a single non-empty path element after the
// prefix, with no separator, dot-dot or NUL.
func ManagedSidecarName(relPath string) (string, bool) {
	name, ok := strings.CutPrefix(relPath, ManagedSidecarPrefix)
	if !ok || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", false
	}
	return name, true
}

// AddManagedSidecarCaption records a subtitle the server stored in a Library's
// managed subtitle store (CORE-3103). The row goes to the plane that holds the
// Library's catalog: the per-Library encrypted DB for an Encrypted Library, so
// the track's language and name never reach catalog.db, and the global catalog
// otherwise. A Sealed Encrypted Library refuses with
// ErrEncryptedLibraryDBDisabled.
func (s *Store) AddManagedSidecarCaption(ctx context.Context, libraryID LibraryID, fingerprint string, caption MediaFileSidecarCaption) error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	if libraryID == "" {
		return ValidationError("library is required")
	}
	if strings.TrimSpace(fingerprint) == "" {
		return ValidationError("content fingerprint is required")
	}
	if _, ok := ManagedSidecarName(caption.RelPath); !ok {
		return ValidationError("managed sidecar path must be " + ManagedSidecarPrefix + "<name>")
	}
	if caption.Format == "" {
		return ValidationError("sidecar format is required")
	}
	kind := caption.Kind
	if kind == "" {
		kind = SidecarKindCaption
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO media_file_sidecar_caption(
		  content_fingerprint, rel_path, kind, format, language, is_forced, is_sdh, managed_library_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, fingerprint, caption.RelPath, kind, caption.Format, caption.Language, boolInt(caption.Forced), boolInt(caption.SDH), libraryID)
	return err
}

// RemoveManagedSidecarCaption deletes one managed sidecar row of libraryID and
// reports whether it existed. Only a managed row of that Library matches, so a
// scanned sidecar, or another Library's managed one, is never removed here.
func (s *Store) RemoveManagedSidecarCaption(ctx context.Context, libraryID LibraryID, fingerprint, relPath string) (bool, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return false, err
	}
	if _, ok := ManagedSidecarName(relPath); !ok || libraryID == "" || fingerprint == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return false, err
	}
	res, err := plane.writer.ExecContext(ctx, `
		DELETE FROM media_file_sidecar_caption
		WHERE content_fingerprint = ? AND rel_path = ? AND managed_library_id = ?
	`, fingerprint, relPath, libraryID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ManagedSidecarNames lists the member names of every managed sidecar row of
// libraryID, so the managed store can drop files no row names. An Encrypted
// Library's rows live on its plane, but a Library that became Encrypted keeps
// the rows it recorded while plaintext in catalog.db, and those still name
// members that are sealed in place (CORE-4480); both count.
func (s *Store) ManagedSidecarNames(ctx context.Context, libraryID LibraryID) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	names, err := managedSidecarNamesOn(ctx, plane.reader, libraryID)
	if err != nil || !plane.encrypted {
		return names, err
	}
	legacy, err := managedSidecarNamesOn(ctx, s.catalogR, libraryID)
	if err != nil {
		return nil, err
	}
	for _, name := range legacy {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

func managedSidecarNamesOn(ctx context.Context, db *sql.DB, libraryID LibraryID) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT rel_path FROM media_file_sidecar_caption
		WHERE managed_library_id = ? ORDER BY rel_path
	`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			return nil, err
		}
		if name, ok := ManagedSidecarName(rel); ok {
			names = append(names, name)
		}
	}
	return names, rows.Err()
}
