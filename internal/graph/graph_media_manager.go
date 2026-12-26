package graph

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// FolderMetadataInfo exposes folder-level metadata and cover-image overrides
// for the Media Manager inspector.
type FolderMetadataInfo struct {
	LibraryID    string   `json:"libraryID"`
	Path         string   `json:"path"`
	RelativePath string   `json:"relativePath"`
	Title        string   `json:"title"`
	SortTitle    string   `json:"sortTitle"`
	Summary      string   `json:"summary"`
	Year         int      `json:"year"`
	Tags         []string `json:"tags"`
	FieldLocks   []string `json:"fieldLocks"`
	CoverURL     string   `json:"coverURL"`
	UpdatedAt    string   `json:"updatedAt,omitempty"`
}

// ManagedFolderNodeInfo is one node in the Media Manager folder tree with
// recursive item, unmatched, and missing-artwork counts.
type ManagedFolderNodeInfo struct {
	Name                string                  `json:"name"`
	Path                string                  `json:"path"`
	RelativePath        string                  `json:"relativePath"`
	Size                int64                   `json:"size"`
	ModifiedAt          string                  `json:"modifiedAt"`
	ItemCount           int                     `json:"itemCount"`
	UnmatchedCount      int                     `json:"unmatchedCount"`
	MissingArtworkCount int                     `json:"missingArtworkCount"`
	Metadata            *FolderMetadataInfo     `json:"metadata,omitempty"`
	Children            []ManagedFolderNodeInfo `json:"children,omitempty"`
}

