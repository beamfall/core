package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/beamfall/core/internal/serverrole"
)

// PlaybackProgress is the per-Profile resume projection for one Media item
// (ADR-0005 engagement; ADR-0011 projections live in the events database).
type PlaybackProgress struct {
	ProfileID       ProfileID
	MediaID         MediaID
	PositionSeconds int
	DurationSeconds int
	Watched         bool
	PlayCount       int
	UpdatedAt       time.Time
	// ChannelContext flags this play as originating from a tuned Library Channel.
	// A channel-context partial play is EXCLUDED from the
	// continue-watching/resume projection (inProgressItemsSQL) so a shuffle
	// Channel cannot poison Continue Watching — the Channel itself is the
	// resumable object, not each grazed item. It does NOT suppress the real
	// signals: a channel play past the completion threshold still marks watched,
	// and play_count/history still record it. False (the zero value) is ordinary
	// direct playback; every pre-CHAN-3 caller leaves it false.
	ChannelContext bool
	// EventTimeMS is the client-reported monotonic instant the
	// position was observed — never server-arrival time. Zero (unset) means the
	// caller sent no event-time; the UPSERT then falls back to the pre-ABPARITY-1
	// unconditional-overwrite behavior. A non-zero value guards position_seconds/
	// updated_at_ms: an incoming write whose EventTimeMS is older than the row's
	// last-applied event-time is a no-op, so a stale offline-flush from one device
	// cannot rewind a newer position already recorded by another.
	EventTimeMS int64
	// DeviceID and PlayMethod are write-only: the reporting Device and the
	// play method (PlayMethodDirect, PlayMethodRemux or PlayMethodTranscode)
	// the server chose for its session, recorded on the progress event for
	// play history (CORE-1703). Empty when unknown.
	DeviceID   DeviceID
	PlayMethod string
	// PlaybackID and Paused are write-only too. PlaybackID is the client's
	// random ID for one play, new each time a player starts an item and kept
	// across pauses and seeks; play history groups a play by it. Empty when
	// the client sent none. Paused says whether the player was paused when it
	// reported; nil when the client did not say. PlayedMS is the time, in
	// milliseconds, the client has actually played under PlaybackID so far
	// (not paused, seeking or buffering); play history credits its growth.
	// nil when the client did not say.
	PlaybackID string
	Paused     *bool
	PlayedMS   *int64
	// GrantID and ReportSequence are write-only inputs for player-display
	// playback reports (ADR-0240 D5), used to bind reports to a playback_grant
	// and deduplicate per (grant, sequence). Empty/nil for ordinary clients.
	GrantID        string
	ReportSequence *int64
	// History is the offline report's C6 guard (CORE-3619): the scope's owner
	// ID, the client's event ID and the history token it was recorded under.
	// When active, the writing events transaction compares the token and
	// records the event ID in the owner's ledger for DeviceID; a mismatch or
	// a recorded event ID writes nothing.
	History HistoryGuard
	// Provenance is the ADR-0009 §7 import discriminator: "" native,
	// a shape-named source value for imported engagement. Write-only on input
	// is via UpsertPlaybackProgressWithProvenance; this field is the read-back.
	Provenance string
	// OccurredAt is the true historical event time when the row was backdated by
	// an importer; zero when native (the event time is then UpdatedAt). It is
	// COALESCE(occurred_at_ms, updated_at_ms) on read, so a native read still
	// yields a meaningful timestamp.
	OccurredAt time.Time
	// ImportRunID / ImportImporterID / ImportMatchMethod are the MIGREV-7
	// run-scoped import provenance read back: the run that wrote
	// this row, the importer that produced it, and the match method that resolved
	// identity. All empty on native rows (the columns are NULL). They let a re-run
	// derive a skip reason ("already applied by run X via a path match").
	ImportRunID       string
	ImportImporterID  string
	ImportMatchMethod string
}

// MaxPlaybackIDLength bounds a client's playback ID, in characters; a UUID
// is 36.
const MaxPlaybackIDLength = 64

// ErrInvalidPlaybackID reports a playback ID that is too long or carries
// surrounding whitespace.
var ErrInvalidPlaybackID = errors.New("playbackID must be at most 64 characters with no surrounding whitespace")

// ValidatePlaybackID checks a client's playback ID exactly as sent: at most
// MaxPlaybackIDLength characters (runes) and valid UTF-8, with no leading or
// trailing whitespace, so two IDs that differ only by spacing are never
// merged into one play. The empty ID (none sent) is valid.
func ValidatePlaybackID(id string) error {
	if !utf8.ValidString(id) || utf8.RuneCountInString(id) > MaxPlaybackIDLength {
		return ErrInvalidPlaybackID
	}
	if id != strings.TrimFunc(id, unicode.IsSpace) {
		return ErrInvalidPlaybackID
	}
	return nil
}

// watchedThreshold marks video media watched once this fraction has played.
const watchedThreshold = 0.95

// playedThreshold marks audio media played: min(80%, track end).
const playedThreshold = 0.8

// resumeFinishRemainingSeconds limits automatic completion of resume-eligible
// audio to the end of its final Part or chapter.
const resumeFinishRemainingSeconds = 30

// resumeFloorSeconds hides barely-started playback from Continue Watching.
const resumeFloorSeconds = 10

// nextUpEngagementWindowMS caps how far back nextUpSQL looks for progress rows
// (90 days). Progress older than this threshold cannot meaningfully seed a
// "next up" shelf — the user has likely abandoned the series — and the cap
// prevents the initial events-DB scan from growing without bound on large
// long-running libraries.
const nextUpEngagementWindowMS = 90 * 24 * 3600 * 1000

// nextUpRowLimit caps the number of progress rows fetched in a single nextUpSQL
// scan. Combined with nextUpEngagementWindowMS it bounds both the scan size and
// the subsequent chunked catalog IN-list queries.
const nextUpRowLimit = 500

// ResumePolicy is the declarative resume-eligibility input:
// the class default (video resumes, audio does not), optionally overridden by
// the owning plugin's declared engagement posture (podcasts: audio resumes).
type ResumePolicy struct {
	Class MediaClass
	// Override, when non-nil, replaces the class default.
	Override *bool
}

// Eligible resolves the policy. Only video resumes by default: audio plays
// from the top and an image is a still with no playhead
// to resume, so neither stores a resume position.
func (p ResumePolicy) Eligible() bool {
	if p.Override != nil {
		return *p.Override
	}
	return p.Class == MediaClassVideo
}

// EngagementProvenance is the ADR-0009 §7 import-readiness reservation
// for the engagement write path. It is a schema reservation: the IMPORTERS that
// populate it (Plex/Jellyfin/predecessor watch-state, ADR-0037 Migration Wizard) ship
// LATER as Integration Plugins. The native write path leaves this zero, which is
// byte-for-byte the pre-FREEZE-3 behavior.
type EngagementProvenance struct {
	// Source is a SHAPE-named discriminator (invariant #1 — never a domain term):
	// "" is native (every locally-recorded play), an importer stamps an opaque
	// source-shape value (e.g. "import" or "import:<source>"). It is stored
	// verbatim and only ever compared/grouped, never parsed by core.
	Source string
	// OccurredAt, when non-zero, is the REAL historical instant the engagement
	// happened — for backdated imports ("watched 3 years ago" keeps its true
	// timestamp). It is recorded WITHOUT moving the recency key (updated_at_ms),
	// so a years-old import never masquerades as a fresh play on the
	// continue-watching / recently-played / next-up shelves. Zero = native: the
	// column stays NULL and the true event time is updated_at_ms.
	OccurredAt time.Time
	// RunID is the import job's ID — the RUN that wrote this row (MIGREV-7,
	// ADR-0037 §2.4). Empty on native writes (column stays NULL). A per-run audit
	// groups every engagement row a run wrote; a re-run explains a skip by naming
	// the run that already applied the row.
	RunID string
	// ImporterID is the importer that produced the row — the run's source
	// discriminator (a shape-named plugin-owned id, invariant #1, never a
	// source-system domain term). Stored verbatim, only ever compared/grouped.
	// Empty on native writes.
	ImporterID string
	// MatchMethod is how the item's identity was resolved: "path", "external-id",
	// or "scrobble". It records the strategy that ACTUALLY matched this row (the
	// producing branch), never an ADR-ideal ordering. Empty on native writes.
	MatchMethod string
}

// UpsertPlaybackProgress records playback for a Profile. Crossing the class
// threshold (or an explicit finished report) marks the item watched, clears
// the resume point, and counts a play. Resume eligibility is declarative:
// non-eligible media never stores a resume position, so it
// can never surface in Continue Watching on any client.
func (s *Store) UpsertPlaybackProgress(ctx context.Context, progress PlaybackProgress, finished bool, policy ResumePolicy) error {
	// Native append: zero-value provenance (Source "", OccurredAt zero) is the
	// pre-FREEZE-3 behavior — provenance column stays '' and occurred_at_ms NULL.
	return s.UpsertPlaybackProgressWithProvenance(ctx, progress, finished, policy, EngagementProvenance{})
}

// UpsertPlaybackProgressWithProvenance is the ADR-0009 §7
// import-admitting variant of UpsertPlaybackProgress: identical recording logic,
// plus an optional EngagementProvenance carrying an import source-shape
// discriminator and a backdated historical timestamp. Native callers use
// UpsertPlaybackProgress (zero provenance); a future importer calls
// this with a non-empty Source and the source's real OccurredAt so imported
// history is distinguishable AND keeps its true historical time without polluting
// the recency-ordered shelves (updated_at_ms stays now()). This is the write path
// the schema reservation exists to admit; the importers themselves ship later.
func (s *Store) UpsertPlaybackProgressWithProvenance(ctx context.Context, progress PlaybackProgress, finished bool, policy ResumePolicy, prov EngagementProvenance) error {
	_, err := s.recordPlaybackProgress(ctx, progress, finished, policy, prov)
	return err
}

// RecordPlaybackProgress is UpsertPlaybackProgress for a caller that announces
// the write: recorded is false when nothing was written, because the Media's
// Library keeps no watch history (CORE-5034) or the history was erased since.
func (s *Store) RecordPlaybackProgress(ctx context.Context, progress PlaybackProgress, finished bool, policy ResumePolicy) (recorded bool, err error) {
	return s.recordPlaybackProgress(ctx, progress, finished, policy, EngagementProvenance{})
}

