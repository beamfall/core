package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// hiddenMedia is the Media of one Library that a certification ceiling keeps
// from the caller, with every file that holds one. File management leaves them
// and the files beside them that belong to them alone, as each other write does.
type hiddenMedia struct {
	library LibraryID
	places  *libraryPlaces
	// folders tells what belongs to what. A plan puts its own here.
	folders *unitFolders
	ids     map[MediaID]bool
	files   hiddenFiles
	// gone are the files that are missing, as those in the trash are.
	gone hiddenFiles
}

// hiddenFiles holds files by where they really lie, without letter case.
type hiddenFiles struct {
	// paths has each file and every folder above it.
	paths map[string]bool
	// stems has the lowercase names in each folder, by lowercase stem.
	stems map[string]map[string][]string
}

func newHiddenFiles() hiddenFiles {
	return hiddenFiles{paths: map[string]bool{}, stems: map[string]map[string][]string{}}
}

func (f hiddenFiles) add(real string) {
	key := nameKey(real, true, true)
	if f.paths[key] {
		return
	}
	for dir := key; !f.paths[dir]; dir = filepath.Dir(dir) {
		f.paths[dir] = true
	}
	dir := filepath.Dir(key)
	if f.stems[dir] == nil {
		f.stems[dir] = map[string][]string{}
	}
	name := lowerName(filepath.Base(real))
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	f.stems[dir][stem] = append(f.stems[dir][stem], name)
}

