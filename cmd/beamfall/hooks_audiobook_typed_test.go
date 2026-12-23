package main

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestAudiobookSidecarFieldTypes(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       store.MediaField
	}{
		{"abridged", "false", store.MediaField{Name: "abridged", Type: store.EntityFieldFlag}},
		{"abridged", "true", store.MediaField{Name: "abridged", Type: store.EntityFieldFlag, Flag: true}},
		{"release-date", "2024-02-29", store.MediaField{Name: "release-date", Type: store.EntityFieldDate, Date: time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)}},
		{"publisher", "Press", store.MediaField{Name: "publisher", Type: store.EntityFieldText, Text: "Press"}},
		{"release-date", "2023-02-29", store.MediaField{}},
		{"abridged", "unknown", store.MediaField{}},
	} {
		got, ok := audiobookSidecarField(tc.name, tc.text)
		if ok != (tc.want.Name != "") || got != tc.want {
			t.Errorf("%s=%q: got %+v, %t; want %+v", tc.name, tc.text, got, ok, tc.want)
		}
	}
}
