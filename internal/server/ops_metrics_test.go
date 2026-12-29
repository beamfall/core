package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/beam"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// newTestServerWithMetrics builds a server with the ops observability sources
// wired: the store backs readiness + active sessions + library
// size, the governor backs active transcodes. It hands back the store and
// governor so a test can create live tokens and start transcodes.
func newTestServerWithMetrics(t *testing.T) (*Server, *store.Store, *governor.Governor) {
	t.Helper()
	st := storetest.Open(t)
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	authService := auth.NewServiceWithClock(st, clock)
	manifests := manifest.NewService(st, clock, nil)
	tokens := streamtoken.NewService([]byte("test-token-key"), clock)
	gov := governor.New()
	srv := New(
		manifests,
		playback.NewService(st, tokens, clock),
		beam.NewService(st, authService, clock),
		pairing.NewService(st, clock),
		testServerGraphHandler{Handler: graph.NewHandler(manifests, authService, st, nil)},
		mediahttp.NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil)),
		authService,
		st,
	)
	srv.SetEvents(st)
	srv.SetMetricsSources(st, st, gov, st)
	srv.SetJobQueueSource(st)
	return srv, st, gov
}

// scrapeMetrics parses a Prometheus text-exposition body into name→value,
// keying labelled series by their full "name{labels}" head. It rejects a line
// whose value is not a number, so a malformed scrape fails the test rather than
// silently passing.
func scrapeMetrics(t *testing.T, body string) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := strings.LastIndex(line, " ")
		if sep < 0 {
			t.Fatalf("metrics line %q has no value separator", line)
		}
		name := line[:sep]
		value, err := strconv.ParseFloat(strings.TrimSpace(line[sep+1:]), 64)
		if err != nil {
			t.Fatalf("metrics line %q value not numeric: %v", line, err)
		}
		out[name] = value
	}
	return out
}

// TestMetricsExposesOpsGauges asserts a /metrics scrape parses and carries the
// three ADR-0013 §6 ops gauges. With two live sessions (one of them
// transcoding), one started transcode, and the two-Media development seed, the
// gauges read the expected values.
func TestMetricsExposesOpsGauges(t *testing.T) {
	t.Parallel()
	srv, st, gov := newTestServerWithMetrics(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)

	// Two distinct live playback sessions.
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordStreamToken(ctx, "session-manager", "profile-default", "device-mac", "media-hls", "media-alpha", false, future); err != nil {
		t.Fatal(err)
	}
	// One active realtime transcode in the governor.
	gov.TranscodeStarted()

	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	scrape := scrapeMetrics(t, rec.Body.String())
	for _, name := range []string{"beamfall_sessions_active", "beamfall_transcode_active", "beamfall_library_media_total"} {
		if _, ok := scrape[name]; !ok {
			t.Fatalf("scrape missing gauge %q; body:\n%s", name, rec.Body.String())
		}
	}
	if scrape["beamfall_sessions_active"] != 2 {
		t.Fatalf("beamfall_sessions_active = %v, want 2", scrape["beamfall_sessions_active"])
	}
	if scrape["beamfall_transcode_active"] != 1 {
		t.Fatalf("beamfall_transcode_active = %v, want 1", scrape["beamfall_transcode_active"])
	}
	if scrape["beamfall_library_media_total"] != 2 {
		t.Fatalf("beamfall_library_media_total = %v, want 2 (seed)", scrape["beamfall_library_media_total"])
	}
}

