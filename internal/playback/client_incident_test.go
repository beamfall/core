package playback

import (
	"testing"
	"time"
)

func TestClaimClientFailureRequiresRecentDecisionAndCoalesces(t *testing.T) {
	var observations observations
	now := time.Unix(100, 0)
	key := observationKey{session: "test-session", media: "test-media"}
	if _, ok := observations.claimClientFailure(key, now); ok {
		t.Fatal("claimed an unknown decision")
	}
	observations.record(key, PlayObservation{Method: PlayMethodRemux}, now)
	other := observationKey{session: "other-session", media: key.media}
	if _, ok := observations.claimClientFailure(other, now); ok {
		t.Fatal("claimed another session's decision")
	}
	if method, ok := observations.claimClientFailure(key, now); !ok || method != PlayMethodRemux {
		t.Fatalf("got %q, %v for current decision", method, ok)
	}
	if _, ok := observations.claimClientFailure(key, now); ok {
		t.Fatal("claimed the same decision twice")
	}
	observations.record(key, PlayObservation{Method: PlayMethodTranscode}, now)
	if _, ok := observations.claimClientFailure(key, now.Add(clientIncidentMaxAge+time.Second)); ok {
		t.Fatal("claimed an expired decision")
	}
	if method, ok := observations.claimClientFailure(key, now); !ok || method != PlayMethodTranscode {
		t.Fatalf("got %q, %v for replacement decision", method, ok)
	}
}
