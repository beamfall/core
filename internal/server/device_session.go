package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

// DeviceSessionPath is the session issue route (CORE-3618, C2).
const DeviceSessionPath = "/api/device/session"

// refusalOperationSessionIssue labels the issue route's credential refusals.
const refusalOperationSessionIssue = "session_issue"

// SessionTranscodeTerminator ends every transcode one auth Session owns. The
// playback Sessions manager satisfies it.
type SessionTranscodeTerminator interface {
	TerminateSession(sessionID store.SessionID) int
}

// SetSessionTranscodeTerminator wires the transcode teardown the issue route
// runs for the sessions it replaces. A composition-root setter, so New keeps
// its signature; nil leaves replaced sessions' transcodes to their own expiry.
func (s *Server) SetSessionTranscodeTerminator(t SessionTranscodeTerminator) {
	s.sessionTranscodes = t
}

// DeviceSessionRequest is the optional JSON body of the issue route. A
// replaces that is present must name a session; empty or null is refused.
type DeviceSessionRequest struct {
	Replaces *string             `json:"replaces,omitempty"`
	Enter    *DeviceSessionEnter `json:"enter,omitempty"`
}

// DeviceSessionEnter names the Profile to enter and its entry PIN.
type DeviceSessionEnter struct {
	ProfileID string `json:"profileID"`
	PIN       string `json:"pin,omitempty"`
}

// DeviceSessionRefusal is the issue route's refusal body. Reason is one of
// pairing.IssueReasons; clients branch on it.
type DeviceSessionRefusal struct {
	Error  string `json:"error"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// DeviceSessionReasonStatus is the HTTP status and code each refusal reason
// answers with.
type DeviceSessionReasonStatus struct {
	Reason pairing.IssueReason
	Status int
	Code   string
	Error  string
}

// DeviceSessionReasons returns the issue route's refusal table, in the order
// of pairing.IssueReasons. The wire contract publishes it.
func DeviceSessionReasons() []DeviceSessionReasonStatus {
	out := make([]DeviceSessionReasonStatus, 0, len(deviceSessionReasons))
	for _, reason := range pairing.IssueReasons() {
		out = append(out, deviceSessionReasons[reason])
	}
	return out
}

var deviceSessionReasons = map[pairing.IssueReason]DeviceSessionReasonStatus{
	pairing.IssueReasonInvalidRequest:      {pairing.IssueReasonInvalidRequest, http.StatusBadRequest, "INVALID", "invalid session request"},
	pairing.IssueReasonThrottled:           {pairing.IssueReasonThrottled, http.StatusTooManyRequests, "THROTTLED", "session attempts throttled"},
	pairing.IssueReasonDeviceSecretInvalid: {pairing.IssueReasonDeviceSecretInvalid, http.StatusUnauthorized, "UNAUTHENTICATED", "device credential refused"},
	pairing.IssueReasonDeviceRevoked:       {pairing.IssueReasonDeviceRevoked, http.StatusUnauthorized, "UNAUTHENTICATED", "device revoked"},
	pairing.IssueReasonNoDeviceSession:     {pairing.IssueReasonNoDeviceSession, http.StatusUnauthorized, "UNAUTHENTICATED", "device has no session; enrol again"},
	pairing.IssueReasonSessionReplaced:     {pairing.IssueReasonSessionReplaced, http.StatusConflict, "CONFLICT", "session has been replaced"},
	pairing.IssueReasonDevicePlayerBound:   {pairing.IssueReasonDevicePlayerBound, http.StatusForbidden, "FORBIDDEN", "bound player device cannot switch profiles"},
	pairing.IssueReasonProfileNotFound:     {pairing.IssueReasonProfileNotFound, http.StatusNotFound, "NOT_FOUND", "profile not found"},
	pairing.IssueReasonProfileDisabled:     {pairing.IssueReasonProfileDisabled, http.StatusForbidden, "FORBIDDEN", "profile disabled"},
	pairing.IssueReasonProfilePINRequired:  {pairing.IssueReasonProfilePINRequired, http.StatusForbidden, "FORBIDDEN", "profile entry PIN required"},
	pairing.IssueReasonProfilePINIncorrect: {pairing.IssueReasonProfilePINIncorrect, http.StatusForbidden, "FORBIDDEN", "profile entry PIN incorrect"},
	pairing.IssueReasonProfilePINThrottled: {pairing.IssueReasonProfilePINThrottled, http.StatusTooManyRequests, "THROTTLED", "profile entry attempts throttled"},
}

// issueDeviceSession is POST /api/device/session (CORE-3618, C2): from the
// Device ID and secret headers it replaces the Device's sessions with one new
// fixed session, optionally for another Profile, and answers with the session
// and the Profile's owner ID. The replaced sessions' transcodes end.
func (s *Server) issueDeviceSession(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	w.Header().Set("Cache-Control", "no-store")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxControlBody))
	if err != nil {
		// An oversized or unreadable body is a malformed request in the
		// route's closed vocabulary.
		writeDeviceSessionRefusal(w, pairing.IssueReasonInvalidRequest)
		return
	}
	var payload DeviceSessionRequest
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 {
		var presence struct {
			Replaces json.RawMessage `json:"replaces"`
			Enter    json.RawMessage `json:"enter"`
		}
		// A non-empty body must be a JSON object: a top-level null would
		// otherwise decode as an empty request and rotate the session.
		if trimmed[0] != '{' || json.Unmarshal(body, &payload) != nil || json.Unmarshal(body, &presence) != nil {
			writeDeviceSessionRefusal(w, pairing.IssueReasonInvalidRequest)
			return
		}
		if (presence.Replaces != nil && payload.Replaces == nil) || (presence.Enter != nil && payload.Enter == nil) {
			// "replaces": null names no session and "enter": null names no
			// Profile.
			writeDeviceSessionRefusal(w, pairing.IssueReasonInvalidRequest)
			return
		}
	}
	req := pairing.IssueRequest{
		DeviceID:     r.Header.Get(auth.DeviceHeader),
		DeviceSecret: r.Header.Get(auth.DeviceSecretHeader),
		Replaces:     payload.Replaces,
		RemoteAddr:   r.RemoteAddr,
	}
	if payload.Enter != nil {
		req.Enter = true
		req.EnterProfileID = payload.Enter.ProfileID
		req.EnterPIN = payload.Enter.PIN
	}
	resp, err := s.pairing.IssueSession(r.Context(), req)
	if err != nil {
		var refusal *pairing.IssueRefusal
		if !errors.As(err, &refusal) {
			writeErrorCause(w, r, http.StatusInternalServerError, "session issue failed", err)
			return
		}
		if refusal.Log != "" {
			auth.NoteRefusal(r.Context(), refusalOperationSessionIssue, refusal.Log, true)
		}
		if _, ok := deviceSessionReasons[refusal.Reason]; !ok {
			writeErrorCause(w, r, http.StatusInternalServerError, "session issue failed", err)
			return
		}
		writeDeviceSessionRefusal(w, refusal.Reason)
		return
	}
	if s.sessionTranscodes != nil {
		for _, id := range resp.Replaced {
			s.sessionTranscodes.TerminateSession(id)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// writeDeviceSessionRefusal writes one row of the issue route's refusal table.
func writeDeviceSessionRefusal(w http.ResponseWriter, reason pairing.IssueReason) {
	entry := deviceSessionReasons[reason]
	writeJSON(w, entry.Status, DeviceSessionRefusal{Error: entry.Error, Code: entry.Code, Reason: string(entry.Reason)})
}
