// Package playbacklayers models a playback session with two independent
// layers (CORE-2233): a picture layer and a sound layer, each with its own
// queue, current entry, position, transport, volume and mute.
//
// The picture layer plays a queue of picture-bearing Media; with no picture
// entry it falls back to the Visual over the sound layer. The sound layer
// plays its own queue. Starting the picture layer over an audible sound layer
// keeps the sound and starts the picture muted; ending either layer leaves the
// other playing and audible.
//
// The package is the reference semantics for clients and for the layered
// wire proposed in openspec/changes/core-2233-layered-playback-session. It does
// no I/O. Until that wire exists, ApplyControl maps the existing un-layered
// session-control verbs onto a session.
package playbacklayers

import (
	"errors"
	"slices"

	"github.com/beamfall/core/internal/store"
)

// Layer names one of the two layers of a session.
type Layer string

const (
	Picture Layer = "picture"
	Sound   Layer = "sound"
)

func (l Layer) other() Layer {
	if l == Picture {
		return Sound
	}
	return Picture
}

// Repeat is a layer's repeat mode, matching the Play Queue's values.
type Repeat = store.QueueRepeatMode

// Content is what the picture surface renders.
type Content string

const (
	ContentNone   Content = "none"
	ContentMedia  Content = "media"
	ContentVisual Content = "visual"
)

// MaxVolume is the top of the 0–100 volume scale session control uses.
const MaxVolume = store.SessionControlMaxVolume

var (
	ErrUnknownLayer  = errors.New("unknown playback layer")
	ErrEmptyQueue    = errors.New("layer queue is empty")
	ErrEntryIndex    = errors.New("entry index out of range")
	ErrLayerIdle     = errors.New("layer is not playing")
	ErrVolume        = errors.New("volume must be between 0 and 100")
	ErrPosition      = errors.New("position must not be negative")
	ErrSwapNeedsBoth = errors.New("swapping needs both layers playing")
	ErrRepeat        = errors.New("repeat must be off, all or one")
)

// Entry is one queued item of a layer.
type Entry struct {
	ID      string
	MediaID store.MediaID
}

// LayerState is one layer's queue and transport. Current is -1 while the
// layer is idle.
type LayerState struct {
	Entries    []Entry
	Current    int
	PositionMS int64
	Paused     bool
	Muted      bool
	Volume     int
	Repeat     Repeat
}

// Active reports whether the layer has a current entry.
func (l LayerState) Active() bool { return l.Current >= 0 && l.Current < len(l.Entries) }

// Session is a two-layer playback session. The zero value is not ready; use New.
type Session struct {
	picture, sound LayerState
	focus          Layer
	muted          bool
}

// New returns an idle session with full volume on both layers and focus on
// the sound layer.
func New() *Session {
	idle := LayerState{Current: -1, Volume: MaxVolume, Repeat: store.QueueRepeatOff}
	return &Session{picture: idle, sound: idle, focus: Sound}
}

func (s *Session) layer(l Layer) (*LayerState, error) {
	switch l {
	case Picture:
		return &s.picture, nil
	case Sound:
		return &s.sound, nil
	}
	return nil, ErrUnknownLayer
}

func (s *Session) active(l Layer) (*LayerState, error) {
	st, err := s.layer(l)
	if err != nil {
		return nil, err
	}
	if !st.Active() {
		return nil, ErrLayerIdle
	}
	return st, nil
}

// Layer returns a copy of one layer's state.
func (s *Session) Layer(l Layer) (LayerState, error) {
	st, err := s.layer(l)
	if err != nil {
		return LayerState{}, err
	}
	out := *st
	out.Entries = slices.Clone(st.Entries)
	return out, nil
}

// Focused is the layer that un-layered Next, Previous, seek and volume act on.
func (s *Session) Focused() Layer { return s.focus }

// Focus moves focus to a playing layer.
func (s *Session) Focus(l Layer) error {
	if _, err := s.active(l); err != nil {
		return err
	}
	s.focus = l
	return nil
}

// Start replaces a layer's queue and plays entries[index] from the start. It
// never asks and never stops the other layer. The picture layer starts muted
// when the sound layer is audible; the sound layer takes the audio, muting the
// picture layer's own sound.
func (s *Session) Start(l Layer, entries []Entry, index int) error {
	st, err := s.layer(l)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return ErrEmptyQueue
	}
	if index < 0 || index >= len(entries) {
		return ErrEntryIndex
	}
	other, _ := s.layer(l.other())
	st.Entries = slices.Clone(entries)
	st.Current, st.PositionMS, st.Paused = index, 0, false
	st.Muted = l == Picture && other.Active() && !other.Muted
	if l == Sound && other.Active() {
		other.Muted = true
	}
	s.focus = l
	return nil
}

// Skip moves a playing layer to its next or previous entry. Next past the
// last entry wraps under repeat all and otherwise ends the layer. Previous on
// the first entry wraps under repeat all and otherwise restarts it.
func (s *Session) Skip(l Layer, direction string) error {
	st, err := s.active(l)
	if err != nil {
		return err
	}
	if direction == store.SessionDirectionPrevious {
		switch {
		case st.Current > 0:
			st.Current--
		case st.Repeat == store.QueueRepeatAll:
			st.Current = len(st.Entries) - 1
		}
		st.PositionMS = 0
		return nil
	}
	s.advance(l, st)
	return nil
}

