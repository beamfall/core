package mediahttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

const (
	prewarmModeMetadata     = "metadata"
	prewarmModeTranscode    = "transcode"
	maxPrewarmBody          = 64 << 10
	prewarmDiskWakeBytes    = 64 * 1024
	prewarmDiskWakeTimeout  = 5 * time.Second
	prewarmTranscodeTimeout = 20 * time.Second
)

// PlaybackPrewarmRequest is the JSON body accepted by POST /api/playback-prewarm.
type PlaybackPrewarmRequest struct {
	MediaID       string                      `json:"mediaID"`
	Capability    *playback.CapabilityProfile `json:"capability,omitempty"`
	FromBeginning bool                        `json:"fromBeginning,omitempty"`
	Mode          string                      `json:"mode,omitempty"`
}

// PlaybackPrewarmResponse is the 202 Accepted payload returned by POST /api/playback-prewarm.
type PlaybackPrewarmResponse struct {
	Status   string            `json:"status"`
	Decision playback.Decision `json:"decision,omitempty"`
}

// PlaybackPrewarm handles POST /api/playback-prewarm directly (auth + scope +
// prewarm), usable both standalone in tests and via Server.
func (h *Handler) PlaybackPrewarm(w http.ResponseWriter, r *http.Request) {
	if h.auth == nil {
		writePrewarmJSONError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePrewarmScopeError(w, err)
		return
	}
	h.ServePlaybackPrewarm(w, r, scope, false, nil)
}

