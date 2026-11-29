package plugin

import (
	"reflect"
	"testing"
)

func TestScraperExtensionsOfKeepsOnlyKnownDocumentKinds(t *testing.T) {
	spec := ScraperSpec{DocumentMap: map[string]DocumentMapping{
		DocumentKindChapters:   {Element: "x:chapters", TextField: "ignored"},
		DocumentKindTranscript: {Element: "x:transcript", TextField: "body"},
		"artwork":              {Element: "x:image"},
	}}
	got := ScraperExtensionsOf(spec).Documents
	want := map[string]DocumentMapping{
		DocumentKindChapters:   {Element: "x:chapters"},
		DocumentKindTranscript: {Element: "x:transcript", TextField: "body"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Documents = %+v, want %+v", got, want)
	}
	if got := ScraperExtensionsOf(ScraperSpec{DocumentMap: map[string]DocumentMapping{DocumentKindChapters: {}}}).Documents; got != nil {
		t.Fatalf("a mapping without an element must be dropped, got %+v", got)
	}
}
