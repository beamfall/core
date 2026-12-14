package graph

import (
	"context"
	"errors"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// SavedFilterInfo is the wire shape for one SavedFilter.
type SavedFilterInfo struct {
	ID         string `json:"id"`
	ProfileID  string `json:"profileID"`
	LibraryID  string `json:"libraryID"`
	Name       string `json:"name"`
	FilterJSON string `json:"filterJSON"`
	Pinned     bool   `json:"pinned"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

// SmartCollectionInfo is the wire shape for one SmartCollection.
type SmartCollectionInfo struct {
	ID         string `json:"id"`
	LibraryID  string `json:"libraryID"`
	Name       string `json:"name"`
	SourceExpr string `json:"sourceExpr"`
	SortExpr   string `json:"sortExpr"`
	TrashedAt  string `json:"trashedAt,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

type CollectionInfo struct {
	ID          string                 `json:"id"`
	LibraryID   string                 `json:"libraryID"`
	ParentID    string                 `json:"parentID,omitempty"`
	Name        string                 `json:"name"`
	SortOrder   int                    `json:"sortOrder"`
	TrashedAt   string                 `json:"trashedAt,omitempty"`
	CreatedAt   string                 `json:"createdAt,omitempty"`
	UpdatedAt   string                 `json:"updatedAt,omitempty"`
	MemberCount int                    `json:"memberCount"`
	Members     []CollectionMemberInfo `json:"members"`
	// Private is true for a Collection only its owner Profile sees
	// (CORE-2992); false is a household Collection.
	Private bool `json:"private"`
	// CoverMediaID is the chosen cover member, empty when none is set or the
	// viewer cannot see it.
	CoverMediaID string `json:"coverMediaID,omitempty"`
	// SharedWithMe is true for another Profile's private Collection the
	// viewer reads through a share (CORE-2988); it is read-only to them.
	SharedWithMe bool `json:"sharedWithMe"`
	// OwnerProfileID names the owner of a private Collection; empty for a
	// household one.
	OwnerProfileID string `json:"ownerProfileID,omitempty"`
}

// CollectionSharesInfo is the read-share set of a private Collection, shown
// only to its owner (CORE-2988).
type CollectionSharesInfo struct {
	CollectionID string   `json:"collectionID"`
	ProfileIDs   []string `json:"profileIDs"`
	// Ambient lets shared screens (player-bound Devices, Ambient queues)
	// display the Collection.
	Ambient bool `json:"ambient"`
}

type CollectionMemberInfo struct {
	MediaID   string `json:"mediaID"`
	SortOrder int    `json:"sortOrder"`
	AddedAt   string `json:"addedAt,omitempty"`
}

func savedFilterInfo(f store.SavedFilter) SavedFilterInfo {
	return SavedFilterInfo{
		ID:         string(f.ID),
		ProfileID:  string(f.ProfileID),
		LibraryID:  string(f.LibraryID),
		Name:       f.Name,
		FilterJSON: f.FilterJSON,
		Pinned:     f.Pinned,
		CreatedAt:  formatOptionalTime(f.CreatedAt),
	}
}

func smartCollectionInfo(c store.SmartCollection) SmartCollectionInfo {
	return SmartCollectionInfo{
		ID:         string(c.ID),
		LibraryID:  string(c.LibraryID),
		Name:       c.Name,
		SourceExpr: c.SourceExpr,
		SortExpr:   c.SortExpr,
		TrashedAt:  formatOptionalTimePtr(c.TrashedAt),
		CreatedAt:  formatOptionalTime(c.CreatedAt),
	}
}

func formatOptionalTimePtr(value *time.Time) string {
	if value == nil {
		return ""
	}
	return formatOptionalTime(*value)
}

// collectionInfo builds the wire shape for a Collection with Reveal/Sealed
// visibility applied to its ordered static membership (ADR-0098 area 4):
// inaccessible/Sealed members are dropped before ordering and counting, so
// MemberCount and Members reflect only what this scope may see — they must not
// leak through counts, gaps, or ordering.
func collectionInfo(ctx context.Context, h *Handler, scope auth.Scope, c store.Collection) (CollectionInfo, error) {
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return CollectionInfo{}, err
	}
	return collectionInfoWithFilter(ctx, h, c, filter)
}

// collectionInfoWithFilter is collectionInfo with the sealed filter already
// resolved, so single-collection callers compute it once.
func collectionInfoWithFilter(ctx context.Context, h *Handler, c store.Collection, filter store.LibraryFilter) (CollectionInfo, error) {
	members, err := h.store.ResolveCollectionMembers(ctx, c.ID, filter)
	if err != nil {
		return CollectionInfo{}, err
	}
	cover, err := h.store.VisibleCollectionCover(ctx, c, filter)
	if err != nil {
		return CollectionInfo{}, err
	}
	return buildCollectionInfo(c, filter, members, cover), nil
}

func buildCollectionInfo(c store.Collection, filter store.LibraryFilter, members []store.CollectionMember, cover store.MediaID) CollectionInfo {
	info := CollectionInfo{
		ID:           string(c.ID),
		LibraryID:    string(c.LibraryID),
		ParentID:     string(c.ParentID),
		Name:         c.Name,
		SortOrder:    c.SortOrder,
		TrashedAt:    formatOptionalTimePtr(c.TrashedAt),
		CreatedAt:    formatOptionalTime(c.CreatedAt),
		UpdatedAt:    formatOptionalTime(c.UpdatedAt),
		MemberCount:  len(members),
		Members:      make([]CollectionMemberInfo, len(members)),
		Private:      c.Private(),
		CoverMediaID: string(cover),
	}
	if c.Private() {
		info.OwnerProfileID = string(c.OwnerProfileID)
		info.SharedWithMe = collectionSharedWithViewer(c, filter)
	}
	for i, member := range members {
		info.Members[i] = CollectionMemberInfo{
			MediaID:   string(member.MediaID),
			SortOrder: member.SortOrder,
			AddedAt:   formatOptionalTime(member.AddedAt),
		}
	}
	return info
}

// savedFilters returns the current Profile's saved filters for a Library.
func (h *Handler) savedFilters(ctx context.Context, scope auth.Scope, req request) ([]SavedFilterInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, clientError("unknown library")
	}
	filters, err := h.store.SavedFilters(ctx, scope.ProfileID, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	infos := make([]SavedFilterInfo, len(filters))
	for i, f := range filters {
		infos[i] = savedFilterInfo(f)
	}
	return infos, nil
}

// createSavedFilter creates a SavedFilter for the current Profile and a
// visible Library.
func (h *Handler) createSavedFilter(ctx context.Context, scope auth.Scope, req request) (SavedFilterInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	name := stringVar(req, "name")
	filterJSON := stringVar(req, "filterJSON")
	if libraryID == "" {
		return SavedFilterInfo{}, clientError("libraryID is required")
	}
	if name == "" {
		return SavedFilterInfo{}, clientError("name is required")
	}
	if filterJSON == "" {
		filterJSON = "{}"
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return SavedFilterInfo{}, err
	}
	if !visible {
		return SavedFilterInfo{}, clientError("unknown library")
	}
	f, err := h.store.CreateSavedFilter(ctx, store.SavedFilter{
		ProfileID:  scope.ProfileID,
		LibraryID:  store.LibraryID(libraryID),
		Name:       name,
		FilterJSON: filterJSON,
	}, time.Now().UTC())
	if err != nil {
		return SavedFilterInfo{}, err
	}
	return savedFilterInfo(f), nil
}

// deleteSavedFilter removes a SavedFilter owned by the current Profile.
func (h *Handler) deleteSavedFilter(ctx context.Context, scope auth.Scope, req request) (SavedFilterInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SavedFilterInfo{}, clientError("id is required")
	}
	// Check ownership before deleting: a Profile must only delete its own filters.
	f, err := h.store.SavedFilterByID(ctx, store.SavedFilterID(id))
	if err != nil || f.ProfileID != scope.ProfileID {
		return SavedFilterInfo{}, clientError("unknown saved filter")
	}
	removed, err := h.store.DeleteSavedFilter(ctx, store.SavedFilterID(id))
	if err != nil {
		return SavedFilterInfo{}, clientError("unknown saved filter")
	}
	if err := h.logActivity(ctx, scope, store.ActivitySavedFilterDelete, "saved_filter", string(removed.ID), removed.LibraryID); err != nil {
		return SavedFilterInfo{}, err
	}
	return savedFilterInfo(removed), nil
}

