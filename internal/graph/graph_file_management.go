package graph

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// FileManagementPresetInfo is one plugin-declared rename/organize preset.
type FileManagementPresetInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Template    string `json:"template"`
	Description string `json:"description,omitempty"`
	FolderUnit  bool   `json:"folderUnit,omitempty"`
}

// FileManagementTokenInfo is one template token chip offered in the UI.
type FileManagementTokenInfo struct {
	Token    string `json:"token"`
	Label    string `json:"label"`
	Category string `json:"category,omitempty"`
	Example  string `json:"example,omitempty"`
}

// CompanionSidecarSpecInfo describes one plugin-declared companion sidecar rule.
type CompanionSidecarSpecInfo struct {
	Ext      string `json:"ext"`
	Label    string `json:"label,omitempty"`
	Group    string `json:"group,omitempty"`
	Writable bool   `json:"writable,omitempty"`
	Readonly bool   `json:"readonly,omitempty"`
}

// TagWritebackSpecInfo describes on-disk tag writeback capabilities.
type TagWritebackSpecInfo struct {
	Supported          bool     `json:"supported"`
	DefaultMode        string   `json:"defaultMode,omitempty"`
	Formats            []string `json:"formats,omitempty"`
	SidecarFormats     []string `json:"sidecarFormats,omitempty"`
	ReadonlyExtensions []string `json:"readonlyExtensions,omitempty"`
	WritableFields     []string `json:"writableFields,omitempty"`
}

// HygieneRuleSpecInfo describes one disk hygiene rule.
type HygieneRuleSpecInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Severity    string `json:"severity,omitempty"`
}

// FileManagementSpecInfo is the GraphQL projection of sdk.FileManagementSpec.
type FileManagementSpecInfo struct {
	StorageBacked     bool                       `json:"storageBacked"`
	Capabilities      []string                   `json:"capabilities"`
	Presets           []FileManagementPresetInfo `json:"presets"`
	Tokens            []FileManagementTokenInfo  `json:"tokens,omitempty"`
	FolderUnitMode    string                     `json:"folderUnitMode,omitempty"`
	CompanionSidecars []CompanionSidecarSpecInfo `json:"companionSidecars,omitempty"`
	TagWriteback      *TagWritebackSpecInfo      `json:"tagWriteback,omitempty"`
	HygieneRules      []HygieneRuleSpecInfo      `json:"hygieneRules,omitempty"`
}

// FilePlanTagDiffInfo describes one before/after tag diff in a FilePlan action.
type FilePlanTagDiffInfo struct {
	Field    string `json:"field"`
	OldValue string `json:"oldValue"`
	NewValue string `json:"newValue"`
	Source   string `json:"source,omitempty"`
}

// FilePlanActionInfo is one planned step in a FilePlanPreviewInfo.
type FilePlanActionInfo struct {
	ID           string   `json:"id"`
	MediaID      string   `json:"mediaID,omitempty"`
	Kind         string   `json:"kind"`
	OldPath      string   `json:"oldPath"`
	NewPath      string   `json:"newPath"`
	Sidecars     []string `json:"sidecars,omitempty"`
	SidecarCount int      `json:"sidecarCount,omitempty"`
	// TrashedPaths lists the files and folders this step moves to the trash:
	// what it removes, or the file it replaces.
	TrashedPaths   []string              `json:"trashedPaths,omitempty"`
	TagDiffs       []FilePlanTagDiffInfo `json:"tagDiffs,omitempty"`
	Conflict       bool                  `json:"conflict"`
	ConflictReason string                `json:"conflictReason,omitempty"`
}

// FilePlanSummaryInfo aggregates counts across a FilePlanPreviewInfo.
type FilePlanSummaryInfo struct {
	TotalActions  int `json:"totalActions"`
	MoveCount     int `json:"moveCount"`
	RenameCount   int `json:"renameCount"`
	TagWriteCount int `json:"tagWriteCount"`
	SidecarCount  int `json:"sidecarCount"`
	ConflictCount int `json:"conflictCount"`
}

// FilePlanPreviewInfo is the GraphQL response for filePlanPreview.
type FilePlanPreviewInfo struct {
	PlanHash        string               `json:"planHash"`
	Kind            string               `json:"kind"`
	LibraryID       string               `json:"libraryID"`
	CollisionPolicy string               `json:"collisionPolicy,omitempty"`
	Actions         []FilePlanActionInfo `json:"actions"`
	Summary         FilePlanSummaryInfo  `json:"summary"`
	HasConflicts    bool                 `json:"hasConflicts"`
}

