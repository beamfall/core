package contract

import (
	"net/http"
	"reflect"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/server"
	"github.com/beamfall/core/internal/store"
)

// DeviceSessionContract publishes the session issue route (CORE-3618, C2):
// its credential headers, body, answer, refusal body and the closed refusal
// reasons with the status and code each answers.
type DeviceSessionContract struct {
	Method     string                `json:"method"`
	Pattern    string                `json:"pattern"`
	Credential []string              `json:"credential"`
	Request    WireShape             `json:"request"`
	Response   WireShape             `json:"response"`
	Refusal    WireShape             `json:"refusal"`
	Reasons    []DeviceSessionReason `json:"reasons"`
	Protocol   int                   `json:"protocol"`
	Notes      []string              `json:"notes"`
}

// DeviceSessionReason is one refusal reason of the session issue route.
type DeviceSessionReason struct {
	Reason string `json:"reason"`
	Status int    `json:"status"`
	Code   string `json:"code"`
}

func buildDeviceSessionContract() DeviceSessionContract {
	reasons := make([]DeviceSessionReason, 0, len(pairing.IssueReasons()))
	for _, row := range server.DeviceSessionReasons() {
		reasons = append(reasons, DeviceSessionReason{Reason: string(row.Reason), Status: row.Status, Code: row.Code})
	}
	return DeviceSessionContract{
		Method:     http.MethodPost,
		Pattern:    server.DeviceSessionPath,
		Credential: []string{auth.DeviceHeader, auth.DeviceSecretHeader},
		Request:    shapeOf(reflect.TypeOf(server.DeviceSessionRequest{})),
		Response:   shapeOf(reflect.TypeOf(pairing.IssueResponse{})),
		Refusal:    shapeOf(reflect.TypeOf(server.DeviceSessionRefusal{})),
		Reasons:    reasons,
		Protocol:   store.DeviceSessionProtocol,
		Notes:      deviceSessionNotes(),
	}
}

func deviceSessionNotes() []string {
	return []string{
		"The route is authenticated by the Device ID and Device secret headers alone, the same check web session renewal uses; it needs no session. The body is optional: an empty body issues a new session for the Profile of the Device's current session.",
		"Each successful call deletes every session the Device holds and inserts one new session with a new ID, fixed to its Profile, with Reveal locked and no admin window. It never hands back an earlier session. The replaced sessions' transcodes end.",
		"replaces, when present, must be the Device's current session ID, or the call is refused with SESSION_REPLACED before any PIN check, so a refused call counts no PIN attempt. enter requires replaces; enter.profileID names the target Profile and enter.pin is its entry PIN, checked by the switchProfile rule and attempt throttle (PROFILE_PIN_REQUIRED when the PIN is empty, PROFILE_PIN_INCORRECT when wrong, PROFILE_PIN_THROTTLED when the per-Profile, per-Device lane is backing off).",
		"A fixed session never changes Profile: switchProfile refuses it with FORBIDDEN \"fixed session cannot switch profiles\". A Device whose session is fixed enters another Profile through this route instead. Sessions made by enrolment are not fixed and keep switching in place.",
		"ownerID names the Profile on this server. It is random, set when the Profile is created, never changes and is never used again; a deleted Profile's ID is never given to another Profile, so a target that does not exist, including a deleted one, is PROFILE_NOT_FOUND.",
		"protocol is the offline-ownership level of the binary that made the session: 1 is this route and fixed sessions. Levels are cumulative. A server without the route answers 404.",
		"Protocol 2 (CORE-3619) adds the per-owner history token: offlineOwner answers ownerID and historyToken, reportPlayback takes eventID and expectedHistoryToken together and answers duplicate, and deleteMyEngagement takes expectedHistoryToken and answers the new historyToken. A stale token answers HISTORY_MISMATCH and writes nothing.",
		"Protocol 3 (CORE-3620) adds the per-owner pack generation: offlineOwner and deleteMyEngagement answer packGeneration, and a deletion replaces it. createOfflinePack takes clientKey and expectedPackGeneration; an old generation answers PACK_GENERATION_MISMATCH and builds nothing, a build admitted under it seals nothing, and the same clientKey on the same Device returns that build. offlinePacks entries carry deviceID and clientKey and list building and failed builds from create. revokeOfflinePack of an already revoked pack changes nothing, and of an unknown pack answers OFFLINE_PACK_NOT_FOUND.",
		"Protocol 3 (CORE-3620) also answers offlinePackList: the offlinePacks entries as items, with the packGeneration read in the same store transaction, so a deletion never falls between the list and its generation. A client that reconciles its packs reads offlinePackList; offlinePacks stays the bare list.",
		"A refusal answers the status and code listed for its reason, with the body {error, code, reason}. reason is the closed vocabulary listed here; growing it is a wire-contract change, and a client treats an unknown reason as a refusal with no finer meaning.",
	}
}
