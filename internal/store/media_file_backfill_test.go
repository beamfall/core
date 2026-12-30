package store

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// backfillPaths lists the Library's available paths that lack what pick names.
func backfillPaths(t *testing.T, st *Store, libraryID LibraryID, extractClass MediaClass, pick func(MediaFileBackfill) bool) map[string]struct{} {
	t.Helper()
	ctx := context.Background()
	st.mu.RLock()
	plane, err := st.catalogPlaneForLibraryLocked(ctx, libraryID)
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := plane.reader.QueryContext(ctx, "SELECT path FROM media_file WHERE missing_at_ms IS NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	out := map[string]struct{}{}
	for _, path := range paths {
		lacks, err := st.MediaFileBackfill(ctx, libraryID, path, extractClass)
		if err != nil {
			t.Fatal(err)
		}
		if pick(lacks) {
			out[path] = struct{}{}
		}
	}
	return out
}

func lacksLocalExtraction(lacks MediaFileBackfill) bool { return lacks.LocalExtraction }

func lacksSettledParserFields(lacks MediaFileBackfill) bool { return lacks.LegacyParserFields }

// streamType is the stream table's type column, which the planes name apart.
var streamType = map[string]string{"catalog": "stream_type", "encrypted": "type"}

// TestMediaFileBackfillReportsEachGap covers one file on the plaintext and the
// encrypted plane: each gap is reported while open and only then.
func TestMediaFileBackfillReportsEachGap(t *testing.T) {
	const libraryID LibraryID = "library-local"
	planes := map[string]func(*testing.T) (*Store, catalogPlane){
		"catalog": func(t *testing.T) (*Store, catalogPlane) {
			st := openSeeded(t)
			return st, catalogPlane{writer: st.catalogW, reader: st.catalogR}
		},
		"encrypted": openWithEncryptedLibrary,
	}
	for name, open := range planes {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, plane := open(t)
			other, err := st.CreateLibrary(ctx, "Other", false, "", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			const path = "/lib/gap.mkv"
			media, _, err := st.ImportMediaFile(ctx, encryptedImport(libraryID, "sha256:gap", path))
			if err != nil {
				t.Fatal(err)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := plane.writer.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			check := func(step string, library LibraryID, class MediaClass, want MediaFileBackfill) {
				t.Helper()
				got, err := st.MediaFileBackfill(ctx, library, path, class)
				if err != nil || got != want {
					t.Fatalf("%s: backfill = %+v (%v), want %+v", step, got, err, want)
				}
			}
			exec("DELETE FROM media_field_provenance WHERE media_id = ?", media.ID)
			exec("UPDATE media SET media_class = 'video', duration_seconds = 0 WHERE id = ?", media.ID)
			check("no duration", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, Duration: true, LocalExtraction: true})
			exec("UPDATE media_file SET part_ordinal = 2 WHERE path = ?", path)
			check("later part", libraryID, MediaClassVideo, MediaFileBackfill{LocalExtraction: true})
			exec("UPDATE media_file SET part_ordinal = 0 WHERE path = ?", path)
			exec("UPDATE media SET duration_seconds = 60 WHERE id = ?", media.ID)
			check("video", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, LocalExtraction: true})
			check("other class", libraryID, MediaClassImage, MediaFileBackfill{FillsDuration: true})
			check("other Library", other.ID, MediaClassVideo, MediaFileBackfill{})
			exec("INSERT INTO media_field_provenance(media_id, field, source, parser_owned) VALUES (?, 'index', 'scan', ?)", media.ID, parserOwnedLegacyScan)
			exec("INSERT INTO media_field_provenance(media_id, field, source, parser_owned) VALUES (?, 'local-extract:sha256:gap', 'scan', 0)", media.ID)
			check("extracted, legacy field", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, LegacyParserFields: true})
			exec("DELETE FROM media_field_provenance WHERE media_id = ? AND field = 'index'", media.ID)
			sibling := encryptedImport(libraryID, "sha256:gap-sibling", "/lib/sibling.mkv")
			if _, _, err := st.ImportMediaFile(ctx, sibling); err != nil {
				t.Fatal(err)
			}
			exec("UPDATE media_file SET media_id = ?, part_ordinal = 3 WHERE path = ?", media.ID, sibling.Path)
			exec("INSERT INTO media_file_stream(content_fingerprint, stream_index, " + streamType[name] + ", codec) VALUES ('sha256:gap-sibling', 0, 'video', 'h264')")
			check("only a later part has streams", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true})
			exec("UPDATE media_file SET missing_at_ms = 1 WHERE path = ?", sibling.Path)
			check("the later part is missing", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, Streams: true})
			exec("UPDATE media_file SET missing_at_ms = NULL, version_label = '4K' WHERE path = ?", sibling.Path)
			check("only a part of the other Version has streams", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, Streams: true})
			exec("UPDATE media_file SET part_ordinal = 0 WHERE path = ?", sibling.Path)
			check("only the other Version has streams", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true, Streams: true})
			exec("UPDATE media_file SET part_pinned = 1 WHERE path = ?", path)
			check("pinned Part", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true})
			exec("UPDATE media_file SET part_pinned = 0 WHERE path = ?", path)
			exec("INSERT INTO media_file_stream(content_fingerprint, stream_index, " + streamType[name] + ", codec) VALUES ('sha256:gap', 0, 'video', 'h264')")
			check("both have streams", libraryID, MediaClassVideo, MediaFileBackfill{FillsDuration: true})
			exec("UPDATE media SET media_class = 'image', duration_seconds = 0 WHERE id = ?", media.ID)
			exec("UPDATE media_file SET phash = '' WHERE path = ?", path)
			check("unhashed image", libraryID, "", MediaFileBackfill{PHash: true})
			exec("UPDATE media_file SET missing_at_ms = 1 WHERE path = ?", path)
			check("missing file", libraryID, "", MediaFileBackfill{})
		})
	}
}

