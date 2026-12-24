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
// files of hidden Media, and the folders that hold those or lie in one that does,
// as long as no Media the caller may see is there. Missing files, as those in the
// trash are, and copies count too, since the name of their folder says as much.
type hiddenTree struct {
	// known has every folder at or above a file of the catalog.
	known map[string]treeHolds
	// files are the paths of hidden Media.
	files map[string]bool
	// roots end the search for a known folder above one the catalog does not know.
	roots map[string]bool
	// keys has the folders spelled so far.
	keys map[string]string
}

// treeHolds is what a folder holds. The highest wins.
type treeHolds uint8

const (
	treeHoldsNothing treeHolds = iota
	treeHoldsGone              // only missing files of Media the caller may see
	treeHoldsHidden
	treeHoldsShown
)

// hiddenTreeLocked reads what any of policies hides. It costs nothing for a
// caller with no certification limit.
func (s *Store) hiddenTreeLocked(ctx context.Context, library Library, policies ...LibraryFilter) (hiddenTree, error) {
	var clauses string
	args := []any{}
	for _, policy := range policies {
		clause, clauseArgs := libraryCertificationSQL(library, library.Encrypted, policy, true)
		clauses += clause
		args = append(args, clauseArgs...)
	}
	if clauses == "" {
		return hiddenTree{}, nil
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, library.ID)
	if err != nil {
		return hiddenTree{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, library.ID)
	if err != nil {
		return hiddenTree{}, err
	}
	//nolint:gosec // G202: clauses are closed certification SQL; every value is bound as an argument.
	rows, err := plane.reader.QueryContext(ctx, `
		WITH rated AS MATERIALIZED (
		  SELECT m.id, CASE WHEN (1 = 1`+clauses+`) THEN 1 ELSE 0 END AS visible
		  FROM media m WHERE m.library_id = ?
		)
		SELECT f.path, r.visible, f.missing_at_ms IS NOT NULL
		FROM rated r JOIN media_file f ON f.media_id = r.id
		UNION ALL
		SELECT c.path, r.visible, 0
		FROM rated r JOIN media_file f ON f.media_id = r.id
		JOIN media_file_copy c ON c.content_fingerprint = f.content_fingerprint
	`, append(args, library.ID)...)
	if err != nil {
		return hiddenTree{}, err
	}
	defer rows.Close()
	tree := hiddenTree{known: map[string]treeHolds{}, files: map[string]bool{}, roots: map[string]bool{}, keys: map[string]string{}}
	for _, root := range roots {
		tree.roots[tree.key(root)] = true
	}
	shown := []string{}
	for rows.Next() {
		var path string
		var visible, missing bool
		if err := rows.Scan(&path, &visible, &missing); err != nil {
			return hiddenTree{}, err
		}
		if !filepath.IsAbs(path) {
			continue // Not a file on disk.
		}
		holds := treeHoldsShown
		switch {
		case !visible:
			holds = treeHoldsHidden
			tree.files[tree.fileKey(path)] = true
		case missing:
			holds = treeHoldsGone
		default:
			shown = append(shown, path)
		}
		for dir := tree.key(filepath.Dir(path)); tree.known[dir] < holds; dir = filepath.Dir(dir) {
			tree.known[dir] = holds
		}
	}
	if err := rows.Err(); err != nil {
		return hiddenTree{}, err
	}
	if len(tree.files) == 0 {
		return hiddenTree{}, nil
	}
	// A visible file may lie where a hidden one was.
	for _, path := range shown {
		delete(tree.files, tree.fileKey(path))
	}
	return tree, nil
}

// key spells a folder without its links and letter case, also one that is gone.
func (t hiddenTree) key(dir string) string {
	key, ok := t.keys[dir]
	if !ok {
		real := filepath.Clean(dir)
		if existing, rest, err := resolveFolder(real); err == nil {
			real = filepath.Join(existing, rest)
		}
		key = nameKey(real, true, true)
		t.keys[dir] = key
	}
	return key
}

func (t hiddenTree) fileKey(path string) string {
	return filepath.Join(t.key(filepath.Dir(path)), nameKey(filepath.Base(path), true, true))
}

// file reports whether path is a file of a hidden Media, or lies in a hidden
// folder.
func (t hiddenTree) file(path string) bool {
	return len(t.files) > 0 && (t.files[t.fileKey(path)] || t.folder(filepath.Dir(path)))
}

// folder reports whether path is a hidden folder. One the catalog does not know
// goes by the nearest folder above it that it does.
func (t hiddenTree) folder(path string) bool {
	if len(t.files) == 0 {
		return false
	}
	for dir := t.key(path); ; dir = filepath.Dir(dir) {
		if holds := t.known[dir]; holds != treeHoldsNothing {
			return holds == treeHoldsHidden
		}
		if t.roots[dir] || dir == filepath.Dir(dir) {
			return false
		}
	}
}