// FilePlanApplyResultInfo is the GraphQL response for filePlanApply.
type FilePlanApplyResultInfo struct {
	BatchID      string `json:"batchID"`
	PlanHash     string `json:"planHash"`
	Kind         string `json:"kind"`
	AppliedCount int    `json:"appliedCount"`
	SkippedCount int    `json:"skippedCount"`
	SidecarCount int    `json:"sidecarCount"`
	Reversible   bool   `json:"reversible"`
}

// FileManagementPolicyInfo is the GraphQL response for fileManagementPolicy /
// setFileManagementPolicy.
type FileManagementPolicyInfo struct {
	LibraryID              string `json:"libraryID"`
	TagWritebackMode       string `json:"tagWritebackMode"`
	DefaultCollisionPolicy string `json:"defaultCollisionPolicy"`
	DefaultPresetID        string `json:"defaultPresetID,omitempty"`
	CustomTemplate         string `json:"customTemplate,omitempty"`
	PruneEmptyDirs         bool   `json:"pruneEmptyDirs"`
	CoupleSidecars         bool   `json:"coupleSidecars"`
}

// DiskHygieneFindingInfo is one actionable finding in DiskHygieneAuditInfo.
type DiskHygieneFindingInfo struct {
	MediaID       string `json:"mediaID,omitempty"`
	Path          string `json:"path"`
	RuleID        string `json:"ruleID"`
	Category      string `json:"category"`
	Message       string `json:"message"`
	SuggestedPath string `json:"suggestedPath,omitempty"`
}

// DiskHygieneAuditInfo is the GraphQL response for auditLibraryDiskHygiene.
type DiskHygieneAuditInfo struct {
	LibraryID            string                   `json:"libraryID"`
	AuditedAt            string                   `json:"auditedAt"`
	TagDriftCount        int                      `json:"tagDriftCount"`
	NonStandardPathCount int                      `json:"nonStandardPathCount"`
	DuplicateCount       int                      `json:"duplicateCount"`
	OrphanSidecarCount   int                      `json:"orphanSidecarCount"`
	Findings             []DiskHygieneFindingInfo `json:"findings"`
}

// RecentBatchInfo is one entry returned by recentBatches.
type RecentBatchInfo struct {
	BatchID    string  `json:"batchID"`
	LibraryID  string  `json:"libraryID,omitempty"`
	Kind       string  `json:"kind"`
	Affected   int     `json:"affected"`
	CreatedAt  string  `json:"createdAt"`
	Reversible bool    `json:"reversible"`
	UndoneAt   *string `json:"undoneAt,omitempty"`
	Summary    string  `json:"summary,omitempty"`
}

// ParsedFilenameFieldInfo is one field extracted by parseFilenamesPreview.
type ParsedFilenameFieldInfo struct {
	Field         string `json:"field"`
	Value         string `json:"value"`
	ExistingValue string `json:"existingValue,omitempty"`
	Locked        bool   `json:"locked,omitempty"`
}

// ParsedFilenameRowInfo is one item row in ParseFilenamesPreviewInfo.
type ParsedFilenameRowInfo struct {
	MediaID   string                    `json:"mediaID"`
	FileName  string                    `json:"fileName"`
	FilePath  string                    `json:"filePath"`
	Matched   bool                      `json:"matched"`
	Ambiguous bool                      `json:"ambiguous"`
	Reason    string                    `json:"reason,omitempty"`
	Fields    []ParsedFilenameFieldInfo `json:"fields"`
}

// ParseFilenamesPreviewInfo is the GraphQL response for parseFilenamesPreview.
type ParseFilenamesPreviewInfo struct {
	LibraryID      string                  `json:"libraryID"`
	Mask           string                  `json:"mask"`
	MatchedCount   int                     `json:"matchedCount"`
	UnmatchedCount int                     `json:"unmatchedCount"`
	AmbiguousCount int                     `json:"ambiguousCount"`
	Rows           []ParsedFilenameRowInfo `json:"rows"`
}

// ParseFilenamesApplyResultInfo is the GraphQL response for parseFilenamesApply.
type ParseFilenamesApplyResultInfo struct {
	BatchID      string `json:"batchID"`
	UpdatedCount int    `json:"updatedCount"`
	LockedCount  int    `json:"lockedCount"`
}

