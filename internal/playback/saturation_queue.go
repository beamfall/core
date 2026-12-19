package playback

import (
	"crypto/rand"
	"encoding/hex"
	"sort"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Saturation-queue wire reasons (ADR-0010 §6, 2026-07-27 amendment —
// GCR-005-D-DECIDE). Every terminal transition carries an explicit closed
// reason rather than a silent stall or an untruthful drop-to-quality promise.
const (
	ReasonTranscodeCapacityReached = "transcode-capacity-reached"
	ReasonQueueClaimExpired        = "queue-claim-expired"
	ReasonQueueCancelled           = "queue-cancelled"
	ReasonTranscodeStartFailed     = "transcode-start-failed"
)

// QueueState is the observable state of a live saturation-queue entry.
type QueueState string

const (
	QueueStateWaiting QueueState = "waiting"
	QueueStateReady   QueueState = "ready"
)

// QueueInfo is the observable queue object returned on a `decision: queued`
// playbackInfo response (ADR-0010 §6). Position is 1-based while waiting and 0
// once promoted to ready; ClaimToken and ClaimExpiresAt are present only in
// QueueStateReady.
type QueueInfo struct {
	QueueID              string     `json:"queueID"`
	State                QueueState `json:"state"`
	Position             int        `json:"position"`
	EstimatedWaitSeconds int        `json:"estimatedWaitSeconds"`
	ExpiresAt            time.Time  `json:"expiresAt"`
	PollAfterSeconds     int        `json:"pollAfterSeconds"`
	ClaimToken           string     `json:"claimToken,omitempty"`
	ClaimExpiresAt       *time.Time `json:"claimExpiresAt,omitempty"`
}

// QueueKey identifies one logical saturation-queue record by
// (Session/Device, Media, Profile) — matching viewing-session identity.
type QueueKey struct {
	SessionID store.SessionID
	MediaID   store.MediaID
	ProfileID store.ProfileID
}

// SaturationQueueConfig configures the server-side transcode saturation queue
// (ADR-0010 §6). Zero durations fall back to conservative positive defaults
// when Enabled is true.
type SaturationQueueConfig struct {
	Enabled        bool
	WaitBound      time.Duration
	ClaimTTL       time.Duration
	TombstoneTTL   time.Duration
	RetryAfter     time.Duration
	PollAfter      time.Duration
	PerSlotWaitEst time.Duration
}

func (c SaturationQueueConfig) normalized() SaturationQueueConfig {
	if c.WaitBound <= 0 {
		c.WaitBound = 60 * time.Second
	}
	if c.ClaimTTL <= 0 {
		c.ClaimTTL = 15 * time.Second
	}
	if c.TombstoneTTL <= 0 {
		c.TombstoneTTL = 60 * time.Second
	}
	if c.RetryAfter <= 0 {
		c.RetryAfter = 10 * time.Second
	}
	if c.PollAfter <= 0 {
		c.PollAfter = 2 * time.Second
	}
	if c.PerSlotWaitEst <= 0 {
		c.PerSlotWaitEst = 15 * time.Second
	}
	return c
}

// QueuePollResult is the outcome of EnqueueOrPoll or CancelQueue.
type QueuePollResult struct {
	Queue      *QueueInfo
	Terminal   bool
	Reason     string
	QueueID    string
	RetryAfter time.Time
}

// QueueStats reports the live capacity-ledger accounting under Sessions.mu:
// liveProcesses + readyReservations <= cap + degradedPartyBudget, with ordinary
// sessions bounded by cap and the governor gauge tracking liveProcesses only.
type QueueStats struct {
	LiveProcesses     int
	ReadyReservations int
	Waiting           int
	DegradedOverCap   int
}

type queueEntryState int

const (
	queueEntryWaiting queueEntryState = iota
	queueEntryReady
	queueEntryTerminal
)

type queueEntry struct {
	id                 string
	key                QueueKey
	priority           Priority
	enqueuedAt         time.Time
	expiresAt          time.Time
	state              queueEntryState
	claimToken         string
	claimExpiresAt     time.Time
	terminalReason     string
	terminalAt         time.Time
	retryAfterAt       time.Time
	tombstoneExpiresAt time.Time
	predecessorID      string
}

// SetDegradedPartyBudget sets the explicit server-configured over-cap budget
// for Watch-Party degraded admission (ADR-0010 §6 clause 5). Zero disables
// over-cap degraded admission so Watch-Party members follow the ordinary queue
// and fallback contract when the cap is full.
func (s *Sessions) SetDegradedPartyBudget(budget int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.degradedPartyBudget = max(0, budget)
	s.degradedPartyBudgetSet = true
}

// SetSaturationQueueConfig configures the ADR-0010 §6 saturation queue on this
// session ledger. All admission, promotion, claim, expiry, cancellation, and
// preemption transitions linearize under s.mu.
func (s *Sessions) SetSaturationQueueConfig(cfg SaturationQueueConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueCfg = cfg.normalized()
	s.queueCfg.Enabled = cfg.Enabled
	if s.queueEntries == nil {
		s.queueEntries = make(map[QueueKey]*queueEntry)
	}
}

// SaturationQueueEnabled reports whether the saturation queue is enabled.
func (s *Sessions) SaturationQueueEnabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueCfg.Enabled
}

// QueueStats returns the current capacity-ledger accounting snapshot.
func (s *Sessions) QueueStats() QueueStats {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	live := s.admittedCount()
	ready := s.readyReservationsLocked()
	waiting := 0
	for _, e := range s.queueEntries {
		if e.state == queueEntryWaiting {
			waiting++
		}
	}
	degradedOver := 0
	if s.cap > 0 && live > s.cap {
		degradedOver = live - s.cap
	}
	return QueueStats{
		LiveProcesses:     live,
		ReadyReservations: ready,
		Waiting:           waiting,
		DegradedOverCap:   degradedOver,
	}
}

// CanAdmitDegraded reports whether a Watch-Party degraded session may be
// admitted right now — either under the normal cap or within the explicit
// degradedPartyBudget (ADR-0010 §6 clauses 4–5).
func (s *Sessions) CanAdmitDegraded(key SessionKey, priority Priority) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	if session, ok := s.sessions[key]; ok && session.holdsTranscodeLocked() {
		return true
	}
	used := s.usedCapacityUnitsLocked()
	if used < s.cap && s.processFreeLocked() {
		return true
	}
	if used <= s.cap && s.preemptableLocked(key, priority, now) != nil {
		return true
	}
	return s.degradedBudgetAllowsLocked(1)
}

