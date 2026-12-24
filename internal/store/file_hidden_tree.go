package store

import (
	"context"
	"path/filepath"
)

// libraryCertificationSQL is the certification clause for Media m of library, on
// the plane that holds them.
func libraryCertificationSQL(library Library, encrypted bool, filter LibraryFilter, gate bool) (string, []any) {
	if !encrypted {
		return certificationFilterSQL(filter.Certification, gate, filter.GrantedMediaIDs)
	}
	// The private catalog has no library table.
	pluginID := ""
	if library.PluginID != nil {
		pluginID = *library.PluginID
	}
	return planeCertificationFilterSQL(pluginID, filter.Certification, gate, filter.GrantedMediaIDs)
}

// hiddenTree tells what a listing of a Library's folders must leave out: the
// files of hidden Media and the folders that hold nothing else from the catalog.
// A folder with no Media at all is not hidden.
type hiddenTree struct {
	files, folders, shown map[string]bool
}

// hiddenTreeLocked reads what any of policies hides. It costs nothing for a
// caller with no certification limit.
func (s *Store) hiddenTreeLocked(ctx context.Context, library Library, policies ...LibraryFilter) (hiddenTree, error) {
	tree := hiddenTree{}
	var clauses string
	var args []any
	encrypted := library.Encrypted
	for _, policy := range policies {
		clause, clauseArgs := libraryCertificationSQL(library, encrypted, policy, true)
		clauses += clause
		args = append(args, clauseArgs...)
	}
	if clauses == "" {
		return tree, nil
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, library.ID)
	if err != nil {
		return tree, err
	}
	//nolint:gosec // G202: clauses are closed certification SQL; every value is bound as an argument.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT f.path, CASE WHEN (1 = 1`+clauses+`) THEN 1 ELSE 0 END
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ?
	`, append(args, library.ID)...)
	if err != nil {
		return tree, err
	}
	defer rows.Close()
	tree = hiddenTree{files: map[string]bool{}, folders: map[string]bool{}, shown: map[string]bool{}}
	dirs := map[string]string{}
	for rows.Next() {
		var path string
		var visible bool
		if err := rows.Scan(&path, &visible); err != nil {
			return hiddenTree{}, err
		}
		dir, known := dirs[filepath.Dir(path)]
		if !known {
			dir = hiddenTreeKey(filepath.Dir(path))
			dirs[filepath.Dir(path)] = dir
		}
		folders := tree.shown
		if !visible {
			folders = tree.folders
			tree.files[filepath.Join(dir, nameKey(filepath.Base(path), true, true))] = true
		}
		for ; !folders[dir]; dir = filepath.Dir(dir) {
			folders[dir] = true
		}
	}
	return tree, rows.Err()
}

// hiddenTreeKey spells an existing path without its links and letter case.
func hiddenTreeKey(path string) string {
	if real, err := canonicalExistingPath(path); err == nil {
		path = real
	}
	return nameKey(filepath.Clean(path), true, true)
}

// file reports whether path is a file of a hidden Media, or lies in a folder of
// hidden Media only.
func (t hiddenTree) file(path string) bool {
	if len(t.folders) == 0 {
		return false
	}
	dir := hiddenTreeKey(filepath.Dir(path))
	return t.files[filepath.Join(dir, nameKey(filepath.Base(path), true, true))] || t.folders[dir] && !t.shown[dir]
}

// folder reports whether path is a folder that holds hidden Media and no other.
func (t hiddenTree) folder(path string) bool {
	if len(t.folders) == 0 {
		return false
	}
	key := hiddenTreeKey(path)
	return t.folders[key] && !t.shown[key]
}
