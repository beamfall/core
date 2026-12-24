package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
)

// hiddenMedia is the Media of one Library that a certification ceiling keeps
// from the caller, with every file that holds one. File management leaves them
// alone, as each other write does.
type hiddenMedia struct {
	ids   map[MediaID]bool
	files map[string]bool
	// gone are the files that are missing, as those in the trash are.
	gone map[string]bool
}

// hiddenLibraryMedia reads what policies hide in a Library they allow. A grant in
// one policy does not lift the ceiling of another.
func hiddenLibraryMedia(ctx context.Context, q rowsQueryer, places *libraryPlaces, library LibraryID, policies ...LibraryFilter) (hiddenMedia, error) {
	hidden := hiddenMedia{ids: map[MediaID]bool{}, files: map[string]bool{}, gone: map[string]bool{}}
	for _, policy := range policies {
		clause, clauseArgs := certificationFilterSQL(policy.Certification, true, policy.GrantedMediaIDs)
		if clause == "" {
			continue
		}
		args := append([]any{library, library}, clauseArgs...)
		//nolint:gosec // G202: clause is closed certification SQL; every value is bound as an argument.
		rows, err := q.QueryContext(ctx, `
			WITH hidden AS (
			  SELECT id FROM media WHERE library_id = ?
			  EXCEPT
			  SELECT m.id FROM media m WHERE m.library_id = ?`+clause+`
			)
			SELECT h.id, COALESCE(f.path, ''), f.missing_at_ms IS NOT NULL FROM hidden h
			LEFT JOIN media_file f ON f.media_id = h.id
			UNION ALL
			SELECT h.id, c.path, 0 FROM hidden h
			JOIN media_file f ON f.media_id = h.id
			JOIN media_file_copy c ON c.content_fingerprint = f.content_fingerprint
		`, args...)
		if err != nil {
			return hiddenMedia{}, err
		}
		for rows.Next() {
			var id MediaID
			var path string
			var missing bool
			if err := rows.Scan(&id, &path, &missing); err != nil {
				_ = rows.Close()
				return hiddenMedia{}, err
			}
			hidden.ids[id] = true
			switch {
			case path == "":
			case missing:
				hidden.gone[hiddenKey(places, library, path)] = true
			default:
				hidden.files[hiddenKey(places, library, path)] = true
			}
		}
		if err := rows.Close(); err != nil {
			return hiddenMedia{}, err
		}
		if err := rows.Err(); err != nil {
			return hiddenMedia{}, err
		}
	}
	return hidden, nil
}

// hiddenKey spells path without its links and folds its name, so no other
// spelling of a hidden file passes for a file the caller may change.
func hiddenKey(places *libraryPlaces, library LibraryID, path string) string {
	if own, err := places.owner(library, path); err == nil {
		path = own.real
	}
	return nameKey(path, true, true)
}

// refuse returns an error when path is a file of a hidden Media, or a folder
// that holds one. It reads as unknown Media, not as a hint that there is one.
func (h hiddenMedia) refuse(places *libraryPlaces, library LibraryID, path string) error {
	if holdsAny(places, library, path, h.files) {
		return errPlaneMediaNotFound
	}
	return nil
}

// holdsAny reports whether path is one of files, or a folder with one in it.
func holdsAny(places *libraryPlaces, library LibraryID, path string, files map[string]bool) bool {
	if len(files) == 0 {
		return false
	}
	key := hiddenKey(places, library, path)
	for file := range files {
		if pathWithinRoot(key, file) {
			return true
		}
	}
	return false
}

// refuseUndoOfHiddenTx refuses to undo what a batch did to the files or the
// metadata of hidden Media.
func (s *Store) refuseUndoOfHiddenTx(ctx context.Context, tx *sql.Tx, items []opBatchPathItem, policies []LibraryFilter) error {
	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return err
	}
	byLibrary := map[LibraryID]hiddenMedia{}
	for _, item := range items {
		if item.Op == "rmdir" {
			continue // an empty folder
		}
		var state struct {
			LibraryID       LibraryID `json:"libraryId"`
			TargetLibraryID LibraryID `json:"targetLibraryId"`
			MediaID         MediaID   `json:"mediaId"`
		}
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return err
		}
		for _, library := range []LibraryID{state.LibraryID, state.TargetLibraryID} {
			if library == "" {
				continue
			}
			hidden, ok := byLibrary[library]
			if !ok {
				if hidden, err = hiddenLibraryMedia(ctx, tx, places, library, policies...); err != nil {
					return err
				}
				byLibrary[library] = hidden
			}
			if hidden.ids[state.MediaID] ||
				item.TargetPath != "" && holdsAny(places, library, item.TargetPath, hidden.files) ||
				item.Op == "write-tags" && holdsAny(places, library, item.SourcePath, hidden.files) ||
				item.Op == "trash" && holdsAny(places, library, item.SourcePath, hidden.gone) {
				return errUndoTargetHidden
			}
		}
	}
	return nil
}

// writePolicies are the policies a write must satisfy: the live one, and the
// request's own when it is bound to a Profile.
func writePolicies(request, live LibraryFilter) []LibraryFilter {
	if request.writeScope.bound() {
		return []LibraryFilter{live, request}
	}
	return []LibraryFilter{live}
}

// refuseHiddenMediaLocked refuses paths that hold Media the caller cannot see.
func (s *Store) refuseHiddenMediaLocked(ctx context.Context, q rowsQueryer, library LibraryID, policies []LibraryFilter, paths ...string) error {
	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return err
	}
	hidden, err := hiddenLibraryMedia(ctx, q, places, library, policies...)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := hidden.refuse(places, library, filepath.Clean(path)); err != nil {
			return err
		}
	}
	return nil
}
