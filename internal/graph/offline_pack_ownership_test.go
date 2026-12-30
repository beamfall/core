package graph

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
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
	return keyedCreateAs(t, handler, authorizeViewer, clientKey, generation)
}

func keyedCreateAs(t *testing.T, handler *Handler, authorize func(*http.Request), clientKey, generation string) (ownedPackView, []graphError) {
	t.Helper()
	body := fmt.Sprintf(`{"query":"mutation C($targetKind: String!, $targetRef: String!, $quality: String, $clientKey: String, $expectedPackGeneration: String){ createOfflinePack(targetKind: $targetKind, targetRef: $targetRef, quality: $quality, clientKey: $clientKey, expectedPackGeneration: $expectedPackGeneration){ id state deviceID clientKey updatedAt } }","variables":{"targetKind":"media","targetRef":"media-alpha","quality":"low","clientKey":%q,"expectedPackGeneration":%q}}`, clientKey, generation)
	data, errs := post(t, handler, body, authorize)
	var view ownedPackView
	if len(errs) == 0 {
		mustUnmarshal(t, data["createOfflinePack"], &view)
	}
	return view, errs
}

func listOwnedPacks(t *testing.T, handler *Handler) []ownedPackView {
	t.Helper()
	return listOwnedPacksAs(t, handler, authorizeViewer)
}

func listOwnedPacksAs(t *testing.T, handler *Handler, authorize func(*http.Request)) []ownedPackView {
	t.Helper()
	data, errs := post(t, handler, `{"query":"query { offlinePacks { id state deviceID clientKey updatedAt } }"}`, authorize)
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
	return revokeOwnedPackAs(t, handler, authorizeViewer, id)
}

func revokeOwnedPackAs(t *testing.T, handler *Handler, authorize func(*http.Request), id string) (ownedPackView, []graphError) {
	t.Helper()
	data, errs := post(t, handler, `{"query":"mutation R($id:String!){ revokeOfflinePack(id:$id){ id state deviceID clientKey updatedAt } }","variables":{"id":"`+id+`"}}`, authorize)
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// mustNotLeak fails when a response another caller got names the owner's pack
// ID or clientKey anywhere, in data or in an error.
func mustNotLeak(t *testing.T, label string, data map[string]json.RawMessage, errs []graphError, secrets ...string) {
	t.Helper()
	raw, err := json.Marshal(struct {
		Data   map[string]json.RawMessage
		Errors []graphError
	}{data, errs})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("%s answer %s names %q", label, raw, secret)
		}
	}
}

