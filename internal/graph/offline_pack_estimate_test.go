package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/store"
)

// TestOfflinePackEstimateQuery answers the estimate through the GraphQL
// surface for the caller's visible Media only, and writes nothing (CORE-4173).
func TestOfflinePackEstimateQuery(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

type estimateResolverFunc func(context.Context, string, store.LibraryFilter) (offlinepack.ResolvedTarget, error)

func (f estimateResolverFunc) Resolve(ctx context.Context, ref string, filter store.LibraryFilter) (offlinepack.ResolvedTarget, error) {
	return f(ctx, ref, filter)
}

// importEstimateEpisode imports a video Media into libraryID with a recorded
// size and duration, standing in for one episode of a season.
func importEstimateEpisode(t *testing.T, st *store.Store, libraryID store.LibraryID, name string, sizeBytes int64, durationSeconds int) store.MediaID {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".mkv")
	if err := os.WriteFile(path, []byte("bytes-"+name), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: libraryID, Path: path, Title: name, Container: "mkv", Codec: "hevc", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-" + name, SizeBytes: sizeBytes, DurationSecondsHint: durationSeconds,
	})
	if err != nil {
		t.Fatal(err)
	}
	return media.ID
}

func estimateSeason(t *testing.T, handler *Handler, ref string) (OfflinePackEstimateInfo, []graphError) {
	t.Helper()
	body := `{"query":"query { offlinePackEstimate { targetKind itemCount durationSeconds qualities { quality bytes willTranscode } } }","variables":{"targetKind":"season","targetRef":"` + ref + `"}}`
	data, errs := post(t, handler, body, authorizeViewer)
	var got OfflinePackEstimateInfo
	if len(errs) == 0 {
		if err := json.Unmarshal(data["offlinePackEstimate"], &got); err != nil {
			t.Fatalf("decode offlinePackEstimate: %v", err)
		}
	}
	return got, errs
}

// TestOfflinePackEstimateSeasonExcludesUnavailableEpisode: a season whose
// members include an episode with no Media row (removed, offline) counts only
// the episodes a build would pack, in item count, duration and every
// quality's bytes (CORE-4173).
func TestOfflinePackEstimateSeasonExcludesUnavailableEpisode(t *testing.T) {
	t.Parallel()
	handler, st, _, svc := newOfflinePackHandlerWith(t, nil)
	svc.SetQualityKbps(func(quality string) (offlinepack.QualityRate, bool) {
		return offlinepack.QualityRate{VideoKbps: 872, AudioKbps: 128}, quality != offlinepack.QualityOriginal
	})
	rows, err := st.VisibleMediaBatch(t.Context(), []store.MediaID{"media-alpha"}, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	library := rows["media-alpha"].LibraryID
	ep1 := importEstimateEpisode(t, st, library, "episode-1", 10_000_000, 600)
	ep2 := importEstimateEpisode(t, st, library, "episode-2", 20_000_000, 1200)
	members := []store.MediaID{ep1, "media-missing-episode", ep2}
	svc.RegisterResolver("season", estimateResolverFunc(func(context.Context, string, store.LibraryFilter) (offlinepack.ResolvedTarget, error) {
		return offlinepack.ResolvedTarget{MediaIDs: members, Label: "Season 1"}, nil
	}))

	got, errs := estimateSeason(t, handler, "season-1")
	if len(errs) != 0 {
		t.Fatalf("offlinePackEstimate errors = %#v", errs)
	}
	if got.ItemCount != 2 || got.DurationSeconds != 1800 {
		t.Fatalf("items/duration = %d/%d, want 2/1800 without the unavailable episode", got.ItemCount, got.DurationSeconds)
	}
	for _, q := range got.Qualities {
		// Every reduced quality here is far above the sources' rate, so each
		// episode is capped at its own source bytes.
		if q.Bytes != 30_000_000 {
			t.Errorf("%s bytes = %d, want 30000000 (the two available episodes)", q.Quality, q.Bytes)
		}
		if q.WillTranscode != (q.Quality != offlinepack.QualityOriginal) {
			t.Errorf("%s willTranscode = %v", q.Quality, q.WillTranscode)
		}
	}
}

// TestOfflinePackEstimateScopesToVisibleLibraries: a caller who cannot see a
// Library gets no estimate for a target held in it, and that Library's items
// never count toward a visible target's totals (CORE-4173).
func TestOfflinePackEstimateScopesToVisibleLibraries(t *testing.T) {
	t.Parallel()
	handler, st, _, svc := newOfflinePackHandlerWith(t, nil)
	svc.SetQualityKbps(func(quality string) (offlinepack.QualityRate, bool) {
		return offlinepack.QualityRate{VideoKbps: 872, AudioKbps: 128}, quality != offlinepack.QualityOriginal
	})
	rows, err := st.VisibleMediaBatch(t.Context(), []store.MediaID{"media-alpha"}, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	visibleLibrary := rows["media-alpha"].LibraryID
	other, err := st.CreateLibrary(t.Context(), "Other", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	seen := importEstimateEpisode(t, st, visibleLibrary, "seen", 10_000_000, 600)
	unseen := importEstimateEpisode(t, st, other.ID, "unseen", 50_000_000, 3000)
	if _, err := st.SetProfileLibraries(t.Context(), "profile-default", []store.LibraryID{visibleLibrary}); err != nil {
		t.Fatal(err)
	}
	svc.RegisterResolver("season", estimateResolverFunc(func(_ context.Context, ref string, _ store.LibraryFilter) (offlinepack.ResolvedTarget, error) {
		switch ref {
		case "mixed":
			return offlinepack.ResolvedTarget{MediaIDs: []store.MediaID{seen, unseen}, Label: "Mixed"}, nil
		case "hidden":
			return offlinepack.ResolvedTarget{MediaIDs: []store.MediaID{unseen}, Label: "Hidden"}, nil
		}
		return offlinepack.ResolvedTarget{}, offlinepack.ErrEmptyTarget
	}))

	got, errs := estimateSeason(t, handler, "mixed")
	if len(errs) != 0 {
		t.Fatalf("mixed errors = %#v", errs)
	}
	if got.ItemCount != 1 || got.DurationSeconds != 600 {
		t.Fatalf("mixed items/duration = %d/%d, want 1/600 (the visible Library only)", got.ItemCount, got.DurationSeconds)
	}
	for _, q := range got.Qualities {
		if q.Bytes != 10_000_000 {
			t.Errorf("mixed %s bytes = %d, want 10000000 without the unseen Library", q.Quality, q.Bytes)
		}
	}

	_, errs = estimateSeason(t, handler, "hidden")
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "no available media") {
		t.Fatalf("hidden errors = %#v, want no available media", errs)
	}
	if strings.Contains(errs[0].Message, "Other") || strings.Contains(errs[0].Message, string(unseen)) {
		t.Fatalf("error %q leaks the hidden Library", errs[0].Message)
	}
}
