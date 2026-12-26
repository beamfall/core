package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/tagwrite"
)

// Reasons a list that a plan leaves behind is reported with.
const (
	listStaleReason  = "this list cannot hold the new name, so its entry stays as it is for: "
	listUnreadReason = "this list could not be read, so its entries stay as they are: "
	listUnwritReason = "this list could not be written, so its entries stay as they are: "
)

// planList is a companion that names files inside itself, in a folder a plan
// takes cataloged files from. It follows every file of the plan, also when it
// stays where it is or goes with only one of them.
type planList struct {
	path string
	info os.FileInfo
	// shown marks a list the preview names, so its text is part of the plan.
	shown bool
}

// movedFiles is where the files of a plan went.
type movedFiles struct {
	media tagwrite.MediaMoves
	// files holds each new path by the old one, and dirs the folders that moved.
	files map[string]string
	dirs  [][2]string
}

func newMovedFiles() *movedFiles { return &movedFiles{files: map[string]string{}} }

func (m *movedFiles) add(from, to string, foldsCase bool, companions []companionMovePlan) {
	m.media.Add(from, to, foldsCase)
	m.files[from] = to
	for _, c := range companions {
		m.files[c.oldPath] = c.newPath
	}
}

// place is where the file at path is now.
func (m *movedFiles) place(path string) string {
	if to, ok := m.files[path]; ok {
		return to
	}
	for _, dir := range m.dirs {
		if rel, err := filepath.Rel(dir[0], path); err == nil && filepath.IsLocal(rel) {
			path = filepath.Join(dir[1], rel)
		}
	}
	return path
}

// lists returns the companions in dir that name files inside themselves.
func (u *unitFolders) lists(ctx context.Context, dir string) (map[string]FileUnit, error) {
	if err := u.prepare(ctx); err != nil {
		return nil, err
	}
	holds := func(lower string) bool {
		return tagwrite.HoldsFileList(lower) && slices.ContainsFunc(u.rules, func(rule companionRule) bool {
			return rule.rewritePaths && (slices.Contains(rule.extensions, filepath.Ext(lower)) || matchesFixedName(rule.fixedNames, lower))
		})
	}
	folder, err := u.folder(ctx, dir)
	if err != nil {
		return nil, err
	}
	var names map[string]string // the cataloged files, by lowercase name
	out := map[string]FileUnit{}
	for _, entry := range folder.entries {
		if entry.isDir || !holds(entry.lower) || len(folder.names) == 0 {
			continue
		}
		if names == nil {
			names = make(map[string]string, len(folder.names))
			for _, name := range folder.names {
				names[lowerName(name)] = name
			}
		}
		// The files with the longest stem that fits, or else the only item.
		var owners []string
		stem := strings.TrimSuffix(entry.lower, filepath.Ext(entry.lower))
		for end := len(stem); end > 0 && len(owners) == 0; end-- {
			owners = folder.stems[stem[:end]]
		}
		if len(owners) == 0 && folder.distinct == 1 {
			owners = []string{lowerName(folder.names[0])}
		}
		for _, owner := range owners {
			unit, err := u.resolve(ctx, filepath.Join(dir, names[owner]))
			if err != nil {
				return nil, err
			}
			unit.Companions = slices.DeleteFunc(unit.Companions, func(c FileUnitCompanion) bool {
				return !c.RewritePaths || c.RelPath != entry.name
			})
			if len(unit.Companions) > 0 {
				out[unit.Companions[0].Path] = unit
				break
			}
		}
	}
	return out, nil
}