// CompanionSidecarInfo describes one coupled companion sidecar file on disk.
type CompanionSidecarInfo struct {
	Ext       string `json:"ext"`
	RelPath   string `json:"relPath"`
	FileName  string `json:"fileName,omitempty"`
	Kind      string `json:"kind,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	Writable  bool   `json:"writable,omitempty"`
}

// MediaManagerItemInfo is one Media item projected for the Media Manager
// center pane grid/table and inspector.
type MediaManagerItemInfo struct {
	ID             string                    `json:"id"`
	LibraryID      string                    `json:"libraryID"`
	Title          string                    `json:"title"`
	SortTitle      string                    `json:"sortTitle"`
	Year           int                       `json:"year"`
	Summary        string                    `json:"summary"`
	Kind           string                    `json:"kind"`
	MediaClass     string                    `json:"mediaClass"`
	FilePath       string                    `json:"filePath"`
	FileName       string                    `json:"fileName"`
	FolderPath     string                    `json:"folderPath"`
	SizeBytes      int64                     `json:"sizeBytes"`
	ArtworkURL     string                    `json:"artworkURL"`
	Unmatched      bool                      `json:"unmatched"`
	MissingArtwork bool                      `json:"missingArtwork"`
	TrashedAt      string                    `json:"trashedAt,omitempty"`
	Tags           []TagInfo                 `json:"tags"`
	LockedFields   []string                  `json:"lockedFields"`
	DiskTags       []store.MediaDiskTagEntry `json:"diskTags,omitempty"`
	Sidecars       []CompanionSidecarInfo    `json:"sidecars,omitempty"`
}

// MediaManagerItemsResultInfo is one page of Media Manager items.
type MediaManagerItemsResultInfo struct {
	Total int                    `json:"total"`
	Items []MediaManagerItemInfo `json:"items"`
}

// ManagedMovePlanItemInfo describes one file/folder/sidecar move in a dry-run
// preview or committed move.
type ManagedMovePlanItemInfo struct {
	SourcePath      string `json:"sourcePath"`
	DestinationPath string `json:"destinationPath"`
	Kind            string `json:"kind"`
	MediaID         string `json:"mediaID,omitempty"`
	Conflict        bool   `json:"conflict"`
	ConflictReason  string `json:"conflictReason,omitempty"`
}

// ManagedMovePlanInfo is the dry-run move preview result.
type ManagedMovePlanInfo struct {
	SourceLibraryID      string                    `json:"sourceLibraryID"`
	DestinationLibraryID string                    `json:"destinationLibraryID"`
	DestinationFolder    string                    `json:"destinationFolder"`
	Items                []ManagedMovePlanItemInfo `json:"items"`
	SidecarCount         int                       `json:"sidecarCount"`
	HasConflicts         bool                      `json:"hasConflicts"`
}

// ManagedMoveResultInfo summarizes an executed move of media and sidecars.
type ManagedMoveResultInfo struct {
	MovedCount   int                       `json:"movedCount"`
	SidecarCount int                       `json:"sidecarCount"`
	Items        []ManagedMovePlanItemInfo `json:"items"`
}

func folderMetadataInfo(meta store.FolderMetadata) FolderMetadataInfo {
	updatedAt := ""
	if !meta.UpdatedAt.IsZero() {
		updatedAt = meta.UpdatedAt.UTC().Format(time.RFC3339)
	}
	tags := meta.Tags
	if tags == nil {
		tags = []string{}
	}
	locks := meta.FieldLocks
	if locks == nil {
		locks = []string{}
	}
	return FolderMetadataInfo{
		LibraryID:    string(meta.LibraryID),
		Path:         meta.Path,
		RelativePath: meta.RelativePath,
		Title:        meta.Title,
		SortTitle:    meta.SortTitle,
		Summary:      meta.Summary,
		Year:         meta.Year,
		Tags:         tags,
		FieldLocks:   locks,
		CoverURL:     meta.CoverURL,
		UpdatedAt:    updatedAt,
	}
}

func managedFolderNodeInfo(node store.ManagedFolderNode) ManagedFolderNodeInfo {
	modifiedAt := ""
	if !node.ModifiedAt.IsZero() {
		modifiedAt = node.ModifiedAt.UTC().Format(time.RFC3339)
	}
	info := ManagedFolderNodeInfo{
		Name:                node.Name,
		Path:                node.Path,
		RelativePath:        node.RelativePath,
		Size:                node.Size,
		ModifiedAt:          modifiedAt,
		ItemCount:           node.ItemCount,
		UnmatchedCount:      node.UnmatchedCount,
		MissingArtworkCount: node.MissingArtworkCount,
	}
	if node.Metadata != nil {
		meta := folderMetadataInfo(*node.Metadata)
		info.Metadata = &meta
	}
	if len(node.Children) > 0 {
		info.Children = make([]ManagedFolderNodeInfo, len(node.Children))
		for i, child := range node.Children {
			info.Children[i] = managedFolderNodeInfo(child)
		}
	}
	return info
}

func (h *Handler) mediaManagerFolderTree(ctx context.Context, scope auth.Scope, req request) (ManagedFolderNodeInfo, error) {
	if h.store == nil {
		return ManagedFolderNodeInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return ManagedFolderNodeInfo{}, clientError("libraryID is required")
	}
	root := stringVar(req, "root")
	depth := 3
	v := newVars(req)
	if number, ok := v.Number("depth"); ok {
		depth = boundedNonNegativeInt(int(number), 5)
	}
	if err := v.Err(); err != nil {
		return ManagedFolderNodeInfo{}, err
	}
	node, err := h.store.MediaManagerFolderTree(ctx, store.LibraryID(libraryID), root, depth, scope.LibraryFilter())
	if err != nil {
		return ManagedFolderNodeInfo{}, err
	}
	return managedFolderNodeInfo(node), nil
}

func (h *Handler) mediaManagerItems(ctx context.Context, scope auth.Scope, req request, withDiskTags, withSidecars bool) (MediaManagerItemsResultInfo, error) {
	if h.store == nil {
		return MediaManagerItemsResultInfo{Items: []MediaManagerItemInfo{}}, nil
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return MediaManagerItemsResultInfo{}, clientError("libraryID is required")
	}
	res, err := h.store.MediaManagerItems(ctx, scope.LibraryFilter(), store.MediaManagerItemQuery{
		LibraryID:         store.LibraryID(libraryID),
		FolderPath:        stringVar(req, "folderPath"),
		IncludeSubfolders: boolVar(req, "includeSubfolders"),
		Filter:            trimmedVariable(req, "filter"),
		Search:            stringVar(req, "search"),
		Limit:             boundedIntVar(req, "limit", 100, 500),
		Offset:            nonNegativeIntVar(req, "offset"),
	})
	if err != nil {
		return MediaManagerItemsResultInfo{}, err
	}
	var units map[string]store.FileUnit
	if withSidecars {
		paths := make([]string, 0, len(res.Items))
		for _, item := range res.Items {
			if item.FilePath != "" {
				paths = append(paths, item.FilePath)
			}
		}
		// Companions are best effort: without them the page still lists its items.
		units, _ = h.store.ResolveFileUnits(ctx, store.LibraryID(libraryID), paths)
	}
	items := make([]MediaManagerItemInfo, len(res.Items))
	for i, item := range res.Items {
		trashedAt := ""
		if item.TrashedAt != nil && !item.TrashedAt.IsZero() {
			trashedAt = item.TrashedAt.UTC().Format(time.RFC3339)
		}
		locks := item.LockedFields
		if locks == nil {
			locks = []string{}
		}
		tags := tagInfos(item.Tags)
		if tags == nil {
			tags = []TagInfo{}
		}
		var diskTags []store.MediaDiskTagEntry
		var sidecars []CompanionSidecarInfo
		if item.FilePath != "" {
			ext := strings.ToLower(filepath.Ext(item.FilePath))
			isHeavyVideo := ext == ".mkv" || ext == ".mka" || ext == ".mks" || ext == ".webm" || ext == ".avi"
			if withDiskTags && !isHeavyVideo && item.SizeBytes <= 64<<20 {
				if dt, dtErr := h.store.MediaDiskTags(ctx, item.LibraryID, item.ID, item.FilePath, locks, scope.LibraryFilter()); dtErr == nil && len(dt) > 0 {
					diskTags = dt
				}
			}
			if unit := units[item.FilePath]; len(unit.Companions) > 0 {
				sidecars = make([]CompanionSidecarInfo, 0, len(unit.Companions))
				for _, c := range unit.Companions {
					sidecars = append(sidecars, CompanionSidecarInfo{
						Ext:       strings.ToLower(filepath.Ext(c.RelPath)),
						RelPath:   c.RelPath,
						FileName:  filepath.Base(c.RelPath),
						Kind:      c.Kind,
						SizeBytes: c.SizeBytes,
						Writable:  c.RewritePaths,
					})
				}
			}
		}
		items[i] = MediaManagerItemInfo{
			ID:             string(item.ID),
			LibraryID:      string(item.LibraryID),
			Title:          item.Title,
			SortTitle:      item.SortTitle,
			Year:           item.Year,
			Summary:        item.Summary,
			Kind:           item.Kind,
			MediaClass:     string(item.MediaClass),
			FilePath:       item.FilePath,
			FileName:       item.FileName,
			FolderPath:     item.FolderPath,
			SizeBytes:      item.SizeBytes,
			ArtworkURL:     h.mediaManagerArtworkURL(item.ID),
			Unmatched:      item.Unmatched,
			MissingArtwork: item.MissingArtwork,
			TrashedAt:      trashedAt,
			Tags:           tags,
			LockedFields:   locks,
			DiskTags:       diskTags,
			Sidecars:       sidecars,
		}
	}
	return MediaManagerItemsResultInfo{Total: res.Total, Items: items}, nil
}

func (h *Handler) mediaManagerArtworkURL(id store.MediaID) string {
	if h.artwork == nil {
		return ""
	}
	for _, slot := range []string{artwork.SlotPoster, artwork.SlotThumb, artwork.SlotSquare} {
		if version, ok := h.artwork.ArtworkVersion(id, slot); ok {
			return "/api/media/artwork/" + string(id) + "/" + slot + "?v=" + version
		}
	}
	return ""
}

func (h *Handler) previewManagedMediaMove(ctx context.Context, scope auth.Scope, req request) (ManagedMovePlanInfo, error) {
	if h.store == nil {
		return ManagedMovePlanInfo{}, clientError("store unavailable")
	}
	srcLib, dstLib, dstFolder, paths, err := managedMediaMoveArgs(req)
	if err != nil {
		return ManagedMovePlanInfo{}, err
	}
	plan, err := h.store.PreviewManagedMediaMove(ctx, srcLib, paths, dstLib, dstFolder, scope.LibraryFilter())
	if err != nil {
		return ManagedMovePlanInfo{}, err
	}
	return managedMovePlanInfo(plan), nil
}

func (h *Handler) moveManagedMedia(ctx context.Context, scope auth.Scope, req request) (ManagedMoveResultInfo, error) {
	if h.store == nil {
		return ManagedMoveResultInfo{}, clientError("store unavailable")
	}
	srcLib, dstLib, dstFolder, paths, err := managedMediaMoveArgs(req)
	if err != nil {
		return ManagedMoveResultInfo{}, err
	}
	res, err := h.store.ExecuteManagedMediaMove(
		ctx,
		srcLib,
		paths,
		dstLib,
		dstFolder,
		scope.LibraryWriteFilter(store.LibraryWriteManager),
		time.Now().UTC(),
	)
	if err != nil {
		return ManagedMoveResultInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityManagedFileMove, "path", dstFolder, dstLib); err != nil {
		return ManagedMoveResultInfo{}, err
	}
	items := make([]ManagedMovePlanItemInfo, len(res.Items))
	for i, item := range res.Items {
		items[i] = managedMovePlanItemInfo(item)
	}
	return ManagedMoveResultInfo{
		MovedCount:   res.MovedCount,
		SidecarCount: res.SidecarCount,
		Items:        items,
	}, nil
}

func managedMediaMoveArgs(req request) (srcLib, dstLib store.LibraryID, dstFolder string, paths []string, err error) {
	src := trimmedVariable(req, "sourceLibraryID")
	dst := trimmedVariable(req, "destinationLibraryID")
	if dst == "" {
		dst = src
	}
	dstFolder = stringVar(req, "destinationFolderPath")
	paths, listErr := stringListArg(req, "paths")
	if listErr != nil {
		return "", "", "", nil, listErr
	}
	if src == "" || dstFolder == "" || len(paths) == 0 {
		return "", "", "", nil, clientError("sourceLibraryID, destinationFolderPath, and paths are required")
	}
	return store.LibraryID(src), store.LibraryID(dst), dstFolder, paths, nil
}

func stringListArg(req request, key string) ([]string, error) {
	raw, present := req.Variables[key]
	if !present || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, clientError(key + " must be a list of strings")
	}
	out := make([]string, 0, len(items))
	for _, entry := range items {
		s, ok := entry.(string)
		if !ok {
			return nil, clientError(key + " must be a list of strings")
		}
		out = append(out, s)
	}
	return out, nil
}

func managedMovePlanItemInfo(item store.ManagedMovePlanItem) ManagedMovePlanItemInfo {
	return ManagedMovePlanItemInfo{
		SourcePath:      item.SourcePath,
		DestinationPath: item.DestinationPath,
		Kind:            item.Kind,
		MediaID:         item.MediaID,
		Conflict:        item.Conflict,
		ConflictReason:  item.ConflictReason,
	}
}

func managedMovePlanInfo(plan store.ManagedMovePlan) ManagedMovePlanInfo {
	items := make([]ManagedMovePlanItemInfo, len(plan.Items))
	for i, item := range plan.Items {
		items[i] = managedMovePlanItemInfo(item)
	}
	return ManagedMovePlanInfo{
		SourceLibraryID:      string(plan.SourceLibraryID),
		DestinationLibraryID: string(plan.DestinationLibraryID),
		DestinationFolder:    plan.DestinationFolder,
		Items:                items,
		SidecarCount:         plan.SidecarCount,
		HasConflicts:         plan.HasConflicts,
	}
}

func (h *Handler) folderMetadata(ctx context.Context, scope auth.Scope, req request) (FolderMetadataInfo, error) {
	if h.store == nil {
		return FolderMetadataInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	folderPath := stringVar(req, "folderPath")
	if libraryID == "" || strings.TrimSpace(folderPath) == "" {
		return FolderMetadataInfo{}, clientError("libraryID and folderPath are required")
	}
	meta, err := h.store.FolderMetadata(ctx, store.LibraryID(libraryID), folderPath, scope.LibraryFilter())
	if err != nil {
		return FolderMetadataInfo{}, err
	}
	return folderMetadataInfo(meta), nil
}

func (h *Handler) setFolderMetadata(ctx context.Context, scope auth.Scope, req request) (FolderMetadataInfo, error) {
	if h.store == nil {
		return FolderMetadataInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	folderPath := stringVar(req, "folderPath")
	if libraryID == "" || strings.TrimSpace(folderPath) == "" {
		return FolderMetadataInfo{}, clientError("libraryID and folderPath are required")
	}
	v := newVars(req)
	patch := store.FolderMetadataPatch{}
	if title, ok := v.String("title"); ok {
		patch.Title = &title
	}
	if sortTitle, ok := v.String("sortTitle"); ok {
		patch.SortTitle = &sortTitle
	}
	if summary, ok := v.String("summary"); ok {
		patch.Summary = &summary
	}
	if year, ok := v.Number("year"); ok {
		if year != math.Trunc(year) || year < 0 || year > 9999 {
			return FolderMetadataInfo{}, clientError("year must be a whole number from 0 to 9999")
		}
		y := int(year)
		patch.Year = &y
	}
	if err := v.Err(); err != nil {
		return FolderMetadataInfo{}, err
	}
	if tags, err := stringListArg(req, "tags"); err != nil {
		return FolderMetadataInfo{}, err
	} else if _, present := req.Variables["tags"]; present {
		patch.Tags = &tags
	}
	if locks, err := stringListArg(req, "fieldLocks"); err != nil {
		return FolderMetadataInfo{}, err
	} else if _, present := req.Variables["fieldLocks"]; present {
		patch.FieldLocks = &locks
	}
	meta, err := h.store.SetFolderMetadata(
		ctx,
		store.LibraryID(libraryID),
		folderPath,
		patch,
		scope.LibraryWriteFilter(store.LibraryWriteManager),
		time.Now().UTC(),
	)
	if err != nil {
		return FolderMetadataInfo{}, err
	}
	_ = h.logActivity(ctx, scope, store.ActivityMediaMetadataEdit, "folder", meta.Path, store.LibraryID(libraryID))
	return folderMetadataInfo(meta), nil
}
