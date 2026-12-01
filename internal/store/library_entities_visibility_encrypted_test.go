package store

import (
	"context"
	"reflect"
	"testing"
)

// TestLibraryEntitiesOmitsHiddenOnlyEntitiesInEncryptedLibrary pins CORE-3832
// on an unsealed Encrypted Library: the plane's certification clause, not the
// catalog's, decides which Entities a restricted Profile is sent.
func TestLibraryEntitiesOmitsHiddenOnlyEntitiesInEncryptedLibrary(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const libraryID = LibraryID("library-local")
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET plugin_id = 'photos' WHERE id = ?`, libraryID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	for _, cert := range []string{"low", "high"} {
		in := encryptedImport(libraryID, "sha256:places-encrypted-"+cert, "/encrypted/places-"+cert+".jpg")
		media, _, err := st.ImportMediaFile(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := st.encryptedDBs[libraryID].writer.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := insertMediaFields(ctx, tx, media.ID, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: cert}}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		id := EntityID("place-" + cert)
		upsertRelatedEntity(t, st, id, libraryID, "location", "Place "+cert)
		relateEntities(t, st, EntityRelation{FromEntityID: id, Name: "located-in", ToMediaID: media.ID})
	}
	upsertRelatedEntity(t, st, "place-empty", libraryID, "location", "Place empty")
	query := LibraryEntitiesQuery{
		LibraryID: libraryID, Kinds: []string{"location"}, Kind: "location",
		ReachKinds: map[string][]string{"location": nil},
	}
	for _, tc := range []struct {
		name   string
		filter LibraryFilter
		want   []MediaID
	}{
		{"unrestricted", LibraryFilter{AllLibraries: true}, []MediaID{"place-empty", "place-high", "place-low"}},
		{"restricted", LibraryFilter{AllLibraries: true, Certification: []CertificationConstraint{{PluginID: "photos", Allowed: []string{"low"}}}}, []MediaID{"place-empty", "place-low"}},
	} {
		got, err := st.LibraryEntities(ctx, tc.filter, query)
		if err != nil {
			t.Fatal(err)
		}
		if ids := libraryEntityIDs(got.Items); !reflect.DeepEqual(ids, tc.want) {
			t.Fatalf("%s: items = %v, want %v", tc.name, ids, tc.want)
		}
		if got.Total != len(tc.want) || got.Totals["location"] != len(tc.want) {
			t.Fatalf("%s: total = %d, totals = %v, want %d", tc.name, got.Total, got.Totals, len(tc.want))
		}
	}
}
