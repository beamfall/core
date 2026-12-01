package conductor

import (
	"errors"
	"slices"

	"github.com/beamfall/core/internal/store"
)

// Ambient remote (CORE-2990, photos design T7). A phone or the web app drives
// a group's slide timeline without joining the group: skip forward or back,
// pause, resume and hide the showing item from the slideshow. Any session of
// the group's Profile may do so, as with a TV remote in the same household.
//
// When the starting member names the sequence's items, the group knows which
// item each slide shows, so the remote can favourite, hide or open it.
// Hidden items drop out of the sequence: slide indexes count only the items
// left, on the group and on every member alike.

// SlideAction is one remote command on a slide timeline.
type SlideAction string

// The closed set of remote commands.
const (
	SlideNext     SlideAction = "next"
	SlidePrevious SlideAction = "previous"
	SlidePause    SlideAction = "pause"
	SlideResume   SlideAction = "resume"
	SlideHide     SlideAction = "hide"
	// SlideCurrent reads the showing slide without moving anything, so a
	// remote that opened mid-slideshow can name it.
	SlideCurrent SlideAction = "current"
)

// MaxSlideItems bounds the sequence a member names, and so the hidden set.
const MaxSlideItems = 1000

// ErrNoSlides reports a remote command on a group that shows no slides.
var ErrNoSlides = errors.New("conductor: group shows no slides")

// ErrSlideAction reports an unknown remote command, a hide with no item to
// hide, or a sequence over MaxSlideItems.
var ErrSlideAction = errors.New("conductor: invalid slide command")

// slideSequence is the group's knowledge of what its slides display.
type slideSequence struct {
	// items is the sequence the starting member named, in order. Empty when
	// the sequence is client-only.
	items []store.MediaID
	// hidden is what the remote hid, in the order it was hidden.
	hidden []store.MediaID
}

// shown returns the items left once the hidden ones are dropped.
func (q *slideSequence) shown() []store.MediaID {
	out := make([]store.MediaID, 0, len(q.items))
	for _, item := range q.items {
		if !slices.Contains(q.hidden, item) {
			out = append(out, item)
		}
	}
	return out
}

// itemAt returns the item slide index shows, or "" when the group does not
// know the sequence. A slideshow loops, so the index wraps.
func (q *slideSequence) itemAt(index int) store.MediaID {
	if q == nil || index < 0 {
		return ""
	}
	shown := q.shown()
	if len(shown) == 0 {
		return ""
	}
	return shown[index%len(shown)]
}

// slideTransitionLocked returns the transition for anchor, naming the item it
// shows when the group knows the sequence. g.mu must be held.
func (g *Group) slideTransitionLocked(anchor SlideAnchor) Transition {
	if anchor.Item == "" {
		anchor.Item = g.sequence.itemAt(anchor.Index)
	}
	var hidden *[]store.MediaID
	if g.sequence != nil && len(g.sequence.hidden) > 0 {
		snapshot := slices.Clone(g.sequence.hidden)
		hidden = &snapshot
	}
	return Transition{Item: anchor.Item, PresentAt: anchor.At, Paused: anchor.Paused, Slide: &anchor, Hidden: hidden}
}

// SlideSequence is Slide with the sequence's items named, so the group knows
// what each slide shows. Items the remote hid stay hidden across restarts of
// the slideshow; slide indexes count only the items left.
func (r *Registry) SlideSequence(id string, profile store.ProfileID, session store.SessionID, s Slides, items []store.MediaID) (Transition, error) {
	if !s.valid() {
		return Transition{}, ErrSlides
	}
	if len(items) > MaxSlideItems || slices.Contains(items, "") {
		return Transition{}, ErrSlideAction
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
	next := &slideSequence{items: slices.Clone(items)}
	if g.sequence != nil {
		next.hidden = g.sequence.hidden
	}
	g.sequence = next
	return g.slideTransitionLocked(anchor), nil
}

// ControlSlides applies one remote command to the group's slide timeline and
// returns the transition every member applies. A skip presents its slide one
// PreBufferWindow from now; pause holds the showing slide and resume restarts
// its interval now. Hide drops item, or the showing item when item is empty,
// from the sequence; hiding the showing item brings the next one in.
func (r *Registry) ControlSlides(id string, profile store.ProfileID, action SlideAction, item store.MediaID) (Transition, error) {
	g, err := r.lookup(id, profile)
	if err != nil {
		return Transition{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.slides == nil {
		return Transition{}, ErrNoSlides
	}
	now := r.now()
	cur := g.slides.Current(now)
	if cur.Item == "" {
		cur.Item = g.sequence.itemAt(cur.Index)
	}
	skip := func(index int) {
		cur.Index = max(index, 0)
		cur.At = now.Add(PreBufferWindow)
		cur.Item = ""
	}
	switch action {
	case SlideCurrent:
		return g.slideTransitionLocked(cur), nil
	case SlideNext:
		skip(cur.Index + 1)
	case SlidePrevious:
		skip(cur.Index - 1)
	case SlidePause:
		cur.Paused = true
	case SlideResume:
		if cur.Paused {
			cur.Paused = false
			cur.At = now
		}
	case SlideHide:
		if err := g.hideLocked(&cur, item); err != nil {
			return Transition{}, err
		}
		if cur.Item == "" {
			skip(cur.Index)
		}
	default:
		return Transition{}, ErrSlideAction
	}
	g.slides = &cur
	return g.slideTransitionLocked(cur), nil
}

// hideLocked adds item (or the showing item) to the hidden set. When the
// showing item is hidden it clears cur.Item so the caller brings the next one
// in at the same index; otherwise it moves cur.Index to where the showing item
// now sits, so the screen does not change. g.mu must be held.
func (g *Group) hideLocked(cur *SlideAnchor, item store.MediaID) error {
	if item == "" {
		item = cur.Item
	}
	if item == "" {
		return ErrSlideAction
	}
	if g.sequence == nil {
		g.sequence = &slideSequence{}
	}
	if !slices.Contains(g.sequence.hidden, item) {
		if len(g.sequence.hidden) >= MaxSlideItems {
			return ErrSlideAction
		}
		g.sequence.hidden = append(g.sequence.hidden, item)
	}
	if item == cur.Item {
		cur.Item = ""
		return nil
	}
	if at := slices.Index(g.sequence.shown(), cur.Item); at >= 0 && cur.Item != "" {
		cur.Index = at
	}
	return nil
}