func fileManagementCapabilities(spec *sdk.FileManagementSpec, storageBacked, embeddedWrites bool) []string {
	if !storageBacked {
		return []string{}
	}
	caps := []string{"manage.files.browse", "manage.files.rename", "manage.files.organize", "manage.files.move"}
	sidecars := len(spec.CompanionSidecars) > 0
	if tags := spec.TagWriteback; tags != nil {
		// The SDK's closed format list includes both embedded and sidecar tags.
		embedded := false
		for _, format := range tags.Formats {
			if strings.HasSuffix(format, "-sidecar") {
				sidecars = true
			} else {
				embedded = true
			}
		}
		if embedded && embeddedWrites {
			caps = append(caps, "manage.files.tags.embedded")
		}
	}
	if sidecars {
		caps = append(caps, "manage.files.sidecars")
	}
	return append(caps, "manage.files.trash")
}

func (h *Handler) libraryFileManagementSpec(library store.Library) *FileManagementSpecInfo {
	if h.plugins == nil || library.PluginID == nil || *library.PluginID == "" {
		return nil
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(*library.PluginID))
	if !ok || bundle.FileManagement == nil {
		return nil
	}
	spec := bundle.FileManagement
	storageBacked := spec.StorageBacked && !library.Encrypted

	presets := make([]FileManagementPresetInfo, 0, len(spec.Presets))
	for _, p := range spec.Presets {
		label := p.DisplayName["en"]
		if label == "" {
			for _, v := range p.DisplayName {
				if v != "" {
					label = v
					break
				}
			}
		}
		if label == "" {
			label = p.ID
		}
		presets = append(presets, FileManagementPresetInfo{
			ID:         p.ID,
			Label:      label,
			Template:   p.Template,
			FolderUnit: spec.FolderUnitMode == "dedicated-media-dir",
		})
	}

	tokens := []FileManagementTokenInfo{
		{Token: "{title}", Label: "Title", Category: "core", Example: "Example Title"},
		{Token: "{year}", Label: "Year", Category: "core", Example: "2024"},
		{Token: "{ext}", Label: "Extension", Category: "file", Example: "mp4"},
	}
	for _, mf := range bundle.MediaFields {
		label := mf.Label["en"]
		if label == "" {
			label = mf.Name
		}
		tokens = append(tokens, FileManagementTokenInfo{
			Token:    "{" + mf.Name + "}",
			Label:    label,
			Category: "plugin",
		})
	}

	var sidecars []CompanionSidecarSpecInfo
	for _, c := range spec.CompanionSidecars {
		for _, ext := range c.Extensions {
			sidecars = append(sidecars, CompanionSidecarSpecInfo{
				Ext:      ext,
				Label:    c.Kind,
				Group:    c.Kind,
				Writable: storageBacked && c.RewritePaths,
				Readonly: !storageBacked || !c.RewritePaths,
			})
		}
	}

	var tw *TagWritebackSpecInfo
	if spec.TagWriteback != nil {
		writableFields := make([]string, 0, len(spec.TagWriteback.FieldMappings))
		for _, fm := range spec.TagWriteback.FieldMappings {
			if fm.Writable {
				writableFields = append(writableFields, fm.Source)
			}
		}
		tw = &TagWritebackSpecInfo{
			Supported:      storageBacked,
			DefaultMode:    store.TagWritebackOff,
			Formats:        append([]string(nil), spec.TagWriteback.Formats...),
			WritableFields: writableFields,
		}
	}

	var hygieneRules []HygieneRuleSpecInfo
	if spec.HygieneRules != nil {
		hygieneRules = []HygieneRuleSpecInfo{
			{ID: string(store.HygieneJunkFiles), Label: "Junk files", Severity: "info"},
			{ID: string(store.HygieneOrphanSidecars), Label: "Orphan sidecars", Severity: "warn"},
			{ID: string(store.HygieneEmptyDirs), Label: "Empty folders", Severity: "info"},
			{ID: string(store.HygieneTagDrift), Label: "Tag drift", Severity: "warn"},
			{ID: string(store.HygieneNamingDrift), Label: "Non-standard paths", Severity: "info"},
			{ID: string(store.HygieneDuplicates), Label: "Duplicate files", Severity: "warn"},
		}
	}

	folderUnitMode := spec.FolderUnitMode
	if folderUnitMode == "" {
		folderUnitMode = "none"
	}

	return &FileManagementSpecInfo{
		StorageBacked:     storageBacked,
		Capabilities:      fileManagementCapabilities(spec, storageBacked, h.store != nil && h.store.EmbeddedTagWrites()),
		Presets:           presets,
		Tokens:            tokens,
		FolderUnitMode:    folderUnitMode,
		CompanionSidecars: sidecars,
		TagWriteback:      tw,
		HygieneRules:      hygieneRules,
	}
}

