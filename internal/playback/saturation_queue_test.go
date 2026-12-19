package playback

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
)

func newSaturationTestClock(start time.Time) (*time.Time, func() time.Time) {
	now := start
	return &now, func() time.Time { return now }
}

func TestSaturationQueueIdempotentOrderingAndPromotion(t *testing.T) {
	now, clock := newSaturationTestClock(time.Unix(1_700_000_000, 0).UTC())
	service, _, scopeA := newPolicyTestService(t, "session-default")
	scopeB := scopeA
	scopeB.SessionID = "session-waiter-b"
	scopeB.DeviceID = "device-b"
	scopeC := scopeA
	scopeC.SessionID = "session-waiter-c"
	scopeC.DeviceID = "device-c"

	gov := governor.New()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetGovernor(gov)
	sessions.SetTranscodeCap(1)
	sessions.SetSaturationQueueConfig(SaturationQueueConfig{
		Enabled:        true,
		WaitBound:      60 * time.Second,
		ClaimTTL:       15 * time.Second,
		TombstoneTTL:   60 * time.Second,
		RetryAfter:     10 * time.Second,
		PollAfter:      2 * time.Second,
		PerSlotWaitEst: 15 * time.Second,
	})
	service.SetSessions(sessions)

	// Fill the single transcode slot.
	holder := SessionKey{SessionID: "session-holder", MediaID: "media-alpha"}
	startTranscode(t, sessions, holder)
	if got := gov.ActiveTranscodes(); got != 1 {
		t.Fatalf("governor ActiveTranscodes = %d, want 1", got)
	}

	// Waiter A (normal) enqueues first.
	respA1, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil {
		t.Fatalf("Info(A1): %v", err)
	}
	if respA1.Decision != DecisionQueued || respA1.Reason != ReasonTranscodeCapacityReached || respA1.Queue == nil {
		t.Fatalf("respA1 = %+v, want queued/transcode-capacity-reached with Queue", respA1)
	}
	if len(respA1.Streams) != 0 {
		t.Fatalf("queued response must carry no streams, got %d", len(respA1.Streams))
	}
	if respA1.Queue.State != QueueStateWaiting || respA1.Queue.Position != 1 {
		t.Fatalf("A1 queue = %+v, want waiting pos 1", respA1.Queue)
	}

	// Advance 5s and poll A again: idempotent (same queueID, same expiresAt).
	*now = now.Add(5 * time.Second)
	respA2, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil {
		t.Fatalf("Info(A2): %v", err)
	}
	if respA2.Queue.QueueID != respA1.Queue.QueueID {
		t.Fatalf("idempotent poll changed queueID: %q vs %q", respA2.Queue.QueueID, respA1.Queue.QueueID)
	}
	if !respA2.Queue.ExpiresAt.Equal(respA1.Queue.ExpiresAt) {
		t.Fatalf("idempotent poll reset expiresAt: %v vs %v", respA2.Queue.ExpiresAt, respA1.Queue.ExpiresAt)
	}

	// Waiter B (normal) enqueues later -> position 2.
	*now = now.Add(2 * time.Second)
	respB, err := service.Info(context.Background(), scopeB, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil {
		t.Fatalf("Info(B): %v", err)
	}
	if respB.Queue == nil || respB.Queue.Position != 2 {
		t.Fatalf("B queue = %+v, want pos 2", respB.Queue)
	}

	// Waiter C (higher priority via direct queue call so it doesn't preempt the
	// holder; tests priority ordering among waiters).
	*now = now.Add(1 * time.Second)
	resC := sessions.EnqueueOrPoll(QueueKey{SessionID: scopeC.SessionID, MediaID: "media-alpha", ProfileID: scopeC.ProfileID}, PriorityForeground, "")
	if resC.Queue == nil || resC.Queue.Position != 1 {
		t.Fatalf("higher-priority waiter C = %+v, want pos 1 ahead of normal waiters", resC.Queue)
	}

	// Release the live transcode: C (highest priority) is promoted to ready.
	sessions.TerminateSession(holder.SessionID)
	if got := gov.ActiveTranscodes(); got != 0 {
		t.Fatalf("governor ActiveTranscodes after release = %d, want 0 (ready reservation holds no governor lease)", got)
	}
	stats := sessions.QueueStats()
	if stats.LiveProcesses != 0 || stats.ReadyReservations != 1 || stats.Waiting != 2 {
		t.Fatalf("QueueStats = %+v, want live=0 ready=1 waiting=2", stats)
	}

	// Ready reservation consumes 1 admission unit, so an unrelated newcomer cannot steal it.
	if sessions.CanAdmit(SessionKey{SessionID: "session-thief", MediaID: "media-alpha"}) {
		t.Fatal("CanAdmit(thief) = true while ready reservation holds the only slot")
	}

	// Poll C: observes state=ready, position=0, non-empty claimToken.
	resCReady := sessions.EnqueueOrPoll(QueueKey{SessionID: scopeC.SessionID, MediaID: "media-alpha", ProfileID: scopeC.ProfileID}, PriorityForeground, "")
	if resCReady.Queue == nil || resCReady.Queue.State != QueueStateReady || resCReady.Queue.Position != 0 || resCReady.Queue.ClaimToken == "" {
		t.Fatalf("C ready = %+v, want ready pos 0 with claimToken", resCReady.Queue)
	}

	// Claiming via Info returns decision: transcode with Queue omitted.
	claimedResp, err := service.Info(context.Background(), scopeC, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
		QueueClaimToken:   resCReady.Queue.ClaimToken,
	})
	if err != nil {
		t.Fatalf("Info(claim C): %v", err)
	}
	if claimedResp.Decision != DecisionTranscode || claimedResp.Queue != nil || len(claimedResp.Streams) == 0 {
		t.Fatalf("claimedResp = %+v, want DecisionTranscode with streams and nil Queue", claimedResp)
	}
}