func (s *Store) recordPlaybackProgress(ctx context.Context, progress PlaybackProgress, finished bool, policy ResumePolicy, prov EngagementProvenance) (recorded bool, err error) {
	// Authority face: resume/playback-progress is part
	// of the engagement projection, which is main-authored. Attached refuses.
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, progress.ProfileID); err != nil {
		return false, err
	}
	event, err := s.newPlaybackProgressEventLocked(ctx, progress, finished, policy, prov, timeToMillis(s.serverNow()))
	if err != nil {
		return false, err
	}
	if prov.Source == "" {
		// An import is a deliberate manager action and is still written.
		off, err := s.mediaHistoryOffLocked(ctx, progress.MediaID)
		if err != nil || off {
			return false, err
		}
	}
	// The owner ID never changes for a Profile, so it is read from the catalog
	// read pool before the events transaction (catalog before events, and no
	// wait on the catalog writer).
	owner, err := s.historyWriteOwnerRead(ctx, progress.ProfileID)
	if err != nil {
		return false, err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := s.historyWriteAllowedTx(ctx, tx, owner, progress); err != nil {
		if errors.Is(err, errHistoryMediaFenced) {
			// Release the events writer, then move the owner past the fence so
			// only reports that may predate the purge are refused.
			_ = tx.Rollback()
			if replaceErr := s.replaceFencedHistoryToken(ctx, progress.History, progress.MediaID); replaceErr != nil {
				return false, replaceErr
			}
			return false, ErrHistoryMismatch
		}
		return false, err
	}
	if !progress.History.Active() {
		// An unguarded report observed before its history was erased is
		// ignored, and answered as a success so the client drops it from its
		// queue rather than sending it again (CORE-3838).
		erased, err := unguardedReportErasedTx(ctx, tx, owner, progress.MediaID, progress.EventTimeMS)
		if err != nil || erased {
			return false, err
		}
	}
	if err := appendPlaybackProjectionEvent(ctx, tx, event); err != nil {
		return false, err
	}
	if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// mediaHistoryOffLocked reports whether the Library holding the Media keeps no
// watch history (CORE-5034). A Media nobody can place, such as one whose
// Encrypted Library was sealed while its last report was in flight, may belong
// to a Library that keeps none, so it reads as off when any Encrypted Library
// does. The policy lives in the catalog for an Encrypted Library too; only its
// Media are in its own plane. The caller holds s.mu.
func (s *Store) mediaHistoryOffLocked(ctx context.Context, id MediaID) (bool, error) {
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if errors.Is(err, errPlaneMediaNotFound) {
		var off bool
		err = s.catalogR.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM library WHERE encrypted = 1 AND watch_history = 0)").Scan(&off)
		return off, err
	}
	if err != nil {
		return false, err
	}
	var kept bool
	err = s.catalogR.QueryRowContext(ctx, "SELECT watch_history FROM library WHERE id = ?", plane.libraryID).Scan(&kept)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && !kept, err
}

// newPlaybackProgressEventLocked validates a playback report and builds its progress
// projection event: the watched decision, resume position and play increment
// shared by the online report and the offline replay (CORE-3182).
// The caller holds s.mu for catalog access.
func (s *Store) newPlaybackProgressEventLocked(ctx context.Context, progress PlaybackProgress, finished bool, policy ResumePolicy, prov EngagementProvenance, now int64) (playbackProjectionEvent, error) {
	if progress.ProfileID == "" || progress.MediaID == "" {
		return playbackProjectionEvent{}, ValidationError("profile ID and media ID are required")
	}
	if progress.PositionSeconds < 0 || progress.DurationSeconds < 0 {
		return playbackProjectionEvent{}, ValidationError("playback position must not be negative")
	}
	if progress.PlayCount < 0 {
		return playbackProjectionEvent{}, ValidationError("play count must not be negative")
	}
	// A Live Source play is live-context engagement (ADR-0244 D4): it keeps
	// its history row but never a resume position, a watched mark or a
	// Continue Watching entry. There is no playhead to come back to.
	live, err := s.mediaIsLiveLocked(ctx, progress.MediaID)
	if err != nil {
		return playbackProjectionEvent{}, err
	}
	if live {
		progress.ChannelContext = true
		progress.DurationSeconds = 0
		finished = false
		noResume := false
		policy.Override = &noResume
	}
	threshold := watchedThreshold
	if policy.Class == MediaClassAudio {
		threshold = playedThreshold
	}
	resumeEligible := policy.Eligible()
	watched := finished
	if !finished && progress.DurationSeconds > 0 &&
		float64(progress.PositionSeconds) >= threshold*float64(progress.DurationSeconds) {
		watched = true
		if policy.Class == MediaClassAudio && resumeEligible {
			watched = false
			remaining := progress.DurationSeconds - progress.PositionSeconds
			if remaining >= 0 && remaining <= resumeFinishRemainingSeconds {
				var err error
				watched, err = s.inFinalSinglePartChapterLocked(ctx, progress)
				if err != nil {
					return playbackProjectionEvent{}, err
				}
			}
		}
	}
	position := progress.PositionSeconds
	if watched || !resumeEligible {
		position = 0
	}
	playIncrement := 0
	if watched {
		// A play is counted on the unwatched -> watched transition; the
		// CASE below suppresses the increment while the row stays watched.
		playIncrement = 1
	}
	explicitPlayCount := progress.PlayCount
	insertPlayCount := playIncrement
	if explicitPlayCount > insertPlayCount {
		insertPlayCount = explicitPlayCount
	}
	// occurredAt is the true historical instant (backdated imports); NULL on
	// native rows, where updated_at_ms is the event time. It deliberately does
	// NOT feed updated_at_ms (the recency key), so a backdated import never
	// surfaces as a fresh play on the recency shelves.
	// The play itself happened then, though, so that is when it was last played,
	// as ApplyImportedPlays records it.
	var occurredAt *int64
	lastPlayedAt := now
	if !prov.OccurredAt.IsZero() {
		millis := timeToMillis(prov.OccurredAt.UTC())
		occurredAt = &millis
		lastPlayedAt = millis
	}
	// Run-scoped import provenance. The additive gate lives in the
	// import handler (applyWatchState returns early on a no-op), so this write
	// only runs on a real advance — the columns are set unconditionally here.
	// Native callers pass a zero prov, so they stay NULL (nullString maps "" →
	// NULL), byte-for-byte the pre-MIGREV-7 native write.
	//
	// eventTimeMS is the ABPARITY-1 monotonic playback event-time guard input
	// (NULL when the caller sent none — pre-upgrade clients). positionAdvanced
	// (below) is the ON CONFLICT predicate deciding whether THIS write is allowed
	// to move position_seconds/updated_at_ms/event_time_ms: true when the row has
	// no event-time yet (legacy row or first write), the incoming write carries no
	// event-time (legacy client — preserves prior unconditional-overwrite
	// behavior), or the incoming event-time is >= the row's stored one (latest
	// event-time wins, ADR-0011 §3 — a late replay of a stale position is then a
	// no-op; a genuine newer position, including a deliberate rewind, still
	// advances). play_count/last_played_at_ms/provenance/import columns are NEVER
	// gated by this predicate — they advance on their own existing rules
	// regardless of the position guard.
	var eventTimeMS *int64
	if progress.EventTimeMS > 0 {
		eventTimeMS = &progress.EventTimeMS
	}
	return playbackProjectionEvent{
		Operation:        playbackProjectionOperationProgress,
		ProfileID:        string(progress.ProfileID),
		MediaID:          string(progress.MediaID),
		PositionSeconds:  position,
		DurationSeconds:  progress.DurationSeconds,
		Watched:          watched,
		UpdatedAtMS:      now,
		PlayCount:        insertPlayCount,
		ExplicitCount:    explicitPlayCount,
		LastPlayedAtMS:   optionalMillis(insertPlayCount > 0, lastPlayedAt),
		Provenance:       prov.Source,
		OccurredAtMS:     occurredAt,
		ImportRunID:      prov.RunID,
		ImportImporterID: prov.ImporterID,
		ImportMatch:      prov.MatchMethod,
		EventTimeMS:      eventTimeMS,
		ChannelContext:   progress.ChannelContext,
		DeviceID:         string(progress.DeviceID),
		PlayMethod:       progress.PlayMethod,
		// Every native report records the client's own position; an
		// import has no playback to measure.
		ReportedPositionSeconds: optionalInt(prov.Source == "", progress.PositionSeconds),
		PlaybackID:              progress.PlaybackID,
		Paused:                  progress.Paused,
		PlayedMS:                progress.PlayedMS,
	}, nil
}

