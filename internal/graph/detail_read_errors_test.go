package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestDetailReadsClassifyNotFoundVsStoreFailure pins CORE-0702 / CORE-4215:
// missing and hidden (unrevealed restricted-library) ids answer NOT_FOUND,
// while a real store failure answers INTERNAL rather than pretending the item
// is gone.
func TestDetailReadsClassifyNotFoundVsStoreFailure(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	if err := st.UpsertEntity(ctx, store.Entity{
		ID:        "entity-hidden",
		LibraryID: "library-archive",
		Kind:      "artist",
		Title:     "Hidden Artist",
	}); err != nil {
		t.Fatalf("UpsertEntity: %v", err)
	}
	h := newTestHandlerWithStore(st)
	unrevealed := auth.Scope{
		DeviceID:   "device-manager",
		DeviceRole: store.DeviceRoleManager,
		SessionID:  "session-default",
		ProfileID:  "profile-default",
		LibraryIDs: []store.LibraryID{"library-local", "library-archive"},
		Revealed:   false,
	}

	type detailCase struct {
		name      string
		missing   request
		hidden    request
		onFailure request
	}
	cases := []detailCase{
		{
			name:      "media",
			missing:   request{Query: `query($id: ID!) { media(id: $id) { id } }`, Variables: map[string]any{"id": "media-missing"}},
			hidden:    request{Query: `query($id: ID!) { media(id: $id) { id } }`, Variables: map[string]any{"id": "media-archive"}},
			onFailure: request{Query: `query($id: ID!) { media(id: $id) { id } }`, Variables: map[string]any{"id": "media-alpha"}},
		},
		{
			name:      "entity",
			missing:   request{Query: `query($id: ID!) { entity(id: $id) { id } }`, Variables: map[string]any{"id": "entity-missing"}},
			hidden:    request{Query: `query($id: ID!) { entity(id: $id) { id } }`, Variables: map[string]any{"id": "entity-hidden"}},
			onFailure: request{Query: `query($id: ID!) { entity(id: $id) { id } }`, Variables: map[string]any{"id": "entity-hidden"}},
		},
		{
			name:      "mediaFields",
			missing:   request{Query: `query($mediaID: ID!) { mediaFields(mediaID: $mediaID) { name } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { mediaFields(mediaID: $mediaID) { name } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { mediaFields(mediaID: $mediaID) { name } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "mediaForEntity",
			missing:   request{Query: `query($entityID: ID!) { mediaForEntity(entityID: $entityID) { id } }`, Variables: map[string]any{"entityID": "entity-missing"}},
			hidden:    request{Query: `query($entityID: ID!) { mediaForEntity(entityID: $entityID) { id } }`, Variables: map[string]any{"entityID": "entity-hidden"}},
			onFailure: request{Query: `query($entityID: ID!) { mediaForEntity(entityID: $entityID) { id } }`, Variables: map[string]any{"entityID": "entity-hidden"}},
		},
		{
			name:      "mediaFiles",
			missing:   request{Query: `query($mediaID: ID!) { mediaFiles(mediaID: $mediaID) { path } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { mediaFiles(mediaID: $mediaID) { path } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { mediaFiles(mediaID: $mediaID) { path } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "mediaTracks",
			missing:   request{Query: `query($mediaID: ID!) { mediaTracks(mediaID: $mediaID) { versions { label } } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { mediaTracks(mediaID: $mediaID) { versions { label } } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { mediaTracks(mediaID: $mediaID) { versions { label } } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "entityRelations",
			missing:   request{Query: `query($entityID: ID!) { entityRelations(entityID: $entityID) { relation } }`, Variables: map[string]any{"entityID": "entity-missing"}},
			hidden:    request{Query: `query($entityID: ID!) { entityRelations(entityID: $entityID) { relation } }`, Variables: map[string]any{"entityID": "entity-hidden"}},
			onFailure: request{Query: `query($entityID: ID!) { entityRelations(entityID: $entityID) { relation } }`, Variables: map[string]any{"entityID": "entity-hidden"}},
		},
		{
			name:      "mediaRelations",
			missing:   request{Query: `query($mediaID: ID!, $relation: String!) { mediaRelations(mediaID: $mediaID, relation: $relation) { relation } }`, Variables: map[string]any{"mediaID": "media-missing", "relation": string(store.MediaRelationExtraOf)}},
			hidden:    request{Query: `query($mediaID: ID!, $relation: String!) { mediaRelations(mediaID: $mediaID, relation: $relation) { relation } }`, Variables: map[string]any{"mediaID": "media-archive", "relation": string(store.MediaRelationExtraOf)}},
			onFailure: request{Query: `query($mediaID: ID!, $relation: String!) { mediaRelations(mediaID: $mediaID, relation: $relation) { relation } }`, Variables: map[string]any{"mediaID": "media-alpha", "relation": string(store.MediaRelationExtraOf)}},
		},
		{
			name:      "mediaMetadata",
			missing:   request{Query: `query($mediaID: ID!) { mediaMetadata(mediaID: $mediaID) { title } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { mediaMetadata(mediaID: $mediaID) { title } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { mediaMetadata(mediaID: $mediaID) { title } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "mediaLyrics",
			missing:   request{Query: `query($mediaID: ID!) { mediaLyrics(mediaID: $mediaID) { source } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { mediaLyrics(mediaID: $mediaID) { source } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { mediaLyrics(mediaID: $mediaID) { source } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "relatedMedia",
			missing:   request{Query: `query($mediaID: ID!) { relatedMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { relatedMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { relatedMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
		{
			name:      "similarMedia",
			missing:   request{Query: `query($mediaID: ID!) { similarMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-missing"}},
			hidden:    request{Query: `query($mediaID: ID!) { similarMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-archive"}},
			onFailure: request{Query: `query($mediaID: ID!) { similarMedia(mediaID: $mediaID) { id } }`, Variables: map[string]any{"mediaID": "media-alpha"}},
		},
	}

	assertCode := func(t *testing.T, label string, req request, want ErrorCode) {
		t.Helper()
		plan, err := prepareOperation(req)
		if err != nil {
			t.Fatalf("%s prepareOperation: %v", label, err)
		}
		resp := h.execute(ctx, unrevealed, req, plan)
		if len(resp.Errors) != 1 {
			t.Fatalf("%s errors = %+v, want 1 error with code %s", label, resp.Errors, want)
		}
		if got := resp.Errors[0].Extensions.Code; got != want {
			t.Fatalf("%s code = %s (message %q), want %s", label, got, resp.Errors[0].Message, want)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name+"/missing", func(t *testing.T) {
			assertCode(t, tc.name+" missing", tc.missing, ErrorCodeNotFound)
		})
		t.Run(tc.name+"/hidden", func(t *testing.T) {
			assertCode(t, tc.name+" hidden", tc.hidden, ErrorCodeNotFound)
		})
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.name+"/store_failure", func(t *testing.T) {
			assertCode(t, tc.name+" store failure", tc.onFailure, ErrorCodeInternal)
		})
	}
}
