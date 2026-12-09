package playback

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/store"
)

func copyFilePath(sessions *Sessions, key SessionKey) (string, error) {
	return sessions.FilePath(context.Background(), key, fakeSourcePath, 120, 1280, 720, true, audioCopyRungID+"/seg00000.m4s")
}

func copyKey(id string) SessionKey {
	return SessionKey{SessionID: store.SessionID(id), MediaID: "media-alpha"}
}

func TestProcessCapBoundsCopiedVideoSessions(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	sessions.SetCapacityLimits(2, 0)

	for _, id := range []string{"a", "b"} {
		if _, err := copyFilePath(sessions, copyKey(id)); err != nil {
			t.Fatalf("session %s: %v", id, err)
		}
	}
	if _, err := copyFilePath(sessions, copyKey("c")); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("third copied-video session error = %v, want ErrTranscodeCapacity", err)
	}
	if got := len(chargedKeys(sessions)); got != 2 {
		t.Fatalf("charged sessions = %d, want 2", got)
	}
}

func TestEgressBudgetCeilingBoundsCopiedVideoSessions(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	// Probe one session's reservation, then budget for exactly 1.5 of them at
	// the 80% ceiling: one fits, two do not.
	if _, err := copyFilePath(sessions, copyKey("probe")); err != nil {
		t.Fatal(err)
	}
	sessions.mu.Lock()
	var per int64
	for h := range sessions.charges {
		per = sessionEgress(h)
	}
	sessions.mu.Unlock()
	if per <= 0 {
		t.Fatalf("copied-video session reserved egress %d, want > 0", per)
	}
	sessions.SetCapacityLimits(0, per*3/2*100/egressCeilingPercent)

	if _, err := copyFilePath(sessions, copyKey("second")); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("second session error = %v, want ErrTranscodeCapacity (egress ceiling)", err)
	}
	if got := len(chargedKeys(sessions)); got != 1 {
		t.Fatalf("charged sessions = %d, want 1", got)
	}
}

func TestCapacityLimitsDoNotBlockDegradedAdmission(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 0)
	if _, err := copyFilePath(sessions, copyKey("first")); err != nil {
		t.Fatal(err)
	}
	if _, err := filePath720Degraded(sessions, copyKey("party"), "master.m3u8"); err != nil {
		t.Fatalf("degraded admission over the process cap: %v", err)
	}
}

func TestProcessCapPreemptsLowerPriorityForForegroundCopy(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 0)
	normal, fg := copyKey("normal"), copyKey("fg")
	if _, err := copyFilePath(sessions, normal); err != nil {
		t.Fatal(err)
	}
	if sessions.CanAdmitPriority(copyKey("peer"), PriorityNormal) {
		t.Fatal("CanAdmitPriority(normal) = true at the process cap against an active peer")
	}
	if !sessions.CanAdmitPriority(fg, PriorityForeground) {
		t.Fatal("CanAdmitPriority(foreground) = false against an active lower-rank stream")
	}
	if _, err := sessions.FilePathPriority(context.Background(), fg, fakeSourcePath, 120, 1280, 720, true, false, VideoSignal{}, PriorityForeground, audioCopyRungID+"/seg00000.m4s"); err != nil {
		t.Fatalf("foreground preempting start: %v", err)
	}
	if keys := chargedKeys(sessions); len(keys) != 1 || keys[0] != fg {
		t.Fatalf("charged keys = %v, want [%v]", keys, fg)
	}
}
