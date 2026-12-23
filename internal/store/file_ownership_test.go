package store

import (
	"reflect"
	"testing"
)

func TestBuildTagRestoreMapLimitsToWrittenKeys(t *testing.T) {
	prior := map[string][]string{
		"cnID": {"123456"}, "TYER": {"2001"}, "TIT2": {"Old"},
		"----:com.apple.iTunes:ASIN": {"B0"},
	}
	got := buildTagRestoreMap(prior, []string{"TIT2", "TDRC", "TXXX:ASIN", "TALB"})
	want := map[string][]string{
		"TIT2": {"Old"}, "TYER": {"2001"}, "TDRC": {},
		"----:com.apple.iTunes:ASIN": {"B0"}, "TALB": {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restore = %v, want %v", got, want)
	}
}

func TestLongerStemOwnsItsSidecars(t *testing.T) {
	rules := buildMergedCompanionRules(nil, nil)
	longer := []string{"movie.part.ii.mp4"}
	if !ownedByLongerStem("Movie.Part.II.srt", longer, rules) {
		t.Error("a sidecar of the longer title was claimed")
	}
	if ownedByLongerStem("Movie.en.srt", longer, rules) {
		t.Error("the shorter title lost its own sidecar")
	}
}
