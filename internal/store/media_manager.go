package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

const (
	folderMetadataConfigPrefix = "folder.metadata:"
	folderArtworkDirName       = "folder-artwork"
	maxMediaManagerTreeDepth   = 5
	mediaManagerItemsDefault   = 100
	mediaManagerItemsMax       = 500
)

var (
	companionCaptionExts = map[string]bool{
		".srt": true,
		".vtt": true,
		".ass": true,
	}
	companionArtworkSuffixes = []string{"-poster", "-fanart"}
	companionImageExts       = map[string]bool{
		".jpg":  true,
		".jpeg": true,
		".png":  true,
		".webp": true,
		".tbn":  true,
	}
)

// FolderMetadata holds operator-supplied folder-level metadata and cover-image
// overrides stored in server_config keyed by Library ID and relative path.
type FolderMetadata struct {
	LibraryID    LibraryID `json:"libraryID"`
	Path         string    `json:"path"`
	RelativePath string    `json:"relativePath"`
	Title        string    `json:"title,omitempty"`
	SortTitle    string    `json:"sortTitle,omitempty"`
	Summary      string    `json:"summary,omitempty"`
	Year         int       `json:"year,omitempty"`
	Tags         []string  `json:"tags,omitempty"`
	FieldLocks   []string  `json:"fieldLocks,omitempty"`
	CoverToken   string    `json:"coverToken,omitempty"`
	CoverURL     string    `json:"coverURL,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt,omitempty"`
}

// FolderMetadataPatch updates folder-level metadata; nil fields keep existing values.
type FolderMetadataPatch struct {
	Title      *string
	SortTitle  *string
	Summary    *string
	Year       *int
	Tags       *[]string
	FieldLocks *[]string
}

// ManagedFolderNode is one folder node in a Library's Media Manager tree with
// catalog item, unmatched, and missing-artwork counts plus optional metadata.
type ManagedFolderNode struct {
	Name                string              `json:"name"`
	Path                string              `json:"path"`
	RelativePath        string              `json:"relativePath"`
	Size                int64               `json:"size"`
	ModifiedAt          time.Time           `json:"modifiedAt"`
	ItemCount           int                 `json:"itemCount"`
	UnmatchedCount      int                 `json:"unmatchedCount"`
	MissingArtworkCount int                 `json:"missingArtworkCount"`
	Metadata            *FolderMetadata     `json:"metadata,omitempty"`
	Children            []ManagedFolderNode `json:"children,omitempty"`
}

// MediaManagerItemQuery filters Media rows for the Media Manager center pane.
type MediaManagerItemQuery struct {
	LibraryID         LibraryID
	FolderPath        string
	IncludeSubfolders bool
	Filter            string // "all", "unmatched", "missing-artwork", "trash"
	Search            string
	Limit             int
	Offset            int
}

// MediaManagerItem is one Media row projected for the Media Manager workspace.
type MediaManagerItem struct {
	ID             MediaID
	LibraryID      LibraryID
	Title          string
	SortTitle      string
	Year           int
	Summary        string
	Kind           string
	MediaClass     MediaClass
	FilePath       string
	FileName       string
	FolderPath     string
	SizeBytes      int64
	Unmatched      bool
	MissingArtwork bool
	TrashedAt      *time.Time
	Tags           []Tag
	LockedFields   []string
}

// MediaManagerItemsResult holds one page of Media Manager items.
type MediaManagerItemsResult struct {
	Total int
	Items []MediaManagerItem
}

// ManagedMovePlanItem describes one file or folder relocation in a dry-run or
// committed move (primary media, folder, or companion sidecar).
type ManagedMovePlanItem struct {
	SourcePath      string `json:"sourcePath"`
	DestinationPath string `json:"destinationPath"`
	Kind            string `json:"kind"` // "file", "folder", "sidecar"
	MediaID         string `json:"mediaID,omitempty"`
	Conflict        bool   `json:"conflict"`
	ConflictReason  string `json:"conflictReason,omitempty"`
}

// ManagedMovePlan is the dry-run or execution plan for moving media + sidecars.
type ManagedMovePlan struct {
	SourceLibraryID      LibraryID             `json:"sourceLibraryID"`
	DestinationLibraryID LibraryID             `json:"destinationLibraryID"`
	DestinationFolder    string                `json:"destinationFolder"`
	Items                []ManagedMovePlanItem `json:"items"`
	SidecarCount         int                   `json:"sidecarCount"`
	HasConflicts         bool                  `json:"hasConflicts"`
}

// ManagedMoveResult summarizes a committed move operation.
type ManagedMoveResult struct {
	MovedCount   int                   `json:"movedCount"`
	SidecarCount int                   `json:"sidecarCount"`
	Items        []ManagedMovePlanItem `json:"items"`
}

func folderArtworkServeURL(libraryID LibraryID, token string) string {
	if libraryID == "" || token == "" {
		return ""
	}
	return "/api/media/folder-artwork/" + string(libraryID) + "/" + token
}

func folderMetadataConfigKey(libraryID LibraryID) string {
	return folderMetadataConfigPrefix + string(libraryID)
}

