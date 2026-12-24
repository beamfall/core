package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// Guest links (CORE-5112). The admin routes create, list and stop links. The
// guest routes are the only ones that read a guest credential, from its own
// header, and each one resolves it against the link afresh.

const (
	guestOpenAttemptAction = "guest_link.open"
	guestLogAttemptPrefix  = "guest_link.log:"
	// guestLinkTokenPrefix starts the address secret, so it can never be
	// mistaken for the guest credential.
	guestLinkTokenPrefix = "g"
	guestLinkPagePath    = "/web/guest/"
	guestPlayLogInterval = 10 * time.Minute
)

// Behind a relay every guest has one address, so a link's attempts share one
// lane whoever makes them. The address is unguessable, which keeps a stranger
// from locking a link they were never sent. The long window keeps slow guessing
// at the longest delay, and the right password resets it. A lane reads back 24
// hours, so the window must stay well under half of that.
var guestOpenBackoff = store.AuthBackoff{
	Window: 6 * time.Hour, FreeAttempts: 10, BaseDelay: 2 * time.Second, MaxDelay: 10 * time.Minute,
}

// Attempts on addresses this server never issued pass this shared lane first.
// Once it locks they write nothing and hash nothing, so a flood of made-up
// addresses can neither fill the database nor keep the hash slots busy.
var guestUnknownBackoff = store.AuthBackoff{
	Window: time.Minute, FreeAttempts: 60, BaseDelay: time.Second, MaxDelay: 30 * time.Second,
}

// Activity rows a guest can cause are permanent, so past this many of one kind
// a link adds only an occasional row. The requests themselves still go through.
var guestLogBackoff = store.AuthBackoff{
	Window: time.Hour, FreeAttempts: 120, BaseDelay: time.Minute, MaxDelay: 10 * time.Minute,
}

// guestCheckWait is how long an open waits for the checks ahead of it.
const guestCheckWait = 5 * time.Second

// guestCheckQueue lets each address run one password check at a time, in order
// of arrival, so opens of one link cannot take every hash slot.
type guestCheckQueue struct {
	mu    sync.Mutex
	turns map[string]*guestCheckTurn
}

type guestCheckTurn struct {
	slot  chan struct{}
	users int
}

// enter waits for the address's turn. It reports false when none came in time;
// otherwise the caller must call leave.
func (q *guestCheckQueue) enter(ctx context.Context, key string, wait time.Duration) (leave func(), ok bool) {
	q.mu.Lock()
	if q.turns == nil {
		q.turns = map[string]*guestCheckTurn{}
	}
	turn := q.turns[key]
	if turn == nil {
		turn = &guestCheckTurn{slot: make(chan struct{}, 1)}
		q.turns[key] = turn
	}
	turn.users++
	q.mu.Unlock()
	forget := func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if turn.users--; turn.users == 0 {
			delete(q.turns, key)
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case turn.slot <- struct{}{}:
		return func() { <-turn.slot; forget() }, true
	case <-timer.C:
	case <-ctx.Done():
	}
	forget()
	return nil, false
}