// ServePlaybackPrewarm executes 2-tier speculative playback pre-warming for an
// already-authenticated scope, enforcing media visibility and sealed-library
// boundaries identically to /api/playback-info.
func (h *Handler) ServePlaybackPrewarm(w http.ResponseWriter, r *http.Request, scope auth.Scope, remoteClient bool, canAccess func(store.MediaID) bool) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxPrewarmBody)

	var req PlaybackPrewarmRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writePrewarmJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writePrewarmJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	mediaID := strings.TrimSpace(req.MediaID)
	if mediaID == "" {
		writePrewarmJSONError(w, http.StatusBadRequest, "mediaID is required")
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = prewarmModeMetadata
	}
	idle := mode == "idle-uhd"
	if idle {
		mode = prewarmModeTranscode
	}
	if mode != prewarmModeMetadata && mode != prewarmModeTranscode {
		writePrewarmJSONError(w, http.StatusBadRequest, "invalid prewarm mode")
		return
	}
	if canAccess != nil && !canAccess(store.MediaID(mediaID)) {
		writePrewarmJSONError(w, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}

	// Enforce visibility and sealed-library boundaries before resolving playback
	// or leaking any existence signal.
	filter := scope.PlaybackFilter()
	media, err := h.mediaResolver(r.Context(), store.MediaID(mediaID), filter)
	if err != nil {
		var validation store.ValidationError
		if errors.As(err, &validation) {
			writePrewarmJSONError(w, http.StatusNotFound, "media unavailable")
			return
		}
		writePrewarmJSONError(w, http.StatusInternalServerError, "playback prewarm unavailable")
		return
	}
	if h.sealed != nil && h.sealed(media.LibraryID) {
		writePrewarmJSONError(w, http.StatusNotFound, "media unavailable")
		return
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, filter)
	if err != nil {
		writePrewarmJSONError(w, http.StatusNotFound, "media unavailable")
		return
	}

	policy := store.PrewarmConfig{
		Mode:        store.PrewarmModeTranscode,
		PluginModes: map[string]string{},
	}
	if h.store != nil {
		loaded, policyErr := h.store.PrewarmConfig(r.Context())
		if policyErr != nil {
			writePrewarmJSONError(w, http.StatusInternalServerError, "playback prewarm unavailable")
			return
		}
		policy = loaded
	}
	if h.prewarmEnvMode != "" && store.ValidatePrewarmMode(h.prewarmEnvMode) {
		policy.Mode = h.prewarmEnvMode
	}
	var pluginID string
	if library.PluginID != nil {
		pluginID = *library.PluginID
	}
	effectiveMode := policy.ResolvePrewarmMode(pluginID)
	if effectiveMode == store.PrewarmModeOff {
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
			Status: "disabled",
		})
		return
	}
	if idle {
		if remoteClient || effectiveMode != store.PrewarmModeTranscode || library.Encrypted || media.VideoHeight <= 1080 {
			writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{Status: "skipped"})
			return
		}
		if !h.idlePreparation.TryLock() {
			writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{Status: "skipped-busy"})
			return
		}
		defer h.idlePreparation.Unlock()
		if !h.idleForPreparation(r.Context()) {
			writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{Status: "skipped-busy"})
			return
		}
	}
	policyCappedToMetadata := false
	if effectiveMode == store.PrewarmModeMetadata && mode == prewarmModeTranscode {
		mode = prewarmModeMetadata
		policyCappedToMetadata = true
	}

	if h.playback == nil {
		writePrewarmJSONError(w, http.StatusServiceUnavailable, "playback service unavailable")
		return
	}
	var capability playback.CapabilityProfile
	if req.Capability != nil {
		capability = *req.Capability
	}
	resolve := h.playback.Info
	if idle {
		resolve = h.playback.PreparationInfo
	}
	infoResp, err := resolve(r.Context(), scope, playback.InfoRequest{
		MediaID:           mediaID,
		CapabilityProfile: capability,
		RemoteClient:      remoteClient,
	})
	if err != nil {
		switch {
		case errors.Is(err, playback.ErrInvalidRequest):
			writePrewarmJSONError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, playback.ErrInvalidSelector):
			writePrewarmJSONError(w, http.StatusBadRequest, "invalid selector")
		case errors.Is(err, playback.ErrNotFound):
			writePrewarmJSONError(w, http.StatusNotFound, "media unavailable")
		default:
			writePrewarmJSONError(w, http.StatusInternalServerError, "playback prewarm unavailable")
		}
		return
	}

	file, hasFile, hlsGrant := h.resolvePrewarmFileAndGrant(r.Context(), media.ID, filter, infoResp)

	// Tier 1: disk wake + OS page cache warm (non-encrypted local files) and
	// non-blocking background subtitle VTT extraction for selected embedded text tracks.
	if !idle && !library.Encrypted && hasFile {
		if file.Path != "" {
			h.wakeLocalMediaFile(file.Path)
		}
		if streamIndex, ok := selectedMuxedTextSubtitleStream(infoResp); ok &&
			file.ContentFingerprint != "" && file.Path != "" && h.subtitles != nil && h.subtitleDir != "" {
			if err := os.MkdirAll(h.subtitleDir, 0o700); err == nil {
				member, memberErr := newRootedPath(h.subtitleDir, fmt.Sprintf("%s.%d.vtt", safeSubtitleFingerprint(file.ContentFingerprint), streamIndex))
				if memberErr == nil && !rootedRegularFileExists(member) {
					_, _ = h.subtitleExtractionFor(context.Background(), file.ContentFingerprint, file.Path, streamIndex)
				}
			}
		}
	}

	// Tier 2: speculative HLS pre-warm (only for mode=="transcode" when decision
	// is transcode or direct-stream and the library is unencrypted).
	if mode != prewarmModeTranscode ||
		(infoResp.Decision != playback.DecisionTranscode && infoResp.Decision != playback.DecisionDirectStream) ||
		library.Encrypted {
		status := "warmed"
		if mode == prewarmModeTranscode && !policyCappedToMetadata {
			status = "skipped"
		}
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
			Status:   status,
			Decision: infoResp.Decision,
		})
		return
	}

	if idle && (infoResp.Decision != playback.DecisionTranscode || hlsGrant == nil || hlsGrant.Degraded || hlsGrant.AudioCopy) {
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{Status: "skipped"})
		return
	}
	if h.hls == nil || !h.hls.HasSpeculativeHeadroom() {
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
			Status:   "skipped-busy",
			Decision: infoResp.Decision,
		})
		return
	}

	if hlsGrant == nil {
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
			Status:   "skipped",
			Decision: infoResp.Decision,
		})
		return
	}

	if !idle {
		h.hls.CancelSpeculativeForProfile(scope.ProfileID)
	}

	if !hasFile {
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
			Status:   "skipped",
			Decision: infoResp.Decision,
		})
		return
	}

	grant := *hlsGrant
	resumeSeconds := infoResp.Timeline.PositionSeconds
	if idle && req.FromBeginning {
		resumeSeconds = 0
	}
	warm := func(parent context.Context) (ready bool) {
		if h.sealed != nil && h.sealed(media.LibraryID) {
			return
		}
		ctx, cancel := context.WithTimeout(parent, prewarmTranscodeTimeout)
		defer cancel()

		streams, err := h.store.MediaFileStreams(ctx, file.ContentFingerprint)
		if err != nil {
			return
		}
		factsFingerprint, _, err := h.store.MediaFactsFingerprint(ctx, media.ID)
		if err != nil {
			return
		}
		primary := file.PartOrdinal == 0 && file.ContentFingerprint == factsFingerprint
		durationSeconds := 0
		if primary {
			durationSeconds = media.DurationSeconds
		}
		persistDuration := false
		if durationSeconds <= 0 && primary {
			multipart, err := h.store.MediaVersionHasAdditionalParts(ctx, media.ID, file.VersionLabel)
			persistDuration = err == nil && !multipart
		}

		burnSubtitleIndex := grant.BurnSubtitleIndex - 1
		var audioStreamIndex *int
		if grant.AudioStreamIndex > 0 {
			index := grant.AudioStreamIndex - 1
			audioStreamIndex = &index
		}
		shape := playback.StreamShapeFromGrant(grant, media)
		shape.AudioSource = playback.AudioSourceStream(streams, audioStreamIndex)
		shape.BurnSubtitleText = playback.BurnSubtitleIsText(streams, burnSubtitleIndex)
		shape.LibraryID = media.LibraryID

		if idle && !h.idleForPreparation(ctx) {
			return false
		}
		return h.hls.PrewarmSession(ctx, playback.PrewarmSpec{
			CheckIdle: h.noPlayback,
			IdleUHD:   idle,
			Key: playback.SessionKey{
				SessionID:         grant.SessionID,
				MediaID:           grant.MediaID,
				ProfileCapability: grant.ProfileCapability,
			},
			Library:           media.LibraryID,
			Profile:           scope.ProfileID,
			Device:            scope.DeviceID,
			LoadProfile:       h.store.Profile,
			Src:               file.Path,
			DurationSeconds:   durationSeconds,
			PersistDuration:   persistDuration,
			Fingerprint:       file.ContentFingerprint,
			VideoWidth:        media.VideoWidth,
			VideoHeight:       media.VideoHeight,
			AudioCopy:         grant.AudioCopy,
			Caps:              playback.LadderCapsFromGrant(grant),
			SourceVideo:       playback.VideoSignalFromStreams(streams),
			BurnSubtitleIndex: burnSubtitleIndex,
			AudioProfile:      playback.HLSAudioProfileFromGrant(grant),
			AudioStreamIndex:  audioStreamIndex,
			Shape:             shape,
			ResumeSeconds:     resumeSeconds,
		}) == nil
	}
	if idle {
		status := "skipped"
		if warm(r.Context()) {
			status = "prepared"
		}
		writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{Status: status, Decision: infoResp.Decision})
		return
	}
	detachedCtx := context.WithoutCancel(r.Context())
	h.prewarmWG.Add(1)
	go func() { defer h.prewarmWG.Done(); warm(detachedCtx) }()

	writePrewarmJSON(w, http.StatusAccepted, PlaybackPrewarmResponse{
		Status:   "warming",
		Decision: infoResp.Decision,
	})
}

