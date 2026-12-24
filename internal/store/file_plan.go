package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
)

// Op-batch kinds for unified FilePlan operations (ADR-0258).
const (
	opKindFileRename    = "file-rename"
	opKindFileTrash     = "file-trash"
	opKindFileHygiene   = "file-hygiene"
	opKindFileWriteTags = "file-write-tags"
)

// Tag writeback policy modes (ADR-0258).
const (
	TagWritebackOff        = "off"
	TagWritebackManualOnly = "manual-only"
	TagWritebackOnEdit     = "on-edit"
)

const errEncryptedFileManagement = "file management is unavailable for encrypted libraries"

// FileManagementPolicy is the per-library file management configuration stored
// in library_file_policy (ADR-0258).
type FileManagementPolicy struct {
	PresetID                string                  `json:"presetId,omitempty"`
	CustomTemplate          string                  `json:"customTemplate,omitempty"`
	CollisionPolicy         OrganizeCollisionPolicy `json:"collisionPolicy,omitempty"`
	PruneEmptyDirs          bool                    `json:"pruneEmptyDirs,omitempty"`
	KeepCurrentRoot         bool                    `json:"keepCurrentRoot"`
	TargetRoot              string                  `json:"targetRoot,omitempty"`
	TagWritebackMode        string                  `json:"tagWritebackMode,omitempty"`
	SidecarWritebackEnabled bool                    `json:"sidecarWritebackEnabled,omitempty"`
	EmbedArtwork            bool                    `json:"embedArtwork,omitempty"`
	UpdatedAt               time.Time               `json:"updatedAt,omitempty"`
}

// DefaultFileManagementPolicy returns the safe default policy for a Library:
// tag writeback off, keep current root, fail on collision.
func DefaultFileManagementPolicy() FileManagementPolicy {
	return FileManagementPolicy{
		CollisionPolicy:  OrganizeCollisionFail,
		KeepCurrentRoot:  true,
		TagWritebackMode: TagWritebackOff,
	}
}

func normalizeFileManagementPolicy(p FileManagementPolicy) (FileManagementPolicy, error) {
	if p.CollisionPolicy == "" {
		p.CollisionPolicy = OrganizeCollisionFail
	}
	switch p.CollisionPolicy {
	case OrganizeCollisionFail, OrganizeCollisionSkip, OrganizeCollisionSuffix, OrganizeCollisionTrashExisting:
	default:
		return FileManagementPolicy{}, ValidationError("unknown collision policy: " + string(p.CollisionPolicy))
	}
	if p.TagWritebackMode == "" {
		p.TagWritebackMode = TagWritebackOff
	}
	switch p.TagWritebackMode {
	case TagWritebackOff, TagWritebackManualOnly, TagWritebackOnEdit:
	default:
		return FileManagementPolicy{}, ValidationError("unknown tag writeback mode: " + p.TagWritebackMode)
	}
	p.CustomTemplate = strings.TrimSpace(p.CustomTemplate)
	if p.CustomTemplate != "" {
		if _, err := parseOrganizeTemplate(p.CustomTemplate); err != nil {
			return FileManagementPolicy{}, err
		}
	}
	if p.TargetRoot == "" {
		p.KeepCurrentRoot = true
	}
	return p, nil
}

func (s *Store) rejectEncryptedFileManagementTx(ctx context.Context, q queryRower, libraryID LibraryID) error {
	var encrypted bool
	err := q.QueryRowContext(ctx, `SELECT encrypted FROM library WHERE id = ?`, libraryID).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("unknown library")
	}
	if err != nil {
		return err
	}
	if encrypted {
		return ValidationError(errEncryptedFileManagement)
	}
	return nil
}

// LibraryFileManagementPolicy returns the per-library FileManagementPolicy, or
// DefaultFileManagementPolicy when none has been configured yet.
func (s *Store) LibraryFileManagementPolicy(ctx context.Context, libraryID LibraryID, filter LibraryFilter) (FileManagementPolicy, error) {
	if libraryID == "" {
		return FileManagementPolicy{}, ValidationError("library id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FileManagementPolicy{}, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return FileManagementPolicy{}, err
	}
	if !visible {
		return FileManagementPolicy{}, ValidationError("unknown library")
	}
	return s.loadLibraryFilePolicySQL(ctx, s.catalogR, libraryID)
}

func (s *Store) loadLibraryFilePolicySQL(ctx context.Context, q queryRower, libraryID LibraryID) (FileManagementPolicy, error) {
	var raw string
	var updatedMS int64
	err := q.QueryRowContext(ctx,
		`SELECT policy_json, updated_at_ms FROM library_file_policy WHERE library_id = ?`,
		libraryID,
	).Scan(&raw, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultFileManagementPolicy(), nil
	}
	if err != nil {
		return FileManagementPolicy{}, err
	}
	p := DefaultFileManagementPolicy()
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return FileManagementPolicy{}, err
	}
	p.UpdatedAt = millisToTime(updatedMS)
	return p, nil
}

