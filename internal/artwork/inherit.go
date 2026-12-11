package artwork

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// EntityPosterSource names one place an Entity kind inherits a poster from.
// With FromKind empty it is the Entity's own member Media through Relation,
// in relation order; with FromKind set it is the Entities of that kind that
// point at the Entity through Relation, by title.
type EntityPosterSource struct {
	Relation string
	FromKind string
}

// EntityPosterRule declares that one plugin's Entity kind, when it has no
// poster of its own, takes a copy of the first poster found among Sources in
// order. With Mosaic set, an Entity whose sources offer mosaicTiles distinct
// posters gets a grid of them instead, which reads as a group rather than as
// one of its members. Kinds without a rule never inherit.
type EntityPosterRule struct {
	PluginID string
	Kind     string
	Sources  []EntityPosterSource
	Mosaic   bool
}

const (
	// entitySweepBatchSize bounds the Entities one sweep invocation visits.
	// The steady state is a relation read and a stat per Entity, so the batch
	// is larger than the Media pass's; the invocation still ends early after
	// sweepJobBatchSize copies, which each cost a derivative set.
	entitySweepBatchSize = 50
	// entityPosterSourcePage is how many sources one read of a rule entry
	// returns. The first poster is usually on the first page, so a very large
	// Entity costs one page; later pages are read only while no usable source
	// has been found or the recorded one is still being looked for.
	entityPosterSourcePage = 200
)

// inheritedMarkerPath is the mark beside an Entity poster that was copied
// from a source rather than supplied for the Entity. It records which source
// the copy came from; a poster without the mark is the Entity's own and the
// sweep never touches it.
func inheritedMarkerPath(path string) string { return path + ".inherited" }

// inheritedSource is the mark's content: the source poster (slash-separated,
// relative to the artwork root) and the size and mtime it had when copied.
// An empty or unreadable mark is an inherited poster of unknown source, which
// the next sweep resolves again.
type inheritedSource struct {
	Source    string `json:"source"`
	Size      int64  `json:"size"`
	ModTimeNS int64  `json:"mod_time_ns"`
	// Tiles lists, for a mosaic, every source poster in grid order; Source
	// is then empty.
	Tiles []inheritedSource `json:"tiles,omitempty"`
}

func (r inheritedSource) matches(info os.FileInfo) bool {
	return r.Source != "" && r.Size == info.Size() && r.ModTimeNS == info.ModTime().UnixNano()
}

// SetEntityPosterRules declares which Entity kinds inherit a poster and from
// where. Rules are swept in the order given, so a kind that inherits from
// another kind's posters belongs after it.
func (s *Service) SetEntityPosterRules(rules []EntityPosterRule) {
	s.entityRules = append([]EntityPosterRule(nil), rules...)
}

// EntityPosterInherited reports whether the Entity's poster is an inherited
// copy rather than artwork supplied for the Entity itself. Identification
// treats such a poster as absent, so provider artwork still replaces it.
func (s *Service) EntityPosterInherited(id store.EntityID) bool {
	path := s.EntityPosterPath(id)
	return regularFileExists(path) && regularFileExists(inheritedMarkerPath(path))
}

// posterCandidate is one source poster an Entity could inherit.
type posterCandidate struct {
	path string
	// media marks a Media poster, whose server-generated fallback (a frame
	// grab) is not a cover and is never inherited.
	media bool
}

func (c posterCandidate) usable() (os.FileInfo, bool) {
	info, err := os.Stat(c.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, false
	}
	if c.media && regularFileExists(generatedMarkerPath(c.path)) {
		return nil, false
	}
	if c.media && posterPublicationPending(c.path) {
		return nil, false
	}
	return info, true
}

// posterPublicationPending reports whether a Media poster slot has a
// publication in flight: a selection journal not yet marked applied, or the
// marker an interrupted local import leaves. The file on disk may still be
// the replaced poster then, and only that Media's own recovery settles it,
// so inheritance and mosaics must not copy it (CORE-3742). A journal
// directory that cannot be read counts as pending.
func posterPublicationPending(slotPath string) bool {
	if lock, locked := readSlotLock(slotPath); locked && pendingSlotLock(lock) {
		return true
	}
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(slotPath), selectionDir))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	for _, entry := range entries {
		// A pending journal is "poster-<owner digest>"; an applied one
		// carries appliedSelectionSuffix and is already published.
		owner, ok := strings.CutPrefix(entry.Name(), SlotPoster+"-")
		if ok && len(owner) == sha256.Size*2 {
			return true
		}
	}
	return false
}

