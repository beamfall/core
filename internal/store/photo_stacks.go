package store

import (
	"cmp"
	"context"
	"database/sql"
	"math/bits"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Photo stacks (CORE-0308): the still-image Media of a Library that are near
// duplicates of each other, frames of one burst, or an Apple edited copy and
// its original. Detection is read-only. It proposes groups and a primary for
// each; it never trashes, merges or deletes anything, so a caller offers them
// for review and any removal goes through the audited Trash path.
//
// Near duplicates compare the 64-bit dHash the scan stores in media_file.phash
// for images as well as video. A library of N photos is never compared all
// pairs: each hash is split into MaxDistance+1 bands, and by pigeonhole two
// hashes within MaxDistance bits agree exactly on at least one band, so only
// photos sharing a band value are compared. A band bucket larger than
// photoStackBucketCap is skipped (a run of near-flat frames all hash alike and
// would otherwise turn quadratic), which bounds the work at
// N × bands × photoStackBucketCap comparisons.

// PhotoStackKind names why a stack's members belong together.
type PhotoStackKind string

const (
	// PhotoStackDuplicate groups perceptually near-identical photos: the same
	// picture resized or re-encoded.
	PhotoStackDuplicate PhotoStackKind = "duplicate"
	// PhotoStackBurst groups frames one camera captured in quick succession.
	PhotoStackBurst PhotoStackKind = "burst"
	// PhotoStackEdited pairs an Apple edited copy (IMG_E1234) with its
	// original (IMG_1234) in the same directory.
	PhotoStackEdited PhotoStackKind = "edited"
)

// Defaults for PhotoStackOptions' zero values.
const (
	DefaultPhotoStackMaxDistance = 4
	DefaultPhotoStackBurstWindow = time.Second
	DefaultPhotoStackBurstMin    = 3
	// maxPhotoStackDistance keeps every band at least 7 bits wide.
	maxPhotoStackDistance = 8
	photoStackBucketCap   = 256
)

// PhotoStackOptions tunes detection. Zero values take the defaults above.
type PhotoStackOptions struct {
	// MaxDistance is the largest Hamming distance between two dHashes that
	// still counts as a near duplicate, 1..8 (larger values are clamped).
	MaxDistance int
	// BurstWindow is the largest gap between consecutive capture times of
	// one camera's frames inside a burst.
	BurstWindow time.Duration
	// BurstMin is the fewest frames a burst holds.
	BurstMin int
}

func (o PhotoStackOptions) normalized() PhotoStackOptions {
	if o.MaxDistance <= 0 {
		o.MaxDistance = DefaultPhotoStackMaxDistance
	}
	o.MaxDistance = min(o.MaxDistance, maxPhotoStackDistance)
	if o.BurstWindow <= 0 {
		o.BurstWindow = DefaultPhotoStackBurstWindow
	}
	if o.BurstMin < 2 {
		o.BurstMin = DefaultPhotoStackBurstMin
	}
	return o
}

// PhotoStackCandidate is one still image as detection sees it.
type PhotoStackCandidate struct {
	MediaID MediaID
	Path    string
	// PHash is the stored 16-hex dHash; empty when the scan could not decode
	// the image, which leaves the photo out of near-duplicate detection only.
	PHash      string
	SizeBytes  int64
	Width      int64
	Height     int64
	CapturedAt time.Time
	// Camera is "make model" from the local-metadata fields, empty if unknown.
	Camera string
}

// PhotoStack is one proposed group. Members starts with Primary, the rest in
// Media ID order.
type PhotoStack struct {
	Kind    PhotoStackKind
	Primary MediaID
	Members []MediaID
}

// PhotoStacks proposes the duplicate, burst and edited-copy stacks of one
// visible Library's live still images. An invisible or unknown Library has
// none. Each photo is in at most one stack of each kind.
func (s *Store) PhotoStacks(ctx context.Context, libraryID LibraryID, filter LibraryFilter, opts PhotoStackOptions) ([]PhotoStack, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	visible := false
	for _, library := range libraries {
		if library.ID == libraryID && libraryVisible(library, filter) {
			visible = true
			break
		}
	}
	if !visible {
		return []PhotoStack{}, nil
	}
	candidates, err := photoStackCandidates(ctx, s.catalogR, libraryID)
	if err != nil {
		return nil, err
	}
	return GroupPhotoStacks(candidates, opts), nil
}

// photoStackCandidates reads each live, non-extra image Media of the Library
// once, with the first available file by path standing for it.
func photoStackCandidates(ctx context.Context, reader *sql.DB, libraryID LibraryID) ([]PhotoStackCandidate, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT m.id, f.path, f.phash, f.size_bytes,
		  COALESCE((SELECT CAST(r.value AS INTEGER) FROM media_field_real r WHERE r.media_id = m.id AND r.field = 'width'), m.video_width),
		  COALESCE((SELECT CAST(r.value AS INTEGER) FROM media_field_real r WHERE r.media_id = m.id AND r.field = 'height'), m.video_height),
		  (SELECT d.value_ms FROM media_field_date d WHERE d.media_id = m.id AND d.field = 'capture-date'),
		  COALESCE((SELECT t.value FROM media_field_text t WHERE t.media_id = m.id AND t.field = 'camera-make'), ''),
		  COALESCE((SELECT t.value FROM media_field_text t WHERE t.media_id = m.id AND t.field = 'camera-model'), '')
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL AND m.media_class = ?`+mediaExcludeExtrasClause+`
		ORDER BY m.id, f.path
	`, libraryID, MediaClassImage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PhotoStackCandidate{}
	for rows.Next() {
		var c PhotoStackCandidate
		var captured sql.NullInt64
		var cameraMake, cameraModel string
		if err := rows.Scan(&c.MediaID, &c.Path, &c.PHash, &c.SizeBytes, &c.Width, &c.Height, &captured, &cameraMake, &cameraModel); err != nil {
			return nil, err
		}
		if len(out) > 0 && out[len(out)-1].MediaID == c.MediaID {
			continue
		}
		if captured.Valid {
			c.CapturedAt = time.UnixMilli(captured.Int64).UTC()
		}
		c.Camera = strings.TrimSpace(cameraMake + " " + cameraModel)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GroupPhotoStacks is the pure detection over candidates: deterministic for
// a given input set whatever its order. Stacks come back ordered by kind
// (duplicate, burst, edited) and then by primary.
func GroupPhotoStacks(candidates []PhotoStackCandidate, opts PhotoStackOptions) []PhotoStack {
	opts = opts.normalized()
	photos := slices.Clone(candidates)
	slices.SortFunc(photos, func(a, b PhotoStackCandidate) int { return cmp.Compare(a.MediaID, b.MediaID) })
	photos = slices.CompactFunc(photos, func(a, b PhotoStackCandidate) bool { return a.MediaID == b.MediaID })
	stacks := duplicatePhotoStacks(photos, opts.MaxDistance)
	stacks = append(stacks, burstPhotoStacks(photos, opts.BurstWindow, opts.BurstMin)...)
	return append(stacks, editedPhotoStacks(photos)...)
}

// duplicatePhotoStacks unions photos whose hashes lie within maxDistance bits,
// comparing only photos that share a band, and picks the highest-resolution
// photo of each group as primary.
func duplicatePhotoStacks(photos []PhotoStackCandidate, maxDistance int) []PhotoStack {
	hashes := make([]uint64, len(photos))
	hashed := make([]int, 0, len(photos))
	for i, p := range photos {
		if len(p.PHash) != 16 {
			continue
		}
		h, err := strconv.ParseUint(p.PHash, 16, 64)
		if err != nil {
			continue
		}
		hashes[i] = h
		hashed = append(hashed, i)
	}
	bands := maxDistance + 1
	parent := make([]int, len(photos))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for band := 0; band < bands; band++ {
		lo, hi := band*64/bands, (band+1)*64/bands
		mask := uint64(1)<<(hi-lo) - 1
		buckets := map[uint64][]int{}
		for _, i := range hashed {
			key := hashes[i] >> lo & mask
			buckets[key] = append(buckets[key], i)
		}
		for _, bucket := range buckets {
			if len(bucket) < 2 || len(bucket) > photoStackBucketCap {
				continue
			}
			for x := 0; x < len(bucket); x++ {
				for y := x + 1; y < len(bucket); y++ {
					a, b := bucket[x], bucket[y]
					if bits.OnesCount64(hashes[a]^hashes[b]) <= maxDistance {
						if ra, rb := find(a), find(b); ra != rb {
							parent[max(ra, rb)] = min(ra, rb)
						}
					}
				}
			}
		}
	}
	groups := map[int][]int{}
	for _, i := range hashed {
		root := find(i)
		groups[root] = append(groups[root], i)
	}
	stacks := []PhotoStack{}
	for _, members := range groups {
		if len(members) < 2 {
			continue
		}
		primary := slices.MinFunc(members, func(a, b int) int {
			pa, pb := photos[a], photos[b]
			return cmp.Or(
				cmp.Compare(pb.Width*pb.Height, pa.Width*pa.Height),
				cmp.Compare(pb.SizeBytes, pa.SizeBytes),
				cmp.Compare(pa.MediaID, pb.MediaID),
			)
		})
		stacks = append(stacks, newPhotoStack(PhotoStackDuplicate, photos, primary, members))
	}
	slices.SortFunc(stacks, func(a, b PhotoStack) int { return cmp.Compare(a.Primary, b.Primary) })
	return stacks
}

// burstPhotoStacks groups each camera's photos into runs whose consecutive
// capture times are at most window apart, keeping runs of at least minFrames.
// The earliest frame is primary. Photos with no capture time or no camera are
// never a burst: two cameras firing together are not one burst.
func burstPhotoStacks(photos []PhotoStackCandidate, window time.Duration, minFrames int) []PhotoStack {
	timed := make([]int, 0, len(photos))
	for i, p := range photos {
		if !p.CapturedAt.IsZero() && p.Camera != "" {
			timed = append(timed, i)
		}
	}
	slices.SortFunc(timed, func(a, b int) int {
		pa, pb := photos[a], photos[b]
		return cmp.Or(
			cmp.Compare(pa.Camera, pb.Camera),
			pa.CapturedAt.Compare(pb.CapturedAt),
			cmp.Compare(pa.MediaID, pb.MediaID),
		)
	})
	stacks := []PhotoStack{}
	for start := 0; start < len(timed); {
		end := start + 1
		for end < len(timed) {
			prev, next := photos[timed[end-1]], photos[timed[end]]
			if next.Camera != prev.Camera || next.CapturedAt.Sub(prev.CapturedAt) > window {
				break
			}
			end++
		}
		if run := timed[start:end]; len(run) >= minFrames {
			stacks = append(stacks, newPhotoStack(PhotoStackBurst, photos, run[0], run))
		}
		start = end
	}
	slices.SortFunc(stacks, func(a, b PhotoStack) int { return cmp.Compare(a.Primary, b.Primary) })
	return stacks
}

// editedPhotoStacks pairs IMG_E1234.ext with IMG_1234.* in the same
// directory (case-insensitive). When both carry a capture time they must
// agree to the second; the original is primary.
func editedPhotoStacks(photos []PhotoStackCandidate) []PhotoStack {
	originals := map[string]int{}
	for i, p := range photos {
		if key, edited := appleEditKey(p.Path); key != "" && !edited {
			if _, taken := originals[key]; !taken {
				originals[key] = i
			}
		}
	}
	byOriginal := map[int][]int{}
	for i, p := range photos {
		key, edited := appleEditKey(p.Path)
		if key == "" || !edited {
			continue
		}
		original, ok := originals[key]
		if !ok {
			continue
		}
		a, b := photos[original].CapturedAt, p.CapturedAt
		if !a.IsZero() && !b.IsZero() && a.Truncate(time.Second) != b.Truncate(time.Second) {
			continue
		}
		byOriginal[original] = append(byOriginal[original], i)
	}
	stacks := []PhotoStack{}
	for original, edits := range byOriginal {
		stacks = append(stacks, newPhotoStack(PhotoStackEdited, photos, original, append([]int{original}, edits...)))
	}
	slices.SortFunc(stacks, func(a, b PhotoStack) int { return cmp.Compare(a.Primary, b.Primary) })
	return stacks
}

// appleEditKey returns the directory-qualified original stem of an Apple
// camera-roll name (IMG_1234 for both IMG_1234.HEIC and IMG_E1234.JPG) and
// whether path is the edited copy. Any other name has an empty key.
func appleEditKey(path string) (string, bool) {
	base := filepath.Base(path)
	stem := strings.ToUpper(strings.TrimSuffix(base, filepath.Ext(base)))
	rest, ok := strings.CutPrefix(stem, "IMG_")
	if !ok {
		return "", false
	}
	digits, edited := strings.CutPrefix(rest, "E")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", false
	}
	return filepath.Dir(path) + "\x00IMG_" + digits, edited
}

func newPhotoStack(kind PhotoStackKind, photos []PhotoStackCandidate, primary int, members []int) PhotoStack {
	stack := PhotoStack{Kind: kind, Primary: photos[primary].MediaID, Members: []MediaID{photos[primary].MediaID}}
	rest := make([]MediaID, 0, len(members)-1)
	for _, i := range members {
		if i != primary {
			rest = append(rest, photos[i].MediaID)
		}
	}
	slices.Sort(rest)
	stack.Members = append(stack.Members, rest...)
	return stack
}
