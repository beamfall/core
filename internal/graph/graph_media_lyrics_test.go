package graph

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type mediaLyricsResponse struct {
	Data struct {
		MediaLyrics MediaLyricsInfo `json:"mediaLyrics"`
	} `json:"data"`
	Errors []graphError `json:"errors"`
}

func queryMediaLyrics(t *testing.T, handler *Handler, mediaID string) mediaLyricsResponse {
	t.Helper()
	body := graphPost(t, handler, authorizeViewer,
		`{"query":"query($mediaID:String!){ mediaLyrics(mediaID:$mediaID){ synced source lines { startMs text } } }","variables":{"mediaID":"`+mediaID+`"}}`)
	var resp mediaLyricsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	return resp
}

func importLyricsMedia(t *testing.T, st *store.Store, path string, class store.MediaClass) store.Media {
	t.Helper()
	media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               path,
		Title:              filepath.Base(path),
		Class:              class,
		Container:          strings.TrimPrefix(filepath.Ext(path), "."),
		Codec:              "flac",
		ContentFingerprint: "fp-" + filepath.Base(path),
	})
	if err != nil {
		t.Fatal(err)
	}
	return media
}

// CORE-1638: mediaLyrics prefers a synced .lrc sidecar, falls back to the
// plugin's lyrics field, and answers no lines for non-audio items.
func TestMediaLyricsResolvesLocalSources(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	handler := newTestHandlerWithStore(st)
	dir := t.TempDir()

	synced := importLyricsMedia(t, st, filepath.Join(dir, "song.flac"), store.MediaClassAudio)
	if err := os.WriteFile(filepath.Join(dir, "song.lrc"), []byte("[00:01.00]One\n[00:03.50]Two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp := queryMediaLyrics(t, handler, string(synced.ID))
	got := resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || !got.Synced || got.Source != "sidecar-lrc" || len(got.Lines) != 2 ||
		got.Lines[1].StartMs == nil || *got.Lines[1].StartMs != 3500 || got.Lines[1].Text != "Two" {
		t.Fatalf("synced sidecar = %+v %v", got, resp.Errors)
	}

	plain := importLyricsMedia(t, st, filepath.Join(dir, "plain.flac"), store.MediaClassAudio)
	if err := st.UpsertMediaFields(ctx, plain.ID, []store.MediaField{{Name: "lyrics", Type: store.EntityFieldText, Text: "Verse\nline"}}); err != nil {
		t.Fatal(err)
	}
	resp = queryMediaLyrics(t, handler, string(plain.ID))
	got = resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || got.Synced || got.Source != "metadata" || len(got.Lines) != 2 || got.Lines[0].StartMs != nil {
		t.Fatalf("field lyrics = %+v %v", got, resp.Errors)
	}

	none := importLyricsMedia(t, st, filepath.Join(dir, "none.flac"), store.MediaClassAudio)
	resp = queryMediaLyrics(t, handler, string(none.ID))
	if got := resp.Data.MediaLyrics; len(resp.Errors) != 0 || got.Source != "" || got.Lines == nil || len(got.Lines) != 0 {
		t.Fatalf("no lyrics = %+v %v", got, resp.Errors)
	}

	video := importLyricsMedia(t, st, filepath.Join(dir, "clip.mkv"), store.MediaClassVideo)
	if err := os.WriteFile(filepath.Join(dir, "clip.lrc"), []byte("[00:01.00]ignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = queryMediaLyrics(t, handler, string(video.ID))
	if got := resp.Data.MediaLyrics; len(resp.Errors) != 0 || got.Source != "" || len(got.Lines) != 0 {
		t.Fatalf("video = %+v %v", got, resp.Errors)
	}
}

func TestMediaLyricsUnknownMedia(t *testing.T) {
	st := storetest.Open(t)
	resp := queryMediaLyrics(t, newTestHandlerWithStore(st), "media-missing")
	if len(resp.Errors) != 1 || resp.Errors[0].Message != "unknown media" || len(resp.Data.MediaLyrics.Lines) != 0 {
		t.Fatalf("unknown media = %+v", resp)
	}
}

// CORE-2965: a stored transcript document answers mediaLyrics for any class
// with source "document", and markers shows only the best chapter source.
func TestMediaLyricsServesStoredTranscriptAndPreferredChapters(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	handler := newTestHandlerWithStore(st)
	media := importLyricsMedia(t, st, filepath.Join(t.TempDir(), "talk.mkv"), store.MediaClassVideo)

	if err := st.PutMediaDocument(ctx, store.MediaDocument{
		MediaID: media.ID, Kind: store.MediaDocumentTranscript, SourceURL: "https://cdn.example/t.vtt",
		MediaType: "text/vtt", Body: []byte("WEBVTT\n\n00:01.500 --> 00:03.000\n<v Ana>Hello there\n"),
	}); err != nil {
		t.Fatal(err)
	}
	resp := queryMediaLyrics(t, handler, string(media.ID))
	got := resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || got.Source != "document" || !got.Synced || len(got.Lines) != 1 ||
		got.Lines[0].Text != "Ana: Hello there" || got.Lines[0].StartMs == nil || *got.Lines[0].StartMs != 1500 {
		t.Fatalf("mediaLyrics = %+v, errors %v", got, resp.Errors)
	}

	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	for method, title := range map[string]string{store.ChapterNotesMarkerMethod: "From notes", store.ChapterDocumentMarkerMethod: "From document"} {
		if err := st.ReplaceDetectedMarkers(ctx, media.ID, method, []store.Marker{{Title: title, StartSeconds: 10}}, filter, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	body := graphPost(t, handler, authorizeViewer,
		`{"query":"query($mediaID:String!){ markers(mediaID:$mediaID){ title } }","variables":{"mediaID":"`+string(media.ID)+`"}}`)
	if s := string(body); !strings.Contains(s, "From document") || strings.Contains(s, "From notes") {
		t.Fatalf("markers = %s", s)
	}
}

type graphStubLyricsProvider struct {
	text string
	ms   int
}

func (p graphStubLyricsProvider) ResolveLyrics(_ context.Context, primaryPath, _ string) (lyrics.Document, string, bool) {
	if !strings.HasSuffix(primaryPath, "karaoke.mp3") {
		return lyrics.Document{}, "", false
	}
	ms := p.ms
	return lyrics.Document{
		Synced: true,
		Lines:  []lyrics.Line{{StartMs: &ms, Text: p.text}},
	}, "ultrastar", true
}

func TestMediaLyricsUsesRegisteredLyricsProviders(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	handler.SetLyricsProviders(graphStubLyricsProvider{text: "Timed line", ms: 2400})
	dir := t.TempDir()

	audio := importLyricsMedia(t, st, filepath.Join(dir, "karaoke.mp3"), store.MediaClassAudio)
	resp := queryMediaLyrics(t, handler, string(audio.ID))
	got := resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || !got.Synced || got.Source != "ultrastar" || len(got.Lines) != 1 ||
		got.Lines[0].StartMs == nil || *got.Lines[0].StartMs != 2400 || got.Lines[0].Text != "Timed line" {
		t.Fatalf("custom provider mediaLyrics = %+v, errors=%v", got, resp.Errors)
	}

	// Stored transcript documents still take precedence over lyrics providers.
	if err := st.PutMediaDocument(context.Background(), store.MediaDocument{
		MediaID: audio.ID, Kind: store.MediaDocumentTranscript, SourceURL: "https://cdn.example/t.vtt",
		MediaType: "text/vtt", Body: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nTranscript wins\n"),
	}); err != nil {
		t.Fatal(err)
	}
	resp = queryMediaLyrics(t, handler, string(audio.ID))
	if resp.Data.MediaLyrics.Source != "document" || resp.Data.MediaLyrics.Lines[0].Text != "Transcript wins" {
		t.Fatalf("stored transcript priority lost: %+v", resp.Data.MediaLyrics)
	}

	// Non-audio items still answer empty without invoking audio lyrics providers.
	video := importLyricsMedia(t, st, filepath.Join(dir, "karaoke.mp3.mkv"), store.MediaClassVideo)
	resp = queryMediaLyrics(t, handler, string(video.ID))
	if len(resp.Errors) != 0 || resp.Data.MediaLyrics.Source != "" || len(resp.Data.MediaLyrics.Lines) != 0 {
		t.Fatalf("video mediaLyrics = %+v, errors=%v", resp.Data.MediaLyrics, resp.Errors)
	}
}

type stubOnlineLyricsFetcher struct {
	calls   int
	queries []lyrics.LookupQuery
	rawBody string
	mime    string
	doc     lyrics.Document
	ok      bool
}

func (f *stubOnlineLyricsFetcher) Lookup(_ context.Context, q lyrics.LookupQuery) (string, string, lyrics.Document, bool) {
	f.calls++
	f.queries = append(f.queries, q)
	return f.rawBody, f.mime, f.doc, f.ok
}

func TestMediaLyricsOnlineLookupCachesInSQLite(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	handler := newTestHandlerWithStore(st)
	dir := t.TempDir()

	audio, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:           "library-local",
		Path:                filepath.Join(dir, "say-something.flac"),
		Title:               "Say Something",
		Class:               store.MediaClassAudio,
		Container:           "flac",
		Codec:               "flac",
		DurationSecondsHint: 229,
		ContentFingerprint:  "fp-say-something",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMediaFields(ctx, audio.ID, []store.MediaField{
		{Name: "artist", Type: store.EntityFieldText, Text: "A Great Big World"},
		{Name: "album", Type: store.EntityFieldText, Text: "Is There Anybody Out There?"},
	}); err != nil {
		t.Fatal(err)
	}

	rawLRC := "[00:12.50]Say something\n[00:18.00]I'm giving up on you\n"
	fetcher := &stubOnlineLyricsFetcher{
		rawBody: rawLRC,
		mime:    "text/lrc",
		doc:     lyrics.ParseLRC(rawLRC),
		ok:      true,
	}
	handler.SetLyricsFetcher(fetcher)

	// First query calls online fetcher and populates SQLite.
	resp := queryMediaLyrics(t, handler, string(audio.ID))
	got := resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || !got.Synced || got.Source != "lrclib" || len(got.Lines) != 2 ||
		got.Lines[0].StartMs == nil || *got.Lines[0].StartMs != 12500 || got.Lines[0].Text != "Say something" {
		t.Fatalf("first online mediaLyrics = %+v, errors=%v", got, resp.Errors)
	}
	if fetcher.calls != 1 {
		t.Fatalf("fetcher calls = %d, want 1", fetcher.calls)
	}
	if q := fetcher.queries[0]; q.TrackName != "Say Something" || q.ArtistName != "A Great Big World" ||
		q.AlbumName != "Is There Anybody Out There?" || q.DurationSeconds != 229 {
		t.Fatalf("lookup query = %+v", q)
	}

	cached, ok, err := st.MediaDocumentFor(ctx, audio.ID, store.MediaDocumentLyrics, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil || !ok || cached.SourceURL != "lrclib" || cached.MediaType != "text/lrc" || string(cached.Body) != rawLRC {
		t.Fatalf("cached doc = %+v, ok=%v, err=%v", cached, ok, err)
	}

	// Second query must read from SQLite without invoking the online fetcher again.
	resp = queryMediaLyrics(t, handler, string(audio.ID))
	got = resp.Data.MediaLyrics
	if len(resp.Errors) != 0 || !got.Synced || got.Source != "lrclib" || len(got.Lines) != 2 {
		t.Fatalf("cached mediaLyrics = %+v, errors=%v", got, resp.Errors)
	}
	if fetcher.calls != 1 {
		t.Fatalf("fetcher calls after cache hit = %d, want 1", fetcher.calls)
	}
}

func TestMediaLyricsOnlineLookupSkipsRestrictedLibraries(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	handler := newTestHandlerWithStore(st)
	if err := st.UpdateLibraryRestricted(ctx, "library-local", true); err != nil {
		t.Fatal(err)
	}

	audio := importLyricsMedia(t, st, filepath.Join(t.TempDir(), "private.flac"), store.MediaClassAudio)
	fetcher := &stubOnlineLyricsFetcher{
		rawBody: "[00:01.00]Secret",
		mime:    "text/lrc",
		doc:     lyrics.ParseLRC("[00:01.00]Secret"),
		ok:      true,
	}
	handler.SetLyricsFetcher(fetcher)

	body := graphPost(t, handler, authorizeRevealed,
		`{"query":"query($mediaID:String!){ mediaLyrics(mediaID:$mediaID){ synced source lines { startMs text } } }","variables":{"mediaID":"`+string(audio.ID)+`"}}`)
	var resp mediaLyricsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	if len(resp.Errors) != 0 || resp.Data.MediaLyrics.Source != "" || len(resp.Data.MediaLyrics.Lines) != 0 {
		t.Fatalf("restricted mediaLyrics = %+v, errors=%v", resp.Data.MediaLyrics, resp.Errors)
	}
	if fetcher.calls != 0 {
		t.Fatalf("fetcher calls on restricted library = %d, want 0", fetcher.calls)
	}
}
