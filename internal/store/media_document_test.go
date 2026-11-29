package store

import (
	"context"
	"testing"
	"time"
)

func TestMediaDocumentPutAndRead(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}
	now := time.UnixMilli(1_700_000_000_000).UTC()

	if _, ok, err := st.MediaDocumentFor(ctx, "media-alpha", MediaDocumentTranscript, revealed); err != nil || ok {
		t.Fatalf("empty read = %v, %v", ok, err)
	}
	doc := MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentTranscript, SourceURL: "https://cdn.example/a.vtt", MediaType: "text/vtt", Body: []byte("WEBVTT"), FetchedAt: now}
	if err := st.PutMediaDocument(ctx, doc); err != nil {
		t.Fatalf("PutMediaDocument: %v", err)
	}
	doc.SourceURL, doc.Body, doc.FetchedAt = "https://cdn.example/b.vtt", []byte("WEBVTT\n\n"), now.Add(time.Hour)
	if err := st.PutMediaDocument(ctx, doc); err != nil {
		t.Fatalf("PutMediaDocument replace: %v", err)
	}
	got, ok, err := st.MediaDocumentFor(ctx, "media-alpha", MediaDocumentTranscript, revealed)
	if err != nil || !ok || got.SourceURL != "https://cdn.example/b.vtt" || string(got.Body) != "WEBVTT\n\n" || !got.FetchedAt.Equal(now.Add(time.Hour)) || got.MediaType != "text/vtt" {
		t.Fatalf("read = %+v, %v, %v", got, ok, err)
	}
	if err := st.PutMediaDocument(ctx, MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: "https://cdn.example/c.json", FetchedAt: now}); err != nil {
		t.Fatalf("PutMediaDocument empty body: %v", err)
	}
	sources, err := st.MediaDocumentSources(ctx, "media-alpha")
	if err != nil || len(sources) != 2 || sources[MediaDocumentChapters] != "https://cdn.example/c.json" {
		t.Fatalf("sources = %v, %v", sources, err)
	}
	for _, bad := range []MediaDocument{
		{Kind: MediaDocumentChapters, SourceURL: "u"},
		{MediaID: "media-alpha", Kind: "lyrics", SourceURL: "u"},
		{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: " "},
		{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: "u", Body: make([]byte, MaxMediaDocumentBytes+1)},
	} {
		if err := st.PutMediaDocument(ctx, bad); err == nil {
			t.Fatalf("PutMediaDocument(%q, %q) accepted", bad.Kind, bad.SourceURL)
		}
	}
	if _, _, err := st.MediaDocumentFor(ctx, "media-missing", MediaDocumentTranscript, revealed); err == nil {
		t.Fatal("missing media read should fail")
	}
}

func TestPreferredChapterMarkers(t *testing.T) {
	markers := []Marker{
		{Title: "Notes", Provenance: ProvenanceDetected, Method: ChapterNotesMarkerMethod},
		{Title: "File", Provenance: ProvenanceDetected, Method: ChapterImportMarkerMethod},
		{Title: "Bookmark", Provenance: ProvenanceManual},
		{Title: "Intro", Provenance: ProvenanceDetected, Method: "fingerprint"},
	}
	got := PreferredChapterMarkers(markers)
	if len(got) != 3 || got[0].Title != "File" || got[1].Title != "Bookmark" || got[2].Title != "Intro" {
		t.Fatalf("got %+v", got)
	}
	got = PreferredChapterMarkers(append(markers, Marker{Title: "Doc", Provenance: ProvenanceDetected, Method: ChapterDocumentMarkerMethod}))
	if len(got) != 3 || got[2].Title != "Doc" {
		t.Fatalf("got %+v", got)
	}
	if got := PreferredChapterMarkers(markers[2:]); len(got) != 2 {
		t.Fatalf("no chapters = %+v", got)
	}
}
