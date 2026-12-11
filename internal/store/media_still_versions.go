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

// opKindGroupStillVersion journals a scan grouping that moved standalone
// still images onto one Media as its Versions and left each emptied Media in
// Trash as a tombstone. Like a motion pairing, the tombstone is not
// restorable on its own and the grouping is not undoable as a batch.
const opKindGroupStillVersion = "group-still-version"

// stillParkLabel prefixes the transient label a grouping parks each file
// under while it relabels; the file's own fingerprint makes it unique.
const stillParkLabel = "grouping:"

// StillVersionRule labels the files of one still-image group: paths are the
// group's live files (same directory, same case-folded stem), sorted. It
// returns one Version label per path, in order, and false when the files must
// stay separate Media. Exactly one label must be "" (the default Version) and
// the labels must be distinct. The rule is the caller's: the store only
// groups by directory and stem and never reads meaning into a format.
type StillVersionRule func(paths []string) ([]string, bool)

// StillVersionGroup is one group a grouping pass put on Survivor; Merged are
// the Media it emptied and trashed.
type StillVersionGroup struct {
	Survivor MediaID
	Merged   []MediaID
}

type stillCandidate struct {
	media       MediaID
	rowid       int64
	path        string
	fingerprint string
	label       string
	files       int // live files of the Media, any Version or Part
	partZero    int // live part-0 files of the Media
	target      string
}

// GroupStillVersions groups the still images of library that share a
// directory and case-folded filename stem into Versions of one Media
// (ADR-0045 amendment A.3), with rule choosing each file's label. The Media
// with the most live files survives; on a tie the one carrying user-authored
// state (StillVersionRule never decides that), else the one holding the
// default-labelled file. Every other member must be a single-file Media with
// no user-authored state; otherwise the group stays as it is (fail closed).
// The survivor's files are relabelled, the others' files move onto it, and
// the emptied Media go to Trash. A group already on one Media is left alone,
// so a rescan changes nothing. Encrypted Libraries, and every Library while
// Trash is disabled, are left alone.
func (s *Store) GroupStillVersions(ctx context.Context, library LibraryID, rule StillVersionRule, now time.Time) ([]StillVersionGroup, error) {
	if rule == nil {
		return nil, nil
	}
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
	candidates, err := stillCandidatesSQL(ctx, s.catalogR, library)
	if err != nil {
		return nil, err
	}
	var planned [][]stillCandidate
	for _, group := range groupStillCandidates(candidates) {
		ordered, ok, err := s.planStillGroupLocked(ctx, group, rule)
		if err != nil {
			return nil, err
		}
		if ok {
			planned = append(planned, ordered)
		}
	}
	if len(planned) == 0 {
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
	if err := insertBatchTx(ctx, tx, batchID, opKindGroupStillVersion, now); err != nil {
		return nil, err
	}
	var grouped []StillVersionGroup
	seq := 0
	for _, group := range planned {
		done, err := groupStillVersionsTx(ctx, tx, group, now)
		if err != nil {
			return nil, err
		}
		if !done {
			continue
		}
		result := StillVersionGroup{Survivor: group[0].media}
		for _, member := range group[1:] {
			journal, err := json.Marshal(partSlot{Fingerprint: member.fingerprint, MediaID: member.media, Version: member.label})
			if err != nil {
				return nil, err
			}
			if err := appendBatchItemTx(ctx, tx, batchID, seq, member.media, journal); err != nil {
				return nil, err
			}
			seq++
			result.Merged = append(result.Merged, member.media)
		}
		grouped = append(grouped, result)
	}
	if len(grouped) == 0 {
		return nil, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	deleted := mediaDeletedPayload(library)
	for _, group := range grouped {
		for _, id := range group.Merged {
			s.emitPartEditEvent(ctx, MediaEventDeleted, id, deleted, now)
			if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
				OccurredAt: now,
				Action:     ActivityMediaTrash,
				TargetType: "media",
				TargetID:   string(id),
				LibraryID:  library,
			}); err != nil {
				return grouped, err
			}
		}
		s.emitPartEditEvent(ctx, MediaEventUpdated, group.Survivor, nil, now)
	}
	return grouped, nil
}