// planListsLocked finds the lists that name files of the plan. It adds one that
// stays in place to the companions of the first file it names, and a row for
// one that cannot follow a file.
func (s *Store) planListsLocked(ctx context.Context, q catalogQueryer, folders *unitFolders, hidden hiddenMedia, plan *FilePlan) error {
	moved, byMedia := newMovedFiles(), map[string]int{}
	seen := map[string]bool{}
	plan.foldsCase = map[string]bool{}
	for i, act := range plan.Actions {
		if act.Op != "rename" && act.Op != "move" || act.info == nil || act.info.IsDir() {
			continue
		}
		dir := filepath.Dir(act.SourcePath)
		folds, known := plan.foldsCase[dir]
		if !known {
			folds = s.managedPathFoldsCase(act.SourcePath)
			plan.foldsCase[dir] = folds
		}
		if !act.Conflict {
			moved.add(act.SourcePath, act.TargetPath, folds, act.companionMoves)
			byMedia[act.SourcePath] = i
		}
		if act.MediaID == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		lists, err := folders.lists(ctx, dir)
		if err != nil {
			return err
		}
		for path, unit := range lists {
			if err := hidden.leaveShared(ctx, &unit); err != nil {
				return err
			}
			if len(unit.Companions) == 0 {
				continue
			}
			info, err := os.Lstat(path) //nolint:gosec // listed in a folder of the Library.
			if err != nil {
				return err
			}
			plan.lists = append(plan.lists, planList{path: path, info: info})
		}
	}
	slices.SortFunc(plan.lists, func(a, b planList) int { return strings.Compare(a.path, b.path) })
	if moved.media.Len() == 0 {
		return nil
	}
	for i := range plan.lists {
		list := &plan.lists[i]
		to := moved.place(list.path)
		note := func(reason string) {
			list.shown = true
			plan.Actions = append(plan.Actions, FilePlanAction{Op: fileOpSkip, SourcePath: list.path, TargetPath: list.path, ConflictMsg: reason})
		}
		root, err := openTagParent(ctx, q, plan.LibraryID, list.path)
		if err != nil {
			return err
		}
		edit, err := tagwrite.ReadListEdit(root, filepath.Base(list.path), list.path, to, &moved.media)
		_ = root.Close()
		if err != nil {
			note(listUnreadReason + err.Error())
			continue
		}
		if len(edit.Followed) > 0 && to == list.path {
			first := len(plan.Actions)
			for _, media := range edit.Followed {
				first = min(first, byMedia[media])
			}
			list.shown = true
			act := &plan.Actions[first]
			act.Companions = append(act.Companions, list.path)
		}
		if len(edit.Stale) > 0 {
			names := make([]string, 0, len(edit.Stale))
			for _, media := range edit.Stale {
				names = append(names, filepath.Base(media))
			}
			note(listStaleReason + strings.Join(names, ", "))
		}
	}
	return nil
}

// rewriteListsLocked points the lists of a plan at where its files are now. One
// that did not move itself cannot stop the plan: it is reported and left.
func rewriteListsLocked(ctx context.Context, q rowsQueryer, plan FilePlan, destination LibraryID, moved *movedFiles, journal *tagwrite.Journal) (rewrites []companionRewriteState, left []FileActionResult, err error) {
	for _, list := range plan.lists {
		at, library := moved.place(list.path), plan.LibraryID
		if at != list.path {
			library = destination
		}
		edit, err := func() (tagwrite.ListEdit, error) {
			if at == list.path {
				if err := checkPlannedFile("a list of files", list.path, list.info); err != nil {
					return tagwrite.ListEdit{}, err
				}
			}
			root, err := openTagParent(ctx, q, library, at)
			if err != nil {
				return tagwrite.ListEdit{}, err
			}
			defer root.Close()
			return tagwrite.RewriteList(root, filepath.Base(at), func(text []byte) tagwrite.ListEdit {
				return tagwrite.EditList(text, list.path, at, &moved.media)
			}, tagwrite.WriteOptions{PreserveTimestamps: true, Journal: journal})
		}()
		switch {
		case err != nil && (at != list.path || ctx.Err() != nil):
			return nil, nil, err
		case err != nil:
			slog.Warn("leave a list of files as it is", "path", list.path, "error", err)
			left = append(left, FileActionResult{Op: fileOpSkip, SourcePath: list.path, TargetPath: list.path, Skipped: true, Error: listUnwritReason + err.Error()})
		case edit.Changed():
			rewrites = append(rewrites, companionRewriteState{OldPath: list.path, NewPath: at, OrigBytes: edit.Original, Written: textHash(edit.Text)})
		}
	}
	return rewrites, left, nil
}

// fileMoveItem is the journal entry of a file that a plan moved.
type fileMoveItem struct {
	seq   int
	id    MediaID
	state fileMoveItemState
}

