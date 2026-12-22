package playback

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// PrewarmSpec describes an unencrypted HLS transcode/direct-stream session to
// speculatively warm up to init.mp4 + the first two segments at resume position.
type PrewarmSpec struct {
	CheckIdle         func(context.Context) bool
	IdleUHD           bool
	Key               SessionKey
	Library           store.LibraryID
	Profile           store.ProfileID
	Device            store.DeviceID
	LoadProfile       func(context.Context, store.ProfileID) (store.Profile, error)
	Src               string
	DurationSeconds   int
	PersistDuration   bool
	Fingerprint       string
	VideoWidth        int
	VideoHeight       int
	AudioCopy         bool
	Caps              ladderCaps
	SourceVideo       VideoSignal
	BurnSubtitleIndex int
	AudioProfile      ffmpeg.AudioProfile
	AudioStreamIndex  *int
	Shape             StreamShape
	ResumeSeconds     int
}

func (s *Sessions) activeRealTranscodesLocked() int {
	total := 0
	for owner, cost := range s.charges {
		if owner != nil && owner.priority >= PriorityNormal {
			total += cost
		}
	}
	if s.externalTranscodes != nil {
		total += s.externalTranscodes()
	}
	return total
}

// HasSpeculativeHeadroom reports whether the server has capacity to run a
// speculative pre-warm without displacing or competing with active real
// transcodes (active real transcodes < s.cap).
func (s *Sessions) HasSpeculativeHeadroom() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cap <= 0 {
		return false
	}
	return s.activeRealTranscodesLocked() < s.cap && s.processFreeLocked()
}

// CancelSpeculativeForProfile aborts and cleans up any speculative transcode
// sessions owned by profile, returning how many were detached.
func (s *Sessions) CancelSpeculativeForProfile(profile store.ProfileID) int {
	if s == nil {
		return 0
	}
	stopped, signal, wait := s.detachBy(
		func(a *scratchAllocation) bool {
			return a.profile == profile && a.priority == PrioritySpeculative
		},
		func(h *hlsSession) bool {
			return h.profile == profile && h.priority == PrioritySpeculative
		},
		false,
	)
	signal()
	wait()
	return stopped
}