// TestMediaFileBackfillCostIgnoresPartCount: a scan asks this of every part, so
// a question that reads the Media's other parts makes a long audiobook quadratic.
func TestMediaFileBackfillCostIgnoresPartCount(t *testing.T) {
	ctx := t.Context()
	const libraryID LibraryID = "library-local"
	const few, many = 4, 400
	st, encrypted := openWithEncryptedLibrary(t)
	for name, plane := range map[string]catalogPlane{"catalog": {writer: st.catalogW, reader: st.catalogR}, "encrypted": encrypted} {
		t.Run(name, func(t *testing.T) {
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := plane.writer.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			conn, err := plane.reader.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			// pages counts the database pages this connection has asked for.
			pages := func() int {
				t.Helper()
				total := 0
				if err := conn.Raw(func(raw any) error {
					status := raw.(*monitoredConn).Conn.(sqlite.DBStatus)
					for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
						n, _, err := status.Status(op, false)
						if err != nil {
							return err
						}
						total += n
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return total
			}
			// SQLite skips the lookup when no file at all has streams.
			exec("INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES ('media-other', ?, 'Other', 60, 'mkv', 'h264')", libraryID)
			exec("INSERT INTO media_file(id, media_id, path, content_fingerprint) VALUES ('other', 'media-other', '/lib/other', 'sha256:other')")
			exec("INSERT INTO media_file_stream(content_fingerprint, stream_index, " + streamType[name] + ", codec) VALUES ('sha256:other', 0, 'video', 'h264')")
			// No part has streams, so a search for one reads them all.
			ask := func(path string) int {
				t.Helper()
				before := pages()
				var fillsDuration, duration, streams, phash, extraction, legacy bool
				var class MediaClass
				if err := conn.QueryRowContext(ctx, mediaFileBackfillSQL, mediaFileBackfillArgs(libraryID, path)...).
					Scan(&fillsDuration, &duration, &streams, &phash, &extraction, &legacy, &class); err != nil {
					t.Fatal(err)
				}
				return pages() - before
			}
			ask("/lib/other") // loads the schema
			// Long paths leave few files to a page, so reading every part shows.
			folder := "/lib/" + strings.Repeat("long folder name ", 60)
			worst := map[int]int{}
			for _, parts := range []int{few, many} {
				id := "media-parts-" + strconv.Itoa(parts)
				exec("INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, ?, ?, 60, 'mp3', 'mp3', 'audio')", id, libraryID, id)
				for part := range parts {
					file := id + "-" + strconv.Itoa(part)
					exec("INSERT INTO media_file(id, media_id, path, content_fingerprint, part_ordinal) VALUES (?, ?, ?, ?, ?)", file, id, folder+file, "sha256:"+file, part)
				}
				for part := range parts {
					worst[parts] = max(worst[parts], ask(folder+id+"-"+strconv.Itoa(part)))
				}
			}
			t.Logf("most pages read for one part: %v", worst)
			// A deeper index adds a page to each of the query's few seeks.
			if worst[few] == 0 || worst[many] > 2*worst[few] {
				t.Errorf("one of %d parts reads %d pages and one of %d reads %d, want no growth with the part count", few, worst[few], many, worst[many])
			}
		})
	}
}

// TestMediaLacksFieldMatchesLibraryListing holds the per-Media question to the
// Library-wide one it stands in for during a scan.
func TestMediaLacksFieldMatchesLibraryListing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	const libraryID LibraryID = "library-local"
	const marker = "hydrated"
	ids := map[string]MediaID{}
	for _, name := range []string{"owed", "marked", "trashed", "missing", "image"} {
		media, _, err := st.ImportMediaFile(ctx, encryptedImport(libraryID, "sha256:"+name, "/lib/"+name+".mkv"))
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = media.ID
	}
	if err := st.InsertMediaFieldsIfAbsent(ctx, ids["marked"], []MediaField{{Name: marker, Type: EntityFieldFlag, Flag: true}}); err != nil {
		t.Fatal(err)
	}
	for query, id := range map[string]MediaID{
		"UPDATE media SET trashed_at_ms = 1 WHERE id = ?":            ids["trashed"],
		"UPDATE media_file SET missing_at_ms = 1 WHERE media_id = ?": ids["missing"],
		"UPDATE media SET media_class = 'image' WHERE id = ?":        ids["image"],
	} {
		if _, err := st.catalogW.ExecContext(ctx, query, id); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := st.MediaLackingFieldInLibrary(ctx, libraryID, MediaClassVideo, marker)
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range ids {
		lacks, err := st.MediaLacksField(ctx, libraryID, id, []MediaClass{MediaClassVideo}, marker)
		if err != nil {
			t.Fatal(err)
		}
		if _, want := listed[id]; lacks != want || lacks != (name == "owed") {
			t.Errorf("%s Media lacks the marker = %v, listed = %v", name, lacks, want)
		}
	}
}

// TestKeepMediaFilesPresentUnderMatchesPathComponents: a path keeps itself and
// what lies beneath it, never a sibling that shares its leading characters.
func TestKeepMediaFilesPresentUnderMatchesPathComponents(t *testing.T) {
	const libraryID LibraryID = "library-local"
	planes := map[string]func(*testing.T) (*Store, catalogPlane){
		"catalog": func(t *testing.T) (*Store, catalogPlane) {
			st := openSeeded(t)
			return st, catalogPlane{writer: st.catalogW, reader: st.catalogR}
		},
		"encrypted": openWithEncryptedLibrary,
	}
	paths := []string{"/m/a", "/m/a/x.mkv", "/m/a/b/y.mkv", "/m/a-b/x.mkv", "/m/a0.mkv", "/m/A/x.mkv"}
	for name, open := range planes {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, plane := open(t)
			for i, path := range paths {
				file := encryptedImport(libraryID, "sha256:keep-"+strconv.Itoa(i), path)
				file.Title = "Title " + strconv.Itoa(i)
				if _, _, err := st.ImportMediaFile(ctx, file); err != nil {
					t.Fatal(err)
				}
			}
			for i, tc := range []struct {
				under string
				want  []string
			}{
				{"/", paths},
				{"/m/a", paths[:3]},
				{"/m/a/b", paths[2:3]},
				{"/m/a0.mkv", paths[4:5]},
				{"/elsewhere", nil},
			} {
				seenAt := time.UnixMilli(int64(4_000_000_000_000 + i))
				if err := st.KeepMediaFilesPresentUnder(ctx, libraryID, tc.under, seenAt); err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, path := range paths {
					var seen int64
					if err := plane.reader.QueryRowContext(ctx, "SELECT last_seen_at_ms FROM media_file WHERE path = ?", path).Scan(&seen); err != nil {
						t.Fatal(err)
					}
					if seen == seenAt.UnixMilli() {
						got = append(got, path)
					}
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("under %s kept %v, want %v", tc.under, got, tc.want)
				}
			}
		})
	}
}