func (h *Handler) resolveLibrarySpec(ctx context.Context, libraryID store.LibraryID) *sdk.FileManagementSpec {
	if h.store == nil || h.plugins == nil {
		return nil
	}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return nil
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return nil
	}
	return bundle.FileManagement
}

type cachedFilePlan struct {
	request store.FilePlanRequest
	plan    store.FilePlan
}

func (h *Handler) cacheFilePlan(req store.FilePlanRequest, plan store.FilePlan) {
	if plan.PlanHash == "" {
		return
	}
	h.filePlanMu.Lock()
	defer h.filePlanMu.Unlock()
	if h.filePlanCache == nil {
		h.filePlanCache = make(map[string]cachedFilePlan)
	}
	if _, exists := h.filePlanCache[plan.PlanHash]; !exists {
		h.filePlanOrder = append(h.filePlanOrder, plan.PlanHash)
		if len(h.filePlanOrder) > 64 {
			oldest := h.filePlanOrder[0]
			h.filePlanOrder = h.filePlanOrder[1:]
			delete(h.filePlanCache, oldest)
		}
	}
	h.filePlanCache[plan.PlanHash] = cachedFilePlan{request: req, plan: plan}
}

func (h *Handler) lookupCachedFilePlan(planHash string) (cachedFilePlan, bool) {
	h.filePlanMu.Lock()
	defer h.filePlanMu.Unlock()
	c, ok := h.filePlanCache[planHash]
	return c, ok
}