func (s *Service) posterCandidates(ctx context.Context, id store.EntityID, source EntityPosterSource, offset int) ([]posterCandidate, error) {
	if source.FromKind == "" {
		members, err := s.store.EntityMemberMediaIDs(ctx, id, source.Relation, offset, entityPosterSourcePage)
		if err != nil {
			return nil, err
		}
		out := make([]posterCandidate, 0, len(members))
		for _, member := range members {
			out = append(out, posterCandidate{path: s.PosterPath(member), media: true})
		}
		return out, nil
	}
	related, err := s.store.EntitiesRelatingTo(ctx, id, source.FromKind, source.Relation, offset, entityPosterSourcePage)
	if err != nil {
		return nil, err
	}
	out := make([]posterCandidate, 0, len(related))
	for _, from := range related {
		out = append(out, posterCandidate{path: s.EntityPosterPath(from)})
	}
	return out, nil
}

// sourceName is the stable name a mark records for a source poster.
func (s *Service) sourceName(path string) string {
	rel, err := filepath.Rel(s.dir, path)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

// inheritEntityPoster brings one Entity's poster in line with its rule and
// reports whether it wrote a poster. An Entity with its own poster is left
// alone. An inherited poster stays while the source it was copied from is
// still one of the Entity's sources and unchanged; otherwise the first usable
// source is copied, and with no usable source the stale copy is removed.
func (s *Service) inheritEntityPoster(ctx context.Context, ref store.EntityRef, rule EntityPosterRule) (bool, error) {
	// Sealed and Encrypted Libraries hold no plaintext artwork (ADR-0045
	// §2.3, ADR-0098 area 2); fail closed like poster generation does.
	if (s.sealed != nil && s.sealed(ref.LibraryID)) || (s.encrypted != nil && s.encrypted(ref.LibraryID)) {
		return false, nil
	}
	dst := s.EntityPosterPath(ref.ID)
	marker := inheritedMarkerPath(dst)
	hasPoster := regularFileExists(dst)
	recorded, marked := readInheritedSource(marker)
	if hasPoster && !marked {
		return false, nil
	}
	if rule.Mosaic {
		wrote, handled, err := s.inheritMosaicPoster(ctx, ref, rule, hasPoster, recorded)
		if err != nil || handled {
			return wrote, err
		}
	}
	// Sources are read page by page in order until the first usable one is
	// found and, for an inherited poster, its recorded source has been seen.
	seeking := hasPoster && recorded.Source != ""
	var first *posterCandidate
	var firstInfo os.FileInfo
read:
	for _, source := range rule.Sources {
		for offset := 0; ; offset += entityPosterSourcePage {
			page, err := s.posterCandidates(ctx, ref.ID, source, offset)
			if err != nil {
				return false, err
			}
			for i := range page {
				candidate := page[i]
				if seeking && s.sourceName(candidate.path) == recorded.Source {
					if info, ok := candidate.usable(); ok && recorded.matches(info) {
						return false, nil
					}
					// The recorded source changed; resolve from the top.
					seeking = false
				}
				if first == nil {
					if info, ok := candidate.usable(); ok {
						first, firstInfo = &candidate, info
					}
				}
				if first != nil && !seeking {
					break read
				}
			}
			if len(page) < entityPosterSourcePage {
				break
			}
		}
	}
	if first != nil {
		wrote, err := s.copyInheritedPoster(ctx, ref.ID, dst, *first, firstInfo)
		if err != nil || !wrote {
			return false, err
		}
		for bucket := range bucketWidths {
			if ctx.Err() != nil {
				break
			}
			_, _ = s.EntityPosterDerivative(ctx, ref.ID, bucket)
		}
		return true, nil
	}
	if hasPoster || marked {
		return false, s.removeInheritedPoster(ctx, dst)
	}
	return false, nil
}

// copyInheritedPoster publishes a copy of the source poster as the Entity's
// inherited poster and reports whether the poster bytes changed. The mark is
// on disk before the poster and names its source only after it, so a crash
// never leaves an inherited copy looking like the Entity's own artwork, nor a
// mark vouching for bytes that were not written.
//
// The poster directory's derivative lock is held across the replacement and
// the derivative removal, so a bucket being scaled from the old poster is
// published before the removal, never after it.
func (s *Service) copyInheritedPoster(ctx context.Context, id store.EntityID, dst string, candidate posterCandidate, info os.FileInfo) (bool, error) {
	// #nosec G304 -- the source is a poster path this service built under its artwork root.
	data, err := os.ReadFile(candidate.path)
	if err != nil {
		return false, err
	}
	if len(data) == 0 {
		return false, nil
	}
	return s.publishInheritedPoster(ctx, id, dst, data, inheritedSource{Source: s.sourceName(candidate.path), Size: info.Size(), ModTimeNS: info.ModTime().UnixNano()})
}

// publishInheritedPoster writes data as the Entity's inherited poster with
// the mark recording where it came from; see copyInheritedPoster.
func (s *Service) publishInheritedPoster(ctx context.Context, id store.EntityID, dst string, data []byte, source inheritedSource) (bool, error) {
	record, err := json.Marshal(source)
	if err != nil {
		return false, err
	}
	marker := inheritedMarkerPath(dst)

	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer unlock()
	hasPoster := regularFileExists(dst)
	marked := regularFileExists(marker)
	if hasPoster && !marked {
		// The Entity's own poster arrived while the sources were being read.
		return false, nil
	}
	var wrote bool
	err = s.entityArtworkGuard(ctx, id)(func() error {
		var err error
		wrote, err = writeInheritedPoster(dst, marker, data, record, hasPoster, marked)
		return err
	})
	if errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	return wrote, err
}

// writeInheritedPoster is publishInheritedPoster's filesystem write, run
// under the directory lock and the Entity artwork guard.
func writeInheritedPoster(dst, marker string, data, record []byte, hasPoster, marked bool) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	if hasPoster {
		// #nosec G304 -- dst is the Entity poster path under the artwork root.
		if current, err := os.ReadFile(dst); err == nil && bytes.Equal(current, data) {
			// Same picture from a new or rewritten source: keep the poster
			// and its derivatives, and re-point the mark.
			return false, writeAtomicFile(marker, record)
		}
	}
	if !marked {
		if err := writeAtomicFile(marker, nil); err != nil {
			return false, err
		}
	}
	if err := writeAtomicFile(dst, data); err != nil {
		if !hasPoster {
			_ = os.Remove(marker)
		}
		return false, err
	}
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), SlotPoster+"."+bucket+".jpg"))
	}
	return true, writeAtomicFile(marker, record)
}

