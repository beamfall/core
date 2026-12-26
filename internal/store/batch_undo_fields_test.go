package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fieldOwners lists who owns each field of a Media, and the columns that mirror
// a lock.
func fieldOwners(t *testing.T, st *Store, id MediaID) string {
	t.Helper()
	var owners string
	writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(), `
		SELECT (SELECT COALESCE(group_concat(field || '=' || source || '/' || parser_owned, ' '), '') FROM
		    (SELECT * FROM media_field_provenance WHERE media_id = m.id ORDER BY field))
		  || ' identified=' || title_identified || summary_identified || year_identified
		FROM media m WHERE id = ?`, id).Scan(&owners))
	return owners
}

// Undo gives a field back to who owned it before the batch, so a parse or a scan
// can write it again, but not one a person locked or changed since.
func TestUndoRestoresWhoOwnsAField(t *testing.T) {
	parse := func(lock bool) func(*testing.T, *Store, MediaID) string {
		return func(t *testing.T, st *Store, _ MediaID) string {
			got, err := st.ParseFilenamesApply(t.Context(), undoScopeLibrary, nil, "{mood} {title}", lock, nil, everyLibrary, time.Now())
			writeScopeOK(t, err)
			return got.BatchID
		}
	}
	batches := map[string]struct {
		apply func(*testing.T, *Store, MediaID) string
		core  bool
		locks bool
	}{
		"parse":          {parse(false), true, false},
		"parse and lock": {parse(true), true, true},
		"read back": {func(t *testing.T, st *Store, _ MediaID) string {
			spec := readBackSpec()
			mappings := &spec.TagWriteback.FieldMappings
			*mappings = append(*mappings, tagWriteSpec("id3v2", "TIT2").TagWriteback.FieldMappings...)
			req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanReadTags}
			batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
			writeScopeOK(t, err)
			return batch.ID
		}, true, false},
		"bulk edit": {func(t *testing.T, st *Store, id MediaID) string {
			batch, err := st.BulkEditApply(t.Context(), []MediaID{id}, []MediaField{{Name: "mood", Type: EntityFieldText, Text: "calm"}}, everyLibrary, time.Now())
			writeScopeOK(t, err)
			return batch.ID
		}, false, true},
	}
	for name, batch := range batches {
		setup := func(t *testing.T) (*Store, MediaID, func(string, bool)) {
			st, root := namingLibrary(t)
			path := filepath.Join(root, "calm disk.mp3")
			id := importFileOnDisk(t, st, undoScopeLibrary, path, "Old", "")
			writeTagsFile(t, path, map[string]string{"TIT2": "disk", "TCOM": "calm"})
			writeScopeOK(t, st.SetMediaFields(t.Context(), id, []MediaField{{Name: "mood", Type: EntityFieldText, Text: "quiet"}}))
			execWriteScopeSQL(t, st, `INSERT OR REPLACE INTO media_field_provenance(media_id, field, source, parser_owned) VALUES (?, 'mood', ?, ?)`,
				id, MutationSourceScan, parserOwnedProbe)
			return st, id, func(field string, locked bool) {
				t.Helper()
				_, err := st.SetMediaFieldLock(t.Context(), id, field, locked, everyLibrary)
				writeScopeOK(t, err)
			}
		}
		t.Run(name, func(t *testing.T) {
			st, id, _ := setup(t)
			owners := fieldOwners(t, st, id)
			applied := batch.apply(t, st, id)
			if mood := fieldsOf(t, st, id)["mood"].Text; mood != "calm" {
				t.Fatalf("mood after the batch = %q", mood)
			}
			after := fieldOwners(t, st, id)
			if locked := strings.Contains(after, "mood=manual/0"); locked != batch.locks || after == owners {
				t.Fatalf("owners after the batch = %q", after)
			}
			if batch.core && batch.locks && !strings.HasSuffix(after, "identified=100") {
				t.Errorf("a locked title is not kept from a scan: %q", after)
			}
			if left := undoPlan(t, st, BulkOpBatch{ID: applied}); len(left) != 0 {
				t.Errorf("reported %v", left)
			}
			if got := fieldOwners(t, st, id); got != owners {
				t.Errorf("owners after the undo = %q, want %q", got, owners)
			}
			if mood, title := fieldsOf(t, st, id)["mood"].Text, coreOf(t, st, id)[0]; mood != "quiet" || title != "Old" {
				t.Errorf("after the undo: mood %q, title %q", mood, title)
			}
		})
		fields := []string{"mood"}
		if batch.core {
			fields = append(fields, "title")
		}
		for _, field := range fields {
			value := func(st *Store, id MediaID) any {
				if field == "title" {
					return coreOf(t, st, id)[0]
				}
				return fieldsOf(t, st, id)[field].Text
			}
			for change, since := range map[string]func(*testing.T, *Store, MediaID, func(string, bool)){
				"locked": func(_ *testing.T, _ *Store, _ MediaID, lock func(string, bool)) { lock(field, true) },
				"unlocked and locked": func(_ *testing.T, _ *Store, _ MediaID, lock func(string, bool)) {
					lock(field, false)
					lock(field, true)
				},
				"edited": func(t *testing.T, st *Store, id MediaID, _ func(string, bool)) {
					title := "Mine"
					if field == "title" {
						writeScopeOK(t, st.UpdateMediaMetadata(t.Context(), id, MediaMetadata{Title: &title, Source: MutationSourceManual}))
						return
					}
					_, err := st.BulkEditApply(t.Context(), []MediaID{id}, []MediaField{{Name: field, Type: EntityFieldText, Text: title}}, everyLibrary, time.Now())
					writeScopeOK(t, err)
				},
			} {
				t.Run(name+"/"+field+" "+change+" since", func(t *testing.T) {
					st, id, lock := setup(t)
					applied := batch.apply(t, st, id)
					since(t, st, id, lock)
					want := value(st, id)
					left := undoPlan(t, st, BulkOpBatch{ID: applied})
					locks, err := st.MediaFieldLocks(t.Context(), id, everyLibrary)
					writeScopeOK(t, err)
					if !slices.Contains(locks, MediaFieldLock{Field: field, Locked: true}) {
						t.Errorf("the undo removed the lock: %+v", locks)
					}
					if got := value(st, id); got != want {
						t.Errorf("%s after the undo = %q, want %q", field, got, want)
					}
					if left[string(id)] == "" && len(left) != 1 {
						t.Errorf("the undo reported %v", left)
					}
				})
			}
			t.Run(name+"/"+field+" unlocked since", func(t *testing.T) {
				st, id, lock := setup(t)
				applied := batch.apply(t, st, id)
				lock(field, false)
				undoPlan(t, st, BulkOpBatch{ID: applied})
				if owners := fieldOwners(t, st, id); strings.Contains(owners, field+"=manual") {
					t.Errorf("owners after the undo = %q", owners)
				}
			})
		}
	}

	// An older journal has values alone.
	t.Run("older journal", func(t *testing.T) {
		st, root := namingLibrary(t)
		id := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "disk.mp4"), "Old", "")
		applied := batches["bulk edit"].apply(t, st, id)
		execWriteScopeSQL(t, st, `UPDATE op_batch_item SET prior_state = json_remove(prior_state, '$.marks') WHERE batch_id = ?`, applied)
		undoPlan(t, st, BulkOpBatch{ID: applied})
		if _, exists := fieldsOf(t, st, id)["mood"]; exists {
			t.Error("the undo kept the value")
		}
	})
}