func TestSaturationQueueNonTranscodeFallbackBeforeAndDuringWait(t *testing.T) {
	_, clock := newSaturationTestClock(time.Unix(1_700_000_000, 0).UTC())
	service, _, scope := newPolicyTestService(t, "session-default")
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	sessions.SetSaturationQueueConfig(SaturationQueueConfig{Enabled: true, WaitBound: 30 * time.Second})
	service.SetSessions(sessions)

	startTranscode(t, sessions, SessionKey{SessionID: "session-holder", MediaID: "media-alpha"})

	// Incapable client queues.
	queued, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || queued.Decision != DecisionQueued {
		t.Fatalf("queued = (%+v, %v), want DecisionQueued", queued, err)
	}

	// Same key re-negotiates with direct-play-capable profile: clause 3 ends the
	// queue immediately and returns direct-play.
	directCaps := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264", "aac"}}
	direct, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: directCaps,
	})
	if err != nil {
		t.Fatalf("Info(direct): %v", err)
	}
	if direct.Decision != DecisionDirectPlay || direct.Queue != nil {
		t.Fatalf("direct = %+v, want DecisionDirectPlay with nil Queue", direct)
	}
	if stats := sessions.QueueStats(); stats.Waiting != 0 || stats.ReadyReservations != 0 {
		t.Fatalf("QueueStats after fallback = %+v, want empty queue", stats)
	}
}

func TestSaturationQueueExpiryTombstoneRetryCancelAndStartFail(t *testing.T) {
	now, clock := newSaturationTestClock(time.Unix(1_700_000_000, 0).UTC())
	service, _, scopeA := newPolicyTestService(t, "session-default")
	scopeB := scopeA
	scopeB.SessionID = "session-exp-b"
	scopeB.DeviceID = "device-b"
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	sessions.SetSaturationQueueConfig(SaturationQueueConfig{
		Enabled:      true,
		WaitBound:    10 * time.Second,
		ClaimTTL:     4 * time.Second,
		TombstoneTTL: 60 * time.Second,
		RetryAfter:   4 * time.Second,
	})
	service.SetSessions(sessions)

	holder := SessionKey{SessionID: "session-holder", MediaID: "media-alpha"}
	startTranscode(t, sessions, holder)

	// Enqueue A.
	respA, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || respA.Decision != DecisionQueued {
		t.Fatalf("enqueue A = (%+v, %v), want DecisionQueued", respA, err)
	}
	origID := respA.Queue.QueueID

	// Expire A's wait bound (holder still active, well under preemptIdleAfter)
	// -> unavailable/transcode-capacity-reached tombstone.
	*now = now.Add(11 * time.Second)
	expired, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || expired.Decision != DecisionUnavailable || expired.Reason != ReasonTranscodeCapacityReached {
		t.Fatalf("expired = (%+v, %v), want unavailable/transcode-capacity-reached", expired, err)
	}

	// Before retryAfter, explicit retryOf still receives tombstone.
	*now = now.Add(2 * time.Second)
	tooSoon, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
		QueueRetryOf:      origID,
	})
	if err != nil || tooSoon.Decision != DecisionUnavailable {
		t.Fatalf("retry before retryAfter = (%+v, %v), want unavailable tombstone", tooSoon, err)
	}

	// After retryAfter, explicit retryOf creates one new attempt with a new queueID.
	*now = now.Add(3 * time.Second)
	retried, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
		QueueRetryOf:      origID,
	})
	if err != nil || retried.Decision != DecisionQueued || retried.Queue.QueueID == origID {
		t.Fatalf("retry after retryAfter = (%+v, %v), want new queued attempt", retried, err)
	}

	// Enqueue B behind A, then release holder -> A becomes ready.
	*now = now.Add(1 * time.Second)
	_, err = service.Info(context.Background(), scopeB, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil {
		t.Fatalf("enqueue B: %v", err)
	}
	sessions.TerminateSession(holder.SessionID)

	// Let A's claim TTL (4s) expire while B's waitBound (10s) is still live
	// -> A becomes queue-claim-expired and B is promoted to ready.
	*now = now.Add(5 * time.Second)
	claimExp, err := service.Info(context.Background(), scopeA, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
		QueueClaimToken:   "stale-token",
	})
	if err != nil || claimExp.Decision != DecisionUnavailable || claimExp.Reason != ReasonQueueClaimExpired {
		t.Fatalf("expired claim = (%+v, %v), want unavailable/queue-claim-expired", claimExp, err)
	}

	// B is now ready; simulate start failure on B -> tombstone transcode-start-failed.
	qKeyB := QueueKey{SessionID: scopeB.SessionID, MediaID: "media-alpha", ProfileID: scopeB.ProfileID}
	pollB := sessions.EnqueueOrPoll(qKeyB, PriorityNormal, "")
	if pollB.Queue == nil || pollB.Queue.State != QueueStateReady {
		t.Fatalf("B after A claim expiry = %+v, want ready", pollB.Queue)
	}
	if !sessions.FailQueueStart(qKeyB, pollB.Queue.ClaimToken) {
		t.Fatal("FailQueueStart(B) = false, want true")
	}
	afterFail := sessions.EnqueueOrPoll(qKeyB, PriorityNormal, "")
	if !afterFail.Terminal || afterFail.Reason != ReasonTranscodeStartFailed {
		t.Fatalf("B after start fail = %+v, want terminal transcode-start-failed", afterFail)
	}

	// Test CancelQueue and DropQueueOnAuthLoss.
	qKeyC := QueueKey{SessionID: "session-cancel", MediaID: "media-alpha", ProfileID: scopeA.ProfileID}
	startTranscode(t, sessions, holder)
	sessions.EnqueueOrPoll(qKeyC, PriorityNormal, "")
	cancelRes, ok := sessions.CancelQueue(qKeyC)
	if !ok || !cancelRes.Terminal || cancelRes.Reason != ReasonQueueCancelled {
		t.Fatalf("CancelQueue = (%+v, %v), want terminal queue-cancelled", cancelRes, ok)
	}

	qKeyAuth := QueueKey{SessionID: "session-auth-loss", MediaID: "media-alpha", ProfileID: scopeA.ProfileID}
	sessions.EnqueueOrPoll(qKeyAuth, PriorityNormal, "")
	sessions.DropQueueOnAuthLoss(qKeyAuth)
	if ok, _ := sessions.ClaimQueue(qKeyAuth, "any"); ok {
		t.Fatal("dropped auth-loss queue entry must not be claimable")
	}
}