// GuestLinkStore is the store seam of the guest-link routes.
type GuestLinkStore interface {
	CreateGuestLink(ctx context.Context, input store.GuestLinkInput, now time.Time) (store.GuestLink, error)
	GuestLinks(ctx context.Context, filter store.LibraryFilter, now time.Time) ([]store.GuestLink, error)
	StopGuestLink(ctx context.Context, id string, filter store.LibraryFilter, now time.Time) (store.GuestLink, []store.SessionID, error)
	GuestLinkAdmits(ctx context.Context, tokenHash string, now time.Time) (bool, error)
	GuestCredentialIssued(ctx context.Context, secretHash string) (bool, error)
	GuestLinkIssued(ctx context.Context, tokenHash string) (bool, error)
	OpenGuestLink(ctx context.Context, tokenHash, password, secretHash string, now time.Time) (store.GuestLink, store.GuestSession, error)
	GuestTarget(link store.GuestLink) store.ItemTarget
	GuestItems(ctx context.Context, target store.ItemTarget, filter store.LibraryFilter) ([]store.GuestItem, error)
	GuestTargetHolds(ctx context.Context, target store.ItemTarget, mediaID store.MediaID, filter store.LibraryFilter) (bool, error)
	ClaimGuestPlace(ctx context.Context, session store.GuestSession, mediaID store.MediaID, now time.Time) error
	TouchGuestPlace(ctx context.Context, id store.SessionID, mediaID store.MediaID, now time.Time) (store.GuestSession, error)
	ReleaseGuestPlace(ctx context.Context, id store.SessionID, mediaID store.MediaID) error
	TouchStreamTokenActivity(ctx context.Context, sessionID store.SessionID, profileID store.ProfileID, mediaID store.MediaID, now time.Time) error
	EndPlayback(ctx context.Context, sessionID store.SessionID, mediaID store.MediaID) error
	ReserveAuthAttempt(ctx context.Context, action string, keys []string, now time.Time, policy store.AuthBackoff) (store.AuthAttemptReservation, time.Time, error)
	RecordAuthAttempt(ctx context.Context, attempt store.AuthAttempt) error
	AppendActivity(ctx context.Context, entry store.ActivityEntry) error
}

// GuestLinkConfig wires the guest-link routes.
type GuestLinkConfig struct {
	Store GuestLinkStore
	// TerminateSession aborts a guest session's transcodes; nil skips it.
	TerminateSession func(store.SessionID) int
	// TerminatePlayback aborts the transcodes of one item; nil skips it.
	TerminatePlayback func(store.SessionID, store.MediaID) int
	Now               func() time.Time
}

// SetGuestLinks wires the guest-link routes; unwired, they answer 503.
func (s *Server) SetGuestLinks(cfg GuestLinkConfig) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s.guestLinks = cfg
}