func (h *Handler) filePlanPreview(ctx context.Context, scope auth.Scope, req request) (FilePlanPreviewInfo, error) {
	if h.store == nil {
		return FilePlanPreviewInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return FilePlanPreviewInfo{}, clientError("libraryID is required")
	}
	kind := trimmedVariable(req, "kind")
	if kind == "" {
		return FilePlanPreviewInfo{}, clientError("kind is required")
	}

	v := newVars(req)
	mediaIDStrs, _ := v.StringList("mediaIDs", "mediaIDs")
	paths, _ := v.StringList("paths", "paths")
	fields, _ := v.StringList("fields", "fields")
	pruneEmptyDirs, hasPruneEmptyDirs := v.Bool("pruneEmptyDirs")
	if err := v.Err(); err != nil {
		return FilePlanPreviewInfo{}, err
	}
	template := stringVar(req, "template")
	destinationLibraryID := trimmedVariable(req, "destinationLibraryID")
	destinationFolder := stringVar(req, "destinationFolder")
	collisionPolicy := trimmedVariable(req, "collisionPolicy")
	tagDirection := trimmedVariable(req, "tagDirection")

	var mediaIDs []store.MediaID
	for _, id := range mediaIDStrs {
		if strings.TrimSpace(id) != "" {
			mediaIDs = append(mediaIDs, store.MediaID(id))
		}
	}

	var renames []store.ManagedPathRename
	if rawRenames, ok := req.Variables["renames"]; ok && rawRenames != nil {
		if list, ok := rawRenames.([]any); ok {
			for _, elem := range list {
				obj, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				p, _ := obj["path"].(string)
				n, _ := obj["name"].(string)
				if strings.TrimSpace(p) != "" && strings.TrimSpace(n) != "" {
					renames = append(renames, store.ManagedPathRename{Path: p, Name: n})
				}
			}
		}
	}

	storeKind := store.FilePlanKind(kind)
	if kind == "tag-writeback" {
		if tagDirection == "read" {
			storeKind = store.FilePlanReadTags
		} else {
			storeKind = store.FilePlanWriteTags
		}
	} else if kind == "tag-readback" {
		storeKind = store.FilePlanReadTags
	} else if kind == "rename" && len(renames) == 0 && template != "" {
		storeKind = store.FilePlanOrganize
	}

	storeReq := store.FilePlanRequest{
		LibraryID:          store.LibraryID(libraryID),
		Kind:               storeKind,
		Renames:            renames,
		Paths:              paths,
		DestinationLibrary: store.LibraryID(destinationLibraryID),
		DestinationFolder:  destinationFolder,
		MediaIDs:           mediaIDs,
		Fields:             fields,
	}
	if storeKind == store.FilePlanReadTags {
		types, err := h.batchFieldTypes(ctx, storeReq.LibraryID)
		if err != nil {
			return FilePlanPreviewInfo{}, err
		}
		storeReq.FieldTypes = types
	}
	if storeKind == store.FilePlanOrganize {
		// Folder layout is independent of consent to remove empty directories.
		// The store applies the saved policy only when it also picks the template,
		// so omitted arguments take the Library's defaults here.
		if !hasPruneEmptyDirs || collisionPolicy == "" {
			policy, err := h.store.LibraryFileManagementPolicy(ctx, storeReq.LibraryID, scope.LibraryFilter())
			if err != nil {
				return FilePlanPreviewInfo{}, err
			}
			if !hasPruneEmptyDirs {
				pruneEmptyDirs = policy.PruneEmptyDirs
			}
			if collisionPolicy == "" {
				collisionPolicy = string(policy.CollisionPolicy)
			}
		}
		storeReq.Organize = &store.OrganizeOptions{
			Template:        template,
			CollisionPolicy: store.OrganizeCollisionPolicy(collisionPolicy),
			PruneEmptyDirs:  pruneEmptyDirs,
			InPlace:         kind == "rename",
		}
	}

	spec := h.resolveLibrarySpec(ctx, store.LibraryID(libraryID))
	plan, err := h.store.FilePlanPreview(ctx, storeReq, spec, scope.LibraryFilter())
	if err != nil {
		return FilePlanPreviewInfo{}, err
	}
	h.cacheFilePlan(storeReq, plan)

	actions := make([]FilePlanActionInfo, 0, len(plan.Actions))
	var summary FilePlanSummaryInfo
	for i, act := range plan.Actions {
		var diffs []FilePlanTagDiffInfo
		for _, d := range act.TagDiffs {
			diffs = append(diffs, FilePlanTagDiffInfo{
				Field:    d.Field,
				OldValue: d.OldValue,
				NewValue: d.NewValue,
				Source:   d.Source,
			})
		}
		sidecars := act.Companions
		if sidecars == nil {
			sidecars = []string{}
		}
		actions = append(actions, FilePlanActionInfo{
			ID:             fmt.Sprintf("act-%d", i),
			MediaID:        string(act.MediaID),
			Kind:           act.Op,
			OldPath:        act.SourcePath,
			NewPath:        act.TargetPath,
			Sidecars:       sidecars,
			SidecarCount:   len(sidecars),
			TrashedPaths:   act.TrashedPaths(),
			TagDiffs:       diffs,
			Conflict:       act.Conflict,
			ConflictReason: act.ConflictMsg,
		})
		if act.Op != "skip" {
			summary.TotalActions++
		}
		summary.SidecarCount += len(sidecars)
		if act.Conflict {
			summary.ConflictCount++
		}
		switch act.Op {
		case "move":
			summary.MoveCount++
		case "rename":
			summary.RenameCount++
		case "write-tags":
			summary.TagWriteCount++
		}
	}

	return FilePlanPreviewInfo{
		PlanHash:        plan.PlanHash,
		Kind:            kind,
		LibraryID:       libraryID,
		CollisionPolicy: collisionPolicy,
		Actions:         actions,
		Summary:         summary,
		HasConflicts:    plan.HasConflicts,
	}, nil
}