// SetLibraryFileManagementPolicy validates and persists a Library's
// FileManagementPolicy under live Reveal/PIN write-scope checks and audits the
// update in the activity log.
func (s *Store) SetLibraryFileManagementPolicy(
	ctx context.Context,
	libraryID LibraryID,
	policy FileManagementPolicy,
	filter LibraryFilter,
	now time.Time,
) (FileManagementPolicy, error) {
	if libraryID == "" {
		return FileManagementPolicy{}, ValidationError("library id is required")
	}
	normalized, err := normalizeFileManagementPolicy(policy)
	if err != nil {
		return FileManagementPolicy{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FileManagementPolicy{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return FileManagementPolicy{}, err
	}
	defer release()

	if err := s.rejectEncryptedFileManagementTx(ctx, tx, libraryID); err != nil {
		return FileManagementPolicy{}, err
	}
	if normalized.TargetRoot != "" {
		roots, rErr := s.visibleLibraryRootsLocked(ctx, libraryID, live)
		if rErr != nil {
			return FileManagementPolicy{}, rErr
		}
		cleanTarget := filepath.Clean(normalized.TargetRoot)
		if !slices.ContainsFunc(roots, func(r string) bool { return filepath.Clean(r) == cleanTarget }) {
			return FileManagementPolicy{}, ValidationError("target root is not a visible root of this library")
		}
	}

	normalized.UpdatedAt = now.UTC()
	raw, err := json.Marshal(normalized)
	if err != nil {
		return FileManagementPolicy{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO library_file_policy(library_id, policy_json, updated_at_ms)
		VALUES (?, ?, ?)
		ON CONFLICT(library_id) DO UPDATE SET
			policy_json = excluded.policy_json,
			updated_at_ms = excluded.updated_at_ms
	`, libraryID, string(raw), timeToMillis(now.UTC())); err != nil {
		return FileManagementPolicy{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return FileManagementPolicy{}, err
	}
	if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     ActivityFilePolicyUpdate,
		LibraryID:  libraryID,
		TargetType: "library",
		TargetID:   string(libraryID),
	}); err != nil {
		return FileManagementPolicy{}, err
	}
	return normalized, nil
}

// ---- Disk Hygiene Audit ----

// DiskHygieneCategory identifies one finding category from AuditLibraryDiskHygiene.
type DiskHygieneCategory string

const (
	HygieneOrphanSidecars DiskHygieneCategory = "orphan-sidecars"
	HygieneEmptyDirs      DiskHygieneCategory = "empty-dirs"
	HygieneJunkFiles      DiskHygieneCategory = "junk-files"
	HygieneTagDrift       DiskHygieneCategory = "tag-drift"
	HygieneNamingDrift    DiskHygieneCategory = "naming-drift"
	HygieneDuplicates     DiskHygieneCategory = "duplicates"
)

// DiskHygieneFinding is one actionable finding returned by AuditLibraryDiskHygiene.
type DiskHygieneFinding struct {
	Category      DiskHygieneCategory `json:"category"`
	Path          string              `json:"path,omitempty"`
	SuggestedPath string              `json:"suggestedPath,omitempty"`
	MediaID       MediaID             `json:"mediaId,omitempty"`
	Reason        string              `json:"reason"`
	SizeBytes     int64               `json:"sizeBytes,omitempty"`
	Reclaimable   bool                `json:"reclaimable,omitempty"`
}

// DiskHygieneReport summarizes all hygiene findings for a single Library.
type DiskHygieneReport struct {
	LibraryID LibraryID            `json:"libraryId"`
	Findings  []DiskHygieneFinding `json:"findings"`
	Counts    map[string]int       `json:"counts"`
}

// AuditLibraryDiskHygiene scans a visible Library's roots and catalog state to
// report orphan-sidecars, empty-dirs, junk-files, tag-drift, naming-drift, and
// duplicates. Pure read; refuses encrypted libraries.
func (s *Store) AuditLibraryDiskHygiene(
	ctx context.Context,
	libraryID LibraryID,
	spec *sdk.FileManagementSpec,
	filter LibraryFilter,
) (DiskHygieneReport, error) {
	if libraryID == "" {
		return DiskHygieneReport{}, ValidationError("library id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return DiskHygieneReport{}, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return DiskHygieneReport{}, err
	}
	if !visible {
		return DiskHygieneReport{}, ValidationError("unknown library")
	}
	return s.auditLibraryDiskHygieneLocked(ctx, s.catalogR, libraryID, spec, filter)
}

func (s *Store) auditLibraryDiskHygieneLocked(
	ctx context.Context,
	q catalogQueryer,
	libraryID LibraryID,
	spec *sdk.FileManagementSpec,
	filter LibraryFilter,
) (DiskHygieneReport, error) {
	if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
		return DiskHygieneReport{}, err
	}

	spec, interactive, err := s.resolveLibraryFileSpecLocked(ctx, q, libraryID, spec, nil)
	if err != nil {
		return DiskHygieneReport{}, err
	}
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return DiskHygieneReport{}, err
	}
	policy, err := s.loadLibraryFilePolicySQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return DiskHygieneReport{}, err
	}

	report := DiskHygieneReport{
		LibraryID: libraryID,
		Findings:  []DiskHygieneFinding{},
		Counts:    map[string]int{},
	}

	// Build cataloged media path map and check duplicates & tag-drift.
	normKey := s.newPlanPaths().lexicalKey

	catalogedPaths := map[string]MediaID{}
	oshashMedia := map[string][]struct {
		mediaID MediaID
		path    string
		size    int64
	}{}

	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT m.id, f.path, f.size_bytes, f.oshash, f.last_tag_hash, f.last_tag_sync_ms
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
		ORDER BY m.id, f.path
	`, libraryID)
	if err != nil {
		return DiskHygieneReport{}, err
	}
	for rows.Next() {
		var mediaID MediaID
		var p, oshash, lastTagHash string
		var sizeBytes, lastTagSyncMS int64
		if err := rows.Scan(&mediaID, &p, &sizeBytes, &oshash, &lastTagHash, &lastTagSyncMS); err != nil {
			_ = rows.Close()
			return DiskHygieneReport{}, err
		}
		catalogedPaths[normKey(p)] = mediaID
		if oshash != "" {
			oshashMedia[oshash] = append(oshashMedia[oshash], struct {
				mediaID MediaID
				path    string
				size    int64
			}{mediaID: mediaID, path: p, size: sizeBytes})
		}
		if spec != nil && spec.TagWriteback != nil && policy.TagWritebackMode != TagWritebackOff &&
			(policy.SidecarWritebackEnabled || !strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(p)), "-sidecar")) {
			catalogTags, cErr := mediaCatalogTagMapSQL(ctx, q, mediaID)
			if cErr == nil && len(catalogTags) > 0 {
				writeTags := mapCatalogTagsForWriteback(catalogTags, p, spec, nil)
				if len(writeTags) == 0 {
					continue
				}
				expectedHash := hashCatalogTagMap(writeTags)
				drifted := lastTagHash == "" || lastTagSyncMS == 0 || lastTagHash != expectedHash
				if !drifted {
					if diskTags := readDiskTagsForPath(ctx, q, libraryID, p); diskTags != nil {
						for k, vals := range writeTags {
							diskVals := diskTags[k]
							if len(diskVals) == 0 {
								diskVals = diskTags[strings.ToLower(k)]
							}
							if strings.Join(vals, "; ") != strings.Join(diskVals, "; ") {
								drifted = true
								break
							}
						}
					}
				}
				if drifted {
					report.Findings = append(report.Findings, DiskHygieneFinding{
						Category: HygieneTagDrift,
						Path:     p,
						MediaID:  mediaID,
						Reason:   "catalog metadata differs from on-disk tags",
					})
				}
			}
		}
	}
	if err := rows.Close(); err != nil {
		return DiskHygieneReport{}, err
	}
	if err := rows.Err(); err != nil {
		return DiskHygieneReport{}, err
	}

	// Duplicates: >1 distinct Media sharing a non-empty oshash.
	for _, group := range oshashMedia {
		distinct := map[MediaID]bool{}
		for _, item := range group {
			distinct[item.mediaID] = true
		}
		if len(distinct) < 2 {
			continue
		}
		for _, item := range group {
			report.Findings = append(report.Findings, DiskHygieneFinding{
				Category:    HygieneDuplicates,
				Path:        item.path,
				MediaID:     item.mediaID,
				Reason:      "duplicate content hash shared with another media item",
				SizeBytes:   item.size,
				Reclaimable: true,
			})
		}
	}

	// Build set of known sidecar extensions for orphan-sidecar detection.
	knownSidecarExts := map[string]bool{}
	for _, ext := range coreBaseCaptionExts {
		knownSidecarExts[ext] = true
	}
	for _, ext := range interactive {
		if norm := normalizeDotExt(ext); norm != "" {
			knownSidecarExts[norm] = true
		}
	}
	if spec != nil {
		for _, sc := range spec.CompanionSidecars {
			for _, ext := range sc.Extensions {
				if norm := normalizeDotExt(ext); norm != "" {
					knownSidecarExts[norm] = true
				}
			}
		}
	}

	var junkGlobs []string
	flagOrphans := true
	if spec != nil && spec.HygieneRules != nil {
		junkGlobs = spec.HygieneRules.JunkGlobs
		flagOrphans = spec.HygieneRules.FlagUnmatchedSidecars
	}

	foreignRoots, err := s.otherLibraryRoots(ctx, libraryID, normKey)
	if err != nil {
		return DiskHygieneReport{}, err
	}
	var folderFixed []string
	for _, rule := range buildMergedCompanionRules(spec, interactive) {
		if rule.matchMode == "folder-fixed" {
			folderFixed = append(folderFixed, rule.fixedNames...)
		}
	}

	// Walk each visible root (skipping symlinks and .beamfall-trash).
	for _, root := range roots {
		cleanRoot := filepath.Clean(root)
		// Collect all claimed companion paths per directory by resolving
		// FileUnits for cataloged media files under this root.
		claimedCompanions := map[string]bool{}
		for pKey := range catalogedPaths {
			if !pathWithinRoot(cleanRoot, pKey) {
				continue
			}
			// We resolve using the original path by walking below, or look up directly.
		}
		// Walk directories to find junk files, empty dirs, and orphan sidecars.
		dirFiles := map[string][]string{}
		dirEntriesCount := map[string]int{}
		var visitedDirs []string

		walkErr := filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if path == cleanRoot {
				visitedDirs = append(visitedDirs, path)
				return nil
			}
			name := d.Name()
			if name == managedFileTrashDir {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			parent := filepath.Dir(path)
			dirEntriesCount[parent]++
			if d.IsDir() && foreignRoots[normKey(path)] {
				return filepath.SkipDir
			}
			if d.IsDir() {
				visitedDirs = append(visitedDirs, path)
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if matchesAnyJunkGlob(name, junkGlobs) {
				var sz int64
				if info, iErr := d.Info(); iErr == nil {
					sz = info.Size()
				}
				report.Findings = append(report.Findings, DiskHygieneFinding{
					Category:    HygieneJunkFiles,
					Path:        path,
					Reason:      "matches library junk file rule",
					SizeBytes:   sz,
					Reclaimable: true,
				})
				return nil
			}
			dirFiles[parent] = append(dirFiles[parent], path)
			return nil
		})
		if walkErr != nil {
			return DiskHygieneReport{}, walkErr
		}

		// Empty directories (excluding root itself).
		for _, dir := range visitedDirs {
			if dir == cleanRoot {
				continue
			}
			if dirEntriesCount[dir] == 0 {
				report.Findings = append(report.Findings, DiskHygieneFinding{
					Category:    HygieneEmptyDirs,
					Path:        dir,
					Reason:      "directory is empty",
					Reclaimable: true,
				})
			}
		}

		// Orphan sidecars: resolve file units for cataloged media files in each dir.
		if flagOrphans {
			for _, files := range dirFiles {
				for _, f := range files {
					if _, isMedia := catalogedPaths[normKey(f)]; !isMedia {
						continue
					}
					unit, uErr := s.resolveFileUnitLocked(ctx, s.catalogR, libraryID, f, spec, interactive)
					if uErr != nil {
						continue
					}
					for _, c := range unit.Companions {
						claimedCompanions[normKey(c.Path)] = true
					}
				}
			}
			// Folder-level files sit above or beside several media.
			mediaDirs := map[string]bool{}
			for path := range catalogedPaths {
				for dir := filepath.Dir(path); pathWithinRoot(normKey(cleanRoot), dir) && !mediaDirs[dir]; dir = filepath.Dir(dir) {
					mediaDirs[dir] = true
				}
			}
			for _, files := range dirFiles {
				for _, f := range files {
					k := normKey(f)
					if _, isMedia := catalogedPaths[k]; isMedia {
						continue
					}
					if claimedCompanions[k] || matchesFixedName(folderFixed, strings.ToLower(filepath.Base(f))) && mediaDirs[filepath.Dir(k)] {
						continue
					}
					ext := strings.ToLower(filepath.Ext(f))
					if knownSidecarExts[ext] {
						var sz int64
						if info, iErr := os.Lstat(f); iErr == nil {
							sz = info.Size()
						}
						report.Findings = append(report.Findings, DiskHygieneFinding{
							Category:    HygieneOrphanSidecars,
							Path:        f,
							Reason:      "sidecar file is not matched to any cataloged media file",
							SizeBytes:   sz,
							Reclaimable: true,
						})
					}
				}
			}
		}
	}

	// Naming drift: if library has an effective template (policy or default preset).
	activeTemplate := resolveEffectiveTemplate(policy, spec)
	if activeTemplate != "" && len(roots) > 0 {
		plan, _, pErr := s.organizePlanWithOptionsLocked(ctx, s.catalogR, libraryID, OrganizeOptions{
			Template:        activeTemplate,
			TargetRoot:      policy.TargetRoot,
			KeepCurrentRoot: policy.KeepCurrentRoot,
			CollisionPolicy: policy.CollisionPolicy,
			Spec:            spec,
		}, roots)
		if pErr == nil {
			for _, m := range plan {
				report.Findings = append(report.Findings, DiskHygieneFinding{
					Category:      HygieneNamingDrift,
					Path:          m.oldPath,
					SuggestedPath: m.newPath,
					MediaID:       m.mediaID,
					Reason:        "path does not match configured naming template",
				})
			}
		}
	}

	sort.Slice(report.Findings, func(i, j int) bool {
		a, b := report.Findings[i], report.Findings[j]
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.MediaID < b.MediaID
	})
	for _, f := range report.Findings {
		report.Counts[string(f.Category)]++
	}
	return report, nil
}

func matchesAnyJunkGlob(name string, globs []string) bool {
	lowerName := strings.ToLower(name)
	for _, g := range globs {
		if ok, err := filepath.Match(strings.ToLower(g), lowerName); err == nil && ok {
			return true
		}
	}
	return false
}

func resolveEffectiveTemplate(policy FileManagementPolicy, spec *sdk.FileManagementSpec) string {
	if strings.TrimSpace(policy.CustomTemplate) != "" {
		return strings.TrimSpace(policy.CustomTemplate)
	}
	if spec == nil {
		return ""
	}
	if policy.PresetID != "" {
		for _, p := range spec.Presets {
			if p.ID == policy.PresetID {
				return p.Template
			}
		}
	}
	for _, p := range spec.Presets {
		if p.Default {
			return p.Template
		}
	}
	return ""
}

// ---- Unified FilePlan Envelope ----

// FilePlanKind names the mutation verb for FilePlanPreview / FilePlanApply.
type FilePlanKind string

const (
	FilePlanRename    FilePlanKind = "rename"
	FilePlanMove      FilePlanKind = "move"
	FilePlanOrganize  FilePlanKind = "organize"
	FilePlanTrash     FilePlanKind = "trash"
	FilePlanHygiene   FilePlanKind = "hygiene"
	FilePlanWriteTags FilePlanKind = "write-tags"
	FilePlanReadTags  FilePlanKind = "tag-readback"
)

// FilePlanRequest describes one preview or apply request for the unified
// file management engine (ADR-0258).
type FilePlanRequest struct {
	LibraryID          LibraryID             `json:"libraryId"`
	Kind               FilePlanKind          `json:"kind"`
	ExpectedPlanHash   string                `json:"expectedPlanHash,omitempty"`
	Renames            []ManagedPathRename   `json:"renames,omitempty"`
	Paths              []string              `json:"paths,omitempty"`
	DestinationLibrary LibraryID             `json:"destinationLibrary,omitempty"`
	DestinationFolder  string                `json:"destinationFolder,omitempty"`
	Organize           *OrganizeOptions      `json:"organize,omitempty"`
	HygieneCategories  []DiskHygieneCategory `json:"hygieneCategories,omitempty"`
	MediaIDs           []MediaID             `json:"mediaIds,omitempty"`
	Fields             []string              `json:"fields,omitempty"`
	ExcludedIndices    []int                 `json:"excludedIndices,omitempty"`
}

// FilePlanTagDiff describes one before/after tag change in a write-tags action.
type FilePlanTagDiff struct {
	Field    string `json:"field"`
	OldValue string `json:"oldValue"`
	NewValue string `json:"newValue"`
	Source   string `json:"source,omitempty"`
}

// FilePlanAction is one planned filesystem or tag-writeback step in a FilePlan.
type FilePlanAction struct {
	Op            string            `json:"op"`
	MediaID       MediaID           `json:"mediaId,omitempty"`
	SourcePath    string            `json:"sourcePath"`
	TargetPath    string            `json:"targetPath,omitempty"`
	Companions    []string          `json:"companions,omitempty"`
	TagDiffs      []FilePlanTagDiff `json:"tagDiffs,omitempty"`
	TrashExisting bool              `json:"trashExisting,omitempty"`
	Conflict      bool              `json:"conflict,omitempty"`
	ConflictMsg   string            `json:"conflictMsg,omitempty"`

	// companionMoves are the moves behind Companions, and displaced is the file
	// TrashExisting replaces. Apply uses these and never looks for others.
	companionMoves []companionMovePlan
	displaced      plannedEntry
}

// FilePlan is the deterministic dry-run output of FilePlanPreview.
type FilePlan struct {
	pruneEmptyDirs bool
	LibraryID      LibraryID        `json:"libraryId"`
	Kind           FilePlanKind     `json:"kind"`
	PlanHash       string           `json:"planHash"`
	Actions        []FilePlanAction `json:"actions"`
	HasConflicts   bool             `json:"hasConflicts"`
}

// FileActionResult reports the per-action outcome of FilePlanApply.
type FileActionResult struct {
	Op         string  `json:"op"`
	MediaID    MediaID `json:"mediaId,omitempty"`
	SourcePath string  `json:"sourcePath"`
	TargetPath string  `json:"targetPath,omitempty"`
	Applied    bool    `json:"applied"`
	Skipped    bool    `json:"skipped,omitempty"`
	Error      string  `json:"error,omitempty"`
}

// FileBatchSummary is a single entry returned by RecentBatches.
type FileBatchSummary struct {
	ID        string    `json:"id"`
	LibraryID LibraryID `json:"libraryId,omitempty"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"createdAt"`
	UndoneAt  time.Time `json:"undoneAt,omitempty"`
	ItemCount int       `json:"itemCount"`
	CanUndo   bool      `json:"canUndo"`
}

func computeFilePlanHash(plan FilePlan) (string, error) {
	payload := struct {
		LibraryID      LibraryID        `json:"libraryId"`
		Kind           FilePlanKind     `json:"kind"`
		Actions        []FilePlanAction `json:"actions"`
		PruneEmptyDirs bool             `json:"pruneEmptyDirs,omitempty"`
		Files          []string         `json:"files,omitempty"`
	}{
		LibraryID:      plan.LibraryID,
		Kind:           plan.Kind,
		Actions:        plan.Actions,
		PruneEmptyDirs: plan.pruneEmptyDirs,
	}
	// A companion or replaced file that changed makes the preview stale.
	for _, act := range plan.Actions {
		for _, c := range act.companionMoves {
			payload.Files = append(payload.Files, fileStamp(c.oldPath, c.info), c.newPath)
		}
		if act.TrashExisting {
			payload.Files = append(payload.Files, fileStamp(act.displaced.path, act.displaced.info))
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// FilePlanPreview computes a deterministic dry-run FilePlan and SHA-256
// PlanHash. Pure read; Reveal/library filtered; refuses encrypted libraries.
func (s *Store) FilePlanPreview(
	ctx context.Context,
	req FilePlanRequest,
	spec *sdk.FileManagementSpec,
	filter LibraryFilter,
) (FilePlan, error) {
	if req.LibraryID == "" {
		return FilePlan{}, ValidationError("library id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FilePlan{}, err
	}
	visible, err := s.libraryVisibleLocked(ctx, req.LibraryID, filter)
	if err != nil {
		return FilePlan{}, err
	}
	if !visible {
		return FilePlan{}, ValidationError("unknown library")
	}
	if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, req.LibraryID); err != nil {
		return FilePlan{}, err
	}
	return s.buildFilePlanLocked(ctx, s.catalogR, req, spec, filter)
}

type catalogQueryer interface {
	rowsQueryer
	queryRower
}

func (s *Store) buildFilePlanLocked(
	ctx context.Context,
	q catalogQueryer,
	req FilePlanRequest,
	spec *sdk.FileManagementSpec,
	filter LibraryFilter,
) (FilePlan, error) {
	spec, _, err := s.resolveLibraryFileSpecLocked(ctx, q, req.LibraryID, spec, nil)
	if err != nil {
		return FilePlan{}, err
	}
	roots, err := s.visibleLibraryRootsLocked(ctx, req.LibraryID, filter)
	if err != nil {
		return FilePlan{}, err
	}

	plan := FilePlan{
		LibraryID: req.LibraryID,
		Kind:      req.Kind,
		Actions:   []FilePlanAction{},
	}

	switch req.Kind {
	case FilePlanRename:
		if len(req.Renames) == 0 {
			return FilePlan{}, ValidationError("at least one rename is required")
		}
		paths, names := s.newPlanPaths(), newPlannedNames()
		for _, r := range req.Renames {
			if err := validateManagedName(r.Name); err != nil {
				return FilePlan{}, err
			}
			src, root, err := s.managedExistingPathLocked(ctx, req.LibraryID, r.Path, filter)
			if err != nil {
				return FilePlan{}, err
			}
			if src.Path == root {
				return FilePlan{}, ValidationError("library root cannot be renamed")
			}
			target := filepath.Join(filepath.Dir(src.Path), r.Name)
			if err := validateManagedTarget(root, target); err != nil {
				return FilePlan{}, err
			}
			if src.Path == target {
				continue
			}
			var mediaID MediaID
			var unit FileUnit
			if src.Kind == "file" {
				if id, _, mErr := s.mediaForManagedFilePath(ctx, req.LibraryID, src.Path); mErr == nil {
					mediaID = id
				}
				// Only a cataloged file takes companions along.
				if mediaID != "" {
					unit, err = s.resolveFileUnitLocked(ctx, q, req.LibraryID, src.Path, spec, nil)
					if err != nil {
						return FilePlan{}, err
					}
				}
			}
			current, err := paths.onDisk(root, src.Path)
			if err != nil {
				return FilePlan{}, err
			}
			existing, err := paths.onDisk(root, target)
			if err != nil {
				return FilePlan{}, err
			}
			companions, problem, err := paths.planCompanions(unit, target, root, root, names)
			if err != nil {
				return FilePlan{}, err
			}
			conflictMsg := ""
			key := paths.key(target)
			if _, taken := names.targets[key]; taken {
				conflictMsg = "duplicate rename target in batch: " + target
			} else if existing.info != nil && !existing.is(current) {
				conflictMsg = "rename target already exists: " + target
			} else {
				conflictMsg = problem
			}
			names.targets[key] = mediaID
			paths.claim(companions, mediaID, names, conflictMsg == "")
			if conflictMsg != "" {
				plan.HasConflicts = true
			}
			plan.Actions = append(plan.Actions, FilePlanAction{
				Op:             "rename",
				MediaID:        mediaID,
				SourcePath:     src.Path,
				TargetPath:     target,
				Companions:     companionPaths(companions),
				Conflict:       conflictMsg != "",
				ConflictMsg:    conflictMsg,
				companionMoves: companions,
			})
		}

	case FilePlanMove:
		destLib := req.DestinationLibrary
		if destLib == "" {
			destLib = req.LibraryID
		}
		mp, _, err := s.buildManagedMediaMovePlanLocked(ctx, req.LibraryID, req.Paths, destLib, req.DestinationFolder, filter, spec)
		if err != nil {
			return FilePlan{}, err
		}
		plan.HasConflicts = mp.HasConflicts
		for _, item := range mp.Items {
			if item.Kind != "sidecar" {
				plan.Actions = append(plan.Actions, FilePlanAction{
					Op:          "move",
					MediaID:     MediaID(item.MediaID),
					SourcePath:  item.SourcePath,
					TargetPath:  item.DestinationPath,
					Conflict:    item.Conflict,
					ConflictMsg: item.ConflictReason,
				})
				continue
			}
			// The plan lists each file's sidecars right after it.
			if item.MediaID == "" || len(plan.Actions) == 0 {
				continue
			}
			act := &plan.Actions[len(plan.Actions)-1]
			info, stErr := os.Lstat(item.SourcePath)
			if stErr != nil {
				return FilePlan{}, stErr
			}
			act.companionMoves = append(act.companionMoves, companionMovePlan{
				oldPath: item.SourcePath,
				newPath: item.DestinationPath,
				oldRel:  filepath.Base(item.SourcePath),
				newRel:  filepath.Base(item.DestinationPath),
				info:    info,
			})
			act.Companions = append(act.Companions, item.SourcePath)
			if item.Conflict && !act.Conflict {
				act.Conflict = true
				act.ConflictMsg = item.ConflictReason + ": " + item.DestinationPath
			}
		}

	case FilePlanOrganize:
		var opts OrganizeOptions
		if req.Organize != nil {
			opts = *req.Organize
		}
		if opts.Spec == nil {
			opts.Spec = spec
		}
		if len(opts.MediaIDs) == 0 && len(req.MediaIDs) > 0 {
			opts.MediaIDs = req.MediaIDs
		}
		if strings.TrimSpace(opts.Template) == "" {
			pol, pErr := s.loadLibraryFilePolicySQL(ctx, q, req.LibraryID)
			if pErr != nil {
				return FilePlan{}, pErr
			}
			opts.Template = resolveEffectiveTemplate(pol, spec)
			if opts.CollisionPolicy == "" {
				opts.CollisionPolicy = pol.CollisionPolicy
			}
			if req.Organize == nil {
				opts.PruneEmptyDirs = pol.PruneEmptyDirs
			}
			if opts.TargetRoot == "" {
				opts.TargetRoot = pol.TargetRoot
			}
		}
		plan.pruneEmptyDirs = opts.PruneEmptyDirs
		opts, err := normalizeOrganizeOptions(opts)
		if err != nil {
			return FilePlan{}, err
		}
		if len(roots) > 0 {
			moves, skipped, mErr := s.organizePlanWithOptionsLocked(ctx, q, req.LibraryID, opts, roots)
			if mErr != nil {
				return FilePlan{}, mErr
			}
			for _, m := range moves {
				if m.conflict {
					plan.HasConflicts = true
				}
				plan.Actions = append(plan.Actions, FilePlanAction{
					Op:             "move",
					MediaID:        m.mediaID,
					SourcePath:     m.oldPath,
					TargetPath:     m.newPath,
					Companions:     companionPaths(m.companions),
					TrashExisting:  m.trashExisting,
					Conflict:       m.conflict,
					ConflictMsg:    m.conflictMsg,
					companionMoves: m.companions,
					displaced:      m.target,
				})
			}
			for _, m := range skipped {
				plan.Actions = append(plan.Actions, FilePlanAction{
					Op:          fileOpSkip,
					MediaID:     m.mediaID,
					SourcePath:  m.oldPath,
					TargetPath:  m.oldPath,
					ConflictMsg: m.conflictMsg,
				})
			}
		}

	case FilePlanTrash:
		if len(req.Paths) == 0 {
			return FilePlan{}, ValidationError("at least one path is required for trash plan")
		}
		for _, p := range req.Paths {
			src, root, err := s.managedExistingPathLocked(ctx, req.LibraryID, p, filter)
			if err != nil {
				return FilePlan{}, err
			}
			if src.Path == root {
				return FilePlan{}, ValidationError("library root cannot be trashed")
			}
			var mediaID MediaID
			var comps []string
			if src.Kind == "file" {
				if id, _, mErr := s.mediaForManagedFilePath(ctx, req.LibraryID, src.Path); mErr == nil {
					mediaID = id
				}
				unit, uErr := s.resolveFileUnitLocked(ctx, q, req.LibraryID, src.Path, spec, nil)
				if uErr != nil {
					return FilePlan{}, uErr
				}
				if mediaID != "" && unit.movableDirectory(root) {
					if err := s.rejectNestedLibraryRootLocked(ctx, req.LibraryID, root, unit.FolderUnitDir); err != nil {
						return FilePlan{}, err
					}
					plan.Actions = append(plan.Actions, FilePlanAction{Op: "trash", SourcePath: unit.FolderUnitDir})
					continue
				}
				for _, c := range unit.Companions {
					comps = append(comps, c.Path)
				}
			}
			plan.Actions = append(plan.Actions, FilePlanAction{
				Op:         "trash",
				MediaID:    mediaID,
				SourcePath: src.Path,
				Companions: comps,
			})
		}

	case FilePlanHygiene:
		cats := req.HygieneCategories
		if len(cats) == 0 {
			cats = []DiskHygieneCategory{HygieneJunkFiles, HygieneEmptyDirs, HygieneOrphanSidecars}
		}
		allow := map[DiskHygieneCategory]bool{}
		for _, c := range cats {
			allow[c] = true
		}
		pathFilter := map[string]bool{}
		for _, p := range req.Paths {
			pathFilter[filepath.Clean(p)] = true
		}
		report, err := s.auditLibraryDiskHygieneLocked(ctx, q, req.LibraryID, spec, filter)
		if err != nil {
			return FilePlan{}, err
		}
		for _, f := range report.Findings {
			if !allow[f.Category] {
				continue
			}
			if len(pathFilter) > 0 && !pathFilter[filepath.Clean(f.Path)] {
				continue
			}
			switch f.Category {
			case HygieneEmptyDirs:
				plan.Actions = append(plan.Actions, FilePlanAction{
					Op:         "rmdir",
					SourcePath: f.Path,
				})
			case HygieneJunkFiles, HygieneOrphanSidecars:
				plan.Actions = append(plan.Actions, FilePlanAction{
					Op:         "trash",
					SourcePath: f.Path,
				})
			}
		}

	case FilePlanWriteTags:
		pol, pErr := s.loadLibraryFilePolicySQL(ctx, q, req.LibraryID)
		if pErr != nil {
			return FilePlan{}, pErr
		}
		if pol.TagWritebackMode == TagWritebackOff {
			return FilePlan{}, ValidationError("tag writeback is disabled for this library")
		}
		seenTargets := map[string]MediaID{}
		rows, qErr := q.QueryContext(ctx, `
			SELECT m.id, f.path
			FROM media m
			JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
			WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
			ORDER BY m.id, f.path
		`, req.LibraryID)
		if qErr != nil {
			return FilePlan{}, qErr
		}
		idSet := map[MediaID]bool{}
		for _, id := range req.MediaIDs {
			idSet[id] = true
		}
		for rows.Next() {
			var id MediaID
			var p string
			if err := rows.Scan(&id, &p); err != nil {
				_ = rows.Close()
				return FilePlan{}, err
			}
			if len(idSet) > 0 && !idSet[id] {
				continue
			}
			targets := []string{p}
			if pol.SidecarWritebackEnabled && spec != nil && len(spec.CompanionSidecars) != 0 {
				unit, err := s.resolveFileUnitLocked(ctx, q, req.LibraryID, p, spec, nil)
				if err != nil {
					_ = rows.Close()
					return FilePlan{}, err
				}
				for _, c := range unit.Companions {
					// Never write one item over a sidecar that describes more:
					// a folder .nfo, a shared folder or a multi-document file.
					if c.Kind == "metadata" && folderSidecarBelongsTo(ctx, q, req.LibraryID, id, c) &&
						strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(c.Path)), "-sidecar") &&
						!multiBlockNFO(ctx, q, req.LibraryID, c.Path) {
						targets = append(targets, c.Path)
					}
				}
			}
			for _, target := range targets {
				if !pol.SidecarWritebackEnabled && strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(target)), "-sidecar") {
					continue
				}
				physical := target
				if tagwrite.IsProprietaryRAW(target) {
					physical = tagwrite.XMPSidecarPath(target, "")
				}
				if owner, seen := seenTargets[physical]; seen {
					if owner != id {
						_ = rows.Close()
						return FilePlan{}, ValidationError("shared tag target")
					}
					continue
				}
				diffs, err := s.previewWriteTagDiffsSQL(ctx, q, req.LibraryID, id, target, spec, req.Fields)
				if err != nil {
					_ = rows.Close()
					return FilePlan{}, err
				}
				if len(diffs) == 0 {
					continue
				}
				seenTargets[physical] = id
				act := FilePlanAction{Op: "write-tags", MediaID: id, SourcePath: p, TagDiffs: diffs}
				if target != p {
					act.TargetPath = target
				}
				plan.Actions = append(plan.Actions, act)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return FilePlan{}, err
		}

	case FilePlanReadTags:
		rows, qErr := q.QueryContext(ctx, `
			SELECT m.id, f.path
			FROM media m
			JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
			WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
			ORDER BY m.id, f.path
		`, req.LibraryID)
		if qErr != nil {
			return FilePlan{}, qErr
		}
		idSet := map[MediaID]bool{}
		for _, id := range req.MediaIDs {
			idSet[id] = true
		}
		for rows.Next() {
			var id MediaID
			var p string
			if err := rows.Scan(&id, &p); err != nil {
				_ = rows.Close()
				return FilePlan{}, err
			}
			if len(idSet) > 0 && !idSet[id] {
				continue
			}
			diskTags := importableDiskTags(readDiskTagsForPath(ctx, q, req.LibraryID, p), p, spec)
			catalogTags, _ := mediaCatalogTagMapSQL(ctx, q, id)
			lockedSet := map[string]bool{}
			if lRows, lErr := q.QueryContext(ctx,
				`SELECT field FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?, ?)`,
				id, MutationSourceManual, MutationSourceLocal, MutationSourceOperator,
			); lErr == nil {
				for lRows.Next() {
					var lf string
					if lRows.Scan(&lf) == nil {
						lockedSet[lf] = true
					}
				}
				_ = lRows.Close()
			}
			allow := map[string]bool{}
			for _, f := range req.Fields {
				if trimF := strings.TrimSpace(f); trimF != "" {
					allow[trimF] = true
					allow[strings.TrimPrefix(trimF, "media.")] = true
				}
			}
			var diffs []FilePlanTagDiff
			for _, k := range slices.Sorted(maps.Keys(diskTags)) {
				if lockedSet[k] {
					continue
				}
				if len(allow) > 0 && !allow[k] && !allow["media."+k] {
					continue
				}
				newVal := strings.Join(diskTags[k], "; ")
				oldVal := strings.Join(catalogTags[k], "; ")
				if newVal != "" && newVal != oldVal {
					diffs = append(diffs, FilePlanTagDiff{
						Field:    k,
						OldValue: oldVal,
						NewValue: newVal,
						Source:   "disk",
					})
				}
			}
			plan.Actions = append(plan.Actions, FilePlanAction{
				Op:         "read-tags",
				MediaID:    id,
				SourcePath: p,
				TagDiffs:   diffs,
			})
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return FilePlan{}, err
		}

	default:
		return FilePlan{}, ValidationError("unknown file plan kind: " + string(req.Kind))
	}

	if req.Kind == FilePlanOrganize || req.Kind == FilePlanMove {
		left, err := s.folderFilesLeftBehindLocked(ctx, q, req.LibraryID, spec, plan.Actions)
		if err != nil {
			return FilePlan{}, err
		}
		plan.Actions = append(plan.Actions, left...)
	}

	hash, err := computeFilePlanHash(plan)
	if err != nil {
		return FilePlan{}, err
	}
	plan.PlanHash = hash
	return plan, nil
}

// folderFilesLeftBehindLocked lists, as skipped, the files that describe a
// folder no cataloged item is left in or below once actions have run. A folder
// that keeps an item, or gains one below it, still has what they describe.
func (s *Store) folderFilesLeftBehindLocked(ctx context.Context, q catalogQueryer, libraryID LibraryID, spec *sdk.FileManagementSpec, actions []FilePlanAction) ([]FilePlanAction, error) {
	owner, _, err := s.libraryFileManagementLocked(ctx, q, libraryID)
	if err != nil || owner.OwnsFolderFiles == nil {
		return nil, err
	}
	paths := s.newPlanPaths()
	occupied := map[string]bool{}
	occupy := func(path string) {
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			key := paths.lexicalKey(dir)
			if occupied[key] {
				return
			}
			occupied[key] = true
			if dir == filepath.Dir(dir) {
				return
			}
		}
	}
	leaving := map[string]bool{}
	sources := map[string]string{} // one leaving file for each folder
	for _, act := range actions {
		if act.Op != "move" || act.Conflict {
			continue
		}
		leaving[paths.lexicalKey(act.SourcePath)] = true
		occupy(act.TargetPath)
		if act.MediaID != "" {
			sources[filepath.Dir(act.SourcePath)] = act.SourcePath
		}
	}
	if len(sources) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT f.path FROM media_file f JOIN media m ON m.id = f.media_id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL AND f.missing_at_ms IS NULL`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		if !leaving[paths.lexicalKey(path)] {
			occupy(path)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var left []FilePlanAction
	for _, dir := range slices.Sorted(maps.Keys(sources)) {
		if occupied[paths.lexicalKey(dir)] {
			continue
		}
		unit, err := s.resolveFileUnitLocked(ctx, q, libraryID, sources[dir], spec, nil)
		if err != nil {
			return nil, err
		}
		for _, path := range unit.folderFiles {
			left = append(left, FilePlanAction{Op: fileOpSkip, SourcePath: path, TargetPath: path, ConflictMsg: fileFolderReason})
		}
	}
	return left, nil
}

// FilePlanApply verifies ExpectedPlanHash under live Reveal/PIN write-scope,
// refuses encrypted libraries, executes the plan atomically with rollback on
// error, journals all mutations into op_batch + op_batch_item /
// op_batch_path_item + ActivityEntry, and returns the batch and per-action
// results.
func (s *Store) FilePlanApply(
	ctx context.Context,
	req FilePlanRequest,
	spec *sdk.FileManagementSpec,
	filter LibraryFilter,
	now time.Time,
) (batch BulkOpBatch, actions []FileActionResult, resultErr error) {
	if req.LibraryID == "" {
		return BulkOpBatch{}, nil, ValidationError("library id is required")
	}
	if strings.TrimSpace(req.ExpectedPlanHash) == "" {
		return BulkOpBatch{}, nil, ValidationError("expectedPlanHash is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, nil, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, req.LibraryID, filter)
	if err != nil {
		return BulkOpBatch{}, nil, err
	}
	defer release()

	if err := s.rejectEncryptedFileManagementTx(ctx, tx, req.LibraryID); err != nil {
		return BulkOpBatch{}, nil, err
	}

	plan, err := s.buildFilePlanLocked(ctx, tx, req, spec, live)
	if err != nil {
		return BulkOpBatch{}, nil, err
	}
	if plan.PlanHash != req.ExpectedPlanHash {
		return BulkOpBatch{}, nil, ValidationError("plan hash mismatch; preview is stale")
	}
	if len(req.ExcludedIndices) > 0 {
		excl := make(map[int]bool, len(req.ExcludedIndices))
		for _, idx := range req.ExcludedIndices {
			excl[idx] = true
		}
		filtered := make([]FilePlanAction, 0, len(plan.Actions))
		for i, act := range plan.Actions {
			if !excl[i] {
				filtered = append(filtered, act)
			}
		}
		plan.Actions = filtered
		// Excluding one of two files that wanted a name frees it for the other.
		paths := s.newPlanPaths()
		targetCounts := make(map[string]int, len(plan.Actions))
		for _, act := range plan.Actions {
			if act.TargetPath != "" {
				targetCounts[paths.key(act.TargetPath)]++
			}
			for _, c := range act.companionMoves {
				targetCounts[paths.key(c.newPath)]++
			}
		}
		free := func(target string) bool {
			if targetCounts[paths.key(target)] > 1 {
				return false
			}
			_, stErr := os.Lstat(target) //nolint:gosec // Confined to a library root by the planner.
			return errors.Is(stErr, os.ErrNotExist)
		}
		for i := range plan.Actions {
			act := &plan.Actions[i]
			if !act.Conflict {
				continue
			}
			if (strings.HasPrefix(act.ConflictMsg, "duplicate rename target in batch:") ||
				strings.HasPrefix(act.ConflictMsg, "duplicate destination path in batch") ||
				strings.HasPrefix(act.ConflictMsg, "intra-media version/part collision at ") ||
				strings.HasPrefix(act.ConflictMsg, "multiple media items target the same path: ") ||
				strings.HasPrefix(act.ConflictMsg, companionBatchMsg)) &&
				free(act.TargetPath) &&
				!slices.ContainsFunc(act.companionMoves, func(c companionMovePlan) bool { return !free(c.newPath) }) {
				act.Conflict = false
				act.ConflictMsg = ""
			}
		}
	}
	hasRemainingConflicts := false
	for _, act := range plan.Actions {
		if act.Conflict {
			hasRemainingConflicts = true
			break
		}
	}
	if hasRemainingConflicts {
		return BulkOpBatch{}, nil, ValidationError("file plan has unresolved conflicts")
	}
	// A plan with nothing but skipped items changes nothing and journals nothing.
	if !slices.ContainsFunc(plan.Actions, func(act FilePlanAction) bool { return act.Op != fileOpSkip }) {
		unchanged := make([]FileActionResult, 0, len(plan.Actions))
		for _, act := range plan.Actions {
			unchanged = append(unchanged, skippedFileResult(act))
		}
		return BulkOpBatch{ID: "", Kind: opKindForFilePlan(req.Kind), Affected: 0}, unchanged, nil
	}

	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, nil, err
	}
	opKind := opKindForFilePlan(req.Kind)
	if err := insertBatchTx(ctx, tx, batchID, opKind, now); err != nil {
		return BulkOpBatch{}, nil, err
	}

	roots, err := s.visibleLibraryRootsLocked(ctx, req.LibraryID, live)
	if err != nil {
		return BulkOpBatch{}, nil, err
	}
	dstRoots := roots
	if req.DestinationLibrary != "" && req.DestinationLibrary != req.LibraryID {
		var dErr error
		dstRoots, dErr = s.visibleLibraryRootsLocked(ctx, req.DestinationLibrary, live)
		if dErr != nil {
			return BulkOpBatch{}, nil, dErr
		}
	}
	spec, _, err = s.resolveLibraryFileSpecLocked(ctx, tx, req.LibraryID, spec, nil)
	if err != nil {
		return BulkOpBatch{}, nil, err
	}

	results := make([]FileActionResult, 0, len(plan.Actions))
	var updatedMedia []MediaID
	var executedMoves []organizeMove
	var executedPathMoves []struct {
		oldPath string
		newPath string
		move    managedMove
	}
	type trashedAction struct {
		trashID      string
		originalPath string
		trashPath    string
		trashDir     string
		move         managedMove
		companions   []struct {
			orig  string
			trash string
			move  managedMove
		}
	}
	var trashedActions []trashedAction
	var removedDirs []string
	var journal tagwrite.Journal
	var rollbackErr error
	defer func() {
		if rollbackErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("file plan rollback: %w", rollbackErr))
		}
	}()

	rollbackAll := func() {
		rollbackErr = journal.Finish(false)
		for i := len(removedDirs) - 1; i >= 0; i-- {
			rollbackErr = errors.Join(rollbackErr, os.MkdirAll(removedDirs[i], 0o750))
		}
		// Vacate replacement destinations before restoring displaced entries.
		for i := len(executedPathMoves) - 1; i >= 0; i-- {
			pm := executedPathMoves[i]
			rollbackErr = errors.Join(rollbackErr, executeManagedMove(pm.move, pm.newPath, pm.oldPath))
		}
		rollbackErr = errors.Join(rollbackErr, revertFileMoves(executedMoves))
		for i := len(trashedActions) - 1; i >= 0; i-- {
			ta := trashedActions[i]
			var restoreErr error
			for j := len(ta.companions) - 1; j >= 0; j-- {
				restoreErr = errors.Join(restoreErr, executeManagedMove(ta.companions[j].move, ta.companions[j].trash, ta.companions[j].orig))
			}
			restoreErr = errors.Join(restoreErr, executeManagedMove(ta.move, ta.trashPath, ta.originalPath))
			if restoreErr == nil {
				restoreErr = os.RemoveAll(ta.trashDir)
			}
			rollbackErr = errors.Join(rollbackErr, restoreErr)
		}
	}

	mediaSeq := 0
	pathSeq := 0

	for _, act := range plan.Actions {
		switch act.Op {
		case fileOpSkip:
			results = append(results, skippedFileResult(act))

		case "rename", "move":
			srcRoot := owningRootForPath(roots, act.SourcePath)
			dstRoot := owningRootForPath(dstRoots, act.TargetPath)
			destLib := req.DestinationLibrary
			if destLib == "" {
				destLib = req.LibraryID
			}
			if act.MediaID != "" {
				if act.TrashExisting {
					existing := act.displaced.path
					if err := checkPlannedFile("the file to replace", existing, act.displaced.info); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
					trID, idErr := newManagedTrashID()
					if idErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, idErr
					}
					trRoot := managedTrashRoot(dstRoot)
					if trErr := refuseManagedTrashAncestorSymlinks(trRoot); trErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, trErr
					}
					trDir := filepath.Join(trRoot, trID)
					trPath := filepath.Join(trDir, managedTrashEntryName)
					trMV, pErr := s.prepareManagedMove(existing, trPath)
					if pErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, pErr
					}
					if err := os.MkdirAll(trDir, 0o700); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
					if wErr := writeManagedTrashManifest(trDir, managedTrashManifest{
						ID:           trID,
						OriginalPath: existing,
						TrashPath:    trPath,
						Kind:         "file",
						DeletedAt:    now.UTC(),
					}); wErr != nil {
						_ = os.RemoveAll(trDir)
						rollbackAll()
						return BulkOpBatch{}, nil, wErr
					}
					if err := executeManagedMove(trMV, existing, trPath); err != nil {
						_ = os.RemoveAll(trDir)
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
					trashedActions = append(trashedActions, trashedAction{
						trashID: trID, originalPath: existing, trashPath: trPath, trashDir: trDir, move: trMV,
					})
					if mErr := markManagedMediaMissingTx(ctx, tx, existing, "file", s.managedPathFoldsCase(existing), now); mErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, mErr
					}
					trPrior, mErr := json.Marshal(pathItemTrashState{
						TrashID:   trID,
						Root:      dstRoot,
						LibraryID: destLib,
						Kind:      "file",
					})
					if mErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, mErr
					}
					if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "trash", existing, trPath, trPrior); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
					pathSeq++
				}
				// Move exactly what the preview listed.
				for _, c := range act.companionMoves {
					if err := checkPlannedFile("a companion file", c.oldPath, c.info); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
				}
				om := organizeMove{
					mediaID:    act.MediaID,
					oldPath:    act.SourcePath,
					newPath:    act.TargetPath,
					owningRoot: srcRoot,
					destRoot:   dstRoot,
					companions: act.companionMoves,
				}
				prep, pErr := s.prepareFileMoves([]organizeMove{om})
				if pErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, pErr
				}
				om = prep[0]
				if err := executeManagedMove(om.move, om.oldPath, om.newPath); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				var renamedRels [][2]string
				var compStates []fileMoveCompanionState
				var compRewrites []companionRewriteState
				executedMoves = append(executedMoves, om)
				currentMove := &executedMoves[len(executedMoves)-1]
				currentMove.companions = nil
				for j, c := range om.companions {
					if err := executeManagedMove(c.move, c.oldPath, c.newPath); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
					currentMove.companions = om.companions[:j+1]
					compStates = append(compStates, fileMoveCompanionState{
						OldPath: c.oldPath, NewPath: c.newPath, OldRel: c.oldRel, NewRel: c.newRel,
					})
					if c.oldRel != c.newRel && c.oldRel != "" && c.newRel != "" {
						renamedRels = append(renamedRels, [2]string{c.oldRel, c.newRel})
					}
					if c.rewrite {
						cwRoot, oErr := openTagParent(ctx, tx, destLib, c.newPath)
						if oErr != nil {
							rollbackAll()
							return BulkOpBatch{}, nil, oErr
						}
						origBytes, changed, rwErr := tagwrite.RewriteCompanionPaths(ctx, cwRoot, filepath.Base(c.newPath), filepath.Base(act.SourcePath), filepath.Base(act.TargetPath), tagwrite.WriteOptions{PreserveTimestamps: true, Journal: &journal})
						_ = cwRoot.Close()
						if rwErr != nil {
							rollbackAll()
							return BulkOpBatch{}, nil, rwErr
						}
						if changed {
							compRewrites = append(compRewrites, companionRewriteState{
								OldPath: c.oldPath, OrigBytes: origBytes,
							})
						}
					}
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE media_file SET path = ?, mtime_ms = 0 WHERE media_id = ? AND path = ?`,
					om.newPath, om.mediaID, om.oldPath); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				if req.DestinationLibrary != "" && req.DestinationLibrary != req.LibraryID {
					if _, err := tx.ExecContext(ctx,
						`UPDATE media SET library_id = ? WHERE id = ?`,
						req.DestinationLibrary, om.mediaID); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
				}
				if len(renamedRels) > 0 {
					if err := updateSidecarCaptionRelPathsTx(ctx, tx, om.newPath, renamedRels); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE subscription_seen_entry SET path = ? WHERE path = ?`,
					om.newPath, om.oldPath); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				state, mErr := json.Marshal(fileMoveItemState{
					OldPath:           om.oldPath,
					NewPath:           om.newPath,
					Companions:        compStates,
					CompanionRewrites: compRewrites,
					SourceLibraryID:   req.LibraryID,
					TargetLibraryID:   req.DestinationLibrary,
				})
				if mErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, mErr
				}
				if err := appendBatchItemTx(ctx, tx, batchID, mediaSeq, om.mediaID, state); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				mediaSeq++
				updatedMedia = append(updatedMedia, om.mediaID)
			} else {
				srcInfo, stErr := os.Lstat(act.SourcePath)
				if stErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, stErr
				}
				isDir := srcInfo.IsDir()
				mv, pErr := s.prepareManagedMove(act.SourcePath, act.TargetPath)
				if pErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, pErr
				}
				if err := executeManagedMove(mv, act.SourcePath, act.TargetPath); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				executedPathMoves = append(executedPathMoves, struct {
					oldPath string
					newPath string
					move    managedMove
				}{oldPath: act.SourcePath, newPath: act.TargetPath, move: mv})
				if isDir {
					foldCase := s.managedPathFoldsCase(act.SourcePath)
					pairs, pErr := managedMediaPathPairs(ctx, tx, act.SourcePath, act.TargetPath, "folder", foldCase)
					if pErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, pErr
					}
					if uErr := updateManagedMediaPathsTx(ctx, tx, act.SourcePath, act.TargetPath, "folder", foldCase); uErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, uErr
					}
					if mErr := s.migrateFolderMetadataOnMoveTx(ctx, tx, req.LibraryID, destLib, srcRoot, dstRoot, act.SourcePath, act.TargetPath, now); mErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, mErr
					}
					if destLib != req.LibraryID {
						for _, newP := range pairs {
							if _, uErr := tx.ExecContext(ctx, `UPDATE media SET library_id = ? WHERE id IN (SELECT media_id FROM media_file WHERE path = ?)`, destLib, newP); uErr != nil {
								rollbackAll()
								return BulkOpBatch{}, nil, uErr
							}
						}
					}
					prior, mErr := json.Marshal(pathItemMoveState{
						LibraryID:       req.LibraryID,
						TargetLibraryID: destLib,
						SourceRoot:      srcRoot,
						TargetRoot:      dstRoot,
						IsDir:           true,
					})
					if mErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, mErr
					}
					if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, act.Op, act.SourcePath, act.TargetPath, prior); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
				} else {
					prior, mErr := json.Marshal(pathItemMoveState{LibraryID: req.LibraryID, TargetLibraryID: destLib})
					if mErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, mErr
					}
					if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, act.Op, act.SourcePath, act.TargetPath, prior); err != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, err
					}
				}
				pathSeq++
			}
			results = append(results, FileActionResult{
				Op: act.Op, MediaID: act.MediaID, SourcePath: act.SourcePath, TargetPath: act.TargetPath, Applied: true,
			})

		case "trash":
			srcRoot := owningRootForPath(roots, act.SourcePath)
			if srcRoot != "" {
				if rel, rErr := filepath.Rel(srcRoot, act.SourcePath); rErr == nil {
					if rRoot, oErr := openManagedDir(srcRoot); oErr == nil {
						pErr := managedParentsAreDirectories(rRoot, rel)
						_ = rRoot.Close()
						if pErr != nil {
							rollbackAll()
							return BulkOpBatch{}, nil, pErr
						}
					}
				}
			}
			info, stErr := os.Lstat(act.SourcePath)
			if stErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, stErr
			}
			kind := "file"
			if info.IsDir() {
				kind = "folder"
			}
			trID, idErr := newManagedTrashID()
			if idErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, idErr
			}
			trRoot := managedTrashRoot(srcRoot)
			if err := refuseManagedTrashAncestorSymlinks(trRoot); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			trDir := filepath.Join(trRoot, trID)
			trPath := filepath.Join(trDir, managedTrashEntryName)
			mv, pErr := s.prepareManagedMove(act.SourcePath, trPath)
			if pErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, pErr
			}
			ta := trashedAction{
				trashID:      trID,
				originalPath: act.SourcePath,
				trashPath:    trPath,
				trashDir:     trDir,
				move:         mv,
			}
			var manifestComps []managedTrashCompanion
			for i, cp := range act.Companions {
				tName := fmt.Sprintf("%03d-%s", i, filepath.Base(cp))
				cTrash := filepath.Join(trDir, "companions", tName)
				cmv, cpErr := s.prepareManagedMove(cp, cTrash)
				if cpErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, cpErr
				}
				ta.companions = append(ta.companions, struct {
					orig  string
					trash string
					move  managedMove
				}{orig: cp, trash: cTrash, move: cmv})
				manifestComps = append(manifestComps, managedTrashCompanion{OriginalPath: cp, TrashName: tName})
			}
			if err := os.MkdirAll(trDir, 0o700); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			if len(ta.companions) > 0 {
				if err := os.MkdirAll(filepath.Join(trDir, "companions"), 0o700); err != nil {
					_ = os.RemoveAll(trDir)
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
			}
			manifest := managedTrashManifest{
				ID:           trID,
				OriginalPath: act.SourcePath,
				TrashPath:    trPath,
				Kind:         kind,
				DeletedAt:    now.UTC(),
				Companions:   manifestComps,
			}
			if err := writeManagedTrashManifest(trDir, manifest); err != nil {
				_ = os.RemoveAll(trDir)
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			if err := executeManagedMove(mv, act.SourcePath, trPath); err != nil {
				_ = os.RemoveAll(trDir)
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			for j, cm := range ta.companions {
				if err := executeManagedMove(cm.move, cm.orig, cm.trash); err != nil {
					ta.companions = ta.companions[:j]
					trashedActions = append(trashedActions, ta)
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
			}
			trashedActions = append(trashedActions, ta)
			foldCase := s.managedPathFoldsCase(act.SourcePath)
			if err := markManagedMediaMissingTx(ctx, tx, act.SourcePath, kind, foldCase, now); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			prior, mErr := json.Marshal(pathItemTrashState{
				TrashID:   trID,
				Root:      srcRoot,
				LibraryID: req.LibraryID,
				Kind:      kind,
			})
			if mErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, mErr
			}
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "trash", act.SourcePath, trPath, prior); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			pathSeq++
			results = append(results, FileActionResult{
				Op: "trash", MediaID: act.MediaID, SourcePath: act.SourcePath, TargetPath: trPath, Applied: true,
			})

		case "rmdir":
			parentRoot, oErr := openManagedDir(filepath.Dir(act.SourcePath))
			if oErr != nil {
				results = append(results, FileActionResult{
					Op: "rmdir", SourcePath: act.SourcePath, Skipped: true,
				})
				continue
			}
			dirBase := filepath.Base(act.SourcePath)
			if pErr := managedParentsAreDirectories(parentRoot, dirBase); pErr != nil {
				_ = parentRoot.Close()
				results = append(results, FileActionResult{
					Op: "rmdir", SourcePath: act.SourcePath, Skipped: true,
				})
				continue
			}
			df, dErr := parentRoot.Open(dirBase)
			if dErr != nil {
				_ = parentRoot.Close()
				results = append(results, FileActionResult{
					Op: "rmdir", SourcePath: act.SourcePath, Skipped: true,
				})
				continue
			}
			entries, rErr := df.ReadDir(1)
			_ = df.Close()
			if (rErr != nil && !errors.Is(rErr, io.EOF)) || len(entries) != 0 {
				_ = parentRoot.Close()
				results = append(results, FileActionResult{
					Op: "rmdir", SourcePath: act.SourcePath, Skipped: true,
				})
				continue
			}
			if err := parentRoot.Remove(dirBase); err != nil {
				_ = parentRoot.Close()
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			_ = parentRoot.Close()
			removedDirs = append(removedDirs, act.SourcePath)
			prior, mErr := json.Marshal(pathItemMoveState{LibraryID: req.LibraryID})
			if mErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, mErr
			}
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "rmdir", act.SourcePath, "", prior); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			pathSeq++
			results = append(results, FileActionResult{
				Op: "rmdir", SourcePath: act.SourcePath, Applied: true,
			})

		case "write-tags":
			catalogTags, tErr := mediaCatalogTagMapSQL(ctx, tx, act.MediaID)
			if tErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, tErr
			}
			target := act.SourcePath
			if act.TargetPath != "" {
				target = act.TargetPath
			}
			writeTags := mapCatalogTagsForWriteback(catalogTags, target, spec, req.Fields)
			if len(writeTags) == 0 {
				rollbackAll()
				return BulkOpBatch{}, nil, ValidationError("no writable tag mappings")
			}
			var oldFP string
			if err := tx.QueryRowContext(ctx,
				`SELECT content_fingerprint FROM media_file WHERE media_id = ? AND path = ? AND missing_at_ms IS NULL`,
				act.MediaID, act.SourcePath,
			).Scan(&oldFP); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			dirRoot, rErr := openTagParent(ctx, tx, req.LibraryID, act.SourcePath)
			if rErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, rErr
			}
			baseName := filepath.Base(target)
			writeRes, wErr := tagwrite.WriteTags(ctx, tagwrite.TagWriteRequest{
				RequireExisting: act.TargetPath != "",
				Root:            dirRoot,
				RelPath:         baseName,
				Tags:            writeTags,
				Options:         tagwrite.WriteOptions{PreserveTimestamps: true, Journal: &journal},
			})
			if errors.Is(wErr, tagwrite.ErrMutationRefused) {
				_ = dirRoot.Close()
				results = append(results, FileActionResult{
					Op: "write-tags", MediaID: act.MediaID, SourcePath: act.SourcePath, Skipped: true, Error: wErr.Error(),
				})
				continue
			}
			if wErr != nil {
				_ = dirRoot.Close()
				rollbackAll()
				return BulkOpBatch{}, nil, wErr
			}
			newFP := oldFP
			if !writeRes.RedirectedToSidecar && act.TargetPath == "" {
				newFP, err = rekeyWrittenFile(ctx, tx, dirRoot, baseName, oldFP, writeTags, now)
				if err != nil {
					_ = dirRoot.Close()
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
			}
			_ = dirRoot.Close()
			writtenKeys := make([]string, 0, len(writeTags))
			for k := range writeTags {
				writtenKeys = append(writtenKeys, k)
			}
			sort.Strings(writtenKeys)
			wtState := pathItemWriteTagsState{
				LibraryID:           req.LibraryID,
				Companion:           act.TargetPath != "",
				SidecarHash:         writeRes.SidecarHash,
				OldFingerprint:      oldFP,
				NewFingerprint:      newFP,
				WrittenKeys:         writtenKeys,
				RedirectedToSidecar: writeRes.RedirectedToSidecar,
				SidecarCreated:      writeRes.RedirectedToSidecar && writeRes.Created,
				Prior:               writeRes.Prior,
			}
			prior, mErr := json.Marshal(wtState)
			if mErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, mErr
			}
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "write-tags", act.SourcePath, writeRes.TargetPath, prior); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			pathSeq++
			results = append(results, FileActionResult{
				Op: "write-tags", MediaID: act.MediaID, SourcePath: act.SourcePath, TargetPath: writeRes.TargetPath, Applied: true,
			})

		case "read-tags":
			diskTags := importableDiskTags(readDiskTagsForPath(ctx, tx, req.LibraryID, act.SourcePath), act.SourcePath, spec)
			if len(diskTags) == 0 {
				results = append(results, FileActionResult{
					Op: "read-tags", MediaID: act.MediaID, SourcePath: act.SourcePath, Skipped: true,
				})
				continue
			}
			allow := map[string]bool{}
			for _, f := range req.Fields {
				if trimF := strings.TrimSpace(f); trimF != "" {
					allow[trimF] = true
					allow[strings.TrimPrefix(trimF, "media.")] = true
				}
			}
			lockedSet := map[string]bool{}
			lRows, lErr := tx.QueryContext(ctx,
				`SELECT field FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?, ?)`,
				act.MediaID, MutationSourceManual, MutationSourceLocal, MutationSourceOperator,
			)
			if lErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, lErr
			}
			for lRows.Next() {
				var lf string
				if lRows.Scan(&lf) == nil {
					lockedSet[lf] = true
				}
			}
			_ = lRows.Close()

			var origTitle, origSummary string
			var origYear int
			if sErr := tx.QueryRowContext(ctx, `SELECT COALESCE(title, ''), COALESCE(year, 0), COALESCE(summary, '') FROM media WHERE id = ?`, act.MediaID).Scan(&origTitle, &origYear, &origSummary); sErr != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, sErr
			}
			coreChanged := false
			if vals := diskTags["title"]; len(vals) > 0 && vals[0] != "" && !lockedSet["title"] && (len(allow) == 0 || allow["title"]) {
				if _, uErr := tx.ExecContext(ctx, `UPDATE media SET title = ? WHERE id = ?`, vals[0], act.MediaID); uErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, uErr
				}
				coreChanged = true
			}
			if vals := diskTags["year"]; len(vals) > 0 && vals[0] != "" && !lockedSet["year"] && (len(allow) == 0 || allow["year"]) {
				if y, pErr := strconv.Atoi(vals[0]); pErr == nil && y > 0 {
					if _, uErr := tx.ExecContext(ctx, `UPDATE media SET year = ? WHERE id = ?`, y, act.MediaID); uErr != nil {
						rollbackAll()
						return BulkOpBatch{}, nil, uErr
					}
					coreChanged = true
				}
			}
			if vals := diskTags["summary"]; len(vals) > 0 && vals[0] != "" && !lockedSet["summary"] && (len(allow) == 0 || allow["summary"]) {
				if _, uErr := tx.ExecContext(ctx, `UPDATE media SET summary = ? WHERE id = ?`, vals[0], act.MediaID); uErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, uErr
				}
				coreChanged = true
			}
			var extraFields []MediaField
			var extraNames []string
			for _, k := range slices.Sorted(maps.Keys(diskTags)) {
				if k == "title" || k == "year" || k == "summary" || lockedSet[k] {
					continue
				}
				if len(allow) > 0 && !allow[k] && !allow["media."+k] {
					continue
				}
				if vals := diskTags[k]; len(vals) > 0 && vals[0] != "" {
					extraFields = append(extraFields, MediaField{Name: k, Type: EntityFieldText, Text: vals[0]})
					extraNames = append(extraNames, k)
				}
			}
			if len(extraFields) > 0 {
				priorFields, fErr := mediaFieldsBatchByNamesTx(ctx, tx, []MediaID{act.MediaID}, extraNames)
				if fErr != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, fErr
				}
				beState, _ := json.Marshal(bulkEditItemState{Edited: extraNames, Fields: priorFields[act.MediaID]})
				if err := appendBatchItemTx(ctx, tx, batchID, mediaSeq, act.MediaID, beState); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				mediaSeq++
				if err := clearMediaFieldsBatchTx(ctx, tx, []MediaID{act.MediaID}, extraNames); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				if err := insertMediaFieldsBatchTx(ctx, tx, []MediaID{act.MediaID}, extraFields); err != nil {
					rollbackAll()
					return BulkOpBatch{}, nil, err
				}
				coreChanged = true
			}
			if coreChanged {
				updatedMedia = append(updatedMedia, act.MediaID)
			}
			prior, _ := json.Marshal(pathItemCoreMetadataState{
				LibraryID: req.LibraryID,
				MediaID:   act.MediaID,
				Title:     origTitle,
				Year:      origYear,
				Summary:   origSummary,
			})
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "media-core", act.SourcePath, "", prior); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			pathSeq++
			results = append(results, FileActionResult{
				Op: "read-tags", MediaID: act.MediaID, SourcePath: act.SourcePath, Applied: true,
			})
		}
	}

	// Optional empty-dir pruning after organize moves.
	if plan.pruneEmptyDirs && len(executedMoves) > 0 {
		pruned := pruneEmptyDirsAfterMoves(executedMoves)
		removedDirs = append(removedDirs, pruned...)
		for _, dir := range pruned {
			prior, _ := json.Marshal(pathItemMoveState{LibraryID: req.LibraryID})
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "rmdir", dir, "", prior); err != nil {
				rollbackAll()
				return BulkOpBatch{}, nil, err
			}
			pathSeq++
		}
	}

	if err := s.commitLibraryWrite(tx, live); err != nil {
		rollbackAll()
		return BulkOpBatch{}, nil, err
	}
	if err := journal.Finish(true); err != nil {
		slog.Error("clean up committed file plan", "batch", batchID, "error", err)
	}

	for _, id := range updatedMedia {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, id, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", id, "error", eventErr)
		}
	}
	if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     ActivityFilePlanApply,
		LibraryID:  req.LibraryID,
		TargetType: "op_batch",
		TargetID:   batchID,
	}); err != nil {
		return BulkOpBatch{}, nil, err
	}

	affected := 0
	for _, r := range results {
		if r.Applied {
			affected++
		}
	}
	return BulkOpBatch{ID: batchID, Kind: opKind, Affected: affected}, results, nil
}

func skippedFileResult(act FilePlanAction) FileActionResult {
	return FileActionResult{Op: act.Op, MediaID: act.MediaID, SourcePath: act.SourcePath, TargetPath: act.TargetPath, Skipped: true}
}

func opKindForFilePlan(kind FilePlanKind) string {
	switch kind {
	case FilePlanRename:
		return opKindFileRename
	case FilePlanMove:
		return opKindMove
	case FilePlanOrganize:
		return opKindOrganize
	case FilePlanTrash:
		return opKindFileTrash
	case FilePlanHygiene:
		return opKindFileHygiene
	case FilePlanWriteTags:
		return opKindFileWriteTags
	default:
		return string(kind)
	}
}

// ---- op_batch_path_item helpers & undo ----

type opBatchPathItem struct {
	Seq        int
	Op         string
	SourcePath string
	TargetPath string
	PriorState string
}

type pathItemTrashState struct {
	TrashID   string    `json:"trashId"`
	Root      string    `json:"root"`
	LibraryID LibraryID `json:"libraryId,omitempty"`
	Kind      string    `json:"kind,omitempty"`
}

type pathItemMoveState struct {
	LibraryID       LibraryID `json:"libraryId,omitempty"`
	TargetLibraryID LibraryID `json:"targetLibraryId,omitempty"`
	SourceRoot      string    `json:"sourceRoot,omitempty"`
	TargetRoot      string    `json:"targetRoot,omitempty"`
	IsDir           bool      `json:"isDir,omitempty"`
}

type pathItemCoreMetadataState struct {
	LibraryID LibraryID `json:"libraryId,omitempty"`
	MediaID   MediaID   `json:"mediaId"`
	Title     string    `json:"title"`
	Year      int       `json:"year"`
	Summary   string    `json:"summary"`
}

type pathItemWriteTagsState struct {
	SidecarHash         string                     `json:"sidecarHash,omitempty"`
	Companion           bool                       `json:"companion,omitempty"`
	LibraryID           LibraryID                  `json:"libraryId,omitempty"`
	OldFingerprint      string                     `json:"oldFingerprint,omitempty"`
	NewFingerprint      string                     `json:"newFingerprint,omitempty"`
	WrittenKeys         []string                   `json:"writtenKeys,omitempty"`
	RedirectedToSidecar bool                       `json:"redirectedToSidecar,omitempty"`
	SidecarCreated      bool                       `json:"sidecarCreated,omitempty"`
	Prior               *tagwrite.PriorTagSnapshot `json:"prior,omitempty"`
}

// buildTagRestoreMap limits an undo to the written fields: rewriting untouched
// ones would coerce values the encoders only understand as text.
func buildTagRestoreMap(prior map[string][]string, writtenKeys []string) map[string][]string {
	out := make(map[string][]string, len(writtenKeys))
	for _, written := range writtenKeys {
		found := false
		for k, v := range prior {
			if sameTagField(written, k) {
				out[k] = append([]string(nil), v...)
				found = found || !isID3DateKey(written) || strings.EqualFold(written, k)
			}
		}
		if !found {
			out[written] = []string{}
		}
		// A v2.3 TDRC write can add a TDAT the file never had.
		if strings.EqualFold(written, "TDRC") {
			if _, ok := out["TDAT"]; !ok {
				out["TDAT"] = []string{}
			}
		}
	}
	return out
}

func sameTagField(written, prior string) bool {
	if strings.EqualFold(written, prior) || isID3DateKey(written) && isID3DateKey(prior) {
		return true
	}
	// MP4 stores TXXX: names as iTunes freeform atoms.
	name, custom := strings.CutPrefix(written, "TXXX:")
	return custom && strings.EqualFold(prior, "----:com.apple.iTunes:"+name)
}

func isID3DateKey(k string) bool {
	switch strings.ToUpper(k) {
	case "TDRC", "TDRL", "TYER", "TDAT":
		return true
	}
	return false
}

func appendBatchPathItemTx(ctx context.Context, tx *sql.Tx, batchID string, seq int, op, sourcePath, targetPath string, priorState []byte) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO op_batch_path_item(batch_id, seq, op, source_path, target_path, prior_state) VALUES (?, ?, ?, ?, ?, ?)`,
		batchID, seq, op, sourcePath, targetPath, string(priorState))
	return err
}

