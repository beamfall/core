package mediahttp

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// fakeFontConverter stands in for the ffmpeg runner: the selected media file
// carries one font attachment at stream index 1.
type fakeFontConverter struct {
	fakeSubtitleConverter
	paths []string
}

func (f *fakeFontConverter) ExtractStyledSubtitle(context.Context, string, int) ([]byte, error) {
	return nil, fs.ErrNotExist
}

func (f *fakeFontConverter) SubtitleFontIndexes(_ context.Context, path string) ([]int, error) {
	f.paths = append(f.paths, path)
	return []int{1}, nil
}

func (f *fakeFontConverter) ExtractSubtitleFont(_ context.Context, path string, index int) ([]byte, error) {
	f.paths = append(f.paths, path)
	if index != 1 {
		return nil, fs.ErrNotExist
	}
	return []byte("font bytes"), nil
}

// TestSidecarsServeSelectedFileFontsForRawASS covers CORE-2907: an external
// ASS sidecar renders with the fonts attached to the selected media file.
func TestSidecarsServeSelectedFileFontsForRawASS(t *testing.T) {
	handler, token, dir := newSidecarTestHandler(t, "session-default", "media-alpha", false,
		[]store.MediaFileSidecarCaption{
			{RelPath: "movie.en.ass", Format: "ass", Language: "en"},
			{RelPath: "movie.en.srt", Format: "srt", Language: "en"},
		}, true)
	if err := os.WriteFile(filepath.Join(dir, "movie.en.ass"), []byte(rawASSFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	converter := &fakeFontConverter{}
	handler.SetSubtitles(converter, t.TempDir())

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.Sidecars(rec, httptest.NewRequest(http.MethodGet, "/api/media/sidecar/"+token+"/"+path, nil))
		return rec
	}
	for _, tc := range []struct {
		path, contentType, body string
		status                  int
	}{
		{"0.ass/fonts", "application/json", "[1]", http.StatusOK},
		{"0.ass/fonts/1", "application/octet-stream", "font bytes", http.StatusOK},
		{"0.ass/fonts/2", "", "", http.StatusNotFound},
		{"0.ass/other", "", "", http.StatusNotFound},
		{"0.vtt/fonts", "", "", http.StatusNotFound},
		{"1.ass/fonts", "", "", http.StatusNotFound},
		{"5.ass/fonts", "", "", http.StatusNotFound},
	} {
		rec := get(tc.path)
		if rec.Code != tc.status {
			t.Fatalf("%s: status = %d, want %d: %s", tc.path, rec.Code, tc.status, rec.Body.String())
		}
		if tc.contentType != "" && rec.Header().Get("Content-Type") != tc.contentType {
			t.Errorf("%s: Content-Type = %q, want %q", tc.path, rec.Header().Get("Content-Type"), tc.contentType)
		}
		if !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s: body = %q, want %q", tc.path, rec.Body.String(), tc.body)
		}
		assertTokenByteCacheControl(t, rec)
	}
	for _, path := range converter.paths {
		if filepath.Base(path) != "movie.mkv" {
			t.Errorf("fonts read from %q, want the selected media file", path)
		}
	}

	handler.subtitleWait = 5 * time.Millisecond
	for range subtitleExtractionSlots {
		release, err := handler.subtitleJobs.acquireSlot(context.Background(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
	}
	if rec := get("0.ass/fonts/1"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("both slots held: status = %d, want 503", rec.Code)
	}

	handler.SetSealed(func(store.LibraryID) bool { return true })
	if rec := get("0.ass/fonts"); rec.Code != http.StatusNotFound {
		t.Fatalf("sealed library: status = %d, want 404", rec.Code)
	}
}

func TestSidecarsFontsRequireRawASSCapability(t *testing.T) {
	handler, token, dir := newSidecarTestHandler(t, "session-default", "media-alpha", false,
		[]store.MediaFileSidecarCaption{{RelPath: "movie.en.ass", Format: "ass", Language: "en"}})
	if err := os.WriteFile(filepath.Join(dir, "movie.en.ass"), []byte(rawASSFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	handler.SetSubtitles(&fakeFontConverter{}, t.TempDir())
	rec := httptest.NewRecorder()
	handler.Sidecars(rec, httptest.NewRequest(http.MethodGet, "/api/media/sidecar/"+token+"/0.ass/fonts", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 without raw-ASS capability", rec.Code)
	}
}
