package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestEncryptedTrashIsRefusedNotReportedAsSuccess pins CORE-0748's slice:
// Media and Entity trash write the shared catalog only, so an item on an
// encrypted Library's plane is refused as not found instead of a zero-row
// write reported as success, and the item stays live.
func TestEncryptedTrashIsRefusedNotReportedAsSuccess(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "encrypted-trash-target")
	defer st.Close()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}

	entity := Entity{ID: "encrypted-trash-entity", LibraryID: media.LibraryID, Kind: "widget", Title: "Artist"}
	if err := st.UpsertEntity(ctx, entity); err != nil {
		t.Fatalf("UpsertEntity: %v", err)
	}
	if err := st.TrashEntity(ctx, entity.ID, filter, time.Now()); !errors.Is(err, errVisibleEntityNotFound) {
		t.Fatalf("TrashEntity on the encrypted plane = %v, want entity not found", err)
	}
	st.mu.RLock()
	_, err := st.visibleEntitySQL(ctx, entity.ID, filter)
	st.mu.RUnlock()
	if err != nil {
		t.Fatalf("encrypted Entity after refused trash: %v, want it still live", err)
	}

	if err := st.TrashMedia(ctx, media.ID, filter); err == nil {
		t.Fatal("TrashMedia on the encrypted plane succeeded")
	}
	if _, err := st.Media(ctx, media.ID, filter); err != nil {
		t.Fatalf("encrypted Media after refused trash: %v, want it still live", err)
	}
}
