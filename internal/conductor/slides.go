package conductor

import (
	"errors"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Slide timeline (CORE-2989). An Ambient Group can run a timed sequence of
// still items beside, and independent of, its audio timeline: every member
// shows slide Index at server instant At, and slide Index+k at
// At + k×Interval. The schedule is absolute, so members never accumulate
// drift from one another: each converts the server instants through its own
// calibrated clock offset and changes slides at the same wall-clock moment.
// Sequence COMPOSITION stays client-owned. Queue is an opaque descriptor the
// starting member supplies so a joining member loads the same sequence, and
// Item names the anchor slide so a member can realign if its sequence differs.

// Slide interval and fade bounds. They bound a member's timer, not a product
// choice: clients apply their own narrower ranges.
const (
	MinSlideInterval = time.Second
	MaxSlideInterval = time.Hour
	// MaxSlideQueue bounds the opaque sequence descriptor in bytes.
	MaxSlideQueue = 512
)

// ErrSlides reports an invalid slide timeline: an interval out of bounds, a
// fade not shorter than the interval, a negative index or an oversized queue.
var ErrSlides = errors.New("conductor: invalid slide timeline")

// Slides is what a member asks the group to show.
type Slides struct {
	// Index is the position of Item in the member's sequence.
	Index int
	// Item is the Media the anchor slide shows.
	Item store.MediaID
	// Interval is the time each slide holds before the next starts.
	Interval time.Duration
	// Fade is how long each change takes, starting at the slide boundary.
	Fade time.Duration
	// Paused holds the timeline on Index.
	Paused bool
	// Queue is the opaque descriptor of the sequence.
	Queue string
}

func (s Slides) valid() bool {
	return s.Index >= 0 && s.Item != "" &&
		s.Interval >= MinSlideInterval && s.Interval <= MaxSlideInterval &&
		s.Fade >= 0 && s.Fade < s.Interval && len(s.Queue) <= MaxSlideQueue
}

// SlideAnchor is a slide timeline pinned to the server clock: slide Index
// presents at At.
type SlideAnchor struct {
	Slides
	At time.Time
}

// Current returns the anchor moved to the slide showing at t: its index and the
// instant it presented. A paused timeline, or a t before the anchor, returns
// the anchor unchanged. Item is cleared when the index moves, since the group
// does not know the sequence.
func (a SlideAnchor) Current(t time.Time) SlideAnchor {
	if a.Paused || a.Interval <= 0 || t.Before(a.At) {
		return a
	}
	steps := int(t.Sub(a.At) / a.Interval)
	if steps == 0 {
		return a
	}
	moved := a
	moved.Index += steps
	moved.At = a.At.Add(time.Duration(steps) * a.Interval)
	moved.Item = ""
	return moved
}

// Slide sets the group's slide timeline from a member and returns the
// transition every member applies. The anchor slide presents one
// PreBufferWindow from now, so every member has time to fetch and decode it.
// Only a member can move the timeline, as with the audio transition.
func (r *Registry) Slide(id string, profile store.ProfileID, session store.SessionID, s Slides) (Transition, error) {
	if !s.valid() {
		return Transition{}, ErrSlides
	}
	g, err := r.lookup(id, profile)
	if err != nil {
		return Transition{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.members[session]; !ok {
		return Transition{}, ErrNotMember
	}
	anchor := SlideAnchor{Slides: s, At: r.now().Add(PreBufferWindow)}
	g.slides = &anchor
	return slideTransition(anchor), nil
}

// SlideTransition returns the transition that brings a member onto the group's
// slide timeline as it stands now, or false when the group shows no slides.
// A joining or reconnecting member is sent it, so it syncs in without moving
// the timeline for anyone else.
func (r *Registry) SlideTransition(id string, profile store.ProfileID) (Transition, bool, error) {
	g, err := r.lookup(id, profile)
	if err != nil {
		return Transition{}, false, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.slides == nil {
		return Transition{}, false, nil
	}
	return slideTransition(g.slides.Current(r.now())), true, nil
}

func slideTransition(anchor SlideAnchor) Transition {
	return Transition{Item: anchor.Item, PresentAt: anchor.At, Paused: anchor.Paused, Slide: &anchor}
}
