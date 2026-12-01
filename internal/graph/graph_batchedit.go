package graph

import (
	"context"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Per-item batch field edit (CORE-3135, assign-media design §6 NEW-AM11).
// batchEditPreview and batchEditApply take a list of {mediaID, field, value}
// edits, so each Media carries its own values, where bulkEditApply writes one
// value to every item. Each field is checked against the item's plugin
// declaration ("title" names the built-in title); an unknown field, a bad
// value or a duplicate fails that item only. Apply writes the rest at the
// manual tier as one undoable bulk-edit batch and logs one media.bulk_edit
// activity entry. Both are manager-gated and reveal-and-Library filtered: a
// Media the caller cannot see reports unknown-media, never an existence oracle.

// maxBatchEditEdits bounds the edit list: up to store.MaxBatchEditItems Media
// with a handful of fields each.
const maxBatchEditEdits = 5000

// Item problems decided here, before the store sees the item.
const (
	batchEditProblemUnknownField   = "unknown-field"
	batchEditProblemDuplicateField = "duplicate-field"
)

// BatchEditChangeInfo is one item's diff (preview) or result (apply). Problem
// is empty for an admissible item, else a stable code: unknown-media,
// unknown-field, duplicate-field, invalid-value or encrypted. A refused item
// writes nothing.
type BatchEditChangeInfo struct {
	MediaID   string              `json:"mediaID"`
	LibraryID string              `json:"libraryID"`
	Title     string              `json:"title"`
	Old       []BulkEditFieldInfo `json:"old"`
	New       []BulkEditFieldInfo `json:"new"`
	Problem   string              `json:"problem"`
}

// BatchEditResultInfo reports an applied batch edit: the batch id (the undo
// handle; empty when no item was written), the op kind, how many items were
// written, and every item's result in request order.
type BatchEditResultInfo struct {
	BatchID  string                `json:"batchID"`
	Kind     string                `json:"kind"`
	Affected int                   `json:"affected"`
	Items    []BatchEditChangeInfo `json:"items"`
}

type batchEditEntry struct {
	field string
	value any
}

// batchEditRow is one Media's grouped edits and, once checked, its typed item
// or the problem that refused it.
type batchEditRow struct {
	mediaID store.MediaID
	found   store.Media
	entries []batchEditEntry
	item    store.BatchEditItem
	problem string
}

func (h *Handler) batchEditPreview(ctx context.Context, scope auth.Scope, req request) ([]BatchEditChangeInfo, error) {
	rows, err := h.batchEditRows(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	items := admissibleBatchEditItems(rows)
	outcomes, err := h.store.BatchEditPreview(ctx, items, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	return batchEditChangeInfos(rows, outcomes), nil
}

func (h *Handler) batchEditApply(ctx context.Context, scope auth.Scope, req request) (BatchEditResultInfo, error) {
	rows, err := h.batchEditRows(ctx, scope, req)
	if err != nil {
		return BatchEditResultInfo{}, err
	}
	items := admissibleBatchEditItems(rows)
	batch, outcomes, err := h.store.BatchEditApply(ctx, items, scope.LibraryWriteFilter(store.LibraryWriteManager), time.Now().UTC())
	if err != nil {
		return BatchEditResultInfo{}, err
	}
	if batch.ID != "" {
		if err := h.logActivity(ctx, scope, store.ActivityMediaBulkEdit, "batch", batch.ID, ""); err != nil {
			return BatchEditResultInfo{}, err
		}
	}
	return BatchEditResultInfo{
		BatchID:  batch.ID,
		Kind:     batch.Kind,
		Affected: batch.Affected,
		Items:    batchEditChangeInfos(rows, outcomes),
	}, nil
}

// batchEditRows parses the edit list, groups it by Media in first-seen order
// and checks each visible item's fields against its plugin declaration.
func (h *Handler) batchEditRows(ctx context.Context, scope auth.Scope, req request) ([]*batchEditRow, error) {
	raw, _ := req.Variables["edits"].([]any)
	if len(raw) == 0 {
		return nil, clientError("edits is required")
	}
	if len(raw) > maxBatchEditEdits {
		return nil, clientError("batch edit is limited to 5000 edits")
	}
	rows := []*batchEditRow{}
	byID := map[store.MediaID]*batchEditRow{}
	for _, entry := range raw {
		obj, ok := entry.(map[string]any)
		if !ok {
			return nil, clientError("each edit must be an object")
		}
		mediaID, _ := obj["mediaID"].(string)
		field, _ := obj["field"].(string)
		mediaID, field = strings.TrimSpace(mediaID), strings.TrimSpace(field)
		if mediaID == "" || field == "" {
			return nil, clientError("each edit requires mediaID and field")
		}
		row := byID[store.MediaID(mediaID)]
		if row == nil {
			row = &batchEditRow{mediaID: store.MediaID(mediaID)}
			byID[row.mediaID] = row
			rows = append(rows, row)
		}
		row.entries = append(row.entries, batchEditEntry{field: field, value: obj["value"]})
	}
	if len(rows) > store.MaxBatchEditItems {
		return nil, clientError("batch edit is limited to 500 items")
	}
	ids := make([]store.MediaID, len(rows))
	for i, row := range rows {
		ids[i] = row.mediaID
	}
	visible, err := h.store.MediaByIDs(ctx, ids, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	specs := map[store.LibraryID]map[string]plugin.FieldSpec{}
	for _, row := range rows {
		media, ok := visible[row.mediaID]
		if !ok {
			row.problem = store.BatchEditProblemUnknownMedia
			continue
		}
		row.found = media
		declared, ok := specs[media.LibraryID]
		if !ok {
			declared = h.libraryMediaFieldSpecs(ctx, media.LibraryID)
			specs[media.LibraryID] = declared
		}
		row.item, row.problem = batchEditItem(row, declared)
	}
	return rows, nil
}

// libraryMediaFieldSpecs maps a Library's plugin-declared, editable (not
// sensitive) Media fields by name. Empty for a plugin-less Library.
func (h *Handler) libraryMediaFieldSpecs(ctx context.Context, libraryID store.LibraryID) map[string]plugin.FieldSpec {
	out := map[string]plugin.FieldSpec{}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return out
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(pluginID))
	if !ok {
		return out
	}
	for _, spec := range bundle.MediaFields {
		if !spec.Sensitive {
			out[spec.Name] = spec
		}
	}
	return out
}

// batchEditItem types one row's edits. "title" is the built-in title; every
// other field must be one the item's plugin declares.
func batchEditItem(row *batchEditRow, specs map[string]plugin.FieldSpec) (store.BatchEditItem, string) {
	item := store.BatchEditItem{MediaID: row.mediaID}
	seen := map[string]bool{}
	for _, entry := range row.entries {
		if seen[entry.field] {
			return item, batchEditProblemDuplicateField
		}
		seen[entry.field] = true
		if entry.field == "title" {
			title, ok := entry.value.(string)
			if !ok || strings.TrimSpace(title) == "" {
				return item, store.BatchEditProblemInvalidValue
			}
			item.Title = &title
			continue
		}
		spec, ok := specs[entry.field]
		if !ok {
			return item, batchEditProblemUnknownField
		}
		field, ok := batchEditFieldValue(spec, entry.value)
		if !ok {
			return item, store.BatchEditProblemInvalidValue
		}
		item.Fields = append(item.Fields, field)
	}
	return item, ""
}

// batchEditFieldValue parses a value against the declared field type.
func batchEditFieldValue(spec plugin.FieldSpec, value any) (store.MediaField, bool) {
	field := store.MediaField{Name: spec.Name, Type: store.EntityFieldType(spec.Type)}
	switch field.Type {
	case store.EntityFieldText, store.EntityFieldURL:
		text, ok := value.(string)
		field.Text = text
		return field, ok
	case store.EntityFieldNumber:
		n, err := numberValue(value)
		field.Number = n
		return field, err == nil
	case store.EntityFieldFlag:
		switch v := value.(type) {
		case bool:
			field.Flag = v
		case string:
			switch strings.TrimSpace(strings.ToLower(v)) {
			case "true":
				field.Flag = true
			case "false":
			default:
				return field, false
			}
		default:
			return field, false
		}
		return field, true
	case store.EntityFieldDate:
		t, err := dateValue(value)
		field.Date = t
		return field, err == nil
	}
	return field, false
}

func admissibleBatchEditItems(rows []*batchEditRow) []store.BatchEditItem {
	items := make([]store.BatchEditItem, 0, len(rows))
	for _, row := range rows {
		if row.problem == "" {
			items = append(items, row.item)
		}
	}
	return items
}

// batchEditChangeInfos merges the store's outcomes (one per admissible row, in
// order) back into the request's rows.
func batchEditChangeInfos(rows []*batchEditRow, outcomes []store.BatchEditOutcome) []BatchEditChangeInfo {
	out := make([]BatchEditChangeInfo, len(rows))
	next := 0
	for i, row := range rows {
		info := BatchEditChangeInfo{
			MediaID: string(row.mediaID), LibraryID: string(row.found.LibraryID), Title: row.found.Title,
			Old: []BulkEditFieldInfo{}, New: []BulkEditFieldInfo{}, Problem: row.problem,
		}
		if row.problem == "" && next < len(outcomes) {
			o := outcomes[next]
			next++
			info.LibraryID, info.Title, info.Problem = string(o.LibraryID), o.Title, o.Problem
			info.Old, info.New = bulkEditFieldInfos(o.Old), bulkEditFieldInfos(o.New)
		}
		out[i] = info
	}
	return out
}