// removeInheritedPoster drops an inherited poster whose sources no longer
// offer one, with its derivatives and mark. The Entity's own poster, should
// one have arrived meanwhile, is kept. Like copyInheritedPoster it holds the
// derivative lock, so no bucket of the removed poster is published after it.
func (s *Service) removeInheritedPoster(ctx context.Context, dst string) error {
	marker := inheritedMarkerPath(dst)
	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if !regularFileExists(marker) {
		return nil
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), SlotPoster+"."+bucket+".jpg"))
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// readInheritedSource reads the mark beside an Entity poster. marked reports
// that the mark exists at all; its record is empty when the mark is the
// pending one written ahead of a copy, or unreadable.
func readInheritedSource(marker string) (record inheritedSource, marked bool) {
	// #nosec G304 -- marker is derived from an Entity poster path under the artwork root.
	data, err := os.ReadFile(marker)
	if err != nil {
		return inheritedSource{}, false
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return inheritedSource{}, true
	}
	return record, true
}

// inheritEntityPosters runs one batch of the sweep's Entity pass from the
// checkpoint, rule by rule in declared order, and reports whether Entities
// remain for a later invocation.
func (s *Service) inheritEntityPosters(ctx context.Context, checkpoint *sweepCheckpoint) (bool, error) {
	budget := entitySweepBatchSize
	written := 0
	for checkpoint.EntityRule < len(s.entityRules) {
		rule := s.entityRules[checkpoint.EntityRule]
		refs, err := s.store.EntitiesOfKindAfter(ctx, rule.PluginID, rule.Kind, store.EntityID(checkpoint.EntityLastID), budget+1)
		if err != nil {
			return false, err
		}
		for _, ref := range refs {
			if budget == 0 || written >= sweepJobBatchSize || ctx.Err() != nil {
				return true, nil
			}
			wrote, err := s.inheritEntityPoster(ctx, ref, rule)
			if ctx.Err() != nil {
				return true, nil // Retry the interrupted Entity.
			}
			switch {
			case err != nil:
				checkpoint.Failed++
				slog.Debug("artwork: entity poster inheritance failed", "entity", string(ref.ID), "error", err.Error())
			case wrote:
				checkpoint.Inherited++
				written++
			}
			checkpoint.EntityLastID = string(ref.ID)
			budget--
		}
		checkpoint.EntityRule++
		checkpoint.EntityLastID = ""
	}
	return false, nil
}

