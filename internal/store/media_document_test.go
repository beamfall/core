package store

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublishMediaDocumentRollsBackDerivedData(t *testing.T) {
	for _, kind := range []string{MediaDocumentChapters, MediaDocumentTranscript} {
		t.Run(kind, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			const mediaID MediaID = "media-alpha"
			publish := func(value string) error {
				doc := MediaDocument{MediaID: mediaID, Kind: kind, SourceURL: "https://example.test/" + value, Body: []byte(value), FetchedAt: time.Now()}
				if kind == MediaDocumentChapters {
					return st.PublishMediaDocument(ctx, doc, []Marker{{Title: value}}, nil)
				}
				return st.PublishMediaDocument(ctx, doc, nil, []MediaField{{Name: "transcript", Type: EntityFieldText, Text: value}})
			}
			assertPublished := func(want string) {
				t.Helper()
				doc, ok, err := st.MediaDocumentFor(ctx, mediaID, kind, filter)
				if err != nil || !ok || string(doc.Body) != want {
					t.Fatalf("document = %+v, found %t, error %v, want %q", doc, ok, err, want)
				}
				sources, err := st.MediaDocumentSources(ctx, mediaID)
				if err != nil || sources[kind] != "https://example.test/"+want {
					t.Fatalf("sources = %v, error %v, want %q", sources, err, want)
				}
				var derived string
				if kind == MediaDocumentChapters {
					err = st.catalogR.QueryRowContext(ctx, `SELECT title FROM marker WHERE media_id = ? AND method = ?`, mediaID, ChapterDocumentMarkerMethod).Scan(&derived)
				} else {
					err = st.catalogR.QueryRowContext(ctx, `SELECT value FROM media_field_text WHERE media_id = ? AND field = 'transcript'`, mediaID).Scan(&derived)
				}
				if err != nil || derived != want {
					t.Fatalf("derived value = %q, error %v, want %q", derived, err, want)
				}
			}
			if err := publish("old"); err != nil {
				t.Fatal(err)
			}
			assertPublished("old")
			derivedTrigger := `CREATE TRIGGER fail_publication BEFORE INSERT ON marker WHEN NEW.method = 'chapter-document'
				BEGIN SELECT RAISE(ABORT, 'injected publication failure'); END`
			if kind == MediaDocumentTranscript {
				derivedTrigger = `CREATE TRIGGER fail_publication BEFORE INSERT ON media_field_text WHEN NEW.field = 'transcript'
					BEGIN SELECT RAISE(ABORT, 'injected publication failure'); END`
			}
			for _, trigger := range []string{
				derivedTrigger,
				`CREATE TRIGGER fail_publication BEFORE UPDATE ON media_document
				 BEGIN SELECT RAISE(ABORT, 'injected publication failure'); END`,
			} {
				if _, err := st.catalogW.ExecContext(ctx, trigger); err != nil {
					t.Fatal(err)
				}
				if err := publish("new"); err == nil || !strings.Contains(err.Error(), "injected publication failure") {
					t.Fatalf("expected injected publication failure, got %v", err)
				}
				assertPublished("old")
				if _, err := st.catalogW.ExecContext(ctx, `DROP TRIGGER fail_publication`); err != nil {
					t.Fatal(err)
				}
			}
			if err := publish("new"); err != nil {
				t.Fatal(err)
			}
			assertPublished("new")
		})
	}
}

func TestPublishMediaDocumentPreservesTrashedChapter(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	doc := MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: "https://example.test/chapters", FetchedAt: time.Now()}
	chapters := []Marker{{Title: "Opening chapter"}}
	if err := st.PublishMediaDocument(ctx, doc, chapters, nil); err != nil {
		t.Fatal(err)
	}
	markers, err := st.MarkersForMedia(ctx, doc.MediaID, filter)
	if err != nil || len(markers) != 1 {
		t.Fatalf("initial chapters = %+v, %v", markers, err)
	}
	id := markers[0].ID
	if _, err := st.DeleteMarker(ctx, id, filter); err != nil {
		t.Fatal(err)
	}
	if err := st.PublishMediaDocument(ctx, doc, chapters, nil); err != nil {
		t.Fatal(err)
	}
	trashed, err := st.TrashedMarkersForMedia(ctx, doc.MediaID, filter)
	if err != nil || len(trashed) != 1 || trashed[0].ID != id {
		t.Fatalf("trashed markers = %+v, %v", trashed, err)
	}
}

