package playback

import "slices"

// The cross-host playback recovery contract (CORE-1353). Every host — web,
// Apple, Android, Windows — branches on one closed Outcome vocabulary and one
// RecoveryAction per Outcome instead of inferring a cause from a status code or
// a response body. The table below is the single source: the wire contract
// publishes it, and internal/conformance/playback-recovery-v1.json and
// playback-reason-keys.json are checked against it.
//
// This is the publication step of the rollout. The server does not yet attach
// Recovery to responses, send OutcomeHeader on byte routes, or honour RetryOf;
// those follow once the consumers have repinned and adopted the contract.

// OutcomeHeader carries the Outcome of every non-2xx /api/media/* response
// (ADR-0223 defines its stale-generation value).
const OutcomeHeader = "Beamfall-Playback-Outcome"

// Outcome is the closed playback failure vocabulary. Clients treat a value
// they do not know as OutcomeUnknown.
type Outcome string

// RecoveryAction is the closed vocabulary of what a client does next.
type RecoveryAction string

const (
	// ActionRetry repeats the same request after RetryAfterSeconds.
	ActionRetry RecoveryAction = "retry"
	// ActionRefreshToken re-requests playbackInfo for a fresh Stream Token,
	// once per failure; a second token failure stops.
	ActionRefreshToken RecoveryAction = "refresh-token"
	// ActionRenegotiate tries the next offered stream, then asks playbackInfo
	// again with retryOf so the server can pick a more conservative route.
	ActionRenegotiate RecoveryAction = "renegotiate"
	// ActionReacquire re-requests playbackInfo for a new session and resumes at
	// the last position, within the ADR-0223 reacquisition limits.
	ActionReacquire RecoveryAction = "reacquire"
	// ActionReauthenticate signs the device in again; the session is gone.
	ActionReauthenticate RecoveryAction = "reauthenticate"
	// ActionStop stops playback and shows the outcome's message.
	ActionStop RecoveryAction = "stop"
)

const (
	OutcomeUnknown                  Outcome = "unknown"
	OutcomeMediaUnavailable         Outcome = "media-unavailable"
	OutcomeMediaFileUnavailable     Outcome = "media-file-unavailable"
	OutcomeMediaSourceIncomplete    Outcome = "media-source-incomplete"
	OutcomeTranscodeDisallowed      Outcome = "transcode-disallowed"
	OutcomeStreamLimitReached       Outcome = "stream-limit-reached"
	OutcomeTranscodeCapacityReached Outcome = "transcode-capacity-reached"
	OutcomeDolbyVisionUnavailable   Outcome = "dolby-vision-p5-transcode-unavailable"
	OutcomeHDRToneMapDisabled       Outcome = "hdr-tone-map-disabled"
	OutcomeHDRToneMapUnverified     Outcome = "hdr-tone-map-unverified"
	OutcomeLiveStreamUnavailable    Outcome = ReasonLiveStreamUnavailable
	OutcomeLiveSourceUnavailable    Outcome = ReasonLiveSourceUnavailable
	OutcomeLiveTuneLimit            Outcome = ReasonLiveTuneLimit
	OutcomeFeedStreamUnavailable    Outcome = ReasonFeedStreamUnavailable
	OutcomeAccessScheduleEnded      Outcome = "access-schedule-ended"
	OutcomeSessionInvalid           Outcome = "session-invalid"
	OutcomeTokenExpired             Outcome = "token-expired"
	OutcomeTokenInvalid             Outcome = "token-invalid"
	OutcomeSourceEnded              Outcome = "source-ended"
	OutcomeStreamFileUnknown        Outcome = "stream-file-unknown"
	OutcomeStaleGeneration          Outcome = "stale-generation"
	OutcomeStreamRevoked            Outcome = "stream-revoked"
	OutcomeSessionReaped            Outcome = "session-reaped"
	OutcomeSessionPreempted         Outcome = "session-preempted"
	OutcomeStreamNotReady           Outcome = "stream-not-ready"
	OutcomeEncoderFailed            Outcome = "encoder-failed"
	OutcomeStallTimeout             Outcome = "stall-timeout"
	OutcomeDecodeFailed             Outcome = "decode-failed"
)

// Byte-route HTTP statuses. Spelled out instead of importing net/http: the
// playback package stays free of network dependencies (ADR-0161 §5).
const (
	statusUnauthorized       = 401
	statusForbidden          = 403
	statusNotFound           = 404
	statusConflict           = 409
	statusGone               = 410
	statusServiceUnavailable = 503
)

// Retry-After hints, in seconds, for the retryable byte-route outcomes.
const (
	outcomeTranscodeCapacityRetryAfter = 10
	outcomeStreamNotReadyRetryAfter    = 2
)