// smartCollections returns the SmartCollections for a visible Library;
// trashed ones are listed only with includeTrashed.
func (h *Handler) smartCollections(ctx context.Context, scope auth.Scope, req request) ([]SmartCollectionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, clientError("unknown library")
	}
	collections, err := h.store.SmartCollections(ctx, store.LibraryID(libraryID), boolVar(req, "includeTrashed"))
	if err != nil {
		return nil, err
	}
	infos := make([]SmartCollectionInfo, len(collections))
	for i, c := range collections {
		infos[i] = smartCollectionInfo(c)
	}
	return infos, nil
}

func (h *Handler) collections(ctx context.Context, scope auth.Scope, req request) ([]CollectionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, clientError("unknown library")
	}
	// Household Collections, the caller's own private ones and those shared
	// with it; any other private Collection is never listed (CORE-2992,
	// CORE-2988).
	filter, err := h.sealedFilter(ctx, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	collections, err := h.store.CollectionsForViewer(ctx, store.LibraryID(libraryID), filter, boolVar(req, "includeTrashed"))
	if err != nil {
		return nil, err
	}
	visibleCols := make([]store.Collection, 0, len(collections))
	for _, c := range collections {
		if c.TrashedAt != nil && collectionSharedWithViewer(c, filter) {
			// The owner's trash is theirs alone.
			continue
		}
		visibleCols = append(visibleCols, c)
	}
	membersByCol, coversByCol, err := h.store.ResolveCollectionsBatch(ctx, store.LibraryID(libraryID), visibleCols, filter)
	if err != nil {
		return nil, err
	}
	infos := make([]CollectionInfo, 0, len(visibleCols))
	for _, c := range visibleCols {
		infos = append(infos, buildCollectionInfo(c, filter, membersByCol[c.ID], coversByCol[c.ID]))
	}
	return infos, nil
}

