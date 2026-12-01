package mediahttp

import (
	"bytes"
	"context"
	"encoding/binary"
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
	return newMediaHandler(t, "photo.jpg", "jpg", store.MediaClassImage, body)
}

// gpsMovie is a QuickTime movie whose user data carries a ©xyz location, and
// the same movie as the stripper should serve it: the atom retyped to free
// and its payload zeroed, every other byte where it was.
func gpsMovie() (original, stripped []byte) {
	atom := func(typ string, body []byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), append([]byte(typ), body...)...) //nolint:gosec // test fixture atoms are a few bytes
	}
	xyz := atom("\xa9xyz", []byte("\x00\x16\x15\xc7"+photoGPSMarker))
	head := atom("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	mdat := atom("mdat", []byte("FRAME-DATA"))
	original = append(append(append([]byte{}, head...), atom("moov", atom("udta", xyz))...), mdat...)
	blank := atom("free", make([]byte, len(xyz)-8))
	stripped = append(append(append([]byte{}, head...), atom("moov", atom("udta", blank))...), mdat...)
	return original, stripped
}

// newMediaHandler imports body as a Media of the given class and returns a
// handler with a direct token for it.
func newMediaHandler(t *testing.T, name, container string, class store.MediaClass, body []byte) (*Handler, *store.Store, string) {
	t.Helper()
	st := storetest.Open(t)
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	codec := ""
	if class != store.MediaClassImage {
		codec = "h264"
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               path,
		Title:              "photo",
		Container:          container,
		Class:              class,
		Codec:              codec,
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

// A Live Photo motion part (image class) and a video in a photo Library are
// served without their location; a video elsewhere is served unchanged.
func TestDirectStripsVideoLocation(t *testing.T) {
	original, stripped := gpsMovie()
	for _, tc := range []struct {
		name         string
		class        store.MediaClass
		photoLibrary PhotoLibraryPredicate
		want         []byte
	}{
		{name: "live photo motion", class: store.MediaClassImage, want: stripped},
		{name: "video in photo library", class: store.MediaClassVideo, photoLibrary: func(store.Library) bool { return true }, want: stripped},
		{name: "video in other library", class: store.MediaClassVideo, photoLibrary: func(store.Library) bool { return false }, want: original},
		{name: "video without predicate", class: store.MediaClassVideo, want: original},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, token := newMediaHandler(t, "clip.mov", "mov", tc.class, original)
			h.SetPhotoLibrary(tc.photoLibrary)
			rec := httptest.NewRecorder()
			h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if !bytes.Equal(rec.Body.Bytes(), tc.want) {
				t.Fatalf("body = %q, want %q", rec.Body.Bytes(), tc.want)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil)
			req.Header.Set("Range", "bytes=20-39")
			rec = httptest.NewRecorder()
			h.Direct(rec, req)
			if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), tc.want[20:40]) {
				t.Fatalf("range: status %d body %q, want %q", rec.Code, rec.Body.Bytes(), tc.want[20:40])
			}
		})
	}

	// A truncated movie in a photo Library is refused, not served.
	h, _, token := newMediaHandler(t, "clip.mov", "mov", store.MediaClassVideo, original[:len(original)-4])
	h.SetPhotoLibrary(func(store.Library) bool { return true })
	rec := httptest.NewRecorder()
	h.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
	if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte(photoGPSMarker)) {
		t.Fatalf("status = %d, want 404 without the file", rec.Code)
	}
}