// MediaManagerFolderTree lists a Library's directory tree (strictly contained
// inside the Library's visible roots) annotated with recursive item, unmatched,
// and missing-artwork counts plus any folder metadata overrides.
func (s *Store) MediaManagerFolderTree(ctx context.Context, libraryID LibraryID, root string, depth int, filter LibraryFilter) (ManagedFolderNode, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedFolderNode{}, err
	}
	library, visible, err := s.healthLibraryLocked(ctx, libraryID, filter)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	if !visible {
		return ManagedFolderNode{}, ValidationError("unknown library")
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	if len(roots) == 0 {
		return ManagedFolderNode{}, ValidationError("library has no roots")
	}
	depth = clampMediaManagerDepth(depth)
	stats, err := s.folderMediaStatsLocked(ctx, library, filter)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	hidden, err := s.hiddenTreeLocked(ctx, library, filter)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	metaMap, err := s.loadLibraryFolderMetadataLocked(ctx, libraryID)
	if err != nil {
		return ManagedFolderNode{}, err
	}

	canonicalRoots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	aliasesByRoot := make(map[string]managedRootAliases, len(canonicalRoots))
	for _, cr := range canonicalRoots {
		aliases, aliasErr := s.managedRootAliasesLocked(ctx, libraryID, cr)
		if aliasErr != nil {
			return ManagedFolderNode{}, aliasErr
		}
		aliasesByRoot[cr] = aliases
	}

	if strings.TrimSpace(root) == "" {
		children := make([]ManagedFolderNode, 0, len(canonicalRoots))
		totalItems, totalUnmatched, totalMissing := 0, 0, 0
		for _, cr := range canonicalRoots {
			node, buildErr := buildManagedFolderNode(cr, cr, aliasesByRoot[cr], max(0, depth-1), stats, metaMap, hidden)
			if buildErr != nil {
				if errors.Is(buildErr, os.ErrNotExist) {
					continue
				}
				return ManagedFolderNode{}, buildErr
			}
			totalItems += node.ItemCount
			totalUnmatched += node.UnmatchedCount
			totalMissing += node.MissingArtworkCount
			children = append(children, node)
		}
		return ManagedFolderNode{
			Name:                library.Title,
			Path:                "",
			RelativePath:        "",
			ItemCount:           totalItems,
			UnmatchedCount:      totalUnmatched,
			MissingArtworkCount: totalMissing,
			Children:            children,
		}, nil
	}

	selected, rootOK, err := hidden.containedVisible(root, roots)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	if !rootOK {
		return ManagedFolderNode{}, ValidationError("folder is outside the library roots")
	}
	matchingRoot := ""
	for _, cr := range canonicalRoots {
		if pathWithinRoot(cr, selected) {
			matchingRoot = cr
			break
		}
	}
	if matchingRoot == "" {
		return ManagedFolderNode{}, ValidationError("folder is outside the library roots")
	}
	if hidden.limited() && !isFolder(selected) {
		return ManagedFolderNode{}, os.ErrNotExist // It may belong to hidden Media.
	}
	return buildManagedFolderNode(selected, matchingRoot, aliasesByRoot[matchingRoot], depth, stats, metaMap, hidden)
}

func clampMediaManagerDepth(depth int) int {
	if depth <= 0 {
		return 0
	}
	if depth > maxMediaManagerTreeDepth {
		return maxMediaManagerTreeDepth
	}
	return depth
}

type folderMediaStatRow struct {
	canonicalDir   string
	unmatched      bool
	missingArtwork bool
}

func (s *Store) folderMediaStatsLocked(ctx context.Context, library Library, filter LibraryFilter) ([]folderMediaStatRow, error) {
	plane, err := s.catalogPlaneForLibraryLocked(ctx, library.ID)
	if err != nil {
		return nil, err
	}
	profile := s.healthProfileLocked(library)
	identifiedSQL, idArgs := identifiedPredicate(profile)
	archetype := `m.media_class`
	args := make([]any, 0, len(idArgs)+2)
	args = append(args, idArgs...)
	if profile.ClassField != "" {
		archetype = `COALESCE((SELECT t.value FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?), m.media_class)`
		args = append(args, profile.ClassField)
	}
	certClause, certArgs := libraryCertificationSQL(library, plane.encrypted, filter, true)
	args = append(append(args, library.ID), certArgs...)
	// #nosec G202 -- identifiedSQL, archetype and certClause are internal SQL fragments with bound args.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT m.id, f.path,
		       CASE WHEN (`+identifiedSQL+`) THEN 0 ELSE 1 END AS unmatched,
		       `+archetype+`,
		       (SELECT group_concat(a.slot, ',') FROM artwork_candidate a WHERE a.media_id = m.id AND a.applied = 1)
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+certClause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []folderMediaStatRow{}
	dirCache := map[string]string{}
	for rows.Next() {
		var mediaID MediaID
		var path, class string
		var unmatchedInt int
		var applied sql.NullString
		if err := rows.Scan(&mediaID, &path, &unmatchedInt, &class, &applied); err != nil {
			return nil, err
		}
		dir := filepath.Dir(filepath.Clean(path))
		canonicalDir, ok := dirCache[dir]
		if !ok {
			if resolved, evalErr := canonicalExistingPath(dir); evalErr == nil {
				canonicalDir = resolved
			} else {
				canonicalDir = dir
			}
			dirCache[dir] = canonicalDir
		}
		missingArt := !s.hasHealthArtwork(mediaID, profile.artworkSlotsFor(class), applied.String)
		out = append(out, folderMediaStatRow{
			canonicalDir:   canonicalDir,
			unmatched:      unmatchedInt == 1,
			missingArtwork: missingArt,
		})
	}
	return out, rows.Err()
}

