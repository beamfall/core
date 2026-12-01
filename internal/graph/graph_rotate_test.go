package graph

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// fakeImageRotator is the artwork seam for rotateMedia tests: it records the
// rotation through the real store setter, so visibility is the store's, and
// reports a poster version derived from the recorded rotation.
type fakeImageRotator struct {
	fakeArtworkLocator
	st    *store.Store
	calls int
}

func (f *fakeImageRotator) RotateImage(ctx context.Context, id store.MediaID, filter store.LibraryFilter, degrees int) error {
	f.calls++
	return f.st.SetMediaOrientationOverride(ctx, id, filter, degrees)
}

func (f *fakeImageRotator) ArtworkVersion(id store.MediaID, slot string) (string, bool) {
	if slot != artwork.SlotPoster {
		return "", false
	}
	rotation, err := f.st.MediaOrientationOverride(context.Background(), id)
	if err != nil {
		return "", false
	}
	return "r" + strings.Repeat("9", rotation/90), true
}

func rotateTestHandler(t *testing.T) (*Handler, *fakeImageRotator, store.MediaID) {
	t.Helper()
	st := storetest.Open(t)
	path := "/media/photos/sideways.jpg"
	photo, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Sideways", Container: "jpg",
		Class: store.MediaClassImage, ContentFingerprint: store.HashMediaFilePath(path),
		SizeBytes: 1, ModTime: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandlerWithStore(st)
	rotator := &fakeImageRotator{st: st}
	handler.SetArtwork(rotator)
	return handler, rotator, photo.ID
}

const rotateMutation = `mutation Rotate($mediaID: String!, $degrees: Int!) { rotateMedia(mediaID: $mediaID, degrees: $degrees) { mediaID rotation artworkVersion posterURL } }`

func TestRotateMediaRecordsRotationAndReturnsNewArtworkVersion(t *testing.T) {
	handler, rotator, id := rotateTestHandler(t)
	resp := postGraphJSON(t, handler, authorizeManager, rotateMutation, map[string]any{"mediaID": string(id), "degrees": 90})
	if len(resp.Errors) > 0 {
		t.Fatalf("rotateMedia errors = %#v", resp.Errors)
	}
	var got RotateMediaResult
	if err := json.Unmarshal(resp.Data["rotateMedia"], &got); err != nil {
		t.Fatal(err)
	}
	want := RotateMediaResult{MediaID: string(id), Rotation: 90, ArtworkVersion: "r9",
		PosterURL: "/api/media/artwork/" + string(id) + "/poster?v=r9"}
	if got != want || rotator.calls != 1 {
		t.Fatalf("rotateMedia = %#v (calls %d), want %#v", got, rotator.calls, want)
	}
	read := postGraphJSON(t, handler, authorizeManager, `query M($id: String!) { media(id: $id) { id rotation } }`, map[string]any{"id": string(id)})
	var media struct {
		Rotation int `json:"rotation"`
	}
	if err := json.Unmarshal(read.Data["media"], &media); err != nil || media.Rotation != 90 {
		t.Fatalf("media(id).rotation = %d, %v (errors %#v); want 90", media.Rotation, err, read.Errors)
	}
}

// A viewer and a managed Profile hold no edit rights: the role gate refuses
// them before the rotator runs.
func TestRotateMediaRefusesProfilesWithoutEditRights(t *testing.T) {
	handler, rotator, id := rotateTestHandler(t)
	for name, authorize := range map[string]func(*http.Request){"viewer": authorizeViewer, "managed": authorizeManagedExt} {
		resp := postGraphJSON(t, handler, authorize, rotateMutation, map[string]any{"mediaID": string(id), "degrees": 90})
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeForbidden {
			t.Fatalf("%s rotate errors = %#v, want one FORBIDDEN", name, resp.Errors)
		}
	}
	if rotator.calls != 0 {
		t.Fatalf("refused rotates reached the rotator %d times", rotator.calls)
	}
}

// media-archive is hidden from the manager session (not revealed): rotating it
// answers exactly like an ID that does not exist.
func TestRotateMediaHiddenMediaReadsAsNotFound(t *testing.T) {
	handler, rotator, _ := rotateTestHandler(t)
	message := func(id string) string {
		resp := postGraphJSON(t, handler, authorizeManager, rotateMutation, map[string]any{"mediaID": id, "degrees": 90})
		if len(resp.Errors) != 1 {
			t.Fatalf("rotateMedia(%s) errors = %#v", id, resp.Errors)
		}
		return resp.Errors[0].Message
	}
	hidden, unknown := message("media-archive"), message("media-does-not-exist")
	if hidden != unknown || hidden != "unknown media" {
		t.Fatalf("hidden = %q, unknown = %q; want both \"unknown media\"", hidden, unknown)
	}
	if rotator.calls != 0 {
		t.Fatalf("hidden rotate reached the rotator %d times", rotator.calls)
	}
}

func TestRotateMediaRefusesInvalidAngles(t *testing.T) {
	handler, rotator, id := rotateTestHandler(t)
	for _, degrees := range []any{45, 360, -90, 90.5, "90", nil} {
		resp := postGraphJSON(t, handler, authorizeManager, rotateMutation, map[string]any{"mediaID": string(id), "degrees": degrees})
		if len(resp.Errors) != 1 || resp.Errors[0].Message != "degrees must be 0, 90, 180 or 270" {
			t.Fatalf("degrees %v: errors = %#v", degrees, resp.Errors)
		}
	}
	if rotator.calls != 0 {
		t.Fatalf("invalid angles reached the rotator %d times", rotator.calls)
	}
}

func TestRotateMediaRefusesNonImageMedia(t *testing.T) {
	handler, rotator, _ := rotateTestHandler(t)
	resp := postGraphJSON(t, handler, authorizeManager, rotateMutation, map[string]any{"mediaID": "media-alpha", "degrees": 90})
	if len(resp.Errors) != 1 || resp.Errors[0].Message != "only image media can be rotated" || rotator.calls != 0 {
		t.Fatalf("video rotate errors = %#v (calls %d)", resp.Errors, rotator.calls)
	}
}