func (s *Sessions) degradedBudgetAllowsLocked(cost int) bool {
	if !s.degradedPartyBudgetSet {
		return true
	}
	if s.degradedPartyBudget <= 0 {
		return false
	}
	return s.usedCapacityUnitsLocked()+cost <= s.cap+s.degradedPartyBudget
}

func (s *Sessions) readyReservationsLocked() int {
	count := 0
	for _, e := range s.queueEntries {
		if e.state == queueEntryReady {
			count++
		}
	}
	return count
}

func (s *Sessions) usedCapacityUnitsLocked() int {
	return s.admittedCount() + s.readyReservationsLocked()
}

func (s *Sessions) mintOpaqueQueueTokenLocked(prefix string) string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		s.queueSeq++
		return prefix + hex.EncodeToString([]byte{byte(s.queueSeq >> 8), byte(s.queueSeq)})
	}
	return prefix + hex.EncodeToString(raw[:])
}

// EnqueueOrPoll idempotently enqueues or polls the saturation queue for key.
// Repeated calls for the same key return the same live queueID without
// resetting enqueuedAt, expiry, or rank.
func (s *Sessions) EnqueueOrPoll(key QueueKey, priority Priority, retryOf string) QueuePollResult {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queueEntries == nil {
		s.queueEntries = make(map[QueueKey]*queueEntry)
	}
	s.sweepQueueLocked(now)

	if existing, ok := s.queueEntries[key]; ok {
		switch existing.state {
		case queueEntryWaiting, queueEntryReady:
			s.promoteQueueLocked(now)
			return s.pollResultLocked(existing, now)
		case queueEntryTerminal:
			// Before retryAfter, return the terminal tombstone.
			if now.Before(existing.retryAfterAt) {
				return s.terminalResultLocked(existing)
			}
			// After retryAfter, an explicit retry naming retryOf creates one
			// new attempt (idempotent on concurrent retries via predecessorID).
			if retryOf != "" && retryOf == existing.id {
				entry := s.newWaitingEntryLocked(key, priority, existing.id, now)
				s.queueEntries[key] = entry
				s.promoteQueueLocked(now)
				return s.pollResultLocked(entry, now)
			}
			return s.terminalResultLocked(existing)
		}
	}

	entry := s.newWaitingEntryLocked(key, priority, retryOf, now)
	s.queueEntries[key] = entry
	s.promoteQueueLocked(now)
	return s.pollResultLocked(entry, now)
}

