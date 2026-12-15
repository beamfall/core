package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func TestHouseholdActivityHTTPFlow(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	revealed := store.LibraryFilter{AllLibraries: true, Revealed: true}

	call := func(method, path, body string, setup func(*http.Request)) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
			req.RemoteAddr = "127.0.0.1:5000"
		} else {
			req = newJSONRequest(method, path, strings.NewReader(body))
		}
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated access is rejected.
	if rec := call(http.MethodGet, "/api/household-activity/settings", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon settings GET = %d, want 401", rec.Code)
	}
	if rec := call(http.MethodGet, "/api/household-activity/item?mediaID=media-alpha", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon item GET = %d, want 401", rec.Code)
	}

	// 2. Settings default to false, 0 opted-in profiles.
	rec := call(http.MethodGet, "/api/household-activity/settings", "", authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings GET = %d: %s", rec.Code, rec.Body.String())
	}
	var settingsResp householdActivitySettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &settingsResp); err != nil {
		t.Fatal(err)
	}
	if settingsResp.ShareWatchActivity || settingsResp.OptedInProfiles != 0 {
		t.Fatalf("initial settings = %+v, want false/0", settingsResp)
	}

	// 3. PUT requires CSRF header.
	if rec := call(http.MethodPut, "/api/household-activity/settings", `{"shareWatchActivity":true}`, authorizeViewer); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF = %d, want 403", rec.Code)
	}

	// 4. PUT updates caller's own profile setting.
	rec = call(http.MethodPut, "/api/household-activity/settings", `{"shareWatchActivity":true}`, func(r *http.Request) {
		authorizeViewer(r)
		r.Header.Set(auth.CSRFHeader, "1")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &settingsResp); err != nil {
		t.Fatal(err)
	}
	if !settingsResp.ShareWatchActivity || settingsResp.OptedInProfiles != 1 {
		t.Fatalf("updated settings = %+v, want true/1", settingsResp)
	}

	// 5. Item endpoint validates query params.
	if rec := call(http.MethodGet, "/api/household-activity/item", "", authorizeViewer); rec.Code != http.StatusBadRequest {
		t.Fatalf("item GET missing params = %d, want 400", rec.Code)
	}
	if rec := call(http.MethodGet, "/api/household-activity/item?mediaID=a&entityID=b", "", authorizeViewer); rec.Code != http.StatusBadRequest {
		t.Fatalf("item GET both params = %d, want 400", rec.Code)
	}

	// 6. Seed another opted-in household member watching unrestricted media-alpha + restricted media.
	sam, err := st.CreateProfile(ctx, "Sam", store.ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, sam.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, sam.ID, store.ItemTarget{MediaID: "media-alpha"}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, store.ItemTarget{MediaID: "media-alpha"}, true, revealed); err != nil {
		t.Fatal(err)
	}

	restricted, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-archive", Path: "/archive/hh-http.mkv", Title: "Secret HTTP",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-hh-http-secret", DurationSecondsHint: 1200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, sam.ID, store.ItemTarget{MediaID: restricted.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}

	rec = call(http.MethodGet, "/api/household-activity/item?mediaID=media-alpha", "", authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("item GET = %d: %s", rec.Code, rec.Body.String())
	}
	var itemResp householdActivityItemResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &itemResp); err != nil {
		t.Fatal(err)
	}
	if len(itemResp.Viewers) != 1 || itemResp.Viewers[0].ProfileID != sam.ID || !itemResp.Viewers[0].Watched || !itemResp.Viewers[0].Favorited {
		t.Fatalf("item viewers = %+v, want Sam watched+favorited", itemResp.Viewers)
	}

	// Restricted media returns empty viewers even for revealed session.
	rec = call(http.MethodGet, "/api/household-activity/item?mediaID="+string(restricted.ID), "", authorizeRevealed)
	if rec.Code != http.StatusOK {
		t.Fatalf("restricted item GET = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &itemResp); err != nil {
		t.Fatal(err)
	}
	if len(itemResp.Viewers) != 0 {
		t.Fatalf("restricted item viewers = %+v, want empty", itemResp.Viewers)
	}

	// 7. Summary endpoint returns visible non-restricted items and excludes restricted libraries.
	if rec := call(http.MethodGet, "/api/household-activity/summary", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon summary GET = %d, want 401", rec.Code)
	}
	rec = call(http.MethodGet, "/api/household-activity/summary", "", authorizeRevealed)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary GET = %d: %s", rec.Code, rec.Body.String())
	}
	var summaryResp store.HouseholdWatchedSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summaryResp); err != nil {
		t.Fatal(err)
	}
	if !summaryResp.Enabled {
		t.Fatalf("summary.Enabled = false, want true")
	}
	if got := summaryResp.ByMedia["media-alpha"]; len(got) != 1 || got[0].ProfileID != sam.ID {
		t.Fatalf("summary.ByMedia[media-alpha] = %+v, want Sam", got)
	}
	if _, leaked := summaryResp.ByMedia[restricted.ID]; leaked {
		t.Fatalf("summary.ByMedia leaked restricted item")
	}
}