// createSmartCollection creates a SmartCollection for a visible Library.
// Manager role is required (gated in execute dispatch block).
func (h *Handler) createSmartCollection(ctx context.Context, scope auth.Scope, req request) (SmartCollectionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	name := stringVar(req, "name")
	sourceExpr := stringVar(req, "sourceExpr")
	sortExpr := stringVar(req, "sortExpr")
	if libraryID == "" {
		return SmartCollectionInfo{}, clientError("libraryID is required")
	}
	if name == "" {
		return SmartCollectionInfo{}, clientError("name is required")
	}
	if sourceExpr == "" {
		sourceExpr = "{}"
	}
	if sortExpr == "" {
		sortExpr = "{}"
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	if !visible {
		return SmartCollectionInfo{}, clientError("unknown library")
	}
	c, err := h.store.CreateSmartCollection(ctx, store.SmartCollection{
		LibraryID:        store.LibraryID(libraryID),
		Name:             name,
		SourceExpr:       sourceExpr,
		SortExpr:         sortExpr,
		CreatedByProfile: scope.ProfileID, // ADR-0036: stamp authorship so My-Data export/disown is live
	}, time.Now().UTC())
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	return smartCollectionInfo(c), nil
}

func (h *Handler) updateSmartCollection(ctx context.Context, scope auth.Scope, req request) (SmartCollectionInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SmartCollectionInfo{}, clientError("id is required")
	}
	c, err := h.store.SmartCollectionByID(ctx, store.SmartCollectionID(id), false)
	if err != nil {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	visible, err := h.visibleLibrary(ctx, scope, c.LibraryID)
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	if !visible {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	updated, err := h.store.UpdateSmartCollection(ctx, store.SmartCollection{
		ID:         store.SmartCollectionID(id),
		Name:       stringVar(req, "name"),
		SourceExpr: stringVar(req, "sourceExpr"),
		SortExpr:   stringVar(req, "sortExpr"),
	})
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	return smartCollectionInfo(updated), nil
}

// deleteSmartCollection moves a SmartCollection of a visible Library to
// server-side trash (invariant 5); restoreSmartCollection brings it back.
// Manager role is required (gated in execute dispatch block).
func (h *Handler) deleteSmartCollection(ctx context.Context, scope auth.Scope, req request) (SmartCollectionInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SmartCollectionInfo{}, clientError("id is required")
	}
	// Check library visibility before deleting — reveal gate.
	c, err := h.store.SmartCollectionByID(ctx, store.SmartCollectionID(id), false)
	if err != nil {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	visible, err := h.visibleLibrary(ctx, scope, c.LibraryID)
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	if !visible {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	removed, err := h.store.TrashSmartCollection(ctx, store.SmartCollectionID(id), time.Now().UTC())
	if err != nil {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	if err := h.logActivity(ctx, scope, store.ActivitySmartCollectionDelete, "smart_collection", string(removed.ID), removed.LibraryID); err != nil {
		return SmartCollectionInfo{}, err
	}
	return smartCollectionInfo(removed), nil
}

// restoreSmartCollection takes a trashed SmartCollection of a visible Library
// out of trash with its name, rules and sort intact.
// Manager role is required (gated in execute dispatch block).
func (h *Handler) restoreSmartCollection(ctx context.Context, scope auth.Scope, req request) (SmartCollectionInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SmartCollectionInfo{}, clientError("id is required")
	}
	c, err := h.store.SmartCollectionByID(ctx, store.SmartCollectionID(id), true)
	if err != nil {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	visible, err := h.visibleLibrary(ctx, scope, c.LibraryID)
	if err != nil {
		return SmartCollectionInfo{}, err
	}
	if !visible {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	restored, err := h.store.RestoreSmartCollection(ctx, store.SmartCollectionID(id), time.Now().UTC())
	if err != nil {
		return SmartCollectionInfo{}, clientError("unknown smart collection")
	}
	return smartCollectionInfo(restored), nil
}

func (h *Handler) createCollection(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	name := stringVar(req, "name")
	if libraryID == "" {
		return CollectionInfo{}, clientError("libraryID is required")
	}
	if name == "" {
		return CollectionInfo{}, clientError("name is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return CollectionInfo{}, err
	}
	if !visible {
		return CollectionInfo{}, clientError("unknown library")
	}
	private := boolVar(req, "private")
	if err := collectionWriteAuthority(scope, private); err != nil {
		return CollectionInfo{}, err
	}
	var owner store.ProfileID
	if private {
		owner = scope.ProfileID
	}
	c, err := h.store.CreateCollection(ctx, store.Collection{
		LibraryID:      store.LibraryID(libraryID),
		ParentID:       store.CollectionID(trimmedVariable(req, "parentID")),
		Name:           name,
		SortOrder:      intVar(req, "sortOrder"),
		OwnerProfileID: owner,
	}, time.Now().UTC())
	if errors.Is(err, store.ErrCollectionNotFound) {
		return CollectionInfo{}, clientError("unknown collection")
	}
	if err != nil {
		return CollectionInfo{}, err
	}
	return collectionInfo(ctx, h, scope, c)
}

func (h *Handler) updateCollection(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "id"))
	if id == "" {
		return CollectionInfo{}, clientError("id is required")
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	patch := store.CollectionPatch{IncludeTrash: true}
	if _, ok := req.Variables["name"]; ok {
		name := stringVar(req, "name")
		patch.Name = &name
	}
	if _, ok := req.Variables["parentID"]; ok {
		parent := store.CollectionID(trimmedVariable(req, "parentID"))
		if parent == "" {
			patch.MoveToRoot = true
		} else {
			patch.ParentID = &parent
		}
	}
	if _, ok := req.Variables["sortOrder"]; ok {
		sortOrder := intVar(req, "sortOrder")
		patch.SortOrder = &sortOrder
	}
	if _, ok := req.Variables["coverMediaID"]; ok {
		cover := store.MediaID(trimmedVariable(req, "coverMediaID"))
		if cover == "" {
			patch.ClearCover = true
		} else {
			patch.CoverMediaID = &cover
		}
	}
	updated, err := h.store.UpdateCollection(ctx, id, patch, time.Now().UTC())
	if errors.Is(err, store.ErrCollectionNotFound) {
		return CollectionInfo{}, clientError("unknown collection")
	}
	if err != nil {
		return CollectionInfo{}, err
	}
	return collectionInfo(ctx, h, scope, updated)
}

func (h *Handler) deleteCollection(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "id"))
	if id == "" {
		return CollectionInfo{}, clientError("id is required")
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	removed, err := h.store.TrashCollection(ctx, id, time.Now().UTC())
	if err != nil {
		return CollectionInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityCollectionTrash, "collection", string(removed.ID), removed.LibraryID); err != nil {
		return CollectionInfo{}, err
	}
	return collectionInfo(ctx, h, scope, removed)
}

func (h *Handler) restoreCollection(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "id"))
	if id == "" {
		return CollectionInfo{}, clientError("id is required")
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	restored, err := h.store.RestoreCollection(ctx, id, time.Now().UTC())
	if err != nil {
		return CollectionInfo{}, err
	}
	return collectionInfo(ctx, h, scope, restored)
}

func (h *Handler) addCollectionMedia(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "collectionID"))
	if id == "" {
		id = store.CollectionID(trimmedVariable(req, "id"))
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	updated, err := h.store.AddCollectionMedia(ctx, id, mediaIDsFromVariables(req, "mediaIDs"), scope.LibraryWriteFilter(0), time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrCollectionNotFound) {
			return CollectionInfo{}, clientError("unknown collection")
		}
		if errors.Is(err, store.ErrCollectionReadOnly) {
			return CollectionInfo{}, clientError("collection is shared read-only")
		}
		return CollectionInfo{}, err
	}
	visible, err := h.visibleLibrary(ctx, scope, updated.LibraryID)
	if err != nil {
		return CollectionInfo{}, err
	}
	if !visible {
		return CollectionInfo{}, clientError("unknown collection")
	}
	return collectionInfo(ctx, h, scope, updated)
}

func (h *Handler) removeCollectionMedia(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "collectionID"))
	if id == "" {
		id = store.CollectionID(trimmedVariable(req, "id"))
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	updated, err := h.store.RemoveCollectionMedia(ctx, id, mediaIDsFromVariables(req, "mediaIDs"), scope.LibraryWriteFilter(0), time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrCollectionNotFound) {
			return CollectionInfo{}, clientError("unknown collection")
		}
		if errors.Is(err, store.ErrCollectionReadOnly) {
			return CollectionInfo{}, clientError("collection is shared read-only")
		}
		return CollectionInfo{}, err
	}
	visible, err := h.visibleLibrary(ctx, scope, updated.LibraryID)
	if err != nil {
		return CollectionInfo{}, err
	}
	if !visible {
		return CollectionInfo{}, clientError("unknown collection")
	}
	return collectionInfo(ctx, h, scope, updated)
}

