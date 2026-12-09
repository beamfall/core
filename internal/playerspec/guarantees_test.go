package playerspec

import (
	"slices"
	"testing"
)

// TestGuaranteesUnhideADeclaredAccessibilityTab covers §6.2: a declared
// subtitles tab with a condition the item does not meet must still show when
// the item has subtitles.
func TestGuaranteesUnhideADeclaredAccessibilityTab(t *testing.T) {
	spec := ResolvedPlayerSpec{}
	spec.Sheet.Tabs = []SheetTab{{Tab: TabSubtitles, When: WhenHasLyrics}}
	guarantees(&spec, Facts{HasSubtitles: true})
	want := []SheetTab{{Tab: TabSubtitles, When: WhenAlways}, {Tab: TabAudio, When: WhenAlways}}
	if !slices.Equal(spec.Sheet.Tabs, want) {
		t.Fatalf("tabs = %+v, want %+v", spec.Sheet.Tabs, want)
	}
}
