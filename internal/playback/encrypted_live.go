package playback

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
)

// EncryptedSource is the plaintext source of a live session on an Encrypted
// Library (ADR-0236). The session engine never sees a source path: FFmpeg
// reads Open's bytes through a per-run loopback endpoint and uploads its
// output back through it, and every file the session keeps is encrypted under
// a session key that lives only in memory.
type EncryptedSource struct {
	// LibraryID binds the session's files to their Library.
	LibraryID string
	// Fingerprint is the required, verified content identity of the source opened by Open.
	Fingerprint string
	// Open returns a fresh plaintext reader of the source; Size is its length.
	Open encderiv.Opener
	Size int64
	// Revocation closes when the Library starts sealing and stays closed after unseal.
	Revocation <-chan struct{}
	// Revoked reports that the session must end now, for example because the
	// Library was sealed. The engine polls it while the session lives.
	Revoked func() bool
}

func (s *EncryptedSource) sealed() bool {
	if s != nil {
		select {
		case <-s.Revocation:
			return true
		default:
		}
	}
	return false
}

// ErrEncryptedLiveUnavailable refuses a live session an Encrypted Library
// cannot carry: a burned-in subtitle, a composed picture, an unknown duration,
// or a transcoder without the encrypted path (ADR-0236 D4).
var ErrEncryptedLiveUnavailable = errors.New("playback: live transcode unavailable for this encrypted stream")