// PromoteSession raises an existing session for key to at least priority
// (never lowering it) and refreshes its idle timestamp. Returns true if an
// active or starting session for key was found and updated.
func (s *Sessions) PromoteSession(key SessionKey, priority Priority) bool {
	if s == nil {
		return false
	}
	if priority < PriorityNormal {
		priority = PriorityNormal
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[key]
	if !ok || session.state >= sessionRevoking {
		return false
	}
	if session.state == sessionRunning {
		return s.transitionLocked(session, reuseSession{priority: priority, at: now}).accepted
	}
	session.lastAccess = now
	if priority > session.priority {
		session.priority = priority
	}
	return true
}

// PrewarmSession prepares an unencrypted HLS session at PrioritySpeculative,
// produces init.mp4 and the first two segments (segN, segN+1) from the target
// resume offset, and then stops FFmpeg while preserving the warm session
// directory for reuse until a real viewer promotes it or its 60s TTL expires.
func (s *Sessions) PrewarmSession(ctx context.Context, spec PrewarmSpec) error {
	if s == nil {
		return nil
	}
	if !s.HasSpeculativeHeadroom() {
		return ErrTranscodeCapacity
	}
	if spec.IdleUHD {
		if spec.CheckIdle == nil || !s.IdleForPreparation() {
			return ErrTranscodeCapacity
		}
	} else {
		s.CancelSpeculativeForProfile(spec.Profile)
	}

	binding, err := s.bindLive(spec.Key, PrioritySpeculative)
	if err != nil {
		return err
	}
	defer binding.Release()
	binding.SetDevice(spec.Device)

	s.mu.Lock()
	claimed := binding.session.priority >= PriorityNormal
	s.mu.Unlock()
	if claimed {
		if spec.IdleUHD {
			return ErrTranscodeCapacity
		}
		return nil
	}

	if err := binding.Attach(spec.Library, spec.Profile, spec.LoadProfile); err != nil {
		return err
	}

	durationSeconds := spec.DurationSeconds
	if durationSeconds <= 0 && spec.Shape.Encrypted == nil {
		durationSeconds = binding.ProbedDurationSeconds(ctx, spec.Fingerprint, spec.Src, spec.PersistDuration)
	}

	session, scratch, err := binding.prepare(
		ctx,
		spec.Src,
		durationSeconds,
		spec.VideoWidth,
		spec.VideoHeight,
		spec.AudioCopy,
		false,
		spec.Caps,
		spec.SourceVideo,
		spec.BurnSubtitleIndex,
		spec.AudioProfile,
		spec.AudioStreamIndex,
		spec.Shape,
		PrioritySpeculative,
	)
	if err != nil {
		return err
	}
	defer s.releaseScratch(scratch)

	s.mu.Lock()
	if session.state != sessionRunning {
		s.mu.Unlock()
		return ErrSessionEvicted
	}
	if session.priority > PrioritySpeculative || len(session.rungs) == 0 {
		s.mu.Unlock()
		if spec.IdleUHD {
			return ErrTranscodeCapacity
		}
		return nil
	}
	rung := session.rungs[0]
	if spec.IdleUHD && (rung.CopyVideo || rung.Height <= 1080 || session.durationSeconds <= 0) {
		s.mu.Unlock()
		return ErrUnknownStreamFile
	}
	startSeg := 0
	if spec.ResumeSeconds > 0 && session.durationSeconds > 0 {
		seg := session.adjust.OutputPosition(spec.ResumeSeconds) / rungSegmentSeconds(rung)
		if t := session.keyframeTimeline(rung); t != nil {
			seg = t.segmentAt(time.Duration(spec.ResumeSeconds) * time.Second)
		}
		if seg < session.segmentCount(rung) && !session.beyondSourceEndLocked(rung, seg) {
			startSeg = seg
		}
	}
	mediaDir := session.mediaDir()
	wantSecond := session.durationSeconds <= 0 || startSeg+1 < session.segmentCount(rung)
	s.mu.Unlock()

	initPath := filepath.Join(mediaDir, rung.ID, initSegmentName)
	seg0Path := filepath.Join(mediaDir, rung.ID, fmt.Sprintf("seg%05d.m4s", startSeg))
	seg1Path := filepath.Join(mediaDir, rung.ID, fmt.Sprintf("seg%05d.m4s", startSeg+1))

	if s.rungArtifactReady(session, initPath) &&
		s.rungArtifactReady(session, seg0Path) &&
		(!wantSecond || s.rungArtifactReady(session, seg1Path)) {
		return nil
	}

	// Ensure the encoder stops once we're done (or on timeout/cancel) unless a
	// real viewer promoted the session in the meantime.
	defer s.stopSpeculativeEncoder(session)
	if spec.IdleUHD {
		ctx = context.WithValue(ctx, idleAdmissionKey{}, spec.CheckIdle)
	}

	var run *encoderRun
	if !s.rungArtifactReady(session, seg0Path) {
		run, err = s.ensureRung(ctx, spec.Key, session, rung, startSeg, seg0Path, false)
		if err != nil {
			if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
				return nil
			}
			return err
		}
		budget := s.transcodeLatencyBudget(session, seg0Path)
		if _, err := s.waitWhileEncoderProgresses(ctx, spec.Key, session, rung, startSeg, true, seg0Path, run, budget, nil); err != nil {
			if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
				return nil
			}
			return err
		}
	}

	if !s.rungArtifactReady(session, initPath) {
		if run == nil {
			run, err = s.ensureRung(ctx, spec.Key, session, rung, startSeg, initPath, false)
			if err != nil {
				if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
					return nil
				}
				return err
			}
		}
		budget := s.transcodeLatencyBudget(session, initPath)
		if _, err := s.waitWhileEncoderProgresses(ctx, spec.Key, session, rung, initRequest, false, initPath, run, budget, nil); err != nil {
			if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
				return nil
			}
			return err
		}
	}

	if wantSecond && !s.rungArtifactReady(session, seg1Path) {
		run, err = s.ensureRung(ctx, spec.Key, session, rung, startSeg+1, seg1Path, false)
		if err != nil {
			if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
				return nil
			}
			return err
		}
		budget := s.transcodeLatencyBudget(session, seg1Path)
		if _, err := s.waitWhileEncoderProgresses(ctx, spec.Key, session, rung, startSeg+1, true, seg1Path, run, budget, nil); err != nil {
			if !spec.IdleUHD && errors.Is(err, ErrSourceEnded) {
				return nil
			}
			return err
		}
	}

	return nil
}

func (s *Sessions) stopSpeculativeEncoder(session *hlsSession) {
	if session == nil {
		return
	}
	s.mu.Lock()
	var stopRun *encoderRun
	if session.state == sessionRunning && session.priority == PrioritySpeculative && session.run != nil && session.proc != nil {
		stopRun = session.run
		stopRun.acceptReasonLocked(exitStopped)
		stopRun.stopIssued = true
	}
	s.mu.Unlock()
	if stopRun == nil {
		return
	}
	if s.stopEncoder != nil {
		s.stop(stopRun.proc)
	} else {
		stopRun.proc.RequestStop()
	}
	<-stopRun.exited
}

// IdleForPreparation includes external encoder slots and in-flight starts.
func (s *Sessions) IdleForPreparation() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starting == 0 && s.admittedCount() == 0
}

// idleAdmissionKey carries the external activity check only on the
// speculative request, never on a viewer that adopts the same session.
type idleAdmissionKey struct{}