// HasValidClaim reports whether key holds a live ready reservation matching
// claimToken right now. Does not consume the reservation.
func (s *Sessions) HasValidClaim(key QueueKey, claimToken string) bool {
	if claimToken == "" {
		return false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	e, ok := s.queueEntries[key]
	return ok && e.state == queueEntryReady && e.claimToken == claimToken && now.Before(e.claimExpiresAt)
}

// ClaimQueue validates a ready reservation for key and claimToken (idempotent).
// Returns (true, "") if valid, or (false, reason) when expired/cancelled/unknown.
func (s *Sessions) ClaimQueue(key QueueKey, claimToken string) (bool, string) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	e, ok := s.queueEntries[key]
	if !ok {
		return false, ReasonQueueClaimExpired
	}
	switch e.state {
	case queueEntryReady:
		if claimToken != "" && e.claimToken == claimToken && now.Before(e.claimExpiresAt) {
			return true, ""
		}
		return false, ReasonQueueClaimExpired
	case queueEntryTerminal:
		return false, e.terminalReason
	default:
		return false, ReasonTranscodeCapacityReached
	}
}

// ConsumeReadyReservation atomically converts a ready reservation for key and
// claimToken into a live encoder charge on h under s.mu. Returns true if the
// reservation was consumed.
func (s *Sessions) consumeReadyReservationLocked(h *hlsSession, claimToken string, now time.Time) bool {
	if claimToken == "" || h == nil {
		return false
	}
	s.sweepQueueLocked(now)
	qKey := QueueKey{SessionID: h.key.SessionID, MediaID: h.key.MediaID, ProfileID: h.profile}
	e, ok := s.queueEntries[qKey]
	if !ok || e.state != queueEntryReady || e.claimToken != claimToken || !now.Before(e.claimExpiresAt) {
		return false
	}
	delete(s.queueEntries, qKey)
	s.reserveEncoderLocked(h)
	return true
}

// ConsumeClaimOnStart converts a ready reservation directly when a caller
// commits a claimed slot into a live session (e.g. from the byte path or tests)
// without creating a check-then-commit window.
func (s *Sessions) ConsumeClaimOnStart(key QueueKey, claimToken string, sessionKey SessionKey) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	e, ok := s.queueEntries[key]
	if !ok || e.state != queueEntryReady || e.claimToken != claimToken || !now.Before(e.claimExpiresAt) {
		return false
	}
	h, ok := s.sessions[sessionKey]
	if !ok {
		return false
	}
	delete(s.queueEntries, key)
	if !h.charged {
		s.reserveEncoderLocked(h)
	}
	return true
}

// CancelQueue cancels a waiting or ready queue entry for key, releasing any
// ready reservation, promoting the next waiter, and recording a
// queue-cancelled tombstone.
func (s *Sessions) CancelQueue(key QueueKey) (QueuePollResult, bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	e, ok := s.queueEntries[key]
	if !ok {
		return QueuePollResult{}, false
	}
	if e.state == queueEntryTerminal {
		return s.terminalResultLocked(e), true
	}
	s.markTerminalLocked(e, ReasonQueueCancelled, now)
	s.promoteQueueLocked(now)
	return s.terminalResultLocked(e), true
}

