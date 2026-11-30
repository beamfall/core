package livesource

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var base = time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }

func keys(sources []Source) []string {
	out := make([]string, len(sources))
	for i, src := range sources {
		out[i] = src.Key
	}
	return out
}

func TestNormalizeLineupOrdersNaturally(t *testing.T) {
	got, err := NormalizeLineup([]Source{
		{Key: "c", Number: "10", Title: "Ten"},
		{Key: "e", Number: "", Title: "Unnumbered"},
		{Key: "b", Number: " 2.1 ", Title: "Two point one"},
		{Key: "a", Number: "2", Title: "Two"},
		{Key: "d", Number: "002", Title: "Also two"},
		{Key: "f", Number: "9a", Title: "Nine a"},
		{Key: "g", Number: "99999999999999999999999", Title: "Huge"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"d", "a", "b", "f", "c", "g", "e"}
	if !slices.Equal(keys(got), want) {
		t.Fatalf("order = %v, want %v", keys(got), want)
	}
	if got[2].Number != "2.1" {
		t.Fatalf("number not trimmed: %q", got[2].Number)
	}
}

func TestNormalizeLineupRefusals(t *testing.T) {
	tests := []struct {
		name    string
		sources []Source
		key     string
	}{
		{"empty key", []Source{{Key: ""}}, ""},
		{"space in key", []Source{{Key: "a b"}}, "a b"},
		{"control char", []Source{{Key: "a\x00"}}, "a\x00"},
		{"long key", []Source{{Key: strings.Repeat("k", MaxKeyBytes+1)}}, strings.Repeat("k", MaxKeyBytes+1)},
		{"duplicate", []Source{{Key: "x"}, {Key: "y"}, {Key: "x"}}, "x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeLineup(tc.sources)
			var le *LineupError
			if !errors.As(err, &le) || le.Key != tc.key {
				t.Fatalf("err = %v, want LineupError for key %q", err, tc.key)
			}
		})
	}
	big := make([]Source, MaxSources+1)
	if _, err := NormalizeLineup(big); err == nil {
		t.Fatal("oversized lineup accepted")
	}
}

func TestNormalizeLineupLocatorBound(t *testing.T) {
	if _, err := NormalizeLineup([]Source{{Key: "k", Locator: strings.Repeat("l", MaxLocatorBytes)}}); err != nil {
		t.Fatalf("locator at the bound refused: %v", err)
	}
	secret := "secret-" + strings.Repeat("l", MaxLocatorBytes)
	_, err := NormalizeLineup([]Source{{Key: "ok"}, {Key: "k", Locator: secret}})
	var le *LineupError
	if !errors.As(err, &le) || le.Key != "k" {
		t.Fatalf("err = %v, want LineupError for key \"k\"", err)
	}
	if strings.Contains(err.Error(), "secret-") {
		t.Fatal("lineup error echoes the locator")
	}
}

func TestNormalizeLineupCleansFields(t *testing.T) {
	got, err := NormalizeLineup([]Source{{Key: "k", Title: "  News \xff ", MaxTunes: -3, ArtworkRef: " art:1 "}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Title != "News �" || got[0].MaxTunes != 0 || got[0].ArtworkRef != "art:1" {
		t.Fatalf("cleaned = %+v", got[0])
	}
}

func TestWindowValidate(t *testing.T) {
	for _, w := range []Window{
		{From: base, To: base},
		{From: base, To: base.Add(-time.Hour)},
		{From: base, To: base.Add(MaxWindow + time.Second)},
	} {
		if !errors.Is(w.Validate(), ErrInvalidWindow) {
			t.Fatalf("window %v accepted", w)
		}
	}
	if err := (Window{From: base, To: base.Add(MaxWindow)}).Validate(); err != nil {
		t.Fatal(err)
	}
	// ADR-0244 D3: 6 hours back plus 14 days ahead.
	if MaxWindow != 14*24*time.Hour+6*time.Hour {
		t.Fatalf("MaxWindow = %v, want 342h", MaxWindow)
	}
	if !errors.Is((Window{From: base, To: base.Add(MaxWindow + time.Nanosecond)}).Validate(), ErrInvalidWindow) {
		t.Fatal("window one nanosecond over MaxWindow accepted")
	}
}

func TestNormalizeSchedule(t *testing.T) {
	known := map[string]struct{}{"a": {}, "b": {}}
	w := Window{From: at(0), To: at(240)}
	got, stats, err := NormalizeSchedule([]Slot{
		{SourceKey: "a", Start: at(30), End: at(90), Title: "second"},
		{SourceKey: "a", Start: at(-30), End: at(60), Title: " first "},
		{SourceKey: "a", Start: at(30), End: at(45), Title: "same start"},
		{SourceKey: "a", Start: at(200), End: at(300), Title: "crosses end"},
		{SourceKey: "a", Start: at(100), End: at(100), Title: "no duration"},
		{SourceKey: "a", Start: at(-90), End: at(-10), Title: "before window"},
		{SourceKey: "a", Start: at(240), End: at(260), Title: "at window end"},
		{SourceKey: "z", Start: at(10), End: at(20), Title: "unknown source"},
		{SourceKey: "b", Start: at(0), End: at(60), Title: "b1", Tags: []string{" x ", "x", "", "y"}},
	}, known, w)
	if err != nil {
		t.Fatal(err)
	}
	type span struct {
		key, title string
		start, end time.Time
	}
	var spans []span
	for _, s := range got {
		spans = append(spans, span{s.SourceKey, s.Title, s.Start, s.End})
	}
	want := []span{
		{"a", "first", at(0), at(30)},
		{"a", "second", at(30), at(90)},
		{"a", "crosses end", at(200), at(240)},
		{"b", "b1", at(0), at(60)},
	}
	if !slices.Equal(spans, want) {
		t.Fatalf("slots =\n%v\nwant\n%v", spans, want)
	}
	if !slices.Equal(got[3].Tags, []string{"x", "y"}) {
		t.Fatalf("tags = %q", got[3].Tags)
	}
	wantStats := ScheduleStats{Dropped: 5, Clipped: 2, Truncated: 1}
	if stats != wantStats {
		t.Fatalf("stats = %+v, want %+v", stats, wantStats)
	}
}

func TestNormalizeScheduleRejectsBadWindow(t *testing.T) {
	if _, _, err := NormalizeSchedule(nil, nil, Window{From: base, To: base}); !errors.Is(err, ErrInvalidWindow) {
		t.Fatalf("err = %v", err)
	}
}

func TestNormalizeScheduleCapsPerSource(t *testing.T) {
	known := map[string]struct{}{"a": {}, "b": {}}
	var slots []Slot
	for i := range MaxSlotsPerSource + 5 {
		slots = append(slots, Slot{SourceKey: "a", Start: at(i), End: at(i + 1)})
	}
	slots = append(slots, Slot{SourceKey: "b", Start: at(0), End: at(1)})
	got, stats, err := NormalizeSchedule(slots, known, Window{From: at(0), To: at(MaxSlotsPerSource + 10)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxSlotsPerSource+1 || stats.Dropped != 5 || got[len(got)-1].SourceKey != "b" {
		t.Fatalf("len = %d, stats = %+v", len(got), stats)
	}
}

func TestNowNext(t *testing.T) {
	slots := []Slot{
		{SourceKey: "a", Start: at(0), End: at(30), Title: "one"},
		{SourceKey: "a", Start: at(60), End: at(90), Title: "two"},
		{SourceKey: "b", Start: at(0), End: at(120), Title: "other"},
	}
	tests := []struct {
		name          string
		at            time.Time
		now, next     string
		nowOK, nextOK bool
	}{
		{"airing", at(10), "one", "two", true, true},
		{"at start", at(0), "one", "two", true, true},
		{"at end is a gap", at(30), "", "two", false, true},
		{"gap", at(45), "", "two", false, true},
		{"last airing", at(70), "two", "", true, false},
		{"after guide", at(200), "", "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now, nowOK, next, nextOK := NowNext(slots, "a", tc.at)
			if nowOK != tc.nowOK || nextOK != tc.nextOK || now.Title != tc.now || next.Title != tc.next {
				t.Fatalf("got (%q,%v,%q,%v)", now.Title, nowOK, next.Title, nextOK)
			}
		})
	}
}

func TestCleanTextCutsOnRuneBoundary(t *testing.T) {
	s := strings.Repeat("é", maxTextBytes) // 2 bytes each
	got := cleanText(s)
	if len(got) > maxTextBytes || !strings.HasPrefix(s, got) || len(got)%2 != 0 {
		t.Fatalf("cut to %d bytes", len(got))
	}
}