func batchPathItemsTx(ctx context.Context, q rowsQueryer, batchID string) ([]opBatchPathItem, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT seq, op, source_path, target_path, prior_state FROM op_batch_path_item WHERE batch_id = ? ORDER BY seq`,
		batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []opBatchPathItem
	for rows.Next() {
		var item opBatchPathItem
		if err := rows.Scan(&item.Seq, &item.Op, &item.SourcePath, &item.TargetPath, &item.PriorState); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// verifyPathItemsScopeTx checks that every LibraryID referenced in
// op_batch_path_item is visible under both request and live write filters.
func (s *Store) verifyPathItemsScopeTx(ctx context.Context, items []opBatchPathItem, filter, live LibraryFilter) error {
	checked := map[[2]LibraryID]bool{}
	for _, item := range items {
		var meta pathItemMoveState
		if err := json.Unmarshal([]byte(item.PriorState), &meta); err != nil {
			return ValidationError("batch path is missing library scope")
		}
		// Older organizer journals stored only the path for these operations.
		if meta.LibraryID == "" && (item.Op == "rmdir" || item.Op == "trash") {
			if err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM library_roots
				WHERE substr(?,1,length(root)+1) = root || ? ORDER BY length(root) DESC LIMIT 1`,
				item.SourcePath, string(filepath.Separator)).Scan(&meta.LibraryID); err != nil {
				return err
			}
		}
		if meta.LibraryID == "" {
			return ValidationError("batch path is missing library scope")
		}
		key := [2]LibraryID{meta.LibraryID, meta.TargetLibraryID}
		if !checked[key] {
			if err := s.verifyMoveScope(ctx, meta.LibraryID, meta.TargetLibraryID, filter, live); err != nil {
				return err
			}
			checked[key] = true
		}
	}
	return nil
}