// FailQueueStart atomically releases a ready reservation when encoder start
// fails, records a transcode-start-failed tombstone (so the failed starter does
// not retain head position), and promotes the next waiter.
func (s *Sessions) FailQueueStart(key QueueKey, claimToken string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepQueueLocked(now)
	e, ok := s.queueEntries[key]
	if !ok || e.state != queueEntryReady || (claimToken != "" && e.claimToken != claimToken) {
		return false
	}
	s.markTerminalLocked(e, ReasonTranscodeStartFailed, now)
	s.promoteQueueLocked(now)
	return true
}

// ClearQueueOnFallback removes any live waiting/ready entry when non-transcode
// negotiation succeeds (ADR-0010 §6 clause 3) and promotes the next waiter if a
// ready reservation was released.
func (s *Sessions) ClearQueueOnFallback(key QueueKey) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.queueEntries[key]
	if !ok || e.state == queueEntryTerminal {
		return
	}
	wasReady := e.state == queueEntryReady
	delete(s.queueEntries, key)
	if wasReady {
		s.promoteQueueLocked(now)
	}
}

// DropQueueOnAuthLoss removes any waiting, ready, or tombstone entry when
// authorization, Profile policy, device revocation, or Reveal fails (ADR-0010
// §6), leaking nothing and promoting the next waiter if a reservation freed.
func (s *Sessions) DropQueueOnAuthLoss(key QueueKey) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.queueEntries[key]
	if !ok {
		return
	}
	wasReady := e.state == queueEntryReady
	delete(s.queueEntries, key)
	if wasReady {
		s.promoteQueueLocked(now)
	}
}

// enqueuePreemptedVictimLocked creates an explicit waiting attempt for a
// preempted live session at its server-derived priority so its next playback
// negotiation observes the queued state (ADR-0010 §6). Callers hold s.mu.
func (s *Sessions) enqueuePreemptedVictimLocked(victim *hlsSession, now time.Time) {
	if !s.queueCfg.Enabled || victim == nil {
		return
	}
	if s.queueEntries == nil {
		s.queueEntries = make(map[QueueKey]*queueEntry)
	}
	qKey := QueueKey{
		SessionID: victim.key.SessionID,
		MediaID:   victim.key.MediaID,
		ProfileID: victim.profile,
	}
	if existing, ok := s.queueEntries[qKey]; ok && (existing.state == queueEntryWaiting || existing.state == queueEntryReady) {
		return
	}
	s.queueEntries[qKey] = s.newWaitingEntryLocked(qKey, victim.priority, "", now)
}

func (s *Sessions) newWaitingEntryLocked(key QueueKey, priority Priority, predecessorID string, now time.Time) *queueEntry {
	cfg := s.queueCfg.normalized()
	return &queueEntry{
		id:            s.mintOpaqueQueueTokenLocked("q-"),
		key:           key,
		priority:      priority,
		enqueuedAt:    now,
		expiresAt:     now.Add(cfg.WaitBound),
		state:         queueEntryWaiting,
		predecessorID: predecessorID,
	}
}

func (s *Sessions) markTerminalLocked(e *queueEntry, reason string, now time.Time) {
	cfg := s.queueCfg.normalized()
	e.state = queueEntryTerminal
	e.claimToken = ""
	e.claimExpiresAt = time.Time{}
	e.terminalReason = reason
	e.terminalAt = now
	e.retryAfterAt = now.Add(cfg.RetryAfter)
	e.tombstoneExpiresAt = now.Add(cfg.TombstoneTTL)
}

