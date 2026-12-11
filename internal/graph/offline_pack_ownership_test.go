package graph

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// CORE-3620 (offline ownership C3): the owner's pack generation, clientKey
// and Device on the pack list, and typed revoke answers.

type ownedPackView struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	DeviceID  string `json:"deviceID"`
	ClientKey string `json:"clientKey"`
	UpdatedAt string `json:"updatedAt"`
}

func keyedCreate(t *testing.T, handler *Handler, clientKey, generation string) (ownedPackView, []graphError) {
	t.Helper()
	body := fmt.Sprintf(`{"query":"mutation C($targetKind: String!, $targetRef: String!, $quality: String, $clientKey: String, $expectedPackGeneration: String){ createOfflinePack(targetKind: $targetKind, targetRef: $targetRef, quality: $quality, clientKey: $clientKey, expectedPackGeneration: $expectedPackGeneration){ id state deviceID clientKey updatedAt } }","variables":{"targetKind":"media","targetRef":"media-alpha","quality":"low","clientKey":%q,"expectedPackGeneration":%q}}`, clientKey, generation)
	data, errs := post(t, handler, body, authorizeViewer)
	var view ownedPackView
	if len(errs) == 0 {
		mustUnmarshal(t, data["createOfflinePack"], &view)
	}
	return view, errs
}

