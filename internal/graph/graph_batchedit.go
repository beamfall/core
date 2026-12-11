package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Per-item batch field edit (NEW-AM11, ADR-0068 amendment H). Where
// bulkEditApply writes one value set to many Media, batchEditPreview and
// batchEditApply take [{mediaID, field, value}] with a value per item. Each
// field is validated against the item's own Library plugin's declared Media
// fields (plus the built-in title, sortTitle, summary and year), a failing
// row never blocks the rest, and every write lands at the manual tier so it
// survives rescan and re-identify. Manager-gated and reveal-and-Library
// filtered like the bulk-edit group; the batch size is bounded.

// BatchEditDiffInfo is one item's preview row. Error is non-empty when the
// row would not be written.
type BatchEditDiffInfo struct {
	MediaID   string `json:"mediaID"`
	LibraryID string `json:"libraryID"`
	Title     string `json:"title"`
	Field     string `json:"field"`
	Old       string `json:"old"`
	New       string `json:"new"`
	Error     string `json:"error"`
}

// BatchEditResultInfo is one item's apply outcome.
type BatchEditResultInfo struct {
	MediaID string `json:"mediaID"`
	Field   string `json:"field"`
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
}

func (h *Handler) batchEditPreview(ctx context.Context, scope auth.Scope, req request) ([]BatchEditDiffInfo, error) {
	items, err := batchEditItems(req)
	if err != nil {
		return nil, err
	}
	// The preview resolves the apply's write scope, so it offers exactly
	// the rows the apply would write.
	diffs, err := h.store.BatchEditPreview(ctx, items, scope.LibraryWriteFilter(store.LibraryWriteManager), h.batchFieldTypes)
	if err != nil {
		return nil, err
	}
	out := make([]BatchEditDiffInfo, len(diffs))
	for i, d := range diffs {
		out[i] = BatchEditDiffInfo{
			MediaID: string(d.MediaID), LibraryID: string(d.LibraryID), Title: d.Title,
			Field: d.Field, Old: d.Old, New: d.New, Error: d.Error,
		}
	}
	return out, nil
}

func (h *Handler) batchEditApply(ctx context.Context, scope auth.Scope, req request) ([]BatchEditResultInfo, error) {
	items, err := batchEditItems(req)
	if err != nil {
		return nil, err
	}
	results, err := h.store.BatchEditApply(ctx, items, scope.LibraryWriteFilter(store.LibraryWriteManager), h.batchFieldTypes)
	if err != nil {
		return nil, err
	}
	out := make([]BatchEditResultInfo, len(results))
	first := ""
	for i, r := range results {
		out[i] = BatchEditResultInfo{MediaID: string(r.MediaID), Field: r.Field, OK: r.OK, Error: r.Error}
		if r.OK && first == "" {
			first = string(r.MediaID)
		}
	}
	if first != "" {
		if err := h.logActivity(ctx, scope, store.ActivityMediaBulkEdit, "media", first, ""); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// batchFieldTypes resolves the plugin-declared Media fields a Library's items
// may be edited with.
func (h *Handler) batchFieldTypes(ctx context.Context, id store.LibraryID) (map[string]store.EntityFieldType, error) {
	types := map[string]store.EntityFieldType{}
	pluginID, err := h.store.LibraryPluginID(ctx, id)
	if err != nil {
		return nil, err
	}
	if pluginID == "" || h.plugins == nil {
		return types, nil
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return types, nil
	}
	for name, typ := range bundle.MediaFieldTypes() {
		types[name] = store.EntityFieldType(typ)
	}
	return types, nil
}

// batchEditItems reads the `items` argument. The batch must be non-empty and
// within the store bound; a malformed entry is a client error.
func batchEditItems(req request) ([]store.BatchEditItem, error) {
	raw, _ := req.Variables["items"].([]any)
	if len(raw) == 0 {
		return nil, clientError("items is required")
	}
	if len(raw) > store.MaxBatchEditItems {
		return nil, clientError("a batch edit takes at most 500 items")
	}
	items := make([]store.BatchEditItem, 0, len(raw))
	for _, entry := range raw {
		obj, ok := entry.(map[string]any)
		if !ok {
			return nil, clientError("each item must be an object")
		}
		mediaID, _ := obj["mediaID"].(string)
		field, _ := obj["field"].(string)
		value, _ := obj["value"].(string)
		items = append(items, store.BatchEditItem{MediaID: store.MediaID(mediaID), Name: field, Value: value})
	}
	return items, nil
}
