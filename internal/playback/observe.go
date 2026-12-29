package playback

import (
	"slices"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Play methods reported on the operator's live-session dashboard. They are
// a coarser, operator-facing reading of the playbackInfo verdict and never
// travel on the playbackInfo wire.
const (
	PlayMethodDirect    = "direct"
	PlayMethodRemux     = "remux"
	PlayMethodTranscode = "transcode"
)

// Play reasons: the closed vocabulary saying why a session is not direct
// playing. The empty reason means nothing stood in the way.
const (
	PlayReasonContainer  = "container"
	PlayReasonVideoCodec = "video-codec"
	PlayReasonResolution = "resolution"
	PlayReasonBitrate    = "bitrate"
	// PlayReasonPolicyBitrate is a ceiling-forced verdict whose ceiling is
	// the admin's remote bitrate cap (CORE-1717), not the client's own, so
	// the dashboard can tell the two apart (CORE-1854).
	PlayReasonPolicyBitrate   = "policy-bitrate"
	PlayReasonVideoProfile    = "video-profile"
	PlayReasonHDR             = "hdr"
	PlayReasonAudio           = "audio"
	PlayReasonSubtitles       = "subtitles"
	PlayReasonDeviceQuirk     = "device-quirk"
	PlayReasonCapacity        = "capacity"
	PlayReasonCachedRendition = "cached-rendition"
	PlayReasonQualityChoice   = "quality-choice"
)

// PlayObservation is the last playback decision made for one session and
// item, as the dashboard reports it.
type PlayObservation struct {
	Method  string
	Reason  string
	Bitrate int // bits per second; 0 when unknown
	// Remote marks a decision made for a client outside the LAN, which stall
	// diagnosis weighs against the upload (CORE-3842).
	Remote bool
}

type observationKey struct {
	session store.SessionID
	media   store.MediaID
}

type observedPlay struct {
	PlayObservation
	at                    time.Time
	clientFailureReported bool
}

// observations holds the decisions in memory only: they describe live
// sessions, which do not outlive the process either.
type observations struct {
	mu sync.Mutex
	m  map[observationKey]observedPlay
}

const (
	observationSweepSize = 512
	observationMaxAge    = 48 * time.Hour
)

func (o *observations) record(key observationKey, obs PlayObservation, now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = make(map[observationKey]observedPlay)
	}
	if len(o.m) >= observationSweepSize {
		for k, v := range o.m {
			if now.Sub(v.at) > observationMaxAge {
				delete(o.m, k)
			}
		}
	}
	o.m[key] = observedPlay{PlayObservation: obs, at: now}
}

// markRemote stamps whether the decision held for key was made for a remote
// client; it does nothing when no decision is held.
func (o *observations) markRemote(key observationKey, remote bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if v, ok := o.m[key]; ok {
		v.Remote = remote
		o.m[key] = v
	}
}

func (o *observations) lookup(key observationKey) (observedPlay, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.m[key]
	return v, ok
}

// PlayObservation returns the last decision made for a session and item,
// corrected by what the session is being served: a session that was offered
// direct play but holds a transcode chose a lower quality itself. Only a
// transcode read after the decision counts: a player that reloads makes a new
// decision and leaves its old transcode idle until cleanup.
func (s *Service) PlayObservation(sessionID store.SessionID, mediaID store.MediaID) (PlayObservation, bool) {
	observed, ok := s.observed.lookup(observationKey{session: sessionID, media: mediaID})
	if !ok {
		return PlayObservation{}, false
	}
	obs := observed.PlayObservation
	if s.sessions == nil {
		return obs, true
	}
	bandwidth, read, transcoded := s.sessions.deliveredBandwidth(sessionID, mediaID)
	if !transcoded || read.Before(observed.at) {
		return obs, true
	}
	if obs.Method == PlayMethodDirect {
		obs.Method = PlayMethodTranscode
		obs.Reason = PlayReasonQualityChoice
	}
	if bandwidth > 0 && obs.Method == PlayMethodTranscode {
		obs.Bitrate = bandwidth
	}
	return obs, true
}

