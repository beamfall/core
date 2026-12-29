package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// TestIdentifyRequestsQueueReplaceAndDelete (CORE-1205): a request recorded
// again replaces the older row with a newer seq, the identify job lists a
// Library's requests oldest first, and deleting the older seq leaves a newer
// re-queue for the next pass.
func TestIdentifyRequestsQueueReplaceAndDelete(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	var ids []MediaID
	for _, name := range []string{"identify-a", "identify-b"} {
		media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: "library-local", Path: "/fixtures/" + name + ".mkv", Title: name, Container: "mkv", Codec: "h264",
			ContentFingerprint: "sha256:" + name,
		})
		if err != nil {
			t.Fatalf("ImportMediaFile: %v", err)
		}
		ids = append(ids, media.ID)
	}
	queue := func(id MediaID, title string) {
		t.Helper()
		parsed, _ := json.Marshal(map[string]string{"Title": title})
		if err := st.QueueIdentifyRequest(ctx, IdentifyRequest{MediaID: id, PluginID: "filmtv", Fingerprint: "sha256:x", Parsed: parsed}, now); err != nil {
			t.Fatalf("QueueIdentifyRequest: %v", err)
		}
	}
	queue(ids[0], "first")
	queue(ids[1], "second")
	got, err := st.IdentifyRequests(ctx, "library-local", 10)
	if err != nil || len(got) != 2 || got[0].MediaID != ids[0] || got[1].MediaID != ids[1] {
		t.Fatalf("IdentifyRequests = %+v, %v", got, err)
	}
	stale := got[0]
	queue(ids[0], "first again")
	if n, err := st.CountIdentifyRequests(ctx, "library-local"); err != nil || n != 2 {
		t.Fatalf("CountIdentifyRequests after re-queue = %d, %v; want 2", n, err)
	}
	if err := st.DeleteIdentifyRequest(ctx, stale.MediaID, stale.Seq); err != nil {
		t.Fatal(err)
	}
	got, err = st.IdentifyRequests(ctx, "library-local", 10)
	if err != nil || len(got) != 2 || got[0].MediaID != ids[1] || got[1].MediaID != ids[0] || string(got[1].Parsed) != `{"Title":"first again"}` {
		t.Fatalf("IdentifyRequests after stale delete = %+v, %v", got, err)
	}
	for _, req := range got {
		if err := st.DeleteIdentifyRequest(ctx, req.MediaID, req.Seq); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.CountIdentifyRequests(ctx, "library-local"); err != nil || n != 0 {
		t.Fatalf("CountIdentifyRequests after delete = %d, %v; want 0", n, err)
	}
	if err := st.QueueIdentifyRequest(ctx, IdentifyRequest{MediaID: ids[0], PluginID: "filmtv", Parsed: json.RawMessage("not json")}, now); err == nil {
		t.Fatal("QueueIdentifyRequest accepted a parse that is not JSON")
	}
}

// TestIdentifyRequestRefusedForEncryptedLibrary (CORE-1205): an Encrypted
// Library's Media never gets a row in the shared catalog; the caller
// identifies it inline instead.
func TestIdentifyRequestRefusedForEncryptedLibrary(t *testing.T) {
	st, media := seededEncryptedMedia(t, "encrypted-identify")
	err := st.QueueIdentifyRequest(context.Background(), IdentifyRequest{MediaID: media.ID, PluginID: "filmtv", Parsed: json.RawMessage("{}")}, time.Now())
	if !errors.Is(err, ErrIdentifyRequestEncrypted) {
		t.Fatalf("QueueIdentifyRequest(encrypted) = %v, want ErrIdentifyRequestEncrypted", err)
	}
}
