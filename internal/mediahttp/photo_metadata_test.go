package mediahttp

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

const photoGPSMarker = "GPS-37.7749N-122.4194W"

func jpegSeg(marker byte, body string) []byte {
	n := uint16(len(body) + 2) // #nosec G115 -- test segments are tiny
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n & 0xFF)}, body...)
}

// gpsJPEG is a structurally valid JPEG whose Exif segment carries a GPS
// marker, and the same JPEG as the stripper should serve it.
func gpsJPEG() (original, stripped []byte) {
	image := append(jpegSeg(0xDB, "\x00QUANT"), jpegSeg(0xDA, "\x01")...)
	image = append(image, 0x10, 0x20, 0xFF, 0x00, 0x30, 0xFF, 0xD9)
	original = append([]byte{0xFF, 0xD8}, jpegSeg(0xE1, "Exif\x00\x00"+photoGPSMarker)...)
	original = append(original, image...)
	stripped = append([]byte{0xFF, 0xD8}, image...)
	return original, stripped
}

// newPhotoHandler imports body as an image-class Media and returns a handler
// with a direct token for it.
func newPhotoHandler(t *testing.T, body []byte) (*Handler, *store.Store, string) {
	t.Helper()
	st := storetest.Open(t)
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               path,
		Title:              "photo",
		Container:          "jpg",
		Class:              store.MediaClassImage,
		ContentFingerprint: store.HashMediaFilePath(path),
		SizeBytes:          int64(len(body)),
		ModTime:            time.Unix(50, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	addLibraryRoot(t, st, "library-local", dir)
	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(ctx, streamtoken.Grant{
		Target:    streamtoken.TargetMediaDirect,
		MediaID:   media.ID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil))
	return h, st, token
}

func TestDirectStripsPhotoMetadata(t *testing.T) {
	original, stripped := gpsJPEG()
	for _, tc := range []struct {
		name    string
		strip   *bool
		want    []byte
		wantGPS bool
	}{
		{name: "default on", want: stripped},
		{name: "off", strip: new(false), want: original, wantGPS: true},
		{name: "explicitly on", strip: new(true), want: stripped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, st, token := newPhotoHandler(t, original)
			if tc.strip != nil {
				if _, err := st.SetConsoleConfig(context.Background(), store.ConsoleConfigPatch{StripPhotoMetadata: tc.strip}, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			rec := httptest.NewRecorder()
			h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if !bytes.Equal(rec.Body.Bytes(), tc.want) {
				t.Fatalf("body = %x, want %x", rec.Body.Bytes(), tc.want)
			}
			if got := bytes.Contains(rec.Body.Bytes(), []byte(photoGPSMarker)); got != tc.wantGPS {
				t.Fatalf("GPS present = %v, want %v", got, tc.wantGPS)
			}
			if got, want := rec.Header().Get("Content-Length"), fmt.Sprint(len(tc.want)); got != want {
				t.Fatalf("Content-Length = %s, want %s", got, want)
			}

			// A Range request addresses the served bytes, not the file's.
			req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil)
			req.Header.Set("Range", "bytes=2-9")
			rec = httptest.NewRecorder()
			h.Direct(rec, req)
			if rec.Code != http.StatusPartialContent {
				t.Fatalf("range status = %d: %s", rec.Code, rec.Body.String())
			}
			if !bytes.Equal(rec.Body.Bytes(), tc.want[2:10]) {
				t.Fatalf("range body = %x, want %x", rec.Body.Bytes(), tc.want[2:10])
			}
			if got, want := rec.Header().Get("Content-Range"), fmt.Sprintf("bytes 2-9/%d", len(tc.want)); got != want {
				t.Fatalf("Content-Range = %q, want %q", got, want)
			}
		})
	}
}

func TestDirectRefusesMalformedPhotoWhileStripping(t *testing.T) {
	h, _, token := newPhotoHandler(t, []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x7F, 0xFF, 'G', 'P', 'S'})
	rec := httptest.NewRecorder()
	h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
	if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte("GPS")) {
		t.Fatalf("status = %d body = %q, want 404 without the file", rec.Code, rec.Body.String())
	}
}

func TestDirectRefusesUnstrippablePhotoWhileStripping(t *testing.T) {
	cr3 := append([]byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'c', 'r', 'x', ' ', 0, 0, 0, 0}, []byte(photoGPSMarker)...)
	for name, body := range map[string][]byte{
		"gif": []byte("GIF89a " + photoGPSMarker),
		"cr3": cr3,
	} {
		t.Run(name, func(t *testing.T) {
			h, st, token := newPhotoHandler(t, body)
			rec := httptest.NewRecorder()
			h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
			if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte(photoGPSMarker)) {
				t.Fatalf("strip=on: status = %d body = %q, want 404 without GPS", rec.Code, rec.Body.String())
			}

			if _, err := st.SetConsoleConfig(context.Background(), store.ConsoleConfigPatch{StripPhotoMetadata: new(false)}, time.Now()); err != nil {
				t.Fatal(err)
			}
			rec = httptest.NewRecorder()
			h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
			if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), body) {
				t.Fatalf("strip=off: status = %d body = %x, want 200 %x", rec.Code, rec.Body.Bytes(), body)
			}
		})
	}
}

func TestDirectRefusesUnstrippableFormatsWhileStripping(t *testing.T) {
	webpVP8WithEXIF := func() []byte {
		vp8 := append([]byte("VP8 \x06\x00\x00\x00"), []byte("simple")...)
		exif := append([]byte("EXIF\x04\x00\x00\x00"), []byte("GPS!")...)
		body := append(append([]byte("WEBP"), vp8...), exif...)
		out := append([]byte("RIFF"), byte(len(body)), 0, 0, 0) //nolint:gosec // G115: tiny test payload
		return append(out, body...)
	}
	eoilessJPEG := append([]byte{0xFF, 0xD8}, jpegSeg(0xDA, "\x01")...)
	eoilessJPEG = append(eoilessJPEG, []byte("GPS-NO-EOI")...)

	cases := map[string][]byte{
		"CR3":            []byte("\x00\x00\x00\x18ftypcrx \x00\x00\x00\x01crx isomGPS"),
		"RAF":            []byte("FUJIFILMCCD-RAW GPS"),
		"GIF":            []byte("GIF89a\x01\x00\x01\x00GPS"),
		"MKV":            []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00matroskaGPS"),
		"WebM":           []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00webmGPS"),
		"AVI":            []byte("RIFF\x10\x00\x00\x00AVI GPSDATA"),
		"non-VP8X WebP":  webpVP8WithEXIF(),
		"EOI-less JPEG":  eoilessJPEG,
		"unknown format": []byte("UNKNOWN-RAW-GPS-BYTES"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, token := newPhotoHandler(t, body)
			rec := httptest.NewRecorder()
			h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
			if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte("GPS")) {
				t.Fatalf("%s: status = %d body = %q, want 404 without raw bytes", name, rec.Code, rec.Body.String())
			}
		})
	}

	t.Run("stripping off still serves GIF", func(t *testing.T) {
		gif := []byte("GIF89a\x01\x00\x01\x00GPS")
		h, st, token := newPhotoHandler(t, gif)
		if _, err := st.SetConsoleConfig(context.Background(), store.ConsoleConfigPatch{StripPhotoMetadata: new(false)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), gif) {
			t.Fatalf("status = %d body = %q, want 200 raw GIF", rec.Code, rec.Body.Bytes())
		}
	})
}
