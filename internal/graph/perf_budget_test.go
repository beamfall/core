package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

var _ ArtworkBatchLocator = (*artwork.Service)(nil)

// countingBatchArtworkLocator wraps fakeArtworkLocator and implements
// ArtworkBatchLocator while counting both per-slot and batch artwork calls.
type countingBatchArtworkLocator struct {
	fakeArtworkLocator
	slotCalls       int
	entitySlotCalls int
	batchCalls      int
	entityBatch     int
	colorCalls      int
	entityColor     int
}

func (c *countingBatchArtworkLocator) ArtworkVersion(id store.MediaID, slot string) (string, bool) {
	c.slotCalls++
	return c.fakeArtworkLocator.ArtworkVersion(id, slot)
}

func (c *countingBatchArtworkLocator) EntityArtworkVersion(id store.EntityID, slot string) (string, bool) {
	c.entitySlotCalls++
	return c.fakeArtworkLocator.EntityArtworkVersion(id, slot)
}

func (c *countingBatchArtworkLocator) ArtworkVersions(id store.MediaID) map[string]string {
	c.batchCalls++
	return versionsFromSlots(c.media[id])
}

func (c *countingBatchArtworkLocator) EntityArtworkVersions(id store.EntityID) map[string]string {
	c.entityBatch++
	return versionsFromSlots(c.entities[id])
}

func (c *countingBatchArtworkLocator) DominantColor(id store.MediaID) (string, bool) {
	c.colorCalls++
	return c.fakeArtworkLocator.DominantColor(id)
}

func (c *countingBatchArtworkLocator) EntityDominantColor(id store.EntityID) (string, bool) {
	c.entityColor++
	return c.fakeArtworkLocator.EntityDominantColor(id)
}

func versionsFromSlots(slots map[string]bool) map[string]string {
	if len(slots) == 0 {
		return nil
	}
	out := make(map[string]string, len(slots))
	for slot, ok := range slots {
		if ok {
			out[slot] = fakeArtworkVersion
		}
	}
	return out
}

func TestSourceItemsBatchUsesArtworkBatchLocator(t *testing.T) {
	t.Parallel()
	const (
		mediaCount  = 40
		entityCount = 10
		totalCards  = mediaCount + entityCount
	)

	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)

	mediaSlots := make(map[store.MediaID]map[string]bool, mediaCount)
	entitySlots := make(map[store.EntityID]map[string]bool, entityCount)
	colors := make(map[string]string, totalCards)
	items := make([]store.SourceItem, 0, totalCards)

	for i := 0; i < mediaCount; i++ {
		id := store.MediaID(fmt.Sprintf("media-perf-%02d", i))
		mediaSlots[id] = map[string]bool{
			artwork.SlotPoster:   true,
			artwork.SlotBackdrop: true,
		}
		colors[string(id)] = "#112233"
		items = append(items, store.SourceItem{
			ID:        id,
			LibraryID: "library-local",
			Kind:      "media",
			Title:     fmt.Sprintf("Perf Media %02d", i),
		})
	}
	for i := 0; i < entityCount; i++ {
		id := fmt.Sprintf("entity-perf-%02d", i)
		entitySlots[store.EntityID(id)] = map[string]bool{
			artwork.SlotPoster: true,
		}
		colors[id] = "#445566"
		items = append(items, store.SourceItem{
			ID:        store.MediaID(id),
			LibraryID: "library-local",
			Kind:      "entity",
			Title:     fmt.Sprintf("Perf Entity %02d", i),
		})
	}

	locator := &countingBatchArtworkLocator{
		fakeArtworkLocator: fakeArtworkLocator{
			media:    mediaSlots,
			entities: entitySlots,
			colors:   colors,
		},
	}
	h.SetArtwork(locator)

	scope := auth.Scope{
		ProfileID:    "profile-default",
		AllLibraries: true,
		Revealed:     true,
	}
	if err := h.annotateCards(context.Background(), scope, items); err != nil {
		t.Fatalf("annotateCards: %v", err)
	}

	cards := make([]SourceItem, len(items))
	for i, item := range items {
		cards[i] = h.sourceItem(item, scope.Revealed)
	}
	if _, err := json.Marshal(cards); err != nil {
		t.Fatalf("marshal cards: %v", err)
	}

	if locator.slotCalls != 0 || locator.entitySlotCalls != 0 {
		t.Fatalf("per-slot ArtworkVersion calls = (media:%d, entity:%d), want (0, 0) when ArtworkBatchLocator is implemented",
			locator.slotCalls, locator.entitySlotCalls)
	}
	if locator.batchCalls != mediaCount || locator.entityBatch != entityCount {
		t.Fatalf("batch version calls = (media:%d, entity:%d), want (%d, %d)",
			locator.batchCalls, locator.entityBatch, mediaCount, entityCount)
	}
	if locator.colorCalls != mediaCount || locator.entityColor != entityCount {
		t.Fatalf("dominant color calls = (media:%d, entity:%d), want (%d, %d)",
			locator.colorCalls, locator.entityColor, mediaCount, entityCount)
	}
	for i, card := range cards {
		if card.Artwork == nil || card.Artwork.Poster == "" || card.Artwork.DominantColor == "" {
			t.Fatalf("card[%d] (%s) missing expected artwork/color: %+v", i, card.ID, card.Artwork)
		}
	}
}