// entityPruneBatchSize bounds the entity/ directories one sweep invocation
// prunes.
const entityPruneBatchSize = 200

// pruneEntityDerivatives runs one batch of the sweep's prune pass: it walks
// entity/ in directory-name order from the checkpoint and removes stored
// buckets that are the same size as their source (CORE-3541). Earlier
// versions wrote those copies; nothing requests Entity artwork buckets
// lazily, so the request path never cleans them. It never generates a
// derivative and reports whether directories remain.
func (s *Service) pruneEntityDerivatives(ctx context.Context, checkpoint *sweepCheckpoint) bool {
	entries, err := os.ReadDir(filepath.Join(s.dir, "entity"))
	if err != nil {
		return false // No Entity artwork root yet, or unreadable: nothing to prune.
	}
	visited := 0
	for _, entry := range entries { // ReadDir sorts by name.
		if !entry.IsDir() || entry.Name() <= checkpoint.PruneLast {
			continue
		}
		if visited >= entityPruneBatchSize || ctx.Err() != nil {
			return true
		}
		n, err := s.pruneEntityDir(ctx, filepath.Join(s.dir, "entity", entry.Name()))
		if ctx.Err() != nil {
			return true // Retry the interrupted directory.
		}
		if err != nil {
			slog.Debug("artwork: entity derivative prune failed", "dir", entry.Name(), "error", err.Error())
		}
		checkpoint.Pruned += n
		checkpoint.PruneLast = entry.Name()
		visited++
	}
	return false
}

// pruneEntityDir removes the same-size buckets of every slot in one Entity
// artwork directory, under the directory's derivative lock so a concurrent
// import or generation cannot lose a valid derivative.
func (s *Service) pruneEntityDir(ctx context.Context, dir string) (int, error) {
	unlock, err := s.lockDerivative(ctx, dir)
	if err != nil {
		return 0, err
	}
	defer unlock()
	removed := 0
	var joined error
	for _, slot := range KnownSlots {
		ext := slotExt(slot)
		original := filepath.Join(dir, slot+ext)
		for bucket, width := range bucketWidths {
			dst := filepath.Join(dir, slot+"."+bucket+ext)
			ok, err := removeSameSizeDerivative(original, dst, width)
			if err != nil {
				joined = errors.Join(joined, err)
			} else if ok {
				removed++
			}
		}
	}
	return removed, joined
}

// removeSameSizeDerivative deletes dst only when both it and original are
// regular files (never symlinks), the bucket is at least as wide as the
// source, and dst decodes to exactly the source's dimensions. Anything
// undecodable, narrower or larger is kept, and original is never touched.
func removeSameSizeDerivative(original, dst string, width int) (bool, error) {
	if original == dst {
		return false, nil
	}
	dstInfo, err := os.Lstat(dst)
	if err != nil || !dstInfo.Mode().IsRegular() {
		return false, nil
	}
	srcInfo, err := os.Lstat(original)
	if err != nil || !srcInfo.Mode().IsRegular() {
		return false, nil
	}
	srcW, srcH, ok := imageSize(original)
	if !ok || width < srcW {
		return false, nil
	}
	if dstW, dstH, ok := imageSize(dst); !ok || dstW != srcW || dstH != srcH {
		return false, nil
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// imageSize reports the pixel size of a JPEG or PNG from its header alone.
func imageSize(path string) (w, h int, ok bool) {
	f, err := os.Open(path) // #nosec G304 -- artwork path under the data dir.
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png") {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}
