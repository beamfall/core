package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// PartRoleMotion marks a Part as the short companion clip of the still at Part
// 0 of the same Version (ADR-0045 amendment A.1). It sits at part_ordinal 1,
// never alongside sequential Parts, and no sequential timeline, resume point
// or completion counts it.
const PartRoleMotion = "motion"

// PairingKeyField is the Media field a plugin or local extractor fills with
// an opaque pairing key (ADR-0045 amendment A.2). Core compares keys only for
// equality within one directory and never reads meaning into them.
const PairingKeyField = "pairing-key"

// CaptureTimeField is the Media field an extractor fills with the embedded
// capture time as RFC 3339 with its UTC offset (ADR-0045 amendment A.2.1.3).
// A value without an offset, or from file mtime or a filename, must not be
// written; one that does not parse is ignored.
const CaptureTimeField = "capture-time"

// MotionCaptureWindow is how far apart two embedded capture times may be for
// the stem fallback to pair them.
const MotionCaptureWindow = 3 * time.Second

// MaxMotionStemSeconds bounds the same-directory stem fallback: only a clip
// this short (and known to be) pairs by filename alone.
const MaxMotionStemSeconds = 10

// opKindPairMotionPart journals a scan pairing that moved a standalone clip
// onto a still's Media as its motion Part and left the clip's Media in Trash
// as an empty tombstone. The tombstone is not restorable on its own (its file
// lives on the still's Media), and the pairing is not undoable as a batch.
const opKindPairMotionPart = "pair-motion-part"

// motionStemContainers are the clip extensions the stem fallback accepts.
var motionStemContainers = map[string]bool{".mov": true, ".mp4": true}

// MotionPairing is one clip a pairing pass moved onto a still's Media.
type MotionPairing struct {
	Still MediaID
	Clip  MediaID
	Path  string
}

type motionCandidate struct {
	media       MediaID
	path        string
	fingerprint string
	version     string
	duration    int
	key         string
	still       bool
	captured    time.Time
	hasCapture  bool
}