func TestArtworkServiceWarmDominantColorAvoidsDiskReads(t *testing.T) {
	t.Parallel()
	const cardCount = 50

	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	svc := artwork.NewService(st, nil, t.TempDir())
	h.SetArtwork(svc)

	// Encode a deterministic solid-red PNG once for all 50 posters.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0xff, A: 0xff})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	posterBytes := pngBuf.Bytes()
	aged := time.Now().Add(-time.Hour)

	items := make([]store.SourceItem, cardCount)
	for i := 0; i < cardCount; i++ {
		id := store.MediaID(fmt.Sprintf("media-warm-%02d", i))
		poster := svc.PosterPath(id)
		if err := os.MkdirAll(filepath.Dir(poster), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(poster, posterBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(poster, aged, aged); err != nil {
			t.Fatal(err)
		}
		items[i] = store.SourceItem{
			ID:        id,
			LibraryID: "library-local",
			Kind:      "media",
			Title:     fmt.Sprintf("Warm Media %02d", i),
		}
	}

	// Cold pass: computes dominant color, writes .color sidecars, and warms memory cache.
	for i, item := range items {
		card := h.sourceItem(item, true)
		if card.Artwork == nil || card.Artwork.DominantColor != "#ff0000" {
			t.Fatalf("cold card[%d] artwork = %+v, want dominantColor #ff0000", i, card.Artwork)
		}
	}

	// Poison every .color sidecar on disk with a matching version token and a
	// different color (#00ff00). A warm read that touches the .color file on
	// disk would observe #00ff00 instead of the cached #ff0000.
	for _, item := range items {
		version, ok := svc.ArtworkVersion(item.ID, artwork.SlotPoster)
		if !ok {
			t.Fatalf("missing poster version for %s", item.ID)
		}
		colorSidecar := svc.PosterPath(item.ID) + ".color"
		if err := os.WriteFile(colorSidecar, []byte(version+" #00ff00\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Warm pass: must serve #ff0000 from memory with 0 disk .color reads.
	for i, item := range items {
		card := h.sourceItem(item, true)
		if card.Artwork == nil || card.Artwork.DominantColor != "#ff0000" {
			t.Fatalf("warm card[%d] artwork = %+v, want cached #ff0000 without .color disk read", i, card.Artwork)
		}
		if got, ok := svc.DominantColor(item.ID); !ok || got != "#ff0000" {
			t.Fatalf("warm DominantColor(%s) = (%q, %v), want (#ff0000, true)", item.ID, got, ok)
		}
	}
}