func (h *Handler) filePlanApply(ctx context.Context, scope auth.Scope, req request) (FilePlanApplyResultInfo, error) {
	if h.store == nil {
		return FilePlanApplyResultInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return FilePlanApplyResultInfo{}, clientError("libraryID is required")
	}
	planHash := trimmedVariable(req, "planHash")
	if planHash == "" {
		return FilePlanApplyResultInfo{}, clientError("planHash is required")
	}
	v := newVars(req)
	excludedIDs, _ := v.StringList("excludedActionIDs", "excludedActionIDs")
	if err := v.Err(); err != nil {
		return FilePlanApplyResultInfo{}, err
	}
	collisionPolicy := trimmedVariable(req, "collisionPolicy")

	cached, ok := h.lookupCachedFilePlan(planHash)
	if !ok {
		return FilePlanApplyResultInfo{}, clientError("planHash not found or expired; re-run filePlanPreview")
	}
	storeReq := cached.request
	if cached.request.Organize != nil {
		orgCopy := *cached.request.Organize
		storeReq.Organize = &orgCopy
	}
	if store.LibraryID(libraryID) != storeReq.LibraryID {
		return FilePlanApplyResultInfo{}, clientError("libraryID does not match previewed plan")
	}
	storeReq.ExpectedPlanHash = planHash
	if collisionPolicy != "" && storeReq.Organize != nil && store.OrganizeCollisionPolicy(collisionPolicy) != storeReq.Organize.CollisionPolicy {
		return FilePlanApplyResultInfo{}, clientError("collisionPolicy changed since preview; re-run filePlanPreview")
	}
	var excludedSet map[int]bool
	if len(excludedIDs) > 0 {
		excludedSet = make(map[int]bool, len(excludedIDs))
		for _, id := range excludedIDs {
			if strings.HasPrefix(id, "act-") {
				if idx, pErr := strconv.Atoi(strings.TrimPrefix(id, "act-")); pErr == nil && idx >= 0 {
					storeReq.ExcludedIndices = append(storeReq.ExcludedIndices, idx)
					excludedSet[idx] = true
				}
			}
		}
	}

	spec := h.resolveLibrarySpec(ctx, storeReq.LibraryID)
	batch, results, err := h.store.FilePlanApply(ctx, storeReq, spec, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return FilePlanApplyResultInfo{}, err
	}
	applied := 0
	skipped := 0
	sidecarCount := 0
	for i, act := range cached.plan.Actions {
		if excludedSet[i] {
			continue
		}
		sidecarCount += len(act.Companions)
	}
	for _, r := range results {
		if r.Applied {
			applied++
		} else if r.Skipped {
			skipped++
		}
	}
	return FilePlanApplyResultInfo{
		BatchID:      batch.ID,
		PlanHash:     planHash,
		Kind:         string(storeReq.Kind),
		AppliedCount: applied,
		SkippedCount: skipped,
		SidecarCount: sidecarCount,
		Reversible:   batch.ID != "",
	}, nil
}

// writeTagsOnEdit writes edited catalog fields to disk for libraries whose
// policy is on-edit. The catalog edit has already committed, so a failed
// writeback is logged and left for the tag drift audit to report. batchID names
// the undoable batch of that edit, if it has one: undoing it restores the files.
func (h *Handler) writeTagsOnEdit(ctx context.Context, scope auth.Scope, ids []store.MediaID, batchID string) {
	filter := scope.LibraryWriteFilter(store.LibraryWriteManager)
	byLibrary := make(map[store.LibraryID][]store.MediaID)
	for _, id := range ids {
		media, err := h.store.Media(ctx, id, filter)
		if err != nil {
			slog.WarnContext(ctx, "on-edit tag writeback skipped", "mediaID", id, "error", err)
			continue
		}
		byLibrary[media.LibraryID] = append(byLibrary[media.LibraryID], id)
	}
	for libraryID, mediaIDs := range byLibrary {
		if err := h.writeLibraryTagsOnEdit(ctx, libraryID, mediaIDs, batchID, filter); err != nil {
			slog.WarnContext(ctx, "on-edit tag writeback failed", "libraryID", libraryID, "error", err)
		}
	}
}

func (h *Handler) writeLibraryTagsOnEdit(ctx context.Context, libraryID store.LibraryID, mediaIDs []store.MediaID, batchID string, filter store.LibraryFilter) error {
	policy, err := h.store.LibraryFileManagementPolicy(ctx, libraryID, filter)
	if err != nil || policy.TagWritebackMode != store.TagWritebackOnEdit {
		return err
	}
	spec := h.resolveLibrarySpec(ctx, libraryID)
	if spec == nil || spec.TagWriteback == nil {
		return nil
	}
	planReq := store.FilePlanRequest{LibraryID: libraryID, Kind: store.FilePlanWriteTags, MediaIDs: mediaIDs}
	plan, err := h.store.FilePlanPreview(ctx, planReq, spec, filter)
	if errors.Is(err, store.ErrEmbeddedTagWritesOff) {
		return nil // This release leaves media files alone, so nothing failed.
	}
	if err != nil || len(plan.Actions) == 0 {
		return err
	}
	planReq.ExpectedPlanHash, planReq.JoinBatchID = plan.PlanHash, batchID
	_, _, err = h.store.FilePlanApply(ctx, planReq, spec, filter, time.Now().UTC())
	return err
}

