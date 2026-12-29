package graph

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestSetLibraryFollowExternalSymlinksMutationIsAdminGatedAuditedAndEchoesState(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	type reply struct {
		Data struct {
			SetLibraryFollowExternalSymlinks LibraryInfo   `json:"setLibraryFollowExternalSymlinks"`
			Libraries                        []LibraryInfo `json:"libraries"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	set := func(libraryID string, enabled bool) (out reply) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"query":     `mutation SetLibraryFollowExternalSymlinks($libraryID: String!, $enabled: Boolean!) { setLibraryFollowExternalSymlinks(libraryID: $libraryID, enabled: $enabled) { id followExternalSymlinks } }`,
			"variables": map[string]any{"libraryID": libraryID, "enabled": enabled},
		})
		postManagerGraphQL(t, handler, string(body), &out)
		return out
	}

	if denied := set("library-local", true); len(denied.Errors) == 0 || denied.Errors[0].Message != "admin session required" {
		t.Fatalf("non-admin errors = %#v", denied.Errors)
	}
	openManagerAdminSession(t, st)
	if on := set("library-local", true); len(on.Errors) != 0 || on.Data.SetLibraryFollowExternalSymlinks.ID != "library-local" || !on.Data.SetLibraryFollowExternalSymlinks.FollowExternalSymlinks {
		t.Fatalf("turning followExternalSymlinks on = %#v", on)
	}
	var listed reply
	postManagerGraphQL(t, handler, `{"query":"query { libraries { id followExternalSymlinks } }"}`, &listed)
	if len(listed.Errors) != 0 || len(listed.Data.Libraries) == 0 {
		t.Fatalf("libraries = %#v", listed)
	}
	for _, library := range listed.Data.Libraries {
		if want := library.ID == "library-local"; library.FollowExternalSymlinks != want {
			t.Fatalf("libraries %s followExternalSymlinks = %v, want %v", library.ID, library.FollowExternalSymlinks, want)
		}
	}
	entries, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Action != store.ActivityLibraryFollowExternalSymlinks || entries[0].TargetID != "library-local" {
		t.Fatalf("activity entries = %+v, want the audited change first", entries)
	}
	if unknown := set("library-missing", true); len(unknown.Errors) == 0 {
		t.Fatal("setLibraryFollowExternalSymlinks accepted an unknown Library")
	}
	if off := set("library-local", false); len(off.Errors) != 0 || off.Data.SetLibraryFollowExternalSymlinks.FollowExternalSymlinks {
		t.Fatalf("turning followExternalSymlinks off = %#v", off)
	}
}