// PairMotionParts pairs each standalone short clip in library with the still
// it belongs to (ADR-0045 amendment A.2): the clip's file becomes Part 1 with
// part_role 'motion' on the still's Media, and the clip's emptied Media moves
// to Trash. A pairing key from PairingKeyField matches first; a clip with no
// key match pairs with the same-directory still of the same case-folded stem
// when it is a .mov or .mp4 of known duration up to MaxMotionStemSeconds and,
// if both files carry a CaptureTimeField, the times agree within
// MotionCaptureWindow. Pinned files (an unpaired pair) never pair again.
// Files whose keys differ never pair, and a key or stem more than one still
// or clip claims pairs nothing (fail closed). A clip with user-authored state
// (favourites, ratings, watchlist entries, Collection membership or locked
// fields) stays standalone. Encrypted Libraries, and every Library while
// Trash is disabled, are left alone.
func (s *Store) PairMotionParts(ctx context.Context, library LibraryID, now time.Time) ([]MotionPairing, error) {
	if err := s.guardPartEdit(); err != nil {
		return nil, err
	}
	if s.trashDisabled {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardPartEditLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, library)
	if err != nil || plane.encrypted {
		return nil, err
	}
	now = now.UTC()
	candidates, err := motionCandidatesSQL(ctx, s.catalogR, library)
	if err != nil {
		return nil, err
	}
	pairs := matchMotionCandidates(candidates)
	if len(pairs) == 0 {
		return nil, nil
	}
	var kept [][2]motionCandidate
	for _, pair := range pairs {
		authored, err := s.mediaUserAuthoredLocked(ctx, pair[1].media)
		if err != nil {
			return nil, err
		}
		if !authored {
			kept = append(kept, pair)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	batchID, err := newBatchID()
	if err != nil {
		return nil, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := insertBatchTx(ctx, tx, batchID, opKindPairMotionPart, now); err != nil {
		return nil, err
	}
	var paired []MotionPairing
	for _, pair := range kept {
		still, clip := pair[0], pair[1]
		moved, err := pairMotionPartTx(ctx, tx, still, clip, now)
		if err != nil {
			return nil, err
		}
		if !moved {
			continue
		}
		journal, err := json.Marshal(partSlot{Fingerprint: clip.fingerprint, MediaID: clip.media, Version: clip.version})
		if err != nil {
			return nil, err
		}
		if err := appendBatchItemTx(ctx, tx, batchID, len(paired), clip.media, journal); err != nil {
			return nil, err
		}
		paired = append(paired, MotionPairing{Still: still.media, Clip: clip.media, Path: clip.path})
	}
	if len(paired) == 0 {
		return nil, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	deleted := mediaDeletedPayload(library)
	for _, pairing := range paired {
		s.emitPartEditEvent(ctx, MediaEventDeleted, pairing.Clip, deleted, now)
		s.emitPartEditEvent(ctx, MediaEventUpdated, pairing.Still, nil, now)
		if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
			OccurredAt: now,
			Action:     ActivityMediaTrash,
			TargetType: "media",
			TargetID:   string(pairing.Clip),
			LibraryID:  library,
		}); err != nil {
			return paired, err
		}
	}
	return paired, nil
}

// motionCandidatesSQL reads every live still and single-file clip of library
// that a pairing could join: an available file at Part 0 with no role on a
// Media in no relation. A still sits in the default Version with no Part
// beside it; other Versions of its Media (a grouped companion still, ADR-0045
// amendment A.3) do not stop it pairing, and the motion Part joins the
// default Version only.
func motionCandidatesSQL(ctx context.Context, db *sql.DB, library LibraryID) ([]motionCandidate, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.media_class, m.duration_seconds, f.path, f.content_fingerprint, f.version_label,
		       COALESCE((SELECT value FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?), ''),
		       COALESCE((SELECT value FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?), '')
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL AND m.media_class IN (?, ?)
		  AND f.part_ordinal = 0 AND f.part_role = '' AND f.part_pinned = 0 AND (m.media_class = ? OR f.version_label = '')
		  AND NOT EXISTS (SELECT 1 FROM media_file o WHERE o.media_id = m.id AND o.id <> f.id
		                  AND (m.media_class = ? OR o.version_label = f.version_label))
		  AND NOT EXISTS (SELECT 1 FROM media_relation r WHERE r.from_media_id = m.id OR r.to_media_id = m.id)
		ORDER BY f.path, m.id
	`, PairingKeyField, CaptureTimeField, library, MediaClassImage, MediaClassVideo, MediaClassVideo, MediaClassVideo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []motionCandidate
	for rows.Next() {
		var c motionCandidate
		var class MediaClass
		var captured string
		if err := rows.Scan(&c.media, &class, &c.duration, &c.path, &c.fingerprint, &c.version, &c.key, &captured); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(captured)); err == nil {
			c.captured, c.hasCapture = t, true
		}
		c.still = class == MediaClassImage
		c.key = strings.ToLower(strings.TrimSpace(c.key))
		out = append(out, c)
	}
	return out, rows.Err()
}

// matchMotionCandidates returns (still, clip) pairs: explicit keys first, then
// the stem fallback for whatever no key paired. A key or stem claimed by more
// than one still or more than one clip in a directory pairs nothing, and a
// file in such a collision is not offered to the fallback either.
func matchMotionCandidates(candidates []motionCandidate) [][2]motionCandidate {
	type slot struct{ stills, clips []int }
	group := func(keyOf func(motionCandidate) string, eligible func(int) bool) map[string]*slot {
		groups := map[string]*slot{}
		for i, c := range candidates {
			key := keyOf(c)
			if key == "" || !eligible(i) {
				continue
			}
			key = filepath.Dir(c.path) + "\x00" + key
			g := groups[key]
			if g == nil {
				g = &slot{}
				groups[key] = g
			}
			if c.still {
				g.stills = append(g.stills, i)
			} else {
				g.clips = append(g.clips, i)
			}
		}
		return groups
	}
	used := make([]bool, len(candidates))
	var pairs [][2]motionCandidate
	take := func(groups map[string]*slot, allowed func(still, clip motionCandidate) bool) {
		for _, key := range slices.Sorted(maps.Keys(groups)) {
			g := groups[key]
			if len(g.stills) == 0 || len(g.clips) == 0 {
				continue
			}
			if len(g.stills) > 1 || len(g.clips) > 1 {
				for _, i := range append(g.stills, g.clips...) {
					used[i] = true
				}
				continue
			}
			still, clip := candidates[g.stills[0]], candidates[g.clips[0]]
			if !allowed(still, clip) {
				continue
			}
			used[g.stills[0]], used[g.clips[0]] = true, true
			pairs = append(pairs, [2]motionCandidate{still, clip})
		}
	}
	keyed := group(func(c motionCandidate) string { return c.key }, func(int) bool { return true })
	take(keyed, func(motionCandidate, motionCandidate) bool { return true })
	stemmed := group(motionStemKey, func(i int) bool { return !used[i] })
	take(stemmed, func(still, clip motionCandidate) bool {
		if still.key != "" && clip.key != "" && still.key != clip.key {
			return false
		}
		return capturesAgree(still, clip)
	})
	return pairs
}

// capturesAgree reports whether two files' embedded capture times are within
// MotionCaptureWindow. Files that do not both carry one are not checked.
func capturesAgree(a, b motionCandidate) bool {
	if !a.hasCapture || !b.hasCapture {
		return true
	}
	return a.captured.Sub(b.captured).Abs() <= MotionCaptureWindow
}

// motionStemKey is a candidate's case-folded filename stem, or "" for a clip
// the stem fallback may not pair.
func motionStemKey(c motionCandidate) string {
	base := filepath.Base(c.path)
	ext := strings.ToLower(filepath.Ext(base))
	if !c.still && (!motionStemContainers[ext] || c.duration <= 0 || c.duration > MaxMotionStemSeconds) {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
}

// mediaUserAuthoredLocked reports whether a person shaped id: a favourite,
// rating or watchlist entry in any Profile, membership of a Collection, or a
// field written by hand or locked by a sidecar or identification. A pairing
// that would trash such a Media fails closed instead.
func (s *Store) mediaUserAuthoredLocked(ctx context.Context, id MediaID) (bool, error) {
	var authored bool
	if err := s.catalogR.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM collection_media WHERE media_id = ?)
		    OR EXISTS (SELECT 1 FROM media_field_provenance WHERE media_id = ? AND source IN ('manual', 'local', 'operator'))
	`, id, id).Scan(&authored); err != nil || authored {
		return authored, err
	}
	err := s.eventsR.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM media_favorite WHERE media_id = ?)
		    OR EXISTS (SELECT 1 FROM item_rating WHERE target_kind = 'media' AND target_id = ?)
		    OR EXISTS (SELECT 1 FROM watchlist_item WHERE target_kind = 'media' AND target_id = ?)
	`, id, id, id).Scan(&authored)
	return authored, err
}

// pairMotionPartTx moves clip's file onto still's Media as its motion Part and
// trashes the clip's Media, when both still look as the candidate read saw
// them. It reports false, changing nothing, when either moved since.
func pairMotionPartTx(ctx context.Context, tx *sql.Tx, still, clip motionCandidate, now time.Time) (bool, error) {
	result, err := tx.ExecContext(ctx, `
		UPDATE media_file SET media_id = ?, version_label = ?, part_ordinal = 1, part_role = ?
		WHERE content_fingerprint = ? AND media_id = ? AND part_ordinal = 0 AND part_role = '' AND missing_at_ms IS NULL
		  AND EXISTS (SELECT 1 FROM media WHERE id = ? AND trashed_at_ms IS NULL)
		  AND EXISTS (SELECT 1 FROM media_file s WHERE s.media_id = ? AND s.content_fingerprint = ?
		              AND s.part_ordinal = 0 AND s.part_role = '' AND s.missing_at_ms IS NULL)
		  AND NOT EXISTS (SELECT 1 FROM media_file o WHERE o.media_id = ? AND o.version_label = ? AND o.content_fingerprint <> ?)
	`, still.media, still.version, PartRoleMotion, clip.fingerprint, clip.media,
		still.media, still.media, still.fingerprint, still.media, still.version, still.fingerprint)
	if err != nil {
		if isUniqueConstraint(err) {
			return false, nil
		}
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := setMediaTrashedAt(ctx, tx, clip.media, now); err != nil {
		return false, err
	}
	return true, nil
}
