package artwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/beamfall/core/internal/store"
)

// EnrichmentSource names the entity-keyed enricher (CORE-4265) offering an
// image for one Entity artwork slot: its plugin and scraper, the precedence
// the bundle declares for it (1 outranks 2, 0 is an unranked fallback) and the
// image URL.
type EnrichmentSource struct {
	Plugin  string `json:"plugin"`
	Scraper string `json:"scraper"`
	Rank    int    `json:"rank"`
	URL     string `json:"url"`
}

// enrichedSlot is the marker beside an Entity slot an enricher filled: the
// source and the size and mtime the slot file had when it was written. A
// marker that no longer matches the file belongs to an image some other
// writer has since replaced, and is ignored.
type enrichedSlot struct {
	EnrichmentSource
	Size      int64 `json:"size"`
	ModTimeNS int64 `json:"mod_time_ns"`
}

// enrichedMarkerPath is the marker beside an Entity slot an enricher filled.
func enrichedMarkerPath(path string) string { return path + ".source" }

// EntitySlotAccepts reports whether source may fill the Entity's slot. The
// enrichment job asks before it fetches, so a slot it would refuse costs no
// request. Local artwork (a lock) outranks every source. An empty slot, or a
// poster inherited from the Entity's members (CORE-1260), takes any source.
// A slot that identification filled takes only a ranked source. A slot an
// enricher filled takes a better-ranked source, or the same source when its
// image URL changed; two unranked fallbacks never replace each other.
func (s *Service) EntitySlotAccepts(id store.EntityID, slot string, source EnrichmentSource) bool {
	if !ValidSlot(slot) || source.URL == "" {
		return false
	}
	return enrichmentAccepts(s.EntityArtworkPath(id, slot), source)
}

func enrichmentAccepts(dst string, source EnrichmentSource) bool {
	if _, locked := readSlotLock(dst); locked {
		return false
	}
	info, err := os.Stat(dst)
	if err != nil || !info.Mode().IsRegular() {
		return true
	}
	if regularFileExists(inheritedMarkerPath(dst)) {
		return true
	}
	current, ok := readEnrichedSlot(dst, info)
	if !ok {
		return source.Rank > 0
	}
	if current.Plugin == source.Plugin && current.Scraper == source.Scraper {
		return current.URL != source.URL
	}
	return source.Rank > 0 && (current.Rank == 0 || source.Rank < current.Rank)
}

// readEnrichedSlot reads the enrichment marker beside dst, reporting false
// when there is none or it does not describe the file now at dst.
func readEnrichedSlot(dst string, info os.FileInfo) (enrichedSlot, bool) {
	// #nosec G304 -- marker is derived from the server-owned artwork root and a validated slot.
	data, err := os.ReadFile(enrichedMarkerPath(dst))
	if err != nil || len(data) > 64<<10 {
		return enrichedSlot{}, false
	}
	var marker enrichedSlot
	if json.Unmarshal(data, &marker) != nil || marker.Size != info.Size() || marker.ModTimeNS != info.ModTime().UnixNano() {
		return enrichedSlot{}, false
	}
	return marker, true
}

// ImportEntityEnrichedArtwork stores an enricher's image in the Entity's slot
// when the slot still accepts source (EntitySlotAccepts, decided again under
// the directory lock), and records the source beside it. It reports whether
// the slot was written. Like ImportEntityPoster it clears an inherited mark,
// and an Entity of a Sealed or Encrypted Library gets nothing.
func (s *Service) ImportEntityEnrichedArtwork(ctx context.Context, id store.EntityID, slot string, source EnrichmentSource, data []byte) (bool, error) {
	if !ValidSlot(slot) {
		return false, fmt.Errorf("unknown artwork slot %q", slot)
	}
	if s.entityProtected(ctx, id) {
		return false, nil
	}
	if slot == SlotPoster {
		s.entityPosterMu.Lock()
		defer s.entityPosterMu.Unlock()
	}
	dst := s.EntityArtworkPath(id, slot)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer unlock()
	if !enrichmentAccepts(dst, source) {
		return false, nil
	}
	written := false
	err = s.stageArtwork(ctx, dst, string(id), data, func(staged []byte) error {
		return s.entityArtworkGuard(ctx, id)(func() error {
			if err := s.publishArtwork(staged, dst, slot); err != nil {
				return err
			}
			if slot == SlotPoster {
				s.recordDominantColor(dst, SlotPoster)
			}
			if err := os.Remove(inheritedMarkerPath(dst)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			written = true
			return writeEnrichedSlot(dst, source)
		})
	})
	if errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	return written, err
}

func writeEnrichedSlot(dst string, source EnrichmentSource) error {
	info, err := os.Stat(dst)
	if err != nil {
		return err
	}
	data, err := json.Marshal(enrichedSlot{EnrichmentSource: source, Size: info.Size(), ModTimeNS: info.ModTime().UnixNano()})
	if err != nil {
		return err
	}
	return writeAtomicFile(enrichedMarkerPath(dst), data)
}
