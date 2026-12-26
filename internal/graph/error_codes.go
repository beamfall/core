package graph

import (
	"errors"
	"net/http"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// ErrorCode is the closed extensions.code vocabulary every GraphQL error
// carries (ARCHITECTURE §7). Clients branch on the code, never on the message.
// Growing the set is a wire-contract change.
type ErrorCode string

const (
	// ErrorCodeNotFound: the named thing does not exist or the caller cannot
	// see it. The §6 denial-of-existence rule makes the two indistinguishable,
	// so content outside the caller's scope always answers NOT_FOUND.
	ErrorCodeNotFound ErrorCode = "NOT_FOUND"
	// ErrorCodeForbidden: a role, tier, session-kind or Reveal gate refused an
	// authenticated caller. Never used for content the caller cannot see.
	ErrorCodeForbidden ErrorCode = "FORBIDDEN"
	// ErrorCodeUnauthenticated: no valid session or device credential.
	ErrorCodeUnauthenticated ErrorCode = "UNAUTHENTICATED"
	// ErrorCodeThrottled: attempt limiting refused the request; retry later.
	ErrorCodeThrottled ErrorCode = "THROTTLED"
	// ErrorCodeInvalid: the request or one of its arguments is malformed.
	ErrorCodeInvalid ErrorCode = "INVALID"
	// ErrorCodeConflict: the target's current state does not allow the
	// operation (already resolved, already provisioned, needs confirmation).
	ErrorCodeConflict ErrorCode = "CONFLICT"
	// ErrorCodeInternal: a server-side failure or a capability this server
	// does not provide. An unclassified failure carries the generic
	// "<field> unavailable" message and keeps its details in the log; a
	// capability the server lacks keeps its stable client message.
	ErrorCodeInternal ErrorCode = "INTERNAL"
)

// ErrorCodes returns the closed vocabulary in its documented order.
func ErrorCodes() []ErrorCode {
	return []ErrorCode{
		ErrorCodeNotFound,
		ErrorCodeForbidden,
		ErrorCodeUnauthenticated,
		ErrorCodeThrottled,
		ErrorCodeInvalid,
		ErrorCodeConflict,
		ErrorCodeInternal,
	}
}

// GraphQLErrorWire is the published shape of one entry in a GraphQL
// response's errors array; the wire contract reflects it.
type GraphQLErrorWire = graphError

type graphErrorExtensions struct {
	Code ErrorCode `json:"code"`
	// Reason refines Code where clients must act differently on refusals that
	// share one code (CORE-1551). Absent for most errors; see ErrorReasons.
	Reason ErrorReason `json:"reason,omitempty"`
}

// ErrorReason is the closed extensions.reason vocabulary. It refines an
// error's code where a client must tell refusals apart that share one code;
// clients branch on it, never on the message. Growing the set is a
// wire-contract change.
type ErrorReason string

const (
	// ErrorReasonRevealPINNotSet: the step-up needs a reveal PIN and this
	// Profile has none. Entering a PIN cannot help; the person sets one first.
	ErrorReasonRevealPINNotSet ErrorReason = "REVEAL_PIN_NOT_SET"
	// ErrorReasonRevealPINRequired: the step-up needs the Profile's reveal PIN
	// and the request carried none.
	ErrorReasonRevealPINRequired ErrorReason = "REVEAL_PIN_REQUIRED"
	// ErrorReasonRevealPINIncorrect: the request carried a reveal PIN that does
	// not match.
	ErrorReasonRevealPINIncorrect ErrorReason = "REVEAL_PIN_INCORRECT"
	// ErrorReasonProfileMismatch: the write named, in expectedProfileID, a
	// Profile the session is no longer bound to (CORE-2177). Nothing was
	// written; the client drops the write instead of retrying it.
	ErrorReasonProfileMismatch ErrorReason = "PROFILE_MISMATCH"
	// ErrorReasonAccessScheduleEnded: the request was refused only because the
	// session's managed Profile is outside its access schedule (CORE-2950). The
	// session stays valid; the client shows that access has ended for now
	// instead of signing out. The code is FORBIDDEN, never UNAUTHENTICATED.
	// It equals auth.DenialReasonAccessScheduleEnded, the value REST playback
	// and media transports carry in their denial-reason header.
	ErrorReasonAccessScheduleEnded ErrorReason = "ACCESS_SCHEDULE_ENDED"
	// ErrorReasonUpdateRequired: a player-bound Device Session connected without
	// declaring the player-display capability (ADR-0240 D2). Only playerBinding
	// may be read until the display client updates.
	ErrorReasonUpdateRequired ErrorReason = "UPDATE_REQUIRED"
	// ErrorReasonDisplayOffline: a controller commanded a player display whose
	// event stream is disconnected or has not sent a heartbeat within 60 s
	// (ADR-0240 D9).
	ErrorReasonDisplayOffline ErrorReason = "DISPLAY_OFFLINE"
	// ErrorReasonDisplayInParty: a controller sent a non-stop D4 command to a
	// player display that is currently joined to a party session (ADR-0240 D10).
	ErrorReasonDisplayInParty ErrorReason = "DISPLAY_IN_PARTY"
	// ErrorReasonHistoryMismatch: reportPlayback or deleteMyEngagement named,
	// in expectedHistoryToken, a history token that is not the owner's current
	// one: a deletion replaced it, or the Profile was deleted (CORE-3619, C6,
	// C7). Nothing was written; the client drops the events it names.
	ErrorReasonHistoryMismatch ErrorReason = "HISTORY_MISMATCH"
	// ErrorReasonReportRejected: reportPlayback was refused for a reason a
	// retry cannot change (unknown or hidden Media, an invalid argument). It
	// keeps the refusal's code; the client removes the one event it answers
	// (CORE-3619, C10).
	ErrorReasonReportRejected ErrorReason = "REPORT_REJECTED"
	// ErrorReasonPackGenerationMismatch: createOfflinePack named, in
	// expectedPackGeneration, a pack generation that is not the owner's
	// current one: a deletion removed the owner's packs and replaced it, or
	// the Profile was deleted (CORE-3620, C9). Nothing was built.
	ErrorReasonPackGenerationMismatch ErrorReason = "PACK_GENERATION_MISMATCH"
	// ErrorReasonOfflinePackNotFound: revokeOfflinePack named a pack or build
	// the caller does not have (CORE-3620, C9). The answer is final for that
	// pack.
	ErrorReasonOfflinePackNotFound ErrorReason = "OFFLINE_PACK_NOT_FOUND"
	// ErrorReasonQueueReplaceUnconfirmed: startStation or stationStart found
	// items in the queue and the request did not pass confirmReplace (CORE-2179).
	// Nothing changed; the client asks the person, then repeats the call with
	// confirmReplace=true.
	ErrorReasonQueueReplaceUnconfirmed ErrorReason = "QUEUE_REPLACE_UNCONFIRMED"
)

// ErrorReasons returns the closed reason vocabulary in its documented order.
func ErrorReasons() []ErrorReason {
	return []ErrorReason{
		ErrorReasonRevealPINNotSet,
		ErrorReasonRevealPINRequired,
		ErrorReasonRevealPINIncorrect,
		ErrorReasonProfileMismatch,
		ErrorReasonAccessScheduleEnded,
		ErrorReasonUpdateRequired,
		ErrorReasonDisplayOffline,
		ErrorReasonDisplayInParty,
		ErrorReasonHistoryMismatch,
		ErrorReasonReportRejected,
		ErrorReasonPackGenerationMismatch,
		ErrorReasonOfflinePackNotFound,
		ErrorReasonQueueReplaceUnconfirmed,
	}
}

// reasonedClientError is a clientError that also carries an extensions.reason.
// It unwraps to its clientError, so the code and message rules apply as usual.
type reasonedClientError struct {
	message clientError
	reason  ErrorReason
}

func (e reasonedClientError) Error() string { return string(e.message) }

func (e reasonedClientError) Unwrap() error { return e.message }

// errorReason returns err's extensions.reason, or "" when it carries none.
func errorReason(err error) ErrorReason {
	var re reasonedClientError
	if errors.As(err, &re) {
		return re.reason
	}
	return ""
}

// revealPINRefusal reports a reveal PIN mismatch with the reason that tells a
// missing PIN from a wrong one. VerifyRevealPIN answers ErrRevealPINMismatch
// for both, so the empty-PIN check decides.
func revealPINRefusal(message clientError, pin string) error {
	reason := ErrorReasonRevealPINIncorrect
	if pin == "" {
		reason = ErrorReasonRevealPINRequired
	}
	return reasonedClientError{message: message, reason: reason}
}

// accessScheduleEndedMessage is the client message of the access-schedule
// refusal. It names no window, so it discloses nothing about the schedule.
const accessScheduleEndedMessage = "access schedule ended"

// scopeRefusal maps a failed scope resolution to its HTTP status and error:
// the access-schedule refusal answers 403 FORBIDDEN with reason
// ACCESS_SCHEDULE_ENDED, every other failure 401 UNAUTHENTICATED "invalid
// session" exactly as before (CORE-2950).
func scopeRefusal(err error) (int, graphError) {
	if auth.AccessScheduleEnded(err) {
		refusal := newGraphError(ErrorCodeForbidden, accessScheduleEndedMessage)
		refusal.Extensions.Reason = ErrorReasonAccessScheduleEnded
		return http.StatusForbidden, refusal
	}
	if auth.AgentAccessRefused(err) {
		// The token's secret verified, so naming the setting that refuses its
		// tier tells the holder nothing new (CORE-4044).
		return http.StatusForbidden, newGraphError(ErrorCodeForbidden, err.Error())
	}
	return invalidSessionRefusal()
}

// invalidSessionRefusal is the generic credential refusal: 401
// UNAUTHENTICATED "invalid session", with no reason.
func invalidSessionRefusal() (int, graphError) {
	return http.StatusUnauthorized, newGraphError(ErrorCodeUnauthenticated, "invalid session")
}

func newGraphError(code ErrorCode, message string) graphError {
	return graphError{Message: message, Extensions: graphErrorExtensions{Code: code}}
}

// errorCode maps a failed field's error to its code: client-caused errors by
// their stable message, store validation errors to INVALID, everything else
// (logged and surfaced as "<field> unavailable") to INTERNAL.
func errorCode(err error) ErrorCode {
	var ce clientError
	var ve store.ValidationError
	switch {
	case errors.As(err, &ce):
		code, _ := ClientErrorCode(string(ce))
		return code
	case errors.As(err, &ve):
		// Store validation is a bad argument unless its exact message is
		// pinned below, e.g. "unknown library" answering NOT_FOUND (§6).
		if code, ok := clientErrorCodes[string(ve)]; ok {
			return code
		}
		// A record the argument names that is missing (e.g. "media not found").
		if strings.HasSuffix(string(ve), "not found") {
			return ErrorCodeNotFound
		}
		return ErrorCodeInvalid
	default:
		return ErrorCodeInternal
	}
}

// clientErrorCodes pins the client error messages no rule below classifies,
// or that a rule would classify wrongly. A message here wins over every rule.
var clientErrorCodes = map[string]ErrorCode{
	// CORE-3984 live-source settings. Messages name the field, never its value.
	"a live source library has no folders":                          ErrorCodeInvalid,
	"this library does not take a live source":                      ErrorCodeInvalid,
	"live source configuration could not be read":                   ErrorCodeInternal,
	"live source configuration could not be saved":                  ErrorCodeInternal,
	"library folder could not be created":                           ErrorCodeInternal,
	"groups has too many entries":                                   ErrorCodeInvalid,
	"groups has an entry that is too long or contains a line break": ErrorCodeInvalid,
	"headers has too many entries":                                  ErrorCodeInvalid,
	"headers has an invalid header name":                            ErrorCodeInvalid,
	"headers has an empty, too long or multi-line value":            ErrorCodeInvalid,
	"headers names a header more than once":                         ErrorCodeInvalid,
	"scraper declares no child listing":                             ErrorCodeInvalid,
	"a batch edit takes at most 500 items":                          ErrorCodeInvalid,
	"items is required":                                             ErrorCodeInvalid,
	"each item must be an object":                                   ErrorCodeInvalid,
	"at most 500 events per call":                                   ErrorCodeInvalid,
	"events must be a list":                                         ErrorCodeInvalid,
	"each event must be an object":                                  ErrorCodeInvalid,
	"no such level":                                                 ErrorCodeInvalid,
	"parentKey is forbidden at level 1":                             ErrorCodeInvalid,
	"parentKey was not returned by the previous level":              ErrorCodeInvalid,
	"parent row has no valid ordinal for this level":                ErrorCodeInvalid,
	"ordinal is not a row under parentKey":                          ErrorCodeInvalid,
	// §6 denial-of-existence: content the caller cannot see answers exactly
	// as content that does not exist.
	"cannot host a party for content you cannot see":                   ErrorCodeNotFound,
	"cannot join: this party's content is not visible to your profile": ErrorCodeNotFound,
	"no profile with that display name":                                ErrorCodeNotFound,
	// Also returned by the store as a ValidationError for a Library the
	// caller's filter hides or that does not exist.
	"unknown library":                              ErrorCodeNotFound,
	"unknown profile":                              ErrorCodeNotFound,
	"collection is shared read-only":               ErrorCodeForbidden,
	"only a private collection can be shared":      ErrorCodeInvalid,
	"a collection cannot be shared with its owner": ErrorCodeInvalid,
	// An uploaded artwork candidate whose original bytes were never kept or
	// were purged (CORE-2937): the client must upload the image again.
	"uploaded artwork is no longer available; upload it again": ErrorCodeNotFound,

	// "unknown <value>" for a closed vocabulary is a bad argument, not a
	// missing record. Resolvers re-wrap store and push validation text into a
	// clientError, so these are pinned here as well as by the store rules.
	"unknown push platform": ErrorCodeInvalid,
	// Two ways to order one relation row at once.
	"give sortOrder or position, not both": ErrorCodeInvalid,
	"media is not queued":                  ErrorCodeInvalid,
	"unknown artwork slot":                 ErrorCodeInvalid,
	"unknown delete scope":                 ErrorCodeInvalid,
	"unknown engagement kind":              ErrorCodeInvalid,
	"unknown family scope":                 ErrorCodeInvalid,
	// An admin token creating a Library on a server with no owner Profile (CORE-2921).
	"no owner Profile is designated to grant the library to":    ErrorCodeConflict,
	"plugin remote operation is disabled in offline mode":       ErrorCodeConflict,
	"plugin registry not found":                                 ErrorCodeNotFound,
	"plugin not found in enabled registries":                    ErrorCodeNotFound,
	"no prior plugin inventory snapshot available for rollback": ErrorCodeConflict,
	"plugin installation requires explicit confirmation":        ErrorCodeConflict,
	"plugin does not support this server's plugin SDK":          ErrorCodeConflict,
	"plugin artifact metadata does not match bundle":            ErrorCodeInvalid,
	"plugin artifact failed verification":                       ErrorCodeConflict,
	"plugin catalog failed integrity verification":              ErrorCodeConflict,
	"plugin revocation list failed integrity verification":      ErrorCodeConflict,
	"invalid plugin package":                                    ErrorCodeInvalid,
	"invalid plugin registry configuration":                     ErrorCodeInvalid,
	"invalid plugin registry URL":                               ErrorCodeInvalid,
	"invalid plugin registry public keys":                       ErrorCodeInvalid,
	"unknown importer":                                          ErrorCodeInvalid,
	"unknown lifecycle action":                                  ErrorCodeInvalid,
	"unknown lockable field":                                    ErrorCodeInvalid,
	"unknown or non-flippable capability":                       ErrorCodeInvalid,
	"unknown permission":                                        ErrorCodeInvalid,
	"unknown plugin action":                                     ErrorCodeInvalid,
	"unknown plugin config field":                               ErrorCodeInvalid,
	"unknown transport command":                                 ErrorCodeInvalid,

	"subscription was refreshed recently; try again later": ErrorCodeThrottled,

	"sequence must be a string of at most 32 characters": ErrorCodeInvalid,
	"index must be an integer from 0 to 2147483647":      ErrorCodeInvalid,

	"admin password rejected": ErrorCodeForbidden,
	// CORE-2992: Collection edits check authority in the handler.
	"manager role required":                                          ErrorCodeForbidden,
	"player display cannot run this operation":                       ErrorCodeForbidden,
	"a private collection requires a profile":                        ErrorCodeForbidden,
	"adult profile required to follow feeds":                         ErrorCodeForbidden,
	"the feed directory takes no credential on this server":          ErrorCodeInvalid,
	"key and secret are both required, or both empty to remove them": ErrorCodeInvalid,
	"adult profile required to preview feeds":                        ErrorCodeForbidden,
	"following feeds is turned off for this household":               ErrorCodeForbidden,
	"feed entry not found":                                           ErrorCodeNotFound,
	"adult profile or manager role required":                         ErrorCodeForbidden,
	"cannot change the current device role":                          ErrorCodeForbidden,
	"incorrect passphrase or recovery key":                           ErrorCodeForbidden,
	// Encrypted-library PIN unlock (CORE-3837).
	"PIN unlock throttled":                                           ErrorCodeThrottled,
	"no PIN is enrolled for this library":                            ErrorCodeConflict,
	"unlock with the passphrase once before using the PIN":           ErrorCodeConflict,
	"unlock the library before enrolling a PIN":                      ErrorCodeConflict,
	"a PIN needs a passphrase-mode library":                          ErrorCodeConflict,
	"passphrase or recoveryKey is required to enroll a PIN":          ErrorCodeInvalid,
	"incorrect PIN; the PIN was removed, unlock with the passphrase": ErrorCodeForbidden,
	"managed profiles require guardian or operator data delete":      ErrorCodeForbidden,
	"This item is locked.":                                           ErrorCodeForbidden,
	"not a member of this group":                                     ErrorCodeForbidden,
	"the group shows no slides":                                      ErrorCodeConflict,
	"not a member of this party":                                     ErrorCodeForbidden,
	"not the party host":                                             ErrorCodeForbidden,
	"this party has no lead":                                         ErrorCodeInvalid,
	"only the lead reports to this party":                            ErrorCodeForbidden,
	// CORE-0531: create and accept are home-network only, and a party moves
	// only to Media every member can see.
	"Watch Party is available on your home network only":               ErrorCodeForbidden,
	"cannot play this in the party: it is not visible to every member": ErrorCodeForbidden,
	"only a managed profile can request access to a locked item":       ErrorCodeForbidden,
	"only a managed profile can request an extension":                  ErrorCodeForbidden,
	"only an adult profile can resolve an access request":              ErrorCodeForbidden,
	"only an adult profile can respond to an extension request":        ErrorCodeForbidden,
	"only an adult profile can revoke an access grant":                 ErrorCodeForbidden,
	"only an adult profile can view managed live sessions":             ErrorCodeForbidden,
	"command not permitted for managed session":                        ErrorCodeForbidden,
	"forbidden":                              ErrorCodeForbidden,
	"worker is not installed on this server": ErrorCodeConflict,
	"manager access required to edit default Home template": ErrorCodeForbidden,
	// CORE-2725: a compatibility integration key binds an enabled adult Profile.
	"only an enabled adult profile can hold an integration key": ErrorCodeForbidden,
	"profile PIN required":                                           ErrorCodeForbidden,
	"profile has no reveal path":                                     ErrorCodeForbidden,
	"profile is disabled":                                            ErrorCodeForbidden,
	"reveal PIN mismatch":                                            ErrorCodeForbidden,
	"reveal PIN must be set before exporting your data":              ErrorCodeForbidden,
	"session not controllable":                                       ErrorCodeForbidden,
	"retry the offline pack build from the device that requested it": ErrorCodeForbidden,
	"offline pack not servable":                                      ErrorCodeForbidden,
	"unknown offline pack item":                                      ErrorCodeNotFound,
	"partOrdinal must be a nonnegative integer":                      ErrorCodeInvalid,
	"update required":                                                ErrorCodeForbidden,
	"walk-up browsing is disabled":                                   ErrorCodeForbidden,
	"bound player device cannot switch profiles":                     ErrorCodeForbidden,
	"fixed session cannot switch profiles":                           ErrorCodeForbidden,
	"player display cannot list profiles":                            ErrorCodeForbidden,
	"player display cannot modify profile settings":                  ErrorCodeForbidden,
	"player display cannot register a stage screen":                  ErrorCodeForbidden,
	"player display cannot host a party":                             ErrorCodeForbidden,
	"screen cannot play the current entry":                           ErrorCodeForbidden,
	"target profile must be kind player":                             ErrorCodeInvalid,
	"controllers apply to player profiles only":                      ErrorCodeInvalid,
	"player profile cannot be a controller":                          ErrorCodeInvalid,
	"profile cannot be in both include and exclude lists":            ErrorCodeInvalid,
	"display cannot play this media":                                 ErrorCodeForbidden,
	"player profile kind cannot be changed":                          ErrorCodeInvalid,
	"profile kind cannot be changed to player":                       ErrorCodeInvalid,
	"walk-up applies to player profiles only":                        ErrorCodeInvalid,
	"device is revoked":                                              ErrorCodeInvalid,

	"device revoked":  ErrorCodeUnauthenticated,
	"invalid session": ErrorCodeUnauthenticated,

	"access request already resolved":                ErrorCodeConflict,
	"display offline":                                ErrorCodeConflict,
	"display in party":                               ErrorCodeConflict,
	"display already in a party":                     ErrorCodeConflict,
	"commandID already used for a different command": ErrorCodeConflict,
	"identification request ID was already used for a different identification":                    ErrorCodeConflict,
	"follow the subscription first":                                                                ErrorCodeConflict, // CORE-2958
	"no backup key is waiting to be saved":                                                         ErrorCodeConflict,
	"the backup key changed; reveal it again":                                                      ErrorCodeConflict,
	"encrypted library is already provisioned":                                                     ErrorCodeConflict,
	"this item was merged into another item as a Version; undo the merge to split it back":         ErrorCodeConflict,
	"an item in this batch was later merged into another item as a Version; undo that merge first": ErrorCodeConflict,
	"job is not terminal": ErrorCodeConflict,
	"job is terminal":     ErrorCodeConflict,
	"This workflow is disabled in Server → Optional features.":                                                ErrorCodeConflict,
	"no identification to refresh; use Fix Match first":                                                       ErrorCodeConflict,
	"extension request already resolved":                                                                      ErrorCodeConflict,
	"library is already provisioned":                                                                          ErrorCodeConflict,
	"library is not provisioned":                                                                              ErrorCodeConflict,
	"library must be unsealed before rewrap":                                                                  ErrorCodeConflict,
	"no runnable job":                                                                                         ErrorCodeConflict,
	"offline pack is still building":                                                                          ErrorCodeConflict,
	"another offline pack build for the same selection is running; retry when it finishes":                    ErrorCodeConflict,
	"the previous offline pack build is still finishing; retry shortly":                                       ErrorCodeConflict,
	"artwork changed while the pick was prepared; try again":                                                  ErrorCodeConflict, // CORE-3748
	"the Fix Match plan is stale; plan it again":                                                              ErrorCodeConflict,
	"a Fix Match plan is required when locked fields, relations, artwork, or ordinal must be kept or cleared": ErrorCodeConflict,
	"the Fix Match exceeds 1024 changes":                                                                      ErrorCodeInvalid,
	"identification exceeds 1024 changes":                                                                     ErrorCodeInvalid,
	"planToken is not a Fix Match plan token":                                                                 ErrorCodeInvalid,
	"decide keep or clear exactly once for every planned field":                                               ErrorCodeInvalid,
	"queue has items; pass confirmReplace to replace it":                                                      ErrorCodeConflict,
	"eventID and expectedHistoryToken must be sent together":                                                  ErrorCodeInvalid,   // CORE-3619
	"eventID is too long":                                                                                     ErrorCodeInvalid,   // CORE-3619
	"eventID must be printable ASCII without spaces":                                                          ErrorCodeInvalid,   // CORE-3619
	"a player-bound report cannot name a history token":                                                       ErrorCodeInvalid,   // CORE-3619
	"offline owner not found":                                                                                 ErrorCodeNotFound,  // CORE-3619
	"offline ownership needs a Profile session":                                                               ErrorCodeForbidden, // CORE-3619
	"history token does not match":                                                                            ErrorCodeConflict,  // CORE-3619
	"pack generation does not match":                                                                          ErrorCodeConflict,  // CORE-3620
	"offline pack not found":                                                                                  ErrorCodeNotFound,  // CORE-3620
	"offline pack target has no available media":                                                              ErrorCodeNotFound,  // CORE-4173
	"clientKey is too long":                                                                                   ErrorCodeInvalid,   // CORE-3620
	"offline report has no Device or session":                                                                 ErrorCodeInvalid,   // CORE-3619
	"the Profile's history was deleted":                                                                       ErrorCodeConflict,  // CORE-3619
	"the session is bound to another profile":                                                                 ErrorCodeConflict,
	"session has no active playback":                                                                          ErrorCodeConflict,
	"scan preview token was already used":                                                                     ErrorCodeConflict,
	"scan preview token has expired":                                                                          ErrorCodeConflict,
	"planHash not found or expired; re-run filePlanPreview":                                                   ErrorCodeConflict,
	"libraryID does not match previewed plan":                                                                 ErrorCodeConflict,
	"collisionPolicy changed since preview; re-run filePlanPreview":                                           ErrorCodeConflict,
	"sonic analysis is not available on this server":                                                          ErrorCodeConflict,
	"seeding from a folder is not available on this server":                                                   ErrorCodeConflict,
	"no pending seed folder at that path":                                                                     ErrorCodeNotFound,
	"scan preview is stale because the library changed":                                                       ErrorCodeConflict,
	"live page cursor is invalid or stale; restart from the first page":                                       ErrorCodeConflict,
	"watch party join code expired":                                                                           ErrorCodeConflict,

	"offline pack job did not produce a pack":    ErrorCodeInternal,
	"playback rendition cache is not configured": ErrorCodeInternal,
	"scraper credential could not be disabled":   ErrorCodeInternal,
	"scraper credential could not be saved":      ErrorCodeInternal,

	"a grant cannot bind both a Profile and all Libraries":     ErrorCodeInvalid,
	"display name is ambiguous":                                ErrorCodeInvalid,
	"importer does not support the requested data category":    ErrorCodeInvalid,
	"libraryIcon cannot be combined with other console config": ErrorCodeInvalid,
	"library has no roots":                                     ErrorCodeInvalid,
	"library is not flagged encrypted":                         ErrorCodeInvalid,
	"media does not belong to the subscription library":        ErrorCodeInvalid,
	"no console config to update":                              ErrorCodeInvalid,
	"no profile settings to update":                            ErrorCodeInvalid,
	"no transcode config to update":                            ErrorCodeInvalid,
	"not a date":                                               ErrorCodeInvalid,
	"not a flag":                                               ErrorCodeInvalid,
	"not a migration job":                                      ErrorCodeInvalid,
	"original quality is limited to 4 GiB per item; choose high, medium or low quality": ErrorCodeInvalid,
	"this item has several files; update the app to download it":                        ErrorCodeInvalid,
	"not a number": ErrorCodeInvalid,
	"permission is not declared by the active plugin manifest":               ErrorCodeInvalid,
	"pre-authorization applies to managed profiles only":                     ErrorCodeInvalid,
	"required plugin config field cannot be cleared":                         ErrorCodeInvalid,
	"scan root is not a folder":                                              ErrorCodeInvalid,
	"unsupported query":                                                      ErrorCodeInvalid,
	"ifVersion is too long":                                                  ErrorCodeInvalid,
	"libraryID is too long":                                                  ErrorCodeInvalid,
	"live page accumulation limit reached; narrow the time or source window": ErrorCodeInvalid,
	"live page accumulation limit reached; restart with a narrower request":  ErrorCodeInvalid,
	"live page item exceeds the response byte limit":                         ErrorCodeInvalid,
	"liveSourceIDs contains an invalid ID":                                   ErrorCodeInvalid,
	"playback stall diagnosis is off":                                        ErrorCodeConflict,
	"item reports are not available for this library":                        ErrorCodeConflict,
	"party is not available for this Library":                                ErrorCodeConflict,
}

type clientErrorRule struct {
	code     ErrorCode
	prefix   string
	suffix   string
	contains string
}

func (r clientErrorRule) matches(message string) bool {
	return strings.HasPrefix(message, r.prefix) &&
		strings.HasSuffix(message, r.suffix) &&
		strings.Contains(message, r.contains)
}

// clientErrorRules classify the regular message families, first match wins.
// Only the INVALID families below match dynamic messages built at runtime.
var clientErrorRules = []clientErrorRule{
	{code: ErrorCodeThrottled, suffix: " throttled"},
	// "incorrect PIN; N attempts remaining" (CORE-3837).
	{code: ErrorCodeForbidden, prefix: "incorrect PIN; "},
	{code: ErrorCodeNotFound, suffix: "not found"},
	// An unknown field in the query text is a malformed request.
	{code: ErrorCodeInvalid, prefix: "unknown top-level field"},
	// An argument, input field or nested field the server does not declare
	// (CORE-2878).
	{code: ErrorCodeInvalid, prefix: "undeclared "},
	// The createApiKey resolver re-wraps the store's validation text.
	{code: ErrorCodeInvalid, prefix: "unknown API scope"},
	{code: ErrorCodeNotFound, prefix: "unknown "},
	{code: ErrorCodeForbidden, prefix: "a session "},
	{code: ErrorCodeForbidden, prefix: "a profile session "},
	{code: ErrorCodeForbidden, prefix: "a profile is required"},
	{code: ErrorCodeForbidden, prefix: "an enrolled device session "},
	{code: ErrorCodeForbidden, prefix: "adult profile required to "},
	{code: ErrorCodeForbidden, prefix: "reveal required to "},
	{code: ErrorCodeForbidden, prefix: "reveal PIN required to "},
	{code: ErrorCodeForbidden, prefix: "permission ", suffix: " is not approved"},
	// A Library health dimension the Library's plugin cannot check (CORE-2383).
	{code: ErrorCodeConflict, suffix: " is not applicable to this library"},
	// An installed plugin built for an incompatible plugin SDK (CORE-2837).
	{code: ErrorCodeConflict, prefix: "plugin does not support this server's plugin SDK: "},
	// A feed probe failure carries only its failure class (CORE-2953).
	{code: ErrorCodeInvalid, prefix: "feed could not be read: "},
	{code: ErrorCodeInvalid, prefix: "library setup refused: "},
	// A build that produced no pack names its closed failure code (CORE-3598).
	{code: ErrorCodeInternal, prefix: offlinePackBuildFailedPrefix},
	{code: ErrorCodeInvalid, suffix: " required"},
	{code: ErrorCodeInvalid, contains: " is required "},
	{code: ErrorCodeInvalid, contains: " are required "},
	{code: ErrorCodeInvalid, contains: " must "},
	{code: ErrorCodeInvalid, contains: " requires "},
	{code: ErrorCodeInvalid, contains: " needs "},
	{code: ErrorCodeInvalid, contains: " is not a supported "},
	{code: ErrorCodeInvalid, suffix: " is not valid JSON"},
	{code: ErrorCodeInvalid, prefix: "invalid "},
	{code: ErrorCodeInvalid, prefix: "too many "},
	{code: ErrorCodeInvalid, prefix: "duplicate "},
	{code: ErrorCodeInvalid, contains: " exceeds maximum of "},
	{code: ErrorCodeInvalid, suffix: " cannot be empty"},
	{code: ErrorCodeInvalid, contains: " is not on the plugin's certification scale"},
	{code: ErrorCodeInvalid, prefix: "field ", contains: " is not "},
	{code: ErrorCodeInvalid, prefix: "field ", suffix: " has an unknown type"},
	{code: ErrorCodeInvalid, prefix: "conflicting selections for response key "},
	{code: ErrorCodeInvalid, prefix: "filters["},
	// A capability or dependency this server lacks. Anchored on the message's
	// end and checked last, so a request value quoted into an INVALID message
	// (e.g. ceiling "unavailable") never reads as a server failure.
	{code: ErrorCodeInternal, suffix: " unavailable"},
	{code: ErrorCodeInternal, suffix: " unavailable on this server"},
}

// ClientErrorCode is the one mapping from a client error's stable message to
// its code: the exact table first, then the family rules. mapped is false when
// neither covers the message; the code is then INVALID, because a client error
// is by definition caused by the request. The conformance suite fails on any
// unmapped message it can see in source.
func ClientErrorCode(message string) (code ErrorCode, mapped bool) {
	if code, ok := clientErrorCodes[message]; ok {
		return code, true
	}
	for _, rule := range clientErrorRules {
		if rule.matches(message) {
			return rule.code, true
		}
	}
	return ErrorCodeInvalid, false
}
