package playback

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

type encoderStart struct {
	ctx       context.Context
	session   *hlsSession
	run       *encoderRun
	done      chan struct{}
	err       error
	permitted bool
	limit     *int
}

func (s *Sessions) profileCountLocked(profile store.ProfileID, reuse *hlsSession) int {
	count := 0
	for owner := range s.charges {
		if owner != reuse && owner.profile == profile {
			count++
		}
	}
	return count
}

func (s *Sessions) activeProfileTranscodes(profile store.ProfileID, key SessionKey) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profileCountLocked(profile, s.sessions[key])
}

func sessionSlotCost(h *hlsSession) int {
	if h == nil || len(h.rungs) == 0 {
		return 1
	}
	allLight := true
	maxHeight := 0
	for _, r := range h.rungs {
		if !r.AudioOnly && !r.CopyVideo {
			allLight = false
		}
		if r.Height > maxHeight {
			maxHeight = r.Height
		}
	}
	if allLight {
		return 0
	}
	if maxHeight >= 2160 {
		return 2
	}
	return 1
}

func (s *Sessions) reserveEncoderLocked(h *hlsSession) {
	if s.charges == nil {
		s.charges = make(map[*hlsSession]int)
	}
	s.charges[h] = sessionSlotCost(h)
	h.charged = true
}

func (s *Sessions) releaseEncoderLocked(h *hlsSession) {
	delete(s.charges, h)
	h.charged = false
	h.releaseTranscodeLeaseLocked()
}

func (s *Sessions) profileAllowsLocked(start *encoderStart) bool {
	return start.limit == nil || s.profileCountLocked(start.session.profile, start.session) < *start.limit
}

func (s *Sessions) liveStartLocked(start *encoderStart) bool {
	h := start.session
	return h.state == sessionRunning && h.start == start
}

func (s *Sessions) startErrorLocked(ctx context.Context, start *encoderStart) error {
	if !s.liveStartLocked(start) {
		return ErrSessionEvicted
	}
	return ctx.Err()
}

func (s *Sessions) slotsFitLocked(h, victim *hlsSession) bool {
	live := s.admittedCount()
	if victim != nil {
		live -= s.charges[victim]
	}
	return live == 0 || live+sessionSlotCost(h) <= s.cap
}

func (s *Sessions) admitEncoderLocked(start *encoderStart, now time.Time) (*sessionTeardown, error) {
	h := start.session
	if !s.profileAllowsLocked(start) {
		return nil, ErrTranscodeCapacity
	}
	if s.slotsFitLocked(h, nil) && (h.degraded || s.limitsFitLocked(h, nil)) {
		s.reserveEncoderLocked(h)
		return nil, nil
	}
	var fits func(*hlsSession) bool
	if !h.degraded {
		fits = func(victim *hlsSession) bool {
			return s.slotsFitLocked(h, victim) && s.limitsFitLocked(h, victim)
		}
	}
	if victim := s.preemptableMatchingLocked(h.key, h.priority, now, fits); victim != nil {
		victim.run.transfer = start
		return s.transitionLocked(victim, detachSession{cleanupOnRelease: true}).teardown, nil
	}
	if h.degraded {
		s.reserveEncoderLocked(h)
		return nil, nil
	}
	return nil, ErrTranscodeCapacity
}

// guestYieldTries bounds how often one start clears guests out of the way; a
// guest that retries at once can win the freed slot in between.
const guestYieldTries = 3

// yieldGuestsLocked detaches the guest sessions a signed-in viewer's encode of
// cost slots needs out of the way, longest-idle first. process says whether
// the encode also counts against the process cap. It returns nil when the
// encode already fits or would not fit even without the guests.
func (s *Sessions) yieldGuestsLocked(cost int, process bool) []*sessionTeardown {
	victims := s.guestsInTheWayLocked(cost, process)
	teardowns := make([]*sessionTeardown, 0, len(victims))
	for _, victim := range victims {
		// Otherwise the encode would move to a follower and keep its slot.
		s.detachFollowersLocked(victim)
		teardowns = append(teardowns, s.transitionLocked(victim, detachSession{cleanupOnRelease: true}).teardown)
	}
	return teardowns
}