// inFinalSinglePartChapterLocked checks the final chapter, if present, of an
// unambiguous single-Part timeline. Multipart playback requires an explicit
// finish because catalog Part offsets can drift from the player's timeline.
func (s *Store) inFinalSinglePartChapterLocked(ctx context.Context, progress PlaybackProgress) (bool, error) {
	plane, err := s.catalogPlaneForMediaLocked(ctx, progress.MediaID)
	if err == errPlaneMediaNotFound || plane.encrypted {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var lastStart sql.NullFloat64
	err = plane.reader.QueryRowContext(ctx, `
		SELECT (
			SELECT MAX(start_seconds)
			FROM marker
			WHERE media_id = m.id AND provenance = 'detected' AND method = 'chapter-import'
		)
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.part_role = ''
		WHERE m.id = ? AND m.trashed_at_ms IS NULL AND m.duration_seconds = ?
		GROUP BY m.id
		HAVING COUNT(*) = 1 AND MIN(f.part_ordinal) = 0 AND COUNT(f.missing_at_ms) = 0
	`, progress.MediaID, progress.DurationSeconds).Scan(&lastStart)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A trashed navigation marker still records the scan's timeline geometry.
	return !lastStart.Valid || float64(progress.PositionSeconds) >= lastStart.Float64, nil
}

// positionAdvancedPredicate is the ON CONFLICT test
// for whether an incoming playback-progress write may move position_seconds/
// watched/updated_at_ms/event_time_ms: the row has no event-time yet, the
// incoming write carries none (legacy client), or the incoming event-time is
// >= the row's stored event-time (latest-event-time-wins, not max(position) —
// a deliberate rewind is a newer event-time and still advances).
const positionAdvancedPredicate = `
	playback_progress.event_time_ms IS NULL
	OR excluded.event_time_ms IS NULL
	OR excluded.event_time_ms >= playback_progress.event_time_ms`

// channelGrazePredicate is the ON CONFLICT test for a partial Channel play
// arriving on a resume point left by direct playback.
const channelGrazePredicate = `
	excluded.channel_context = 1 AND excluded.watched = 0
	AND playback_progress.channel_context = 0 AND playback_progress.watched = 0
	AND playback_progress.position_seconds > 0`

// progressAdvancedPredicate is positionAdvancedPredicate, except that a Media
// made resumable by direct playback is not un-resumed by a later partial
// Channel play (ADR-0214 B).
const progressAdvancedPredicate = `
	CASE WHEN ` + channelGrazePredicate + ` THEN 0
	ELSE (` + positionAdvancedPredicate + `) END`

func optionalInt(set bool, value int) *int {
	if !set {
		return nil
	}
	return &value
}

func optionalMillis(set bool, millis int64) *int64 {
	if !set {
		return nil
	}
	return &millis
}

// ApplyImportedPlays records imported play history onto the per-Profile
// play-count / last-played projection (ADR-0037 §2.5 Music scrobble import,
// MIG-4). A music scrobble is a play event — not a resume — so this writes only
// the engagement columns play_count + last_played_at_ms, never position or the
// watched flag (audio media has no resume point, ADR-0029 §7).
//
// It is strictly additive, so a re-import never double-applies:
//   - play_count is RAISED to at least playCount (the source's running total for
//     this Media), never lowered — re-running with the same or a smaller total
//     is a no-op, and a larger total only adds the delta;
//   - last_played_at_ms only advances FORWARD to playedAt, never backward.
//
// playedAt is the scrobble's true historical instant, carried as the
// last-played time AND as the import OccurredAt provenance, while updated_at_ms
// stays the import instant so a years-old scrobble never masquerades as a fresh
// play on the recency shelves (same recency-key discipline as
// UpsertPlaybackProgressWithProvenance). A zero playedAt leaves last-played
// unset (the play still counts). prov carries the shape-named import
// discriminator (invariant #1).
func (s *Store) ApplyImportedPlays(ctx context.Context, profileID ProfileID, mediaID MediaID, playCount int, playedAt time.Time, prov EngagementProvenance) error {
	// Authority face: imported plays author engagement — main-only.
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return err
	}
	if profileID == "" || mediaID == "" {
		return ValidationError("profile ID and media ID are required")
	}
	if playCount < 0 {
		return ValidationError("play count must not be negative")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return err
	}
	now := timeToMillis(time.Now().UTC())
	var playedAtMS *int64
	if !playedAt.IsZero() {
		millis := timeToMillis(playedAt.UTC())
		playedAtMS = &millis
	}
	var occurredAt *int64
	if !prov.OccurredAt.IsZero() {
		millis := timeToMillis(prov.OccurredAt.UTC())
		occurredAt = &millis
	}
	// On insert: the row is seeded with the source's full count + timestamp (no
	// resume position, not watched). On conflict: play_count rises to MAX(old,
	// source total) and last_played_at_ms advances to MAX(old, scrobble time),
	// leaving any native resume/watched state on the row untouched.
	//
	// Run-scoped import provenance: the run/importer/method
	// columns update ONLY when this re-run actually ADVANCES the row — either the
	// play_count rises or last_played advances. A pure no-op re-run (same or older
	// export) must NOT relabel the row as freshly applied by the new run, so it
	// leaves the originally-applied run's provenance intact. `provenance` and
	// `updated_at_ms` keep their pre-MIGREV-7 unconditional overwrite (updated_at
	// is the import-instant recency key, not the historical-play key; the new
	// audit columns are the ones that must stay truthful across a no-op).
	event := playbackProjectionEvent{
		Operation:        playbackProjectionOperationImport,
		ProfileID:        string(profileID),
		MediaID:          string(mediaID),
		UpdatedAtMS:      now,
		PlayCount:        playCount,
		LastPlayedAtMS:   playedAtMS,
		Provenance:       prov.Source,
		OccurredAtMS:     occurredAt,
		ImportRunID:      prov.RunID,
		ImportImporterID: prov.ImporterID,
		ImportMatch:      prov.MatchMethod,
	}
	owner, err := s.historyWriteOwnerRead(ctx, profileID)
	if err != nil {
		return err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := historyOwnerLiveTx(ctx, tx, owner); err != nil {
		return err
	}
	if err := appendPlaybackProjectionEvent(ctx, tx, event); err != nil {

		return err
	}
	if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
		return err
	}
	return tx.Commit()
}

// importPlayAdvancedPredicate is the ON CONFLICT test for whether an imported
// play actually ADVANCED the projection row: the play_count
// rose above the stored total, or the last-played instant moved forward. Only
// then are the run-scoped import provenance columns relabeled to the new run; a
// pure no-op re-run leaves the originally-applied run's provenance intact.
const importPlayAdvancedPredicate = `
	excluded.play_count > playback_progress.play_count
	OR (excluded.last_played_at_ms IS NOT NULL
	    AND (playback_progress.last_played_at_ms IS NULL OR excluded.last_played_at_ms > playback_progress.last_played_at_ms))`

// PlaybackProgressFor returns the Profile's progress for one Media item.
func (s *Store) PlaybackProgressFor(ctx context.Context, profileID ProfileID, mediaID MediaID) (PlaybackProgress, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PlaybackProgress{}, false, err
	}
	return playbackProgressForSQL(ctx, s.eventsR, profileID, mediaID)
}

// PlaybackPauseTimesMS returns the client event time and server receipt time
// for the pause associated with the saved position. The projected report
// anchors the read so stale reports cannot replace it. Paused seeks in the
// same play keep the first server receipt in the uninterrupted pause.
func (s *Store) PlaybackPauseTimesMS(ctx context.Context, progress PlaybackProgress) (eventTime, receivedAt int64, err error) {
	if progress.EventTimeMS <= 0 || progress.PositionSeconds <= 0 || progress.Watched {
		return 0, 0, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, 0, err
	}
	err = s.eventsR.QueryRowContext(ctx, `
		WITH latest AS (
			SELECT rowid AS sequence, profile_id, media_id, kind, created_at_ms,
			       json_extract(payload, '$.playbackId') AS playback_id,
			       json_extract(payload, '$.eventTimeMs') AS event_time,
			       json_extract(payload, '$.paused') AS paused
			FROM engagement_event
			WHERE profile_id = ? AND media_id = ? AND kind = ?
			  AND occurred_at_ms = ? AND created_at_ms = occurred_at_ms
			  AND json_extract(payload, '$.operation') = ?
			  AND json_extract(payload, '$.eventTimeMs') = ?
			  AND json_extract(payload, '$.positionSeconds') = ?
			ORDER BY rowid DESC LIMIT 1
		), pause_run AS (
			SELECT e.rowid AS sequence, e.created_at_ms,
			       json_extract(e.payload, '$.eventTimeMs') AS event_time,
			       SUM(CASE WHEN json_extract(e.payload, '$.paused') IS 1 THEN 0 ELSE 1 END)
			       OVER (ORDER BY json_extract(e.payload, '$.eventTimeMs') DESC, e.rowid DESC) AS resumed
			FROM latest JOIN engagement_event e
			  ON e.profile_id = latest.profile_id AND e.media_id = latest.media_id AND e.kind = latest.kind
			WHERE latest.paused IS 1 AND latest.playback_id <> ''
			  AND e.rowid <= latest.sequence
			  AND json_extract(e.payload, '$.playbackId') = latest.playback_id
			  AND json_extract(e.payload, '$.eventTimeMs') BETWEEN 1 AND latest.event_time
		), pause_start AS (
			SELECT MIN(event_time) OVER () AS event_time, created_at_ms
			FROM pause_run WHERE resumed = 0
			ORDER BY sequence LIMIT 1
		)
		SELECT COALESCE(pause_start.event_time, latest.event_time),
		       COALESCE(pause_start.created_at_ms, latest.created_at_ms)
		FROM latest LEFT JOIN pause_start ON TRUE WHERE latest.paused IS 1
	`, progress.ProfileID, progress.MediaID, playbackProjectionEventKind,
		timeToMillis(progress.UpdatedAt), playbackProjectionOperationProgress,
		progress.EventTimeMS, progress.PositionSeconds).Scan(&eventTime, &receivedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return eventTime, receivedAt, err
}

func playbackProgressForSQL(ctx context.Context, q queryRower, profileID ProfileID, mediaID MediaID) (PlaybackProgress, bool, error) {
	var progress PlaybackProgress
	var watched int
	var updated int64
	var occurred sql.NullInt64
	var eventTime sql.NullInt64
	var runID, importerID, matchMethod sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms, play_count, provenance, occurred_at_ms, import_run_id, import_importer_id, import_match_method, event_time_ms
		FROM playback_progress
		WHERE profile_id = ? AND media_id = ?
	`, profileID, mediaID).Scan(&progress.ProfileID, &progress.MediaID,
		&progress.PositionSeconds, &progress.DurationSeconds, &watched, &updated, &progress.PlayCount,
		&progress.Provenance, &occurred, &runID, &importerID, &matchMethod, &eventTime)
	if errors.Is(err, sql.ErrNoRows) {
		return PlaybackProgress{}, false, nil
	}
	if err != nil {
		return PlaybackProgress{}, false, err
	}
	progress.Watched = watched != 0
	progress.UpdatedAt = millisToTime(updated)
	// occurred_at_ms is NULL on native rows (OccurredAt stays zero); set only for
	// backdated imports, where it carries the true historical event time.
	if occurred.Valid {
		progress.OccurredAt = millisToTime(occurred.Int64)
	}
	// event_time_ms is NULL until a client sends a playback event-time;
	// EventTimeMS then stays the zero value.
	if eventTime.Valid {
		progress.EventTimeMS = eventTime.Int64
	}
	// Run-scoped import provenance: NULL on native rows, so the read
	// leaves the fields empty; set only on imported rows.
	progress.ImportRunID = runID.String
	progress.ImportImporterID = importerID.String
	progress.ImportMatchMethod = matchMethod.String
	return progress, true, nil
}

// extraMediaIDsSQL returns the subset of the given Media IDs that are Extras
// (ADR-0009 §3 — trailers/BTS/deleted-scenes). The engagement shelves resolve
// catalog Media through the shared visibleMediaBatchSQL / mediaForEntitySQL
// funnels, which must NOT carry the default Extra exclusion (the explicit
// "extras of X" entity-media Source rides the same funnel and must still see
// them, exactly as browse leaves the funnels alone and filters at the Source).
// So the shelves filter their own candidate set against this helper instead.
// Returns an empty set for an empty input, never touching the catalog.
func (s *Store) extraMediaIDsSQL(ctx context.Context, ids []MediaID) (map[MediaID]bool, error) {
	extras := map[MediaID]bool{}
	if len(ids) == 0 {
		return extras, nil
	}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		chunk := ids[start:min(start+chunkSize, len(ids))]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := s.catalogR.QueryContext(ctx, `
			SELECT m.id FROM media m
			WHERE m.id IN (`+strings.Join(placeholders, ", ")+`) AND m.extra = 1
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id MediaID
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			extras[id] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return extras, nil
}

func isCursorEngagementSource(kind string) bool {
	switch kind {
	case "continue-watching", "resume-progress", "recently-played", "most-played":
		return true
	default:
		return false
	}
}

func (s *Store) engagementSourcePageLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int, filterBatch sourceBatchFilter) ([]SourceItem, error) {
	if query.ProfileID == "" {
		return []SourceItem{}, nil
	}
	switch query.Kind {
	case "continue-watching":
		return s.inProgressItemsSQL(ctx, query.ProfileID, filter, limit, offset, true, filterBatch)
	case "resume-progress":
		// ADR-0052 §2.6 defines only the in-progress band for this predicate.
		if query.Value == "in-progress" {
			return s.inProgressItemsSQL(ctx, query.ProfileID, filter, limit, offset, false, filterBatch)
		}
	case "recently-played", "most-played":
		order := "last_played_at_ms DESC, media_id"
		if query.Kind == "most-played" {
			order = "play_count DESC, last_played_at_ms DESC, media_id"
		}
		// An EntityID scopes the ranking to that Entity's Media (CORE-2780), so
		// an artist's plays rank in the database rather than after a
		// profile-wide cut.
		scope, err := s.playedEntityScopeLocked(ctx, filter, query.EntityID)
		if err != nil {
			return nil, err
		}
		if scope != nil && *scope == "[]" {
			return []SourceItem{}, nil
		}
		return s.playedItemsSQL(ctx, query.ProfileID, filter, query.Played, scope, order, limit, offset, filterBatch)
	}
	return []SourceItem{}, nil
}