// Ended records that a layer's current entry played to its end. Repeat one
// replays it; otherwise the layer advances as Next does.
func (s *Session) Ended(l Layer) error {
	st, err := s.active(l)
	if err != nil {
		return err
	}
	if st.Repeat == store.QueueRepeatOne {
		st.PositionMS = 0
		return nil
	}
	s.advance(l, st)
	return nil
}

func (s *Session) advance(l Layer, st *LayerState) {
	st.PositionMS = 0
	switch {
	case st.Current+1 < len(st.Entries):
		st.Current++
	case st.Repeat == store.QueueRepeatAll:
		st.Current = 0
	default:
		s.finish(l, st)
	}
}

// finish idles a layer. The other layer keeps playing, takes focus and, when
// the finished layer was the one heard, becomes audible.
func (s *Session) finish(l Layer, st *LayerState) {
	wasAudible := !st.Muted
	st.Current, st.PositionMS, st.Paused, st.Muted = -1, 0, false, false
	other, _ := s.layer(l.other())
	if !other.Active() {
		return
	}
	if wasAudible {
		other.Muted = false
	}
	s.focus = l.other()
}

// Stop idles both layers, keeping their queues.
func (s *Session) Stop() {
	for _, st := range []*LayerState{&s.picture, &s.sound} {
		st.Current, st.PositionMS, st.Paused, st.Muted = -1, 0, false, false
	}
}

// Seek moves a playing layer's position.
func (s *Session) Seek(l Layer, positionMS int64) error {
	st, err := s.active(l)
	if err != nil {
		return err
	}
	if positionMS < 0 {
		return ErrPosition
	}
	st.PositionMS = positionMS
	return nil
}

// SetPaused pauses or resumes one playing layer.
func (s *Session) SetPaused(l Layer, paused bool) error {
	st, err := s.active(l)
	if err != nil {
		return err
	}
	st.Paused = paused
	return nil
}

// SetMuted mutes or unmutes one layer; unmuting both mixes them.
func (s *Session) SetMuted(l Layer, muted bool) error {
	st, err := s.layer(l)
	if err != nil {
		return err
	}
	st.Muted = muted
	return nil
}

// SetVolume sets one layer's volume on the 0–100 scale.
func (s *Session) SetVolume(l Layer, volume int) error {
	st, err := s.layer(l)
	if err != nil {
		return err
	}
	if volume < 0 || volume > MaxVolume {
		return ErrVolume
	}
	st.Volume = volume
	return nil
}

// SetRepeat sets one layer's repeat mode.
func (s *Session) SetRepeat(l Layer, mode Repeat) error {
	st, err := s.layer(l)
	if err != nil {
		return err
	}
	switch mode {
	case store.QueueRepeatOff, store.QueueRepeatAll, store.QueueRepeatOne:
		st.Repeat = mode
		return nil
	}
	return ErrRepeat
}

// SwapAudible is the one-tap swap between the two playing layers: the heard
// layer is muted and the other unmuted. From a mix, or with both muted, the
// focused layer becomes the one heard.
func (s *Session) SwapAudible() error {
	if !s.picture.Active() || !s.sound.Active() {
		return ErrSwapNeedsBoth
	}
	if s.picture.Muted != s.sound.Muted {
		s.picture.Muted, s.sound.Muted = s.sound.Muted, s.picture.Muted
		return nil
	}
	focused, _ := s.layer(s.focus)
	other, _ := s.layer(s.focus.other())
	focused.Muted, other.Muted = false, true
	return nil
}

// Audible reports whether a layer is currently heard.
func (s *Session) Audible(l Layer) bool {
	st, err := s.layer(l)
	return err == nil && st.Active() && !s.muted && !st.Muted && st.Volume > 0
}

// PictureContent is what the picture surface renders: the picture layer's
// entry, else the Visual while the sound layer plays, else nothing.
func (s *Session) PictureContent() Content {
	switch {
	case s.picture.Active():
		return ContentMedia
	case s.sound.Active():
		return ContentVisual
	}
	return ContentNone
}

// ApplyControl maps one existing un-layered session-control verb onto the
// session: pause, resume, stop, mute and unmute act on the whole session
// (mute keeps each layer's own mute for unmute to restore); skip-media, seek
// and set-volume act on the focused layer. It reports false for verbs the
// layer model does not own, which callers handle as today.
func (s *Session) ApplyControl(command string, args store.SessionControlArgs) (bool, error) {
	args, err := store.ValidateSessionControlArgs(command, args)
	if err != nil {
		return false, err
	}
	switch command {
	case store.SessionCommandPause, store.SessionCommandResume:
		paused := command == store.SessionCommandPause
		for _, st := range []*LayerState{&s.picture, &s.sound} {
			if st.Active() {
				st.Paused = paused
			}
		}
	case store.SessionCommandStop:
		s.Stop()
	case store.SessionCommandMute, store.SessionCommandUnmute:
		s.muted = command == store.SessionCommandMute
	case store.SessionCommandSkipMedia:
		return true, s.Skip(s.focus, args.Direction)
	case store.SessionCommandSeek:
		return true, s.Seek(s.focus, *args.PositionMs)
	case store.SessionCommandSetVolume:
		return true, s.SetVolume(s.focus, *args.Volume)
	default:
		return false, nil
	}
	return true, nil
}
