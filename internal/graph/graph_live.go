package graph

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/store"
)

// Live schedule read bounds (ADR-0244 D2). A guide grid asks for a few hours
// across the lineup; the slot cap keeps one read bounded whatever the span and
// lineup size, and Truncated tells the client to narrow the window.
const (
	liveScheduleDefaultLimit   = 1000
	liveScheduleMaxLimit       = 5000
	livePageDefaultLimit       = 50
	liveSourcePageMaxLimit     = 200
	liveSchedulePageMaxLimit   = 200
	liveSchedulePageMaxIDs     = 128
	livePageMaxIDBytes         = 256
	livePageMaxCursorBytes     = 1024
	livePageCursorPlainBytes   = 512
	livePageMaxVersionBytes    = 256
	livePageMaxBytes           = 256 << 10
	liveSourceMaxAccumulated   = 5000
	liveScheduleMaxAccumulated = 10000
	livePageCursorLifetime     = 10 * time.Minute
	livePageWorkTimeout        = 5 * time.Second
	livePageMaxConcurrent      = 8
)

var errLiveCursor = clientError("live page cursor is invalid or stale; restart from the first page")

// LiveSourceInfo is the wire shape of one Live Source in a live Library's
// lineup (ADR-0244 D2). It is a file-less Media: ID is its Media ID, which
// playback and the media(id) read take. The opaque locator never reaches the
// wire. Locked is set when a locked certification ceiling keeps the Live Source
// visible but refuses a tune. Now and Next are the slots airing at the read's
// instant and after it, omitted when the guide has none.
type LiveSourceInfo struct {
	ID         string            `json:"id"`
	LibraryID  string            `json:"libraryID"`
	Number     string            `json:"number,omitempty"`
	Title      string            `json:"title"`
	ArtworkURL string            `json:"artworkURL,omitempty"`
	Locked     bool              `json:"locked,omitempty"`
	Now        *ScheduleSlotInfo `json:"now,omitempty"`
	Next       *ScheduleSlotInfo `json:"next,omitempty"`
}