// deliveredBandwidth reports whether the session is being served a transcode
// of the item and, when its rendition is known, that rendition's bandwidth. A
// rendition that copies the source video reports none: its ladder figure is a
// placeholder, so the source estimate stands. It
// holds for as long as the session does, not only while the encoder runs: an
// encoder that has finished the item leaves the viewer on the same rendition.
// A route change (cast, AirPlay) keeps one transcode per capability profile
// for the same session and item; the one read most recently is the route the
// viewer is on. read is when that transcode was last read.
func (s *Sessions) deliveredBandwidth(sessionID store.SessionID, mediaID store.MediaID) (bandwidth int, read time.Time, transcoded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var current *hlsSession
	for key, session := range s.sessions {
		if key.SessionID != sessionID || key.MediaID != mediaID || session.deliveredRung == "" {
			continue
		}
		if current == nil || session.deliveredAt.After(current.deliveredAt) {
			current = session
		}
	}
	if current == nil {
		return 0, time.Time{}, false
	}
	for _, rung := range current.rungs {
		if rung.ID == current.deliveredRung && !rung.CopyVideo {
			return rung.Bandwidth, current.lastAccess, true
		}
	}
	return 0, current.lastAccess, true
}

// observe records the dashboard reading of one main-item decision.
func (s *Service) observe(sessionID store.SessionID, dec decision, file store.MediaFile, streams []store.MediaFileStream, profile CapabilityProfile, selectedSubtitleIndex *int, ov quirkOverlay, trackOverride bool) {
	obs := PlayObservation{Bitrate: estimatedSourceBitrate(dec.media, file)}
	cause := directPlayRefusalCause(dec.media, file, streams, profile, selectedSubtitleIndex, ov, trackOverride)
	switch dec.verdict {
	case "direct-play":
		obs.Method = PlayMethodDirect
	case "direct-stream":
		// The video is copied either way. Repackaging alone is a remux;
		// converting the audio is a transcode the operator pays for.
		obs.Method = PlayMethodRemux
		if dec.audioConverted {
			obs.Method = PlayMethodTranscode
		}
		obs.Reason = cause
	case "transcode", "precomputed-rendition":
		obs.Method = PlayMethodTranscode
		obs.Reason = cause
		if obs.Reason == "" && dec.verdict == "precomputed-rendition" {
			obs.Reason = PlayReasonCachedRendition
		}
		obs.Bitrate = topRenditionBandwidth(dec.streams)
	default:
		return
	}
	if dec.reason == "capacity-degraded" {
		obs.Reason = PlayReasonCapacity
	}
	s.observed.record(observationKey{session: sessionID, media: dec.media.ID}, obs, s.now())
}

func topRenditionBandwidth(streams []StreamChoice) int {
	top := 0
	for _, stream := range streams {
		for _, rendition := range stream.Renditions {
			top = max(top, rendition.Bandwidth)
		}
	}
	return top
}

// directPlayRefusalCause names the first gate of canDirectPlay the item
// fails, in the order canDirectPlay applies them. It returns "" exactly when
// canDirectPlay accepts the item. The viewer's streaming ceiling is judged
// last: it is a bitrate refusal the viewer chose, not a device fault, and it
// names itself only when nothing else would refuse the item, including a Dolby
// Vision P7 source whose base layer would direct play without it.
func directPlayRefusalCause(media store.Media, file store.MediaFile, streams []store.MediaFileStream, profile CapabilityProfile, selectedSubtitleIndex *int, ov quirkOverlay, trackOverride bool) string {
	base := ov.withoutClientCeiling()
	if !trackOverride && ov.streamCeiling() > 0 && dolbyVisionP7BaseLayer(media, file, streams, profile, selectedSubtitleIndex, base) &&
		!dolbyVisionP7BaseLayer(media, file, streams, profile, selectedSubtitleIndex, ov) {
		return ov.ceilingCause(media)
	}
	if cause := deviceRefusalCause(media, file, streams, profile, selectedSubtitleIndex, base); cause != "" {
		return cause
	}
	if ov.vetoesVideoPassthrough(media, file, streams) {
		return ov.ceilingCause(media)
	}
	return ""
}

// ceilingCause is the dashboard cause for a refusal the streaming ceiling
// alone forced, naming the admin's remote cap apart from the client's.
func (ov quirkOverlay) ceilingCause(media store.Media) string {
	if ov.policyBinds(media) {
		return PlayReasonPolicyBitrate
	}
	return PlayReasonBitrate
}

