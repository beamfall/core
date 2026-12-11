package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/beamfall/core/internal/store"
)

type recordingRotator struct {
	fakeArtworkLocator
	got []int
}

func (r *recordingRotator) RotateImage(_ context.Context, _ store.MediaID, turns int) (int, error) {
	r.got = append(r.got, turns)
	return turns, nil
}

func rotateMediaRequest(t *testing.T, handler *Handler, authorize func(*http.Request), mediaID store.MediaID, turns int) []struct{ Message string } {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"query":     `mutation Rotate($mediaID: String!, $quarterTurns: Int!) { rotateMedia(mediaID: $mediaID, quarterTurns: $quarterTurns) { id } }`,
		"variables": map[string]any{"mediaID": string(mediaID), "quarterTurns": turns},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
	authorize(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp struct {
		Errors []struct{ Message string } `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Errors
}

// TestRotateMediaIsManagerGatedAndBounded covers CORE-2991: a manager's turn
// reaches the rotator, a viewer's and an out-of-range turn never do, and an
// unknown Media answers as unknown.
func TestRotateMediaIsManagerGatedAndBounded(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	rotator := &recordingRotator{}
	handler.SetArtwork(rotator)
	media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/rotate.jpg", Title: "rotate-test",
		Container: "jpeg", Codec: "mjpeg", ContentFingerprint: "sha256:rotate-test",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}

	if errs := rotateMediaRequest(t, handler, authorizeManager, media.ID, 1); len(errs) != 0 {
		t.Fatalf("manager rotate errors = %#v", errs)
	}
	if errs := rotateMediaRequest(t, handler, authorizeManager, media.ID, -1); len(errs) != 0 {
		t.Fatalf("manager rotate -1 errors = %#v", errs)
	}
	if errs := rotateMediaRequest(t, handler, authorizeViewer, media.ID, 1); len(errs) == 0 || errs[0].Message != "manager role required" {
		t.Fatalf("viewer rotate errors = %#v, want manager role required", errs)
	}
	for _, turns := range []int{0, 4, -4} {
		if errs := rotateMediaRequest(t, handler, authorizeManager, media.ID, turns); len(errs) == 0 {
			t.Fatalf("quarterTurns %d accepted", turns)
		}
	}
	if errs := rotateMediaRequest(t, handler, authorizeManager, "media-missing", 1); len(errs) == 0 || errs[0].Message != "unknown media" {
		t.Fatalf("unknown media errors = %#v", errs)
	}
	if len(rotator.got) != 2 || rotator.got[0] != 1 || rotator.got[1] != -1 {
		t.Fatalf("rotator saw %v, want [1 -1]", rotator.got)
	}
}

// TestMediaRotationReadsTheStoredOverride covers CORE-2991: media(id) and the
// rotateMedia answer report a photo's stored turn in clockwise degrees, so a
// viewer showing the original file can turn it; an upright photo omits it.
func TestMediaRotationReadsTheStoredOverride(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	ctx := context.Background()
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/rotate-read.jpg", Title: "rotate-read",
		Class: store.MediaClassImage, Container: "jpeg", Codec: "mjpeg", ContentFingerprint: "sha256:rotate-read",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	read := func() map[string]any {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"query":     `query Media($id: String!) { media(id: $id) { id rotation } }`,
			"variables": map[string]any{"id": string(media.ID)},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
		authorizeManager(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var resp struct {
			Data struct {
				Media map[string]any `json:"media"`
			} `json:"data"`
			Errors []struct{ Message string } `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Errors) != 0 {
			t.Fatalf("media read = %s, %v", rec.Body.String(), err)
		}
		return resp.Data.Media
	}
	if got, ok := read()["rotation"]; ok {
		t.Fatalf("upright photo rotation = %v, want omitted", got)
	}
	if _, err := st.RotateMediaOrientation(ctx, media.ID, 3); err != nil {
		t.Fatal(err)
	}
	if got := read()["rotation"]; got != float64(270) {
		t.Fatalf("rotation = %v, want 270", got)
	}
}