func (s *Store) verifyMoveScope(ctx context.Context, source, target LibraryID, filter, live LibraryFilter) error {
	for _, id := range []LibraryID{source, target} {
		if id == "" {
			continue
		}
		if err := checkLibraryWritePolicies(filter, live, func(policy LibraryFilter) error {
			vis, err := s.libraryVisibleLocked(ctx, id, policy)
			if err != nil {
				return err
			}
			if !vis {
				return ValidationError("batch touches a hidden library")
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

type pathUndoMove struct {
	src  string
	dst  string
	move managedMove
}

// replayPathItemsUndoTx replays op_batch_path_item entries in reverse seq order.
// When onlyRmdir is true, only "rmdir" items are replayed (recreating empty
// directories before file moves restore); when onlyRmdir is false, all non-rmdir
// items ("rename", "move", "trash", "write-tags", "media-core") are replayed and
// any trash directories to remove post-commit are returned.
func (s *Store) replayPathItemsUndoTx(ctx context.Context, tx *sql.Tx, items []opBatchPathItem, onlyRmdir bool, now time.Time, journal *tagwrite.Journal) (int, []string, []pathUndoMove, error) {
	reverted := 0
	var outDirs []string
	var undoMoves []pathUndoMove
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if onlyRmdir {
			if item.Op != "rmdir" {
				continue
			}
			parentRoot, oErr := openManagedDir(filepath.Dir(item.SourcePath))
			if oErr != nil {
				return reverted, outDirs, undoMoves, oErr
			}
			dirBase := filepath.Base(item.SourcePath)
			if pErr := managedParentsAreDirectories(parentRoot, dirBase); pErr != nil {
				_ = parentRoot.Close()
				return reverted, outDirs, undoMoves, pErr
			}
			err := parentRoot.Mkdir(dirBase, 0o750)
			if errors.Is(err, os.ErrExist) && removeRespelledFolder(parentRoot, dirBase) {
				err = parentRoot.Mkdir(dirBase, 0o750)
			}
			if err != nil && !errors.Is(err, os.ErrExist) {
				_ = parentRoot.Close()
				return reverted, outDirs, undoMoves, err
			}
			_ = parentRoot.Close()
			outDirs = append(outDirs, item.SourcePath)
			reverted++
			continue
		}
		if item.Op == "rmdir" {
			continue
		}
		switch item.Op {
		case "rename", "move":
			var state pathItemMoveState
			_ = json.Unmarshal([]byte(item.PriorState), &state)
			mv, err := s.prepareManagedMove(item.TargetPath, item.SourcePath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					reverted++
					continue
				}
				return reverted, outDirs, undoMoves, err
			}
			if err := executeManagedMove(mv, item.TargetPath, item.SourcePath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return reverted, outDirs, undoMoves, err
			}
			undoMoves = append(undoMoves, pathUndoMove{src: item.TargetPath, dst: item.SourcePath, move: mv})
			if state.IsDir {
				foldCase := s.managedPathFoldsCase(item.SourcePath)
				var pairs map[string]string
				if state.TargetLibraryID != "" && state.TargetLibraryID != state.LibraryID {
					pairs, err = managedMediaPathPairs(ctx, tx, item.TargetPath, item.SourcePath, "folder", foldCase)
					if err != nil {
						return reverted, outDirs, undoMoves, err
					}
				}
				if uErr := updateManagedMediaPathsTx(ctx, tx, item.TargetPath, item.SourcePath, "folder", foldCase); uErr != nil {
					return reverted, outDirs, undoMoves, uErr
				}
				if state.SourceRoot != "" && state.TargetRoot != "" {
					srcLib := state.TargetLibraryID
					if srcLib == "" {
						srcLib = state.LibraryID
					}
					if mErr := s.migrateFolderMetadataOnMoveTx(ctx, tx, srcLib, state.LibraryID, state.TargetRoot, state.SourceRoot, item.TargetPath, item.SourcePath, now); mErr != nil {
						return reverted, outDirs, undoMoves, mErr
					}
				}
				for _, origP := range pairs {
					if _, uErr := tx.ExecContext(ctx, `UPDATE media SET library_id = ? WHERE id IN (SELECT media_id FROM media_file WHERE path = ?)`, state.LibraryID, origP); uErr != nil {
						return reverted, outDirs, undoMoves, uErr
					}
				}
			}
			reverted++
		case "trash":
			var state pathItemTrashState
			if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
				return reverted, outDirs, undoMoves, err
			}
			if state.TrashID == "" || state.Root == "" {
				reverted++
				continue
			}
			trashDir := filepath.Join(managedTrashRoot(state.Root), state.TrashID)
			manifest, mErr := readManagedTrashManifest(trashDir)
			if errors.Is(mErr, os.ErrNotExist) {
				reverted++
				continue
			}
			if mErr != nil {
				return reverted, outDirs, undoMoves, mErr
			}
			mv, pErr := s.prepareManagedMove(manifest.TrashPath, manifest.OriginalPath)
			if pErr != nil {
				return reverted, outDirs, undoMoves, pErr
			}
			if err := executeManagedMove(mv, manifest.TrashPath, manifest.OriginalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return reverted, outDirs, undoMoves, err
			}
			undoMoves = append(undoMoves, pathUndoMove{src: manifest.TrashPath, dst: manifest.OriginalPath, move: mv})
			for _, c := range manifest.Companions {
				cTrash := filepath.Join(trashDir, "companions", c.TrashName)
				if _, stErr := os.Lstat(cTrash); errors.Is(stErr, os.ErrNotExist) {
					continue
				}
				cmv, cpErr := s.prepareManagedMove(cTrash, c.OriginalPath)
				if cpErr != nil {
					return reverted, outDirs, undoMoves, cpErr
				}
				if err := executeManagedMove(cmv, cTrash, c.OriginalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
					return reverted, outDirs, undoMoves, err
				}
				undoMoves = append(undoMoves, pathUndoMove{src: cTrash, dst: c.OriginalPath, move: cmv})
			}
			foldCase := s.managedPathFoldsCase(manifest.OriginalPath)
			if err := restoreManagedMediaTx(ctx, tx, manifest.OriginalPath, manifest.Kind, foldCase, now); err != nil {
				return reverted, outDirs, undoMoves, err
			}
			outDirs = append(outDirs, trashDir)
			reverted++
		case "write-tags":
			var state pathItemWriteTagsState
			if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
				return reverted, outDirs, undoMoves, err
			}
			if err := s.undoTagWrite(ctx, tx, item, state, journal, now); err != nil {
				return reverted, outDirs, undoMoves, err
			}
			reverted++
		case "media-core":
			var state pathItemCoreMetadataState
			if err := json.Unmarshal([]byte(item.PriorState), &state); err == nil && state.MediaID != "" {
				if _, uErr := tx.ExecContext(ctx,
					`UPDATE media SET title = ?, year = ?, summary = ? WHERE id = ?`,
					state.Title, state.Year, state.Summary, state.MediaID,
				); uErr != nil {
					return reverted, outDirs, undoMoves, uErr
				}
			}
			reverted++
		case "read-tags":
			reverted++
		}
	}
	return reverted, outDirs, undoMoves, nil
}

// RecentBatches returns recent op_batch summaries visible to filter, scoped to
// libraryID when non-empty.
func (s *Store) RecentBatches(ctx context.Context, libraryID LibraryID, limit int, filter LibraryFilter) ([]FileBatchSummary, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 200 {
		limit = 200
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if libraryID != "" {
		visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
		if err != nil {
			return nil, err
		}
		if !visible {
			return []FileBatchSummary{}, nil
		}
	}
	var libRoots []string
	var visibleLibs []Library
	if libraryID != "" {
		var err error
		libRoots, err = s.visibleLibraryRootsLocked(ctx, libraryID, filter)
		if err != nil {
			return nil, err
		}
	} else {
		lRows, lErr := s.catalogR.QueryContext(ctx, `SELECT id FROM library`)
		if lErr != nil {
			return nil, lErr
		}
		for lRows.Next() {
			var lid LibraryID
			if lRows.Scan(&lid) == nil {
				if vis, vErr := s.libraryVisibleLocked(ctx, lid, filter); vErr == nil && vis {
					visibleLibs = append(visibleLibs, Library{ID: lid})
				}
			}
		}
		_ = lRows.Close()
		if err := lRows.Err(); err != nil {
			return nil, err
		}
	}

	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT b.id, b.kind, b.created_at_ms, b.undone_at_ms,
		       (SELECT COUNT(*) FROM op_batch_item i WHERE i.batch_id = b.id) +
		       (SELECT COUNT(*) FROM op_batch_path_item p WHERE p.batch_id = b.id) AS item_count
		FROM op_batch b
		ORDER BY b.created_at_ms DESC, b.id DESC
		LIMIT ?
	`, limit*4)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FileBatchSummary
	for rows.Next() {
		var b FileBatchSummary
		var createdMS, undoneMS int64
		if err := rows.Scan(&b.ID, &b.Kind, &createdMS, &undoneMS, &b.ItemCount); err != nil {
			return nil, err
		}
		if libraryID != "" {
			matches, mErr := s.batchBelongsToLibrarySQL(ctx, b.ID, libraryID, libRoots)
			if mErr != nil {
				return nil, mErr
			}
			if !matches {
				continue
			}
			b.LibraryID = libraryID
		} else {
			matchedLib := LibraryID("")
			for _, vl := range visibleLibs {
				vRoots, _ := s.visibleLibraryRootsLocked(ctx, vl.ID, filter)
				if ok, mErr := s.batchBelongsToLibrarySQL(ctx, b.ID, vl.ID, vRoots); mErr == nil && ok {
					matchedLib = vl.ID
					break
				}
			}
			if matchedLib == "" {
				continue
			}
			b.LibraryID = matchedLib
		}
		b.CreatedAt = millisToTime(createdMS)
		if undoneMS != 0 {
			b.UndoneAt = millisToTime(undoneMS)
		}
		b.CanUndo = undoneMS == 0 && b.Kind != opKindPairMotionPart && b.Kind != opKindGroupStillVersion && b.Kind != opKindRegroupParts
		out = append(out, b)
		if len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []FileBatchSummary{}
	}
	return out, nil
}

func (s *Store) batchBelongsToLibrarySQL(ctx context.Context, batchID string, libraryID LibraryID, roots []string) (bool, error) {
	var hasMedia int
	if err := s.catalogR.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM op_batch_item i
			JOIN media m ON m.id = i.media_id
			WHERE i.batch_id = ? AND m.library_id = ?
		)
	`, batchID, libraryID).Scan(&hasMedia); err != nil {
		return false, err
	}
	if hasMedia != 0 {
		return true, nil
	}
	pathItems, err := batchPathItemsTx(ctx, s.catalogR, batchID)
	if err != nil {
		return false, err
	}
	for _, pi := range pathItems {
		var meta struct {
			LibraryID LibraryID `json:"libraryId"`
		}
		if err := json.Unmarshal([]byte(pi.PriorState), &meta); err == nil && meta.LibraryID == libraryID {
			return true, nil
		}
		for _, r := range roots {
			if pathWithinRoot(r, pi.SourcePath) {
				return true, nil
			}
		}
	}
	return false, nil
}

// ---- Fingerprint Re-Key Helper ----

// RekeyMediaFileFingerprintParams holds the post-writeback identity and
// anti-loop tracking values for RekeyMediaFileFingerprintTx.
type RekeyMediaFileFingerprintParams struct {
	OldFingerprint string
	NewFingerprint string
	OSHash         string
	SizeBytes      int64
	LastTagHash    string
	LastTagSyncAt  time.Time
}

// RekeyMediaFileFingerprintTx atomically re-keys a media_file row's
// content_fingerprint, oshash, size_bytes, last_tag_hash, last_tag_sync_ms,
// and all fingerprint-keyed dependent tables (media_file_stream,
// media_file_sidecar_caption, media_file_font_attachment, media_file_copy,
// source_end_observation, media_embedding) inside a single catalog transaction
// while preserving PRAGMA foreign_keys = ON and playback history.
func RekeyMediaFileFingerprintTx(ctx context.Context, tx *sql.Tx, params RekeyMediaFileFingerprintParams) error {
	if params.OldFingerprint == "" || params.NewFingerprint == "" {
		return ValidationError("old and new content fingerprints are required")
	}
	syncMS := int64(0)
	if !params.LastTagSyncAt.IsZero() {
		syncMS = timeToMillis(params.LastTagSyncAt.UTC())
	}

	if params.OldFingerprint == params.NewFingerprint {
		res, err := tx.ExecContext(ctx, `
			UPDATE media_file
			SET oshash = ?, size_bytes = ?, last_tag_hash = ?, last_tag_sync_ms = ?,
			    stat_device = 0, stat_inode = 0, stat_ctime_ns = 0
			WHERE content_fingerprint = ?
		`, params.OSHash, params.SizeBytes, params.LastTagHash, syncMS, params.OldFingerprint)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ValidationError("media file not found for fingerprint rekey")
		}
		return nil
	}

	// Read the existing row's missing_at_ms so we can restore it after swapping
	// without tripping partial unique indexes (WHERE missing_at_ms IS NULL) or
	// child table FK constraints (REFERENCES media_file(content_fingerprint)).
	var origMissing sql.NullInt64
	err := tx.QueryRowContext(ctx,
		`SELECT missing_at_ms FROM media_file WHERE content_fingerprint = ?`,
		params.OldFingerprint,
	).Scan(&origMissing)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("media file not found for fingerprint rekey")
	}
	if err != nil {
		return err
	}

	// 1. Remove any stale missing row that already carries NewFingerprint so
	//    re-keying back to a previously seen fingerprint does not collide on PK.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM media_file WHERE content_fingerprint = ? AND missing_at_ms IS NOT NULL`,
		params.NewFingerprint,
	); err != nil {
		return err
	}

	// 2. Insert the new media_file row temporarily marked missing_at_ms = 1 so
	//    it does not collide with media_file_available_path_uq or
	//    media_file_available_slot_uq while the old row still exists.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media_file (
			id, content_fingerprint, media_id, path, version_label, part_ordinal,
			missing_at_ms, last_seen_at_ms, size_bytes, mtime_ms, oshash, phash,
			provisional, match_pinned, decode_broken, decode_checked_at_ms,
			part_pinned, part_role, stat_device, stat_inode, stat_ctime_ns,
			last_tag_hash, last_tag_sync_ms
		)
		SELECT
			?, ?, media_id, path, version_label, part_ordinal,
			1, last_seen_at_ms, ?, mtime_ms, ?, phash,
			provisional, match_pinned, decode_broken, decode_checked_at_ms,
			part_pinned, part_role, 0, 0, 0,
			?, ?
		FROM media_file
		WHERE content_fingerprint = ?
	`, params.NewFingerprint, params.NewFingerprint,
		params.SizeBytes, params.OSHash, params.LastTagHash, syncMS,
		params.OldFingerprint); err != nil {
		return err
	}

	// 3. Repoint every dependent table from OldFingerprint to NewFingerprint.
	dependentUpdates := []string{
		`UPDATE media_file_stream SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE media_file_sidecar_caption SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE media_file_font_attachment SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE media_file_copy SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE source_end_observation SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE media_embedding SET media_fingerprint = ? WHERE media_fingerprint = ?`,
		`UPDATE playback_rendition SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE copy_peak_facts SET content_fingerprint = ? WHERE content_fingerprint = ?`,
		`UPDATE identify_request SET fingerprint = ? WHERE fingerprint = ?`,
	}
	for _, stmt := range dependentUpdates {
		if _, err := tx.ExecContext(ctx, stmt, params.NewFingerprint, params.OldFingerprint); err != nil {
			return err
		}
	}

	// 3. Delete the old media_file row (all child rows already repointed).
	if _, err := tx.ExecContext(ctx, `DELETE FROM media_file WHERE content_fingerprint = ?`, params.OldFingerprint); err != nil {
		return err
	}

	// 4. Restore the original missing_at_ms (NULL for live files) on the new row.
	if _, err := tx.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = ? WHERE content_fingerprint = ?`, origMissing, params.NewFingerprint); err != nil {
		return err
	}
	return nil
}

// otherLibraryRoots returns the roots of every other library, which may sit
// inside this one's.
func (s *Store) otherLibraryRoots(
	ctx context.Context,
	libraryID LibraryID,
	normKey func(string) string,
) (map[string]bool, error) {
	rows, err := s.catalogR.QueryContext(ctx, `SELECT root FROM library_roots WHERE library_id <> ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			return nil, err
		}
		if canonical, err := canonicalExistingPath(root); err == nil {
			root = canonical
		}
		out[normKey(root)] = true
	}
	return out, rows.Err()
}
