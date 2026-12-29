package graph

import (
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
)

// A client retry that resends its Fix Match requestID replays the committed
// Fix Match instead of applying it again; the same requestID for a different
// intent is a conflict, and a malformed one is refused (CORE-3511).
func TestFixMatchClientRequestIDReplaysOnce(t *testing.T) {
	t.Parallel()
	handler, st := newIdentifyTestHandler(t)
	service := identify.NewService(identifyTestEngine{}, handler.plugins, st)
	service.SetAutoStores(st, st)
	handler.SetIdentify(service)
	ctx := t.Context()
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/retry.mkv", Title: "Retry Title",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:retry",
	})
	if err != nil {
		t.Fatal(err)
	}
	const mutation = `mutation($mediaID: String!, $requestID: String, $clearLocks: [String!]) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", requestID: $requestID, clearLocks: $clearLocks) { title }
	}`
	vars := map[string]any{"mediaID": string(media.ID), "requestID": "retry-intent-0001"}
	for range 2 {
		var matched MediaInfo
		execGraph(t, handler, authorizeManager, mutation, vars, "fixMatch", &matched)
		if matched.Title != "Blue Harvest" {
			t.Fatalf("fix match title = %q, want Blue Harvest", matched.Title)
		}
	}
	revisions, err := st.MediaIdentificationRevisions(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	fixMatches := 0
	for _, rev := range revisions {
		if rev.Kind == store.IdentificationKindFixMatch {
			fixMatches++
			if rev.RequestID != "client-retry-intent-0001" {
				t.Fatalf("revision request ID = %q, want the client key", rev.RequestID)
			}
		}
	}
	if fixMatches != 1 {
		t.Fatalf("fix-match revisions = %d, want one for a replayed retry", fixMatches)
	}

	conflict := map[string]any{"mediaID": string(media.ID), "requestID": "retry-intent-0001", "clearLocks": []string{"title"}}
	resp := postGraphJSON(t, handler, authorizeManager, mutation, conflict)
	if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeConflict {
		t.Fatalf("reused requestID errors = %#v, want one CONFLICT", resp.Errors)
	}
	for _, bad := range []string{"short", "has space in it", "semi;colon-key"} {
		resp := postGraphJSON(t, handler, authorizeManager, mutation, map[string]any{"mediaID": string(media.ID), "requestID": bad})
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInvalid {
			t.Fatalf("requestID %q errors = %#v, want one INVALID", bad, resp.Errors)
		}
	}
}
