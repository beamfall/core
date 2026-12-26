package chapters

import "testing"

func titles(chapters []Chapter) []string {
	out := make([]string, len(chapters))
	for i, chapter := range chapters {
		out[i] = chapter.Title
	}
	return out
}

func TestParseDocument(t *testing.T) {
	body := []byte(`{"version":"1.2.0","chapters":[
		{"startTime":120.5,"endTime":300,"title":"  Interview  "},
		{"startTime":0,"title":"Intro"},
		{"startTime":"60","title":"Hidden","toc":false},
		{"startTime":90,"title":""},
		{"startTime":-1,"title":"Negative"},
		{"startTime":0,"title":"Duplicate start"},
		{"startTime":400,"endTime":399,"title":"Bad end"}
	]}`)
	got := ParseDocument(body)
	if want := []string{"Intro", "Interview", "Bad end"}; len(got) != len(want) || titles(got)[0] != want[0] || titles(got)[1] != want[1] || titles(got)[2] != want[2] {
		t.Fatalf("titles = %q, want %q", titles(got), want)
	}
	if got[1].StartSeconds != 120.5 || got[1].EndSeconds == nil || *got[1].EndSeconds != 300 {
		t.Fatalf("interview = %+v", got[1])
	}
	if got[2].EndSeconds != nil {
		t.Fatalf("an end before the start should drop: %+v", got[2])
	}
	if ParseDocument([]byte("not json")) != nil {
		t.Fatal("garbage should give no chapters")
	}
}

func TestParseNotes(t *testing.T) {
	notes := `<p>Thanks for listening!</p><p>00:00 Intro<br/>(05:30) - The interview &amp; more<br>1:02:03 | Wrap up</p><p>Recorded at 10:00 in the studio.</p>`
	got := ParseNotes(notes)
	if len(got) != 3 {
		t.Fatalf("chapters = %+v", got)
	}
	if got[1].Title != "The interview & more" || got[1].StartSeconds != 330 || got[2].StartSeconds != 3723 {
		t.Fatalf("chapters = %+v", got)
	}
}

func TestParseNotesNeedsAscendingPair(t *testing.T) {
	if got := ParseNotes("12:00 We start at noon"); got != nil {
		t.Fatalf("single stamp = %+v", got)
	}
	if got := ParseNotes("10:00 Later\n05:00 Earlier"); got != nil {
		t.Fatalf("descending stamps = %+v", got)
	}
	if got := ParseNotes("00:00 Intro\n00:75 Bad seconds\n01:00 Next"); len(got) != 2 {
		t.Fatalf("invalid stamp should be skipped: %+v", got)
	}
}

// Notes that count minutes past the hour go on past 99 of them.
func TestParseNotesKeepsMinutesPastNinetyNine(t *testing.T) {
	got := ParseNotes("00:00 Intro\n62:30 Interview\n99:59 Break\n104:05 Questions\n(121:40) - Close")
	want := []Chapter{
		{Title: "Intro"}, {Title: "Interview", StartSeconds: 3750}, {Title: "Break", StartSeconds: 5999},
		{Title: "Questions", StartSeconds: 6245}, {Title: "Close", StartSeconds: 7300},
	}
	if len(got) != len(want) {
		t.Fatalf("chapters = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("chapter %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
