package graph

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestOfflinePackEstimateQuery answers the estimate through the GraphQL
// surface for the caller's visible Media only, and writes nothing (CORE-4173).
func TestOfflinePackEstimateQuery(t *testing.T) {
	handler, st := newOfflinePackHandler(t)
	body := `{"query":"query { offlinePackEstimate { targetKind itemCount durationSeconds qualities { quality bytes kbps videoKbps audioKbps willTranscode } } }","variables":{"targetKind":"media","targetRef":"media-alpha,media-archive"}}`
	data, errs := post(t, handler, body, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("offlinePackEstimate errors = %#v", errs)
	}
	var got OfflinePackEstimateInfo
	if err := json.Unmarshal(data["offlinePackEstimate"], &got); err != nil {
		t.Fatalf("decode offlinePackEstimate: %v", err)
	}
	size := int64(len("bytes-media-alpha"))
	if got.TargetKind != "media" || got.ItemCount != 1 || len(got.Qualities) != 4 {
		t.Fatalf("estimate = %+v, want media-alpha alone at four qualities", got)
	}
	for _, q := range got.Qualities {
		if q.Bytes != size || q.WillTranscode {
			t.Errorf("%s = %+v, want the %d audio source bytes without a transcode", q.Quality, q, size)
		}
		if q.Quality == "original" && (q.VideoKbps != 0 || q.AudioKbps != 0) {
			t.Errorf("original = %+v, want no preset rate", q)
		}
	}
	if got.Qualities[0].Quality != "original" {
		t.Errorf("first quality = %q, want original", got.Qualities[0].Quality)
	}
	jobs, err := st.ListJobs(t.Context())
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs = %+v (%v), want none queued", jobs, err)
	}
	packs, err := st.OfflinePacksForProfile(t.Context(), store.ProfileID("profile-default"))
	if err != nil || len(packs) != 0 {
		t.Fatalf("packs = %+v (%v), want none", packs, err)
	}
}

func TestOfflinePackEstimateRefusesUnknownAndEmptyTargets(t *testing.T) {
	handler, _ := newOfflinePackHandler(t)
	for _, tc := range []struct{ vars, want string }{
		{`{"targetKind":"nope","targetRef":"x"}`, "unknown offline pack target kind"},
		{`{"targetKind":"media","targetRef":"media-archive"}`, "no available media"},
		{`{"targetRef":"media-alpha"}`, "targetKind is required"},
	} {
		body := `{"query":"query { offlinePackEstimate { itemCount } }","variables":` + tc.vars + `}`
		_, errs := post(t, handler, body, authorizeViewer)
		if len(errs) == 0 || !strings.Contains(errs[0].Message, tc.want) {
			t.Errorf("variables %s: errors = %#v, want %q", tc.vars, errs, tc.want)
		}
	}
}

// TestOfflinePackEstimateNeedsASession: the estimate reads the caller's
// visible Media, so a request without a session is refused before any read.
func TestOfflinePackEstimateNeedsASession(t *testing.T) {
	handler, _ := newOfflinePackHandler(t)
	body := `{"query":"query { offlinePackEstimate { itemCount } }","variables":{"targetKind":"media","targetRef":"media-alpha"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "itemCount") {
		t.Fatalf("body = %s, want no estimate data", rec.Body.String())
	}
}