func (h *Handler) resolvePrewarmFileAndGrant(ctx context.Context, mediaID store.MediaID, filter store.LibraryFilter, info playback.InfoResponse) (store.MediaFile, bool, *streamtoken.Grant) {
	var fileFingerprint string
	var hlsGrant *streamtoken.Grant
	if h.tokens != nil {
		for _, stream := range info.Streams {
			if stream.Token == "" {
				continue
			}
			var target streamtoken.Target
			switch stream.Kind {
			case "hls":
				target = streamtoken.TargetMediaHLS
			case "direct-play":
				target = streamtoken.TargetMediaDirect
			default:
				continue
			}
			authenticated, err := h.tokens.Authenticate(stream.Token, target)
			if err != nil {
				continue
			}
			grant := authenticated.Grant()
			if fileFingerprint == "" && grant.FileFingerprint != "" {
				fileFingerprint = grant.FileFingerprint
			}
			if stream.Kind == "hls" && hlsGrant == nil {
				copyGrant := grant
				hlsGrant = &copyGrant
			}
		}
	}
	file, err := h.grantFile(ctx, mediaID, fileFingerprint, filter)
	if err != nil {
		return store.MediaFile{}, false, hlsGrant
	}
	return file, true, hlsGrant
}

func (h *Handler) wakeLocalMediaFile(path string) {
	h.prewarmWG.Add(1)
	go func() {
		defer h.prewarmWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), prewarmDiskWakeTimeout)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		f, err := os.Open(path) // #nosec G304 -- path is a store-resolved media file path from a verified library.
		if err != nil {
			return
		}
		defer f.Close()
		var buf [prewarmDiskWakeBytes]byte
		_, _ = f.ReadAt(buf[:], 0)
	}()
}