func (h *Handler) reorderCollectionMedia(ctx context.Context, scope auth.Scope, req request) (CollectionInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "collectionID"))
	if id == "" {
		id = store.CollectionID(trimmedVariable(req, "id"))
	}
	if _, err := h.collectionForWrite(ctx, scope, id); err != nil {
		return CollectionInfo{}, err
	}
	updated, err := h.store.ReorderCollectionMedia(ctx, id, mediaIDsFromVariables(req, "mediaIDs"), scope.LibraryWriteFilter(0), time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrCollectionNotFound) {
			return CollectionInfo{}, clientError("unknown collection")
		}
		if errors.Is(err, store.ErrCollectionReadOnly) {
			return CollectionInfo{}, clientError("collection is shared read-only")
		}
		return CollectionInfo{}, err
	}
	visible, err := h.visibleLibrary(ctx, scope, updated.LibraryID)
	if err != nil {
		return CollectionInfo{}, err
	}
	if !visible {
		return CollectionInfo{}, clientError("unknown collection")
	}
	return collectionInfo(ctx, h, scope, updated)
}

// collectionForWrite resolves a Collection the caller may edit (CORE-2992).
// A Collection the caller cannot see, including another Profile's private
// one, answers "unknown collection" before any authority check, so a refusal
// never confirms it exists.
func (h *Handler) collectionForWrite(ctx context.Context, scope auth.Scope, id store.CollectionID) (store.Collection, error) {
	if id == "" {
		return store.Collection{}, clientError("id is required")
	}
	current, err := h.store.VisibleCollection(ctx, id, true, scope.LibraryFilter())
	if err != nil {
		return store.Collection{}, clientError("unknown collection")
	}
	if current.TrashedAt != nil && collectionSharedWithViewer(current, scope.LibraryFilter()) {
		// A grantee never sees the owner's trash, so it is unknown to them.
		return store.Collection{}, clientError("unknown collection")
	}
	if current.Private() && current.OwnerProfileID != scope.ProfileID {
		// Seen only through a share: shares grant reads, never edits.
		return store.Collection{}, clientError("collection is shared read-only")
	}
	visible, err := h.visibleLibrary(ctx, scope, current.LibraryID)
	if err != nil {
		return store.Collection{}, err
	}
	if !visible {
		return store.Collection{}, clientError("unknown collection")
	}
	if err := collectionWriteAuthority(scope, current.Private()); err != nil {
		return store.Collection{}, err
	}
	return current, nil
}