// Another Profile, even on the Device that built the pack, can neither list,
// retry, revoke, sync nor fetch the owner's build or pack, never sees its
// clientKey, and its own create with the same clientKey never joins the
// owner's build (C9: no pack operation crosses owners).
func TestOfflinePackOfAnotherProfileIsNotReadRenewedOrRevoked(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	const ownerKey = "key-owner-secret"
	building, errs := keyedCreate(t, handler, ownerKey, offlineOwnerFor(t, handler, authorizeViewer).PackGeneration)
	if len(errs) != 0 {
		t.Fatalf("owner keyed create errors = %#v", errs)
	}
	list := `{"query":"query { offlinePacks { id state deviceID clientKey manifestToken keyToken } }"}`
	data, errs := post(t, handler, list, authorizeManagedSession)
	if len(errs) != 0 {
		t.Fatalf("other Profile offlinePacks errors = %#v", errs)
	}
	mustNotLeak(t, "other Profile list of a build", data, errs, building.ID, ownerKey)
	data, errs = post(t, handler, `{"query":"mutation R($id:String!){ retryOfflinePack(id:$id){ id state } }","variables":{"id":"`+building.ID+`"}}`, authorizeManagedSession)
	if len(errs) == 0 {
		t.Fatalf("other Profile retry of the owner's build = %s, want refused", data["retryOfflinePack"])
	}
	mustNotLeak(t, "other Profile retry", data, errs, ownerKey)
	_, errs = revokeOwnedPackAs(t, handler, authorizeManagedSession, building.ID)
	wantReason(t, "other Profile revoke of the owner's build", errs, ErrorCodeNotFound, ErrorReasonOfflinePackNotFound)
	mustNotLeak(t, "other Profile revoke of a build", nil, errs, ownerKey)

	theirs, errs := keyedCreateAs(t, handler, authorizeManagedSession, ownerKey, "")
	if len(errs) != 0 {
		t.Fatalf("other Profile keyed create errors = %#v", errs)
	}
	if theirs.ID == building.ID {
		t.Fatalf("other Profile create with the owner's clientKey joined the owner's build %q", building.ID)
	}
	if packs := listOwnedPacks(t, handler); len(packs) != 1 || packs[0] != building {
		t.Fatalf("owner offlinePacks = %+v, want only its untouched build %+v", packs, building)
	}

	runOfflinePackBuildJob(t, handler)
	runOfflinePackBuildJob(t, handler)
	sealed, err := st.OfflinePackByID(t.Context(), store.OfflinePackID(building.ID), "profile-default")
	if err != nil || sealed.State != store.OfflinePackReady {
		t.Fatalf("owner pack = %+v, %v; want ready", sealed, err)
	}
	data, errs = post(t, handler, list, authorizeManagedSession)
	if len(errs) != 0 {
		t.Fatalf("other Profile offlinePacks errors = %#v", errs)
	}
	mustNotLeak(t, "other Profile list of a pack", data, errs, building.ID)
	if packs := listOwnedPacksAs(t, handler, authorizeManagedSession); len(packs) != 1 || packs[0].ID != theirs.ID {
		t.Fatalf("other Profile offlinePacks = %+v, want only its own %q", packs, theirs.ID)
	}
	data, errs = post(t, handler, `{"query":"mutation S($id:String!){ syncOfflinePackProgress(id:$id, bytesReady: 1, bytesTotal: 2){ id clientKey } }","variables":{"id":"`+building.ID+`"}}`, authorizeManagedSession)
	if len(errs) == 0 {
		t.Fatalf("other Profile sync of the owner's pack = %s, want refused", data["syncOfflinePackProgress"])
	}
	mustNotLeak(t, "other Profile sync", data, errs, ownerKey)
	data, errs = post(t, handler, downloadGrantMutationBody(building.ID, "media-alpha"), authorizeManagedSession)
	if len(errs) == 0 {
		t.Fatalf("other Profile download grant for the owner's pack = %s, want refused", data["issueOfflinePackDownloadGrant"])
	}
	_, errs = revokeOwnedPackAs(t, handler, authorizeManagedSession, building.ID)
	wantReason(t, "other Profile revoke of the owner's pack", errs, ErrorCodeNotFound, ErrorReasonOfflinePackNotFound)
	mustNotLeak(t, "other Profile revoke of a pack", nil, errs, ownerKey)

	after, err := st.OfflinePackByID(t.Context(), sealed.ID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if after.State != store.OfflinePackReady || after.BytesReady != sealed.BytesReady || after.BytesTotal != sealed.BytesTotal ||
		after.GrantSequence != sealed.GrantSequence || !after.UpdatedAt.Equal(sealed.UpdatedAt) || after.ClientKey != ownerKey {
		t.Fatalf("owner pack after the other Profile's calls = %+v, want unchanged %+v", after, sealed)
	}
}

// Another Device of the same Profile sees the pack on the list with its
// deviceID (C9), but cannot renew it: no manifest or key token, no download
// grant, no retry of its failed build, and its read leaves the pack's grant
// sequence where it was.
func TestOfflinePackOfAnotherDeviceIsNotRenewed(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	failed := queueOfflinePackBuildForTest(t, handler)
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	runOfflinePackBuildJob(t, handler)
	if err := os.WriteFile(file.Path, original, 0o600); err != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
		t.Fatal(err)
	}
	_, errs := post(t, handler, `{"query":"mutation R($id:String!){ retryOfflinePack(id:$id){ id state } }","variables":{"id":"`+failed.ID+`"}}`, authorizeManager)
	if len(errs) != 1 || !strings.Contains(errs[0].Message, "device that requested it") {
		t.Fatalf("other Device retry errors = %#v, want refused for the requesting Device", errs)
	}
	if build, err := st.OfflinePackBuildByID(t.Context(), store.OfflinePackID(failed.ID), "profile-default"); err != nil || build.State != store.OfflinePackBuildFailed {
		t.Fatalf("failed build after the other Device's retry = %+v, %v; want still failed", build, err)
	}

	data, errs := post(t, handler, `{"query":"mutation { createOfflinePack { id state manifestToken } }","variables":{"targetKind":"media","targetRef":"media-alpha"}}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("createOfflinePack errors = %#v", errs)
	}
	var created struct {
		ID            string `json:"id"`
		State         string `json:"state"`
		ManifestToken string `json:"manifestToken"`
	}
	mustUnmarshal(t, data["createOfflinePack"], &created)
	if created.State != "ready" || created.ManifestToken == "" {
		t.Fatalf("created = %+v, want a ready pack with a token for its Device", created)
	}
	before, err := st.OfflinePackByID(t.Context(), store.OfflinePackID(created.ID), "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	data, errs = post(t, handler, `{"query":"query { offlinePacks { id deviceID manifestToken keyToken } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("other Device offlinePacks errors = %#v", errs)
	}
	var listed []struct {
		ID            string `json:"id"`
		DeviceID      string `json:"deviceID"`
		ManifestToken string `json:"manifestToken"`
		KeyToken      string `json:"keyToken"`
	}
	mustUnmarshal(t, data["offlinePacks"], &listed)
	found := false
	for _, pack := range listed {
		if pack.ID != created.ID {
			continue
		}
		found = true
		if pack.DeviceID != "device-tv" || pack.ManifestToken != "" || pack.KeyToken != "" {
			t.Fatalf("other Device list entry = %+v, want device-tv with no tokens", pack)
		}
	}
	if !found {
		t.Fatalf("other Device offlinePacks = %+v, want the Profile's pack %q listed", listed, created.ID)
	}
	data, errs = post(t, handler, downloadGrantMutationBody(created.ID, "media-alpha"), authorizeManager)
	if len(errs) == 0 {
		t.Fatalf("other Device download grant = %s, want refused", data["issueOfflinePackDownloadGrant"])
	}
	after, err := st.OfflinePackByID(t.Context(), before.ID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if after.GrantSequence != before.GrantSequence || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("pack after the other Device's read: seq %d updated %v, want seq %d updated %v", after.GrantSequence, after.UpdatedAt, before.GrantSequence, before.UpdatedAt)
	}
}

// offlinePackList answers the offlinePacks entries with the pack generation of
// the same snapshot (C9, W3): the generation is present on an empty list, it
// is the one offlineOwner answers, and after a deletion the list is empty
// under the new generation, which a create then accepts.
func TestOfflinePackListCarriesPackGeneration(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	type listView struct {
		PackGeneration string          `json:"packGeneration"`
		Items          []ownedPackView `json:"items"`
	}
	list := func() listView {
		t.Helper()
		data, errs := post(t, handler, `{"query":"query { offlinePackList { packGeneration items { id state deviceID clientKey updatedAt } } }"}`, authorizeViewer)
		if len(errs) != 0 {
			t.Fatalf("offlinePackList errors = %#v", errs)
		}
		var view listView
		mustUnmarshal(t, data["offlinePackList"], &view)
		return view
	}
	empty := list()
	owner := offlineOwnerFor(t, handler, authorizeViewer).PackGeneration
	if empty.PackGeneration == "" || empty.PackGeneration != owner || len(empty.Items) != 0 {
		t.Fatalf("empty offlinePackList = %+v, want no items under offlineOwner's generation %q", empty, owner)
	}
	created, errs := keyedCreate(t, handler, "key-list", empty.PackGeneration)
	if len(errs) != 0 {
		t.Fatalf("keyed create errors = %#v", errs)
	}
	withBuild := list()
	if withBuild.PackGeneration != owner || len(withBuild.Items) != 1 || withBuild.Items[0] != created {
		t.Fatalf("offlinePackList after create = %+v, want only %+v under %q", withBuild, created, owner)
	}
	if bare := listOwnedPacks(t, handler); len(bare) != 1 || bare[0] != created {
		t.Fatalf("offlinePacks = %+v, want the same entries as offlinePackList", bare)
	}
	runOfflinePackBuildJob(t, handler)
	if sealed := list(); len(sealed.Items) != 1 || sealed.Items[0].ID != created.ID || sealed.Items[0].State != "ready" {
		t.Fatalf("offlinePackList after the build = %+v, want the sealed pack once", sealed)
	}
	deleteAllMyData(t, st)
	after := list()
	if after.PackGeneration == "" || after.PackGeneration == owner || len(after.Items) != 0 {
		t.Fatalf("offlinePackList after the deletion = %+v, want no items under a new generation", after)
	}
	if _, errs := keyedCreate(t, handler, "key-after", after.PackGeneration); len(errs) != 0 {
		t.Fatalf("create under the listed generation errors = %#v", errs)
	}
}