// inProgressItemsSQL is the shared "in-progress" engagement projection: the
// Profile's Media started past the resume floor but not yet finished
// (watched = 0 AND position_seconds >= resumeFloorSeconds), most-recent first,
// reveal-filtered and Extras-excluded. It backs both continue-watching (the
// discovery shelf, ADR-0028) and the resume-progress filter predicate's
// "in-progress" band — one query, one definition of "in
// progress," so the shelf and the filter can never disagree.
//
// channel_context = 0 excludes channel-context playback:
// a tuned Library Channel's grazed partial plays are flagged and must not poison
// Continue Watching — the Channel itself is the resumable object. The exclusion
// is here, in the single shared projection, so both the shelf and the filter
// drop channel plays by construction.
//
// excludeHidden drops items the Profile removed from Continue Watching. Only
// the shelf passes it: a removed item keeps its progress, so it still matches
// the "in-progress" filter and still counts as resumable for Next Up, which
// cannot offer the removed item again.
func (s *Store) inProgressItemsSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, limit, offset int, excludeHidden bool, filterBatch sourceBatchFilter) ([]SourceItem, error) {
	type progressRow struct {
		mediaID         MediaID
		positionSeconds int
		durationSeconds int
	}
	hiddenClause := ""
	if excludeHidden {
		hiddenClause = " AND continue_hidden = 0"
	}
	return s.matchedEngagementPage(ctx, `
		SELECT media_id, position_seconds, duration_seconds
		FROM playback_progress
		WHERE profile_id = ? AND watched = 0 AND position_seconds >= ? AND channel_context = 0`+hiddenClause+`
		ORDER BY updated_at_ms DESC, media_id
	`, []any{profileID, resumeFloorSeconds}, filter, limit, offset, true, nil, filterBatch,
		func(rows *sql.Rows) (MediaID, func(Media) SourceItem, error) {
			var row progressRow
			if err := rows.Scan(&row.mediaID, &row.positionSeconds, &row.durationSeconds); err != nil {
				return "", nil, err
			}
			return row.mediaID, func(media Media) SourceItem {
				return SourceItem{
					ID:      media.ID,
					Kind:    "media",
					Title:   media.Title,
					Summary: remainingSummary(row.positionSeconds, row.durationSeconds),
				}
			}, nil
		})
}

// engagementFilterBatch is how many events-DB candidates one catalog-side
// visibility/Extras check resolves at a time while a shelf page fills.
const engagementFilterBatch = 256

// engagementMatch narrows one chunk of visible candidates further, before
// they count against offset: it returns the IDs to keep. A nil match keeps
// every visible candidate.
type engagementMatch func(ctx context.Context, visible map[MediaID]Media) (map[MediaID]bool, error)

