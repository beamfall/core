package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	// files has the files of hidden Media by fileKey, with those the caller may
	// see that have the same key.
	files map[string]*treeNames
	// roots end the search for a known folder above one the catalog does not know.
	roots map[string]bool
	// keys has the folders spelled so far.
	keys map[string]string
	// spellings has the keys that differ at most in letter case or Unicode form,
	// by what they have in common.
	spellings map[string][]string
}

type treeNames struct{ hidden, shown []string }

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
	tree := hiddenTree{
		known: map[string]treeHolds{}, files: map[string]*treeNames{}, roots: map[string]bool{},
		keys: map[string]string{}, spellings: map[string][]string{},
	}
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
			key, spelled := tree.fileKey(path)
			if tree.files[key] == nil {
				tree.files[key] = &treeNames{}
			}
			tree.files[key].hidden = append(tree.files[key].hidden, spelled)
		case missing:
			holds = treeHoldsGone
		default:
			shown = append(shown, path)
		}
		for dir := tree.key(filepath.Dir(path)); tree.known[dir] < holds; dir = tree.spell(filepath.Dir(dir)) {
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
		key, spelled := tree.fileKey(path)
		if files := tree.files[key]; files != nil {
			files.shown = append(files.shown, spelled)
		}
	}
	return tree, nil
}

// key names the folder dir, also one that is gone, the same however it is
// reached.
func (t hiddenTree) key(dir string) string {
	key, ok := t.keys[dir]
	if !ok {
		real := filepath.Clean(dir)
		if existing, rest, err := resolveFolder(real); err == nil {
			real = filepath.Join(existing, rest)
		}
		key = t.spell(real)
		t.keys[dir] = key
	}
	return key
}

// spell is key for a path without links. It is the first spelling seen of the
// folder. Two spellings that may or may not be one folder keep a key each.
func (t hiddenTree) spell(real string) string {
	if key, ok := t.keys[real]; ok {
		return key
	}
	common := nameKey(real, true, true)
	key := real
	for _, other := range t.spellings[common] {
		if same, _ := sameFolder(real, other); same {
			key = other
			break
		}
	}
	if key == real {
		t.spellings[common] = append(t.spellings[common], real)
	}
	t.keys[real] = key
	return key
}

// sameFolder asks the disk whether two spellings reach one folder. It is
// certain unless neither is there or one cannot be read.
func sameFolder(a, b string) (same, certain bool) {
	if a == b {
		return true, true
	}
	first, firstErr := os.Lstat(a)   //nolint:gosec // a folder of a Library, only looked at.
	second, secondErr := os.Lstat(b) //nolint:gosec // a folder of a Library, only looked at.
	if firstErr == nil && secondErr == nil {
		return os.SameFile(first, second), true
	}
	return false, firstErr == nil && errors.Is(secondErr, os.ErrNotExist) ||
		secondErr == nil && errors.Is(firstErr, os.ErrNotExist)
}

// sameEntry is sameFolder for files, which may have two names in one folder.
func sameEntry(a, b string) (same, certain bool) {
	same, certain = sameFolder(a, b)
	if !same || a == b {
		return same, certain
	}
	names := map[string]bool{}
	entries, err := os.ReadDir(filepath.Dir(a))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	return !names[filepath.Base(a)] || !names[filepath.Base(b)], err == nil
}

// fileKey is what every spelling of a file has in common, and spelled is this
// one, in a folder named by its key.
func (t hiddenTree) fileKey(path string) (key, spelled string) {
	dir, base := t.key(filepath.Dir(path)), filepath.Base(path)
	return filepath.Join(dir, nameKey(base, true, true)), filepath.Join(dir, base)
}

// file reports whether path is a file of a hidden Media, or lies in a hidden
// folder. A name that may be that of a hidden file is taken for it.
func (t hiddenTree) file(path string) bool {
	if len(t.files) == 0 {
		return false
	}
	key, spelled := t.fileKey(path)
	if files := t.files[key]; files != nil && !slices.ContainsFunc(files.shown, func(shown string) bool {
		same, certain := sameEntry(shown, spelled)
		return same && certain
	}) && slices.ContainsFunc(files.hidden, func(hidden string) bool {
		same, certain := sameEntry(hidden, spelled)
		return same || !certain
	}) {
		return true
	}
	return t.folder(filepath.Dir(path))
}

// folder reports whether path is a hidden folder. One the catalog does not know
// goes by the nearest folder above it that it does.
func (t hiddenTree) folder(path string) bool {
	if len(t.files) == 0 {
		return false
	}
	for dir := t.key(path); ; dir = t.spell(filepath.Dir(dir)) {
		holds := t.known[dir]
		if holds == treeHoldsHidden || holds != treeHoldsShown && t.maybeHidden(dir) {
			return true
		}
		if holds != treeHoldsNothing || t.roots[dir] || dir == filepath.Dir(dir) {
			return false
		}
	}
}

// maybeHidden reports whether dir may be another spelling of a hidden folder.
func (t hiddenTree) maybeHidden(dir string) bool {
	return slices.ContainsFunc(t.spellings[nameKey(dir, true, true)], func(other string) bool {
		if other == dir || t.known[other] != treeHoldsHidden {
			return false
		}
		same, certain := sameFolder(dir, other)
		return same || !certain
	})
}
