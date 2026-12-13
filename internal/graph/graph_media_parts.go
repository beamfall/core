package graph

import (
	"context"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Operator Part edits (CORE-3137, ADR-0068 amendment H): combine Media into
// one multi-Part Media, split Parts back out, reorder Parts. Each is one
// undoable batch that pins its result against rescans, and logs one
// media.parts_edit activity entry.

// combineMedia folds sourceMediaIDs into targetMediaID, appending their Parts
// after the target's in the order given.
func (h *Handler) combineMedia(ctx context.Context, scope auth.Scope, req request) (BatchResultInfo, error) {
	target := store.MediaID(trimmedVariable(req, "targetMediaID"))
	raw := stringSliceVar(req, "sourceMediaIDs")
	if target == "" || len(raw) == 0 {
		return BatchResultInfo{}, clientError("targetMediaID and sourceMediaIDs are required")
	}
	sources := make([]store.MediaID, len(raw))
	for i, id := range raw {
		sources[i] = store.MediaID(id)
	}
	batch, err := h.store.CombineMedia(ctx, target, sources, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return BatchResultInfo{}, err
	}
	libraryID, err := h.store.MediaLibrary(ctx, target)
	if err != nil {
		return BatchResultInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaPartsEdit, "batch", batch.ID, libraryID); err != nil {
		return BatchResultInfo{}, err
	}
	return batchResultInfo(batch), nil
}

// splitMedia moves partIDs out of mediaID into a Media of their own.
func (h *Handler) splitMedia(ctx context.Context, scope auth.Scope, req request) (BatchResultInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	partIDs := stringSliceVar(req, "partIDs")
	if mediaID == "" || len(partIDs) == 0 {
		return BatchResultInfo{}, clientError("mediaID and partIDs are required")
	}
	batch, err := h.store.SplitMedia(ctx, mediaID, partIDs, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return BatchResultInfo{}, err
	}
	libraryID, err := h.store.MediaLibrary(ctx, mediaID)
	if err != nil {
		return BatchResultInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaPartsEdit, "batch", batch.ID, libraryID); err != nil {
		return BatchResultInfo{}, err
	}
	return batchResultInfo(batch), nil
}

// reorderParts sets mediaID's Part playback order to partIDs.
func (h *Handler) reorderParts(ctx context.Context, scope auth.Scope, req request) (BatchResultInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	partIDs := stringSliceVar(req, "partIDs")
	if mediaID == "" || len(partIDs) == 0 {
		return BatchResultInfo{}, clientError("mediaID and partIDs are required")
	}
	batch, err := h.store.ReorderParts(ctx, mediaID, partIDs, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return BatchResultInfo{}, err
	}
	libraryID, err := h.store.MediaLibrary(ctx, mediaID)
	if err != nil {
		return BatchResultInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaPartsEdit, "batch", batch.ID, libraryID); err != nil {
		return BatchResultInfo{}, err
	}
	return batchResultInfo(batch), nil
}

// unpairMotionPart moves mediaID's motion Part back to a video Media of its
// own and pins both files against re-pairing (ADR-0045 amendment A.2.3). The
// batch undoes like any Part edit: undoBatch re-pairs.
func (h *Handler) unpairMotionPart(ctx context.Context, scope auth.Scope, req request) (BatchResultInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return BatchResultInfo{}, clientError("mediaID is required")
	}
	batch, err := h.store.UnpairMotionPart(ctx, mediaID, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return BatchResultInfo{}, err
	}
	libraryID, err := h.store.MediaLibrary(ctx, mediaID)
	if err != nil {
		return BatchResultInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityMediaPartsEdit, "batch", batch.ID, libraryID); err != nil {
		return BatchResultInfo{}, err
	}
	return batchResultInfo(batch), nil
}
