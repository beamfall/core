package store

import (
	"context"
	"slices"
)

// CreditIdentityField stores the provider-qualified identity of an imported
// credit. It is an internal field, never a display field.
const CreditIdentityField = "_core-credit-identity"

// collapseCreditSearchHits keeps the best ranked visible hit for each verified
// identity on the public catalog plane. Private catalog planes stay separate.
func (s *Store) collapseCreditSearchHits(ctx context.Context, items []SourceItem) ([]SourceItem, error) {
	var ids []EntityID
	for _, item := range items {
		if s.encryptedDBs[item.LibraryID] == nil {
			ids = append(ids, EntityID(item.ID))
		}
	}
	keys := make(map[MediaID]string)
	for _, batch := range entityIDBatches(ids, entityIDBatchSize) {
		in, args := entityIDPlaceholders(batch)
		// #nosec G202 -- in is a list of generated placeholders.
		rows, err := s.catalogR.QueryContext(ctx, `
			SELECT entity_id, kind, value FROM entity_field_text
			WHERE field = ? AND entity_id IN (`+in+`)`, append([]any{CreditIdentityField}, args...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id MediaID
			var kind, value string
			if err := rows.Scan(&id, &kind, &value); err != nil {
				rows.Close()
				return nil, err
			}
			if value != "" {
				keys[id] = kind + "\x00" + value
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	seen := make(map[string]bool)
	for i := range items {
		items[i].verifiedSearchCredit = keys[items[i].ID] != "" && s.encryptedDBs[items[i].LibraryID] == nil
	}
	return slices.DeleteFunc(items, func(item SourceItem) bool {
		if s.encryptedDBs[item.LibraryID] != nil {
			return false
		}
		key, ok := keys[item.ID]
		if !ok {
			return false
		}
		duplicate := seen[key]
		seen[key] = true
		return duplicate
	}), nil
}

// creditEntityIDs returns same-plane aliases from libraries visible to this
// read. The caller has already validated the starting entity.
func (s *Store) creditEntityIDs(ctx context.Context, entity Entity, visible []LibraryID) ([]EntityID, error) {
	ids := []EntityID{entity.ID}
	if len(visible) < 2 || s.encryptedDBs[entity.LibraryID] != nil {
		return ids, nil
	}
	in, libArgs := libraryIDPlaceholders(visible)
	// #nosec G202 -- in is a list of generated placeholders.
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT e.id
		FROM entity_field_text own
		JOIN entity_field_text other
			ON other.kind = own.kind AND other.field = own.field AND other.value = own.value
		JOIN entity e ON e.id = other.entity_id
		WHERE own.entity_id = ? AND own.field = ? AND own.value <> ''
			AND e.id <> own.entity_id AND e.trashed_at_ms IS NULL
			AND e.library_id IN (`+in+`)`, append([]any{entity.ID, CreditIdentityField}, libArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id EntityID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
