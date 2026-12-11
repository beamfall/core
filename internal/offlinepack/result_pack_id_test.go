package offlinepack

import (
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestResultPackIDBuildsUnderTheIDWithoutTracking covers the synchronous
// build's result ID (CORE-3117): the pack takes that ID, a repeated run of
// the same job returns the same pack, and no pending build row is recorded,
// so nothing lists, retries or cancels a synchronous build.
func TestResultPackIDBuildsUnderTheIDWithoutTracking(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	id, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := BuildJobPayloadFor(scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha", ResultPackID: id,
	})
	if err != nil {
		t.Fatal(err)
	}
	for run := range 2 {
		pack, err := svc.HandleBuildJob(t.Context(), payload)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if pack.ID != id {
			t.Fatalf("run %d built pack %q, want the result ID %q", run, pack.ID, id)
		}
	}
	packs, err := svc.Packs(t.Context(), scope.ProfileID)
	if err != nil || len(packs) != 1 {
		t.Fatalf("packs = %d (%v); want 1", len(packs), err)
	}
	if builds, err := svc.Builds(t.Context(), scope.ProfileID); err != nil || len(builds) != 0 {
		t.Fatalf("builds = %+v (%v); want none tracked", builds, err)
	}
}

// TestResultPackIDRejectsAMalformedID keeps a forged payload from choosing
// the pack directory name.
func TestResultPackIDRejectsAMalformedID(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	_, err := svc.BuildPack(t.Context(), scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha", ResultPackID: store.OfflinePackID("../escape"),
	})
	if err == nil {
		t.Fatal("BuildPack accepted a malformed result pack ID")
	}
}