func buildManagedFolderNode(
	dir string,
	canonicalRoot string,
	aliases managedRootAliases,
	depth int,
	stats []folderMediaStatRow,
	metaMap map[string]FolderMetadata,
	hidden hiddenTree,
) (ManagedFolderNode, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	if !info.IsDir() {
		return ManagedFolderNode{}, ValidationError("path is not a folder")
	}
	rel, err := filepath.Rel(canonicalRoot, dir)
	if err != nil {
		rel = "."
	}
	rel = filepath.ToSlash(rel)
	node := ManagedFolderNode{
		Name:         info.Name(),
		Path:         filepath.Clean(dir),
		RelativePath: rel,
		Size:         info.Size(),
		ModifiedAt:   info.ModTime().UTC(),
	}
	if meta, ok := metaMap[rel]; ok {
		copyMeta := meta
		copyMeta.Path = node.Path
		if copyMeta.CoverToken != "" {
			copyMeta.CoverURL = folderArtworkServeURL(copyMeta.LibraryID, copyMeta.CoverToken)
		}
		node.Metadata = &copyMeta
	}

	allDirs := aliases.spellings(dir)
	for _, row := range stats {
		matched := false
		for _, candidateDir := range allDirs {
			if pathWithinRoot(candidateDir, row.canonicalDir) {
				matched = true
				break
			}
		}
		if matched {
			node.ItemCount++
			if row.unmatched {
				node.UnmatchedCount++
			}
			if row.missingArtwork {
				node.MissingArtworkCount++
			}
		}
	}

	if depth <= 0 {
		return node, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ManagedFolderNode{}, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	node.Children = make([]ManagedFolderNode, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == managedFileTrashDir || !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if hidden.folder(path) {
			continue
		}
		child, childErr := buildManagedFolderNode(path, canonicalRoot, aliases, depth-1, stats, metaMap, hidden)
		if childErr != nil {
			if errors.Is(childErr, os.ErrNotExist) {
				continue
			}
			return ManagedFolderNode{}, childErr
		}
		node.Children = append(node.Children, child)
	}
	return node, nil
}

// MediaManagerItems lists Media rows for one Library filtered by optional
// folder path, cleanup filter ("all", "unmatched", "missing-artwork", "trash"),
// and search query.
func (s *Store) MediaManagerItems(ctx context.Context, filter LibraryFilter, query MediaManagerItemQuery) (MediaManagerItemsResult, error) {
	empty := MediaManagerItemsResult{Items: []MediaManagerItem{}}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return empty, err
	}
	library, visible, err := s.healthLibraryLocked(ctx, query.LibraryID, filter)
	if err != nil {
		return empty, err
	}
	if !visible {
		return empty, ValidationError("unknown library")
	}

	var folderAliases []string
	folderFilter := strings.TrimSpace(query.FolderPath)
	if folderFilter != "" {
		roots, rootErr := s.visibleLibraryRootsLocked(ctx, query.LibraryID, filter)
		if rootErr != nil {
			return empty, rootErr
		}
		hidden, hiddenErr := s.hiddenTreeLocked(ctx, library, filter)
		if hiddenErr != nil {
			return empty, hiddenErr
		}
		selected, ok, contErr := hidden.containedVisible(folderFilter, roots)
		if contErr != nil {
			if errors.Is(contErr, os.ErrNotExist) {
				return empty, ValidationError("folder does not exist")
			}
			return empty, contErr
		}
		if !ok {
			return empty, ValidationError("folder is outside the library roots")
		}
		if hidden.limited() && !isFolder(selected) {
			return empty, ValidationError("folder does not exist") // It may belong to hidden Media.
		}
		for _, cr := range roots {
			if pathWithinRoot(cr, selected) {
				aliases, aliasErr := s.managedRootAliasesLocked(ctx, query.LibraryID, cr)
				if aliasErr != nil {
					return empty, aliasErr
				}
				folderAliases = aliases.spellings(selected)
				break
			}
		}
	}

	filterMode := strings.ToLower(strings.TrimSpace(query.Filter))
	if filterMode == "" {
		filterMode = "all"
	}
	switch filterMode {
	case "all", "unmatched", "missing-artwork", "tag-drift", "non-standard-paths", "duplicates", "trash":
	default:
		return empty, ValidationError("unknown media manager filter")
	}

	plane, err := s.catalogPlaneForLibraryLocked(ctx, query.LibraryID)
	if err != nil {
		return empty, err
	}
	var hygieneFilterIDs map[MediaID]bool
	if !plane.encrypted && (filterMode == "tag-drift" || filterMode == "non-standard-paths" || filterMode == "duplicates") {
		hygieneFilterIDs = map[MediaID]bool{}
		report, hErr := s.auditLibraryDiskHygieneLocked(ctx, plane.reader, query.LibraryID, nil, filter)
		if hErr == nil {
			var wantCat DiskHygieneCategory
			switch filterMode {
			case "tag-drift":
				wantCat = HygieneTagDrift
			case "non-standard-paths":
				wantCat = HygieneNamingDrift
			case "duplicates":
				wantCat = HygieneDuplicates
			}
			for _, f := range report.Findings {
				if f.Category == wantCat && f.MediaID != "" {
					hygieneFilterIDs[f.MediaID] = true
				}
			}
		}
	}
	profile := s.healthProfileLocked(library)
	identifiedSQL, idArgs := identifiedPredicate(profile)
	archetype := `m.media_class`
	args := make([]any, 0, len(idArgs)+2)
	args = append(args, idArgs...)
	if profile.ClassField != "" {
		archetype = `COALESCE((SELECT t.value FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?), m.media_class)`
		args = append(args, profile.ClassField)
	}
	trashClause := `m.trashed_at_ms IS NULL`
	if filterMode == "trash" {
		trashClause = `m.trashed_at_ms IS NOT NULL`
	}
	certClause, certArgs := libraryCertificationSQL(library, plane.encrypted, filter, true)
	args = append(append(args, query.LibraryID), certArgs...)
	// #nosec G202 -- SQL clauses are constant internal fragments with bound args.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT m.id, m.library_id, m.title,
		       COALESCE((SELECT value FROM media_field_text WHERE media_id = m.id AND field = 'sortTitle' LIMIT 1), ''),
		       COALESCE(m.year, 0), COALESCE(m.summary, ''), COALESCE(m.media_class, ''), m.trashed_at_ms,
		       COALESCE((SELECT path FROM media_file WHERE media_id = m.id AND missing_at_ms IS NULL ORDER BY id LIMIT 1), ''),
		       COALESCE((SELECT size_bytes FROM media_file WHERE media_id = m.id AND missing_at_ms IS NULL ORDER BY id LIMIT 1), 0),
		       CASE WHEN (`+identifiedSQL+`) THEN 0 ELSE 1 END AS unmatched,
		       `+archetype+`,
		       (SELECT group_concat(a.slot, ',') FROM artwork_candidate a WHERE a.media_id = m.id AND a.applied = 1)
		FROM media m
		WHERE m.library_id = ? AND `+trashClause+mediaExcludeExtrasClause+certClause+`
		ORDER BY m.title COLLATE NOCASE, m.id
	`, args...)
	if err != nil {
		return empty, err
	}
	defer rows.Close()

	search := strings.ToLower(strings.TrimSpace(query.Search))
	matched := []MediaManagerItem{}
	for rows.Next() {
		var item MediaManagerItem
		var mediaClass, archetypeClass string
		var trashedMS sql.NullInt64
		var unmatchedInt int
		var applied sql.NullString
		if err := rows.Scan(
			&item.ID, &item.LibraryID, &item.Title, &item.SortTitle,
			&item.Year, &item.Summary, &mediaClass, &trashedMS,
			&item.FilePath, &item.SizeBytes, &unmatchedInt, &archetypeClass, &applied,
		); err != nil {
			return empty, err
		}
		item.MediaClass = MediaClass(mediaClass)
		item.Kind = mediaClass
		item.Unmatched = unmatchedInt == 1
		item.MissingArtwork = !s.hasHealthArtwork(item.ID, profile.artworkSlotsFor(archetypeClass), applied.String)
		if trashedMS.Valid {
			ts := millisToTime(trashedMS.Int64)
			item.TrashedAt = &ts
		}
		if item.FilePath != "" {
			cleanPath := filepath.Clean(item.FilePath)
			item.FilePath = cleanPath
			item.FileName = filepath.Base(cleanPath)
			item.FolderPath = filepath.Dir(cleanPath)
		}
		if len(folderAliases) > 0 && !itemMatchesFolderAliases(item.FilePath, folderAliases, query.IncludeSubfolders) {
			continue
		}
		switch filterMode {
		case "unmatched":
			if !item.Unmatched {
				continue
			}
		case "missing-artwork":
			if !item.MissingArtwork {
				continue
			}
		case "tag-drift", "non-standard-paths", "duplicates":
			if !hygieneFilterIDs[item.ID] {
				continue
			}
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(item.Title), search) &&
				!strings.Contains(strings.ToLower(item.FileName), search) &&
				!strings.Contains(strings.ToLower(item.FilePath), search) {
				continue
			}
		}
		matched = append(matched, item)
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}

	limit := query.Limit
	if limit <= 0 {
		limit = mediaManagerItemsDefault
	}
	limit = min(limit, mediaManagerItemsMax)
	offset := max(0, query.Offset)
	result := MediaManagerItemsResult{Total: len(matched), Items: []MediaManagerItem{}}
	if offset < len(matched) {
		result.Items = slices.Clone(matched[offset:min(offset+limit, len(matched))])
	}
	for i := range result.Items {
		if !plane.encrypted {
			if tags, tagErr := s.tagsForTargetSQL(ctx, TagTargetMedia, string(result.Items[i].ID)); tagErr == nil {
				result.Items[i].Tags = tags
			}
		}
		if locks, lockErr := s.mediaFieldLocksOnPlane(ctx, plane, result.Items[i].ID); lockErr == nil {
			for _, lock := range locks {
				if lock.Locked {
					result.Items[i].LockedFields = append(result.Items[i].LockedFields, lock.Field)
				}
			}
		}
	}
	return result, nil
}

func itemMatchesFolderAliases(filePath string, folderAliases []string, includeSubfolders bool) bool {
	if filePath == "" {
		return false
	}
	dir := filepath.Dir(filePath)
	canonicalDir := dir
	if resolved, err := canonicalExistingPath(dir); err == nil {
		canonicalDir = resolved
	}
	for _, folder := range folderAliases {
		if includeSubfolders {
			if pathWithinRoot(folder, canonicalDir) || pathWithinRoot(folder, dir) {
				return true
			}
		} else {
			if canonicalDir == folder || dir == folder {
				return true
			}
		}
	}
	return false
}

func (s *Store) mediaFieldLocksOnPlane(ctx context.Context, plane catalogPlane, id MediaID) ([]MediaFieldLock, error) {
	rows, err := plane.reader.QueryContext(ctx, `SELECT field, source FROM media_field_provenance WHERE media_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MediaFieldLock{}
	for rows.Next() {
		var field string
		var source MutationSource
		if err := rows.Scan(&field, &source); err != nil {
			return nil, err
		}
		if source == MutationSourceManual || source == MutationSourceLocal {
			out = append(out, MediaFieldLock{Field: field, Locked: true, Local: source == MutationSourceLocal})
		}
	}
	return out, rows.Err()
}

