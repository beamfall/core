package subtitleingest

import "testing"

// WebVTT allows a tab, not only a space, between a cue's end timestamp and its
// cue settings; the shift must still move both timestamps.
func TestShiftWebVTTTabBeforeCueSettings(t *testing.T) {
	in := "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\talign:start\nHello\n"
	want := "WEBVTT\n\n00:00:02.000 --> 00:00:03.000\talign:start\nHello\n"
	if got := ShiftWebVTT(in, 1000); got != want {
		t.Fatalf("ShiftWebVTT = %q, want %q", got, want)
	}
}
