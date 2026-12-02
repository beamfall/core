package lyrics

import (
	"strings"
	"testing"
)

func transcriptTexts(doc Document) []string {
	out := make([]string, len(doc.Lines))
	for i, line := range doc.Lines {
		out[i] = line.Text
	}
	return out
}

func transcriptStarts(t *testing.T, doc Document) []int {
	t.Helper()
	out := make([]int, len(doc.Lines))
	for i, line := range doc.Lines {
		if line.StartMs == nil {
			t.Fatalf("line %d has no start", i)
		}
		out[i] = *line.StartMs
	}
	return out
}

func equalStrings(a, b []string) bool {
	return strings.Join(a, "\x00") == strings.Join(b, "\x00") && len(a) == len(b)
}

func TestParseTranscriptSRT(t *testing.T) {
	body := "\uFEFF1\r\n00:00:01,500 --> 00:00:03,000\r\nHello <i>there</i>\r\nfriend\r\n\r\n2\r\n00:01:02,000 --> 00:01:04,000\r\nSecond &amp; last\r\n"
	doc := ParseTranscript([]byte(body), "application/x-subrip")
	if !doc.Synced {
		t.Fatal("SRT should be synced")
	}
	if got, want := transcriptTexts(doc), []string{"Hello there friend", "Second & last"}; !equalStrings(got, want) {
		t.Fatalf("texts = %q, want %q", got, want)
	}
	if got := transcriptStarts(t, doc); got[0] != 1500 || got[1] != 62000 {
		t.Fatalf("starts = %v", got)
	}
}

func TestParseTranscriptVTTSniffedWithVoices(t *testing.T) {
	body := "WEBVTT\n\nNOTE a comment\n\ncue-1\n00:05.250 --> 00:07.000 align:start\n<v Ana>Welcome back.\n\n01:00:00.000 --> 01:00:02.000\n<v.loud Ben>Thanks</v>\n"
	doc := ParseTranscript([]byte(body), "")
	if got, want := transcriptTexts(doc), []string{"Ana: Welcome back.", "Ben: Thanks"}; !equalStrings(got, want) {
		t.Fatalf("texts = %q, want %q", got, want)
	}
	if got := transcriptStarts(t, doc); got[0] != 5250 || got[1] != 3600000 {
		t.Fatalf("starts = %v", got)
	}
}

func TestParseTranscriptJSONMergesSegments(t *testing.T) {
	body := `{"version":"1.0.0","segments":[
		{"speaker":"Ana","startTime":0.5,"endTime":0.9,"body":"Hi"},
		{"speaker":"Ana","startTime":0.9,"endTime":1.2,"body":"everyone."},
		{"speaker":"Ana","startTime":1.3,"endTime":2,"body":"Today"},
		{"speaker":"Ben","startTime":2.25,"endTime":3,"body":"Hello"},
		{"startTime":"bad","body":"skipped"},
		{"speaker":"Ben","startTime":3,"body":"   "}
	]}`
	doc := ParseTranscript([]byte(body), "application/json")
	if got, want := transcriptTexts(doc), []string{"Ana: Hi everyone.", "Today", "Ben: Hello"}; !equalStrings(got, want) {
		t.Fatalf("texts = %q, want %q", got, want)
	}
	if got := transcriptStarts(t, doc); got[0] != 500 || got[1] != 1300 || got[2] != 2250 {
		t.Fatalf("starts = %v", got)
	}
	if got := PlainText(doc); got != "Ana: Hi everyone.\nToday\nBen: Hello" {
		t.Fatalf("plain = %q", got)
	}
}

func TestParseTranscriptHTMLAndPlain(t *testing.T) {
	doc := ParseTranscript([]byte("<p>First &quot;line&quot;</p><p>Second<br/>Third</p>"), "text/html")
	if doc.Synced {
		t.Fatal("HTML should be plain")
	}
	if got, want := transcriptTexts(doc), []string{`First "line"`, "Second", "Third"}; !equalStrings(got, want) {
		t.Fatalf("texts = %q, want %q", got, want)
	}
	plain := ParseTranscript([]byte("\n one \n\n two\n"), "text/plain")
	if got, want := transcriptTexts(plain), []string{"one", "two"}; !equalStrings(got, want) {
		t.Fatalf("texts = %q, want %q", got, want)
	}
}

func TestParseTranscriptRejectsGarbage(t *testing.T) {
	if doc := ParseTranscript([]byte("{not json"), "application/json"); !doc.Empty() {
		t.Fatalf("broken JSON = %+v", doc)
	}
	if doc := ParseTranscript(nil, "text/vtt"); !doc.Empty() {
		t.Fatalf("empty VTT = %+v", doc)
	}
}

func TestParseTranscriptCapsLines(t *testing.T) {
	var b strings.Builder
	for i := 0; i < MaxTranscriptLines+5; i++ {
		b.WriteString("line\n")
	}
	if got := len(ParseTranscript([]byte(b.String()), "text/plain").Lines); got != MaxTranscriptLines {
		t.Fatalf("lines = %d, want %d", got, MaxTranscriptLines)
	}
}

// TestClockMsRefusesOverflow pins that a cue timestamp whose hours field would
// overflow the millisecond product is dropped instead of becoming a negative
// start.
func TestClockMsRefusesOverflow(t *testing.T) {
	if ms, ok := clockMs("1:02:03.5"); !ok || ms != 3723500 {
		t.Fatalf("clockMs(1:02:03.5) = %d, %v", ms, ok)
	}
	for _, stamp := range []string{"9999999999999:00:00.000", "9223372036854775807:00:00"} {
		if ms, ok := clockMs(stamp); ok {
			t.Fatalf("clockMs(%q) = %d, want refused", stamp, ms)
		}
	}
	doc := parseCues("1\n9999999999999:00:00,000 --> 9999999999999:00:01,000\nhi\n")
	if len(doc.Lines) != 0 {
		t.Fatalf("overflowing cue kept: %+v", doc.Lines)
	}
}