// collectionWriteAuthority is the Collection edit gate: a household Collection
// is Library curation and needs a manager Device; a private Collection needs
// its owner Profile, which collectionForWrite checks explicitly since a share
// also makes a private Collection visible (CORE-2988). A
// bound player display is a receiver and edits neither (ADR-0240).
func collectionWriteAuthority(scope auth.Scope, private bool) error {
	if scope.IsPlayerBound() {
		return clientError("player display cannot run this operation")
	}
	if private {
		if scope.ProfileID == "" {
			return clientError("a private collection requires a profile")
		}
		return nil
	}
	if scope.DeviceRole != store.DeviceRoleManager {
		return clientError("manager role required")
	}
	return nil
}

func mediaIDsFromVariables(req request, name string) []store.MediaID {
	raw := stringSliceVar(req, name)
	ids := make([]store.MediaID, 0, len(raw))
	for _, value := range raw {
		ids = append(ids, store.MediaID(value))
	}
	return ids
}

// collectionSharedWithViewer reports a private Collection the viewer sees
// through a share rather than as its owner (CORE-2988).
func collectionSharedWithViewer(c store.Collection, filter store.LibraryFilter) bool {
	return c.Private() && (filter.SharedScreen || c.OwnerProfileID != filter.ViewerProfileID)
}