// TestMetricsExposesJobQueueSLIs asserts the ADR-0146 §8 job-queue SLIs: a
// waiting job makes the queue-depth gauge non-zero and the oldest-age gauge
// report a positive age derived from the job's server-clock enqueue time.
func TestMetricsExposesJobQueueSLIs(t *testing.T) {
	t.Parallel()
	srv, st, _ := newTestServerWithMetrics(t)
	ctx := context.Background()

	if _, err := st.EnqueueJob(ctx, store.Job{
		ID:        "job-queue-sli",
		Kind:      "scan",
		Class:     store.JobClassBackground,
		DedupeKey: "queue-sli",
		CreatedAt: time.Now().UTC().Add(-90 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	scrape := scrapeMetrics(t, rec.Body.String())
	if scrape["beamfall_jobs_queue_depth"] < 1 {
		t.Fatalf("beamfall_jobs_queue_depth = %v, want >= 1; body:\n%s", scrape["beamfall_jobs_queue_depth"], rec.Body.String())
	}
	age, ok := scrape["beamfall_jobs_queue_oldest_age_ms"]
	if !ok {
		t.Fatalf("scrape missing beamfall_jobs_queue_oldest_age_ms; body:\n%s", rec.Body.String())
	}
	if age <= 0 {
		t.Fatalf("beamfall_jobs_queue_oldest_age_ms = %v, want > 0 (job enqueued 90s ago)", age)
	}
}

func TestMetricsKeepsOTelLayerDefaultOff(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	srv.SetObservability(observability.New(2))

	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if strings.Contains(rec.Body.String(), "beamfall_observability_") {
		t.Fatalf("disabled OTel metrics leaked into scrape:\n%s", rec.Body.String())
	}
}

func TestMetricsAppendsEnabledOTelScrape(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	controller := observability.New(4)
	if err := controller.SetEnabled(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	srv.SetObservability(controller)

	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "beamfall_sessions_active") {
		t.Fatalf("coarse ADR-0013 metrics missing:\n%s", body)
	}
	if !strings.Contains(body, "beamfall_observability_sessions_active") {
		t.Fatalf("enabled OTel metrics missing:\n%s", body)
	}
	if got := controller.Snapshot(); len(got) == 0 {
		t.Fatal("enabled scrape recorded no ring samples")
	}
}

// decodeHealth unmarshals a /health body into a generic map for field asserts.
func decodeHealth(t *testing.T, body string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("decode /health body %q: %v", body, err)
	}
	return doc
}

// readinessProbe lets a /health test drive the ready/not-ready split without
// closing the real store.
type readinessProbe struct{ err error }

func (p readinessProbe) Ready(context.Context) error { return p.err }

type panickingObservability struct{}

func (panickingObservability) RecordGauge(context.Context, string, int64, map[string]string) error {
	return nil
}

func (panickingObservability) PrometheusText(*http.Request) string {
	panic("metrics source failed")
}

func TestMetricsPanicBeforeResponseCommitReturnsJSONError(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	srv.SetObservability(panickingObservability{})
	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"internal server error"}` {
		t.Fatalf("body = %q, want JSON internal error", got)
	}
}

type stubRelayMetrics struct {
	dialFailures uint64
	capRefusals  uint64
}

func (s stubRelayMetrics) RelayMetrics() (uint64, uint64) {
	return s.dialFailures, s.capRefusals
}

func TestMetricsExposesRelayCounters(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	srv.SetRelayMetricsSource(stubRelayMetrics{dialFailures: 3, capRefusals: 7})

	req := authorizedScrape(t, srv)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	scrape := scrapeMetrics(t, rec.Body.String())
	if scrape["beamfall_relay_backend_dial_failures_total"] != 3 {
		t.Fatalf("beamfall_relay_backend_dial_failures_total = %v, want 3", scrape["beamfall_relay_backend_dial_failures_total"])
	}
	if scrape["beamfall_relay_stream_cap_refusals_total"] != 7 {
		t.Fatalf("beamfall_relay_stream_cap_refusals_total = %v, want 7", scrape["beamfall_relay_stream_cap_refusals_total"])
	}
}

// TestHealthDistinguishesReadyFromLive asserts /health splits liveness from
// readiness: a reachable store is live and ready (200); a store
// reporting not-ready is still live but not ready (503).
func TestHealthDistinguishesReadyFromLive(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	srv.SetBuildMetadata("sha-test", "acceptance", store.AcceptanceSeedVersion)
	srv.SetCapabilities([]string{"conversion", "rename"})

	// Ready store: live + ready, 200.
	readyReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	readyRec := httptest.NewRecorder()
	srv.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("ready status = %d, want %d: %s", readyRec.Code, http.StatusOK, readyRec.Body.String())
	}
	ready := decodeHealth(t, readyRec.Body.String())
	if ready["live"] != true {
		t.Fatalf("ready body live = %v, want true", ready["live"])
	}
	if ready["ready"] != true {
		t.Fatalf("ready body ready = %v, want true", ready["ready"])
	}
	if ready["buildSHA"] != "sha-test" {
		t.Fatalf("ready body buildSHA = %v, want sha-test", ready["buildSHA"])
	}
	if ready["seedProfile"] != "acceptance" {
		t.Fatalf("ready body seedProfile = %v, want acceptance", ready["seedProfile"])
	}
	if ready["seedVersion"] != store.AcceptanceSeedVersion {
		t.Fatalf("ready body seedVersion = %v, want %s", ready["seedVersion"], store.AcceptanceSeedVersion)
	}
	if ids, ok := ready["capabilities"].([]any); !ok || !slices.Equal(ids, []any{"conversion", "rename"}) {
		t.Fatalf("ready body capabilities = %v, want [conversion rename]", ready["capabilities"])
	}

	// Not-ready store: still live, but not ready, 503.
	srv.SetMetricsSources(readinessProbe{err: context.DeadlineExceeded}, nil, nil, nil)
	notReadyReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	notReadyRec := httptest.NewRecorder()
	srv.ServeHTTP(notReadyRec, notReadyReq)
	if notReadyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("not-ready status = %d, want %d", notReadyRec.Code, http.StatusServiceUnavailable)
	}
	notReady := decodeHealth(t, notReadyRec.Body.String())
	if notReady["live"] != true {
		t.Fatalf("not-ready body live = %v, want true (process is up)", notReady["live"])
	}
	if notReady["ready"] != false {
		t.Fatalf("not-ready body ready = %v, want false", notReady["ready"])
	}
	if notReady["status"] != "not_ready" {
		t.Fatalf("not-ready body status = %v, want not_ready", notReady["status"])
	}
	// The reason is a stable code, never the readiness error's text.
	if notReady["reason"] != "store_not_ready" || strings.Contains(notReadyRec.Body.String(), context.DeadlineExceeded.Error()) {
		t.Fatalf("not-ready body reason = %v, want store_not_ready without the error text", notReady["reason"])
	}
	if _, ok := ready["reason"]; ok {
		t.Fatalf("ready body carries reason %v", ready["reason"])
	}

	// Corrupt database (CORE-0483): its own stable reason, and neither the
	// file path nor the restore command leaks onto the public probe.
	corrupt := &store.DatabaseCorruptedError{Name: "catalog", Path: "/secret/db/catalog.db", Detail: "malformed",
		DataDir: "/secret", NewestBackup: "/secret/backups/x/set.bbk", RestoreCommand: "beamfall restore --data-dir /secret"}
	srv.SetMetricsSources(readinessProbe{err: fmt.Errorf("wrapped: %w", corrupt)}, nil, nil, nil)
	corruptRec := httptest.NewRecorder()
	srv.ServeHTTP(corruptRec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if corruptRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("corrupt status = %d, want %d", corruptRec.Code, http.StatusServiceUnavailable)
	}
	if body := decodeHealth(t, corruptRec.Body.String()); body["reason"] != "database_corrupt" || strings.Contains(corruptRec.Body.String(), "/secret") {
		t.Fatalf("corrupt body = %s, want reason database_corrupt without paths", corruptRec.Body.String())
	}
}

func TestHealthReportsBuildIdentity(t *testing.T) {
	oldVersion, oldCommit, oldDate := capabilities.ReleaseVersion, capabilities.ReleaseCommit, capabilities.ReleaseBuildDate
	t.Cleanup(func() {
		capabilities.ReleaseVersion, capabilities.ReleaseCommit, capabilities.ReleaseBuildDate = oldVersion, oldCommit, oldDate
	})
	const version, commit = "v1.2.3", "0123456789abcdef"
	capabilities.ReleaseVersion, capabilities.ReleaseCommit = version, commit

	for _, date := range []string{"2026-11-21T16:24:00Z", ""} {
		name := "stamped"
		if date == "" {
			name = "unknown"
		}
		t.Run(name, func(t *testing.T) {
			capabilities.ReleaseBuildDate = date
			srv := newTestServer(t)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
			}
			body := decodeHealth(t, rec.Body.String())
			if body["version"] != version || body["commit"] != commit {
				t.Fatalf("health version/commit = %v/%v, want %q/%q", body["version"], body["commit"], version, commit)
			}
			if _, isList := body["capabilities"].([]any); !isList {
				t.Fatalf("health capabilities = %T, want the enabled-ID list (shape unchanged)", body["capabilities"])
			}
			got, present := body["buildDate"]
			if date == "" && present || date != "" && got != date {
				t.Fatalf("health buildDate = %v (present %v), want %q (omitted when empty)", got, present, date)
			}
		})
	}
}

// TestHealthReportsNoCapabilitiesAsEmptyList asserts /health serialises an
// empty capability set as [] rather than null, in every build: App Store builds
// enable none, and clients read the field as a list (CORE-4267).
func TestHealthReportsNoCapabilitiesAsEmptyList(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	srv.SetCapabilities(nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	body := decodeHealth(t, rec.Body.String())
	got, isList := body["capabilities"].([]any)
	if !isList || len(got) != 0 {
		t.Fatalf("health capabilities = %#v (%T), want an empty list", body["capabilities"], body["capabilities"])
	}
}

// TestHealthReportsFFmpegPresenceWithoutGatingReadiness asserts /health names
// whether ffmpeg and ffprobe resolve, derives status from ready, and keeps a
// missing FFmpeg from changing readiness or the response status.
func TestHealthReportsFFmpegPresenceWithoutGatingReadiness(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	present := map[string]bool{"ffprobe": true}
	var looked []string
	srv.lookPath = func(name string) (string, error) {
		looked = append(looked, name)
		if present[name] {
			return "/usr/bin/" + name, nil
		}
		return "", exec.ErrNotFound
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d with ffmpeg missing: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := decodeHealth(t, rec.Body.String())
	want := map[string]any{"status": "ok", "ready": true, "ffmpeg": false, "ffprobe": true}
	for key, value := range want {
		if body[key] != value {
			t.Fatalf("health %s = %v, want %v: %v", key, body[key], value, body)
		}
	}
	if strings.Join(looked, ",") != "ffmpeg,ffprobe" {
		t.Fatalf("looked up %v, want ffmpeg then ffprobe", looked)
	}
	if strings.Contains(rec.Body.String(), "/usr/bin/") {
		t.Fatalf("health exposes a binary path: %s", rec.Body.String())
	}
}

// TestHealthAdvertisesScanPreview asserts /health lists the scan-preview
// feature clients probe before enabling a previewed rescan (CORE-1054).
func TestHealthAdvertisesScanPreview(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	body := decodeHealth(t, rec.Body.String())
	features, ok := body["features"].([]any)
	if !ok {
		t.Fatalf("health features = %#v, want a list: %v", body["features"], body)
	}
	for _, feature := range features {
		if feature == "scan-preview" {
			return
		}
	}
	t.Fatalf("health features = %v, want scan-preview", features)
}

// TestHealthAdvertisesLiveReadOnlyWhenWired asserts /health lists
// live-read-v1 only when the live read surface is wired, the live HLS route
// has a handler and FFmpeg resolves (CORE-4128). Every partial composition
// omits it, and advertising never mutates the shared feature list.
func TestHealthAdvertisesLiveReadOnlyWhenWired(t *testing.T) {
	t.Parallel()
	liveHandler := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	cases := []struct {
		name   string
		wired  bool
		tune   bool
		ffmpeg bool
		want   bool
	}{
		{name: "unwired default", want: false},
		{name: "wired without live route", wired: true, ffmpeg: true, want: false},
		{name: "live route without wiring", tune: true, ffmpeg: true, want: false},
		{name: "wired without ffmpeg", wired: true, tune: true, want: false},
		{name: "wired", wired: true, tune: true, ffmpeg: true, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServerWithMetrics(t)
			srv.lookPath = func(name string) (string, error) {
				if name == "ffmpeg" && !tc.ffmpeg {
					return "", exec.ErrNotFound
				}
				return "/usr/bin/" + name, nil
			}
			srv.SetLiveRead(tc.wired)
			if tc.tune {
				srv.SetLiveTune(liveHandler)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			body := decodeHealth(t, rec.Body.String())
			features, ok := body["features"].([]any)
			if !ok {
				t.Fatalf("health features = %#v, want a list: %v", body["features"], body)
			}
			if got := slices.Contains(features, any("live-read-v1")); got != tc.want {
				t.Fatalf("health features = %v, live-read-v1 advertised = %v, want %v", features, got, tc.want)
			}
			if !slices.Contains(features, any("scan-preview")) {
				t.Fatalf("health features = %v, want scan-preview kept", features)
			}
			if slices.Contains(serverFeatures, "live-read-v1") {
				t.Fatalf("serverFeatures = %v, advertising mutated the shared list", serverFeatures)
			}
		})
	}
}