// Recovery is the hint attached to a playback failure: the closed Outcome, the
// action to take, and the copy key every host localizes.
type Recovery struct {
	Outcome           Outcome        `json:"outcome"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds int            `json:"retryAfterSeconds,omitempty"`
	Action            RecoveryAction `json:"action"`
	MessageKey        string         `json:"messageKey"`
}

// OutcomeEntry is one row of the recovery table. ByteRouteStatus is the HTTP
// status a /api/media/* route answers with this Outcome in OutcomeHeader; 0
// means the Outcome never appears on a byte route (it is a playbackInfo
// unavailable reason, or a client-observed failure such as stall-timeout that
// a client reports in retryOf.failure).
type OutcomeEntry struct {
	Recovery
	ByteRouteStatus int  `json:"byteRouteStatus,omitempty"`
	ClientObserved  bool `json:"clientObserved,omitempty"`
}

// RetryOf asks playbackInfo for a more conservative route after a failure on
// the stream StreamID (ADR-0010 downward-only ladder). Failure is the Outcome
// the client saw, PositionSeconds where to resume, and ExcludeKinds the stream
// kinds the server must not offer again.
type RetryOf struct {
	StreamID        string   `json:"streamID"`
	Failure         Outcome  `json:"failure"`
	PositionSeconds float64  `json:"positionSeconds,omitempty"`
	ExcludeKinds    []string `json:"excludeKinds,omitempty"`
}

func stopEntry(outcome Outcome, key string, status int) OutcomeEntry {
	return OutcomeEntry{
		Recovery:        Recovery{Outcome: outcome, Action: ActionStop, MessageKey: key},
		ByteRouteStatus: status,
	}
}

func actionEntry(outcome Outcome, action RecoveryAction, key string, status, retryAfter int) OutcomeEntry {
	return OutcomeEntry{
		Recovery: Recovery{
			Outcome:           outcome,
			Retryable:         true,
			RetryAfterSeconds: retryAfter,
			Action:            action,
			MessageKey:        key,
		},
		ByteRouteStatus: status,
	}
}

func clientEntry(outcome Outcome, key string) OutcomeEntry {
	entry := actionEntry(outcome, ActionRenegotiate, key, 0, 0)
	entry.ClientObserved = true
	return entry
}

// RecoveryOutcomes returns the recovery table in publication order. Callers
// may modify the returned slice.
func RecoveryOutcomes() []OutcomeEntry {
	return []OutcomeEntry{
		stopEntry(OutcomeUnknown, "playbackFailedUnknown", 0),
		stopEntry(OutcomeMediaUnavailable, "playbackMediaUnavailable", statusNotFound),
		stopEntry(OutcomeMediaFileUnavailable, "playbackMediaFileUnavailable", 0),
		stopEntry(OutcomeMediaSourceIncomplete, "playbackMediaSourceIncomplete", 0),
		stopEntry(OutcomeTranscodeDisallowed, "playbackTranscodeDisallowed", 0),
		stopEntry(OutcomeStreamLimitReached, "playbackStreamLimitReached", 0),
		actionEntry(OutcomeTranscodeCapacityReached, ActionRetry, "playbackTranscodeCapacityReached",
			statusServiceUnavailable, outcomeTranscodeCapacityRetryAfter),
		stopEntry(OutcomeDolbyVisionUnavailable, "playbackDolbyVisionUnavailable", 0),
		stopEntry(OutcomeHDRToneMapDisabled, "playbackHdrToneMapDisabled", 0),
		stopEntry(OutcomeHDRToneMapUnverified, "playbackHdrToneMapUnavailable", 0),
		stopEntry(OutcomeLiveStreamUnavailable, "playbackLiveStreamUnavailable", 0),
		stopEntry(OutcomeLiveSourceUnavailable, "playbackLiveSourceUnavailable", 0),
		stopEntry(OutcomeLiveTuneLimit, "playbackLiveTuneLimit", 0),
		stopEntry(OutcomeFeedStreamUnavailable, "playbackFeedStreamUnavailable", 0),
		stopEntry(OutcomeAccessScheduleEnded, "playbackAccessScheduleEnded", statusForbidden),
		{Recovery: Recovery{Outcome: OutcomeSessionInvalid, Action: ActionReauthenticate, MessageKey: "playbackSessionInvalid"}},
		actionEntry(OutcomeTokenExpired, ActionRefreshToken, "playbackTokenExpired", statusUnauthorized, 0),
		actionEntry(OutcomeTokenInvalid, ActionRefreshToken, "playbackTokenInvalid", statusUnauthorized, 0),
		stopEntry(OutcomeSourceEnded, "playbackSourceEndsEarly", statusNotFound),
		actionEntry(OutcomeStreamFileUnknown, ActionRenegotiate, "playbackStreamFileUnknown", statusNotFound, 0),
		actionEntry(OutcomeStaleGeneration, ActionReacquire, "playbackStaleGeneration", statusConflict, 0),
		stopEntry(OutcomeStreamRevoked, "playbackStreamRevoked", statusGone),
		actionEntry(OutcomeSessionReaped, ActionReacquire, "playbackSessionReaped", statusGone, 0),
		stopEntry(OutcomeSessionPreempted, "playbackSessionPreempted", statusGone),
		actionEntry(OutcomeStreamNotReady, ActionRetry, "playbackStreamNotReady",
			statusServiceUnavailable, outcomeStreamNotReadyRetryAfter),
		actionEntry(OutcomeEncoderFailed, ActionRenegotiate, "playbackEncoderFailed", statusServiceUnavailable, 0),
		clientEntry(OutcomeStallTimeout, "playbackStallTimeout"),
		clientEntry(OutcomeDecodeFailed, "playbackDecodeFailed"),
	}
}

// RecoveryActions returns the closed RecoveryAction vocabulary.
func RecoveryActions() []RecoveryAction {
	return []RecoveryAction{
		ActionRetry, ActionRefreshToken, ActionRenegotiate, ActionReacquire, ActionReauthenticate, ActionStop,
	}
}

// RecoveryFor returns the Recovery for outcome. An Outcome outside the closed
// vocabulary yields the OutcomeUnknown row, exactly as a client must treat it.
func RecoveryFor(outcome Outcome) Recovery {
	table := RecoveryOutcomes()
	if i := slices.IndexFunc(table, func(e OutcomeEntry) bool { return e.Outcome == outcome }); i >= 0 {
		return table[i].Recovery
	}
	return table[0].Recovery
}