// matchedEngagementPage returns the [offset, offset+limit) window of an
// engagement shelf AFTER catalog-side filtering. The engagement projection lives
// in the events database and visibility (library scope, reveal, certification,
// trash) and the Extras flag live in the catalog, so the filters cannot ride in
// the events SQL; applying LIMIT/OFFSET there and filtering afterwards returned
// short or empty library-scoped pages and made paging skip rows.
//
// Instead the ordered candidate query runs once, without LIMIT/OFFSET, and is
// consumed in engagementFilterBatch chunks: each chunk is filtered with one
// visibleMediaBatchSQL and one extraMediaIDsSQL call. Optional match and
// layout predicates further narrow the chunk. Admitted rows are counted
// against offset (which is a position in the FILTERED sequence) and collected
// until the page is full, and the cursor is closed as soon as it is — so a full
// page reads only as many candidates as it needs, a short page means the source
// is exhausted, and memory stays bounded by one chunk plus the page. One
// statement is one SQLite read snapshot, so a page never skips or repeats a row
// within itself; with the deterministic ORDER BY (media_id tiebreak) successive
// offsets tile the filtered sequence exactly. limit < 0 means unbounded (the
// SQLite LIMIT -1 convention callers relied on); limit == 0 returns nothing.
//
// query must select media_id first; scan reads one row and returns its Media ID
// with a builder that renders the SourceItem from the visible Media.
func (s *Store) matchedEngagementPage(ctx context.Context, query string, args []any, filter LibraryFilter, limit, offset int, excludeIncomplete bool, match engagementMatch, filterBatch sourceBatchFilter, scan func(*sql.Rows) (MediaID, func(Media) SourceItem, error)) ([]SourceItem, error) {
	items := []SourceItem{}
	if limit == 0 {
		return items, nil
	}
	offset = max(offset, 0)
	reader := s.eventsR
	if filterBatch != nil {
		// Mute and protection lookups use eventsR while the cursor is open.
		var err error
		reader, err = openSQLiteReader(s.eventsPath)
		if err != nil {
			return nil, err
		}
		defer reader.Close()
	}
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type candidate struct {
		id    MediaID
		build func(Media) SourceItem
	}
	batch := make([]candidate, 0, engagementFilterBatch)
	filtered := make([]SourceItem, 0, engagementFilterBatch)
	// flush filters the buffered chunk and reports whether the page is full.
	flush := func() (bool, error) {
		if len(batch) == 0 {
			return false, nil
		}
		ids := make([]MediaID, len(batch))
		for i := range batch {
			ids[i] = batch[i].id
		}
		visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
		if err != nil {
			return false, err
		}
		extras, err := s.extraMediaIDsSQL(ctx, ids)
		if err != nil {
			return false, err
		}
		incomplete := map[MediaID]bool{}
		if excludeIncomplete {
			incomplete, err = s.incompleteMediaIDsSQL(ctx, ids)
			if err != nil {
				return false, err
			}
		}
		var kept map[MediaID]bool
		if match != nil {
			kept, err = match(ctx, visible)
			if err != nil {
				return false, err
			}
		}
		filtered = filtered[:0]
		for _, c := range batch {
			media, ok := visible[c.id]
			if !ok || extras[c.id] || incomplete[c.id] || (match != nil && !kept[c.id]) {
				// Hidden, deleted or out-of-scope Media never reaches the wire;
				// Extras are excluded from engagement shelves by default (ADR-0009 §3).
				continue
			}
			item := c.build(media)
			item.LibraryID = media.LibraryID
			if item.MediaClass == "" {
				item.MediaClass = media.Class
			}
			filtered = append(filtered, item)
		}
		batch = batch[:0]
		keptItems := filtered
		if filterBatch != nil {
			keptItems, err = filterBatch(filtered)
			if err != nil {
				return false, err
			}
		}
		skip := min(offset, len(keptItems))
		offset -= skip
		keptItems = keptItems[skip:]
		if limit > 0 {
			keptItems = keptItems[:min(limit-len(items), len(keptItems))]
		}
		items = append(items, keptItems...)
		return limit > 0 && len(items) == limit, nil
	}
	for rows.Next() {
		id, build, err := scan(rows)
		if err != nil {
			return nil, err
		}
		batch = append(batch, candidate{id: id, build: build})
		if len(batch) < engagementFilterBatch {
			continue
		}
		if full, err := flush(); err != nil || full {
			return items, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := flush(); err != nil {
		return nil, err
	}
	return items, nil
}

// watchedByAnyProfileSQL backs the "watched-by-any-profile" Source predicate:
// a household aggregate boolean over Profile-scoped playback
// rows. It never names the Profile that watched the Media.
func (s *Store) watchedByAnyProfileSQL(ctx context.Context, value string, filter LibraryFilter, limit, offset int) ([]SourceItem, error) {
	if value != "any" && value != "none" {
		return []SourceItem{}, nil
	}
	watchedIDs, err := s.watchedMediaIDsSQL(ctx)
	if err != nil {
		return nil, err
	}
	if value == "any" && len(watchedIDs) == 0 {
		return []SourceItem{}, nil
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	var visible []LibraryID
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
		}
	}
	if len(visible) == 0 {
		return []SourceItem{}, nil
	}

	libraryPlaceholders := make([]string, len(visible))
	args := make([]any, 0, len(visible)+len(watchedIDs)+2)
	for i, id := range visible {
		libraryPlaceholders[i] = "?"
		args = append(args, id)
	}
	var bandClause string
	if len(watchedIDs) > 0 {
		watchedPlaceholders := make([]string, len(watchedIDs))
		for i, id := range watchedIDs {
			watchedPlaceholders[i] = "?"
			args = append(args, id)
		}
		operator := "IN"
		if value == "none" {
			operator = "NOT IN"
		}
		bandClause = ` AND m.id ` + operator + ` (` + strings.Join(watchedPlaceholders, ", ") + `)`
	}
	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	args = append(args, certArgs...)
	args = append(args, limit, offset)
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds
		FROM media m
		WHERE m.library_id IN (`+strings.Join(libraryPlaceholders, ", ")+`)
		  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+certClause+bandClause+`
		ORDER BY m.title COLLATE NOCASE, m.id
		LIMIT ? OFFSET ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SourceItem{}
	for rows.Next() {
		var media Media
		if err := rows.Scan(&media.ID, &media.Title, &media.LibraryID, &media.DurationSeconds); err != nil {
			return nil, err
		}
		items = append(items, SourceItem{
			ID:        media.ID,
			Kind:      "media",
			Title:     media.Title,
			LibraryID: media.LibraryID,
			Summary:   mediaDurationSummary(media.DurationSeconds),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Store) watchedMediaIDsSQL(ctx context.Context) ([]MediaID, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT DISTINCT media_id
		FROM playback_progress
		WHERE watched = 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []MediaID
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func remainingSummary(positionSeconds, durationSeconds int) string {
	if durationSeconds <= positionSeconds {
		return ""
	}
	remaining := durationSeconds - positionSeconds
	minutes := remaining / 60
	if remaining%60 != 0 {
		minutes++
	}
	if minutes <= 1 {
		return "1 min left"
	}
	return strconv.Itoa(minutes) + " min left"
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// nextUpSQL backs the "next-up" Source kind: for each ordered container the
// Profile has recently engaged with, the first unwatched child in play-next
// order — one item per group, groups ordered by recency of the Profile's
// last engagement within them.
//
// Recency only picks the containers: nextUpEngagementWindowMS and
// nextUpRowLimit bound the scan of progress rows that seeds the shelf. The
// frontier itself is found from the Profile's full progress over the
// container's children, so a child finished long ago still counts as watched.
//
// A container that relates to a parent Entity through an ordered relation (a
// part among ordered parts) is grouped with its siblings under that parent:
// when it has no unwatched child, the frontier is the first unwatched child of
// the next sibling in the parent's order, and the group yields at most one
// item, chosen by its most recently engaged container.
//
// Distinct from continue-watching by construction (the ADR's separate-shelves
// ruling — Plex's merged On Deck is the cautionary tale). Disjointness is
// derived from Continue Watching itself, bottom up: its items, walked upward
// through ordered relations, mark the containers it holds (nextUpHeldSQL).
// A held group can offer a video successor when its resumable video can be
// located in the sibling sequence. Audio and unscoped reads suppress held groups.
// Because the held set starts from Continue Watching's own items, the
// resumable predicate (resume floor, channel plays, Extras, incomplete
// sources, visibility) can never drift from that shelf's. Barely-started
// children (under the resume floor) and channel-context plays count as
// unwatched, so no item falls between the two shelves. A child with a
// recorded premature EOF is never the frontier.
//
// A container is an Entity of a kind registered with the Container posture
// (EntityKindPolicy, lowered from the container archetype), and its ordered
// relation rows (those carrying a sort_order) are the play-next order. The
// parent, siblings and every entity on an upward walk must be live
// (untrashed) container kinds in a Library visible under the filter. Other
// relations carry a sort_order (credit billing, the index of a scraped
// list), so the kind, not the sort_order, decides membership (CORE-2822).
//
// Engagement rows live in the events database and relations in the catalog,
// so the composition happens here rather than in one SQL statement. Child
// visibility (reveal, certification, trash, Library allowlist) rides on
// mediaForEntitySQL's standard LibraryFilter funnel; a container hidden under
// the filter is skipped whole.
//
// A non-empty class keeps the shelf to one media class (CORE-3331): only
// engagement with Media of that class makes a container engaged, and only a
// child of that class can be its frontier. Home's Up Next reads video and
// Continue Listening audio, so episodes and tracks never share a shelf.
func (s *Store) nextUpSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, class MediaClass, limit, offset int) ([]SourceItem, error) {
	containerKinds := s.containerKindsLocked()
	if len(containerKinds) == 0 {
		return []SourceItem{}, nil
	}
	engagedAtByMedia, err := s.nextUpEngagementSQL(ctx, profileID, class)
	if err != nil {
		return nil, err
	}
	if len(engagedAtByMedia) == 0 {
		return []SourceItem{}, nil
	}

	// Engaged ordered containers, with the recency of the Profile's last
	// engagement in each (catalog database; chunked IN over engaged Media).
	engaged := make([]MediaID, 0, len(engagedAtByMedia))
	for id := range engagedAtByMedia {
		engaged = append(engaged, id)
	}
	sort.Slice(engaged, func(i, j int) bool { return engaged[i] < engaged[j] })
	lastEngagedMs := map[EntityID]int64{}
	const chunkSize = 500
	for start := 0; start < len(engaged); start += chunkSize {
		chunk := engaged[start:min(start+chunkSize, len(engaged))]
		kindPlaceholders, args := entityKindPlaceholders(containerKinds)
		for _, id := range chunk {
			args = append(args, id)
		}
		classClause := ""
		if class != "" {
			classClause = ` AND er.to_media_id IN (SELECT id FROM media WHERE media_class = ?)`
			args = append(args, string(class))
		}
		// #nosec G202 -- only generated placeholders and a fixed clause are interpolated; every value is a bound arg.
		relationRows, err := s.catalogR.QueryContext(ctx, `
			SELECT er.from_entity_id, er.to_media_id
			FROM entity_relation er
			JOIN entity container ON container.id = er.from_entity_id AND container.kind IN (`+kindPlaceholders+`)
			WHERE er.sort_order IS NOT NULL AND er.to_media_id IN (`+sqlPlaceholders(len(chunk))+`)`+classClause+`
		`, args...)
		if err != nil {
			return nil, err
		}
		for relationRows.Next() {
			var containerID EntityID
			var mediaID MediaID
			if err := relationRows.Scan(&containerID, &mediaID); err != nil {
				_ = relationRows.Close()
				return nil, err
			}
			if engagedAt := engagedAtByMedia[mediaID]; engagedAt > lastEngagedMs[containerID] {
				lastEngagedMs[containerID] = engagedAt
			}
		}
		if err := relationRows.Err(); err != nil {
			_ = relationRows.Close()
			return nil, err
		}
		_ = relationRows.Close()
	}
	containers := make([]EntityID, 0, len(lastEngagedMs))
	for id := range lastEngagedMs {
		containers = append(containers, id)
	}
	sort.Slice(containers, func(i, j int) bool {
		if lastEngagedMs[containers[i]] != lastEngagedMs[containers[j]] {
			return lastEngagedMs[containers[i]] > lastEngagedMs[containers[j]]
		}
		return containers[i] < containers[j]
	})

	if len(containers) == 0 {
		return []SourceItem{}, nil
	}
	libraries, err := s.visibleLibraryIDsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(libraries) == 0 {
		return []SourceItem{}, nil
	}
	resumable, err := s.inProgressItemsSQL(ctx, profileID, filter, -1, 0, false, nil)
	if err != nil {
		return nil, err
	}
	held, err := s.nextUpHeldSQL(ctx, resumable, containerKinds, libraries)
	if err != nil {
		return nil, err
	}
	resumableVideo := map[MediaID]bool{}
	if class == MediaClassVideo {
		for _, item := range resumable {
			if item.MediaClass == MediaClassVideo {
				resumableVideo[item.ID] = true
			}
		}
	}
	ancestors, err := s.nextUpAncestorsSQL(ctx, containers, containerKinds, libraries)
	if err != nil {
		return nil, err
	}

	// Per group, the frontier, decided by its most recently engaged
	// container. The same Media fronting two groups (a child in its
	// container and in an ordered Collection) appears once, for the most
	// recent.
	items := []SourceItem{}
	seenGroup := map[EntityID]bool{}
	seen := map[MediaID]bool{}
	for _, containerID := range containers {
		up := ancestors[containerID]
		if len(up) == 0 {
			continue // container hidden under the filter never reaches the wire
		}
		group, siblings, err := s.nextUpGroupSQL(ctx, containerID, containerKinds, libraries)
		if err != nil {
			return nil, err
		}
		if seenGroup[group] {
			continue
		}
		seenGroup[group] = true
		var frontier *SourceItem
		if anyHeld(held, up) || anyHeld(held, siblings) {
			if len(resumableVideo) == 0 {
				continue
			}
			frontier, err = s.nextUpAfterResumeSQL(ctx, profileID, filter, siblings, held, resumableVideo)
		} else {
			frontier, err = s.nextUpFrontierSQL(ctx, profileID, filter, class, containerID, siblings)
		}
		if err != nil {
			return nil, err
		}
		if frontier == nil || seen[frontier.ID] {
			continue
		}
		seen[frontier.ID] = true
		items = append(items, *frontier)
		if len(items) >= offset+limit {
			break
		}
	}
	if offset >= len(items) {
		return []SourceItem{}, nil
	}
	items = items[offset:]
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// nextUpMaxDepth bounds the upward walk through ordered container relations
// (part, whole, the whole's own parent, ...). Real hierarchies are two or
// three levels deep; the bound also stops a relation cycle.
const nextUpMaxDepth = 8

func anyHeld(held map[EntityID]bool, ids []EntityID) bool {
	for _, id := range ids {
		if held[id] {
			return true
		}
	}
	return false
}

// nextUpHeldSQL returns the containers Continue Watching holds: every live,
// visible container of a registered kind that reaches one of the Profile's
// continue-watching items, at any depth up to nextUpMaxDepth. The first step
// takes any link from the item to a container, ordered or not, because the
// frontier reader offers a container's unordered children too; the steps
// above it follow ordered relations. The walk starts from continue-watching's own items, so the
// resumable predicate (resume floor, channel plays, Extras, incomplete
// sources, Media visibility) is Continue Watching's by construction, and it
// stops at a hidden or trashed entity. Items the Profile removed from the
// shelf still count as resumable for Next Up.
func (s *Store) nextUpHeldSQL(ctx context.Context, resumable []SourceItem, kinds []string, libraries []LibraryID) (map[EntityID]bool, error) {
	held := map[EntityID]bool{}
	kindPlaceholders, kindArgs := entityKindPlaceholders(kinds)
	libraryPlaceholders, libraryArgs := libraryIDPlaceholders(libraries)
	for start := 0; start < len(resumable); start += engagementChunkSize {
		chunk := resumable[start:min(start+engagementChunkSize, len(resumable))]
		args := make([]any, 0, len(chunk)+2*(len(kindArgs)+len(libraryArgs))+1)
		for _, item := range chunk {
			args = append(args, item.ID)
		}
		args = append(args, kindArgs...)
		args = append(args, libraryArgs...)
		base := `SELECT er.to_media_id, er.from_entity_id, 1
			FROM entity_relation er
			JOIN entity c ON c.id = er.from_entity_id
			WHERE er.to_media_id IN (` + sqlPlaceholders(len(chunk)) + `)
			  AND c.kind IN (` + kindPlaceholders + `) AND c.trashed_at_ms IS NULL
			  AND c.library_id IN (` + libraryPlaceholders + `)`
		err := s.nextUpWalkSQL(ctx, base, args, kindPlaceholders, libraryPlaceholders, kindArgs, libraryArgs, func(_ string, id EntityID) {
			held[id] = true
		})
		if err != nil {
			return nil, err
		}
	}
	return held, nil
}

// nextUpAncestorsSQL returns, per container, the container itself and every
// live, visible container of a registered kind above it through ordered
// relations (up to nextUpMaxDepth). A hidden or trashed container maps to
// nothing.
func (s *Store) nextUpAncestorsSQL(ctx context.Context, containers []EntityID, kinds []string, libraries []LibraryID) (map[EntityID][]EntityID, error) {
	ancestors := map[EntityID][]EntityID{}
	kindPlaceholders, kindArgs := entityKindPlaceholders(kinds)
	libraryPlaceholders, libraryArgs := libraryIDPlaceholders(libraries)
	for start := 0; start < len(containers); start += engagementChunkSize {
		chunk := containers[start:min(start+engagementChunkSize, len(containers))]
		args := make([]any, 0, len(chunk)+2*(len(kindArgs)+len(libraryArgs))+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, kindArgs...)
		args = append(args, libraryArgs...)
		base := `SELECT e.id, e.id, 0
			FROM entity e
			WHERE e.id IN (` + sqlPlaceholders(len(chunk)) + `)
			  AND e.kind IN (` + kindPlaceholders + `) AND e.trashed_at_ms IS NULL
			  AND e.library_id IN (` + libraryPlaceholders + `)`
		err := s.nextUpWalkSQL(ctx, base, args, kindPlaceholders, libraryPlaceholders, kindArgs, libraryArgs, func(seed string, id EntityID) {
			ancestors[EntityID(seed)] = append(ancestors[EntityID(seed)], id)
		})
		if err != nil {
			return nil, err
		}
	}
	return ancestors, nil
}

// nextUpWalkSQL runs one bounded upward walk. base selects the starting
// (seed, entity, depth) rows; each step follows an ordered relation from an
// entity to a live container of a registered kind in a visible Library, so
// the walk stops at a hidden or trashed entity. visit receives each distinct
// (seed, entity) pair.
func (s *Store) nextUpWalkSQL(ctx context.Context, base string, baseArgs []any, kindPlaceholders, libraryPlaceholders string, kindArgs, libraryArgs []any, visit func(seed string, id EntityID)) error {
	args := make([]any, 0, len(baseArgs)+1+len(kindArgs)+len(libraryArgs))
	args = append(args, baseArgs...)
	args = append(args, nextUpMaxDepth)
	args = append(args, kindArgs...)
	args = append(args, libraryArgs...)
	// #nosec G202 -- only generated placeholders are interpolated; every value is a bound arg.
	rows, err := s.catalogR.QueryContext(ctx, `
		WITH RECURSIVE up(seed, id, depth) AS (
			`+base+`
			UNION
			SELECT up.seed, er.to_entity_id, up.depth + 1
			FROM up
			JOIN entity_relation er ON er.from_entity_id = up.id
			JOIN entity p ON p.id = er.to_entity_id
			WHERE up.depth < ? AND er.sort_order IS NOT NULL
			  AND p.kind IN (`+kindPlaceholders+`) AND p.trashed_at_ms IS NULL
			  AND p.library_id IN (`+libraryPlaceholders+`)
		)
		SELECT DISTINCT seed, id FROM up ORDER BY seed, id
	`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var seed string
		var id EntityID
		if err := rows.Scan(&seed, &id); err != nil {
			return err
		}
		visit(seed, id)
	}
	return rows.Err()
}

// nextUpGroupSQL returns the next-up group of an ordered container: when the
// container relates to a parent container through an ordered relation, the
// parent and every container related to it the same way, in sort order (the
// container among them); otherwise the container alone. kinds are the
// registered container kinds; an ordered link to any other kind (a credited
// person, a category) is never a parent. A trashed parent or sibling, or one in
// a Library hidden under the filter, takes no part.
func (s *Store) nextUpGroupSQL(ctx context.Context, containerID EntityID, kinds []string, libraries []LibraryID) (EntityID, []EntityID, error) {
	kindPlaceholders, kindArgs := entityKindPlaceholders(kinds)
	libraryPlaceholders, libraryArgs := libraryIDPlaceholders(libraries)
	args := append([]any{containerID}, kindArgs...)
	args = append(args, libraryArgs...)
	args = append(args, kindArgs...)
	args = append(args, libraryArgs...)
	// #nosec G202 -- only generated placeholders are interpolated; every value is a bound arg.
	rows, err := s.catalogR.QueryContext(ctx, `
		WITH parent AS (
			SELECT er.relation, er.to_entity_id
			FROM entity_relation er
			JOIN entity p ON p.id = er.to_entity_id
			WHERE er.from_entity_id = ? AND er.sort_order IS NOT NULL
			  AND p.kind IN (`+kindPlaceholders+`) AND p.trashed_at_ms IS NULL
			  AND p.library_id IN (`+libraryPlaceholders+`)
			ORDER BY er.relation, er.to_entity_id
			LIMIT 1
		)
		SELECT parent.to_entity_id, sibling.from_entity_id
		FROM parent
		JOIN entity_relation sibling
		  ON sibling.to_entity_id = parent.to_entity_id AND sibling.relation = parent.relation
		JOIN entity s ON s.id = sibling.from_entity_id AND s.kind IN (`+kindPlaceholders+`)
		  AND s.trashed_at_ms IS NULL AND s.library_id IN (`+libraryPlaceholders+`)
		WHERE sibling.sort_order IS NOT NULL
		ORDER BY sibling.sort_order, sibling.from_entity_id
	`, args...)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var group EntityID
	var siblings []EntityID
	for rows.Next() {
		var sibling EntityID
		if err := rows.Scan(&group, &sibling); err != nil {
			return "", nil, err
		}
		siblings = append(siblings, sibling)
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	if len(siblings) == 0 {
		return containerID, []EntityID{containerID}, nil
	}
	return group, siblings, nil
}

// nextUpFrontierSQL finds the frontier of containerID within its ordered
// siblings: its first visible non-extra, complete child the Profile has not
// watched, else the first such child of a later sibling, reading one sibling
// at a time and stopping at the first hit. A non-empty class skips children
// of other classes.
func (s *Store) nextUpFrontierSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, class MediaClass, containerID EntityID, siblings []EntityID) (*SourceItem, error) {
	after := false
	for _, sibling := range siblings {
		if sibling == containerID {
			after = true
		}
		if !after {
			continue
		}
		children, err := s.mediaForEntitySQL(ctx, sibling, filter, -1, 0, nil)
		if errors.Is(err, errVisibleEntityNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		frontier, err := s.nextUpFirstUnwatchedSQL(ctx, profileID, class, children)
		if err != nil || frontier != nil {
			return frontier, err
		}
	}
	return nil, nil
}

// nextUpAfterResumeSQL starts after the last resumable video in play order.
// Reverse traversal finds the boundary without reading earlier parts.
func (s *Store) nextUpAfterResumeSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, siblings []EntityID, held map[EntityID]bool, resumable map[MediaID]bool) (*SourceItem, error) {
	for i := len(siblings) - 1; i >= 0; i-- {
		if !held[siblings[i]] {
			continue
		}
		children, err := s.mediaForEntitySQL(ctx, siblings[i], filter, -1, 0, nil)
		if errors.Is(err, errVisibleEntityNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for j := len(children) - 1; j >= 0; j-- {
			if !resumable[children[j].ID] {
				continue
			}
			frontier, err := s.nextUpFirstUnwatchedSQL(ctx, profileID, MediaClassVideo, children[j+1:])
			if err != nil || frontier != nil || i+1 == len(siblings) {
				return frontier, err
			}
			return s.nextUpFrontierSQL(ctx, profileID, filter, MediaClassVideo, siblings[i+1], siblings[i+1:])
		}
	}
	return nil, nil
}

// nextUpFirstUnwatchedSQL returns the first of children, in order, that is not
// an Extra, not watched in the Profile's full progress (no recency window) and
// not an incomplete source. Extras are excluded from next-up by default: a
// trailer sharing the container must never be picked as the frontier child.
// mediaForEntitySQL is the shared funnel (also the explicit "extras of X"
// Source), so the exclusion is applied here at the shelf, not in it. A shelf
// offers no Version choice, so a child with a recorded premature EOF is
// skipped, as Continue Watching skips it. Children are checked in bounded
// chunks, and only the remaining candidates are stat-checked for EOF. A
// non-empty class skips children of any other media class.
func (s *Store) nextUpFirstUnwatchedSQL(ctx context.Context, profileID ProfileID, class MediaClass, children []SourceItem) (*SourceItem, error) {
	for start := 0; start < len(children); start += engagementChunkSize {
		chunk := children[start:min(start+engagementChunkSize, len(children))]
		ids := make([]MediaID, len(chunk))
		for i := range chunk {
			ids[i] = chunk[i].ID
		}
		extras, err := s.extraMediaIDsSQL(ctx, ids)
		if err != nil {
			return nil, err
		}
		if class != "" {
			other, err := s.nextUpClassMatchSQL(ctx, class, ids, false)
			if err != nil {
				return nil, err
			}
			for id := range other {
				extras[id] = true // skipped exactly as an Extra is
			}
		}
		watched, err := s.nextUpWatchedSQL(ctx, profileID, ids)
		if err != nil {
			return nil, err
		}
		var candidates []MediaID
		for _, id := range ids {
			if !extras[id] && !watched[id] {
				candidates = append(candidates, id)
			}
		}
		incomplete, err := s.incompleteMediaIDsSQL(ctx, candidates)
		if err != nil {
			return nil, err
		}
		for i := range chunk {
			id := chunk[i].ID
			if !extras[id] && !watched[id] && !incomplete[id] {
				return &chunk[i], nil
			}
		}
	}
	return nil, nil
}

// nextUpScanPages bounds how many nextUpRowLimit pages a class-filtered
// engagement scan reads (CORE-3331): plays of the other class must not starve
// the shelf, and the scan must stay bounded on long-running libraries.
const nextUpScanPages = 8

// nextUpEngagementSQL reads the Profile's most recent progress rows inside
// nextUpEngagementWindowMS, newest first, up to nextUpRowLimit. With a class
// it pages past rows of other classes, so a run of recent music cannot empty
// Up Next, until nextUpRowLimit rows of the class are found, the window runs
// out, or nextUpScanPages pages were read.
func (s *Store) nextUpEngagementSQL(ctx context.Context, profileID ProfileID, class MediaClass) (map[MediaID]int64, error) {
	windowStart := timeToMillis(s.serverNow().UTC()) - nextUpEngagementWindowMS
	// One read transaction keeps every page on the same snapshot, so a report
	// landing mid-scan cannot shift a row past the OFFSET window.
	tx, err := s.eventsR.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	engaged := map[MediaID]int64{}
	for page := 0; page < nextUpScanPages && len(engaged) < nextUpRowLimit; page++ {
		ids, updatedAt, err := nextUpProgressPageSQL(ctx, tx, profileID, windowStart, page*nextUpRowLimit)
		if err != nil {
			return nil, err
		}
		if class == "" {
			return updatedAt, nil
		}
		// Only Media the catalog positively places in the class count, so
		// progress on Media absent from this catalog cannot fill the scan.
		same := map[MediaID]bool{}
		if len(ids) > 0 {
			same, err = s.nextUpClassMatchSQL(ctx, class, ids, true)
			if err != nil {
				return nil, err
			}
		}
		for _, id := range ids {
			if same[id] && len(engaged) < nextUpRowLimit {
				engaged[id] = updatedAt[id]
			}
		}
		if len(ids) < nextUpRowLimit {
			break
		}
	}
	return engaged, nil
}

// nextUpProgressPageSQL reads one nextUpRowLimit page of the Profile's
// progress rows newer than windowStart, newest first.
func nextUpProgressPageSQL(ctx context.Context, tx *sql.Tx, profileID ProfileID, windowStart int64, offset int) ([]MediaID, map[MediaID]int64, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT media_id, updated_at_ms
		FROM playback_progress
		WHERE profile_id = ? AND updated_at_ms > ?
		ORDER BY updated_at_ms DESC, media_id
		LIMIT ? OFFSET ?
	`, profileID, windowStart, nextUpRowLimit, offset)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ids := make([]MediaID, 0, nextUpRowLimit)
	updatedAt := map[MediaID]int64{}
	for rows.Next() {
		var mediaID MediaID
		var at int64
		if err := rows.Scan(&mediaID, &at); err != nil {
			return nil, nil, err
		}
		ids = append(ids, mediaID)
		updatedAt[mediaID] = at
	}
	return ids, updatedAt, rows.Err()
}

