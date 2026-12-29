package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/beamfall/core/internal/store"
)

type playbackIncidentRequest struct {
	MediaID string `json:"mediaId"`
	Domain  string `json:"domain"`
	Code    int    `json:"code"`
}

func (p playbackIncidentRequest) valid() bool {
	if p.MediaID == "" || len(p.MediaID) > 256 || p.Code < -100000 || p.Code > 100000 {
		return false
	}
	switch p.Domain {
	case "url", "core-media", "av-foundation":
		return true
	case "other":
		return p.Code == 0
	default:
		return false
	}
}

func (s *Server) playbackIncident(w http.ResponseWriter, r *http.Request) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writePlaybackScopeError(w, r, err)
		return
	}
	if scope.SessionKind != store.SessionKindEnrolled || scope.SessionID == "" || scope.DeviceID == "" || scope.IsPlayerBound() {
		writeError(w, r, http.StatusForbidden, "enrolled viewer session required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var incident playbackIncidentRequest
	if err := decoder.Decode(&incident); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !incident.valid() || decoder.Decode(new(any)) != io.EOF {
		writeError(w, r, http.StatusBadRequest, "invalid playback incident")
		return
	}
	if s.playback != nil {
		s.playback.RecordClientFailure(r.Context(), scope, store.MediaID(incident.MediaID), incident.Domain, incident.Code)
	}
	// An unknown, inaccessible, stale or already reported attempt has the same
	// answer. The endpoint cannot be used to discover playback or media state.
	w.WriteHeader(http.StatusNoContent)
}