// collectionShares returns a private Collection's share set to its owner.
// Anyone else, including a grantee, gets "unknown collection" or a read-only
// refusal; a shared screen never manages shares (CORE-2988).
func (h *Handler) collectionShares(ctx context.Context, scope auth.Scope, req request) (CollectionSharesInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "id"))
	if id == "" {
		id = store.CollectionID(trimmedVariable(req, "collectionID"))
	}
	if err := collectionShareAuthority(scope); err != nil {
		return CollectionSharesInfo{}, err
	}
	shares, err := h.store.CollectionSharesFor(ctx, id, scope.LibraryFilter())
	if err != nil {
		return CollectionSharesInfo{}, collectionShareError(err)
	}
	return collectionSharesInfo(id, shares), nil
}

// setCollectionShares replaces a private Collection's share set. Only the
// owner Profile may call it, and every grantee must be an enabled, non-Player
// Profile; the change applies to the next read (CORE-2988).
func (h *Handler) setCollectionShares(ctx context.Context, scope auth.Scope, req request) (CollectionSharesInfo, error) {
	id := store.CollectionID(trimmedVariable(req, "id"))
	if id == "" {
		id = store.CollectionID(trimmedVariable(req, "collectionID"))
	}
	if err := collectionShareAuthority(scope); err != nil {
		return CollectionSharesInfo{}, err
	}
	requested := stringSliceVar(req, "profileIDs")
	grantees := make([]store.ProfileID, 0, len(requested))
	if len(requested) > 0 {
		profiles, err := h.store.Profiles(ctx)
		if err != nil {
			return CollectionSharesInfo{}, err
		}
		eligible := make(map[store.ProfileID]bool, len(profiles))
		for _, p := range profiles {
			if !p.Disabled && p.Kind != store.ProfilePlayer {
				eligible[p.ID] = true
			}
		}
		for _, raw := range requested {
			pid := store.ProfileID(raw)
			if !eligible[pid] {
				return CollectionSharesInfo{}, clientError("unknown profile")
			}
			grantees = append(grantees, pid)
		}
	}
	shares, err := h.store.SetCollectionShares(ctx, id, store.CollectionShares{ProfileIDs: grantees, Ambient: boolVar(req, "ambient")}, scope.LibraryWriteFilter(0), time.Now().UTC())
	if err != nil {
		return CollectionSharesInfo{}, collectionShareError(err)
	}
	return collectionSharesInfo(id, shares), nil
}

func collectionShareAuthority(scope auth.Scope) error {
	if scope.IsPlayerBound() || scope.AmbientPosture {
		return clientError("player display cannot run this operation")
	}
	if scope.ProfileID == "" {
		return clientError("a private collection requires a profile")
	}
	return nil
}

func collectionShareError(err error) error {
	var validation store.ValidationError
	switch {
	case errors.Is(err, store.ErrCollectionNotFound):
		return clientError("unknown collection")
	case errors.Is(err, store.ErrCollectionReadOnly):
		return clientError("collection is shared read-only")
	case errors.As(err, &validation):
		return clientError(validation.Error())
	}
	return err
}

func collectionSharesInfo(id store.CollectionID, shares store.CollectionShares) CollectionSharesInfo {
	info := CollectionSharesInfo{CollectionID: string(id), ProfileIDs: make([]string, len(shares.ProfileIDs)), Ambient: shares.Ambient}
	for i, pid := range shares.ProfileIDs {
		info.ProfileIDs[i] = string(pid)
	}
	return info
}
