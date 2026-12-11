package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// feature:batch-edit — per-item batch field edit (NEW-AM11, ADR-0068
// amendment H). Unlike BulkEdit, which applies one value set to many Media,
// every item carries its own value, and every item succeeds or fails on its
// own: one bad row never blocks the rest. Writes land at the manual tier, so
// the field locks and survives rescan and re-identify.

// MaxBatchEditItems bounds one batch edit request.
const MaxBatchEditItems = 500

// Built-in lockable descriptive fields a batch edit may target alongside a
// plugin's declared Media fields.
const (
	BatchFieldTitle     = "title"
	BatchFieldSortTitle = "sortTitle"
	BatchFieldSummary   = "summary"
	BatchFieldYear      = "year"
)

// BatchEditItem is one per-item edit. Value is the raw wire string, coerced
// by the field's declared type (built-ins: year is a number, the rest text).
type BatchEditItem struct {
	MediaID MediaID
	Name    string
	Value   string
}

// BatchFieldTypes resolves the plugin-declared Media field types editable in
// one Library (the Library plugin's declared fields). A nil resolver, or a
// Library with no plugin, offers only the built-in fields.
type BatchFieldTypes func(ctx context.Context, id LibraryID) (map[string]EntityFieldType, error)

// coerceBatchValue parses a raw value into a typed MediaField.
func coerceBatchValue(name string, typ EntityFieldType, raw string) (MediaField, error) {
	f := MediaField{Name: name, Type: typ}
	switch typ {
	case EntityFieldText, EntityFieldURL:
		f.Text = raw
	case EntityFieldNumber:
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return f, errors.New(name + " requires a numeric value")
		}
		f.Number = n
	case EntityFieldFlag:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return f, errors.New(name + " requires true or false")
		}
		f.Flag = b
	case EntityFieldDate:
		text := strings.TrimSpace(raw)
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t, err = time.Parse("2006-01-02", text)
		}
		if err != nil {
			return f, errors.New(name + " requires an ISO-8601 date value")
		}
		f.Date = t.UTC()
	default:
		return f, errors.New("unknown media field type " + string(typ))
	}
	return f, nil
}

// resolveBatchField returns the item's typed field after checking the name is
// editable for the Media's Library and the value is well formed.
func resolveBatchField(ctx context.Context, item BatchEditItem, library LibraryID, types BatchFieldTypes, cache map[LibraryID]map[string]EntityFieldType) (MediaField, error) {
	name := strings.TrimSpace(item.Name)
	if name == "" {
		return MediaField{}, errors.New("field is required")
	}
	if IsBatchBuiltinField(name) {
		typ := EntityFieldText
		if name == BatchFieldYear {
			typ = EntityFieldNumber
		}
		f, err := coerceBatchValue(name, typ, item.Value)
		if err != nil {
			return f, err
		}
		if name == BatchFieldSortTitle {
			// The sort-title write trims; the preview shows what lands.
			f.Text = strings.TrimSpace(f.Text)
		}
		return f, validateBatchBuiltin(f)
	}
	declared, ok := cache[library]
	if !ok {
		declared = map[string]EntityFieldType{}
		if types != nil {
			var err error
			if declared, err = types(ctx, library); err != nil {
				return MediaField{}, err
			}
		}
		cache[library] = declared
	}
	typ, ok := declared[name]
	if !ok {
		return MediaField{}, errors.New(name + " is not an editable field for this item")
	}
	f, err := coerceBatchValue(name, typ, item.Value)
	if err != nil {
		return f, err
	}
	return f, validateMediaFields([]MediaField{f})
}

func validateBatchBuiltin(f MediaField) error {
	switch f.Name {
	case BatchFieldYear:
		if f.Number != float64(int(f.Number)) || f.Number < 0 || f.Number > 9999 {
			return errors.New("year must be a whole number from 0 to 9999")
		}
	case BatchFieldTitle:
		if strings.TrimSpace(f.Text) == "" {
			return errors.New("title cannot be empty")
		}
	}
	return nil
}

