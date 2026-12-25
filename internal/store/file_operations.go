package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/filetemplate"
)

// Preview-first file organize / move / merge over Media files (ADR-0009 §5–6,
// ADR-0258), sharing the dry-run / batch-undo envelope with bulk edit.

// OrganizeCollisionPolicy controls how organize handles a target path that
// already exists on disk or collides with another planned move.
type OrganizeCollisionPolicy string

const (
	OrganizeCollisionFail          OrganizeCollisionPolicy = "fail"
	OrganizeCollisionSkip          OrganizeCollisionPolicy = "skip"
	OrganizeCollisionSuffix        OrganizeCollisionPolicy = "suffix"
	OrganizeCollisionTrashExisting OrganizeCollisionPolicy = "trash-existing"
)

// OrganizeOptions configures upgraded template-based organize operations.
type OrganizeOptions struct {
	Template        string
	TargetRoot      string
	KeepCurrentRoot bool // wins over TargetRoot
	CollisionPolicy OrganizeCollisionPolicy
	PruneEmptyDirs  bool
	MediaIDs        []MediaID
	Spec            *sdk.FileManagementSpec
	// InPlace renames each file within its current folder, using the last
	// segment of the rendered path.
	InPlace bool
}

// FileChange is one Media's path-move preview row.
type FileChange struct {
	MediaID       MediaID
	Title         string
	OldPath       string
	NewPath       string
	Companions    []string
	Conflict      bool
	ConflictMsg   string
	TrashExisting bool
}

