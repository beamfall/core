package scan

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/beamfall/core/internal/store"
)

// FolderOwnerResolver is the optional seam that maps a container Entity to
// the Entities owning the folder that encloses the container's folder: in a
// music Library laid out Artist/Album/tracks, an album's album artists
// (CORE-4264). An Identifier may implement it; without it owner sidecars are
// recognised but not imported.
type FolderOwnerResolver interface {
	FolderOwnersForContainer(ctx context.Context, id store.EntityID) ([]store.EntityID, error)
}

// ownerArtSlot names one Entity slot an owner sidecar decides.
type ownerArtSlot struct {
	entity store.EntityID
	slot   string
}

// noteOwnerArtwork records the owner sidecars for the single Entity owning
// the folder that encloses the direct container's folder. It decides nothing
// when that folder is the Library root or outside the scan, or when the
// container has no owner or several (a shared folder cannot say whose image
// it holds), so a partial scan never releases an owner's artwork.
func (s *scanWalkState) noteOwnerArtwork(mediaPath string, container store.EntityID) {
	if s.ownerResolver == nil {
		return
	}
	dir := s.ownerFolder(mediaPath)
	if dir == "" {
		return
	}
	owner, ok := s.ownerCache[container]
	if !ok {
		owners, err := s.ownerResolver.FolderOwnersForContainer(s.ctx, container)
		if err != nil {
			slog.Warn("resolving folder owner failed", "entity", container, "error", err.Error())
			return
		}
		if len(owners) == 1 {
			owner = owners[0]
		}
		if s.ownerCache == nil {
			s.ownerCache = map[store.EntityID]store.EntityID{}
		}
		s.ownerCache[container] = owner
	}
	if owner == "" {
		return
	}
	if s.ownerArt == nil {
		s.ownerArt = map[ownerArtSlot]*containerArtChoice{}
	}
	for _, slot := range []string{"poster", "backdrop"} {
		key := ownerArtSlot{entity: owner, slot: slot}
		choice := s.ownerArt[key]
		if choice == nil {
			choice = &containerArtChoice{}
			s.ownerArt[key] = choice
		}
		if choice.path == "" {
			choice.path = s.sidecars.ownerArtworkIn(dir, slot)
		}
	}
}

// ownerFolder returns the folder enclosing the container folder of
// mediaPath (its directory, or the album folder above a disc folder), or ""
// when that is the Library root or not inside the scan root.
func (s *scanWalkState) ownerFolder(mediaPath string) string {
	dir := filepath.Dir(mediaPath)
	if discSubdirPattern.MatchString(filepath.Base(dir)) {
		dir = filepath.Dir(dir)
	}
	owner := filepath.Dir(dir)
	libraryRoot := s.extrasRoot
	if libraryRoot == "" {
		libraryRoot = s.req.Root
	}
	if owner == dir || filepath.Clean(owner) == filepath.Clean(libraryRoot) || !s.insideRoot(owner) {
		return ""
	}
	return owner
}

// ownerArtworkIn returns the best owner sidecar for slot in dir. The artist
// name always speaks for the owner; the generic names do only in a folder
// holding no media of its own, where they could be that media's folder art.
func (d *sidecarDiscovery) ownerArtworkIn(dir, slot string) string {
	index := d.artworkDir(dir)
	for _, row := range localArtworkVocabulary {
		if row.Scope != localArtworkOwner || row.Slot != slot {
			continue
		}
		if row.Name != "artist" && index.mediaFiles > 0 {
			continue
		}
		if found := index.find(dir, row.Name); found != "" {
			return found
		}
	}
	return ""
}