type guestLinkView struct {
	ID         string `json:"id"`
	TargetKind string `json:"targetKind"`
	TargetID   string `json:"targetID"`
	Title      string `json:"title"`
	CreatedAt  string `json:"createdAt"`
	ExpiresAt  string `json:"expiresAt"`
	StoppedAt  string `json:"stoppedAt,omitempty"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
	State      string `json:"state"`
	MaxViewers int    `json:"maxViewers"`
	Watching   int    `json:"watching"`
}

func guestTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func guestTarget(link store.GuestLink) (kind, id string) {
	if link.EntityID != "" {
		return store.ItemTargetEntity, string(link.EntityID)
	}
	return store.ItemTargetMedia, string(link.MediaID)
}

func newGuestLinkView(link store.GuestLink, now time.Time) guestLinkView {
	kind, id := guestTarget(link)
	state := "active"
	switch {
	case !link.StoppedAt.IsZero():
		state = "stopped"
	case !now.Before(link.ExpiresAt):
		state = "expired"
	}
	return guestLinkView{
		ID: link.ID, TargetKind: kind, TargetID: id, Title: link.Title,
		CreatedAt: guestTime(link.CreatedAt), ExpiresAt: guestTime(link.ExpiresAt),
		StoppedAt: guestTime(link.StoppedAt), LastUsedAt: guestTime(link.LastUsedAt),
		State: state, MaxViewers: link.MaxViewers, Watching: link.Watching,
	}
}

func (s *Server) guestLinksReady(w http.ResponseWriter, r *http.Request) bool {
	// These answers carry a credential or a private view; never cache them.
	w.Header().Set("Cache-Control", "no-store")
	if s.guestLinks.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, "guest links unavailable")
		return false
	}
	return true
}

func decodeGuestBody(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		writeDecodeError(w, r, err)
		return false
	}
	return true
}

// logGuestLink records one admin-visible action. scope is zero for a guest.
func (s *Server) logGuestLink(r *http.Request, action string, link store.GuestLink, scope auth.Scope, mediaID store.MediaID) {
	kind, id := guestTarget(link)
	if mediaID != "" {
		kind, id = store.ItemTargetMedia, string(mediaID)
	}
	if err := s.guestLinks.Store.AppendActivity(r.Context(), store.ActivityEntry{
		OccurredAt: s.guestLinks.Now().UTC(), Action: action, SessionID: scope.SessionID, DeviceID: scope.DeviceID,
		ProfileID: scope.ProfileID, TargetType: kind, TargetID: id, LibraryID: link.LibraryID,
	}); err != nil {
		logRequestFailure(r.Context(), r, http.StatusOK, "guest link activity not recorded", err)
	}
}

// logGuestAction records what a guest did, within guestLogBackoff.
func (s *Server) logGuestAction(r *http.Request, action string, link store.GuestLink, mediaID store.MediaID) {
	_, quietUntil, err := s.guestLinks.Store.ReserveAuthAttempt(r.Context(), guestLogAttemptPrefix+action, []string{"guest-link:" + link.ID}, s.guestLinks.Now().UTC(), guestLogBackoff)
	if err != nil {
		logRequestFailure(r.Context(), r, http.StatusOK, "guest link activity not counted", err)
	}
	if quietUntil.IsZero() {
		s.logGuestLink(r, action, link, auth.Scope{}, mediaID)
	}
}

// requireGuestLinkAdmin admits a current Admin Session only: no API token, no
// developer key, no integration session.
func (s *Server) requireGuestLinkAdmin(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return auth.Scope{}, false
	}
	if scope.SessionID == "" || scope.APITokenID != "" || scope.APIKeyID != "" || scope.DeviceRole != store.DeviceRoleManager || !scope.Admin {
		writeError(w, r, http.StatusForbidden, "admin manager session required")
		return auth.Scope{}, false
	}
	return scope, true
}

func (s *Server) guestLinkList(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.requireGuestLinkAdmin(w, r)
	if !ok || !s.guestLinksReady(w, r) {
		return
	}
	now := s.guestLinks.Now().UTC()
	filter := scope.LibraryFilter()
	links, err := s.guestLinks.Store.GuestLinks(r.Context(), filter, now)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest links unavailable", err)
		return
	}
	views := make([]guestLinkView, 0, len(links))
	for _, link := range links {
		views = append(views, newGuestLinkView(link, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": views})
}

func (s *Server) guestLinkCreate(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.requireGuestLinkAdmin(w, r)
	if !ok || !s.guestLinksReady(w, r) || rejectPublicPlainHTTPWebCredentials(w, r) {
		return
	}
	var req struct {
		MediaID        store.MediaID  `json:"mediaID"`
		EntityID       store.EntityID `json:"entityID"`
		Password       string         `json:"password"`
		ExpiresInHours *int           `json:"expiresInHours"`
		MaxViewers     *int           `json:"maxViewers"`
	}
	if !decodeGuestBody(w, r, &req) {
		return
	}
	input := store.GuestLinkInput{
		MediaID: req.MediaID, EntityID: req.EntityID, Password: req.Password, CreatedBy: scope.ProfileID,
		Lifetime: store.GuestLinkDefaultLifetime, MaxViewers: 1, Filter: scope.LibraryFilter(),
	}
	if req.ExpiresInHours != nil {
		// Bounded before the multiplication, which could otherwise overflow.
		hours := min(max(*req.ExpiresInHours, 0), int(store.GuestLinkMaxLifetime/time.Hour)+1)
		input.Lifetime = max(time.Duration(hours)*time.Hour, time.Nanosecond)
	}
	if req.MaxViewers != nil {
		input.MaxViewers = max(*req.MaxViewers, -1)
		if input.MaxViewers == 0 {
			input.MaxViewers = -1
		}
	}
	token, hash, err := store.NewGuestSecret(guestLinkTokenPrefix)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link not created", err)
		return
	}
	input.TokenHash = hash
	link, err := s.guestLinks.Store.CreateGuestLink(r.Context(), input, s.guestLinks.Now().UTC())
	var validation store.ValidationError
	switch {
	case errors.As(err, &validation):
		writeError(w, r, http.StatusBadRequest, validation.Error())
		return
	case store.IsEntityNotFound(err):
		writeError(w, r, http.StatusNotFound, "item not found")
		return
	case errors.Is(err, store.ErrCredentialKDFBusy):
		writeError(w, r, http.StatusServiceUnavailable, "server busy, try again")
		return
	case err != nil:
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link not created", err)
		return
	}
	s.logGuestLink(r, store.ActivityGuestLinkCreate, link, scope, "")
	page := guestLinkPagePath + url.PathEscape(token)
	if base := baseURLFromRequest(r); base != nil {
		page = base.Path + page
	}
	writeJSON(w, http.StatusOK, map[string]any{"link": newGuestLinkView(link, s.guestLinks.Now().UTC()), "path": page})
}

func (s *Server) guestLinkStop(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.requireGuestLinkAdmin(w, r)
	if !ok || !s.guestLinksReady(w, r) {
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if !decodeGuestBody(w, r, &req) {
		return
	}
	now := s.guestLinks.Now().UTC()
	link, sessions, err := s.guestLinks.Store.StopGuestLink(r.Context(), req.ID, scope.LibraryFilter(), now)
	if errors.Is(err, store.ErrGuestLinkNotFound) {
		writeError(w, r, http.StatusNotFound, store.ErrGuestLinkNotFound.Error())
		return
	}
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link not stopped", err)
		return
	}
	// Later requests already fail and responses in progress recheck the link;
	// this also frees the transcoders at once.
	if s.guestLinks.TerminateSession != nil {
		for _, session := range sessions {
			s.guestLinks.TerminateSession(session)
		}
	}
	s.logGuestLink(r, store.ActivityGuestLinkStop, link, scope, "")
	writeJSON(w, http.StatusOK, map[string]any{"link": newGuestLinkView(link, now)})
}

func (s *Server) guestOpen(w http.ResponseWriter, r *http.Request) {
	if !s.guestLinksReady(w, r) || rejectPublicPlainHTTPWebCredentials(w, r) {
		return
	}
	var req struct {
		Link     string `json:"link"`
		Password string `json:"password"`
	}
	if !decodeGuestBody(w, r, &req) {
		return
	}
	links, now := s.guestLinks.Store, s.guestLinks.Now().UTC()
	hash := store.GuestSecretHash(req.Link)
	issued, err := links.GuestLinkIssued(r.Context(), hash)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link unavailable", err)
		return
	}
	if !issued {
		_, floodedUntil, err := links.ReserveAuthAttempt(r.Context(), guestOpenAttemptAction, []string{"guest-link:unknown"}, now, guestUnknownBackoff)
		if err != nil {
			writeErrorCause(w, r, http.StatusInternalServerError, "guest link unavailable", err)
			return
		}
		if !floodedUntil.IsZero() {
			writeError(w, r, http.StatusUnauthorized, store.ErrGuestLinkRefused.Error())
			return
		}
	}
	// Every issued address locks alike, so the wait does not tell a live link from an
	// ended one. The attempt counts before the password is checked, so parallel
	// guesses cannot outrun the limit.
	key := "guest-link:" + hash
	leave, ok := s.guestChecks.enter(r.Context(), key, guestCheckWait)
	if !ok {
		writeError(w, r, http.StatusServiceUnavailable, "server busy, try again")
		return
	}
	defer leave()
	now = s.guestLinks.Now().UTC()
	_, lockedUntil, err := links.ReserveAuthAttempt(r.Context(), guestOpenAttemptAction, []string{key}, now, guestOpenBackoff)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link unavailable", err)
		return
	}
	if !lockedUntil.IsZero() {
		writePartyRateLimited(w, r, now, lockedUntil)
		return
	}
	secret, secretHash, err := store.NewGuestSecret(store.GuestCredentialPrefix)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link unavailable", err)
		return
	}
	link, _, err := links.OpenGuestLink(r.Context(), hash, req.Password, secretHash, now)
	switch {
	case errors.Is(err, store.ErrGuestLinkRefused):
		if link.ID != "" {
			s.logGuestAction(r, store.ActivityGuestLinkRefuse, link, "")
		}
		writeError(w, r, http.StatusUnauthorized, store.ErrGuestLinkRefused.Error())
		return
	case errors.Is(err, store.ErrCredentialKDFBusy):
		writeError(w, r, http.StatusServiceUnavailable, "server busy, try again")
		return
	case err != nil:
		writeErrorCause(w, r, http.StatusInternalServerError, "guest link unavailable", err)
		return
	}
	if err := links.RecordAuthAttempt(r.Context(), store.AuthAttempt{OccurredAt: now, Action: guestOpenAttemptAction, Key: key, Success: true}); err != nil {
		logRequestFailure(r.Context(), r, http.StatusOK, "guest link success not recorded", err)
	}
	s.logGuestAction(r, store.ActivityGuestLinkOpen, link, "")
	writeJSON(w, http.StatusOK, map[string]string{"token": secret, "expiresAt": guestTime(link.ExpiresAt)})
}

// guestSession resolves the guest credential, writing the refusal itself.
func (s *Server) guestSession(w http.ResponseWriter, r *http.Request) (store.GuestSession, bool) {
	if !s.guestLinksReady(w, r) {
		return store.GuestSession{}, false
	}
	session, err := s.auth.GuestFromRequest(r.Context(), r)
	if err != nil {
		writeGuestError(w, r, err)
		return store.GuestSession{}, false
	}
	return session, true
}

func writeGuestError(w http.ResponseWriter, r *http.Request, err error) {
	var validation store.ValidationError
	switch {
	case errors.Is(err, store.ErrGuestSessionEnded):
		writeError(w, r, http.StatusUnauthorized, store.ErrGuestSessionEnded.Error())
	case errors.Is(err, store.ErrGuestLinkInUse):
		writeError(w, r, http.StatusConflict, store.ErrGuestLinkInUse.Error())
	case errors.Is(err, store.ErrGuestMediaRefused), errors.Is(err, store.ErrGuestItemGone), store.IsEntityNotFound(err), errors.As(err, &validation):
		writeError(w, r, http.StatusNotFound, store.ErrGuestMediaRefused.Error())
	default:
		writeErrorCause(w, r, http.StatusInternalServerError, "guest request failed", err)
	}
}

type guestItemView struct {
	MediaID         string `json:"mediaID"`
	Title           string `json:"title"`
	Group           string `json:"group,omitempty"`
	Ordinal         *int64 `json:"ordinal,omitempty"`
	DurationSeconds int    `json:"durationSeconds"`
	MediaClass      string `json:"mediaClass"`
}

func (s *Server) guestView(w http.ResponseWriter, r *http.Request) {
	session, ok := s.guestSession(w, r)
	if !ok {
		return
	}
	items, err := s.guestLinks.Store.GuestItems(r.Context(), s.guestLinks.Store.GuestTarget(session.Link), session.Filter())
	if err != nil {
		writeGuestError(w, r, err)
		return
	}
	now := s.guestLinks.Now().UTC()
	views := make([]guestItemView, 0, len(items))
	for _, item := range items {
		if !session.Admits(item.Media.ID, now) {
			continue
		}
		view := guestItemView{
			MediaID: string(item.Media.ID), Title: item.Media.Title, Group: item.Group,
			DurationSeconds: item.Media.DurationSeconds, MediaClass: string(item.Media.Class),
		}
		if item.HasOrdinal {
			view.Ordinal = &item.Ordinal
		}
		views = append(views, view)
	}
	kind, _ := guestTarget(session.Link)
	writeJSON(w, http.StatusOK, map[string]any{
		"title": session.Link.Title, "kind": kind, "expiresAt": guestTime(session.Link.ExpiresAt), "items": views,
	})
}

// guestHolds checks that mediaID is part of the shared item and still allowed.
func (s *Server) guestHolds(r *http.Request, session store.GuestSession, mediaID store.MediaID) error {
	if !session.Admits(mediaID, s.guestLinks.Now().UTC()) {
		return store.ErrGuestMediaRefused
	}
	holds, err := s.guestLinks.Store.GuestTargetHolds(r.Context(), s.guestLinks.Store.GuestTarget(session.Link), mediaID, session.Filter())
	if err == nil && !holds {
		err = store.ErrGuestMediaRefused
	}
	return err
}

func (s *Server) guestPlaybackInfo(w http.ResponseWriter, r *http.Request) {
	session, ok := s.guestSession(w, r)
	if !ok {
		return
	}
	var req playback.InfoRequest
	if !decodeGuestBody(w, r, &req) {
		return
	}
	req.MediaID = strings.TrimSpace(req.MediaID)
	mediaID := store.MediaID(req.MediaID)
	if err := s.guestHolds(r, session, mediaID); err != nil {
		writeGuestError(w, r, err)
		return
	}
	now := s.guestLinks.Now().UTC()
	// The place comes first: the signed addresses serve only the claimed Media.
	if err := s.guestLinks.Store.ClaimGuestPlace(r.Context(), session, mediaID, now); err != nil {
		writeGuestError(w, r, err)
		return
	}
	if session.CurrentMedia != mediaID {
		s.endGuestPlayback(r, session.ID, session.CurrentMedia)
	}
	req.NextMediaID = ""
	// Foreground playback may displace other viewers' conversions.
	req.Foreground = false
	req.RemoteClient = !requestIsLAN(r)
	scope := auth.GuestScope(session)
	resp, err := s.playback.Info(r.Context(), scope, req)
	if err != nil {
		if session.CurrentMedia != mediaID {
			_ = s.guestLinks.Store.ReleaseGuestPlace(r.Context(), session.ID, mediaID)
		}
		writePlaybackError(w, r, "guest playback info unavailable", err)
		return
	}
	if session.CurrentMedia != mediaID || now.Sub(session.LastActive) > guestPlayLogInterval {
		s.logGuestAction(r, store.ActivityGuestLinkPlay, session.Link, mediaID)
	}
	writeJSON(w, http.StatusOK, PlaybackInfoResponse{
		InfoResponse:            resp,
		SystemSurfaceDisclosure: s.mediaSystemSurfaceDisclosure(r.Context(), scope, mediaID),
	})
}

func (s *Server) guestHeartbeat(w http.ResponseWriter, r *http.Request) {
	session, ok := s.guestSession(w, r)
	if !ok {
		return
	}
	var req struct {
		MediaID  store.MediaID `json:"mediaID"`
		Watching bool          `json:"watching"`
	}
	if !decodeGuestBody(w, r, &req) {
		return
	}
	var err error
	if req.Watching {
		_, err = s.guestLinks.Store.TouchGuestPlace(r.Context(), session.ID, req.MediaID, s.guestLinks.Now().UTC())
		if errors.Is(err, store.ErrGuestMediaRefused) {
			// The same guest started another item elsewhere.
			err = store.ErrGuestLinkInUse
		}
	} else if req.MediaID == session.CurrentMedia {
		err = s.guestLinks.Store.ReleaseGuestPlace(r.Context(), session.ID, req.MediaID)
	}
	if err != nil {
		writeGuestError(w, r, err)
		return
	}
	// The live dashboard is best effort, as it is for a signed-in player.
	if req.Watching {
		_ = s.guestLinks.Store.TouchStreamTokenActivity(r.Context(), session.ID, auth.GuestScope(session).ProfileID, req.MediaID, s.guestLinks.Now().UTC())
	} else if req.MediaID == session.CurrentMedia {
		s.endGuestPlayback(r, session.ID, req.MediaID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// endGuestPlayback takes an item the guest left off the live dashboard and frees
// its conversions at once, rather than when they next fall idle.
func (s *Server) endGuestPlayback(r *http.Request, id store.SessionID, mediaID store.MediaID) {
	if mediaID == "" {
		return
	}
	_ = s.guestLinks.Store.EndPlayback(r.Context(), id, mediaID)
	if s.guestLinks.TerminatePlayback != nil {
		s.guestLinks.TerminatePlayback(id, mediaID)
	}
}

func (s *Server) guestArtwork(w http.ResponseWriter, r *http.Request) {
	session, ok := s.guestSession(w, r)
	if !ok {
		return
	}
	mediaID := store.MediaID(strings.TrimPrefix(r.URL.Path, "/api/guest/artwork/"))
	if err := s.guestHolds(r, session, mediaID); err != nil {
		writeGuestError(w, r, err)
		return
	}
	s.media.GuestArtwork(w, r, auth.GuestScope(session), mediaID)
}