// ScheduleSlotInfo is the wire shape of one Schedule Slot, a guide row of a
// Live Source. It is not a Media. A Withheld slot is one the caller's
// certification ceiling may not see (ADR-0244 D5): it keeps its timing and
// rating and carries no title, text, tags or artwork.
type ScheduleSlotInfo struct {
	LiveSourceID string   `json:"liveSourceID"`
	Start        string   `json:"start"`
	End          string   `json:"end"`
	Title        string   `json:"title,omitempty"`
	Subtitle     string   `json:"subtitle,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	ArtworkURL   string   `json:"artworkURL,omitempty"`
	Rating       string   `json:"rating,omitempty"`
	Withheld     bool     `json:"withheld,omitempty"`
}

// LiveScheduleInfo is one bounded guide-window read. Truncated reports that
// more slots overlap the window than the limit returned.
type LiveScheduleInfo struct {
	From      string             `json:"from"`
	To        string             `json:"to"`
	Slots     []ScheduleSlotInfo `json:"slots"`
	Truncated bool               `json:"truncated"`
}

// LiveSourcePageInfo is the bounded lineup contract (CORE-248). Items is
// always a complete prefix of this page; Truncated and NextCursor explicitly
// name continuation. Version is an authorization-scoped freshness token.
type LiveSourcePageInfo struct {
	At          string           `json:"at"`
	Items       []LiveSourceInfo `json:"items"`
	Truncated   bool             `json:"truncated"`
	NextCursor  string           `json:"nextCursor,omitempty"`
	Version     string           `json:"version"`
	NotModified bool             `json:"notModified,omitempty"`
}

// LiveSchedulePageInfo is one bounded visible-window guide page.
type LiveSchedulePageInfo struct {
	From        string             `json:"from"`
	To          string             `json:"to"`
	Slots       []ScheduleSlotInfo `json:"slots"`
	Truncated   bool               `json:"truncated"`
	NextCursor  string             `json:"nextCursor,omitempty"`
	Version     string             `json:"version"`
	NotModified bool               `json:"notModified,omitempty"`
}

type livePageCursor struct {
	Kind       string `json:"k"`
	Scope      string `json:"s"`
	Query      string `json:"q"`
	Generation int64  `json:"g"`
	Expires    int64  `json:"e"`
	Position   int    `json:"p,omitempty"`
	StartMS    int64  `json:"t,omitempty"`
	MediaID    string `json:"i"`
	Seen       int    `json:"n,omitempty"`
}

func (h *Handler) liveScopeHash(scope auth.Scope) string {
	filter := scope.LibraryFilter()
	allowedIDs := slices.Clone(filter.AllowedIDs)
	slices.Sort(allowedIDs)
	sealedIDs := slices.Clone(filter.SealedIDs)
	slices.Sort(sealedIDs)
	grantedMediaIDs := slices.Clone(filter.GrantedMediaIDs)
	slices.Sort(grantedMediaIDs)
	certification := make([]string, 0, len(filter.Certification))
	for _, constraint := range filter.Certification {
		allowed := slices.Clone(constraint.Allowed)
		slices.Sort(allowed)
		encoded, err := json.Marshal(struct {
			PluginID     string
			Allowed      []string
			AllowUnrated bool
			Locked       bool
		}{constraint.PluginID, allowed, constraint.AllowUnrated, constraint.Locked})
		if err != nil {
			panic("graph: encode live certification scope: " + err.Error())
		}
		certification = append(certification, string(encoded))
	}
	slices.Sort(certification)
	b, err := json.Marshal(struct {
		ProfileID       store.ProfileID
		OwnerID         store.ProfileOwnerID
		AllowedIDs      []store.LibraryID
		AllLibraries    bool
		Revealed        bool
		SealedIDs       []store.LibraryID
		Certification   []string
		PlaybackGate    bool
		GrantedMediaIDs []store.MediaID
		ViewerProfileID store.ProfileID
	}{scope.ProfileID, scope.OwnerID, allowedIDs, filter.AllLibraries, filter.Revealed, sealedIDs, certification, filter.PlaybackGate, grantedMediaIDs, filter.ViewerProfileID})
	if err != nil {
		panic("graph: encode live authorization scope: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (h *Handler) livePageKey(purpose string) []byte {
	mac := hmac.New(sha256.New, h.liveCursorKey[:])
	mac.Write([]byte("beamfall-live-page-key-v1\x00" + purpose))
	return mac.Sum(nil)
}

func liveQueryHash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{':'})
		h.Write([]byte(part))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (h *Handler) encodeLiveCursor(cursor livePageCursor) (string, error) {
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	if len(payload) > livePageCursorPlainBytes-2 {
		return "", errors.New("live page cursor payload exceeds its fixed envelope")
	}
	block, err := aes.NewCipher(h.livePageKey("cursor-aead"))
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	plain := make([]byte, livePageCursorPlainBytes)
	binary.BigEndian.PutUint16(plain[:2], uint16(len(payload))) //nolint:gosec // G115: len(payload) is bounded above by livePageCursorPlainBytes-2 (< math.MaxUint16)
	copy(plain[2:], payload)
	if _, err := rand.Read(plain[2+len(payload):]); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plain, []byte("beamfall-live-page-v1"))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (h *Handler) decodeLiveCursor(raw, kind, scopeHash, queryHash string, generation int64) (livePageCursor, error) {
	if raw == "" {
		return livePageCursor{}, nil
	}
	if len(raw) > livePageMaxCursorBytes {
		return livePageCursor{}, errLiveCursor
	}
	sealed, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(sealed) > livePageMaxCursorBytes {
		return livePageCursor{}, errLiveCursor
	}
	block, err := aes.NewCipher(h.livePageKey("cursor-aead"))
	if err != nil {
		return livePageCursor{}, errLiveCursor
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < aead.NonceSize() {
		return livePageCursor{}, errLiveCursor
	}
	plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], []byte("beamfall-live-page-v1"))
	if err != nil || len(plain) != livePageCursorPlainBytes {
		return livePageCursor{}, errLiveCursor
	}
	payloadBytes := int(binary.BigEndian.Uint16(plain[:2]))
	if payloadBytes <= 0 || payloadBytes > len(plain)-2 {
		return livePageCursor{}, errLiveCursor
	}
	payload := plain[2 : 2+payloadBytes]
	var cursor livePageCursor
	if err := json.Unmarshal(payload, &cursor); err != nil || cursor.Kind != kind || cursor.Scope != scopeHash ||
		cursor.Query != queryHash || cursor.Generation != generation || cursor.Expires <= h.now().UTC().Unix() ||
		cursor.MediaID == "" || len(cursor.MediaID) > livePageMaxIDBytes || cursor.Seen < 0 {
		return livePageCursor{}, errLiveCursor
	}
	return cursor, nil
}

func (h *Handler) livePageVersion(kind, scopeHash, queryHash string, generation int64, cursor livePageCursor) string {
	mac := hmac.New(sha256.New, h.livePageKey("freshness-validator"))
	fmt.Fprintf(mac, "%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%s\x00%d", kind, scopeHash, queryHash, generation, cursor.Position, cursor.StartMS, cursor.MediaID, cursor.Seen)
	return "lv1." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func liveIfVersion(req request) (string, error) {
	value := trimmedVariable(req, "ifVersion")
	if len(value) > livePageMaxVersionBytes {
		return "", clientError("ifVersion is too long")
	}
	return value, nil
}

func livePageLimit(req request, maximum int) int {
	return boundedIntVar(req, "limit", livePageDefaultLimit, maximum)
}

func (h *Handler) acquireLivePage(ctx context.Context) (func(), error) {
	if h.livePageSlots == nil {
		return func() {}, nil
	}
	select {
	case h.livePageSlots <- struct{}{}:
		return func() { <-h.livePageSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func liveSourceIDsArgument(req request) ([]store.MediaID, error) {
	raw, present := req.Variables["liveSourceIDs"]
	if !present || raw == nil {
		return nil, nil
	}
	values, ok := raw.([]any)
	if !ok || len(values) > liveSchedulePageMaxIDs {
		return nil, clientError("liveSourceIDs must be a list of at most 128 IDs")
	}
	ids := make([]store.MediaID, 0, len(values))
	seen := make(map[store.MediaID]struct{}, len(values))
	for _, value := range values {
		text, ok := value.(string)
		text = strings.TrimSpace(text)
		id := store.MediaID(text)
		if !ok || id == "" || len(id) > livePageMaxIDBytes {
			return nil, clientError("liveSourceIDs contains an invalid ID")
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func (h *Handler) scheduleSlotInfo(slot store.ScheduleSlot) ScheduleSlotInfo {
	info := ScheduleSlotInfo{
		LiveSourceID: string(slot.MediaID),
		Start:        slot.Start.UTC().Format(time.RFC3339),
		End:          slot.End.UTC().Format(time.RFC3339),
		Rating:       slot.Rating,
		Withheld:     slot.Withheld,
	}
	if slot.Withheld {
		return info
	}
	info.Title = slot.Title
	info.Subtitle = slot.Subtitle
	info.Summary = slot.Summary
	if len(slot.Tags) > 0 {
		info.Tags = slot.Tags
	}
	info.ArtworkURL = h.serverArtworkURL(slot.ArtworkRef)
	return info
}

func (h *Handler) optionalScheduleSlotInfo(slot *store.ScheduleSlot) *ScheduleSlotInfo {
	if slot == nil {
		return nil
	}
	info := h.scheduleSlotInfo(*slot)
	return &info
}

// liveLibraryArgument reads and checks the libraryID argument of a live read.
// A Library the caller cannot see answers exactly as one that does not exist.
func (h *Handler) liveLibraryArgument(ctx context.Context, scope auth.Scope, req request) (store.LibraryID, error) {
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	if libraryID == "" {
		return "", clientError("libraryID is required")
	}
	if len(libraryID) > livePageMaxIDBytes {
		return "", clientError("libraryID is too long")
	}
	visible, err := h.visibleLibrary(ctx, scope, libraryID)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", clientError("unknown library")
	}
	return libraryID, nil
}

// liveTimeArgument parses an optional RFC 3339 instant argument; the zero time
// when absent.
func liveTimeArgument(req request, name string) (time.Time, error) {
	value, present := req.Variables[name]
	if !present || value == nil {
		return time.Time{}, nil
	}
	raw, ok := value.(string)
	if !ok || len(raw) > 64 {
		return time.Time{}, clientError("live times must be RFC 3339 times")
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, clientError("live times must be RFC 3339 times")
	}
	return at.UTC(), nil
}

// liveSources returns a live Library's lineup in display order with each Live
// Source's now and next Schedule Slots at the optional `at` instant (default
// now). The caller's Library filter and certification ceiling apply as on
// every browse read.
func (h *Handler) liveSources(ctx context.Context, scope auth.Scope, req request) ([]LiveSourceInfo, error) {
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	at, err := liveTimeArgument(req, "at")
	if err != nil {
		return nil, err
	}
	if at.IsZero() {
		at = h.now().UTC()
	}
	filter := scope.LibraryFilter()
	sources, err := h.store.LiveSources(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	nowNext, err := h.store.LiveNowNext(ctx, filter, libraryID, at)
	if err != nil {
		return nil, err
	}
	byID := make(map[store.MediaID]store.LiveNowNext, len(nowNext))
	for _, entry := range nowNext {
		byID[entry.MediaID] = entry
	}
	infos := make([]LiveSourceInfo, 0, len(sources))
	for _, src := range sources {
		entry := byID[src.MediaID]
		infos = append(infos, LiveSourceInfo{
			ID:         string(src.MediaID),
			LibraryID:  string(src.LibraryID),
			Number:     src.Number,
			Title:      src.Title,
			ArtworkURL: h.serverArtworkURL(src.ArtworkRef),
			Locked:     src.Locked,
			Now:        h.optionalScheduleSlotInfo(entry.Now),
			Next:       h.optionalScheduleSlotInfo(entry.Next),
		})
	}
	return infos, nil
}

// liveSchedule returns the Schedule Slots of a live Library that overlap
// [from, to), ordered by start and then Live Source, optionally narrowed to
// the listed Live Sources. The span may be at most the rolling guide window
// and the result at most `limit` slots (default 1000, at most 5000).
func (h *Handler) liveSchedule(ctx context.Context, scope auth.Scope, req request) (LiveScheduleInfo, error) {
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	from, err := liveTimeArgument(req, "from")
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	to, err := liveTimeArgument(req, "to")
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	if from.IsZero() || to.IsZero() {
		return LiveScheduleInfo{}, clientError("from and to are required")
	}
	if !to.After(from) || to.Sub(from) > livesource.MaxWindow {
		return LiveScheduleInfo{}, clientError("the schedule window must end after it starts and span at most the guide window")
	}
	limit := boundedIntVar(req, "limit", liveScheduleDefaultLimit, liveScheduleMaxLimit)
	var only []store.MediaID
	if ids := stringSliceVar(req, "liveSourceIDs"); ids != nil {
		if len(ids) > liveSchedulePageMaxIDs {
			return LiveScheduleInfo{}, clientError("liveSourceIDs must contain at most 128 IDs")
		}
		only = make([]store.MediaID, 0, len(ids))
		seen := make(map[store.MediaID]struct{}, len(ids))
		for _, id := range ids {
			mediaID := store.MediaID(id)
			if _, duplicate := seen[mediaID]; duplicate {
				continue
			}
			seen[mediaID] = struct{}{}
			only = append(only, mediaID)
		}
	}
	page, err := h.store.ScheduleSlotsPage(ctx, scope.LibraryFilter(), libraryID, from, to, only, time.Time{}, "", limit)
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	out := LiveScheduleInfo{
		From:  from.Format(time.RFC3339),
		To:    to.Format(time.RFC3339),
		Slots: []ScheduleSlotInfo{},
	}
	for _, slot := range page.Slots {
		out.Slots = append(out.Slots, h.scheduleSlotInfo(slot))
	}
	out.Truncated = page.HasMore
	return out, nil
}

// liveSourcePage returns one bounded lineup prefix and page-local now/next.
// The store receives the keyset and limit, so neither the remaining lineup nor
// its guide is materialized on the first render.
func (h *Handler) liveSourcePage(ctx context.Context, scope auth.Scope, req request) (LiveSourcePageInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, livePageWorkTimeout)
	defer cancel()
	release, err := h.acquireLivePage(ctx)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	defer release()
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	at, err := liveTimeArgument(req, "at")
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	if at.IsZero() {
		at = h.now().UTC()
	}
	limit := livePageLimit(req, liveSourcePageMaxLimit)
	scopeHash := h.liveScopeHash(scope)
	queryHash := liveQueryHash("lineup-v1", string(libraryID), at.Format(time.RFC3339Nano), strconv.Itoa(limit))
	generation, _, err := h.store.LiveLineupGeneration(ctx, scope.LibraryFilter(), libraryID)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	rawCursor := trimmedVariable(req, "cursor")
	if len(rawCursor) > livePageMaxCursorBytes {
		return LiveSourcePageInfo{}, errLiveCursor
	}
	cursor, err := h.decodeLiveCursor(rawCursor, "lineup", scopeHash, queryHash, generation)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	if cursor.Seen >= liveSourceMaxAccumulated {
		return LiveSourcePageInfo{}, clientError("live page accumulation limit reached; restart with a narrower request")
	}
	version := h.livePageVersion("lineup", scopeHash, queryHash, generation, cursor)
	ifVersion, err := liveIfVersion(req)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	if ifVersion != "" && hmac.Equal([]byte(ifVersion), []byte(version)) {
		return LiveSourcePageInfo{At: at.Format(time.RFC3339Nano), Items: []LiveSourceInfo{}, Version: version, NotModified: true}, nil
	}
	effectiveLimit := min(limit, liveSourceMaxAccumulated-cursor.Seen)
	page, err := h.store.LiveSourcesPage(ctx, scope.LibraryFilter(), libraryID, cursor.Position, store.MediaID(cursor.MediaID), effectiveLimit)
	if err != nil {
		if errors.Is(err, store.ErrLiveSnapshotChanged) {
			return LiveSourcePageInfo{}, errLiveCursor
		}
		return LiveSourcePageInfo{}, err
	}
	if page.Generation != generation {
		return LiveSourcePageInfo{}, errLiveCursor
	}
	ids := make([]store.MediaID, len(page.Sources))
	for i, src := range page.Sources {
		ids[i] = src.MediaID
	}
	nowNext, err := h.store.LiveNowNextForSources(ctx, scope.LibraryFilter(), libraryID, at, ids)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	latest, _, err := h.store.LiveLineupGeneration(ctx, scope.LibraryFilter(), libraryID)
	if err != nil {
		return LiveSourcePageInfo{}, err
	}
	if latest != generation {
		return LiveSourcePageInfo{}, errLiveCursor
	}
	byID := make(map[store.MediaID]store.LiveNowNext, len(nowNext))
	for _, entry := range nowNext {
		byID[entry.MediaID] = entry
	}
	out := LiveSourcePageInfo{At: at.Format(time.RFC3339Nano), Items: []LiveSourceInfo{}, Version: version}
	encodedBytes := 4096 // envelope/cursor/escaping headroom inside the hard page budget
	for _, src := range page.Sources {
		if err := ctx.Err(); err != nil {
			return LiveSourcePageInfo{}, err
		}
		entry := byID[src.MediaID]
		info := LiveSourceInfo{
			ID:         string(src.MediaID),
			LibraryID:  string(src.LibraryID),
			Number:     src.Number,
			Title:      src.Title,
			ArtworkURL: h.serverArtworkURL(src.ArtworkRef),
			Locked:     src.Locked,
			Now:        h.optionalScheduleSlotInfo(entry.Now),
			Next:       h.optionalScheduleSlotInfo(entry.Next),
		}
		encoded, err := json.Marshal(info)
		if err != nil {
			return LiveSourcePageInfo{}, err
		}
		if encodedBytes+len(encoded)+1 > livePageMaxBytes {
			if len(out.Items) == 0 {
				return LiveSourcePageInfo{}, clientError("live page item exceeds the response byte limit")
			}
			break
		}
		encodedBytes += len(encoded) + 1
		out.Items = append(out.Items, info)
	}
	out.Truncated = page.HasMore || len(out.Items) < len(page.Sources)
	seen := cursor.Seen + len(out.Items)
	if out.Truncated && len(out.Items) > 0 && seen < liveSourceMaxAccumulated {
		last := page.Sources[len(out.Items)-1]
		expires := cursor.Expires
		if expires == 0 {
			expires = h.now().UTC().Add(livePageCursorLifetime).Unix()
		}
		out.NextCursor, err = h.encodeLiveCursor(livePageCursor{
			Kind: "lineup", Scope: scopeHash, Query: queryHash, Generation: generation,
			Expires: expires, Position: last.Position, MediaID: string(last.MediaID), Seen: seen,
		})
		if err != nil {
			return LiveSourcePageInfo{}, err
		}
	}
	return out, nil
}

// liveSchedulePage returns a keyset page for one bounded time/source window.
func (h *Handler) liveSchedulePage(ctx context.Context, scope auth.Scope, req request) (LiveSchedulePageInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, livePageWorkTimeout)
	defer cancel()
	release, err := h.acquireLivePage(ctx)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	defer release()
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	from, err := liveTimeArgument(req, "from")
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	to, err := liveTimeArgument(req, "to")
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	if from.IsZero() || to.IsZero() {
		return LiveSchedulePageInfo{}, clientError("from and to are required")
	}
	if !to.After(from) || to.Sub(from) > livesource.MaxWindow {
		return LiveSchedulePageInfo{}, clientError("the schedule window must end after it starts and span at most the guide window")
	}
	ids, err := liveSourceIDsArgument(req)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	limit := livePageLimit(req, liveSchedulePageMaxLimit)
	scopeHash := h.liveScopeHash(scope)
	sourceScope := "*"
	if ids != nil {
		encodedIDs, err := json.Marshal(ids)
		if err != nil {
			return LiveSchedulePageInfo{}, err
		}
		sourceScope = string(encodedIDs)
	}
	queryHash := liveQueryHash("schedule-v1", string(libraryID), from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), sourceScope, strconv.Itoa(limit))
	generation, _, err := h.store.LiveLineupGeneration(ctx, scope.LibraryFilter(), libraryID)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	rawCursor := trimmedVariable(req, "cursor")
	if len(rawCursor) > livePageMaxCursorBytes {
		return LiveSchedulePageInfo{}, errLiveCursor
	}
	cursor, err := h.decodeLiveCursor(rawCursor, "schedule", scopeHash, queryHash, generation)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	if cursor.Seen >= liveScheduleMaxAccumulated {
		return LiveSchedulePageInfo{}, clientError("live page accumulation limit reached; narrow the time or source window")
	}
	version := h.livePageVersion("schedule", scopeHash, queryHash, generation, cursor)
	ifVersion, err := liveIfVersion(req)
	if err != nil {
		return LiveSchedulePageInfo{}, err
	}
	base := LiveSchedulePageInfo{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), Slots: []ScheduleSlotInfo{}, Version: version}
	if ifVersion != "" && hmac.Equal([]byte(ifVersion), []byte(version)) {
		base.NotModified = true
		return base, nil
	}
	effectiveLimit := min(limit, liveScheduleMaxAccumulated-cursor.Seen)
	var afterStart time.Time
	if cursor.MediaID != "" {
		afterStart = time.UnixMilli(cursor.StartMS).UTC()
	}
	page, err := h.store.ScheduleSlotsPage(ctx, scope.LibraryFilter(), libraryID, from, to, ids, afterStart, store.MediaID(cursor.MediaID), effectiveLimit)
	if err != nil {
		if errors.Is(err, store.ErrLiveSnapshotChanged) {
			return LiveSchedulePageInfo{}, errLiveCursor
		}
		return LiveSchedulePageInfo{}, err
	}
	if page.Generation != generation {
		return LiveSchedulePageInfo{}, errLiveCursor
	}
	encodedBytes := 4096 // envelope/cursor/escaping headroom inside the hard page budget
	for _, slot := range page.Slots {
		if err := ctx.Err(); err != nil {
			return LiveSchedulePageInfo{}, err
		}
		info := h.scheduleSlotInfo(slot)
		encoded, err := json.Marshal(info)
		if err != nil {
			return LiveSchedulePageInfo{}, err
		}
		if encodedBytes+len(encoded)+1 > livePageMaxBytes {
			if len(base.Slots) == 0 {
				return LiveSchedulePageInfo{}, clientError("live page item exceeds the response byte limit")
			}
			break
		}
		encodedBytes += len(encoded) + 1
		base.Slots = append(base.Slots, info)
	}
	base.Truncated = page.HasMore || len(base.Slots) < len(page.Slots)
	seen := cursor.Seen + len(base.Slots)
	if base.Truncated && len(base.Slots) > 0 && seen < liveScheduleMaxAccumulated {
		last := page.Slots[len(base.Slots)-1]
		expires := cursor.Expires
		if expires == 0 {
			expires = h.now().UTC().Add(livePageCursorLifetime).Unix()
		}
		base.NextCursor, err = h.encodeLiveCursor(livePageCursor{
			Kind: "schedule", Scope: scopeHash, Query: queryHash, Generation: generation,
			Expires: expires, StartMS: last.Start.UnixMilli(), MediaID: string(last.MediaID), Seen: seen,
		})
		if err != nil {
			return LiveSchedulePageInfo{}, err
		}
	}
	return base, nil
}