func TestPublishMediaDocumentMatchesTrashedChapterAcrossReorder(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	doc := MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: "https://example.test/chapters", FetchedAt: time.Now()}
	deleted := Marker{Title: "Deleted chapter", StartSeconds: 20}
	if err := st.PublishMediaDocument(ctx, doc, []Marker{deleted}, nil); err != nil {
		t.Fatal(err)
	}
	markers, err := st.MarkersForMedia(ctx, doc.MediaID, filter)
	if err != nil || len(markers) != 1 || markers[0].Title != deleted.Title {
		t.Fatalf("initial chapters = %+v, %v", markers, err)
	}
	// Use the ID a legacy publication wrote, even when testing the new writer.
	id := deterministicDetectedMarkerID(doc.MediaID, ChapterDocumentMarkerMethod, 0)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE marker SET id = ? WHERE id = ?`, id, markers[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMarker(ctx, id, filter); err != nil {
		t.Fatal(err)
	}
	inserted := Marker{Title: "Inserted chapter", StartSeconds: 10}
	if err := st.PublishMediaDocument(ctx, doc, []Marker{inserted, deleted}, nil); err != nil {
		t.Fatal(err)
	}
	markers, err = st.MarkersForMedia(ctx, doc.MediaID, filter)
	if err != nil || len(markers) != 1 || markers[0].Title != inserted.Title {
		t.Fatalf("live chapters after insert = %+v, %v", markers, err)
	}
	if restored, err := st.RestoreMarker(ctx, id, filter, time.Now()); err != nil || restored.Title != deleted.Title {
		t.Fatalf("original chapter tombstone is not restorable: %+v, %v", restored, err)
	}
}

func TestPublishMediaDocumentPreservesRenamedLegacyChapterAcrossReorder(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	now := time.Now().UTC()
	doc := MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentChapters, SourceURL: "https://example.test/chapters", FetchedAt: now}
	chapters := []Marker{{Title: "Opening", StartSeconds: 30}, {Title: "Closing", StartSeconds: 90}}
	if err := st.PublishMediaDocument(ctx, doc, chapters, nil); err != nil {
		t.Fatal(err)
	}
	stable, err := prepareDetectedMarker(doc.MediaID, ChapterDocumentMarkerMethod, 0, chapters[0])
	if err != nil {
		t.Fatal(err)
	}
	legacyID := deterministicDetectedMarkerID(doc.MediaID, ChapterDocumentMarkerMethod, 0)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE marker SET id = ? WHERE id = ?`, legacyID, stable.ID); err != nil {
		t.Fatal(err)
	}
	edited, err := st.UpdateMarker(ctx, Marker{ID: legacyID, Title: "My opening", StartSeconds: 40}, filter, now.Add(time.Minute))
	if err != nil || edited.Provenance != ProvenanceManual || edited.ID != legacyID {
		t.Fatalf("legacy chapter edit = %+v, %v", edited, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, st.dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	inserted := Marker{Title: "New chapter", StartSeconds: 10}
	doc.FetchedAt = now.Add(2 * time.Minute)
	if err := reopened.PublishMediaDocument(ctx, doc, append([]Marker{inserted}, chapters...), nil); err != nil {
		t.Fatal(err)
	}
	markers, err := reopened.MarkersForMedia(ctx, doc.MediaID, filter)
	if err != nil || len(markers) != 3 || markers[0].Title != inserted.Title || markers[0].Provenance != ProvenanceDetected ||
		markers[1].ID != legacyID || markers[1].Title != edited.Title || markers[1].StartSeconds != edited.StartSeconds ||
		markers[1].Provenance != ProvenanceManual || markers[2].Title != chapters[1].Title || markers[2].Provenance != ProvenanceDetected {
		t.Fatalf("chapters after replay = %+v, %v", markers, err)
	}
}

func seedLegacyChapterOverride(t *testing.T, dataDir string, mediaID MediaID, body string, fetchedAtMS int64) MarkerID {
	t.Helper()
	ctx := t.Context()
	dbDir := filepath.Join(dataDir, "db")
	if err := os.Mkdir(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "catalog.db")
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	before := migrationsBefore(t, catalogMigrations, "migrate/catalog", "0153")
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", before, "migrate/catalog", filepath.Join(dataDir, "backups")); err != nil {
		t.Fatal(err)
	}
	legacyID := deterministicDetectedMarkerID(mediaID, ChapterDocumentMarkerMethod, 0)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO library(id, title) VALUES ('library-local', 'Local');
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec)
			VALUES (:media, 'library-local', 'Old', 60, 'm4a', 'aac');
		INSERT INTO media_document(media_id, kind, source_url, body, fetched_at_ms, published)
			VALUES (:media, 'chapters', 'https://example.test/old.json', :body, :fetched, 1);
		INSERT INTO marker(id, media_id, title, start_seconds, provenance, method, confidence, created_at_ms, updated_at_ms)
			VALUES (:marker, :media, 'Opening', 30, 'detected', 'chapter-document', 1, 1000, 1000);
		UPDATE marker SET title = 'My opening', start_seconds = 40, provenance = 'manual',
			method = '', confidence = 0, updated_at_ms = 2000 WHERE id = :marker;
	`, sql.Named("media", mediaID), sql.Named("body", []byte(body)), sql.Named("fetched", fetchedAtMS), sql.Named("marker", legacyID)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return legacyID
}

func TestPublishMediaDocumentRecoversChapterRenamedBeforeMarkerSourceMigration(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	const mediaID MediaID = "media-old"
	const oldBody = `{"chapters":[{"startTime":30,"title":"Opening"}]}`
	legacyID := seedLegacyChapterOverride(t, dataDir, mediaID, oldBody, 1000)
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sourceID := func() sql.NullString {
		t.Helper()
		var source sql.NullString
		if err := st.catalogR.QueryRowContext(ctx, `SELECT source_marker_id FROM marker WHERE id = ?`, legacyID).Scan(&source); err != nil {
			t.Fatal(err)
		}
		return source
	}
	if source := sourceID(); source.Valid {
		t.Fatalf("source identity immediately after migration = %q, want NULL", source.String)
	}
	opening := Marker{Title: "Opening", StartSeconds: 30}
	inserted := Marker{Title: "Earlier chapter", StartSeconds: 10}
	doc := MediaDocument{MediaID: mediaID, Kind: MediaDocumentChapters, SourceURL: "https://example.test/refresh.json",
		Body: []byte(`{"chapters":[{"startTime":10,"title":"Earlier chapter"},{"startTime":30,"title":"Opening"}]}`), FetchedAt: time.Unix(3, 0)}
	if err := st.PublishMediaDocument(ctx, doc, []Marker{inserted, opening}, nil); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	markers, err := st.MarkersForMedia(ctx, mediaID, filter)
	if err != nil || len(markers) != 2 || markers[0].Title != inserted.Title || markers[0].Provenance != ProvenanceDetected ||
		markers[1].ID != legacyID || markers[1].Title != "My opening" || markers[1].StartSeconds != 40 || markers[1].Provenance != ProvenanceManual {
		t.Fatalf("chapters after insertion = %+v, %v", markers, err)
	}
	stable, err := prepareDetectedMarker(mediaID, ChapterDocumentMarkerMethod, 1, opening)
	if err != nil {
		t.Fatal(err)
	}
	if source := sourceID(); !source.Valid || source.String != string(stable.ID) {
		t.Fatalf("backfilled identity = %+v, want %q", source, stable.ID)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	st = reopened
	// The earlier chapter was at ordinal zero in the last stored document.
	// Removing it on the next refresh must leave only the renamed chapter.
	doc.Body = []byte(oldBody)
	doc.FetchedAt = time.Unix(4, 0)
	if err := st.PublishMediaDocument(ctx, doc, []Marker{opening}, nil); err != nil {
		t.Fatal(err)
	}
	markers, err = st.MarkersForMedia(ctx, mediaID, filter)
	if err != nil || len(markers) != 1 || markers[0].ID != legacyID || markers[0].Title != "My opening" {
		t.Fatalf("chapters after removal = %+v, %v", markers, err)
	}
	if source := sourceID(); !source.Valid || source.String != string(stable.ID) {
		t.Fatalf("source identity after another refresh = %+v, want %q", source, stable.ID)
	}
}

func TestPublishMediaDocumentLeavesRemovedLegacyChapterUnboundAcrossRefreshes(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	const mediaID MediaID = "media-old"
	// The feed removed Opening before 0153, leaving its manual override behind.
	legacyID := seedLegacyChapterOverride(t, dataDir, mediaID, `{"chapters":[]}`, 2500)
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	doc := MediaDocument{MediaID: mediaID, Kind: MediaDocumentChapters, SourceURL: "https://example.test/refresh.json",
		Body: []byte(`{"chapters":[{"startTime":10,"title":"Prologue"}]}`)}
	prologue := Marker{Title: "Prologue", StartSeconds: 10}
	for _, refresh := range []int64{3, 4} {
		st, err := Open(ctx, dataDir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		doc.FetchedAt = time.Unix(refresh, 0)
		if err := st.PublishMediaDocument(ctx, doc, []Marker{prologue}, nil); err != nil {
			t.Fatal(err)
		}
		markers, err := st.MarkersForMedia(ctx, mediaID, filter)
		if err != nil || len(markers) != 2 || markers[0].Title != prologue.Title || markers[0].Provenance != ProvenanceDetected ||
			markers[1].ID != legacyID || markers[1].Title != "My opening" || markers[1].StartSeconds != 40 || markers[1].Provenance != ProvenanceManual {
			t.Fatalf("chapters after refresh at %v = %+v, %v", doc.FetchedAt, markers, err)
		}
		var source sql.NullString
		if err := st.catalogR.QueryRowContext(ctx, `SELECT source_marker_id FROM marker WHERE id = ?`, legacyID).Scan(&source); err != nil {
			t.Fatal(err)
		}
		if source.Valid {
			t.Fatalf("source identity after refresh at %v = %q, want NULL", doc.FetchedAt, source.String)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnpublishedMediaDocumentIsReadableAndCanBeRetried(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	const mediaID MediaID = "media-alpha"
	const source = "https://example.test/transcript"
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_document(media_id, kind, source_url, media_type, body, fetched_at_ms)
		VALUES (?, ?, ?, 'text/plain', ?, 1000)`, mediaID, MediaDocumentTranscript, source, []byte("text")); err != nil {
		t.Fatal(err)
	}
	doc, ok, err := st.MediaDocumentFor(ctx, mediaID, MediaDocumentTranscript, filter)
	if err != nil || !ok || string(doc.Body) != "text" {
		t.Fatalf("legacy document = %+v, found %t, error %v", doc, ok, err)
	}
	if sources, err := st.MediaDocumentSources(ctx, mediaID); err != nil || len(sources) != 0 {
		t.Fatalf("legacy row was counted as published: %v, %v", sources, err)
	}
	field := MediaField{Name: "transcript", Type: EntityFieldText, Text: string(doc.Body)}
	if err := st.PublishMediaDocument(ctx, doc, nil, []MediaField{field}); err != nil {
		t.Fatal(err)
	}
	if sources, err := st.MediaDocumentSources(ctx, mediaID); err != nil || sources[MediaDocumentTranscript] != source {
		t.Fatalf("repaired source = %v, %v", sources, err)
	}
	var text string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT value FROM media_field_text WHERE media_id = ? AND field = ?`, mediaID, field.Name).Scan(&text); err != nil || text != field.Text {
		t.Fatalf("repaired field = %q, %v", text, err)
	}
}

func TestRepairSubscriptionDocumentsKeepsNewerPublication(t *testing.T) {
	st, sub, now := catalogueFixture(t)
	ctx := t.Context()
	entries, err := st.UpsertSubscriptionCatalog(ctx, sub.ID, catalogueEntries(1), now)
	if err != nil || len(entries) != 1 {
		t.Fatalf("seed catalogue: %v, %v", entries, err)
	}
	mediaID := entries[0].MediaID
	const legacyURL = "https://example.test/legacy"
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_document(media_id, kind, source_url, body, fetched_at_ms)
		VALUES (?, ?, ?, ?, ?)`, mediaID, MediaDocumentChapters, legacyURL, []byte("legacy"), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	newDoc := MediaDocument{MediaID: mediaID, Kind: MediaDocumentChapters, SourceURL: "https://example.test/new", Body: []byte("new"), FetchedAt: now.Add(time.Minute)}
	if err := st.RepairSubscriptionDocuments(ctx, sub.ID, func(legacy MediaDocument) ([]Marker, []MediaField) {
		if legacy.SourceURL != legacyURL || string(legacy.Body) != "legacy" {
			t.Fatalf("wrong repair input: %+v", legacy)
		}
		// Another poll publishes while this pass is deriving data from the old body.
		if err := st.PublishMediaDocument(ctx, newDoc, []Marker{{Title: "New chapter"}}, nil); err != nil {
			t.Fatal(err)
		}
		return []Marker{{Title: "Legacy chapter"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	doc, found, err := st.MediaDocumentFor(ctx, mediaID, newDoc.Kind, filter)
	if err != nil || !found || doc.SourceURL != newDoc.SourceURL || string(doc.Body) != "new" {
		t.Fatalf("current document = %+v, found %t, error %v", doc, found, err)
	}
	markers, err := st.MarkersForMedia(ctx, mediaID, filter)
	if err != nil || len(markers) != 1 || markers[0].Title != "New chapter" {
		t.Fatalf("current chapters = %+v, %v", markers, err)
	}
}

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
	if err := st.PutMediaDocument(ctx, MediaDocument{MediaID: "media-alpha", Kind: MediaDocumentLyrics, SourceURL: "lrclib", MediaType: "text/lrc", Body: []byte("[00:01.00]Hello"), FetchedAt: now}); err != nil {
		t.Fatalf("PutMediaDocument lyrics: %v", err)
	}
	lyricsDoc, ok, err := st.MediaDocumentFor(ctx, "media-alpha", MediaDocumentLyrics, revealed)
	if err != nil || !ok || lyricsDoc.SourceURL != "lrclib" || lyricsDoc.MediaType != "text/lrc" || string(lyricsDoc.Body) != "[00:01.00]Hello" {
		t.Fatalf("lyrics read = %+v, %v, %v", lyricsDoc, ok, err)
	}
	sources, err := st.MediaDocumentSources(ctx, "media-alpha")
	if err != nil || len(sources) != 3 || sources[MediaDocumentChapters] != "https://cdn.example/c.json" || sources[MediaDocumentLyrics] != "lrclib" {
		t.Fatalf("sources = %v, %v", sources, err)
	}
	for _, bad := range []MediaDocument{
		{Kind: MediaDocumentChapters, SourceURL: "u"},
		{MediaID: "media-alpha", Kind: "subtitles", SourceURL: "u"},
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
