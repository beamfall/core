package conductor

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func startSlides(t *testing.T, items []store.MediaID) (*Registry, *Group, *time.Time) {
	t.Helper()
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewRegistryWithClock(func() time.Time { return now })
	g := r.Form("p1")
	if err := r.Join(g.ID, "p1", Member{SessionID: "tv1"}); err != nil {
		t.Fatal(err)
	}
	s := Slides{Index: 0, Item: "m0", Interval: 10 * time.Second, Fade: time.Second, Queue: "album=a1"}
	if _, err := r.SlideSequence(g.ID, "p1", "tv1", s, items); err != nil {
		t.Fatal(err)
	}
	return r, g, &now
}

func TestControlSlidesSkipsPausesAndResumesFromAnyProfileSession(t *testing.T) {
	r, g, now := startSlides(t, []store.MediaID{"m0", "m1", "m2"})
	*now = now.Add(PreBufferWindow + 15*time.Second) // slide 1 is showing
	if cur, err := r.ControlSlides(g.ID, "p1", SlideCurrent, ""); err != nil || cur.Item != "m1" || cur.Slide.Index != 1 {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	// "phone" never joined: a remote in the same Profile drives the group.
	tr, err := r.ControlSlides(g.ID, "p1", SlideNext, "")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Slide.Index != 2 || tr.Item != "m2" || !tr.PresentAt.Equal(now.Add(PreBufferWindow)) {
		t.Fatalf("next = index %d item %q at %v", tr.Slide.Index, tr.Item, tr.PresentAt)
	}
	if tr, err = r.ControlSlides(g.ID, "p1", SlidePrevious, ""); err != nil || tr.Slide.Index != 1 || tr.Item != "m1" {
		t.Fatalf("previous = %+v, %v", tr.Slide, err)
	}
	*now = now.Add(PreBufferWindow + 25*time.Second) // slide 3 wraps to m0
	paused, err := r.ControlSlides(g.ID, "p1", SlidePause, "")
	if err != nil || !paused.Paused || paused.Slide.Index != 3 || paused.Item != "m0" {
		t.Fatalf("pause = %+v, %v", paused.Slide, err)
	}
	*now = now.Add(time.Hour)
	held, _, _ := r.SlideTransition(g.ID, "p1")
	if held.Slide.Index != 3 || !held.Paused {
		t.Fatalf("a paused slideshow moved: %+v", held.Slide)
	}
	resumed, err := r.ControlSlides(g.ID, "p1", SlideResume, "")
	if err != nil || resumed.Paused || resumed.Slide.Index != 3 || !resumed.PresentAt.Equal(*now) {
		t.Fatalf("resume = %+v, %v", resumed.Slide, err)
	}
}

func TestControlSlidesHideDropsTheShowingItemEverywhere(t *testing.T) {
	r, g, now := startSlides(t, []store.MediaID{"m0", "m1", "m2"})
	*now = now.Add(PreBufferWindow + 15*time.Second) // m1 is showing
	tr, err := r.ControlSlides(g.ID, "p1", SlideHide, "")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Slide.Index != 1 || tr.Item != "m2" || tr.Hidden == nil || !slices.Equal(*tr.Hidden, []store.MediaID{"m1"}) {
		t.Fatalf("hide showing = %+v item %q hidden %v", tr.Slide, tr.Item, tr.Hidden)
	}
	// Hiding an item that is not showing keeps the screen on m2.
	tr, err = r.ControlSlides(g.ID, "p1", SlideHide, "m0")
	if err != nil || tr.Slide.Index != 0 || tr.Item != "m2" || len(*tr.Hidden) != 2 {
		t.Fatalf("hide other = %+v item %q, %v", tr.Slide, tr.Item, err)
	}
	// A restart keeps what was hidden, and a joiner hears it.
	s := Slides{Index: 0, Item: "m2", Interval: 10 * time.Second}
	if _, err := r.SlideSequence(g.ID, "p1", "tv1", s, []store.MediaID{"m0", "m1", "m2", "m3"}); err != nil {
		t.Fatal(err)
	}
	join, _, _ := r.SlideTransition(g.ID, "p1")
	if join.Hidden == nil || len(*join.Hidden) != 2 {
		t.Fatalf("joiner hidden = %v", join.Hidden)
	}
}

func TestControlSlidesRefusals(t *testing.T) {
	r := NewRegistry()
	g := r.Form("p1")
	if _, err := r.ControlSlides(g.ID, "p1", SlideNext, ""); !errors.Is(err, ErrNoSlides) {
		t.Errorf("no slides err = %v", err)
	}
	r, g, _ = startSlides(t, nil)
	if _, err := r.ControlSlides(g.ID, "p2", SlideNext, ""); !errors.Is(err, ErrWrongProfile) {
		t.Errorf("cross-profile err = %v", err)
	}
	if _, err := r.ControlSlides(g.ID, "p1", "rewind", ""); !errors.Is(err, ErrSlideAction) {
		t.Errorf("unknown action err = %v", err)
	}
	// m0 is the anchor item even without a named sequence; once skipped the
	// group no longer knows what shows, so hide needs the item.
	if _, err := r.ControlSlides(g.ID, "p1", SlideNext, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ControlSlides(g.ID, "p1", SlideHide, ""); !errors.Is(err, ErrSlideAction) {
		t.Errorf("hide without item err = %v", err)
	}
	if tr, err := r.ControlSlides(g.ID, "p1", SlideHide, "m7"); err != nil || tr.Hidden == nil {
		t.Errorf("hide named = %+v, %v", tr, err)
	}
	s := Slides{Item: "m0", Interval: 10 * time.Second}
	if _, err := r.SlideSequence(g.ID, "p1", "tv1", s, []store.MediaID{"m0", ""}); !errors.Is(err, ErrSlideAction) {
		t.Errorf("empty item err = %v", err)
	}
}
