package store

import (
	"reflect"
	"testing"
	"time"
)

func TestHomePinnablesScopeAndOrder(t *testing.T) {
	ctx := t.Context()
	st, media := seededEncryptedMedia(t, "home-pins")
	defer func() { _ = st.Close() }()
	now := time.Now().UTC()
	plain, err := st.CreateLibrary(ctx, "Personal shelves", false, "example-shelves", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := st.CreateLibrary(ctx, "Out of scope", false, "example-shelves", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	ids := []LibraryID{media.LibraryID, plain.ID}
	want := map[LibraryID]LibraryPinnables{}
	for _, id := range []LibraryID{plain.ID, media.LibraryID, hidden.ID} {
		var expected LibraryPinnables
		for i, name := range []string{"Beta", "Alpha", "Trashed"} {
			at := now.Add(time.Duration(i) * time.Second)
			c, err := st.CreateCollection(ctx, Collection{LibraryID: id, Name: name}, at)
			if err != nil {
				t.Fatal(err)
			}
			sc, err := st.CreateSmartCollection(ctx, SmartCollection{LibraryID: id, Name: name, SourceExpr: `{"kind":"rules","rules":[{"field":"year","op":"gt","value":1990}]}`, SortExpr: `{"by":"title","dir":"desc"}`}, at)
			if err != nil {
				t.Fatal(err)
			}
			if i == 2 {
				if _, err := st.TrashCollection(ctx, c.ID, at); err != nil {
					t.Fatal(err)
				}
				if _, err := st.TrashSmartCollection(ctx, sc.ID, at); err != nil {
					t.Fatal(err)
				}
				continue
			}
			expected.Collections = append(expected.Collections, HomePin{string(c.ID), name})
			expected.SmartCollections = append([]HomePin{{string(sc.ID), name}}, expected.SmartCollections...)
			f, err := st.CreateSavedFilter(ctx, SavedFilter{LibraryID: id, ProfileID: "profile-default", Name: name}, at)
			if err != nil {
				t.Fatal(err)
			}
			expected.SavedFilters = append([]HomePin{{string(f.ID), name}}, expected.SavedFilters...)
		}
		if id != hidden.ID {
			want[id] = expected
		}
	}
	if _, err := st.CreateCollection(ctx, Collection{LibraryID: plain.ID, Name: "Private", OwnerProfileID: "profile-default"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSavedFilter(ctx, SavedFilter{LibraryID: plain.ID, Name: "Other profile", ProfileID: "profile-managed"}, now); err != nil {
		t.Fatal(err)
	}
	got := map[LibraryID]LibraryPinnables{}
	if err := st.readHomePinnables(ctx, "profile-default", ids, got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pins = %+v want %+v", got, want)
	}
	if len(st.HomePinnables(ctx, "", ids)[plain.ID].SavedFilters) != 0 {
		t.Fatal("anonymous filters")
	}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	delete(want, media.LibraryID)
	if got := st.HomePinnables(ctx, "profile-default", ids); !reflect.DeepEqual(got, want) {
		t.Fatalf("sealed pins = %+v want %+v", got, want)
	}
}