// stillCandidatesSQL reads every live part-0 primary file of a live image
// Media in library that is no Extra and in no Media relation.
func stillCandidatesSQL(ctx context.Context, db *sql.DB, library LibraryID) ([]stillCandidate, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.rowid, f.path, f.content_fingerprint, f.version_label,
		  (SELECT COUNT(*) FROM media_file o WHERE o.media_id = m.id AND o.missing_at_ms IS NULL),
		  (SELECT COUNT(*) FROM media_file o WHERE o.media_id = m.id AND o.missing_at_ms IS NULL AND o.part_ordinal = 0)
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL AND m.media_class = ? AND m.extra = 0
		  AND f.part_ordinal = 0 AND f.part_role = ''
		  AND NOT EXISTS (SELECT 1 FROM media_relation r WHERE r.from_media_id = m.id OR r.to_media_id = m.id)
		ORDER BY f.path, m.id
	`, library, MediaClassImage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stillCandidate
	for rows.Next() {
		var c stillCandidate
		if err := rows.Scan(&c.media, &c.rowid, &c.path, &c.fingerprint, &c.label, &c.files, &c.partZero); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// groupStillCandidates buckets candidates by directory and case-folded stem,
// keeping buckets of two or more files, each sorted by path.
func groupStillCandidates(candidates []stillCandidate) [][]stillCandidate {
	buckets := map[string][]stillCandidate{}
	for _, c := range candidates {
		base := filepath.Base(c.path)
		key := filepath.Dir(c.path) + "\x00" + strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
		buckets[key] = append(buckets[key], c)
	}
	var groups [][]stillCandidate
	for _, key := range slices.Sorted(maps.Keys(buckets)) {
		if group := buckets[key]; len(group) > 1 {
			groups = append(groups, group)
		}
	}
	return groups
}

// planStillGroupLocked applies rule to group and orders it survivor first,
// each member carrying its target label. It reports false when the group
// must stay as it is: the rule refuses, the files already sit on one Media,
// the survivor holds a part-0 file outside the group, or another member is
// not a single-file Media free of user-authored state.
func (s *Store) planStillGroupLocked(ctx context.Context, group []stillCandidate, rule StillVersionRule) ([]stillCandidate, bool, error) {
	paths := make([]string, len(group))
	for i, c := range group {
		paths[i] = c.path
	}
	labels, ok := rule(paths)
	if !ok || len(labels) != len(group) || !validStillLabels(labels) {
		return nil, false, nil
	}
	members := map[MediaID]int{}
	for i := range group {
		group[i].target = labels[i]
		members[group[i].media]++
	}
	if len(members) < 2 {
		return nil, false, nil
	}
	authored := map[MediaID]bool{}
	for id := range members {
		yes, err := s.mediaUserAuthoredLocked(ctx, id)
		if err != nil {
			return nil, false, err
		}
		authored[id] = yes
	}
	survivor := group[0]
	for _, c := range group[1:] {
		if stillSurvivorBefore(c, survivor, authored) {
			survivor = c
		}
	}
	if survivor.partZero != members[survivor.media] {
		return nil, false, nil
	}
	ordered := []stillCandidate{}
	for _, c := range group {
		if c.media == survivor.media {
			ordered = append(ordered, c)
		}
	}
	for _, c := range group {
		if c.media == survivor.media {
			continue
		}
		if c.files != 1 || authored[c.media] {
			return nil, false, nil
		}
		ordered = append(ordered, c)
	}
	return ordered, true, nil
}

// stillSurvivorBefore reports whether a beats b as a group's survivor: more
// live files, then user-authored state, then the default-labelled file, then
// the earlier import.
func stillSurvivorBefore(a, b stillCandidate, authored map[MediaID]bool) bool {
	if a.files != b.files {
		return a.files > b.files
	}
	if authored[a.media] != authored[b.media] {
		return authored[a.media]
	}
	if (a.target == "") != (b.target == "") {
		return a.target == ""
	}
	return a.rowid < b.rowid
}

func validStillLabels(labels []string) bool {
	seen := map[string]bool{}
	defaults := 0
	for _, label := range labels {
		if seen[label] || !ValidMediaVersionLabel(label) {
			return false
		}
		seen[label] = true
		if label == "" {
			defaults++
		}
	}
	return defaults == 1
}

// groupStillVersionsTx moves group (survivor first) onto the survivor under
// the planned labels and trashes the emptied Media. Each file is first parked
// under a label only it can hold, so relabelling never trips the slot unique
// index. When a file moved since the plan read it, the group rolls back to its
// savepoint and reports false; the other groups of the pass still apply.
func groupStillVersionsTx(ctx context.Context, tx *sql.Tx, group []stillCandidate, now time.Time) (bool, error) {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT still_group`); err != nil {
		return false, err
	}
	rollback := func() (bool, error) {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO still_group`); err != nil {
			return false, err
		}
		_, err := tx.ExecContext(ctx, `RELEASE still_group`)
		return false, err
	}
	survivor := group[0].media
	priorFirst, err := firstVersionFingerprintSQL(ctx, tx, survivor)
	if err != nil {
		return false, err
	}
	for _, c := range group {
		result, err := tx.ExecContext(ctx, `
			UPDATE media_file SET media_id = ?, version_label = ?
			WHERE content_fingerprint = ? AND media_id = ? AND version_label = ? AND part_ordinal = 0
			  AND part_role = '' AND missing_at_ms IS NULL
			  AND EXISTS (SELECT 1 FROM media WHERE id = ? AND trashed_at_ms IS NULL)
		`, survivor, stillParkLabel+c.fingerprint, c.fingerprint, c.media, c.label, c.media)
		if err != nil {
			return false, err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			if err != nil {
				return false, err
			}
			return rollback()
		}
	}
	for _, c := range group {
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file SET version_label = ? WHERE content_fingerprint = ? AND media_id = ? AND version_label = ?
		`, c.target, c.fingerprint, survivor, stillParkLabel+c.fingerprint); err != nil {
			if isUniqueConstraint(err) {
				return rollback()
			}
			return false, err
		}
	}
	for _, c := range group[1:] {
		if c.media == survivor {
			continue
		}
		if _, err := setMediaTrashedAt(ctx, tx, c.media, now); err != nil {
			return false, err
		}
	}
	// The Media row's probe facts describe its first Version. When a moved
	// file became first, the row takes that file's facts from its old Media.
	first, err := firstVersionFingerprintSQL(ctx, tx, survivor)
	if err != nil {
		return false, err
	}
	if first != priorFirst {
		for _, c := range group[1:] {
			if c.media == survivor || c.fingerprint != first {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE media SET (container, codec, duration_seconds, video_width, video_height) =
				  (SELECT container, codec, duration_seconds, video_width, video_height FROM media WHERE id = ?)
				WHERE id = ?
			`, c.media, survivor); err != nil {
				return false, err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `RELEASE still_group`)
	return err == nil, err
}
