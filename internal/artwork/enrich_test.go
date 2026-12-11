package artwork

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func importEnriched(t *testing.T, svc *Service, id store.EntityID, slot string, source EnrichmentSource, data string) bool {
	t.Helper()
	written, err := svc.ImportEntityEnrichedArtwork(context.Background(), id, slot, source, []byte(data))
	if err != nil {
		t.Fatalf("ImportEntityEnrichedArtwork(%s, %s, %+v): %v", id, slot, source, err)
	}
	return written
}

// slotScraper returns the scraper recorded beside an enricher-filled slot.
func slotScraper(t *testing.T, svc *Service, id store.EntityID, slot string) string {
	t.Helper()
	dst := svc.EntityArtworkPath(id, slot)
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	marker, ok := readEnrichedSlot(dst, info)
	if !ok {
		return ""
	}
	return marker.Scraper
}

func slotBytes(t *testing.T, svc *Service, id store.EntityID, slot string) []byte {
	t.Helper()
	data, err := os.ReadFile(svc.EntityArtworkPath(id, slot))
	if err != nil {
		t.Fatalf("read %s %s: %v", id, slot, err)
	}
	return data
}

// TestEntityEnrichedArtworkPrecedence (CORE-4265): enrichers fill an Entity's
// slots in declared order rather than first-writer-wins. An unranked fallback
// fills only an empty slot, a ranked source replaces a worse-ranked or
// identification image, a source's own unchanged URL is refused before any
// fetch and a changed one is taken.
func TestEntityEnrichedArtworkPrecedence(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeScaler{}, t.TempDir())
	fallback := EnrichmentSource{Plugin: "music", Scraper: "images-a", URL: "https://images.example.test/a/1.jpg"}
	other := EnrichmentSource{Plugin: "music", Scraper: "images-b", URL: "https://images.example.test/b/1.jpg"}

	if !importEnriched(t, svc, "artist", SlotLogo, fallback, "fallback-logo") {
		t.Fatal("an unranked fallback did not fill an empty slot")
	}
	if svc.EntitySlotAccepts("artist", SlotLogo, fallback) {
		t.Fatal("the same source and URL was accepted again; a refresh would refetch an unchanged image")
	}
	if svc.EntitySlotAccepts("artist", SlotLogo, other) {
		t.Fatal("a second unranked fallback replaced the first")
	}
	changed := fallback
	changed.URL = "https://images.example.test/a/2.jpg"
	if !importEnriched(t, svc, "artist", SlotLogo, changed, "fallback-logo-2") {
		t.Fatal("the same source with a changed URL was refused")
	}

	second := EnrichmentSource{Plugin: "music", Scraper: "images-b", Rank: 2, URL: "https://images.example.test/b/2.jpg"}
	first := EnrichmentSource{Plugin: "music", Scraper: "images-c", Rank: 1, URL: "https://images.example.test/c/1.jpg"}
	if !importEnriched(t, svc, "artist", SlotLogo, second, "rank-2-logo") {
		t.Fatal("a ranked source did not replace an unranked fallback")
	}
	if !importEnriched(t, svc, "artist", SlotLogo, first, "rank-1-logo") {
		t.Fatal("rank 1 did not replace rank 2")
	}
	if importEnriched(t, svc, "artist", SlotLogo, second, "rank-2-again") {
		t.Fatal("rank 2 replaced rank 1")
	}
	if got := slotScraper(t, svc, "artist", SlotLogo); got != "images-c" {
		t.Fatalf("logo source = %q, want the rank-1 images-c", got)
	}

	// Identification's image is kept from a fallback and replaced by a
	// ranked source.
	if err := svc.ImportEntityArtwork(context.Background(), "show", SlotBanner, []byte("identified-banner")); err != nil {
		t.Fatal(err)
	}
	if importEnriched(t, svc, "show", SlotBanner, fallback, "fallback-banner") {
		t.Fatal("an unranked fallback replaced identification artwork")
	}
	if !importEnriched(t, svc, "show", SlotBanner, second, "ranked-banner") {
		t.Fatal("a ranked source did not replace identification artwork")
	}

	// A marker left beside a file some other writer replaced is ignored: the
	// slot reads as identification artwork again.
	if err := svc.ImportEntityArtwork(context.Background(), "show", SlotBanner, []byte("re-identified banner")); err != nil {
		t.Fatal(err)
	}
	if svc.EntitySlotAccepts("show", SlotBanner, EnrichmentSource{Plugin: "music", Scraper: "images-z", URL: "https://images.example.test/z.jpg"}) {
		t.Fatal("a stale marker let a fallback replace artwork it does not describe")
	}
}

// TestEntityEnrichedArtworkLocalAndInherited (CORE-4265, CORE-4264,
// CORE-1260): local artwork outranks every enricher, and an inherited poster
// is the lowest priority, replaced by any source with its mark cleared.
func TestEntityEnrichedArtworkLocalAndInherited(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeScaler{}, t.TempDir())
	best := EnrichmentSource{Plugin: "music", Scraper: "images", Rank: 1, URL: "https://images.example.test/1.jpg"}

	locked := svc.EntityArtworkPath("artist", SlotBackdrop)
	if err := os.MkdirAll(filepath.Dir(locked), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(locked, []byte("local fanart"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSlotLock(locked, slotLock{Source: SourceLocal, Path: "/music/Artist/fanart.jpg"}); err != nil {
		t.Fatal(err)
	}
	if svc.EntitySlotAccepts("artist", SlotBackdrop, best) {
		t.Fatal("a rank-1 enricher was accepted over locked local artwork")
	}
	if importEnriched(t, svc, "artist", SlotBackdrop, best, "scraped") {
		t.Fatal("ImportEntityEnrichedArtwork wrote over locked local artwork")
	}
	if got := slotBytes(t, svc, "artist", SlotBackdrop); !bytes.Equal(got, []byte("local fanart")) {
		t.Fatalf("locked backdrop = %q, want the local file", got)
	}

	poster := svc.EntityPosterPath("artist")
	if err := os.WriteFile(poster, []byte("album cover"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inheritedMarkerPath(poster), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := best
	fallback.Rank = 0
	if !importEnriched(t, svc, "artist", SlotPoster, fallback, "artist photo") {
		t.Fatal("an unranked fallback did not replace an inherited poster")
	}
	if svc.EntityPosterInherited("artist") {
		t.Fatal("the inherited mark survived an enricher's poster")
	}
	if svc.EntitySlotAccepts("artist", "nope", best) {
		t.Fatal("an unknown slot was accepted")
	}
}
