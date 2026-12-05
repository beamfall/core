package mediahttp

import (
	"strings"
	"testing"
)

// TestSRTToWebVTTTimestamps pins that every SubRip timing line becomes a valid
// WebVTT cue timing: WebVTT requires hours of at least two digits, two-digit
// minutes and seconds and exactly three fractional digits, so a naive comma to
// dot swap of "0:00:01,5" yields a cue the browser silently drops.
func TestSRTToWebVTTTimestamps(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"canonical", "1\n00:00:01,000 --> 00:00:02,500\nhi\n", "00:00:01.000 --> 00:00:02.500"},
		{"one digit hour", "1\n0:00:01,000 --> 1:02:03,004\nhi\n", "00:00:01.000 --> 01:02:03.004"},
		{"short milliseconds", "1\n00:00:01,5 --> 00:00:02,25\nhi\n", "00:00:01.500 --> 00:00:02.250"},
		{"long milliseconds", "1\n00:00:01,5000 --> 00:00:02,1234\nhi\n", "00:00:01.500 --> 00:00:02.123"},
		{"dot separator", "1\n00:00:01.5 --> 00:00:02.000\nhi\n", "00:00:01.500 --> 00:00:02.000"},
		{"short minutes and seconds", "1\n0:1:2,000 --> 0:1:3,000\nhi\n", "00:01:02.000 --> 00:01:03.000"},
		{"coordinates kept", "1\n00:00:01,000 --> 00:00:02,000  X1:10 X2:20\nhi\n", "00:00:01.000 --> 00:00:02.000  X1:10 X2:20"},
		{"crlf", "1\r\n00:00:01,000 --> 00:00:02,000\r\nhi\r\n", "00:00:01.000 --> 00:00:02.000\r\n"},
		{"bare cr", "1\r00:00:01,000 --> 00:00:02,000\rhi\r", "00:00:01.000 --> 00:00:02.000\r"},
		{"three digit hours", "1\n100:00:01,000 --> 100:00:02,000\nhi\n", "100:00:01.000 --> 100:00:02.000"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := srtToWebVTT(c.in)
			if !strings.HasPrefix(got, "WEBVTT\n\n") || !strings.Contains(got, c.want) {
				t.Fatalf("srtToWebVTT(%q) = %q, want it to contain %q", c.in, got, c.want)
			}
		})
	}
}

// TestSRTToWebVTTLeavesCueTextAlone pins that commas in cue text are not
// rewritten, even when the text itself contains an arrow.
func TestSRTToWebVTTLeavesCueTextAlone(t *testing.T) {
	in := "1\n00:00:01,000 --> 00:00:02,000\nWell, a --> b, c\n00:00:10,500 --> 00:00:11,250\n" +
		"\n2\n00:00:03,000 --> 00:00:04,000\nNext caption\n"
	got := srtToWebVTT(in)
	if !strings.Contains(got, "Well, a --> b, c\n") {
		t.Fatalf("cue text altered: %q", got)
	}
	if !strings.Contains(got, "00:00:01.000 --> 00:00:02.000\n") {
		t.Fatalf("timing not converted: %q", got)
	}
	if !strings.Contains(got, "00:00:10,500 --> 00:00:11,250\n") {
		t.Fatalf("timestamp-shaped cue text altered: %q", got)
	}
	if !strings.Contains(got, "00:00:03.000 --> 00:00:04.000\n") {
		t.Fatalf("second cue timing not converted: %q", got)
	}
}