func (s *Sessions) guestsInTheWayLocked(cost int, process bool) []*hlsSession {
	slots, processes := 0, 0
	if cost > 0 {
		// Like slotsFitLocked, an encode larger than the cap may run alone.
		live := s.admittedCount()
		slots = min(live, live+cost-s.cap)
	}
	if process && s.processCap > 0 {
		processes = len(s.charges) + 1 - s.processCap
	}
	if slots <= 0 && processes <= 0 {
		return nil
	}
	var guests []*hlsSession
	for _, session := range s.sessions {
		// A pending start may still be stopping the process it replaces.
		if _, charged := s.charges[session]; charged && session.priority == PriorityGuest && session.proc != nil &&
			session.start == nil && !session.leadsHigherRankLocked(PriorityGuest) {
			guests = append(guests, session)
		}
	}
	slices.SortFunc(guests, func(a, b *hlsSession) int { return a.lastAccess.Compare(b.lastAccess) })
	var victims, light []*hlsSession
	for _, guest := range guests {
		if slots > 0 && s.charges[guest] > 0 {
			slots -= s.charges[guest]
			processes--
			victims = append(victims, guest)
		} else {
			light = append(light, guest)
		}
	}
	// Audio-only and copied-video encodes cost no slot but still hold a process.
	for _, guest := range light {
		if processes <= 0 {
			break
		}
		processes--
		victims = append(victims, guest)
	}
	if slots > 0 || processes > 0 {
		return nil
	}
	return victims
}