// nextUpClassMatchSQL reads which of ids (at most engagementChunkSize) the
// catalog holds in class (same) or in another class (!same). Media absent from
// the catalog match neither.
func (s *Store) nextUpClassMatchSQL(ctx context.Context, class MediaClass, ids []MediaID, same bool) (map[MediaID]bool, error) {
	args := make([]any, 0, len(ids)+1)
	args = append(args, string(class))
	for _, id := range ids {
		args = append(args, id)
	}
	op := "<>"
	if same {
		op = "="
	}
	// #nosec G202 -- only a fixed operator and generated placeholders are interpolated; values are bound args.
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT id FROM media
		WHERE media_class `+op+` ? AND id IN (`+sqlPlaceholders(len(ids))+`)
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matched := map[MediaID]bool{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		matched[id] = true
	}
	return matched, rows.Err()
}

// nextUpWatchedSQL reads which of ids (at most engagementChunkSize) the
// Profile has watched, from its full progress with no recency window.
func (s *Store) nextUpWatchedSQL(ctx context.Context, profileID ProfileID, ids []MediaID) (map[MediaID]bool, error) {
	args := make([]any, 0, len(ids)+1)
	args = append(args, profileID)
	for _, id := range ids {
		args = append(args, id)
	}
	// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id FROM playback_progress
		WHERE profile_id = ? AND watched = 1 AND media_id IN (`+sqlPlaceholders(len(ids))+`)
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	watched := map[MediaID]bool{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		watched[id] = true
	}
	return watched, rows.Err()
}

