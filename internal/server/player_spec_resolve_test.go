package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playerspec"
)

func postPlayerSpecResolve(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newJSONRequest(http.MethodPost, "/api/player-spec/resolve", strings.NewReader(body))
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// TestPlayerSpecResolveFiltersByTheControllersCapabilities covers ADR-0246
// §4.3: a controller re-resolves the item's spec against its own declared
// capabilities, and an item it cannot see reads as the stream-shape preset.
func TestPlayerSpecResolveFiltersByTheControllersCapabilities(t *testing.T) {
	t.Parallel()
	srv, mediaID := newStrictTestHDRMedia(t)
	for _, tc := range []struct {
		name, body string
	}{
		{"visible", `{"mediaID":"` + string(mediaID) + `","renderingCapabilities":[]}`},
		{"unknown", `{"mediaID":"media-nobody-sees","renderingCapabilities":[]}`},
	} {
		rec := postPlayerSpecResolve(t, srv, tc.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body = %s", tc.name, rec.Code, rec.Body)
		}
		var resp playback.ResolvePlayerSpecResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		spec := resp.PlayerSpec
		if !slices.Equal(spec.Transport.Primary, []string{playerspec.ControlPlayPause}) || spec.Ref.Digest != playerspec.Digest(spec) {
			t.Fatalf("%s: spec = %+v", tc.name, spec)
		}
	}
}

func TestPlayerSpecResolveRejectsUnknownFields(t *testing.T) {
	t.Parallel()
	srv, mediaID := newStrictTestHDRMedia(t)
	rec := postPlayerSpecResolve(t, srv, `{"mediaID":"`+string(mediaID)+`","capabilityProfile":{}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body)
	}
}

func TestPlaybackInfoCarriesAPlayerSpec(t *testing.T) {
	t.Parallel()
	srv, mediaID := newStrictTestHDRMedia(t)
	rec := postPlaybackInfoRaw(t, srv, `{"mediaID":"`+string(mediaID)+`","capabilityProfile":{"containers":["mp4"],"directCodecs":["hevc"]},"renderingCapabilities":["playerspec-control-skip-back"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	var resp struct {
		PlayerSpec *playerspec.ResolvedPlayerSpec `json:"playerSpec"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.PlayerSpec == nil || resp.PlayerSpec.Ref.Digest != playerspec.Digest(*resp.PlayerSpec) {
		t.Fatalf("playerSpec = %+v", resp.PlayerSpec)
	}
}

func TestPlayerSpecResolveRequiresAMediaID(t *testing.T) {
	t.Parallel()
	srv, _ := newStrictTestHDRMedia(t)
	for _, body := range []string{`{}`, `null`, `{"mediaID":"  "}`} {
		if rec := postPlayerSpecResolve(t, srv, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body = %s", body, rec.Code, rec.Body)
		}
	}
}
