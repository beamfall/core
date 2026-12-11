package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// Part roles a MediaPart can carry (CORE-2987). They are generic: a primary
// Part is the Media's own file and a motion Part is a short clip paired to it.
const (
	MediaPartRolePrimary = "primary"
	MediaPartRoleMotion  = "motion"
)

// MotionPartMaxSeconds bounds the clip a still pairs with: a motion Part is a
// short capture beside the still, never a feature sharing its basename.
const MotionPartMaxSeconds = 10

// motionPartExtensions are the containers a paired motion file arrives in.
var motionPartExtensions = map[string]bool{".mov": true}

// MediaPart is one file of a Media with the role it plays.
type MediaPart struct {
	Role string
	File MediaFile
}

// MediaParts returns the available files of a visible Media as Parts: its own
// files as primary Parts, then the paired motion file, if any, as a motion
// Part. A Media the filter hides reads as not found, and a motion Media the
// filter hides, that is trashed or whose file is missing adds no Part.
func (s *Store) MediaParts(ctx context.Context, id MediaID, filter LibraryFilter) ([]MediaPart, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.visibleMediaSQL(ctx, id, filter); err != nil {
		return nil, err
	}
	files, err := s.mediaFilesForMediaSQL(ctx, id)
	if err != nil {
		return nil, err
	}
	parts := make([]MediaPart, 0, len(files)+1)
	for _, file := range files {
		parts = append(parts, MediaPart{Role: MediaPartRolePrimary, File: file})
	}
	motionID, err := s.motionMediaIDLocked(ctx, id)
	if err != nil || motionID == "" {
		return parts, err
	}
	motion, err := s.visibleMediaSQL(ctx, motionID, filter)
	var hidden ValidationError
	if errors.As(err, &hidden) {
		return parts, nil
	}
	if err != nil {
		return nil, err
	}
	if motion.Class != MediaClassVideo {
		return parts, nil
	}
	motionFiles, err := s.mediaFilesForMediaSQL(ctx, motionID)
	if err != nil {
		return nil, err
	}
	if len(motionFiles) > 0 {
		parts = append(parts, MediaPart{Role: MediaPartRoleMotion, File: motionFiles[0]})
	}
	return parts, nil
}

// motionMediaIDLocked returns the Media holding id's paired motion file, or ""
// when id has none. Caller holds s.mu (read).
func (s *Store) motionMediaIDLocked(ctx context.Context, id MediaID) (MediaID, error) {
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", err
	}
	var motionID MediaID
	err = plane.reader.QueryRowContext(ctx,
		`SELECT motion_media_id FROM media_motion_part WHERE media_id = ?`, id).Scan(&motionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return motionID, err
}

// motionCandidate is one untrashed, unpaired image or short video Media file
// that basename pairing considers.
type motionCandidate struct {
	mediaID MediaID
	class   MediaClass
	path    string
}

// motionPairingBasename names basename pairing in media_motion_part.pairing_key.
// The key records the method, never the path, so erasing a file's path leaves
// no copy behind.
const motionPairingBasename = "basename"

// motionPairingKey is the folder and lower-cased basename stem a still and its
// motion file share.
func motionPairingKey(path string) string {
	return strings.ToLower(strings.TrimSuffix(path, filepath.Ext(path)))
}

// PairMotionParts pairs each image Media in a Library with the short motion
// clip beside it (CORE-2987): an untrashed video of at most
// MotionPartMaxSeconds in a motion container whose path differs from the
// still's only by extension. A key matching more than one image Media or more
// than one clip is ambiguous and pairs nothing. Pairing is idempotent, never
// moves or rewrites a file, and returns the number of new pairs. Server-internal
// scan path: it carries no viewer filter.
func (s *Store) PairMotionParts(ctx context.Context, libraryID LibraryID) (int, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return 0, err
	}
	candidates, err := motionCandidatesSQL(ctx, plane.reader, libraryID)
	if err != nil {
		return 0, err
	}
	return insertMotionPairsSQL(ctx, plane.writer, motionPairs(candidates), time.Now().UTC())
}

// motionCandidatesSQL reads the available files of the Library's untrashed,
// unpaired image Media and short motion-container video Media.
func motionCandidatesSQL(ctx context.Context, db *sql.DB, libraryID LibraryID) ([]motionCandidate, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.media_class, f.path
		FROM media m JOIN media_file f ON f.media_id = m.id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL AND m.extra = 0
		  AND f.missing_at_ms IS NULL
		  AND (m.media_class = ? OR (m.media_class = ? AND m.duration_seconds BETWEEN 1 AND ?))
		  AND NOT EXISTS (SELECT 1 FROM media_motion_part p
		    WHERE p.media_id = m.id OR p.motion_media_id = m.id)
	`, libraryID, string(MediaClassImage), string(MediaClassVideo), MotionPartMaxSeconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []motionCandidate
	for rows.Next() {
		var c motionCandidate
		var class string
		if err := rows.Scan(&c.mediaID, &class, &c.path); err != nil {
			return nil, err
		}
		c.class = MediaClass(class)
		if c.class == MediaClassVideo && !motionPartExtensions[strings.ToLower(filepath.Ext(c.path))] {
			continue
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// motionPair is one still Media and the motion Media paired to it.
type motionPair struct {
	still, motion MediaID
}

// motionPairs groups candidates by pairing key and keeps each key that names
// exactly one image Media and one video Media, in key order. A Media already
// used by an earlier key is not paired again.
func motionPairs(candidates []motionCandidate) []motionPair {
	type group struct{ stills, clips map[MediaID]bool }
	groups := map[string]*group{}
	for _, c := range candidates {
		key := motionPairingKey(c.path)
		g := groups[key]
		if g == nil {
			g = &group{stills: map[MediaID]bool{}, clips: map[MediaID]bool{}}
			groups[key] = g
		}
		if c.class == MediaClassImage {
			g.stills[c.mediaID] = true
		} else {
			g.clips[c.mediaID] = true
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	used := map[MediaID]bool{}
	var pairs []motionPair
	for _, key := range keys {
		g := groups[key]
		if len(g.stills) != 1 || len(g.clips) != 1 {
			continue
		}
		pair := motionPair{}
		for id := range g.stills {
			pair.still = id
		}
		for id := range g.clips {
			pair.motion = id
		}
		if pair.still == pair.motion || used[pair.still] || used[pair.motion] {
			continue
		}
		used[pair.still], used[pair.motion] = true, true
		pairs = append(pairs, pair)
	}
	return pairs
}

// insertMotionPairsSQL records pairs in one transaction, skipping any whose
// still or motion Media was paired meanwhile, and returns how many it added.
func insertMotionPairsSQL(ctx context.Context, db *sql.DB, pairs []motionPair, now time.Time) (int, error) {
	if len(pairs) == 0 {
		return 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	added := 0
	for _, pair := range pairs {
		res, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO media_motion_part(media_id, motion_media_id, pairing_key, paired_at_ms)
			VALUES (?, ?, ?, ?)
		`, pair.still, pair.motion, motionPairingBasename, now.UnixMilli())
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		added += int(n)
	}
	return added, tx.Commit()
}