// IsBatchBuiltinField reports whether name is a built-in descriptive field.
func IsBatchBuiltinField(name string) bool {
	switch name {
	case BatchFieldTitle, BatchFieldSortTitle, BatchFieldSummary, BatchFieldYear:
		return true
	}
	return false
}

// BatchEditDiff is one item's preview: the current and proposed value as
// display strings. Error is set (and nothing would be written) when the item
// is invalid or not editable.
type BatchEditDiff struct {
	MediaID   MediaID
	LibraryID LibraryID
	Title     string
	Field     string
	Old       string
	New       string
	Error     string
}

// BatchEditResult is one item's apply outcome.
type BatchEditResult struct {
	MediaID MediaID
	Field   string
	OK      bool
	Error   string
}

var errBatchEditNotFound = errors.New("media not found")

func batchEditFieldString(f MediaField) string {
	switch f.Type {
	case EntityFieldNumber:
		return strconv.FormatFloat(f.Number, 'f', -1, 64)
	case EntityFieldFlag:
		return strconv.FormatBool(f.Flag)
	case EntityFieldDate:
		if f.Date.IsZero() {
			return ""
		}
		return f.Date.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	return f.Text
}

// batchEditVisible resolves the items' Media under the live write scope
// (session, device role, Profile Libraries, ceilings and grants), the same
// policy each apply write re-checks, so a preview never offers a row the
// apply would refuse. Encrypted libraries are flagged, as BulkEdit rejects
// them.
func (s *Store) batchEditVisible(ctx context.Context, items []BatchEditItem, filter LibraryFilter) (map[MediaID]Media, map[MediaID]bool, error) {
	if len(items) > MaxBatchEditItems {
		return nil, nil, ValidationError("a batch edit takes at most " + strconv.Itoa(MaxBatchEditItems) + " items")
	}
	ids := make([]MediaID, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.MediaID)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, nil, err
	}
	tx, err := s.catalogR.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return nil, nil, err
	}
	readers := mediaReaders{catalog: tx, encrypted: s.encryptedMediaReaderLocked}
	visible, err := visibleLibraryWriteMedia(ctx, readers, ids, filter, live)
	if err != nil {
		return nil, nil, err
	}
	encrypted := map[MediaID]bool{}
	byLibrary := map[LibraryID]bool{}
	for id, media := range visible {
		enc, ok := byLibrary[media.LibraryID]
		if !ok {
			enc = rejectEncryptedBulkEditLibrary(ctx, tx, media.LibraryID) != nil
			byLibrary[media.LibraryID] = enc
		}
		encrypted[id] = enc
	}
	return visible, encrypted, nil
}