// YieldGuestSlot ends guest conversions until an encode outside these sessions
// has a free slot (ADR-0244 D4), and waits for them to stop. It reports false
// when guests hold nothing that would help.
func (s *Sessions) YieldGuestSlot(ctx context.Context) bool {
	s.mu.Lock()
	teardowns := s.yieldGuestsLocked(1, false)
	s.mu.Unlock()
	if len(teardowns) == 0 {
		return false
	}
	go s.runTeardowns(teardowns)
	for _, teardown := range teardowns {
		select {
		case <-teardown.run.reaped:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

func (s *Sessions) permitEncoder(ctx context.Context, start *encoderStart) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := start.session
	if err := s.startErrorLocked(ctx, start); err != nil {
		return err
	}
	if !h.charged {
		return ErrTranscodeCapacity
	}
	s.acceptEndpointFailureLocked(start.run)
	if start.run.hasReason {
		return errEncoderFailing
	}
	if start.permitted {
		return nil
	}
	start.permitted = true
	if h.transcodeLease == nil {
		h.transcodeLease = s.beginTranscode()
	}
	return nil
}

func (s *Sessions) handoffEncoder(key SessionKey, start *encoderStart, proc *ffmpeg.HLSProcess, rung Rung, segment int) {
	run := start.run
	if !proc.Running() {
		return
	}
	s.mu.Lock()
	h := start.session
	run.proc = proc
	run.stage.attach(proc)
	live := s.liveStartLocked(start)
	if live {
		h.run, h.proc = run, proc
		h.currentRung, h.pairRung = rung.ID, run.pair
		h.baseSegment, h.frontier = segment, segment-1
		h.started = true
		h.resumeSeconds = 0
		s.registerSharedLeaderLocked(h, rung)
	} else {
		run.acceptReasonLocked(exitStopped)
		if teardown := h.teardown; teardown != nil {
			teardown.lateChildReap = run.reaped
		}
	}
	h.scratch.users++
	reapScratch := h.scratch
	s.mu.Unlock()
	if !live {
		proc.RequestStop()
	}
	s.reapProcess(key, h, run, rung, segment, reapScratch)
	if !live {
		<-run.reaped
		return
	}
	if proc.ReportsProgress() {
		go s.watchForStall(run, s.encoderStallTimeout())
	}
}

func (s *Sessions) finishEncoderStart(start *encoderStart, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := start.session
	if start.run.proc == nil && !start.run.outputOwner && h.writing == start.run {
		h.writing = nil
		close(start.run.reaped)
		close(start.run.exited)
	}
	if start.run.proc == nil && h.proc == nil {
		s.acceptEndpointFailureLocked(start.run)
		if start.run.hasReason && start.run.outcome == exitCrashed && h.state == sessionRunning {
			h.lastCrashed = true
			h.failedRuns++
			h.transcodeFailed = h.failedRuns >= encoderMaxFailedRuns
		}
		s.releaseEncoderLocked(h)
		if !h.started {
			s.releaseScratchReservationLocked(h.scratch)
		}
	}
	h.start = nil
	start.err = err
	s.starting--
	close(start.done)
	s.wakeCloseLocked()
}

func (run *encoderRun) acceptReasonLocked(reason encoderExit) {
	if !run.hasReason {
		run.hasReason = true
		run.outcome = reason
	}
}

func (s *Sessions) acceptEndpointFailureLocked(run *encoderRun) bool {
	if run == nil || run.live == nil {
		return false
	}
	select {
	case <-run.live.Failed():
		run.acceptReasonLocked(exitCrashed)
		return run.outcome == exitCrashed
	default:
		return false
	}
}

// notePairFailureLocked turns pairing off for run's session when its
// second rung's upload failed (CORE-0025). The endpoint failure has already
// ended the process; the restart that follows runs one rung. It runs before
// childReapedLocked, so no request can start a paired encoder in between.
func (s *Sessions) notePairFailureLocked(run *encoderRun) {
	if run.pair == "" || run.live == nil || run.session == nil || run.live.PairErr() == nil {
		return
	}
	run.session.pairOff = true
}

func (s *Sessions) childReapedLocked(run *encoderRun) {
	h := run.session
	if h.run == run {
		h.proc = nil
		h.currentRung, h.pairRung = "", ""
	}
	if run.carry == nil || !s.liveStartLocked(run.carry) || run.carry.ctx.Err() != nil {
		s.releaseEncoderLocked(h)
	}
	if target := run.transfer; target != nil && s.liveStartLocked(target) && target.ctx.Err() == nil &&
		(target.session.degraded || (s.slotsFitLocked(target.session, nil) && s.limitsFitLocked(target.session, nil))) && s.profileAllowsLocked(target) {
		s.reserveEncoderLocked(target.session)
	}
	close(run.reaped)
}

func waitEncoderOwner(ctx context.Context, h *hlsSession, done <-chan struct{}) error {
	select {
	case <-h.cutoffCtx.Done():
		return ErrSessionEvicted
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func (s *Sessions) startEncoder(ctx context.Context, key SessionKey, start *encoderStart, old *encoderRun, stopOld bool, rung Rung, segment int, isSegment bool) (*encoderRun, error) {
	run := start.run
	s.mu.Lock()
	h := start.session
	predecessorWait := h.predecessorWait
	s.mu.Unlock()
	stopPreparationCancel := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		owner := start.session
		unpermitted := s.liveStartLocked(start) && !start.permitted
		if unpermitted && owner.proc == nil {
			// A carried child still owns the charge until its reaper sees cancellation.
			s.releaseEncoderLocked(owner)
		}
		s.mu.Unlock()
		if unpermitted {
			run.cancel()
		}
	})
	defer stopPreparationCancel()
	if old != nil {
		if stopOld {
			if old.live != nil {
				old.live.Abort()
			}
			if s.stopEncoder != nil {
				go s.stop(old.proc)
			} else {
				old.proc.RequestStop()
			}
		}
		if err := waitEncoderOwner(ctx, h, old.exited); err != nil {
			return nil, err
		}
	}
	for _, done := range predecessorWait {
		if err := waitEncoderOwner(ctx, h, done); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	h = start.session
	if err := s.startErrorLocked(ctx, start); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if isSegment && h.beyondSourceEndLocked(rung, segment) {
		s.mu.Unlock()
		return nil, ErrSourceEnded
	}
	newCharge := !h.charged
	needsScratch := newCharge && h.scratch.reservedBytes == 0
	profile, loader := h.profile, h.loadProfile
	s.mu.Unlock()
	if newCharge && profile != "" && loader != nil {
		policy, err := loader(run.ctx, profile)
		if err != nil {
			if h.cutoffCtx.Err() != nil {
				return nil, ErrSessionEvicted
			}
			return nil, err
		}
		start.limit = policy.MaxConcurrentStreams
	}
	var victim *sessionTeardown
	var err error
	var now time.Time
	preempted, guestYields := false, 0
reserve:
	for {
		var space scratchSpace
		if needsScratch {
			var err error
			space, err = s.probeScratchSpace()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrTranscodeCapacity, err)
			}
		}

		now = s.now()
		s.mu.Lock()
		h = start.session
		if err := s.startErrorLocked(ctx, start); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if h.transcodeFailed {
			s.mu.Unlock()
			return nil, ErrTranscodeFailed
		}
		if !h.charged {
			if !s.profileAllowsLocked(start) {
				s.mu.Unlock()
				return nil, ErrTranscodeCapacity
			}
			if h.priority > PriorityGuest && guestYields < guestYieldTries {
				if guests := s.yieldGuestsLocked(sessionSlotCost(h), !h.degraded); len(guests) > 0 {
					guestYields++
					s.mu.Unlock()
					go s.runTeardowns(guests)
					for _, guest := range guests {
						if err := waitEncoderOwner(ctx, h, guest.run.reaped); err != nil {
							return nil, err
						}
					}
					continue reserve
				}
			}
			reserved, reserveErr := s.reserveScratchLocked(h.scratch, h.rungs, space)
			if reserveErr != nil {
				var reclaim *sessionTeardown
				var reclaimed *scratchPath
				if !preempted && errors.Is(reserveErr, ErrTranscodeCapacity) {
					reclaim, reclaimed = s.scratchVictimTeardownLocked(h, now)
				}
				var report func(ScratchStats, string)
				var stats ScratchStats
				event := "preempt"
				if reclaim == nil {
					event = "refused"
					s.scratchRefusals++
				} else {
					s.scratchPreemptions++
				}
				report, stats = s.scratchReporter, s.scratchStatsLocked()
				s.mu.Unlock()
				if report != nil {
					report(stats, event)
				}
				if reclaim == nil {
					return nil, reserveErr
				}
				// Scratch pressure: the victim's process is reaped and its
				// directory removed before the replacement is admitted. A cleanup
				// failure leaves the victim's reservation charged, so the retry
				// below refuses again.
				preempted = true
				s.runTeardowns([]*sessionTeardown{reclaim})
				if err := s.waitScratchReleased(ctx, reclaimed); err != nil {
					return nil, fmt.Errorf("%w: %v", ErrTranscodeCapacity, err)
				}
				continue reserve
			}
			victim, err = s.admitEncoderLocked(start, now)
			if err != nil && reserved {
				s.releaseScratchReservationLocked(h.scratch)
			}
		}
		break
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if victim != nil {
		go s.runTeardowns([]*sessionTeardown{victim})
		if victim.run != nil {
			if err := waitEncoderOwner(ctx, h, victim.run.reaped); err != nil {
				return nil, err
			}
		}
	}
	now = s.now()
	s.mu.Lock()
	h = start.session
	if err := s.startErrorLocked(ctx, start); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if !h.charged {
		s.mu.Unlock()
		return nil, ErrTranscodeCapacity
	}
	if h.lastCrashed && !h.takeRestartLocked(now) {
		s.mu.Unlock()
		return nil, errEncoderFailing
	}
	s.mu.Unlock()

	for {
		s.mu.Lock()
		h = start.session
		if err := s.startErrorLocked(ctx, start); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if h.inspections == 0 {
			h.writing = run
			h.artifactVersion++
			s.mu.Unlock()
			break
		}
		done := h.inspectionDone
		s.mu.Unlock()
		if err := waitEncoderOwner(ctx, h, done); err != nil {
			return nil, err
		}
	}
	if h.durationSeconds > 0 && h.keyframeTimeline(rung) == nil {
		segment = h.primed.restartSegment(segment)
	}
	// Before the run writes anything: the previous writer has exited and this
	// run now owns the rung, so the snapshot holds only earlier runs' output.
	// It covers the pair the process may also emit (CORE-0025), so a request
	// on either rung sees the run's own frontier. handoffEncoder publishes run
	// under s.mu after this (CORE-0022).
	s.mu.Lock()
	pair := h.pairForLocked(rung).ID
	s.mu.Unlock()
	run.preexisting = h.snapshotSegmentsIn(h.dir, segment, rung.ID, pair)
	// A request abandoning its wait must not kill an encoder that already
	// serves the session. The run context lifetime belongs to the instance.
	handoff := func(proc *ffmpeg.HLSProcess) { s.handoffEncoder(key, start, proc, rung, segment) }
	spawnCtx := ffmpeg.WithPlaybackSpawn(run.ctx, func() error { return s.permitEncoder(ctx, start) }, handoff)
	if _, owned := s.transcoder.(*ffmpeg.Runner); !owned && h.secure == nil {
		if err := s.permitEncoder(ctx, start); err != nil {
			return nil, err
		}
	}
	proc, err := s.launchEncoder(spawnCtx, start, rung, segment)
	if err == nil && proc.Running() && run.proc == nil {
		handoff(proc)
	}
	if run.proc == nil {
		s.settleUnspawned(run)
	}
	s.mu.Lock()
	live := s.liveStartLocked(start)
	canceled := !start.permitted && ctx.Err() != nil
	s.mu.Unlock()
	if !live {
		return nil, ErrSessionEvicted
	}
	if canceled {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if run.proc == nil {
		s.mu.Lock()
		h = start.session
		if s.liveStartLocked(start) {
			h.started = true
			h.resumeSeconds = 0
		}
		s.mu.Unlock()
		return nil, nil
	}
	return run, nil
}

// settleUnspawned releases capacity immediately. An endpoint can still own
// a handler and the same-directory writer barrier after a childless launch.
func (s *Sessions) settleUnspawned(run *encoderRun) {
	s.mu.Lock()
	h := run.session
	s.acceptEndpointFailureLocked(run)
	s.releaseEncoderLocked(h)
	live := run.live
	if live != nil {
		run.outputOwner = true
		if h.state == sessionRunning {
			h.run = run
		}
		h.scratch.users++
		close(run.reaped)
	}
	s.mu.Unlock()
	if live == nil {
		run.cancel()
		return
	}
	live.Abort()
	go func() {
		defer s.releaseScratch(h.scratch)
		defer run.cancel()
		live.Revoke()
		s.mu.Lock()
		if h.writing == run {
			h.writing = nil
		}
		close(run.exited)
		s.mu.Unlock()
	}()
}