func (h *Handler) recentBatches(ctx context.Context, scope auth.Scope, req request) ([]RecentBatchInfo, error) {
	if h.store == nil {
		return []RecentBatchInfo{}, nil
	}
	libraryID := trimmedVariable(req, "libraryID")
	limit := boundedIntVar(req, "limit", 25, 200)
	batches, err := h.store.RecentBatches(ctx, store.LibraryID(libraryID), limit, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	out := make([]RecentBatchInfo, 0, len(batches))
	for _, b := range batches {
		var undoneAt *string
		if !b.UndoneAt.IsZero() {
			s := b.UndoneAt.UTC().Format(time.RFC3339)
			undoneAt = &s
		}
		batchLib := string(b.LibraryID)
		if batchLib == "" {
			batchLib = libraryID
		}
		out = append(out, RecentBatchInfo{
			BatchID:    b.ID,
			LibraryID:  batchLib,
			Kind:       b.Kind,
			Affected:   b.ItemCount,
			CreatedAt:  b.CreatedAt.UTC().Format(time.RFC3339),
			Reversible: b.CanUndo,
			UndoneAt:   undoneAt,
			Summary:    fmt.Sprintf("%s (%d items)", b.Kind, b.ItemCount),
		})
	}
	return out, nil
}

func fileManagementPolicyInfo(libraryID string, p store.FileManagementPolicy) FileManagementPolicyInfo {
	return FileManagementPolicyInfo{
		LibraryID:              libraryID,
		TagWritebackMode:       p.TagWritebackMode,
		DefaultCollisionPolicy: string(p.CollisionPolicy),
		DefaultPresetID:        p.PresetID,
		CustomTemplate:         p.CustomTemplate,
		PruneEmptyDirs:         p.PruneEmptyDirs,
		CoupleSidecars:         p.SidecarWritebackEnabled,
	}
}

func (h *Handler) fileManagementPolicy(ctx context.Context, scope auth.Scope, req request) (FileManagementPolicyInfo, error) {
	if h.store == nil {
		return FileManagementPolicyInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return FileManagementPolicyInfo{}, clientError("libraryID is required")
	}
	pol, err := h.store.LibraryFileManagementPolicy(ctx, store.LibraryID(libraryID), scope.LibraryFilter())
	if err != nil {
		return FileManagementPolicyInfo{}, err
	}
	return fileManagementPolicyInfo(libraryID, pol), nil
}

func (h *Handler) setFileManagementPolicy(ctx context.Context, scope auth.Scope, req request) (FileManagementPolicyInfo, error) {
	if h.store == nil {
		return FileManagementPolicyInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return FileManagementPolicyInfo{}, clientError("libraryID is required")
	}
	cur, err := h.store.LibraryFileManagementPolicy(ctx, store.LibraryID(libraryID), scope.LibraryFilter())
	if err != nil {
		return FileManagementPolicyInfo{}, err
	}
	if mode := trimmedVariable(req, "tagWritebackMode"); mode != "" {
		cur.TagWritebackMode = mode
	}
	if cp := trimmedVariable(req, "defaultCollisionPolicy"); cp != "" {
		cur.CollisionPolicy = store.OrganizeCollisionPolicy(cp)
	}
	if _, ok := req.Variables["defaultPresetID"]; ok {
		cur.PresetID = trimmedVariable(req, "defaultPresetID")
	}
	if _, ok := req.Variables["customTemplate"]; ok {
		cur.CustomTemplate = stringVar(req, "customTemplate")
	}
	if _, ok := req.Variables["pruneEmptyDirs"]; ok {
		cur.PruneEmptyDirs = boolVar(req, "pruneEmptyDirs")
	}
	if _, ok := req.Variables["coupleSidecars"]; ok {
		cur.SidecarWritebackEnabled = boolVar(req, "coupleSidecars")
	}
	updated, err := h.store.SetLibraryFileManagementPolicy(ctx, store.LibraryID(libraryID), cur, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return FileManagementPolicyInfo{}, err
	}
	return fileManagementPolicyInfo(libraryID, updated), nil
}

func (h *Handler) auditLibraryDiskHygiene(ctx context.Context, scope auth.Scope, req request) (DiskHygieneAuditInfo, error) {
	if h.store == nil {
		return DiskHygieneAuditInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return DiskHygieneAuditInfo{}, clientError("libraryID is required")
	}
	spec := h.resolveLibrarySpec(ctx, store.LibraryID(libraryID))
	report, err := h.store.AuditLibraryDiskHygiene(ctx, store.LibraryID(libraryID), spec, scope.LibraryFilter())
	if err != nil {
		return DiskHygieneAuditInfo{}, err
	}
	findings := make([]DiskHygieneFindingInfo, 0, len(report.Findings))
	for _, f := range report.Findings {
		findings = append(findings, DiskHygieneFindingInfo{
			MediaID:       string(f.MediaID),
			Path:          f.Path,
			RuleID:        string(f.Category),
			Category:      string(f.Category),
			Message:       f.Reason,
			SuggestedPath: f.SuggestedPath,
		})
	}
	return DiskHygieneAuditInfo{
		LibraryID:            libraryID,
		AuditedAt:            time.Now().UTC().Format(time.RFC3339),
		TagDriftCount:        report.Counts[string(store.HygieneTagDrift)],
		NonStandardPathCount: report.Counts[string(store.HygieneNamingDrift)],
		DuplicateCount:       report.Counts[string(store.HygieneDuplicates)],
		OrphanSidecarCount:   report.Counts[string(store.HygieneOrphanSidecars)],
		Findings:             findings,
	}, nil
}

func (h *Handler) parseFilenamesPreview(ctx context.Context, scope auth.Scope, req request) (ParseFilenamesPreviewInfo, error) {
	if h.store == nil {
		return ParseFilenamesPreviewInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return ParseFilenamesPreviewInfo{}, clientError("libraryID is required")
	}
	mask := stringVar(req, "mask")
	v := newVars(req)
	mediaIDStrs, _ := v.StringList("mediaIDs", "mediaIDs")
	if err := v.Err(); err != nil {
		return ParseFilenamesPreviewInfo{}, err
	}
	mediaIDs := make([]store.MediaID, 0, len(mediaIDStrs))
	for _, id := range mediaIDStrs {
		mediaIDs = append(mediaIDs, store.MediaID(id))
	}
	res, err := h.store.ParseFilenamesPreview(ctx, store.LibraryID(libraryID), mediaIDs, mask, scope.LibraryFilter())
	if err != nil {
		return ParseFilenamesPreviewInfo{}, err
	}
	rows := make([]ParsedFilenameRowInfo, 0, len(res.Rows))
	for _, r := range res.Rows {
		fields := make([]ParsedFilenameFieldInfo, 0, len(r.Fields))
		for _, f := range r.Fields {
			fields = append(fields, ParsedFilenameFieldInfo{
				Field:         f.Field,
				Value:         f.Value,
				ExistingValue: f.ExistingValue,
				Locked:        f.Locked,
			})
		}
		rows = append(rows, ParsedFilenameRowInfo{
			MediaID:   string(r.MediaID),
			FileName:  r.FileName,
			FilePath:  r.FilePath,
			Matched:   r.Matched,
			Ambiguous: r.Ambiguous,
			Reason:    r.Reason,
			Fields:    fields,
		})
	}
	return ParseFilenamesPreviewInfo{
		LibraryID:      string(res.LibraryID),
		Mask:           res.Mask,
		MatchedCount:   res.MatchedCount,
		UnmatchedCount: res.UnmatchedCount,
		AmbiguousCount: res.AmbiguousCount,
		Rows:           rows,
	}, nil
}

func (h *Handler) parseFilenamesApply(ctx context.Context, scope auth.Scope, req request) (ParseFilenamesApplyResultInfo, error) {
	if h.store == nil {
		return ParseFilenamesApplyResultInfo{}, clientError("store unavailable")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return ParseFilenamesApplyResultInfo{}, clientError("libraryID is required")
	}
	mask := stringVar(req, "mask")
	lockOnApply := boolVar(req, "lockOnApply")
	v := newVars(req)
	mediaIDStrs, _ := v.StringList("mediaIDs", "mediaIDs")
	if err := v.Err(); err != nil {
		return ParseFilenamesApplyResultInfo{}, err
	}
	mediaIDs := make([]store.MediaID, 0, len(mediaIDStrs))
	for _, id := range mediaIDStrs {
		mediaIDs = append(mediaIDs, store.MediaID(id))
	}
	types, err := h.batchFieldTypes(ctx, store.LibraryID(libraryID))
	if err != nil {
		return ParseFilenamesApplyResultInfo{}, err
	}
	res, err := h.store.ParseFilenamesApply(ctx, store.LibraryID(libraryID), mediaIDs, mask, lockOnApply, types, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return ParseFilenamesApplyResultInfo{}, err
	}
	// The request may name items the mask does not match, or none for all.
	h.writeTagsOnEdit(ctx, scope, res.Changed, res.BatchID)
	return ParseFilenamesApplyResultInfo{
		BatchID:      res.BatchID,
		UpdatedCount: res.UpdatedCount,
		LockedCount:  res.LockedCount,
	}, nil
}