// BatchEditPreview returns each item's diff without writing anything; New is
// exactly the value BatchEditApply would write. Items whose Media is outside
// the caller's write scope report the same "media not found" error as a
// missing one (never an existence oracle). types runs outside the store lock:
// a resolver may read the store itself.
func (s *Store) BatchEditPreview(ctx context.Context, items []BatchEditItem, filter LibraryFilter, types BatchFieldTypes) ([]BatchEditDiff, error) {
	visible, encrypted, err := s.batchEditVisible(ctx, items, filter)
	if err != nil {
		return nil, err
	}
	diffs := make([]BatchEditDiff, 0, len(items))
	type current struct {
		row   int
		media Media
		field string
	}
	var reads []current
	cache := map[LibraryID]map[string]EntityFieldType{}
	for _, it := range items {
		d := BatchEditDiff{MediaID: it.MediaID, Field: strings.TrimSpace(it.Name), New: it.Value}
		media, ok := visible[it.MediaID]
		switch {
		case !ok:
			d.Error = errBatchEditNotFound.Error()
		case encrypted[it.MediaID]:
			d.LibraryID, d.Title, d.Error = media.LibraryID, media.Title, encryptedBulkEditError
		default:
			d.LibraryID, d.Title = media.LibraryID, media.Title
			field, verr := resolveBatchField(ctx, it, media.LibraryID, types, cache)
			if verr != nil {
				d.Error = verr.Error()
				break
			}
			d.New = batchEditFieldString(field)
			reads = append(reads, current{row: len(diffs), media: media, field: field.Name})
		}
		diffs = append(diffs, d)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	for _, r := range reads {
		old, err := s.batchEditCurrent(ctx, r.media, r.field)
		if err != nil {
			return nil, err
		}
		diffs[r.row].Old = old
	}
	return diffs, nil
}

func (s *Store) batchEditCurrent(ctx context.Context, media Media, name string) (string, error) {
	switch name {
	case BatchFieldTitle:
		return media.Title, nil
	case BatchFieldSummary:
		return media.Summary, nil
	case BatchFieldYear:
		if media.Year == 0 {
			return "", nil
		}
		return strconv.Itoa(media.Year), nil
	case BatchFieldSortTitle:
		var sortTitle string
		err := s.catalogR.QueryRowContext(ctx,
			"SELECT sort_title FROM media_sort_title WHERE media_id = ?", media.ID).Scan(&sortTitle)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return sortTitle, err
	}
	current, err := s.mediaFieldsSQL(ctx, media.ID)
	if err != nil {
		return "", err
	}
	for _, f := range current {
		if f.Name == name {
			return batchEditFieldString(f), nil
		}
	}
	return "", nil
}

// BatchEditApply writes each valid item at the manual tier and reports a
// per-item result. Each item is its own transaction under the live write
// scope, so a failing item never affects the others and a write never lands
// outside what the caller may edit at that moment.
func (s *Store) BatchEditApply(ctx context.Context, items []BatchEditItem, filter LibraryFilter, types BatchFieldTypes) ([]BatchEditResult, error) {
	visible, encrypted, err := s.batchEditVisible(ctx, items, filter)
	if err != nil {
		return nil, err
	}
	results := make([]BatchEditResult, 0, len(items))
	cache := map[LibraryID]map[string]EntityFieldType{}
	for _, it := range items {
		r := BatchEditResult{MediaID: it.MediaID, Field: strings.TrimSpace(it.Name)}
		media, ok := visible[it.MediaID]
		if !ok {
			r.Error = errBatchEditNotFound.Error()
		} else if encrypted[it.MediaID] {
			r.Error = encryptedBulkEditError
		} else if field, verr := resolveBatchField(ctx, it, media.LibraryID, types, cache); verr != nil {
			r.Error = verr.Error()
		} else if werr := s.batchEditWrite(ctx, it.MediaID, field, filter); werr != nil {
			r.Error = werr.Error()
		} else {
			r.OK = true
		}
		results = append(results, r)
	}
	return results, nil
}

// batchEditWrite lands one field in one catalog transaction, re-checking the
// live write scope under the writer like BulkEditApply does.
func (s *Store) batchEditWrite(ctx context.Context, id MediaID, f MediaField, filter LibraryFilter) error {
	var md MediaMetadata
	builtin := IsBatchBuiltinField(f.Name)
	if builtin {
		md.Source = MutationSourceManual
		switch f.Name {
		case BatchFieldTitle:
			md.Title = &f.Text
		case BatchFieldSortTitle:
			md.SortTitle = &f.Text
		case BatchFieldSummary:
			md.Summary = &f.Text
		case BatchFieldYear:
			y := int(f.Number)
			md.Year = &y
		}
		if err := validateMediaMetadata(id, md); err != nil {
			return err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return err
	}
	readers := mediaReaders{catalog: tx, encrypted: s.encryptedMediaReaderLocked}
	visible, err := visibleLibraryWriteMedia(ctx, readers, []MediaID{id}, filter, live)
	if err != nil {
		return err
	}
	media, ok := visible[id]
	if !ok {
		return errBatchEditNotFound
	}
	if err := rejectEncryptedBulkEditLibrary(ctx, tx, media.LibraryID); err != nil {
		return err
	}
	if builtin {
		err = updateMediaMetadataTx(ctx, tx, id, md)
	} else {
		_, err = upsertMediaFieldsTx(ctx, tx, id, []MediaField{f}, MutationSourceManual, false)
	}
	if err != nil {
		return err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return err
	}
	s.emitMediaUpdated(ctx, id)
	return nil
}