func listOwnedPacks(t *testing.T, handler *Handler) []ownedPackView {
	t.Helper()
	data, errs := post(t, handler, `{"query":"query { offlinePacks { id state deviceID clientKey updatedAt } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("offlinePacks errors = %#v", errs)
	}
	var packs []ownedPackView
	if err := json.Unmarshal(data["offlinePacks"], &packs); err != nil {
		t.Fatalf("decode offlinePacks: %v", err)
	}
	return packs
}

func revokeOwnedPack(t *testing.T, handler *Handler, id string) (ownedPackView, []graphError) {
	t.Helper()
	data, errs := post(t, handler, `{"query":"mutation R($id:String!){ revokeOfflinePack(id:$id){ id state deviceID clientKey updatedAt } }","variables":{"id":"`+id+`"}}`, authorizeViewer)
	var view ownedPackView
	if len(errs) == 0 {
		mustUnmarshal(t, data["revokeOfflinePack"], &view)
	}
	return view, errs
}

// deleteAllMyData runs the "all" My Data deletion the way deleteMyEngagement
// does, without the PIN the graph asks for.
func deleteAllMyData(t *testing.T, st *store.Store) {
	t.Helper()
	_, err := st.DeleteMyEngagementAudited(t.Context(), "profile-default", store.MyDataDeleteAll, "", store.LibraryFilter{AllLibraries: true, Revealed: true}, store.ActivityEntry{
		OperationID: "op-3620-delete",
		OccurredAt:  time.Now().UTC(),
		Action:      store.ActivityMyDataDelete,
		ProfileID:   "profile-default",
		TargetType:  string(store.MyDataDeleteAll),
	}, nil)
	if err != nil {
		t.Fatalf("DeleteMyEngagementAudited: %v", err)
	}
}

// A keyed create is listed from the moment it commits, carries its Device and
// clientKey, the same clientKey on the same Device returns that build, and a
// different clientKey starts its own.
func TestKeyedOfflinePackCreateListsAndJoinsByClientKey(t *testing.T) {
	handler, _ := newOfflinePackHandler(t)
	generation := offlineOwnerFor(t, handler, authorizeViewer).PackGeneration
	if generation == "" {
		t.Fatal("offlineOwner answered no packGeneration")
	}
	first, errs := keyedCreate(t, handler, "key-one", generation)
	if len(errs) != 0 {
		t.Fatalf("keyed create errors = %#v", errs)
	}
	if first.State != "building" || first.DeviceID != "device-tv" || first.ClientKey != "key-one" {
		t.Fatalf("keyed create = %+v, want a building row for device-tv keyed key-one", first)
	}
	packs := listOwnedPacks(t, handler)
	if len(packs) != 1 || packs[0] != first {
		t.Fatalf("offlinePacks after create = %+v, want only %+v", packs, first)
	}
	again, errs := keyedCreate(t, handler, "key-one", generation)
	if len(errs) != 0 || again.ID != first.ID {
		t.Fatalf("repeat create = %+v, %#v, want the build %q", again, errs, first.ID)
	}
	other, errs := keyedCreate(t, handler, "key-two", generation)
	if len(errs) != 0 || other.ID == first.ID || other.ClientKey != "key-two" {
		t.Fatalf("create with another clientKey = %+v, %#v, want its own build", other, errs)
	}
	if packs := listOwnedPacks(t, handler); len(packs) != 2 {
		t.Fatalf("offlinePacks = %+v, want the two builds", packs)
	}
	runOfflinePackBuildJob(t, handler)
	runOfflinePackBuildJob(t, handler)
	for _, pack := range listOwnedPacks(t, handler) {
		if pack.State != "ready" || pack.DeviceID != "device-tv" || (pack.ClientKey != "key-one" && pack.ClientKey != "key-two") {
			t.Fatalf("sealed pack = %+v, want ready with its Device and clientKey", pack)
		}
	}
}

// A deletion replaces the owner's pack generation: a create naming the old
// one is refused with PACK_GENERATION_MISMATCH and builds nothing, and both
// offlineOwner and the deletion answer carry the new one.
func TestOfflinePackCreateUnderAnOldGenerationIsRefused(t *testing.T) {
	handler, st := newOfflinePackHandler(t)
	old := offlineOwnerFor(t, handler, authorizeViewer).PackGeneration
	deleteAllMyData(t, st)
	current := offlineOwnerFor(t, handler, authorizeViewer).PackGeneration
	if current == "" || current == old {
		t.Fatalf("packGeneration after the deletion = %q (old %q), want a new one", current, old)
	}
	_, errs := keyedCreate(t, handler, "key-old", old)
	wantReason(t, "create under the old generation", errs, ErrorCodeConflict, ErrorReasonPackGenerationMismatch)
	if packs := listOwnedPacks(t, handler); len(packs) != 0 {
		t.Fatalf("offlinePacks after a refused create = %+v, want none", packs)
	}
	if _, err := handler.jobRunner.RunOne(t.Context(), []store.JobClass{store.JobClassBackground}, time.Now().UTC()); err == nil {
		t.Fatal("a refused create queued a build job")
	}
	if _, errs := keyedCreate(t, handler, "key-new", current); len(errs) != 0 {
		t.Fatalf("create under the current generation errors = %#v", errs)
	}
}

// A build admitted before a deletion seals nothing after it, though its job
// still runs.
func TestOfflinePackBuildAdmittedBeforeADeletionSealsNothing(t *testing.T) {
	handler, st := newOfflinePackHandler(t)
	generation := offlineOwnerFor(t, handler, authorizeViewer).PackGeneration
	created, errs := keyedCreate(t, handler, "key-before", generation)
	if len(errs) != 0 {
		t.Fatalf("keyed create errors = %#v", errs)
	}
	legacy := queueOfflinePackBuildForTest(t, handler)
	deleteAllMyData(t, st)
	runOfflinePackBuildJob(t, handler)
	runOfflinePackBuildJob(t, handler)
	if packs := listOwnedPacks(t, handler); len(packs) != 0 {
		t.Fatalf("offlinePacks after the jobs = %+v, want none", packs)
	}
	for _, id := range []string{created.ID, legacy.ID} {
		if _, err := st.OfflinePackByID(t.Context(), store.OfflinePackID(id), "profile-default"); err == nil {
			t.Fatalf("pack %q sealed after the deletion", id)
		}
	}
}

// Revoking an unknown pack answers OFFLINE_PACK_NOT_FOUND, and a second revoke
// of a revoked pack changes nothing.
func TestRevokeOfflinePackTypedAnswers(t *testing.T) {
	handler, _ := newOfflinePackHandler(t)
	_, errs := revokeOwnedPack(t, handler, "offline-pack-unknown")
	wantReason(t, "revoke of an unknown pack", errs, ErrorCodeNotFound, ErrorReasonOfflinePackNotFound)
	created, errs := keyedCreate(t, handler, "key-revoke", offlineOwnerFor(t, handler, authorizeViewer).PackGeneration)
	if len(errs) != 0 {
		t.Fatalf("keyed create errors = %#v", errs)
	}
	runOfflinePackBuildJob(t, handler)
	first, errs := revokeOwnedPack(t, handler, created.ID)
	if len(errs) != 0 || first.State != "revoked" {
		t.Fatalf("first revoke = %+v, %#v, want revoked", first, errs)
	}
	time.Sleep(2 * time.Millisecond)
	second, errs := revokeOwnedPack(t, handler, created.ID)
	if len(errs) != 0 || second != first {
		t.Fatalf("second revoke = %+v, %#v, want the unchanged %+v", second, errs, first)
	}
}