// PlayedFilter narrows the recently-played and most-played Source kinds for
// the History page (CORE-3333). Query keeps Media whose title, or the title of
// an Entity linked to it (such as its artist or album), contains every term,
// folded for case and diacritics. PlayedAfter/PlayedBefore bound the last play
// in Unix milliseconds: after is inclusive, before exclusive, 0 is unbounded.
type PlayedFilter struct {
	Query        string
	PlayedAfter  int64
	PlayedBefore int64
}

// playedEntityScopeLocked returns the JSON array of the Media a visible Entity
// relates to, or nil when the query names no Entity. The array binds as one
// parameter read through json_each, so the played rows are probed by their
// (profile_id, media_id) key instead of ranked across the whole profile.
func (s *Store) playedEntityScopeLocked(ctx context.Context, filter LibraryFilter, entityID EntityID) (*string, error) {
	if entityID == "" {
		return nil, nil
	}
	items, err := s.mediaForEntitySQL(ctx, entityID, filter, -1, 0, nil)
	if err != nil {
		return nil, err
	}
	ids := make([]MediaID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	scope := string(encoded)
	return &scope, nil
}

// playedItemsSQL backs the recently-played and most-played Source kinds:
// the Profile's played Media in the given order, each summarised by its play
// count, narrowed by PlayedFilter before paging. A non-nil entityMedia (a JSON
// array of Media ids) keeps only those Media.
func (s *Store) playedItemsSQL(ctx context.Context, profileID ProfileID, filter LibraryFilter, played PlayedFilter, entityMedia *string, orderBy string, limit, offset int, filterBatch sourceBatchFilter) ([]SourceItem, error) {
	where := "profile_id = ? AND play_count > 0"
	args := []any{profileID}
	if entityMedia != nil {
		where += " AND media_id IN (SELECT value FROM json_each(?))"
		args = append(args, *entityMedia)
	}
	if played.PlayedAfter > 0 {
		where += " AND last_played_at_ms >= ?"
		args = append(args, played.PlayedAfter)
	}
	if played.PlayedBefore > 0 {
		where += " AND last_played_at_ms < ?"
		args = append(args, played.PlayedBefore)
	}
	var match engagementMatch
	if terms := strings.Fields(foldSearchText(played.Query)); len(terms) > 0 {
		match = func(ctx context.Context, visible map[MediaID]Media) (map[MediaID]bool, error) {
			return s.matchMediaTextLocked(ctx, visible, terms)
		}
	}
	return s.matchedEngagementPage(ctx, `
		SELECT media_id, play_count
		FROM playback_progress
		WHERE `+where+`
		ORDER BY `+orderBy, args, filter, limit, offset, false, match, filterBatch,
		func(rows *sql.Rows) (MediaID, func(Media) SourceItem, error) {
			var mediaID MediaID
			var playCount int
			if err := rows.Scan(&mediaID, &playCount); err != nil {
				return "", nil, err
			}
			return mediaID, func(media Media) SourceItem {
				summary := "1 play"
				if playCount != 1 {
					summary = strconv.Itoa(playCount) + " plays"
				}
				return SourceItem{ID: media.ID, Kind: "media", Title: media.Title, Summary: summary}
			}, nil
		})
}

// matchMediaTextLocked keeps the visible Media whose title together with the
// titles of the Entities linked to it contains every folded term.
func (s *Store) matchMediaTextLocked(ctx context.Context, visible map[MediaID]Media, terms []string) (map[MediaID]bool, error) {
	ids := make([]MediaID, 0, len(visible))
	for id := range visible {
		ids = append(ids, id)
	}
	links, err := s.mediaEntityLinksLocked(ctx, ids)
	if err != nil {
		return nil, err
	}
	kept := make(map[MediaID]bool, len(visible))
	for id, media := range visible {
		parts := []string{media.Title}
		for _, link := range links[id] {
			parts = append(parts, link.Title)
		}
		haystack := foldSearchText(strings.Join(parts, " "))
		match := true
		for _, term := range terms {
			if !strings.Contains(haystack, term) {
				match = false
				break
			}
		}
		kept[id] = match
	}
	return kept, nil
}

// ListeningStats is the Profile-scoped playback rollup for music-style summary
// surfaces. All aggregation starts from rows whose Media survives LibraryFilter,
// so hidden/restricted-unrevealed/Sealed items do not affect counts or ordering.
type ListeningStats struct {
	Period     string
	TopTracks  []ListeningStatsItem
	TopArtists []ListeningStatsItem
	TopAlbums  []ListeningStatsItem
	Summary    ListeningPeriodSummary
}

type ListeningStatsItem struct {
	ID        string
	Kind      string
	Title     string
	PlayCount int
	libraryID LibraryID
}

type ListeningPeriodSummary struct {
	Plays       int
	TrackCount  int
	ArtistCount int
	AlbumCount  int
}

type listeningPlay struct {
	libraryID    LibraryID
	mediaID      MediaID
	title        string
	playCount    int
	lastPlayedMS int64
}

// ListeningStatsFor returns recently-played/top-track/top-entity summaries for
// one Profile. artistKinds/albumKinds are plugin-owned entity kind names; Core
// groups only by those opaque strings.
func (s *Store) ListeningStatsFor(ctx context.Context, profileID ProfileID, filter LibraryFilter, period string, artistKinds, albumKinds []string, limit int) (ListeningStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ListeningStats{}, err
	}
	return s.listeningStatsForLocked(ctx, profileID, filter, period, artistKinds, albumKinds, limit)
}