func appendFileMoveItemsTx(ctx context.Context, tx *sql.Tx, batchID string, items []fileMoveItem) error {
	for _, item := range items {
		for i := range item.state.Companions {
			c := &item.state.Companions[i]
			c.Stamp = movedStamp(c.NewPath)
		}
		state, err := json.Marshal(item.state)
		if err != nil {
			return err
		}
		if err := appendBatchItemTx(ctx, tx, batchID, item.seq, item.id, state); err != nil {
			return err
		}
	}
	return nil
}

func textHash(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// undoLists is what an undo must know to point lists back.
type undoLists struct {
	rewrites []listRewrite
	// moves holds the old path of every file the batch moved by its new one, and
	// back those of them that are not where the batch left them.
	moves map[string]string
	back  map[string]bool
	// at is where a list that went with a file is now, or empty if it is gone.
	at map[string]string
}

type listRewrite struct {
	companionRewriteState
	source, target LibraryID
}

// collectLists reads from a batch which lists it rewrote and what it moved,
// also of Media whose files stay.
func (u *batchUndo) collectLists(items []opBatchItem, pathItems []opBatchPathItem) error {
	u.lists = undoLists{moves: map[string]string{}, back: map[string]bool{}, at: map[string]string{}}
	for _, item := range items {
		var state fileMoveItemState
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return err
		}
		u.lists.moves[state.NewPath] = state.OldPath
		target := state.TargetLibraryID
		if target == "" {
			target = state.SourceLibraryID
		}
		for _, rw := range state.CompanionRewrites {
			if rw.NewPath != "" {
				u.lists.rewrites = append(u.lists.rewrites, listRewrite{rw, state.SourceLibraryID, target})
			}
		}
	}
	for _, item := range pathItems {
		if item.Op != "rename" && item.Op != "move" {
			continue
		}
		var state pathItemMoveState
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return err
		}
		if !state.IsDir {
			u.lists.moves[item.TargetPath] = item.SourcePath
		}
	}
	return nil
}

// restoreLists points the lists of a batch at where its files are now. A list
// with the text the batch gave it gets its old text, but for files that stay.
// In one that changed since, only the entries of the files that went back do.
func (u *batchUndo) restoreLists() error {
	if len(u.lists.rewrites) == 0 {
		return nil
	}
	var back, stay tagwrite.MediaMoves
	folds := map[string]bool{}
	for to, from := range u.lists.moves {
		dir := filepath.Dir(from)
		if _, known := folds[dir]; !known {
			folds[dir] = u.store.managedPathFoldsCase(from)
		}
		if u.lists.back[to] {
			back.Add(to, from, folds[dir])
		} else {
			stay.Add(from, to, folds[dir])
		}
	}
	for _, rw := range u.lists.rewrites {
		at, library, known := rw.OldPath, rw.source, true
		if rw.NewPath != rw.OldPath {
			if at, known = u.lists.at[rw.NewPath]; !known {
				at = rw.OldPath
				if _, err := os.Lstat(rw.NewPath); err == nil { //nolint:gosec // journaled by the batch.
					at = rw.NewPath
				}
			}
			if at == rw.NewPath {
				library = rw.target
			}
		}
		if at == "" {
			continue // It is gone, as was reported.
		}
		_, refusal, err := u.place(library, at)
		if err != nil {
			return err
		}
		var stale []string
		if refusal == nil {
			stale, refusal = u.restoreList(rw, at, &back, &stay)
		}
		switch {
		case refusal != nil:
			u.report(rw.OldPath, "its text still names the moved files: "+refusal.Error())
		case len(stale) > 0:
			u.report(rw.OldPath, "its text cannot name these files where they are now: "+strings.Join(stale, ", "))
		}
	}
	return nil
}

func (u *batchUndo) restoreList(rw listRewrite, at string, back, stay *tagwrite.MediaMoves) (stale []string, err error) {
	dir, err := openManagedDir(filepath.Dir(at))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	edit, err := tagwrite.RewriteList(dir, filepath.Base(at), func(text []byte) tagwrite.ListEdit {
		if textHash(text) == rw.Written {
			return tagwrite.EditList(rw.OrigBytes, rw.OldPath, at, stay)
		}
		return tagwrite.EditList(text, rw.NewPath, at, back)
	}, tagwrite.WriteOptions{PreserveTimestamps: true, Journal: &u.journal})
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New(undoGoneReason)
	}
	for _, path := range edit.Stale {
		stale = append(stale, filepath.Base(path))
	}
	return stale, err
}