func (s *Sessions) sweepQueueLocked(now time.Time) {
	if len(s.queueEntries) == 0 {
		return
	}
	releasedReady := false
	for k, e := range s.queueEntries {
		switch e.state {
		case queueEntryWaiting:
			if !now.Before(e.expiresAt) {
				s.markTerminalLocked(e, ReasonTranscodeCapacityReached, now)
			}
		case queueEntryReady:
			if !now.Before(e.claimExpiresAt) {
				s.markTerminalLocked(e, ReasonQueueClaimExpired, now)
				releasedReady = true
			}
		case queueEntryTerminal:
			if !now.Before(e.tombstoneExpiresAt) {
				delete(s.queueEntries, k)
			}
		}
	}
	if releasedReady {
		s.promoteQueueLocked(now)
	}
}

// promoteQueueLocked promotes waiting entries in canonical order (descending
// priority, ascending enqueuedAt, ascending queueID) while ordinary capacity
// units remain under s.cap. Callers hold s.mu.
func (s *Sessions) promoteQueueLocked(now time.Time) {
	if !s.queueCfg.Enabled || len(s.queueEntries) == 0 {
		return
	}
	waiters := s.orderedWaitersLocked()
	cfg := s.queueCfg.normalized()
	for _, w := range waiters {
		if s.cap > 0 && s.usedCapacityUnitsLocked() >= s.cap {
			break
		}
		if s.processCap > 0 && len(s.charges)+s.readyReservationsLocked() >= s.processCap {
			break
		}
		w.state = queueEntryReady
		w.claimToken = s.mintOpaqueQueueTokenLocked("claim-")
		w.claimExpiresAt = now.Add(cfg.ClaimTTL)
	}
}

func (s *Sessions) orderedWaitersLocked() []*queueEntry {
	var waiters []*queueEntry
	for _, e := range s.queueEntries {
		if e.state == queueEntryWaiting {
			waiters = append(waiters, e)
		}
	}
	sort.Slice(waiters, func(i, j int) bool {
		if waiters[i].priority != waiters[j].priority {
			return waiters[i].priority > waiters[j].priority
		}
		if !waiters[i].enqueuedAt.Equal(waiters[j].enqueuedAt) {
			return waiters[i].enqueuedAt.Before(waiters[j].enqueuedAt)
		}
		return waiters[i].id < waiters[j].id
	})
	return waiters
}

func (s *Sessions) pollResultLocked(e *queueEntry, now time.Time) QueuePollResult {
	cfg := s.queueCfg.normalized()
	pollSec := max(1, int(cfg.PollAfter.Seconds()))
	if e.state == queueEntryReady {
		exp := e.claimExpiresAt.UTC()
		return QueuePollResult{
			Queue: &QueueInfo{
				QueueID:              e.id,
				State:                QueueStateReady,
				Position:             0,
				EstimatedWaitSeconds: 0,
				ExpiresAt:            e.expiresAt.UTC(),
				PollAfterSeconds:     pollSec,
				ClaimToken:           e.claimToken,
				ClaimExpiresAt:       &exp,
			},
			QueueID: e.id,
		}
	}
	waiters := s.orderedWaitersLocked()
	pos := 1
	for i, w := range waiters {
		if w == e {
			pos = i + 1
			break
		}
	}
	remaining := e.expiresAt.Sub(now)
	if remaining < 0 {
		remaining = 0
	}
	est := time.Duration(pos) * cfg.PerSlotWaitEst
	if est > remaining {
		est = remaining
	}
	return QueuePollResult{
		Queue: &QueueInfo{
			QueueID:              e.id,
			State:                QueueStateWaiting,
			Position:             pos,
			EstimatedWaitSeconds: max(0, int(est.Seconds())),
			ExpiresAt:            e.expiresAt.UTC(),
			PollAfterSeconds:     pollSec,
		},
		QueueID: e.id,
	}
}

func (s *Sessions) terminalResultLocked(e *queueEntry) QueuePollResult {
	return QueuePollResult{
		Terminal:   true,
		Reason:     e.terminalReason,
		QueueID:    e.id,
		RetryAfter: e.retryAfterAt.UTC(),
	}
}