func (s *Store) listeningStatsForLocked(ctx context.Context, profileID ProfileID, filter LibraryFilter, period string, artistKinds, albumKinds []string, limit int) (ListeningStats, error) {
	if profileID == "" {
		return ListeningStats{}, ValidationError("profile ID is required")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	startMS, label := listeningPeriodStart(period, s.serverNow())

	plays, err := s.visibleListeningPlaysLocked(ctx, profileID, filter, startMS)
	if err != nil {
		return ListeningStats{}, err
	}
	sort.Slice(plays, func(i, j int) bool {
		if plays[i].playCount != plays[j].playCount {
			return plays[i].playCount > plays[j].playCount
		}
		if plays[i].lastPlayedMS != plays[j].lastPlayedMS {
			return plays[i].lastPlayedMS > plays[j].lastPlayedMS
		}
		return plays[i].mediaID < plays[j].mediaID
	})

	stats := ListeningStats{Period: label}
	trackSeen := map[MediaID]bool{}
	for _, p := range plays {
		stats.Summary.Plays += p.playCount
		trackSeen[p.mediaID] = true
		if len(stats.TopTracks) < limit {
			stats.TopTracks = append(stats.TopTracks, ListeningStatsItem{
				ID: string(p.mediaID), Kind: "track", Title: p.title, PlayCount: p.playCount, libraryID: p.libraryID,
			})
		}
	}
	stats.Summary.TrackCount = len(trackSeen)

	visible, err := s.visibleLibraryIDsLocked(ctx, filter)
	if err != nil {
		return ListeningStats{}, err
	}
	libraries := make(map[LibraryID]bool, len(visible))
	for _, id := range visible {
		libraries[id] = true
	}
	stats.TopArtists, stats.Summary.ArtistCount, err = s.topListeningEntitiesLocked(ctx, libraries, plays, artistKinds, "artist", limit)
	if err != nil {
		return ListeningStats{}, err
	}
	stats.TopAlbums, stats.Summary.AlbumCount, err = s.topListeningEntitiesLocked(ctx, libraries, plays, albumKinds, "album", limit)
	if err != nil {
		return ListeningStats{}, err
	}
	return stats, nil
}

func (s *Store) listeningStatsSourceItems(ctx context.Context, profileID ProfileID, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	artistKinds := []string{"artist"}
	if query.Kind == "top-artists" && strings.TrimSpace(query.EntityKind) != "" {
		artistKinds = []string{strings.TrimSpace(query.EntityKind)}
	}
	albumKinds := []string{"album"}
	if query.Kind == "top-albums" && strings.TrimSpace(query.EntityKind) != "" {
		albumKinds = []string{strings.TrimSpace(query.EntityKind)}
	}
	stats, err := s.listeningStatsForLocked(ctx, profileID, filter, query.Value, artistKinds, albumKinds, limit+offset)
	if err != nil {
		return nil, err
	}
	var items []SourceItem
	switch query.Kind {
	case "top-tracks":
		items = listeningStatsSourceItemsFrom(stats.TopTracks, "media")
	case "top-artists":
		items = listeningStatsSourceItemsFrom(stats.TopArtists, "entity")
	case "top-albums":
		items = listeningStatsSourceItemsFrom(stats.TopAlbums, "entity")
	case "listening-summary":
		items = []SourceItem{{
			ID:      MediaID(stats.Period),
			Kind:    "listening-summary",
			Title:   stats.Period,
			Summary: strconv.Itoa(stats.Summary.Plays) + " plays across " + strconv.Itoa(stats.Summary.TrackCount) + " tracks",
		}}
	}
	if offset >= len(items) {
		return []SourceItem{}, nil
	}
	items = items[offset:]
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func listeningStatsSourceItemsFrom(stats []ListeningStatsItem, sourceKind string) []SourceItem {
	items := make([]SourceItem, len(stats))
	for i, item := range stats {
		summary := "1 play"
		if item.PlayCount != 1 {
			summary = strconv.Itoa(item.PlayCount) + " plays"
		}
		kind := sourceKind
		if kind == "" {
			kind = item.Kind
		}
		items[i] = SourceItem{ID: MediaID(item.ID), Kind: kind, Title: item.Title, LibraryID: item.libraryID, Summary: summary}
	}
	return items
}

// listeningPeriodStart resolves "year" against now, the store clock (CORE-0582).
func listeningPeriodStart(period string, now time.Time) (int64, string) {
	now = now.UTC()
	if period == "" || period == "all" {
		return 0, "all"
	}
	if year, err := strconv.Atoi(period); err == nil && year >= 1 {
		return timeToMillis(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)), period
	}
	if period == "year" {
		return timeToMillis(time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC)), strconv.Itoa(now.Year())
	}
	return 0, "all"
}

func (s *Store) visibleListeningPlaysLocked(ctx context.Context, profileID ProfileID, filter LibraryFilter, startMS int64) ([]listeningPlay, error) {
	query := `
		SELECT media_id, play_count, COALESCE(last_played_at_ms, updated_at_ms)
		FROM playback_progress
		WHERE profile_id = ? AND play_count > 0`
	args := []any{profileID}
	if startMS > 0 {
		query += ` AND COALESCE(last_played_at_ms, updated_at_ms) >= ?`
		args = append(args, startMS)
	}
	rows, err := s.eventsR.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct {
		mediaID      MediaID
		playCount    int
		lastPlayedMS int64
	}
	var raw []row
	var ids []MediaID
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.mediaID, &r.playCount, &r.lastPlayedMS); err != nil {
			return nil, err
		}
		raw = append(raw, r)
		ids = append(ids, r.mediaID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	extras, err := s.extraMediaIDsSQL(ctx, ids)
	if err != nil {
		return nil, err
	}
	plays := make([]listeningPlay, 0, len(raw))
	for _, r := range raw {
		media, ok := visible[r.mediaID]
		if !ok || extras[r.mediaID] {
			continue
		}
		plays = append(plays, listeningPlay{
			mediaID: r.mediaID, libraryID: media.LibraryID, title: media.Title, playCount: r.playCount, lastPlayedMS: r.lastPlayedMS,
		})
	}
	return plays, nil
}

func (s *Store) topListeningEntitiesLocked(ctx context.Context, libraries map[LibraryID]bool, plays []listeningPlay, kinds []string, kindLabel string, limit int) ([]ListeningStatsItem, int, error) {
	if len(plays) == 0 || len(kinds) == 0 {
		return []ListeningStatsItem{}, 0, nil
	}
	playByMedia := map[MediaID]listeningPlay{}
	ids := make([]MediaID, 0, len(plays))
	for _, p := range plays {
		playByMedia[p.mediaID] = p
		ids = append(ids, p.mediaID)
	}
	kindSet := map[string]bool{}
	for _, k := range kinds {
		if k = strings.TrimSpace(k); k != "" {
			kindSet[k] = true
		}
	}
	if len(kindSet) == 0 {
		return []ListeningStatsItem{}, 0, nil
	}

	type agg struct {
		id           EntityID
		libraryID    LibraryID
		title        string
		playCount    int
		lastPlayedMS int64
	}
	byEntity := map[EntityID]*agg{}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		chunk := ids[start:min(start+chunkSize, len(ids))]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := s.catalogR.QueryContext(ctx, `
			SELECT e.id, e.kind, e.title, e.library_id, er.to_media_id
			FROM entity_relation er
			JOIN entity e ON e.id = er.from_entity_id
			WHERE e.trashed_at_ms IS NULL AND er.to_media_id IN (`+strings.Join(placeholders, ", ")+`)
		`, args...)
		if err != nil {
			return nil, 0, err
		}
		for rows.Next() {
			var entityID EntityID
			var kind, title string
			var libraryID LibraryID
			var mediaID MediaID
			if err := rows.Scan(&entityID, &kind, &title, &libraryID, &mediaID); err != nil {
				_ = rows.Close()
				return nil, 0, err
			}
			if !kindSet[kind] || !libraries[libraryID] {
				continue
			}
			p := playByMedia[mediaID]
			a := byEntity[entityID]
			if a == nil {
				a = &agg{id: entityID, libraryID: libraryID, title: title}
				byEntity[entityID] = a
			}
			a.playCount += p.playCount
			if p.lastPlayedMS > a.lastPlayedMS {
				a.lastPlayedMS = p.lastPlayedMS
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		_ = rows.Close()
	}
	entities := make([]agg, 0, len(byEntity))
	for _, a := range byEntity {
		entities = append(entities, *a)
	}
	sort.Slice(entities, func(i, j int) bool {
		if entities[i].playCount != entities[j].playCount {
			return entities[i].playCount > entities[j].playCount
		}
		if entities[i].lastPlayedMS != entities[j].lastPlayedMS {
			return entities[i].lastPlayedMS > entities[j].lastPlayedMS
		}
		return entities[i].id < entities[j].id
	})
	out := make([]ListeningStatsItem, 0, min(limit, len(entities)))
	for _, e := range entities {
		if len(out) >= limit {
			break
		}
		out = append(out, ListeningStatsItem{ID: string(e.id), Kind: kindLabel, Title: e.title, PlayCount: e.playCount, libraryID: e.libraryID})
	}
	return out, len(entities), nil
}
