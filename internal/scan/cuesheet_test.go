package scan

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	audiobook "github.com/beamfall/plugin-audiobook"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestParseCueSheet(t *testing.T) {
	tests := []struct {
		name      string
		data      []byte
		audioBase string
		want      []cueTrack
		wantErr   string
	}{
		{
			name: "standard cue with album title and index 00 ignored",
			data: []byte(strings.Join([]string{
				`TITLE "The Great Novel"`,
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    TITLE "Prologue"`,
				`    INDEX 00 00:00:00`,
				`    INDEX 01 00:00:00`,
				`  TRACK 02 AUDIO`,
				`    TITLE "Arrival"`,
				`    INDEX 00 01:29:00`,
				`    INDEX 01 01:30:37`,
				`  TRACK 03 AUDIO`,
				`    TITLE "Departure"`,
				`    INDEX 01 125:10:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			want: []cueTrack{
				{Title: "Prologue", StartSeconds: 0},
				{Title: "Arrival", StartSeconds: 90 + 37.0/75.0},
				{Title: "Departure", StartSeconds: 125*60 + 10},
			},
		},
		{
			name: "utf8 bom and crlf and 75fps frames",
			data: append([]byte{0xEF, 0xBB, 0xBF}, []byte(strings.Join([]string{
				`FILE "C:\Books\Novel\NOVEL.M4B" WAVE`,
				`  TRACK 01 AUDIO`,
				`    TITLE "First"`,
				`    INDEX 01 00:00:00`,
				`  TRACK 02 AUDIO`,
				`    TITLE "Second"`,
				`    INDEX 01 01:30:37`,
			}, "\r\n")+"\r\n")...),
			audioBase: "Novel.m4b",
			want: []cueTrack{
				{Title: "First", StartSeconds: 0},
				{Title: "Second", StartSeconds: 90 + 37.0/75.0},
			},
		},
		{
			name: "bare FILE name and missing titles",
			data: []byte(strings.Join([]string{
				`FILE Novel.m4b MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:00:00`,
				`  TRACK 02 AUDIO`,
				`    TITLE ""`,
				`    INDEX 01 02:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			want: []cueTrack{
				{Title: "Chapter 1", StartSeconds: 0},
				{Title: "Chapter 2", StartSeconds: 120},
			},
		},
		{
			name: "multiple matching FILE entries allowed",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    TITLE "One"`,
				`    INDEX 01 00:00:00`,
				`FILE "dir/novel.m4b" MP3`,
				`  TRACK 02 AUDIO`,
				`    TITLE "Two"`,
				`    INDEX 01 01:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			want: []cueTrack{
				{Title: "One", StartSeconds: 0},
				{Title: "Two", StartSeconds: 60},
			},
		},
		{
			name: "different FILE refused",
			data: []byte(strings.Join([]string{
				`FILE "Other.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    TITLE "One"`,
				`    INDEX 01 00:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "names a different FILE",
		},
		{
			name: "multiple FILE entries with one mismatch refused",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:00:00`,
				`FILE "Part2.m4b" MP3`,
				`  TRACK 02 AUDIO`,
				`    INDEX 01 01:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "names a different FILE",
		},
		{
			name:      "invalid utf8 refused",
			data:      []byte{0xFF, 0xFE, 'F', 'I', 'L', 'E'},
			audioBase: "Novel.m4b",
			wantErr:   "UTF-8",
		},
		{
			name: "no tracks",
			data: []byte(strings.Join([]string{
				`TITLE "Empty"`,
				`FILE "Novel.m4b" MP3`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "no tracks",
		},
		{
			name: "track with no INDEX 01",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    TITLE "Opening"`,
				`    INDEX 00 00:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "INDEX 01",
		},
		{
			name: "bad ff out of range",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:00:75`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "timestamp",
		},
		{
			name: "bad ss out of range",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:60:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "timestamp",
		},
		{
			name: "bad timestamp format",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:10`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "timestamp",
		},
		{
			name: "non-monotonic start times equal",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 01:00:00`,
				`  TRACK 02 AUDIO`,
				`    INDEX 01 01:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "increasing",
		},
		{
			name: "non-monotonic start times decreasing",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 02:00:00`,
				`  TRACK 02 AUDIO`,
				`    INDEX 01 01:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "increasing",
		},
		{
			name: "track numbers not increasing",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 02 AUDIO`,
				`    INDEX 01 00:00:00`,
				`  TRACK 02 AUDIO`,
				`    INDEX 01 01:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "increasing",
		},
		{
			name: "unterminated quote in TITLE",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b" MP3`,
				`  TRACK 01 AUDIO`,
				`    TITLE "Unclosed`,
				`    INDEX 01 00:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "unterminated quote",
		},
		{
			name: "unterminated quote in FILE",
			data: []byte(strings.Join([]string{
				`FILE "Novel.m4b MP3`,
				`  TRACK 01 AUDIO`,
				`    INDEX 01 00:00:00`,
			}, "\n")),
			audioBase: "Novel.m4b",
			wantErr:   "unterminated quote",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCueSheet(tc.data, tc.audioBase)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("parseCueSheet returned nil error, want error containing %q (got %+v)", tc.wantErr, got)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseCueSheet error = %q, want substring %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCueSheet returned unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("len(tracks) = %d, want %d: %+v", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i].Title != tc.want[i].Title || math.Abs(got[i].StartSeconds-tc.want[i].StartSeconds) > 1e-9 {
					t.Fatalf("track %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestCueChaptersForPart(t *testing.T) {
	t.Run("missing cue returns nil nil", func(t *testing.T) {
		dir := t.TempDir()
		audioPath := writeScanFile(t, dir, "Novel.m4b", []byte("audio"))
		markers, err := cueChaptersForPart(audioPath, 600_000)
		if err != nil || markers != nil {
			t.Fatalf("cueChaptersForPart = (%+v, %v), want (nil, nil)", markers, err)
		}
	})

	t.Run("last track start at or past part duration fails", func(t *testing.T) {
		dir := t.TempDir()
		audioPath := writeScanFile(t, dir, "Novel.m4b", []byte("audio"))
		writeScanFile(t, dir, "Novel.cue", []byte(strings.Join([]string{
			`FILE "Novel.m4b" MP3`,
			`  TRACK 01 AUDIO`,
			`    TITLE "Start"`,
			`    INDEX 01 00:00:00`,
			`  TRACK 02 AUDIO`,
			`    TITLE "Too Late"`,
			`    INDEX 01 10:00:00`,
		}, "\n")))
		if _, err := cueChaptersForPart(audioPath, 600_000); err == nil {
			t.Fatal("expected error when last track start equals part duration")
		}
		if _, err := cueChaptersForPart(audioPath, 500_000); err == nil {
			t.Fatal("expected error when last track start exceeds part duration")
		}
	})

	t.Run("oversized cue over 1 MiB fails", func(t *testing.T) {
		dir := t.TempDir()
		audioPath := writeScanFile(t, dir, "Novel.m4b", []byte("audio"))
		cuePath := filepath.Join(dir, "Novel.cue")
		oversized := bytes.Repeat([]byte("A"), (1<<20)+1)
		if err := os.WriteFile(cuePath, oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := cueChaptersForPart(audioPath, 600_000); err == nil {
			t.Fatal("expected error for cue sheet larger than 1 MiB")
		}
	})

	t.Run("symlinked cue sheet is rejected", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		audioPath := writeScanFile(t, dir, "Novel.m4b", []byte("audio"))
		outsideCue := writeScanFile(t, outside, "Outside.cue", []byte("FILE \"Novel.m4b\" MP3\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n"))
		if err := os.Symlink(outsideCue, filepath.Join(dir, "Novel.cue")); err != nil {
			t.Fatal(err)
		}
		if _, err := cueChaptersForPart(audioPath, 600_000); err == nil {
			t.Fatal("expected error for symlinked cue sheet")
		}
	})
}

func TestScanImportsCueSheetChaptersAsMarkers(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	root := t.TempDir()
	audioPath := writeScanFile(t, root, "Novel/Novel.m4b", []byte("audiobook bytes"))
	writeScanFile(t, root, "Novel/Novel.cue", []byte(strings.Join([]string{
		`TITLE "Novel"`,
		`FILE "Novel.m4b" MP3`,
		`  TRACK 01 AUDIO`,
		`    TITLE "Prologue"`,
		`    INDEX 01 00:00:00`,
		`  TRACK 02 AUDIO`,
		`    TITLE "The Journey"`,
		`    INDEX 01 02:00:00`,
		`  TRACK 03 AUDIO`,
		`    TITLE "Epilogue"`,
		`    INDEX 01 05:00:00`,
	}, "\n")))

	st := storetest.Open(t)
	library, err := st.CreateLibrary(context.Background(), "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	prober := fakeProber{probe: ffmpeg.Probe{
		Container:       "m4b",
		AudioCodec:      "aac",
		DurationSeconds: 600,
	}}
	parsers := map[string]FilenameParser{
		audiobook.PluginID: stubParser{
			ok: true,
			parsed: ParsedMedia{
				Title:     "Novel",
				Class:     audiobook.ClassAudiobook,
				Index:     1,
				PartGroup: filepath.Dir(audioPath),
			},
		},
	}
	result, err := Scan(context.Background(), st, prober, nil, parsers, nil, nil, Request{
		LibraryID: library.ID,
		Root:      root,
	})
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}

	markers, err := st.MarkersForMedia(context.Background(), result.Files[0].MediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 3 {
		t.Fatalf("len(markers) = %d, want 3: %+v", len(markers), markers)
	}
	want := []struct {
		title string
		start float64
		end   float64
	}{
		{"Prologue", 0, 120},
		{"The Journey", 120, 300},
		{"Epilogue", 300, 600},
	}
	for i, marker := range markers {
		if marker.Provenance != store.ProvenanceDetected || marker.Method != store.ChapterImportMarkerMethod || marker.Confidence != 1 {
			t.Fatalf("marker %d provenance = %+v, want detected %s confidence 1", i, marker, store.ChapterImportMarkerMethod)
		}
		if marker.Title != want[i].title || marker.StartSeconds != want[i].start || marker.EndSeconds == nil || *marker.EndSeconds != want[i].end {
			t.Fatalf("marker %d = %+v, want %q %.0f-%.0f", i, marker, want[i].title, want[i].start, want[i].end)
		}
	}
}

func TestScanEmbeddedChaptersTakePrecedenceOverCueSheet(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	root := t.TempDir()
	audioPath := writeScanFile(t, root, "Novel/Novel.m4b", []byte("audiobook bytes"))
	writeScanFile(t, root, "Novel/Novel.cue", []byte(strings.Join([]string{
		`FILE "Novel.m4b" MP3`,
		`  TRACK 01 AUDIO`,
		`    TITLE "Cue One"`,
		`    INDEX 01 00:00:00`,
		`  TRACK 02 AUDIO`,
		`    TITLE "Cue Two"`,
		`    INDEX 01 02:00:00`,
		`  TRACK 03 AUDIO`,
		`    TITLE "Cue Three"`,
		`    INDEX 01 05:00:00`,
	}, "\n")))

	st := storetest.Open(t)
	library, err := st.CreateLibrary(context.Background(), "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	prober := fakeProber{probe: ffmpeg.Probe{
		Container:       "m4b",
		AudioCodec:      "aac",
		DurationSeconds: 600,
		Chapters: []ffmpeg.ProbeChapter{
			{StartSeconds: 0, EndSeconds: 200, Title: "Embedded Opening"},
			{StartSeconds: 200, EndSeconds: 600, Title: "Embedded Finale"},
		},
	}}
	parsers := map[string]FilenameParser{
		audiobook.PluginID: stubParser{
			ok: true,
			parsed: ParsedMedia{
				Title:     "Novel",
				Class:     audiobook.ClassAudiobook,
				Index:     1,
				PartGroup: filepath.Dir(audioPath),
			},
		},
	}
	result, err := Scan(context.Background(), st, prober, nil, parsers, nil, nil, Request{
		LibraryID: library.ID,
		Root:      root,
	})
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}

	markers, err := st.MarkersForMedia(context.Background(), result.Files[0].MediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 2 {
		t.Fatalf("len(markers) = %d, want 2 embedded chapters: %+v", len(markers), markers)
	}
	if markers[0].Method != store.ChapterImportMarkerMethod || markers[0].Title != "Embedded Opening" || markers[0].StartSeconds != 0 || *markers[0].EndSeconds != 200 {
		t.Fatalf("marker 0 = %+v, want Embedded Opening 0-200", markers[0])
	}
	if markers[1].Method != store.ChapterImportMarkerMethod || markers[1].Title != "Embedded Finale" || markers[1].StartSeconds != 200 || *markers[1].EndSeconds != 600 {
		t.Fatalf("marker 1 = %+v, want Embedded Finale 200-600", markers[1])
	}
}

func TestScanMalformedCueSheetFallsBackToPartBoundaryMarker(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	root := t.TempDir()
	audioPath := writeScanFile(t, root, "Novel/Novel.m4b", []byte("audiobook bytes"))
	writeScanFile(t, root, "Novel/Novel.cue", []byte(strings.Join([]string{
		`FILE "Novel.m4b" MP3`,
		`  TRACK 01 AUDIO`,
		`    TITLE "Broken`,
		`    INDEX 01 00:00:99`,
	}, "\n")))

	st := storetest.Open(t)
	library, err := st.CreateLibrary(context.Background(), "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	prober := fakeProber{probe: ffmpeg.Probe{
		Container:       "m4b",
		AudioCodec:      "aac",
		DurationSeconds: 600,
	}}
	parsers := map[string]FilenameParser{
		audiobook.PluginID: stubParser{
			ok: true,
			parsed: ParsedMedia{
				Title:     "Novel",
				Class:     audiobook.ClassAudiobook,
				Index:     1,
				PartGroup: filepath.Dir(audioPath),
			},
		},
	}
	result, err := Scan(context.Background(), st, prober, nil, parsers, nil, nil, Request{
		LibraryID: library.ID,
		Root:      root,
	})
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}

	markers, err := st.MarkersForMedia(context.Background(), result.Files[0].MediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 1 {
		t.Fatalf("len(markers) = %d, want 1 part-boundary marker: %+v", len(markers), markers)
	}
	if markers[0].Method != partBoundaryMarkerMethod || markers[0].StartSeconds != 0 || markers[0].EndSeconds == nil || *markers[0].EndSeconds != 600 {
		t.Fatalf("marker 0 = %+v, want %s 0-600", markers[0], partBoundaryMarkerMethod)
	}
	if !strings.Contains(logs.String(), "scan: cue sheet refused") {
		t.Fatalf("logs = %q, want warning %q", logs.String(), "scan: cue sheet refused")
	}
}

// A cue sheet put beside audio that is already catalogued supplies its chapters
// on the next scan, without the audio changing.
func TestRescanImportsACueSheetAddedLater(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	audioPath := writeScanFile(t, root, "Novel/Novel.m4b", []byte("audiobook bytes"))
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Audiobooks", false, audiobook.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	prober := fakeProber{probe: ffmpeg.Probe{Container: "m4b", AudioCodec: "aac", DurationSeconds: 600}}
	parsers := map[string]FilenameParser{audiobook.PluginID: stubParser{ok: true, parsed: ParsedMedia{
		Title: "Novel", Class: audiobook.ClassAudiobook, Index: 1, PartGroup: filepath.Dir(audioPath),
	}}}
	scanned := func() []store.Marker {
		t.Helper()
		result, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: library.ID, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		markers, err := st.MarkersForMedia(ctx, result.Files[0].MediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{library.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return markers
	}
	if before := scanned(); len(before) != 1 || before[0].Method != partBoundaryMarkerMethod {
		t.Fatalf("markers without a cue sheet = %+v", before)
	}
	writeScanFile(t, root, "Novel/Novel.cue", []byte(strings.Join([]string{
		`FILE "Novel.m4b" MP3`,
		`  TRACK 01 AUDIO`,
		`    TITLE "Prologue"`,
		`    INDEX 01 00:00:00`,
		`  TRACK 02 AUDIO`,
		`    TITLE "The Journey"`,
		`    INDEX 01 02:00:00`,
	}, "\n")))
	for range 2 {
		after := scanned()
		if len(after) != 2 || after[0].Title != "Prologue" || after[1].Title != "The Journey" ||
			after[1].StartSeconds != 120 || after[1].EndSeconds == nil || *after[1].EndSeconds != 600 {
			t.Fatalf("markers after the cue sheet arrived = %+v", after)
		}
	}
}