// encryptedTranscoder starts an encrypted live run (ffmpeg.Runner implements
// it).
type encryptedTranscoder interface {
	StartEncryptedHLSSegments(ctx context.Context, ep ffmpeg.EncryptedLiveEndpoint, startSegment, segmentSeconds int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
}

type uploadedTranscoder interface {
	StartUploadedHLS(ctx context.Context, src string, ep ffmpeg.UploadedLiveEndpoint, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
	StartUploadedHLSSegments(ctx context.Context, src string, ep ffmpeg.UploadedLiveEndpoint, startSegment, segmentSeconds int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
	StartUploadedHLSKeyframeSegments(ctx context.Context, src string, ep ffmpeg.UploadedLiveEndpoint, startSegment int, start time.Duration, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
	StartUploadedComposedHLSSegments(ctx context.Context, src, dir string, ep ffmpeg.UploadedLiveEndpoint, picture ffmpeg.ComposedPicture, startSegment, segmentSeconds int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
}

// liveRevocationPoll is how often a live encrypted session checks its
// Revoked predicate.
const liveRevocationPoll = time.Second

// encryptedSessionRefusal reports whether a session of this shape can run on
// an Encrypted Library.
func encryptedSessionRefusal(secure *EncryptedSource, durationSeconds int, burnSubtitleIndex int, picture *ComposedPicture) error {
	switch {
	case secure.Open == nil || secure.Size < 0 || secure.LibraryID == "":
		return errors.New("playback: encrypted source is incomplete")
	case picture != nil, burnSubtitleIndex >= 0, durationSeconds <= 0:
		return ErrEncryptedLiveUnavailable
	}
	return nil
}

// startEncryptedRung opens a loopback endpoint for one encoder run and starts
// FFmpeg against it. The run's token lives exactly as long as the process: the
// reaper revokes it on exit, and an endpoint failure kills the process.
func (s *Sessions) startEncryptedRung(ctx context.Context, start *encoderStart, rung Rung, segment int) (*ffmpeg.HLSProcess, error) {
	s.mu.Lock()
	session := start.session
	s.mu.Unlock()
	run := start.run
	starter, ok := s.transcoder.(encryptedTranscoder)
	if !ok {
		return nil, ErrEncryptedLiveUnavailable
	}
	live, err := encderiv.StartLiveRun(encderiv.LiveRunConfig{
		Session:      session.live,
		Rung:         rung.ID,
		Open:         session.secure.Open,
		Size:         session.secure.Size,
		Disabled:     true,
		StartSegment: segment,
		AdmitUpload: func(bytes int64) error {
			if bytes < 0 {
				return ErrTranscodeCapacity
			}
			return s.admitScratchWrite(session.scratch, uint64(bytes))
		},
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	valid := s.liveStartLocked(start)
	if valid {
		run.live = live
	}
	s.mu.Unlock()
	if !valid {
		live.Revoke()
		return nil, ErrSessionEvicted
	}
	go s.watchLiveRun(run)
	live.Enable()
	if _, owned := s.transcoder.(*ffmpeg.Runner); !owned {
		if err := s.permitEncoder(start.ctx, start); err != nil {
			return nil, err
		}
	}
	ep := ffmpeg.EncryptedLiveEndpoint{Source: live.SourceURL(), Output: live.OutputURL(), Secret: live.Secret()}
	return starter.StartEncryptedHLSSegments(ctx, ep, segment, rungSegmentSeconds(rung), session.rendition(rung))
}

// startUploadedRung puts ordinary HLS output through the authenticated,
// atomic upload sink (Unix sockets on Linux and macOS, loopback HTTP
// elsewhere). Files remain plaintext, but the sink reserves exact bytes
// before publication and FFmpeg owns no writable scratch path.
func (s *Sessions) startUploadedRung(ctx context.Context, start *encoderStart, rung Rung, segment int) (*ffmpeg.HLSProcess, error) {
	s.mu.Lock()
	session := start.session
	s.mu.Unlock()
	run := start.run
	starter, ok := s.transcoder.(uploadedTranscoder)
	if !ok || session.upload == nil {
		return nil, errors.New("playback: uploaded HLS output is unavailable")
	}
	first := segment
	if _, ok := session.rendition(rung).Picture(); !ok && session.durationSeconds <= 0 {
		first = 0 // StartUploadedHLS numbers its segments from zero
	}
	pair, multi := s.uploadedPair(ctx, session, rung)
	cfg := encderiv.LiveRunConfig{
		Session:      session.upload,
		Rung:         rung.ID,
		PairRung:     pair.ID,
		NoSource:     true, // FFmpeg reads session.src itself
		Disabled:     true,
		StartSegment: first,
		PublishLimit: s.uploadPublishLimit(start.run, session, segment),
		AdmitUpload: func(bytes int64) error {
			if bytes < 0 {
				return ErrTranscodeCapacity
			}
			return s.admitScratchWrite(session.scratch, uint64(bytes))
		},
	}
	live, err := encderiv.StartLiveRun(cfg)
	if err != nil && pair.ID != "" {
		// The pair's endpoint could not open (its nested socket path, say):
		// run the requested rung alone.
		pair, cfg.PairRung = Rung{}, ""
		live, err = encderiv.StartLiveRun(cfg)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	valid := s.liveStartLocked(start)
	if valid {
		run.live, run.pair = live, pair.ID
	}
	s.mu.Unlock()
	if !valid {
		live.Revoke()
		return nil, ErrSessionEvicted
	}
	go s.watchLiveRun(run)
	live.Enable()
	if _, owned := s.transcoder.(*ffmpeg.Runner); !owned {
		if err := s.permitEncoder(start.ctx, start); err != nil {
			return nil, err
		}
	}
	ep := ffmpeg.UploadedLiveEndpoint{Output: live.OutputURL(), Secret: live.Secret()}
	if pair.ID != "" {
		return multi.StartUploadedHLSSegmentsMulti(ctx, session.src, []ffmpeg.UploadedRungOutput{
			{Endpoint: ep, Rendition: session.rendition(rung)},
			{Endpoint: ffmpeg.UploadedLiveEndpoint{Output: live.PairOutputURL(), Secret: live.Secret()}, Rendition: session.rendition(pair)},
		}, segment, rungSegmentSeconds(rung))
	}
	if picture, ok := session.rendition(rung).Picture(); ok {
		return starter.StartUploadedComposedHLSSegments(ctx, session.src, filepath.Join(session.dir, rung.ID), ep, picture, segment, rungSegmentSeconds(rung), session.rendition(rung))
	}
	if session.durationSeconds <= 0 {
		return starter.StartUploadedHLS(ctx, session.src, ep, session.rendition(rung))
	}
	if timeline := session.keyframeTimeline(rung); timeline != nil && session.durationSeconds > 0 {
		return starter.StartUploadedHLSKeyframeSegments(ctx, session.src, ep, segment, timeline.segmentStart(segment), session.rendition(rung))
	}
	return starter.StartUploadedHLSSegments(ctx, session.src, ep, segment, rungSegmentSeconds(rung), session.rendition(rung))
}

// uploadPublishLimit is an uploaded run's publication limit, which makes
// encderiv's Unix socket output the run's stage (CORE-4202): segments past
// it stay staged in scratch, and the encoder is held once a window of them
// waits. Only a staged (stagedOutput) VOD session on a platform with that
// output gets one. Elsewhere it is nil and the run publishes as before:
// the loopback HTTP route is the unsupported-platform fallback, unpaced,
// and linear runs stay unpaced (CORE-0022 Q1). Until demand pacing
// (CORE-0022 Q1). The limit is the run's demand limit (CORE-2643), which
// also paces the run; a test hook may replace it.
func (s *Sessions) uploadPublishLimit(run *encoderRun, session *hlsSession, segment int) func() int {
	unix := encderiv.UnixOutputSupported
	if s.uploadUnixOutput != nil {
		unix = s.uploadUnixOutput()
	}
	if !s.stagedOutput || !unix || session.durationSeconds <= 0 {
		return nil
	}
	demand := newStageDemand(segment)
	s.mu.Lock()
	run.demand = demand
	s.mu.Unlock()
	if s.uploadLimit != nil {
		return s.uploadLimit
	}
	return demand.limit
}

// uploadedPair is the rung an uploaded process started for rung also emits
// (CORE-0025), or the zero Rung when it runs alone: the transcoder has no
// two-rung start, the source has no known duration, the session cannot pair
// (pairForLocked), or the two renditions cannot share one decode. The last
// is settled here, before any endpoint opens, so a refusal costs nothing.
func (s *Sessions) uploadedPair(ctx context.Context, session *hlsSession, rung Rung) (Rung, multiRungTranscoder) {
	multi, ok := s.transcoder.(multiRungTranscoder)
	if !ok || session.durationSeconds <= 0 {
		return Rung{}, nil
	}
	s.mu.Lock()
	pair := session.pairForLocked(rung)
	s.mu.Unlock()
	if pair.ID == "" || !multi.SharesEncode(ctx, session.src, []ffmpeg.Rendition{session.rendition(rung), session.rendition(pair)}) {
		return Rung{}, nil
	}
	return pair, multi
}

func (s *Sessions) watchLiveRun(run *encoderRun) {
	select {
	case <-run.ctx.Done():
	case <-run.live.Failed():
		s.mu.Lock()
		failed := s.acceptEndpointFailureLocked(run)
		proc := run.proc
		s.mu.Unlock()
		if failed {
			if proc != nil {
				proc.Kill()
			} else {
				run.cancel()
			}
		}
	}
}

// watchLiveRevocation revokes the setup claim or its published session, whichever
// owns the stream when revocation is observed.
func (s *Sessions) watchLiveRevocation(setupCtx context.Context, allocation *scratchAllocation, done <-chan struct{}, revoked func() bool, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		select {
		case <-done:
			s.mu.Unlock()
			return
		default:
		}
		ctx := setupCtx
		if session := allocation.published; session != nil {
			ctx = session.cutoffCtx
		}
		op, err := s.claimLibraryLocked(ctx, allocation.library, s.admissionClock)
		s.mu.Unlock()
		if err != nil {
			return
		}
		isRevoked := revoked()
		var teardown *sessionTeardown
		if isRevoked {
			s.mu.Lock()
			if session := allocation.published; session == nil {
				allocation.revoked = true
			} else if session.revokeDone == done {
				teardown = s.transitionLocked(session, detachSession{}).teardown
			}
			s.mu.Unlock()
		}
		s.releaseLibrary(op)
		if teardown != nil {
			s.runTeardowns([]*sessionTeardown{teardown})
		}
		if isRevoked {
			return
		}
	}
}

// inspectSegment checks a confined segment, decrypting it for an encrypted session.
func (h *hlsSession) inspectSegmentIn(root, path string) (empty, readable bool) {
	if h.live != nil {
		f, err := h.openEncryptedArtifact(path)
		if err != nil {
			return false, false
		}
		defer f.Close()
		return inspectMediaBoxes(f, f.Size())
	}
	f, info, err := h.openArtifactIn(root, path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	return inspectMediaBoxes(f, info.Size())
}

func (h *hlsSession) inspectSegment(path string) (empty, readable bool) {
	return h.inspectSegmentIn(h.mediaDir(), path)
}

// writePlaylist stores one of the playlists the session serves itself, under
// its slash-separated name relative to the session directory: encrypted on an
// encrypted session, plain otherwise.
func (h *hlsSession) writePlaylist(rel string, data []byte) error {
	if h.live != nil {
		return h.live.WriteFile(rel, data)
	}
	return os.WriteFile(filepath.Join(h.dir, filepath.FromSlash(rel)), data, 0o600)
}

func (s *Sessions) liveRevocationInterval() time.Duration {
	if s.revocationPoll > 0 {
		return s.revocationPoll
	}
	return liveRevocationPoll
}