type fileMoveCompanionState struct {
	OldPath string `json:"oldPath"`
	NewPath string `json:"newPath"`
	OldRel  string `json:"oldRel,omitempty"`
	NewRel  string `json:"newRel,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
}

// fileMoveItemState is the per-item journal snapshot for an organize/move: the
// path the file (and its companions) occupied before the move, restored on undo.
type companionRewriteState struct {
	OldPath   string `json:"oldPath"`
	OrigBytes []byte `json:"origBytes"`
	// NewPath is where the batch left a list of files, and Written the hash of
	// the text it wrote there. Both are empty for any other companion.
	NewPath string `json:"newPath,omitempty"`
	Written string `json:"written,omitempty"`
}

type fileMoveItemState struct {
	movedFileState
	OldPath           string                   `json:"oldPath"`
	NewPath           string                   `json:"newPath"`
	Companions        []fileMoveCompanionState `json:"companions,omitempty"`
	CompanionRewrites []companionRewriteState  `json:"companionRewrites,omitempty"`
	SourceLibraryID   LibraryID                `json:"sourceLibraryId,omitempty"`
	TargetLibraryID   LibraryID                `json:"targetLibraryId,omitempty"`
}

// mergeItemState is the per-item journal snapshot for a merge: the trashed
// member's id (restored from Trash on undo).
type mergeItemState struct {
	Trashed bool `json:"trashed"`
}

// OrganizePreview renders the template against every live, visible Media in one
// Library and returns the old→new path change-set (ADR-0009 §5 preview-first).
func (s *Store) OrganizePreview(ctx context.Context, libraryID LibraryID, template string, filter LibraryFilter) ([]FileChange, error) {
	return s.OrganizePreviewWithOptions(ctx, libraryID, OrganizeOptions{
		Template:        template,
		KeepCurrentRoot: true,
		CollisionPolicy: OrganizeCollisionFail,
	}, filter)
}

// OrganizePreviewWithOptions renders the template with full ADR-0258 options
// (multi-root preservation, collision policies, bounded 2-hop relations, tags,
// and companion sidecar resolution). Pure read; touches nothing on disk.
func (s *Store) OrganizePreviewWithOptions(ctx context.Context, libraryID LibraryID, opts OrganizeOptions, filter LibraryFilter) ([]FileChange, error) {
	opts, err := normalizeOrganizeOptions(opts)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return nil, err
	}
	if !visible {
		return []FileChange{}, nil
	}
	if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
		return nil, err
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return []FileChange{}, nil
	}
	plan, _, err := s.organizePlanWithOptionsLocked(ctx, s.catalogR, libraryID, opts, filter)
	if err != nil {
		return nil, err
	}
	return fileChangesFromPlan(plan), nil
}

// OrganizeApply moves each planned file to its templated path and journals the
// move as one undo-able batch.
func (s *Store) OrganizeApply(ctx context.Context, libraryID LibraryID, template string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	return s.OrganizeApplyWithOptions(ctx, libraryID, OrganizeOptions{
		Template:        template,
		KeepCurrentRoot: true,
		CollisionPolicy: OrganizeCollisionFail,
	}, filter, now)
}

// OrganizeApplyWithOptions applies an upgraded organize plan with companion
// coupling, collision policy enforcement, and optional journaled empty-dir
// pruning.
func (s *Store) OrganizeApplyWithOptions(ctx context.Context, libraryID LibraryID, opts OrganizeOptions, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	opts, err := normalizeOrganizeOptions(opts)
	if err != nil {
		return BulkOpBatch{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer release()

	if err := s.rejectEncryptedFileManagementTx(ctx, tx, libraryID); err != nil {
		return BulkOpBatch{}, err
	}

	roots, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if len(roots) == 0 {
		return BulkOpBatch{}, ValidationError("library has no roots")
	}
	plan, _, err := s.organizePlanWithOptionsLocked(ctx, tx, libraryID, opts, writePolicies(filter, live)...)
	if err != nil {
		return BulkOpBatch{}, err
	}
	for _, m := range plan {
		if m.conflict {
			return BulkOpBatch{}, ValidationError(m.conflictMsg)
		}
	}
	if len(plan) == 0 {
		return BulkOpBatch{ID: "", Kind: opKindOrganize, Affected: 0}, nil
	}

	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return BulkOpBatch{}, err
	}
	for _, m := range plan {
		if _, _, err := places.checkAction(libraryID, libraryID, FilePlanAction{
			Op: "move", SourcePath: m.oldPath, TargetPath: m.newPath, destRoot: m.destRoot,
		}); err != nil {
			return BulkOpBatch{}, err
		}
	}

	// Trash existing targets first when policy == trash-existing.
	type trashedExisting struct {
		originalPath string
		trashPath    string
		trashDir     string
		prior        []byte
		move         managedMove
	}
	var replaced []MediaID
	var trashedList []trashedExisting
	rollbackTrashed := func() {
		for i := len(trashedList) - 1; i >= 0; i-- {
			tr := trashedList[i]
			if err := executeManagedMove(tr.move, tr.trashPath, tr.originalPath); err == nil {
				_ = os.RemoveAll(tr.trashDir)
			}
		}
	}

	for _, m := range plan {
		if !m.trashExisting {
			continue
		}
		if err := checkPlannedFile("the file to replace", m.target.path, m.target.info); err != nil {
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		// The trash knows files by where they really are.
		displaced, ownErr := places.owner(libraryID, m.target.path)
		if ownErr != nil {
			rollbackTrashed()
			return BulkOpBatch{}, ownErr
		}
		existing, realRoot := displaced.real, places.roots[displaced.root].real
		trID, trErr := newManagedTrashID()
		if trErr != nil {
			rollbackTrashed()
			return BulkOpBatch{}, trErr
		}
		trRoot := managedTrashRoot(realRoot)
		if err := refuseManagedTrashAncestorSymlinks(trRoot); err != nil {
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		trDir := filepath.Join(trRoot, trID)
		trPath := filepath.Join(trDir, managedTrashEntryName)
		mv, prepErr := s.prepareManagedMove(existing, trPath)
		if prepErr != nil {
			rollbackTrashed()
			return BulkOpBatch{}, prepErr
		}
		if err := os.MkdirAll(trDir, 0o700); err != nil {
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		manifest := managedTrashManifest{
			ID:           trID,
			OriginalPath: existing,
			TrashPath:    trPath,
			Kind:         "file",
			DeletedAt:    now.UTC(),
		}
		if err := writeManagedTrashManifest(trDir, manifest); err != nil {
			_ = os.RemoveAll(trDir)
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		if err := executeManagedMove(mv, existing, trPath); err != nil {
			_ = os.RemoveAll(trDir)
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		trashedList = append(trashedList, trashedExisting{
			originalPath: existing,
			trashPath:    trPath,
			trashDir:     trDir,
			move:         mv,
		})
		foldCase := s.managedPathFoldsCase(existing)
		gone, err := managedMediaIDsTx(ctx, tx, places.spellings(displaced), "file", foldCase)
		if err == nil {
			for _, path := range places.spellings(displaced) {
				if err = markManagedMediaMissingTx(ctx, tx, path, "file", foldCase, now); err != nil {
					break
				}
			}
		}
		if err == nil {
			trashedList[len(trashedList)-1].prior, err = json.Marshal(pathItemTrashState{
				movedFileState: movedState(realRoot, existing, trPath), TrashID: trID, LibraryID: libraryID, Root: realRoot, Kind: "file",
				Companions: []managedTrashCompanion{},
			})
		}
		if err != nil {
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		replaced = append(replaced, gone...)
	}

	plan, err = s.prepareFileMoves(plan)
	if err != nil {
		rollbackTrashed()
		return BulkOpBatch{}, err
	}

	batchID, err := newBatchID()
	if err != nil {
		rollbackTrashed()
		return BulkOpBatch{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindOrganize, now); err != nil {
		rollbackTrashed()
		return BulkOpBatch{}, err
	}

	pathSeq := 0
	for _, tr := range trashedList {
		if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "trash", tr.originalPath, tr.trashPath, tr.prior); err != nil {
			rollbackTrashed()
			return BulkOpBatch{}, err
		}
		pathSeq++
	}

	moved, err := applyFileMovesTx(ctx, tx, batchID, plan, now)
	if err != nil {
		rollbackTrashed()
		return BulkOpBatch{}, err
	}

	var prunedDirs []string
	if opts.PruneEmptyDirs {
		prunedDirs = pruneEmptyDirsAfterMoves(plan[:moved])
		for _, dir := range prunedDirs {
			prior, err := json.Marshal(movedState(places.rootByName(dir), dir, ""))
			if err == nil {
				err = appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "rmdir", dir, "", prior)
			}
			if err != nil {
				recreateDirs(prunedDirs)
				rbErr := compensateFileMoves(err, plan[:moved])
				rollbackTrashed()
				return BulkOpBatch{}, rbErr
			}
			pathSeq++
		}
	}

	if err := s.commitLibraryWrite(tx, live); err != nil {
		recreateDirs(prunedDirs)
		rbErr := compensateFileMoves(err, plan[:moved])
		rollbackTrashed()
		return BulkOpBatch{}, rbErr
	}

	for _, item := range plan[:moved] {
		replaced = append(replaced, item.mediaID)
	}
	slices.Sort(replaced)
	for _, id := range slices.Compact(replaced) {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, id, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", id, "error", eventErr)
		}
	}
	return BulkOpBatch{ID: batchID, Kind: opKindOrganize, Affected: moved}, nil
}

// DuplicateMergeMembers returns the exact live Media set MergeApply would
// consider for keepID after library visibility has been applied.
func (s *Store) DuplicateMergeMembers(ctx context.Context, libraryID LibraryID, keepID MediaID, filter LibraryFilter) ([]MediaID, error) {
	if keepID == "" {
		return nil, ValidationError("keep media id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, ValidationError("unknown library")
	}
	members, err := duplicateClusterTx(ctx, s.catalogR, libraryID, keepID)
	if err != nil {
		return nil, err
	}
	seen, err := visibleLibraryWriteMedia(ctx, mediaReaders{catalog: s.catalogR}, members, filter, filter)
	if err != nil {
		return nil, err
	}
	members = slices.DeleteFunc(members, func(id MediaID) bool { _, ok := seen[id]; return !ok })
	if len(members) < 2 || !slices.Contains(members, keepID) {
		return nil, nil
	}
	return members, nil
}

// MergeApply resolves a duplicate cluster by keeping keepID and routing every
// other member of the cluster through the audited Trash path.
func (s *Store) MergeApply(ctx context.Context, libraryID LibraryID, keepID MediaID, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if keepID == "" {
		return BulkOpBatch{}, ValidationError("keep media id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}

	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
	}
	state, err := json.Marshal(mergeItemState{Trashed: true})
	if err != nil {
		return BulkOpBatch{}, err
	}

	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	libraries, err := loadLibraries(ctx, tx)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if !slices.ContainsFunc(libraries, func(library Library) bool {
		return library.ID == libraryID && libraryVisible(library, live)
	}) {
		return BulkOpBatch{}, ValidationError("unknown library")
	}
	members, err := duplicateClusterTx(ctx, tx, libraryID, keepID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if len(members) == 0 {
		return BulkOpBatch{}, ValidationError("keep media is not part of a duplicate cluster")
	}
	visible, err := visibleLibraryWriteMedia(ctx, mediaReaders{catalog: tx}, members, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if _, ok := visible[keepID]; !ok {
		return BulkOpBatch{}, errPlaneMediaNotFound
	}
	members = slices.DeleteFunc(members, func(id MediaID) bool {
		_, ok := visible[id]
		return !ok
	})
	if len(members) < 2 {
		return BulkOpBatch{}, ValidationError("keep media is not part of a duplicate cluster")
	}

	if err := insertBatchTx(ctx, tx, batchID, opKindMerge, now); err != nil {
		return BulkOpBatch{}, err
	}
	seq := 0
	trashed := make([]MediaID, 0, len(members))
	for _, member := range members {
		if member == keepID {
			continue
		}
		result, err := tx.ExecContext(ctx,
			`UPDATE media SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL`,
			timeToMillis(now.UTC()), member)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if err := appendBatchItemTx(ctx, tx, batchID, seq, member, state); err != nil {
			return BulkOpBatch{}, err
		}
		if affected, raErr := result.RowsAffected(); raErr == nil && affected > 0 {
			trashed = append(trashed, member)
		}
		seq++
	}
	if seq == 0 {
		return BulkOpBatch{ID: "", Kind: opKindMerge, Affected: 0}, tx.Rollback()
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return BulkOpBatch{}, err
	}
	deletePayload := mediaDeletedPayload(libraryID)
	for _, member := range trashed {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventDeleted, member, deletePayload, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventDeleted, "media", member, "error", eventErr)
		}
	}
	if len(trashed) > 0 {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, keepID, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", keepID, "error", eventErr)
		}
	}
	return BulkOpBatch{ID: batchID, Kind: opKindMerge, Affected: seq}, nil
}

// ---- undo item handlers (called from UndoBatch) ----

const errUndoMergedVersionText = "an item in this batch was later merged into another item as a Version; undo that merge first"

func undoMergeItemTx(ctx context.Context, tx *sql.Tx, item opBatchItem, now time.Time) (bool, error) {
	var state mergeItemState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return false, err
	}
	if !state.Trashed {
		return false, nil
	}
	if merged, err := mergedAsVersion(ctx, tx, item.MediaID); err != nil {
		return false, err
	} else if merged {
		return false, ValidationError(errUndoMergedVersionText)
	}
	return restoreMediaTx(ctx, tx, item.MediaID, now)
}

// ---- organize plan + disk move helpers ----

type organizeMove struct {
	mediaID       MediaID
	title         string
	oldPath       string
	newPath       string
	owningRoot    string
	destRoot      string
	move          managedMove
	companions    []companionMovePlan
	conflict      bool
	conflictMsg   string
	trashExisting bool
	// current and target are what oldPath and the wanted name reached on disk
	// when the plan was made. respells is set when both are one entry, so the
	// move only changes how its name is spelled.
	current  plannedEntry
	target   plannedEntry
	respells bool
	// refused says why the wanted name is no place for this file.
	refused string
}

func normalizeOrganizeOptions(opts OrganizeOptions) (OrganizeOptions, error) {
	opts.Template = strings.TrimSpace(opts.Template)
	if opts.Template == "" {
		return OrganizeOptions{}, ValidationError("organize template is required")
	}
	if opts.CollisionPolicy == "" {
		opts.CollisionPolicy = OrganizeCollisionFail
	}
	switch opts.CollisionPolicy {
	case OrganizeCollisionFail, OrganizeCollisionSkip, OrganizeCollisionSuffix, OrganizeCollisionTrashExisting:
	default:
		return OrganizeOptions{}, ValidationError("unknown organize collision policy: " + string(opts.CollisionPolicy))
	}
	if opts.TargetRoot == "" {
		opts.KeepCurrentRoot = true
	}
	return opts, nil
}

func fileChangesFromPlan(plan []organizeMove) []FileChange {
	changes := make([]FileChange, len(plan))
	for i, p := range plan {
		var compPaths []string
		for _, c := range p.companions {
			compPaths = append(compPaths, c.oldPath)
		}
		changes[i] = FileChange{
			MediaID:       p.mediaID,
			Title:         p.title,
			OldPath:       p.oldPath,
			NewPath:       p.newPath,
			Companions:    compPaths,
			Conflict:      p.conflict,
			ConflictMsg:   p.conflictMsg,
			TrashExisting: p.trashExisting,
		}
	}
	return changes
}

var legacyBareSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

var templateBuiltinNames = map[string]bool{
	"title": true, "sortTitle": true, "year": true,
	"versionLabel": true, "partOrdinal": true, "origStem": true,
	"mediaClass": true, "ext": true, "tags": true,
}

// parseOrganizeTemplate parses raw with sdk/filetemplate. Bare legacy media
// field placeholders like {collection} are normalized to {media.collection} so
// existing callers keep working alongside ADR-0258 syntax.
func parseOrganizeTemplate(raw string) (*filetemplate.Template, error) {
	if templateHasTraversal(raw) {
		return nil, ValidationError("organize template must not contain a \"..\" path segment")
	}
	if tmpl, err := filetemplate.Parse(raw); err == nil {
		return tmpl, nil
	}
	normalized := normalizeLegacyTemplateTokens(raw)
	tmpl, err := filetemplate.Parse(normalized)
	if err != nil {
		return nil, ValidationError(err.Error())
	}
	return tmpl, nil
}

func normalizeLegacyTemplateTokens(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	i := 0
	for i < len(raw) {
		if raw[i] != '{' {
			out.WriteByte(raw[i])
			i++
			continue
		}
		end := strings.IndexByte(raw[i:], '}')
		if end < 0 {
			out.WriteString(raw[i:])
			break
		}
		inner := raw[i+1 : i+end]
		if !templateBuiltinNames[inner] && legacyBareSlugRe.MatchString(inner) {
			out.WriteString("{media.")
			out.WriteString(inner)
			out.WriteByte('}')
		} else {
			out.WriteString(raw[i : i+end+1])
		}
		i += end + 1
	}
	return out.String()
}

func (s *Store) libraryVisibleLocked(ctx context.Context, libraryID LibraryID, filter LibraryFilter) (bool, error) {
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return false, err
	}
	for _, library := range libraries {
		if library.ID == libraryID && libraryVisible(library, filter) {
			return true, nil
		}
	}
	return false, nil
}

func duplicateClusterTx(ctx context.Context, catalog rowsQueryer, libraryID LibraryID, keepID MediaID) ([]MediaID, error) {
	rows, err := catalog.QueryContext(ctx, `
		SELECT DISTINCT m.id
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL AND f.oshash <> ''
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+`
		  AND f.oshash IN (
			SELECT g.oshash FROM media_file g
			WHERE g.media_id = ? AND g.missing_at_ms IS NULL AND g.oshash <> ''
		  )
		ORDER BY m.id
	`, libraryID, keepID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []MediaID
	keepPresent := false
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id == keepID {
			keepPresent = true
		}
		members = append(members, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !keepPresent || len(members) < 2 {
		return nil, nil
	}
	return members, nil
}

// organizePlanWithOptionsLocked names the files of a Library after opts, without
// those of the Media policies hide.
func (s *Store) organizePlanWithOptionsLocked(
	ctx context.Context,
	q catalogQueryer,
	libraryID LibraryID,
	opts OrganizeOptions,
	policies ...LibraryFilter,
) (plan, skipped []organizeMove, err error) {
	owner, familyScope, err := s.libraryFileManagementLocked(ctx, q, libraryID)
	if err != nil {
		return nil, nil, err
	}
	if opts.Spec == nil {
		opts.Spec = owner.Spec
	}
	chosenPresetID := ""
	if opts.Spec != nil {
		policy, err := s.loadLibraryFilePolicySQL(ctx, q, libraryID)
		if err != nil {
			return nil, nil, err
		}
		chosenPresetID = policy.PresetID
	}
	naming, err := newOrganizeNaming(opts.Spec, chosenPresetID, opts.Template, opts.InPlace)
	if err != nil {
		return nil, nil, err
	}

	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	hidden, err := s.hiddenLibraryMedia(ctx, q, places, libraryID, policies...)
	if err != nil {
		return nil, nil, err
	}
	targetRoot := -1
	if opts.TargetRoot != "" && !opts.KeepCurrentRoot {
		if targetRoot = places.savedRoot(libraryID, opts.TargetRoot); targetRoot < 0 {
			return nil, nil, ValidationError("organize target root is not a visible root of this library")
		}
	}

	needRel := false
	needRel2 := false
	needTags := false
	for _, tok := range naming.tokens() {
		switch tok.Kind {
		case filetemplate.TokenRelation:
			needRel = true
			if tok.Rel2 != "" {
				needRel2 = true
			}
		case filetemplate.TokenTags, filetemplate.TokenTagFirst:
			needTags = true
		}
	}

	var idFilter map[MediaID]bool
	if len(opts.MediaIDs) > 0 {
		idFilter = make(map[MediaID]bool, len(opts.MediaIDs))
		for _, id := range opts.MediaIDs {
			idFilter[id] = true
		}
	}

	rows, err := q.QueryContext(ctx, `
		SELECT m.id, m.title, COALESCE(ms.sort_title, ''), COALESCE(m.year, 0), m.media_class,
		       f.path, f.version_label, f.part_ordinal, f.part_role
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		LEFT JOIN media_sort_title ms ON ms.media_id = m.id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
		ORDER BY m.id, f.version_label, f.part_ordinal, f.path
	`, libraryID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	type mediaFileRow struct {
		id           MediaID
		title        string
		sortTitle    string
		year         int
		mediaClass   string
		oldPath      string
		versionLabel string
		partOrdinal  int
		partRole     string
	}
	type version struct {
		id    MediaID
		label string
	}
	// Copies of one part share its ordinal.
	partOrdinals := map[version]map[int]bool{}
	var fileRows []mediaFileRow
	for rows.Next() {
		var r mediaFileRow
		if err := rows.Scan(&r.id, &r.title, &r.sortTitle, &r.year, &r.mediaClass, &r.oldPath, &r.versionLabel, &r.partOrdinal, &r.partRole); err != nil {
			return nil, nil, err
		}
		if hidden.ids[r.id] || idFilter != nil && !idFilter[r.id] {
			continue
		}
		if r.partRole == "" {
			v := version{r.id, r.versionLabel}
			if partOrdinals[v] == nil {
				partOrdinals[v] = map[int]bool{}
			}
			partOrdinals[v][r.partOrdinal] = true
		}
		fileRows = append(fileRows, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	// Cache per-Media fields/relations/tags so multi-version/part Media don't re-query.
	type mediaMeta struct {
		fields    map[string]string
		relations map[string]filetemplate.RelationValue
		tags      []string
	}
	metaCache := make(map[MediaID]mediaMeta)

	paths := s.newPlanPaths()
	names := newPlannedNames()
	plannedTargets := names.targets
	// Name every file first. One that keeps its path holds it whatever the row
	// order, so no other file is planned onto it.
	holders := make(map[string]int)
	hold := func(path string, id MediaID) {
		key := paths.key(path)
		holders[key]++
		plannedTargets[key] = id
	}
	moves := make([]organizeMove, 0, len(fileRows))

	for _, r := range fileRows {
		meta, ok := metaCache[r.id]
		if !ok {
			fields, fErr := s.mediaFieldsSQL(ctx, r.id)
			if fErr != nil {
				return nil, nil, fErr
			}
			fMap := make(map[string]string, len(fields))
			for _, f := range fields {
				fMap[f.Name] = fieldDisplayValue(f)
			}
			var rels map[string]filetemplate.RelationValue
			if needRel {
				rels, fErr = loadMediaTemplateRelationsSQL(ctx, q, r.id, needRel2)
				if fErr != nil {
					return nil, nil, fErr
				}
			}
			var tags []string
			if needTags {
				tags, fErr = loadMediaTemplateTagsSQL(ctx, q, r.id)
				if fErr != nil {
					return nil, nil, fErr
				}
			}
			meta = mediaMeta{fields: fMap, relations: rels, tags: tags}
			metaCache[r.id] = meta
		}

		base := filepath.Base(r.oldPath)
		ext := filepath.Ext(base)
		origStem := strings.TrimSuffix(base, ext)
		yearStr := ""
		if r.year > 0 {
			yearStr = strconv.Itoa(r.year)
		}
		// Ordinals count from 0 and names from 1. The only part of a version
		// needs no number.
		partNumber := 0
		switch {
		case r.partRole != "":
			partNumber = r.partOrdinal
		case r.partOrdinal > 0 || len(partOrdinals[version{r.id, r.versionLabel}]) > 1:
			partNumber = r.partOrdinal + 1
		}
		partStr := ""
		if partNumber > 0 {
			partStr = strconv.Itoa(partNumber)
		}
		sortTitle := r.sortTitle
		if sortTitle == "" {
			sortTitle = r.title
		}

		rel, skip := naming.render(filetemplate.Context{
			Title:        r.title,
			SortTitle:    sortTitle,
			Year:         yearStr,
			VersionLabel: r.versionLabel,
			PartOrdinal:  partStr,
			OrigStem:     origStem,
			MediaClass:   r.mediaClass,
			Ext:          strings.TrimPrefix(ext, "."),
			MediaFields:  meta.fields,
			Relations:    meta.relations,
			Tags:         meta.tags,
		})
		keep := organizeMove{mediaID: r.id, title: r.title, oldPath: r.oldPath, newPath: r.oldPath}
		if skip {
			keep.conflictMsg = fileSkipReason
			hold(r.oldPath, r.id)
			skipped = append(skipped, keep)
			continue
		}
		if rel == "" {
			hold(r.oldPath, r.id)
			continue
		}

		own, ownErr := places.owner(libraryID, r.oldPath)
		if ownErr != nil {
			keep.conflictMsg = ownErr.Error()
			hold(r.oldPath, r.id)
			skipped = append(skipped, keep)
			continue
		}
		owningRoot := own.spelled
		destRoot := owningRoot
		if targetRoot >= 0 && !places.sameRoot(targetRoot, own.root) {
			destRoot = places.roots[targetRoot].saved
		}
		relSlash := rel
		if ext != "" && !strings.HasSuffix(strings.ToLower(relSlash), strings.ToLower(ext)) {
			relSlash += ext
		}
		newPath := filepath.Join(destRoot, filepath.FromSlash(relSlash))
		if opts.InPlace {
			destRoot = owningRoot
			newPath = filepath.Join(filepath.Dir(r.oldPath), filepath.Base(newPath))
		}
		if _, refusal := places.inRoot(libraryID, destRoot, newPath); refusal != nil {
			hold(r.oldPath, r.id)
			keep.newPath, keep.refused = newPath, refusal.Error()
			moves = append(moves, keep)
			continue
		}
		newPath = paths.spell(destRoot, newPath)
		current, err := paths.onDisk(owningRoot, r.oldPath)
		if err != nil {
			return nil, nil, err
		}
		if sameName(newPath, r.oldPath) || sameName(newPath, current.path) {
			hold(r.oldPath, r.id)
			continue
		}
		// A preset's name must read back as the same item. A template written by
		// hand is the operator's own choice.
		if naming.preset != nil && owner.ParsePath != nil {
			parse := func(path string) (sdk.ParsedMedia, bool) { return owner.ParsePath(path, familyScope) }
			part := partNumber
			if r.partRole != "" {
				part = 0
			}
			if !nameKeepsIdentity(parse, r.oldPath, newPath, meta.fields, part) {
				keep.conflictMsg = fileMisreadReason
				hold(r.oldPath, r.id)
				skipped = append(skipped, keep)
				continue
			}
		}
		target, err := paths.onDisk(destRoot, newPath)
		if err != nil {
			return nil, nil, err
		}
		// A file changing only the spelling of its own name already holds it.
		respells := target.is(current)
		if respells {
			hold(r.oldPath, r.id)
		}
		moves = append(moves, organizeMove{
			mediaID:    r.id,
			title:      r.title,
			oldPath:    r.oldPath,
			newPath:    newPath,
			owningRoot: owningRoot,
			destRoot:   destRoot,
			current:    current,
			target:     target,
			respells:   respells,
		})
	}

	moving := make(map[string]bool, len(moves))
	units := make([]FileUnit, len(moves))
	folders := s.newUnitFolders(q, libraryID, opts.Spec, owner.InteractiveSidecars, true)
	hidden.folders = folders
	for i, m := range moves {
		if m.refused != "" {
			continue
		}
		units[i], err = folders.resolve(ctx, m.oldPath)
		if err != nil {
			return nil, nil, err
		}
		if err := hidden.leaveShared(ctx, &units[i]); err != nil {
			return nil, nil, err
		}
		moving[paths.key(m.oldPath)] = true
		for _, c := range units[i].Companions {
			moving[paths.key(c.Path)] = true
		}
	}
	plan = make([]organizeMove, 0, len(moves))
	for i, m := range moves {
		if m.refused != "" {
			if opts.CollisionPolicy == OrganizeCollisionSkip {
				skipped = append(skipped, m.keptInPlace(m.refused))
			} else {
				m.conflict, m.conflictMsg = true, m.refused
				plan = append(plan, m)
			}
			continue
		}
		// Collision detection: intra-batch (including intra-media multi-version/part)
		// and existing on-disk targets.
		key := paths.key(m.newPath)
		batchOwner, inBatch := plannedTargets[key]
		if m.respells {
			inBatch = holders[key] > 1
		}
		onDisk := m.target.info != nil && !m.respells

		conflictMsg := ""
		if inBatch || onDisk {
			switch opts.CollisionPolicy {
			case OrganizeCollisionSkip:
				skipped = append(skipped, m.keptInPlace(fileTargetTakenReason+m.newPath))
				hold(m.oldPath, m.mediaID)
				continue
			case OrganizeCollisionSuffix:
				// An earlier plan already gave it a free suffix.
				if isSuffixedFrom(m.current.path, m.newPath) {
					hold(m.oldPath, m.mediaID)
					continue
				}
				suffixed, ok := findFreeSuffixedPath(m.newPath, paths.key, plannedTargets)
				if !ok {
					conflictMsg = "could not allocate unique suffixed path for " + m.newPath
				} else {
					m.newPath = suffixed
					key = paths.key(suffixed)
				}
			case OrganizeCollisionTrashExisting:
				refused := hidden.refuse(ctx, m.target.path)
				if refused != nil && !errors.Is(refused, errPlaneMediaNotFound) {
					return nil, nil, refused
				}
				switch {
				case inBatch && batchOwner == m.mediaID:
					conflictMsg = "intra-media version/part collision at " + m.newPath
				case inBatch:
					conflictMsg = "multiple media items target the same path: " + m.newPath
				case moving[key] || moving[paths.key(m.target.path)]:
					// Trashing it would lose a file this plan is renaming.
					conflictMsg = "organize target is the current path of a file this plan moves: " + m.newPath
				case refused != nil:
					conflictMsg = "organize target already exists: " + m.newPath
				case !m.target.certain || !m.target.info.Mode().IsRegular():
					conflictMsg = "organize target exists and cannot be identified as a file to trash: " + m.newPath
				default:
					if _, held := plannedTargets[paths.key(m.target.path)]; held {
						conflictMsg = "multiple media items target the same path: " + m.newPath
					} else {
						m.trashExisting = true
					}
				}
			default: // OrganizeCollisionFail
				switch {
				case inBatch && batchOwner == m.mediaID:
					conflictMsg = "intra-media version/part collision at " + m.newPath
				case inBatch:
					conflictMsg = "multiple media items target the same path: " + m.newPath
				default:
					conflictMsg = "organize target already exists: " + m.newPath
				}
			}
		}

		companions, problem, err := paths.planCompanions(units[i], m.newPath, m.owningRoot, m.destRoot, names)
		if err != nil {
			return nil, nil, err
		}
		if conflictMsg == "" && problem != "" {
			if opts.CollisionPolicy == OrganizeCollisionSkip {
				skipped = append(skipped, m.keptInPlace(problem+"; it keeps its current name"))
				if !m.respells {
					hold(m.oldPath, m.mediaID)
				}
				continue
			}
			conflictMsg = problem
			m.trashExisting = false
		}
		plannedTargets[key] = m.mediaID
		paths.claim(companions, m.mediaID, names, conflictMsg == "")

		m.companions = companions
		m.conflict = conflictMsg != ""
		m.conflictMsg = conflictMsg
		plan = append(plan, m)
	}
	return plan, skipped, nil
}

// keptInPlace is the skipped row of a file that stays where it is.
func (m organizeMove) keptInPlace(reason string) organizeMove {
	return organizeMove{mediaID: m.mediaID, title: m.title, oldPath: m.oldPath, newPath: m.oldPath, conflictMsg: reason}
}

func findFreeSuffixedPath(target string, key func(string) string, planned map[string]MediaID) (string, bool) {
	dir := filepath.Dir(target)
	base := filepath.Base(target)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 2; i <= 1000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, exists := planned[key(cand)]; exists {
			continue
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, true
		}
	}
	return "", false
}

// loadMediaTemplateRelationsSQL loads bounded 1-hop (and optional 2-hop)
// entity relations for a Media item into filetemplate.RelationValue.
func loadMediaTemplateRelationsSQL(ctx context.Context, q rowsQueryer, mediaID MediaID, includeSecondHop bool) (map[string]filetemplate.RelationValue, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT er.relation, e.id, e.title, COALESCE(er.attributes, '')
		FROM entity_relation er
		JOIN entity e ON e.id = er.from_entity_id
		WHERE er.to_media_id = ?
		ORDER BY COALESCE(er.sort_order, 0), e.id
	`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type hop1Row struct {
		relation string
		entityID EntityID
		title    string
		attrsRaw string
	}
	var hop1 []hop1Row
	seenRel := map[string]bool{}
	for rows.Next() {
		var r hop1Row
		if err := rows.Scan(&r.relation, &r.entityID, &r.title, &r.attrsRaw); err != nil {
			return nil, err
		}
		if seenRel[r.relation] {
			continue
		}
		seenRel[r.relation] = true
		hop1 = append(hop1, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(hop1) == 0 {
		return nil, nil
	}

	out := make(map[string]filetemplate.RelationValue, len(hop1))
	for _, r := range hop1 {
		fields, err := loadEntityFieldDisplayMapSQL(ctx, q, r.entityID)
		if err != nil {
			return nil, err
		}
		rv := filetemplate.RelationValue{
			Title:  r.title,
			Fields: fields,
			Attrs:  parseRelationAttrsMap(r.attrsRaw),
		}
		if includeSecondHop {
			hop2, err := loadSecondHopRelationsSQL(ctx, q, r.entityID)
			if err != nil {
				return nil, err
			}
			rv.Relations = hop2
		}
		out[r.relation] = rv
	}
	return out, nil
}

func loadSecondHopRelationsSQL(ctx context.Context, q rowsQueryer, entityID EntityID) (map[string]filetemplate.RelationValue, error) {
	// Keep incoming matches first for existing templates. The first-hop
	// entity can also point to its parent through an outgoing relation.
	rows, err := q.QueryContext(ctx, `
		WITH neighbors AS (
			SELECT relation, from_entity_id AS neighbor, attributes, sort_order, 0 AS direction
			FROM entity_relation WHERE to_entity_id = ?1
			UNION ALL
			SELECT relation, to_entity_id, attributes, sort_order, 1
			FROM entity_relation WHERE from_entity_id = ?1 AND to_entity_id IS NOT NULL
		)
		SELECT n.relation, e.id, e.title, COALESCE(n.attributes, '')
		FROM neighbors n JOIN entity e ON e.id = n.neighbor
		ORDER BY n.direction, COALESCE(n.sort_order, 0), e.id
	`, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]filetemplate.RelationValue{}
	ids := map[string]EntityID{}
	for rows.Next() {
		var rel, title, attrsRaw string
		var id EntityID
		if err := rows.Scan(&rel, &id, &title, &attrsRaw); err != nil {
			return nil, err
		}
		if _, exists := out[rel]; exists {
			continue
		}
		out[rel] = filetemplate.RelationValue{
			Title: title,
			Attrs: parseRelationAttrsMap(attrsRaw),
		}
		ids[rel] = id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	for rel, id := range ids {
		value := out[rel]
		if value.Fields, err = loadEntityFieldDisplayMapSQL(ctx, q, id); err != nil {
			return nil, err
		}
		out[rel] = value
	}
	return out, nil
}

func loadEntityFieldDisplayMapSQL(ctx context.Context, q rowsQueryer, entityID EntityID) (map[string]string, error) {
	out := map[string]string{}
	// Text fields
	if rows, err := q.QueryContext(ctx, `SELECT field, value FROM entity_field_text WHERE entity_id = ?`, entityID); err == nil {
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err == nil {
				out[k] = v
			}
		}
		_ = rows.Close()
	}
	// Int fields
	if rows, err := q.QueryContext(ctx, `SELECT field, field_type, value FROM entity_field_int WHERE entity_id = ?`, entityID); err == nil {
		for rows.Next() {
			var k, ft string
			var v int64
			if err := rows.Scan(&k, &ft, &v); err == nil {
				if ft == string(EntityFieldFlag) {
					if v != 0 {
						out[k] = "true"
					} else {
						out[k] = "false"
					}
				} else {
					out[k] = strconv.FormatInt(v, 10)
				}
			}
		}
		_ = rows.Close()
	}
	// Real fields
	if rows, err := q.QueryContext(ctx, `SELECT field, value FROM entity_field_real WHERE entity_id = ?`, entityID); err == nil {
		for rows.Next() {
			var k string
			var v float64
			if err := rows.Scan(&k, &v); err == nil {
				out[k] = strconv.FormatFloat(v, 'f', -1, 64)
			}
		}
		_ = rows.Close()
	}
	// Date fields
	if rows, err := q.QueryContext(ctx, `SELECT field, value_ms FROM entity_field_date WHERE entity_id = ?`, entityID); err == nil {
		for rows.Next() {
			var k string
			var ms int64
			if err := rows.Scan(&k, &ms); err == nil {
				out[k] = millisToTime(ms).UTC().Format("2006-01-02")
			}
		}
		_ = rows.Close()
	}
	return out, nil
}

func parseRelationAttrsMap(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			out[k] = tv
		case float64:
			out[k] = strconv.FormatFloat(tv, 'f', -1, 64)
		case bool:
			out[k] = strconv.FormatBool(tv)
		default:
			if v != nil {
				out[k] = fmt.Sprint(v)
			}
		}
	}
	return out
}

func loadMediaTemplateTagsSQL(ctx context.Context, q rowsQueryer, mediaID MediaID) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT t.name
		FROM media_tag mt
		JOIN tag t ON t.id = mt.tag_id
		WHERE mt.media_id = ? AND t.trashed_at_ms IS NULL
		ORDER BY t.name
	`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tags = append(tags, name)
	}
	return tags, rows.Err()
}

// applyFileMovesTx performs each planned move (and its companions) on disk and
// repoints media_file.path, subscription_seen_entry.path, and
// media_file_sidecar_caption.rel_path, journaling the prior state.
//
// After each disk move confirms the target path did not exist on disk, any
// stale live media_file row still occupying newPath is marked missing unless it
// belongs to this batch (so chained renames that free and reuse a path never
// mark a moving sibling missing).
func applyFileMovesTx(ctx context.Context, tx *sql.Tx, batchID string, plan []organizeMove, now time.Time) (int, error) {
	batchFingerprints := make(map[string]bool, len(plan))
	for _, m := range plan {
		rows, err := managedMediaRows(ctx, tx, m.oldPath, "file", false, `missing_at_ms IS NULL AND media_id = ?`, m.mediaID)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			batchFingerprints[row.fingerprint] = true
		}
	}
	seq := 0
	for _, m := range plan {
		if err := executeManagedMove(m.move, m.oldPath, m.newPath); err != nil {
			return 0, compensateFileMoves(err, plan[:seq])
		}
		movedComps := 0
		var renamedRels [][2]string
		for _, c := range m.companions {
			if err := executeManagedMove(c.move, c.oldPath, c.newPath); err != nil {
				for j := movedComps - 1; j >= 0; j-- {
					_ = executeManagedMove(m.companions[j].move, m.companions[j].newPath, m.companions[j].oldPath)
				}
				_ = executeManagedMove(m.move, m.newPath, m.oldPath)
				return 0, compensateFileMoves(err, plan[:seq])
			}
			movedComps++
			if c.oldRel != c.newRel && c.oldRel != "" && c.newRel != "" {
				renamedRels = append(renamedRels, [2]string{c.oldRel, c.newRel})
			}
		}
		if err := markStaleManagedMediaMissingTx(ctx, tx, m.newPath, "file", false, now, batchFingerprints); err != nil {
			return 0, compensateFileMoves(err, plan[:seq+1])
		}
		if err := repointMediaFileTx(ctx, tx, m.mediaID, m.oldPath, m.newPath); err != nil {
			return 0, compensateFileMoves(err, plan[:seq+1])
		}
		if len(renamedRels) > 0 {
			if err := updateSidecarCaptionRelPathsTx(ctx, tx, m.newPath, renamedRels); err != nil {
				return 0, compensateFileMoves(err, plan[:seq+1])
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subscription_seen_entry SET path = ? WHERE path = ?`,
			m.newPath, m.oldPath); err != nil {
			return 0, compensateFileMoves(err, plan[:seq+1])
		}
		compStates := make([]fileMoveCompanionState, 0, len(m.companions))
		for _, c := range m.companions {
			compStates = append(compStates, fileMoveCompanionState{
				OldPath: c.oldPath,
				NewPath: c.newPath,
				OldRel:  c.oldRel,
				NewRel:  c.newRel,
				Stamp:   movedStamp(c.newPath),
			})
		}
		state, err := json.Marshal(fileMoveItemState{
			movedFileState: movedState(m.owningRoot, m.oldPath, m.newPath),
			OldPath:        m.oldPath,
			NewPath:        m.newPath,
			Companions:     compStates,
		})
		if err != nil {
			return 0, compensateFileMoves(err, plan[:seq+1])
		}
		if err := appendBatchItemTx(ctx, tx, batchID, seq, m.mediaID, state); err != nil {
			return 0, compensateFileMoves(err, plan[:seq+1])
		}
		seq++
	}
	return seq, nil
}

// revertFileMoves moves completed moves (and their companions) back in reverse order.
func revertFileMoves(done []organizeMove) error {
	var joined error
	for i := len(done) - 1; i >= 0; i-- {
		m := done[i]
		for j := len(m.companions) - 1; j >= 0; j-- {
			c := m.companions[j]
			if err := executeManagedMove(c.move, c.newPath, c.oldPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				joined = errors.Join(joined, fmt.Errorf("compensate companion move %q -> %q: %w", c.newPath, c.oldPath, err))
			}
		}
		if err := executeManagedMove(m.move, m.newPath, m.oldPath); err != nil {
			joined = errors.Join(joined, fmt.Errorf("compensate file move %q -> %q: %w", m.newPath, m.oldPath, err))
		}
	}
	return joined
}

func compensateFileMoves(cause error, done []organizeMove) error {
	return errors.Join(cause, revertFileMoves(done))
}

func (s *Store) prepareFileMoves(plan []organizeMove) ([]organizeMove, error) {
	prepared := append([]organizeMove(nil), plan...)
	for i := range prepared {
		move, err := s.prepareManagedMove(prepared[i].oldPath, prepared[i].newPath)
		if err != nil {
			return nil, err
		}
		prepared[i].move = move
		for j := range prepared[i].companions {
			c := &prepared[i].companions[j]
			cmv, err := s.prepareManagedMove(c.oldPath, c.newPath)
			if err != nil {
				return nil, err
			}
			c.move = cmv
		}
	}
	return prepared, nil
}

// pruneEmptyDirsAfterMoves walks upward from each vacated source directory
// strictly inside its owning root, removing empty directories and returning
// the list of removed directories in removal order (deepest first).
func pruneEmptyDirsAfterMoves(done []organizeMove) []string {
	var removed []string
	seen := map[string]bool{}
	for _, m := range done {
		root := filepath.Clean(m.owningRoot)
		if root == "" || root == "." {
			continue
		}
		dir := filepath.Clean(filepath.Dir(m.oldPath))
		for dir != root && dir != "." && dir != string(filepath.Separator) && pathWithinRoot(root, dir) {
			if isManagedTrashInternal(root, dir) || filepath.Base(dir) == managedFileTrashDir {
				break
			}
			if seen[dir] {
				dir = filepath.Dir(dir)
				continue
			}
			parent := filepath.Dir(dir)
			base := filepath.Base(dir)
			if parent == dir || base == "" || base == "." {
				break
			}
			parentRoot, oErr := openManagedDir(parent)
			if oErr != nil {
				break
			}
			if pErr := managedParentsAreDirectories(parentRoot, base); pErr != nil {
				_ = parentRoot.Close()
				break
			}
			df, dErr := parentRoot.Open(base)
			if dErr != nil {
				_ = parentRoot.Close()
				break
			}
			entries, rErr := df.ReadDir(1)
			_ = df.Close()
			if (rErr != nil && !errors.Is(rErr, io.EOF)) || len(entries) != 0 {
				_ = parentRoot.Close()
				break
			}
			if rmErr := parentRoot.Remove(base); rmErr != nil {
				_ = parentRoot.Close()
				break
			}
			_ = parentRoot.Close()
			seen[dir] = true
			removed = append(removed, dir)
			dir = parent
		}
	}
	return removed
}

func recreateDirs(dirs []string) {
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.MkdirAll(dirs[i], 0o750)
	}
}

// fieldDisplayValue renders a field value to a string for template substitution.
func fieldDisplayValue(f MediaField) string {
	switch f.Type {
	case EntityFieldText, EntityFieldURL:
		return f.Text
	case EntityFieldNumber:
		return strconv.FormatFloat(f.Number, 'f', -1, 64)
	case EntityFieldFlag:
		if f.Flag {
			return "true"
		}
		return "false"
	case EntityFieldDate:
		return f.Date.UTC().Format("2006-01-02")
	}
	return ""
}

func templateHasTraversal(template string) bool {
	for _, seg := range strings.FieldsFunc(filepath.ToSlash(template), func(r rune) bool { return r == '/' }) {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}