// deviceRefusalCause is directPlayRefusalCause under an overlay that carries
// no viewer ceiling.
func deviceRefusalCause(media store.Media, file store.MediaFile, streams []store.MediaFileStream, profile CapabilityProfile, selectedSubtitleIndex *int, ov quirkOverlay) string {
	if !containerMatches(profile.Containers, media.Container) {
		return PlayReasonContainer
	}
	if ov.vetoesVideoPassthrough(media, file, streams) ||
		ov.vetoesAudioPassthrough(streams) ||
		ov.vetoesSourceContainer() {
		return PlayReasonDeviceQuirk
	}
	if audioOnlyMedia(media) {
		// A track has no picture to blame: its Media.Codec is the audio codec,
		// so a refusal there is an audio cause, as canDirectPlay judges it.
		if !audioOnlyCodecDeclared(media, streams, profile) {
			return PlayReasonAudio
		}
	} else if cause := videoRefusalCause(media, file, streams, profile); cause != "" {
		return cause
	}
	if !audioDirectPlayable(streams, profile) {
		return PlayReasonAudio
	}
	if !subtitleFormatsCompatible(streams, profile, selectedSubtitleIndex, ov) {
		return PlayReasonSubtitles
	}
	return ""
}

// videoRefusalCause mirrors videoPlayable gate for gate, naming the one that
// refuses.
func videoRefusalCause(media store.Media, file store.MediaFile, streams []store.MediaFileStream, profile CapabilityProfile) string {
	if videoDirectPlayable(media, file, streams, profile) {
		return ""
	}
	codecCap, ok := declaredVideoCodec(profile, media.Codec)
	if !ok {
		return PlayReasonVideoCodec
	}
	if codecCap.MaxHeight > 0 && media.VideoHeight > codecCap.MaxHeight {
		return PlayReasonResolution
	}
	if codecCap.MaxBitrate > 0 && estimatedSourceBitrate(media, file) > codecCap.MaxBitrate {
		return PlayReasonBitrate
	}
	if video, ok := primaryVideoStream(streams); ok {
		if format := hdrFormat(video); profile.HDRFormats != nil && format != "" &&
			!slices.Contains(profile.HDRFormats, format) {
			return PlayReasonHDR
		}
	}
	// What remains of videoPlayable is the codec profile and level.
	return PlayReasonVideoProfile
}

// EncodeState is a live encoder's progress for stall diagnosis (CORE-3842).
// Speed is FFmpeg's speed as a multiple of real time; Lead is how far the
// encoder has produced past the furthest segment the player has asked for.
// Paused marks an encoder idling because it is far enough ahead.
type EncodeState struct {
	Speed      float64
	SpeedKnown bool
	Lead       time.Duration
	LeadKnown  bool
	Paused     bool
}

// EncodeState reports the live encoder serving the session's item, and false
// when no encoder is running for it.
func (s *Service) EncodeState(sessionID store.SessionID, mediaID store.MediaID) (EncodeState, bool) {
	if s.sessions == nil {
		return EncodeState{}, false
	}
	return s.sessions.encodeState(sessionID, mediaID)
}

// encodeState reads the most recently read transcode of the session's item
// that has a running encoder. The lead comes from the cached frontier, which
// may understate what is on disk, never overstate it. A shared-encoder
// follower runs no encoder of its own: it reports its leader's speed and
// pause, but no lead, since a follower does not track how far it has fetched.
func (s *Sessions) encodeState(sessionID store.SessionID, mediaID store.MediaID) (EncodeState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var current, encoder *hlsSession
	for key, session := range s.sessions {
		if key.SessionID != sessionID || key.MediaID != mediaID {
			continue
		}
		enc := session
		if session.proc == nil {
			if g := session.sharedGroup; g != nil && g.leader != nil && g.leader != session {
				enc = g.leader
			}
		}
		if enc.proc == nil || enc.currentRung == "" {
			continue
		}
		if current == nil || session.lastAccess.After(current.lastAccess) {
			current, encoder = session, enc
		}
	}
	if current == nil {
		return EncodeState{}, false
	}
	var st EncodeState
	st.Speed, st.SpeedKnown = encoder.proc.Speed()
	st.Paused = encoder.run != nil && encoder.run.paused.Load()
	if encoder != current {
		return st, true
	}
	if rung, ok := current.rung(current.currentRung); ok && current.requestedFrontier >= current.baseSegment {
		lead := current.segmentStart(rung, current.frontier+1) - current.segmentStart(rung, current.requestedFrontier+1)
		st.Lead, st.LeadKnown = max(0, lead), true
	}
	return st, true
}