// resolveFolderMetadataKeyLocked maps folderPath under a visible root of libraryID
// to its canonical path and relative key. A folder that holds only what policies
// hide is unknown; one the caller sees part of is theirs to edit, as it is listed.
func (s *Store) resolveFolderMetadataKeyLocked(ctx context.Context, libraryID LibraryID, folderPath string, filter LibraryFilter, policies ...LibraryFilter) (canonicalPath, relKey string, err error) {
	library, visible, err := s.healthLibraryLocked(ctx, libraryID, filter)
	if err != nil {
		return "", "", err
	}
	if !visible {
		return "", "", ValidationError("unknown library")
	}
	if library.Encrypted {
		return "", "", ValidationError("folder metadata overrides are unavailable for encrypted libraries")
	}
	hidden, err := s.hiddenTreeLocked(ctx, library, append(policies, filter)...)
	if err != nil {
		return "", "", err
	}
	folder, root, err := s.managedVisibleFolderLocked(ctx, hidden, libraryID, folderPath, filter, "path is not a folder")
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(root, folder.Path)
	if err != nil {
		return "", "", err
	}
	return folder.Path, filepath.ToSlash(rel), nil
}

func (s *Store) loadLibraryFolderMetadataLocked(ctx context.Context, libraryID LibraryID) (map[string]FolderMetadata, error) {
	var raw string
	err := s.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, folderMetadataConfigKey(libraryID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(raw) == "" {
		return map[string]FolderMetadata{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]FolderMetadata
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]FolderMetadata{}
	}
	return out, nil
}

func saveLibraryFolderMetadataTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID, data map[string]FolderMetadata, now time.Time) error {
	key := folderMetadataConfigKey(libraryID)
	if len(data) == 0 {
		_, err := tx.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, key)
		return err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO server_config(key, value, updated_at_ms)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at_ms = excluded.updated_at_ms
	`, key, string(encoded), timeToMillis(now.UTC()))
	return err
}

// FolderMetadata reads any folder-level metadata/cover override for folderPath.
func (s *Store) FolderMetadata(ctx context.Context, libraryID LibraryID, folderPath string, filter LibraryFilter) (FolderMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FolderMetadata{}, err
	}
	canonicalPath, relKey, err := s.resolveFolderMetadataKeyLocked(ctx, libraryID, folderPath, filter)
	if err != nil {
		return FolderMetadata{}, err
	}
	all, err := s.loadLibraryFolderMetadataLocked(ctx, libraryID)
	if err != nil {
		return FolderMetadata{}, err
	}
	if existing, ok := all[relKey]; ok {
		existing.Path = canonicalPath
		existing.RelativePath = relKey
		if existing.CoverToken != "" {
			existing.CoverURL = folderArtworkServeURL(libraryID, existing.CoverToken)
		}
		return existing, nil
	}
	return FolderMetadata{
		LibraryID:    libraryID,
		Path:         canonicalPath,
		RelativePath: relKey,
	}, nil
}

// SetFolderMetadata updates folder-level metadata and field locks for folderPath.
func (s *Store) SetFolderMetadata(ctx context.Context, libraryID LibraryID, folderPath string, patch FolderMetadataPatch, filter LibraryFilter, now time.Time) (FolderMetadata, error) {
	if patch.Year != nil && (*patch.Year < 0 || *patch.Year > 9999) {
		return FolderMetadata{}, ValidationError("year must be between 0 and 9999")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FolderMetadata{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return FolderMetadata{}, err
	}
	defer release()
	canonicalPath, relKey, err := s.resolveFolderMetadataKeyLocked(ctx, libraryID, folderPath, live, writePolicies(filter, live)...)
	if err != nil {
		return FolderMetadata{}, err
	}
	all, err := s.loadLibraryFolderMetadataLocked(ctx, libraryID)
	if err != nil {
		return FolderMetadata{}, err
	}
	entry := all[relKey]
	entry.LibraryID = libraryID
	entry.Path = canonicalPath
	entry.RelativePath = relKey
	if patch.Title != nil {
		entry.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.SortTitle != nil {
		entry.SortTitle = strings.TrimSpace(*patch.SortTitle)
	}
	if patch.Summary != nil {
		entry.Summary = strings.TrimSpace(*patch.Summary)
	}
	if patch.Year != nil {
		entry.Year = *patch.Year
	}
	if patch.Tags != nil {
		entry.Tags = normalizeFolderStringList(*patch.Tags)
	}
	if patch.FieldLocks != nil {
		entry.FieldLocks = normalizeFolderStringList(*patch.FieldLocks)
	}
	entry.UpdatedAt = now.UTC()
	all[relKey] = entry
	if err := saveLibraryFolderMetadataTx(ctx, tx, libraryID, all, now); err != nil {
		return FolderMetadata{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return FolderMetadata{}, err
	}
	if entry.CoverToken != "" {
		entry.CoverURL = folderArtworkServeURL(libraryID, entry.CoverToken)
	}
	return entry, nil
}

func normalizeFolderStringList(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		lower := strings.ToLower(v)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, v)
	}
	return out
}

func (s *Store) folderArtworkDir(libraryID LibraryID) (string, error) {
	if s.dataDir == "" {
		return "", errors.New("folder artwork requires a data dir")
	}
	dir := filepath.Join(s.dataDir, folderArtworkDirName, string(libraryID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- owner-only artwork directory
		return "", err
	}
	return dir, nil
}

// SetFolderCoverImage saves a validated cover image override for folderPath.
func (s *Store) SetFolderCoverImage(ctx context.Context, libraryID LibraryID, folderPath string, data []byte, filter LibraryFilter, now time.Time) (FolderMetadata, error) {
	if len(data) == 0 {
		return FolderMetadata{}, ValidationError("cover image is empty")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FolderMetadata{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return FolderMetadata{}, err
	}
	defer release()
	canonicalPath, relKey, err := s.resolveFolderMetadataKeyLocked(ctx, libraryID, folderPath, live, writePolicies(filter, live)...)
	if err != nil {
		return FolderMetadata{}, err
	}
	artDir, err := s.folderArtworkDir(libraryID)
	if err != nil {
		return FolderMetadata{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return FolderMetadata{}, err
	}
	token := hex.EncodeToString(raw[:])
	artPath := filepath.Join(artDir, token)
	if err := writeFileExclusive(artPath, data); err != nil {
		return FolderMetadata{}, err
	}

	all, err := s.loadLibraryFolderMetadataLocked(ctx, libraryID)
	if err != nil {
		_ = os.Remove(artPath)
		return FolderMetadata{}, err
	}
	entry := all[relKey]
	oldToken := entry.CoverToken
	entry.LibraryID = libraryID
	entry.Path = canonicalPath
	entry.RelativePath = relKey
	entry.CoverToken = token
	entry.CoverURL = folderArtworkServeURL(libraryID, token)
	entry.UpdatedAt = now.UTC()
	all[relKey] = entry
	if err := saveLibraryFolderMetadataTx(ctx, tx, libraryID, all, now); err != nil {
		_ = os.Remove(artPath)
		return FolderMetadata{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		_ = os.Remove(artPath)
		return FolderMetadata{}, err
	}
	if oldToken != "" && validateMediaUploadID(oldToken) == nil {
		_ = os.Remove(filepath.Join(artDir, oldToken))
	}
	return entry, nil
}

// ReadFolderCoverImage returns the stored cover bytes for (libraryID, token)
// if the Library is visible under filter and the token is valid.
func (s *Store) ReadFolderCoverImage(ctx context.Context, libraryID LibraryID, token string, filter LibraryFilter) ([]byte, error) {
	if libraryID == "" || validateMediaUploadID(token) != nil {
		return nil, os.ErrNotExist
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
		return nil, os.ErrNotExist
	}
	if s.dataDir == "" {
		return nil, os.ErrNotExist
	}
	artPath := filepath.Join(s.dataDir, folderArtworkDirName, string(libraryID), token)
	return os.ReadFile(artPath) // #nosec G304 -- libraryID visible & token validated 32-hex
}

// migrateFolderMetadataOnMoveTx updates stored FolderMetadata relative keys when
// a folder is renamed or moved inside/across libraries.
func (s *Store) migrateFolderMetadataOnMoveTx(
	ctx context.Context,
	tx *sql.Tx,
	srcLib, dstLib LibraryID,
	srcRoot, dstRoot string,
	oldFolderPath, newFolderPath string,
	now time.Time,
) error {
	srcMeta, err := s.loadLibraryFolderMetadataLocked(ctx, srcLib)
	if err != nil {
		return err
	}
	if len(srcMeta) == 0 {
		return nil
	}
	oldRel, err := filepath.Rel(srcRoot, oldFolderPath)
	if err != nil {
		return nil
	}
	newRel, err := filepath.Rel(dstRoot, newFolderPath)
	if err != nil {
		return nil
	}
	oldRel = filepath.ToSlash(oldRel)
	newRel = filepath.ToSlash(newRel)

	var dstMeta map[string]FolderMetadata
	if dstLib == srcLib {
		dstMeta = srcMeta
	} else {
		dstMeta, err = s.loadLibraryFolderMetadataLocked(ctx, dstLib)
		if err != nil {
			return err
		}
	}
	movedAny := false
	for k, entry := range srcMeta {
		if k != oldRel && !strings.HasPrefix(k, oldRel+"/") {
			continue
		}
		suffix := strings.TrimPrefix(k, oldRel)
		nextRel := newRel + suffix
		delete(srcMeta, k)
		entry.LibraryID = dstLib
		entry.RelativePath = nextRel
		entry.Path = filepath.Join(dstRoot, filepath.FromSlash(nextRel))
		entry.UpdatedAt = now.UTC()
		dstMeta[nextRel] = entry
		movedAny = true
	}
	if !movedAny {
		return nil
	}
	if err := saveLibraryFolderMetadataTx(ctx, tx, srcLib, srcMeta, now); err != nil {
		return err
	}
	if dstLib != srcLib {
		return saveLibraryFolderMetadataTx(ctx, tx, dstLib, dstMeta, now)
	}
	return nil
}

// DiscoverCompanionSidecars returns regular companion sidecar files in the same
// directory as mediaPath:
//   - .srt, .vtt, .ass matching <stem>.<ext> or <stem>.<suffix>.<ext>
//   - .nfo matching <stem>.nfo
//   - -poster.<imgExt>, -fanart.<imgExt> matching <stem>-poster.* or <stem>-fanart.*
func DiscoverCompanionSidecars(mediaPath string) ([]string, error) {
	dir := filepath.Dir(filepath.Clean(mediaPath))
	base := filepath.Base(filepath.Clean(mediaPath))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if stem == "" || stem == base {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	lowerBase := strings.ToLower(base)
	lowerStem := strings.ToLower(stem)
	out := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if name == managedFileTrashDir || strings.EqualFold(name, base) || entry.IsDir() {
			continue
		}
		// Never follow or relocate symlinks.
		full := filepath.Join(dir, name)
		info, lstatErr := os.Lstat(full)
		if lstatErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if isCompanionSidecarName(lowerStem, lowerBase, strings.ToLower(name)) {
			out = append(out, full)
		}
	}
	sort.Strings(out)
	return out, nil
}

func isCompanionSidecarName(lowerStem, lowerBase, lowerCandidate string) bool {
	if lowerCandidate == lowerBase {
		return false
	}
	ext := filepath.Ext(lowerCandidate)
	if ext == "" {
		return false
	}
	candidateStem := strings.TrimSuffix(lowerCandidate, ext)
	if companionCaptionExts[ext] {
		return candidateStem == lowerStem || strings.HasPrefix(candidateStem, lowerStem+".")
	}
	if ext == ".nfo" {
		return candidateStem == lowerStem
	}
	if companionImageExts[ext] {
		for _, suffix := range companionArtworkSuffixes {
			if candidateStem == lowerStem+suffix {
				return true
			}
		}
	}
	return false
}

// PreviewManagedMediaMove computes a dry-run relocation plan for moving one or
// more managed files/folders (plus companion sidecars) to destinationFolderPath
// within sourceLibraryID or across to destinationLibraryID. Strictly
// path-traversal-guarded within visible Library roots; touches nothing on disk.
func (s *Store) PreviewManagedMediaMove(
	ctx context.Context,
	sourceLibraryID LibraryID,
	paths []string,
	destinationLibraryID LibraryID,
	destinationFolderPath string,
	filter LibraryFilter,
) (ManagedMovePlan, error) {
	if destinationLibraryID == "" {
		destinationLibraryID = sourceLibraryID
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedMovePlan{}, err
	}
	plan, _, err := s.buildManagedMediaMovePlanLocked(ctx, sourceLibraryID, paths, destinationLibraryID, destinationFolderPath, filter, nil, filter)
	if err != nil {
		return ManagedMovePlan{}, err
	}
	sources := make([]string, len(plan.Items))
	for i, item := range plan.Items {
		sources[i] = item.SourcePath
	}
	if err := s.refuseHiddenMediaLocked(ctx, s.catalogR, sourceLibraryID, []LibraryFilter{filter}, sources...); err != nil {
		return ManagedMovePlan{}, err
	}
	return plan, nil
}

// ExecuteManagedMediaMove atomically moves the planned media files, folders, and
// companion sidecars and updates catalog paths (and media.library_id when
// moving across Libraries) within one catalog writer transaction.
func (s *Store) ExecuteManagedMediaMove(
	ctx context.Context,
	sourceLibraryID LibraryID,
	paths []string,
	destinationLibraryID LibraryID,
	destinationFolderPath string,
	filter LibraryFilter,
	now time.Time,
) (ManagedMoveResult, error) {
	if destinationLibraryID == "" {
		destinationLibraryID = sourceLibraryID
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedMoveResult{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, sourceLibraryID, filter)
	if err != nil {
		return ManagedMoveResult{}, err
	}
	defer release()
	if destinationLibraryID != sourceLibraryID {
		destVisible, visErr := s.libraryVisibleLocked(ctx, destinationLibraryID, live)
		if visErr != nil {
			return ManagedMoveResult{}, visErr
		}
		if !destVisible {
			return ManagedMoveResult{}, ValidationError("unknown destination library")
		}
	}

	plan, internal, err := s.buildManagedMediaMovePlanLocked(ctx, sourceLibraryID, paths, destinationLibraryID, destinationFolderPath, live, nil, writePolicies(filter, live)...)
	if err != nil {
		return ManagedMoveResult{}, err
	}
	if slices.ContainsFunc(plan.Items, func(item ManagedMovePlanItem) bool { return item.ConflictReason == string(errMoveSplitsMedia) }) {
		return ManagedMoveResult{}, errMoveSplitsMedia
	}
	if plan.HasConflicts {
		return ManagedMoveResult{}, ValidationError("destination already holds one or more conflicting paths")
	}

	sources := make([]string, len(plan.Items))
	for i, item := range plan.Items {
		sources[i] = item.SourcePath
	}
	if err := s.refuseHiddenMediaLocked(ctx, tx, sourceLibraryID, writePolicies(filter, live), sources...); err != nil {
		return ManagedMoveResult{}, err
	}
	prepared := make([]managedMove, len(plan.Items))
	for i, item := range plan.Items {
		m, prepErr := s.prepareManagedMoveForItem(item.SourcePath, item.DestinationPath, item.Kind)
		if prepErr != nil {
			return ManagedMoveResult{}, prepErr
		}
		prepared[i] = m
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return ManagedMoveResult{}, err
	}

	moved := 0
	rollbackDisk := func() {
		for i := moved - 1; i >= 0; i-- {
			_ = executeManagedMove(prepared[i], plan.Items[i].DestinationPath, plan.Items[i].SourcePath)
		}
	}
	for i, item := range plan.Items {
		if err := executeManagedMove(prepared[i], item.SourcePath, item.DestinationPath); err != nil {
			rollbackDisk()
			return ManagedMoveResult{}, err
		}
		moved++
	}

	srcAliasesByRoot := map[string]managedRootAliases{}
	for _, root := range internal.srcRoots {
		aliases, aliasErr := s.managedRootAliasesLocked(ctx, sourceLibraryID, root)
		if aliasErr != nil {
			rollbackDisk()
			return ManagedMoveResult{}, aliasErr
		}
		srcAliasesByRoot[root] = aliases
	}
	dstAliases, err := s.managedRootAliasesLocked(ctx, destinationLibraryID, internal.destRoot)
	if err != nil {
		rollbackDisk()
		return ManagedMoveResult{}, err
	}

	batchFingerprints := map[string]bool{}
	for i, item := range plan.Items {
		if item.Kind == "sidecar" {
			continue
		}
		srcAliases := srcAliasesByRoot[internal.itemSrcRoot[i]]
		foldCase := s.managedPathFoldsCase(item.SourcePath)
		for _, oldPath := range srcAliases.spellings(item.SourcePath) {
			rows, rowErr := managedMediaRows(ctx, tx, oldPath, item.Kind, foldCase, `missing_at_ms IS NULL`)
			if rowErr != nil {
				rollbackDisk()
				return ManagedMoveResult{}, rowErr
			}
			for _, row := range rows {
				batchFingerprints[row.fingerprint] = true
			}
		}
	}

	movedMediaIDs := map[MediaID]bool{}
	for i, item := range plan.Items {
		if item.Kind == "sidecar" {
			continue
		}
		srcAliases := srcAliasesByRoot[internal.itemSrcRoot[i]]
		srcFoldCase := s.managedPathFoldsCase(item.SourcePath)
		dstFoldCase := s.managedPathFoldsCase(item.DestinationPath)
		oldPaths := srcAliases.spellings(item.SourcePath)
		newPaths := dstAliases.spellings(item.DestinationPath)
		for j := range min(len(oldPaths), len(newPaths)) {
			ids, mediaErr := managedMediaIDsAtPathTx(ctx, tx, oldPaths[j], item.Kind, srcFoldCase)
			if mediaErr != nil {
				rollbackDisk()
				return ManagedMoveResult{}, mediaErr
			}
			for _, id := range ids {
				movedMediaIDs[id] = true
			}
			if updErr := updateManagedMediaPathsTx(ctx, tx, oldPaths[j], newPaths[j], item.Kind, srcFoldCase, dstFoldCase, now, batchFingerprints); updErr != nil {
				rollbackDisk()
				return ManagedMoveResult{}, updErr
			}
		}
		if item.Kind == "folder" {
			if migErr := s.migrateFolderMetadataOnMoveTx(
				ctx, tx, sourceLibraryID, destinationLibraryID,
				internal.itemSrcRoot[i], internal.destRoot,
				item.SourcePath, item.DestinationPath, now,
			); migErr != nil {
				rollbackDisk()
				return ManagedMoveResult{}, migErr
			}
		}
	}

	if destinationLibraryID != sourceLibraryID {
		for mediaID := range movedMediaIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE media SET library_id = ? WHERE id = ?`, destinationLibraryID, mediaID); err != nil {
				rollbackDisk()
				return ManagedMoveResult{}, err
			}
		}
	}

	if err := s.commitLibraryWrite(tx, live); err != nil {
		rollbackDisk()
		return ManagedMoveResult{}, err
	}
	for mediaID := range movedMediaIDs {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, mediaID, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", mediaID, "error", eventErr)
		}
	}
	return ManagedMoveResult{
		MovedCount:   len(plan.Items),
		SidecarCount: plan.SidecarCount,
		Items:        plan.Items,
	}, nil
}