// hiddenLibraryMedia reads what policies hide in a Library they allow. A grant in
// one policy does not lift the ceiling of another.
func (s *Store) hiddenLibraryMedia(ctx context.Context, q catalogQueryer, places *libraryPlaces, library LibraryID, policies ...LibraryFilter) (hiddenMedia, error) {
	hidden := hiddenMedia{library: library, places: places, folders: s.newUnitFolders(q, library, nil, nil, true),
		ids: map[MediaID]bool{}, files: newHiddenFiles(), gone: newHiddenFiles()}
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
				hidden.gone.add(realFile(places, library, path))
			default:
				hidden.files.add(realFile(places, library, path))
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

// realFile spells path without its links, so no other spelling of a hidden file
// passes for a file the caller may change.
func realFile(places *libraryPlaces, library LibraryID, path string) string {
	if own, err := places.owner(library, path); err == nil {
		return own.real
	}
	return filepath.Clean(path)
}

// refuse returns an error when path is a file of a hidden Media, one that
// belongs to it, or a folder that holds one. It reads as unknown Media, not as a
// hint that there is one.
func (h hiddenMedia) refuse(ctx context.Context, path string) error {
	return h.refuseIf(ctx, path, h.files)
}

// refuseReturn is refuse for a path that something comes back to from the trash,
// where a hidden Media is missing.
func (h hiddenMedia) refuseReturn(ctx context.Context, path string) error {
	return h.refuseIf(ctx, path, h.files, h.gone)
}

func (h hiddenMedia) refuseIf(ctx context.Context, path string, in ...hiddenFiles) error {
	if len(h.ids) == 0 {
		return nil
	}
	real := realFile(h.places, h.library, path)
	key := nameKey(real, true, true)
	if slices.ContainsFunc(in, func(files hiddenFiles) bool { return files.paths[key] }) {
		return errPlaneMediaNotFound
	}
	belongs, err := h.hasCompanion(ctx, real)
	if err != nil {
		return err
	}
	if belongs {
		return errPlaneMediaNotFound
	}
	return nil
}

// hasCompanion reports whether the file at real belongs to a hidden file, also
// when it belongs to others besides. It goes by the name, so it holds for a file
// that is in the trash. A hidden file that is missing keeps its companions
// unless a file the caller sees has them too.
func (h hiddenMedia) hasCompanion(ctx context.Context, real string) (bool, error) {
	dir := nameKey(filepath.Dir(real), true, true)
	if !h.files.paths[dir] && !h.gone.paths[dir] {
		return false, nil
	}
	if err := h.folders.prepare(ctx); err != nil {
		return false, err
	}
	folder, err := h.folders.folder(ctx, filepath.Dir(real))
	if err != nil {
		return false, err
	}
	name, rules := filepath.Base(real), h.folders.rules
	if folder.media[nameKey(name, folder.foldCase, true)] != "" {
		return false, nil // It is an item itself.
	}
	lower := lowerName(name)
	lowerStem := strings.TrimSuffix(lower, filepath.Ext(lower))
	// A name can fit several files, and belongs to those with the longest stem.
	// One with the very stem of an item belongs to it whatever its extension.
	for end := len(lower); end > 0; end-- {
		stem := lower[:end]
		fits := func(bases []string) bool {
			return slices.ContainsFunc(bases, func(base string) bool {
				_, ok := matchCompanionEntry(name, base, stem, len([]rune(stem)), rules, false)
				return ok || stem == lowerStem || isCompanionSidecarName(stem, base, lower)
			})
		}
		switch {
		case fits(h.files.stems[dir][stem]):
			return true, nil
		case fits(folder.stems[stem]):
			return false, nil
		case fits(h.gone.stems[dir][stem]):
			return true, nil
		}
	}
	// A folder's artwork and details describe every item in or below it.
	if !slices.ContainsFunc(rules, func(rule companionRule) bool {
		return rule.matchMode == "folder-fixed" && matchesFixedName(rule.fixedNames, lower)
	}) {
		return false, nil
	}
	return h.files.paths[dir] || len(folder.names) == 0, nil
}

// leaveShared drops the companions of a file the caller sees that belong to a
// hidden one as well. They stay, as the trash leaves a companion still in use.
func (h hiddenMedia) leaveShared(ctx context.Context, unit *FileUnit) error {
	kept := unit.Companions[:0]
	for _, c := range unit.Companions {
		belongs, err := h.hasCompanion(ctx, realFile(h.places, h.library, c.Path))
		if err != nil {
			return err
		}
		if !belongs {
			kept = append(kept, c)
		}
	}
	unit.Companions = kept
	return nil
}

// undoHides tells which path items of batches a caller may not undo, as they
// change the files or the metadata of hidden Media.
type undoHides struct {
	store     *Store
	q         catalogQueryer
	places    *libraryPlaces
	policies  []LibraryFilter
	byLibrary map[LibraryID]hiddenMedia
}

func (s *Store) newUndoHides(ctx context.Context, q catalogQueryer, policies []LibraryFilter) (*undoHides, error) {
	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return nil, err
	}
	return &undoHides{store: s, q: q, places: places, policies: policies, byLibrary: map[LibraryID]hiddenMedia{}}, nil
}

