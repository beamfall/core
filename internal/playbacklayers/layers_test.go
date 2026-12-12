package playbacklayers

import (
	"errors"
	"testing"

	"github.com/beamfall/core/internal/store"
)

func entries(ids ...string) []Entry {
	out := make([]Entry, len(ids))
	for i, id := range ids {
		out[i] = Entry{ID: "e-" + id, MediaID: store.MediaID(id)}
	}
	return out
}

func current(t *testing.T, s *Session, l Layer) string {
	t.Helper()
	st, err := s.Layer(l)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active() {
		return ""
	}
	return string(st.Entries[st.Current].MediaID)
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// soundThenPicture is the owner's case: a run of clips over a running queue.
func soundThenPicture(t *testing.T) *Session {
	t.Helper()
	s := New()
	mustOK(t, s.Start(Sound, entries("a1", "a2", "a3"), 0))
	mustOK(t, s.Start(Picture, entries("v1", "v2"), 0))
	return s
}

func TestStartingPictureKeepsSoundAudibleAndPictureMuted(t *testing.T) {
	s := soundThenPicture(t)
	if got := current(t, s, Sound); got != "a1" {
		t.Fatalf("sound current = %q, want a1", got)
	}
	if !s.Audible(Sound) || s.Audible(Picture) {
		t.Fatalf("audible sound=%v picture=%v, want sound only", s.Audible(Sound), s.Audible(Picture))
	}
	if s.Focused() != Picture || s.PictureContent() != ContentMedia {
		t.Fatalf("focus=%s content=%s", s.Focused(), s.PictureContent())
	}
}

func TestPictureAloneIsAudible(t *testing.T) {
	s := New()
	mustOK(t, s.Start(Picture, entries("v1"), 0))
	if !s.Audible(Picture) {
		t.Fatal("a lone picture layer must be heard")
	}
}

func TestStartingSoundOverAudiblePictureTakesTheAudio(t *testing.T) {
	s := New()
	mustOK(t, s.Start(Picture, entries("v1", "v2"), 0))
	mustOK(t, s.Start(Sound, entries("a1"), 0))
	if !s.Audible(Sound) || s.Audible(Picture) {
		t.Fatalf("audible sound=%v picture=%v, want sound only", s.Audible(Sound), s.Audible(Picture))
	}
	if got := current(t, s, Picture); got != "v1" {
		t.Fatalf("picture current = %q, want v1 kept", got)
	}
}

func TestNextAndPreviousAreIndependentPerLayer(t *testing.T) {
	s := soundThenPicture(t)
	mustOK(t, s.Skip(s.Focused(), store.SessionDirectionNext))
	if current(t, s, Picture) != "v2" || current(t, s, Sound) != "a1" {
		t.Fatalf("focused next moved picture=%s sound=%s", current(t, s, Picture), current(t, s, Sound))
	}
	mustOK(t, s.Skip(Sound, store.SessionDirectionNext))
	mustOK(t, s.Skip(Sound, store.SessionDirectionNext))
	if current(t, s, Sound) != "a3" || current(t, s, Picture) != "v2" {
		t.Fatalf("sound next moved picture=%s sound=%s", current(t, s, Picture), current(t, s, Sound))
	}
	mustOK(t, s.Skip(Picture, store.SessionDirectionPrevious))
	if current(t, s, Picture) != "v1" || current(t, s, Sound) != "a3" {
		t.Fatalf("picture previous moved picture=%s sound=%s", current(t, s, Picture), current(t, s, Sound))
	}
}

func TestPreviousOnFirstEntryRestartsIt(t *testing.T) {
	s := New()
	mustOK(t, s.Start(Sound, entries("a1", "a2"), 0))
	mustOK(t, s.Seek(Sound, 5000))
	mustOK(t, s.Skip(Sound, store.SessionDirectionPrevious))
	st, _ := s.Layer(Sound)
	if current(t, s, Sound) != "a1" || st.PositionMS != 0 {
		t.Fatalf("previous on first: current=%s position=%d", current(t, s, Sound), st.PositionMS)
	}
	mustOK(t, s.SetRepeat(Sound, store.QueueRepeatAll))
	mustOK(t, s.Skip(Sound, store.SessionDirectionPrevious))
	if current(t, s, Sound) != "a2" {
		t.Fatalf("previous under repeat all = %s, want a2", current(t, s, Sound))
	}
}

func TestPictureQueueEndingFallsBackToVisualAndKeepsSound(t *testing.T) {
	s := soundThenPicture(t)
	mustOK(t, s.Seek(Sound, 42000))
	mustOK(t, s.Ended(Picture))
	mustOK(t, s.Ended(Picture))
	if current(t, s, Picture) != "" {
		t.Fatal("picture layer should be idle after its last entry")
	}
	st, _ := s.Layer(Sound)
	if current(t, s, Sound) != "a1" || st.PositionMS != 42000 || st.Paused {
		t.Fatalf("sound disturbed: current=%s position=%d paused=%v", current(t, s, Sound), st.PositionMS, st.Paused)
	}
	if s.PictureContent() != ContentVisual || s.Focused() != Sound || !s.Audible(Sound) {
		t.Fatalf("content=%s focus=%s audible=%v", s.PictureContent(), s.Focused(), s.Audible(Sound))
	}
}

func TestSoundQueueEndingKeepsPictureAndMakesItHeard(t *testing.T) {
	s := soundThenPicture(t)
	mustOK(t, s.Skip(Sound, store.SessionDirectionNext))
	mustOK(t, s.Skip(Sound, store.SessionDirectionNext))
	mustOK(t, s.Ended(Sound))
	if current(t, s, Sound) != "" || current(t, s, Picture) != "v1" {
		t.Fatalf("after sound end: sound=%q picture=%q", current(t, s, Sound), current(t, s, Picture))
	}
	if !s.Audible(Picture) || s.Focused() != Picture || s.PictureContent() != ContentMedia {
		t.Fatalf("audible=%v focus=%s content=%s", s.Audible(Picture), s.Focused(), s.PictureContent())
	}
}

func TestEndingAMutedLayerLeavesTheOthersMuteAlone(t *testing.T) {
	s := soundThenPicture(t)
	mustOK(t, s.SetMuted(Sound, true))
	mustOK(t, s.Ended(Picture))
	mustOK(t, s.Ended(Picture))
	if s.Audible(Sound) {
		t.Fatal("a layer the person muted must stay muted when a muted layer ends")
	}
}

func TestSwapAndMix(t *testing.T) {
	s := soundThenPicture(t)
	mustOK(t, s.SwapAudible())
	if !s.Audible(Picture) || s.Audible(Sound) {
		t.Fatalf("after swap sound=%v picture=%v", s.Audible(Sound), s.Audible(Picture))
	}
	mustOK(t, s.SwapAudible())
	if s.Audible(Picture) || !s.Audible(Sound) {
		t.Fatalf("after second swap sound=%v picture=%v", s.Audible(Sound), s.Audible(Picture))
	}
	mustOK(t, s.SetMuted(Picture, false))
	if !s.Audible(Picture) || !s.Audible(Sound) {
		t.Fatal("unmuting both mixes them")
	}
	mustOK(t, s.SwapAudible())
	if !s.Audible(Picture) || s.Audible(Sound) {
		t.Fatal("swap from a mix keeps the focused layer heard")
	}
	mustOK(t, s.SetVolume(Picture, 0))
	if s.Audible(Picture) {
		t.Fatal("volume 0 is not heard")
	}
}

func TestSwapNeedsBothLayers(t *testing.T) {
	s := New()
	mustOK(t, s.Start(Sound, entries("a1"), 0))
	if err := s.SwapAudible(); !errors.Is(err, ErrSwapNeedsBoth) {
		t.Fatalf("err = %v", err)
	}
}

func TestRepeatModesOnEnd(t *testing.T) {
	s := New()
	mustOK(t, s.Start(Picture, entries("v1", "v2"), 1))
	mustOK(t, s.SetRepeat(Picture, store.QueueRepeatOne))
	mustOK(t, s.Ended(Picture))
	if current(t, s, Picture) != "v2" {
		t.Fatalf("repeat one = %s", current(t, s, Picture))
	}
	mustOK(t, s.Skip(Picture, store.SessionDirectionNext))
	if current(t, s, Picture) != "" {
		t.Fatal("explicit next past the end under repeat one ends the layer")
	}
	mustOK(t, s.Start(Picture, entries("v1", "v2"), 1))
	mustOK(t, s.SetRepeat(Picture, store.QueueRepeatAll))
	mustOK(t, s.Ended(Picture))
	if current(t, s, Picture) != "v1" {
		t.Fatalf("repeat all = %s", current(t, s, Picture))
	}
	if err := s.SetRepeat(Picture, "sometimes"); !errors.Is(err, ErrRepeat) {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyControlMapsUnlayeredVerbs(t *testing.T) {
	s := soundThenPicture(t)
	pos := int64(9000)
	vol := 30
	for _, step := range []struct {
		command string
		args    store.SessionControlArgs
	}{
		{store.SessionCommandSkipMedia, store.SessionControlArgs{}},
		{store.SessionCommandSeek, store.SessionControlArgs{PositionMs: &pos}},
		{store.SessionCommandSetVolume, store.SessionControlArgs{Volume: &vol}},
		{store.SessionCommandPause, store.SessionControlArgs{}},
	} {
		handled, err := s.ApplyControl(step.command, step.args)
		if err != nil || !handled {
			t.Fatalf("%s: handled=%v err=%v", step.command, handled, err)
		}
	}
	picture, _ := s.Layer(Picture)
	sound, _ := s.Layer(Sound)
	if current(t, s, Picture) != "v2" || picture.PositionMS != pos || picture.Volume != vol {
		t.Fatalf("focused picture = %+v", picture)
	}
	if current(t, s, Sound) != "a1" || sound.PositionMS != 0 || sound.Volume != MaxVolume {
		t.Fatalf("sound moved: %+v", sound)
	}
	if !picture.Paused || !sound.Paused {
		t.Fatal("pause acts on the whole session")
	}

	mustOK(t, s.SetMuted(Picture, false))
	if _, err := s.ApplyControl(store.SessionCommandMute, store.SessionControlArgs{}); err != nil {
		t.Fatal(err)
	}
	if s.Audible(Picture) || s.Audible(Sound) {
		t.Fatal("mute silences the session")
	}
	if _, err := s.ApplyControl(store.SessionCommandUnmute, store.SessionControlArgs{}); err != nil {
		t.Fatal(err)
	}
	if !s.Audible(Picture) || !s.Audible(Sound) {
		t.Fatal("unmute restores the per-layer mix")
	}

	if handled, err := s.ApplyControl(store.SessionCommandSkipTrack, store.SessionControlArgs{}); handled || err != nil {
		t.Fatalf("skip-track: handled=%v err=%v", handled, err)
	}
	if _, err := s.ApplyControl(store.SessionCommandPause, store.SessionControlArgs{PositionMs: &pos}); err == nil {
		t.Fatal("misplaced argument must be refused")
	}
	if _, err := s.ApplyControl(store.SessionCommandStop, store.SessionControlArgs{}); err != nil {
		t.Fatal(err)
	}
	if s.PictureContent() != ContentNone {
		t.Fatal("stop idles both layers")
	}
}

func TestInvalidInputs(t *testing.T) {
	s := New()
	for name, err := range map[string]error{
		"unknown layer": s.Start("overlay", entries("x"), 0),
		"empty queue":   s.Start(Sound, nil, 0),
		"bad index":     s.Start(Sound, entries("x"), 1),
		"idle skip":     s.Skip(Picture, store.SessionDirectionNext),
		"idle focus":    s.Focus(Picture),
		"idle end":      s.Ended(Sound),
		"volume":        s.SetVolume(Sound, MaxVolume+1),
	} {
		if err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	mustOK(t, s.Start(Sound, entries("x"), 0))
	if err := s.Seek(Sound, -1); !errors.Is(err, ErrPosition) {
		t.Fatalf("negative seek err = %v", err)
	}
}

func TestLayerReturnsACopy(t *testing.T) {
	s := New()
	in := entries("a1")
	mustOK(t, s.Start(Sound, in, 0))
	in[0].MediaID = "changed"
	st, _ := s.Layer(Sound)
	st.Entries[0].MediaID = "changed"
	if current(t, s, Sound) != "a1" {
		t.Fatal("session state aliased a caller slice")
	}
}