type movePlanInternal struct {
	srcRoots    []string
	destRoot    string
	itemSrcRoot []string
}

func (s *Store) prepareManagedMoveForItem(source, target, kind string) (managedMove, error) {
	if kind == "folder" {
		return s.prepareManagedMove(source, target)
	}
	return s.prepareManagedMove(source, target)
}

func (s *Store) buildManagedMediaMovePlanLocked(
	ctx context.Context,
	sourceLibraryID LibraryID,
	paths []string,
	destinationLibraryID LibraryID,
	destinationFolderPath string,
	filter LibraryFilter,
	spec *sdk.FileManagementSpec,
	policies ...LibraryFilter,
) (ManagedMovePlan, movePlanInternal, error) {
	if len(paths) == 0 {
		return ManagedMovePlan{}, movePlanInternal{}, ValidationError("at least one source path is required")
	}
	if sourceLibraryID == "" || strings.TrimSpace(destinationFolderPath) == "" {
		return ManagedMovePlan{}, movePlanInternal{}, ValidationError("sourceLibraryID and destinationFolderPath are required")
	}
	srcLib, srcVisible, err := s.healthLibraryLocked(ctx, sourceLibraryID, filter)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	if !srcVisible {
		return ManagedMovePlan{}, movePlanInternal{}, ValidationError("unknown source library")
	}
	dstLib, dstVisible, err := s.healthLibraryLocked(ctx, destinationLibraryID, filter)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	if !dstVisible {
		return ManagedMovePlan{}, movePlanInternal{}, ValidationError("unknown destination library")
	}
	if sourceLibraryID != destinationLibraryID && (srcLib.Encrypted || dstLib.Encrypted) {
		return ManagedMovePlan{}, movePlanInternal{}, ValidationError("cannot move media across encrypted libraries")
	}

	srcRoots, err := s.visibleLibraryRootsLocked(ctx, sourceLibraryID, filter)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	sourceTree, err := s.hiddenTreeLocked(ctx, srcLib, policies...)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	destTree := sourceTree
	if sourceLibraryID != destinationLibraryID {
		if destTree, err = s.hiddenTreeLocked(ctx, dstLib, policies...); err != nil {
			return ManagedMovePlan{}, movePlanInternal{}, err
		}
	}
	destFolder, destRoot, err := s.managedVisibleFolderLocked(ctx, destTree, destinationLibraryID, destinationFolderPath, filter, "destination path is not a folder")
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	places, err := s.newLibraryPlaces(ctx, s.catalogR)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	folders := s.newUnitFolders(s.catalogR, sourceLibraryID, spec, nil, len(paths) > 1)
	hidden, err := s.hiddenLibraryMedia(ctx, s.catalogR, places, sourceLibraryID, policies...)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	hidden.folders = folders

	plan := ManagedMovePlan{
		SourceLibraryID:      sourceLibraryID,
		DestinationLibraryID: destinationLibraryID,
		DestinationFolder:    destFolder.Path,
		Items:                []ManagedMovePlanItem{},
	}
	internal := movePlanInternal{
		srcRoots: srcRoots,
		destRoot: destRoot,
	}

	seenSources := map[string]bool{}
	seenDestinations := map[string]bool{}
	addPlanned := func(srcPath, srcRoot, kind, mediaID string) error {
		if seenSources[srcPath] {
			return nil
		}
		seenSources[srcPath] = true
		target := filepath.Join(destFolder.Path, filepath.Base(srcPath))
		if srcPath == target {
			return nil
		}
		if _, _, err := places.checkAction(sourceLibraryID, destinationLibraryID, FilePlanAction{
			Op: "move", SourcePath: srcPath, TargetPath: target, destRoot: destRoot,
		}); err != nil {
			return err
		}
		conflict := false
		conflictReason := ""
		if seenDestinations[target] {
			conflict = true
			conflictReason = "duplicate destination path in batch"
		} else if _, statErr := os.Lstat(target); statErr == nil {
			conflict = true
			conflictReason = "destination already exists"
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		seenDestinations[target] = true
		if conflict {
			plan.HasConflicts = true
		}
		if kind == "sidecar" {
			plan.SidecarCount++
		}
		plan.Items = append(plan.Items, ManagedMovePlanItem{
			SourcePath:      srcPath,
			DestinationPath: target,
			Kind:            kind,
			MediaID:         mediaID,
			Conflict:        conflict,
			ConflictReason:  conflictReason,
		})
		internal.itemSrcRoot = append(internal.itemSrcRoot, srcRoot)
		return nil
	}

	for _, raw := range paths {
		src, srcRoot, srcErr := s.managedVisiblePathLocked(ctx, sourceTree, sourceLibraryID, raw, filter)
		if srcErr != nil {
			return ManagedMovePlan{}, movePlanInternal{}, srcErr
		}
		if src.Path == srcRoot {
			return ManagedMovePlan{}, movePlanInternal{}, ValidationError("library root cannot be moved")
		}
		if err := hidden.refuse(ctx, src.Path); err != nil {
			return ManagedMovePlan{}, movePlanInternal{}, err
		}
		if src.Kind == "folder" && pathWithinRoot(src.Path, destFolder.Path) {
			return ManagedMovePlan{}, movePlanInternal{}, ValidationError("folder cannot be moved into itself")
		}
		var mediaID MediaID
		var unit FileUnit
		if src.Kind == "file" {
			own, ownErr := places.owner(sourceLibraryID, src.Path)
			if ownErr != nil {
				return ManagedMovePlan{}, movePlanInternal{}, ownErr
			}
			if _, mediaID, _, err = s.catalogedAs(ctx, places, own); err != nil {
				return ManagedMovePlan{}, movePlanInternal{}, err
			}
			unit, err = folders.resolve(ctx, src.Path)
			if err != nil {
				return ManagedMovePlan{}, movePlanInternal{}, err
			}
			if mediaID != "" && unit.movableDirectory(srcRoot) {
				if pathWithinRoot(unit.FolderUnitDir, destFolder.Path) {
					return ManagedMovePlan{}, movePlanInternal{}, ValidationError("folder cannot be moved into itself")
				}
				if err := addPlanned(unit.FolderUnitDir, srcRoot, "folder", ""); err != nil {
					return ManagedMovePlan{}, movePlanInternal{}, err
				}
				continue
			}
		}
		if err := addPlanned(src.Path, srcRoot, src.Kind, string(mediaID)); err != nil {
			return ManagedMovePlan{}, movePlanInternal{}, err
		}
		if src.Kind == "file" {
			if err := hidden.leaveShared(ctx, &unit); err != nil {
				return ManagedMovePlan{}, movePlanInternal{}, err
			}
			for _, sc := range unit.Companions {
				if err := addPlanned(sc.Path, srcRoot, "sidecar", string(mediaID)); err != nil {
					return ManagedMovePlan{}, movePlanInternal{}, err
				}
			}
			// Preserve legacy sidecar discovery (.nfo, -poster, -fanart) when no
			// plugin FileManagementSpec is registered for this Library.
			resolvedSpec, _, specErr := s.resolveLibraryFileSpecLocked(ctx, s.catalogR, sourceLibraryID, spec, nil)
			if specErr != nil {
				return ManagedMovePlan{}, movePlanInternal{}, specErr
			}
			if resolvedSpec == nil {
				sidecars, scErr := DiscoverCompanionSidecars(src.Path)
				if scErr != nil {
					return ManagedMovePlan{}, movePlanInternal{}, scErr
				}
				for _, sc := range sidecars {
					shared, err := hidden.hasCompanion(ctx, realFile(places, sourceLibraryID, sc))
					if err != nil {
						return ManagedMovePlan{}, movePlanInternal{}, err
					}
					if shared {
						continue
					}
					if err := addPlanned(sc, srcRoot, "sidecar", string(mediaID)); err != nil {
						return ManagedMovePlan{}, movePlanInternal{}, err
					}
				}
			}
		}
	}

	if sourceLibraryID == destinationLibraryID {
		return plan, internal, nil
	}
	var sources []string
	var items []int
	for i, item := range plan.Items {
		if item.Kind != "sidecar" {
			sources, items = append(sources, item.SourcePath), append(items, i)
		}
	}
	split, err := s.splitMediaMoves(ctx, s.catalogR, places, sourceLibraryID, destinationLibraryID, sources)
	if err != nil {
		return ManagedMovePlan{}, movePlanInternal{}, err
	}
	for i := range split {
		if item := &plan.Items[items[i]]; !item.Conflict {
			item.Conflict, item.ConflictReason = true, string(errMoveSplitsMedia)
		}
		plan.HasConflicts = true
	}
	return plan, internal, nil
}

// managedMediaIDsTx names the Media with a live file at or under a path, given
// in each spelling the catalog can have for it.
func managedMediaIDsTx(ctx context.Context, tx *sql.Tx, spellings []string, kind string, foldCase bool) ([]MediaID, error) {
	var out []MediaID
	seen := map[MediaID]bool{}
	for _, path := range spellings {
		ids, err := managedMediaIDsAtPathTx(ctx, tx, path, kind, foldCase)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func managedMediaIDsAtPathTx(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool) ([]MediaID, error) {
	paths, err := managedMediaPaths(ctx, tx, path, kind, foldCase)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, nil
	}
	seen := map[MediaID]bool{}
	out := []MediaID{}
	for _, p := range paths {
		rows, qErr := tx.QueryContext(ctx, `SELECT media_id FROM media_file WHERE path = ? AND missing_at_ms IS NULL`, p)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var id MediaID
			if scanErr := rows.Scan(&id); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		if closeErr := errors.Join(rows.Err(), rows.Close()); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}
