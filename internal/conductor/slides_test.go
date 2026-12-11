package conductor

import (
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestSlideAnchorCurrentFollowsTheAbsoluteSchedule(t *testing.T) {
	at := time.Unix(1_700_000_000, 0).UTC()
	anchor := SlideAnchor{Slides: Slides{Index: 3, Item: "m3", Interval: 12 * time.Second}, At: at}
	cases := []struct {
		after     time.Duration
		wantIndex int
		wantAt    time.Time
	}{
		{-time.Second, 3, at},
		{0, 3, at},
		{11999 * time.Millisecond, 3, at},
		{12 * time.Second, 4, at.Add(12 * time.Second)},
		{10 * time.Minute, 53, at.Add(10 * time.Minute)},
	}
	for _, c := range cases {
		got := anchor.Current(at.Add(c.after))
		if got.Index != c.wantIndex || !got.At.Equal(c.wantAt) {
			t.Errorf("Current(+%v) = index %d at %v, want %d at %v", c.after, got.Index, got.At, c.wantIndex, c.wantAt)
		}
		if moved := got.Index != anchor.Index; moved == (got.Item != "") {
			t.Errorf("Current(+%v) item = %q; the item must be kept only while the index holds", c.after, got.Item)
		}
	}
	paused := anchor
	paused.Paused = true
	if got := paused.Current(at.Add(time.Hour)); got != paused {
		t.Errorf("a paused timeline moved: %+v", got)
	}
}

func TestSlideStartsOnePreBufferAheadAndJoinersSyncIn(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	r := NewRegistryWithClock(func() time.Time { return now })
	g := r.Form("p1")
	if err := r.Join(g.ID, "p1", Member{SessionID: "tv1"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := r.SlideTransition(g.ID, "p1"); err != nil || ok {
		t.Fatalf("SlideTransition before any slides = %v, %v; want none", ok, err)
	}
	s := Slides{Index: 0, Item: "m0", Interval: 12 * time.Second, Fade: 2 * time.Second, Queue: "collection=c1"}
	tr, err := r.Slide(g.ID, "p1", "tv1", s)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Slide == nil || tr.Item != "m0" || !tr.PresentAt.Equal(now.Add(PreBufferWindow)) || tr.Slide.Queue != "collection=c1" {
		t.Fatalf("transition = %+v", tr)
	}

	now = now.Add(PreBufferWindow + 25*time.Second)
	join, ok, err := r.SlideTransition(g.ID, "p1")
	if err != nil || !ok {
		t.Fatalf("SlideTransition = %v, %v", ok, err)
	}
	if join.Slide.Index != 2 || !join.PresentAt.Equal(tr.PresentAt.Add(24*time.Second)) || join.Item != "" {
		t.Fatalf("join transition = %+v, want slide 2 presented at anchor+24s", join.Slide)
	}
	if join.Slide.Interval != s.Interval || join.Slide.Fade != s.Fade || join.Slide.Queue != s.Queue {
		t.Fatalf("join transition lost its timing: %+v", join.Slide)
	}
}

func TestSlideRefusesOutsidersAndInvalidTimelines(t *testing.T) {
	r := NewRegistry()
	g := r.Form("p1")
	if err := r.Join(g.ID, "p1", Member{SessionID: "tv1"}); err != nil {
		t.Fatal(err)
	}
	ok := Slides{Item: "m0", Interval: 5 * time.Second}
	if _, err := r.Slide(g.ID, "p1", "phone", ok); !errors.Is(err, ErrNotMember) {
		t.Errorf("non-member err = %v", err)
	}
	if _, err := r.Slide(g.ID, "p2", "tv1", ok); !errors.Is(err, ErrWrongProfile) {
		t.Errorf("cross-profile err = %v", err)
	}
	for name, bad := range map[string]Slides{
		"no item":       {Interval: 5 * time.Second},
		"negative":      {Index: -1, Item: "m", Interval: 5 * time.Second},
		"fast":          {Item: "m", Interval: time.Millisecond},
		"slow":          {Item: "m", Interval: 2 * time.Hour},
		"fade too long": {Item: "m", Interval: 5 * time.Second, Fade: 5 * time.Second},
		"queue":         {Item: "m", Interval: 5 * time.Second, Queue: string(make([]byte, MaxSlideQueue+1))},
	} {
		if _, err := r.Slide(g.ID, "p1", "tv1", bad); !errors.Is(err, ErrSlides) {
			t.Errorf("%s: err = %v, want ErrSlides", name, err)
		}
	}
}

// TestTwoTVsStayWithinSyncBoundOverTenMinutes covers CORE-2989's 100 ms bound
// on the server side, on a fake clock with no sleeps. Two TVs hold clocks that
// disagree with the server by +45 ms and -45 ms (90 ms apart, inside the
// DriftNudgeThreshold-scale LAN accuracy the design assumes). TV B joins 7.3 s
// late. Every 250 ms of fake time each TV asks the server where the timeline
// is (a join or reconnect is the same read), then converts the slide's
// PresentAt into its own clock. Over 10 minutes both TVs must show the same slide index
// and present it no more than 100 ms apart on their own clocks, with no drift
// accumulating from the schedule itself.
func TestTwoTVsStayWithinSyncBoundOverTenMinutes(t *testing.T) {
	const bound = 100 * time.Millisecond
	start := time.Unix(1_700_000_000, 0).UTC()
	now := start
	r := NewRegistryWithClock(func() time.Time { return now })
	g := r.Form("p1")
	for _, tv := range []store.SessionID{"tvA", "tvB"} {
		if err := r.Join(g.ID, "p1", Member{SessionID: tv}); err != nil {
			t.Fatal(err)
		}
	}
	offsetA, offsetB := 45*time.Millisecond, -45*time.Millisecond
	s := Slides{Index: 0, Item: "m0", Interval: 12 * time.Second, Fade: 2 * time.Second}
	first, err := r.Slide(g.ID, "p1", "tvA", s)
	if err != nil {
		t.Fatal(err)
	}

	// local is when a TV with the given clock error sees an instant.
	local := func(at time.Time, offset time.Duration) time.Time { return at.Add(offset) }
	var worst time.Duration
	checked := 0
	bJoined := false
	for step := 0; now.Sub(start) <= 10*time.Minute; step++ {
		elapsed := now.Sub(start)
		if elapsed >= 7300*time.Millisecond {
			bJoined = true
		}
		if bJoined {
			a, okA, errA := r.SlideTransition(g.ID, "p1")
			b, okB, errB := r.SlideTransition(g.ID, "p1")
			if errA != nil || errB != nil || !okA || !okB {
				t.Fatalf("SlideTransition at +%v = %v/%v, %v/%v", elapsed, okA, okB, errA, errB)
			}
			if a.Slide.Index != b.Slide.Index || !a.PresentAt.Equal(b.PresentAt) {
				t.Fatalf("at +%v the TVs disagree: slide %d at %v vs slide %d at %v",
					elapsed, a.Slide.Index, a.PresentAt, b.Slide.Index, b.PresentAt)
			}
			// The schedule is absolute: slide i presents at first.PresentAt + i*interval.
			want := first.PresentAt.Add(time.Duration(a.Slide.Index) * s.Interval)
			if !a.PresentAt.Equal(want) {
				t.Fatalf("at +%v slide %d presents at %v, want %v (schedule drifted)", elapsed, a.Slide.Index, a.PresentAt, want)
			}
			d := local(a.PresentAt, offsetA).Sub(local(b.PresentAt, offsetB))
			if d < 0 {
				d = -d
			}
			worst = max(worst, d)
			checked++
		}
		now = now.Add(250 * time.Millisecond)
	}
	if checked < 2000 {
		t.Fatalf("only %d sync checks ran", checked)
	}
	if worst > bound {
		t.Fatalf("worst presentation skew %v exceeds %v", worst, bound)
	}
}
