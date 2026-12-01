package main

import "testing"

// TestFirstPartyTimelineFieldsAreSortableDates pins what the web Timeline
// (CORE-2985) reads: the photos and music bundles each declare a Sortable,
// non-Sensitive date Media field, which libraryItems sorts with a date
// histogram (CORE-2984).
func TestFirstPartyTimelineFieldsAreSortableDates(t *testing.T) {
	want := map[string]string{"photos": "capture-date", "music": "release-date"}
	for _, bundle := range firstPartyBundles() {
		name, ok := want[string(bundle.ID)]
		if !ok {
			continue
		}
		delete(want, string(bundle.ID))
		found := false
		for _, field := range bundle.MediaFields {
			if field.Name == name {
				found = field.Type == "date" && field.Sortable && !field.Sensitive
			}
		}
		if !found {
			t.Errorf("%s does not declare %q a Sortable, non-Sensitive date field", bundle.ID, name)
		}
	}
	for id := range want {
		t.Errorf("no first-party bundle %q", id)
	}
}