func (u *undoHides) item(ctx context.Context, item opBatchPathItem) (bool, error) {
	if item.Op == "rmdir" {
		return false, nil // an empty folder
	}
	var state struct {
		LibraryID       LibraryID `json:"libraryId"`
		TargetLibraryID LibraryID `json:"targetLibraryId"`
		MediaID         MediaID   `json:"mediaId"`
	}
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return false, err
	}
	for _, library := range []LibraryID{state.LibraryID, state.TargetLibraryID} {
		if library == "" {
			continue
		}
		hidden, ok := u.byLibrary[library]
		if !ok {
			var err error
			if hidden, err = u.store.hiddenLibraryMedia(ctx, u.q, u.places, library, u.policies...); err != nil {
				return false, err
			}
			u.byLibrary[library] = hidden
		}
		if hidden.ids[state.MediaID] {
			return true, nil
		}
		var err error
		if item.TargetPath != "" {
			err = hidden.refuse(ctx, item.TargetPath)
		}
		if err == nil && item.Op == "write-tags" {
			err = hidden.refuse(ctx, item.SourcePath)
		}
		if err == nil && item.Op == "trash" {
			err = hidden.refuseReturn(ctx, item.SourcePath)
		}
		if errors.Is(err, errPlaneMediaNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// refuseUndoOfHiddenTx refuses to undo what a batch did to the files or the
// metadata of hidden Media.
func (s *Store) refuseUndoOfHiddenTx(ctx context.Context, tx *sql.Tx, items []opBatchPathItem, policies []LibraryFilter) error {
	hides, err := s.newUndoHides(ctx, tx, policies)
	if err != nil {
		return err
	}
	for _, item := range items {
		if hidden, err := hides.item(ctx, item); err != nil {
			return err
		} else if hidden {
			return errUndoTargetHidden
		}
	}
	return nil
}

// batchView reads what one caller may know of the journaled batches.
type batchView struct {
	filter  LibraryFilter
	visible map[LibraryID]bool
	hides   *undoHides
}

func (s *Store) newBatchView(ctx context.Context, q catalogQueryer, filter LibraryFilter) (*batchView, error) {
	libraries, err := loadLibraries(ctx, q)
	if err != nil {
		return nil, err
	}
	visible := map[LibraryID]bool{}
	for _, library := range libraries {
		visible[library.ID] = libraryVisible(library, filter)
	}
	hides, err := s.newUndoHides(ctx, q, []LibraryFilter{filter})
	if err != nil {
		return nil, err
	}
	return &batchView{filter: filter, visible: visible, hides: hides}, nil
}

// hidden counts the items of a batch that the filter hides, one of which is
// enough for UndoBatch to refuse it. refused also holds for one that is not
// among the items a summary counts.
func (v *batchView) hidden(ctx context.Context, batchID, kind string) (count int, refused bool, err error) {
	clause, clauseArgs := certificationFilterSQL(v.filter.Certification, true, v.filter.GrantedMediaIDs)
	//nolint:gosec // G202: clause is closed certification SQL; every value is bound as an argument.
	rows, err := v.hides.q.QueryContext(ctx, `
		SELECT m.library_id, EXISTS (SELECT 1 FROM media m WHERE m.id = i.media_id`+clause+`)
		FROM op_batch_item i JOIN media m ON m.id = i.media_id WHERE i.batch_id = ?
	`, append(clauseArgs, batchID)...)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var library LibraryID
		var allowed bool
		if err := rows.Scan(&library, &allowed); err != nil {
			return 0, false, err
		}
		if !allowed || !v.visible[library] {
			count++
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, false, err
	}
	items, err := batchPathItemsTx(ctx, v.hides.q, batchID)
	if err != nil {
		return 0, false, err
	}
	refused = count > 0
	for _, item := range items {
		var state pathItemMoveState
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			refused = true // The undo cannot read it either.
			continue
		}
		hides := state.LibraryID != "" && !v.visible[state.LibraryID] || state.TargetLibraryID != "" && !v.visible[state.TargetLibraryID]
		if !hides {
			if hides, err = v.hides.item(ctx, item); err != nil {
				return 0, false, err
			}
		}
		if hides {
			refused = true
			if kind != opKindBulkEdit || item.Op != "write-tags" {
				count++
			}
		}
	}
	return count, refused, nil
}

// writePolicies are the policies a write must satisfy: the live one, and the
// request's own when it is bound to a Profile.
func writePolicies(request, live LibraryFilter) []LibraryFilter {
	if request.writeScope.bound() {
		return []LibraryFilter{live, request}
	}
	return []LibraryFilter{live}
}

// hiddenMediaLocked is hiddenLibraryMedia for a write to paths of library.
func (s *Store) hiddenMediaLocked(ctx context.Context, q catalogQueryer, library LibraryID, policies []LibraryFilter) (hiddenMedia, error) {
	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return hiddenMedia{}, err
	}
	return s.hiddenLibraryMedia(ctx, q, places, library, policies...)
}

// refuseHiddenMediaLocked refuses paths that hold Media the caller cannot see.
func (s *Store) refuseHiddenMediaLocked(ctx context.Context, q catalogQueryer, library LibraryID, policies []LibraryFilter, paths ...string) error {
	hidden, err := s.hiddenMediaLocked(ctx, q, library, policies)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := hidden.refuse(ctx, path); err != nil {
			return err
		}
	}
	return nil
}