func selectedMuxedTextSubtitleStream(info playback.InfoResponse) (int, bool) {
	if info.SelectedSubtitleTrack == nil || info.SelectedSubtitleTrack.Track.Kind != playback.SubtitleTrackKindMuxed {
		return 0, false
	}
	sel := info.SelectedSubtitleTrack.Track
	for _, track := range info.CaptionTracks {
		if track.StreamIndex == nil || track.URL == "" || !playback.IsMuxedTextSubtitleCodec(track.Format) {
			continue
		}
		if track.Language == sel.Language &&
			track.Forced == sel.Roles.Forced &&
			track.SDH == sel.Roles.SDH &&
			track.VisualImpaired == sel.Roles.VisualImpaired &&
			track.Commentary == sel.Roles.Commentary {
			return *track.StreamIndex, true
		}
	}
	return 0, false
}

// WaitPrewarmForTest waits for background prewarm goroutines to finish (tests only).
func (h *Handler) WaitPrewarmForTest() {
	h.prewarmWG.Wait()
}

func writePrewarmScopeError(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrProfileMismatch) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"profile mismatch","code":"CONFLICT","reason":"PROFILE_MISMATCH"}`))
		return
	}
	if auth.AccessScheduleReasonVisible(err, nil) {
		w.Header().Set(auth.DenialReasonHeader, auth.DenialReasonAccessScheduleEnded)
		writePrewarmJSON(w, http.StatusForbidden, map[string]string{
			"error":  "access schedule ended",
			"reason": auth.DenialReasonAccessScheduleEnded,
		})
		return
	}
	writePrewarmJSONError(w, http.StatusUnauthorized, "invalid session")
}

func writePrewarmJSONError(w http.ResponseWriter, status int, message string) {
	writePrewarmJSON(w, status, map[string]string{"error": message})
}

func writePrewarmJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// Unknown activity must never authorize work on focus.
func (h *Handler) idleForPreparation(ctx context.Context) bool {
	return h.hls != nil && h.hls.IdleForPreparation() && h.noPlayback(ctx)
}

func (h *Handler) noPlayback(ctx context.Context) bool {
	if h.store == nil || h.ActiveTranscodes == nil {
		return false
	}
	count, err := h.store.ActiveSessionCount(ctx, time.Now().UTC())
	return err == nil && count == 0 && h.ActiveTranscodes() == 0
}