func TestSaturationQueueDegradedPartyBudgetAndPreemption(t *testing.T) {
	_, clock := newSaturationTestClock(time.Unix(1_700_000_000, 0).UTC())
	service, _, scope := newPolicyTestService(t, "session-default")
	scope2 := scope
	scope2.SessionID = "session-party-2"
	scope2.DeviceID = "device-p2"
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	sessions.SetSaturationQueueConfig(SaturationQueueConfig{Enabled: true, WaitBound: 30 * time.Second})
	service.SetSessions(sessions)
	service.SetPartyRoster(stubRoster{member: true})

	// Fill ordinary cap = 1.
	startTranscode(t, sessions, SessionKey{SessionID: "session-holder", MediaID: "media-alpha"})

	// degradedPartyBudget = 0 disables over-cap degraded admission -> party member queues.
	sessions.SetDegradedPartyBudget(0)
	respZero, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || respZero.Decision != DecisionQueued {
		t.Fatalf("party with degradedPartyBudget=0: (%+v, %v), want DecisionQueued", respZero, err)
	}

	// degradedPartyBudget = 1 admits one over-cap degraded Watch-Party stream.
	sessions.SetDegradedPartyBudget(1)
	respOne, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || respOne.Decision != DecisionTranscode || respOne.Reason != "capacity-degraded" {
		t.Fatalf("party with degradedPartyBudget=1: (%+v, %v), want transcode/capacity-degraded", respOne, err)
	}

	// Start that degraded stream so liveProcesses = 2 (cap 1 + budget 1).
	srcPath := filepath.Join(t.TempDir(), "source.mkv")
	if err := os.WriteFile(srcPath, []byte("media-bytes"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	degradedKey := SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha"}
	if _, err := sessions.FilePathPriority(context.Background(), degradedKey, srcPath, 120, 1280, 720, false, true, VideoSignal{}, PriorityNormal, "480p/seg00000.m4s"); err != nil {
		t.Fatalf("start degraded party session: %v", err)
	}
	if stats := sessions.QueueStats(); stats.LiveProcesses != 2 || stats.DegradedOverCap != 1 {
		t.Fatalf("QueueStats = %+v, want live=2 degradedOverCap=1", stats)
	}

	// A second Watch-Party member exceeds cap + degradedPartyBudget -> queued, never admitted over budget.
	respTwo, err := service.Info(context.Background(), scope2, InfoRequest{
		MediaID:           "media-alpha",
		CapabilityProfile: incapableCaps,
	})
	if err != nil || respTwo.Decision != DecisionQueued {
		t.Fatalf("second party member beyond degradedPartyBudget=1: (%+v, %v), want DecisionQueued", respTwo, err)
	}
}
