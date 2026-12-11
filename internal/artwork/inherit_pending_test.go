package artwork

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// holdSelection leaves a member's poster slot with a selection journal whose
// publication has not landed: the catalog has moved on, but the file on disk
// is still the replaced poster until that Media's own recovery settles it.
func (s *shelf) holdSelection(id store.MediaID) {
	s.t.Helper()
	path := artworkSelectionPath(filepath.Dir(s.svc.PosterPath(id)), SlotPoster, s.lib)
	if err := writeArtworkSelection(path, artworkSelection{CandidateID: "candidate-new", Publication: "pub-new", Data: []byte("cover-new")}); err != nil {
		s.t.Fatal(err)
	}
}

// interruptLocalImport leaves the marker a local import writes before it
// publishes, as an import that never finished does.
func (s *shelf) interruptLocalImport(id store.MediaID) {
	s.t.Helper()
	if err := writeSlotLock(s.svc.PosterPath(id), slotLock{Source: SourceLocal}); err != nil {
		s.t.Fatal(err)
	}
}

// inheritPass runs only the sweep's Entity pass to completion. A whole sweep
// first takes each Media's artwork lock, which settles its journals, so the
// Entity pass sees a pending publication only while one is still in flight
// or its recovery keeps failing; running the pass alone holds that state.
func (s *shelf) inheritPass() {
	s.t.Helper()
	var checkpoint sweepCheckpoint
	for i := 0; ; i++ {
		if i > 1000 {
			s.t.Fatal("entity pass never completed")
		}
		more, err := s.svc.inheritEntityPosters(context.Background(), &checkpoint)
		if err != nil {
			s.t.Fatal(err)
		}
		if !more {
			return
		}
	}
}

// CORE-3742: a member poster whose publication is pending is not a source.
// Inheritance takes the next settled cover, an Entity with only pending
// sources gets no copy, and a copy taken before the slot went pending is
// dropped rather than kept as a stale poster, across repeated passes.
func TestInheritanceSkipsMemberPostersPendingPublication(t *testing.T) {
	s := newShelf(t)
	s.entity("entity-box", "box")
	journaled := s.item("journaled", "cover-old")
	s.holds("entity-box", journaled, 1)
	s.holds("entity-box", s.item("settled", "cover-settled"), 2)
	s.holdSelection(journaled)

	s.entity("entity-lone", "box")
	importing := s.item("importing", "cover-before-import")
	s.holds("entity-lone", importing, 1)
	s.interruptLocalImport(importing)

	s.entity("entity-later", "box")
	later := s.item("later", "cover-later-old")
	s.holds("entity-later", later, 1)

	s.inheritPass()

	s.wantPoster("entity-box", "cover-settled", true)
	s.wantPoster("entity-lone", "", false)
	s.wantPoster("entity-later", "cover-later-old", true)

	s.holdSelection(later)
	s.inheritPass()
	s.inheritPass()

	s.wantPoster("entity-box", "cover-settled", true)
	s.wantPoster("entity-lone", "", false)
	s.wantPoster("entity-later", "", false)
	if data, err := os.ReadFile(s.svc.PosterPath(later)); err != nil || string(data) != "cover-later-old" {
		t.Fatalf("member poster = %q, %v; the Entity pass must leave it to recovery", data, err)
	}
}

// A mosaic leaves out a member poster whose publication is pending.
func TestMosaicSkipsPostersPendingPublication(t *testing.T) {
	s := newMosaicShelf(t)
	s.entity("entity-tag", "tag")
	pending := s.item("a", solidCover(t, red, 40))
	s.tags("entity-tag", pending)
	s.holdSelection(pending)
	for i, c := range []color.RGBA{green, blue, yellow, magenta} {
		s.tags("entity-tag", s.item(string(rune('b'+i)), solidCover(t, c, 42+2*i)))
	}

	s.inheritPass()

	tiles := quarters(s.decodePoster("entity-tag"))
	if hasTile(tiles, red) {
		t.Fatalf("mosaic tiles = %v include the pending poster", tiles)
	}
	for _, want := range []color.RGBA{green, blue, yellow, magenta} {
		if !hasTile(tiles, want) {
			t.Errorf("no tile is about %v", want)
		}
	}
}
