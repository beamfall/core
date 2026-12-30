package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/sourcehealth"
	"github.com/beamfall/core/internal/store"
)

func TestAppSourceHealthScanStartAndRecovery(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)

	origTracker := newSourceHealthTracker
	defer func() { newSourceHealthTracker = origTracker }()
	newSourceHealthTracker = func() *sourcehealth.Tracker {
		return sourcehealth.NewTracker(sourcehealth.Options{
			Now:         func() time.Time { return now },
			BaseBackoff: 30 * time.Second,
			MaxBackoff:  5 * time.Minute,
		})
	}

	cfg := migratedTestConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := beamfall.Close(); err != nil {
			t.Error(err)
		}
	})

	if err := beamfall.store.SetSessionAdminUntil(ctx, "session-manager", time.Now().Add(time.Hour).UTC()); err != nil {
		t.Fatalf("SetSessionAdminUntil: %v", err)
	}

	root := t.TempDir()
	if err := beamfall.store.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	now = time.Now().UTC().Truncate(time.Second).Add(10 * time.Second)

	postGraph := func(t *testing.T, query string, variables map[string]any) []byte {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"query":     query,
			"variables": variables,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Beamfall-Session", "session-manager")
		req.Header.Set("X-Beamfall-Device", "device-mac")
		req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
		rec := httptest.NewRecorder()
		beamfall.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("graphql status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	readLocalSourceHealth := func(t *testing.T) *graph.LibrarySourceHealthInfo {
		t.Helper()
		raw := postGraph(t, `query { libraries { id sourceHealth { state lastSuccessAt } } }`, nil)
		var resp struct {
			Data struct {
				Libraries []graph.LibraryInfo `json:"libraries"`
			} `json:"data"`
			Errors []json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal libraries: %v", err)
		}
		if len(resp.Errors) != 0 {
			t.Fatalf("libraries errors = %s", raw)
		}
		for _, lib := range resp.Data.Libraries {
			if lib.ID == "library-local" {
				return lib.SourceHealth
			}
		}
		t.Fatal("library-local missing from libraries response")
		return nil
	}

	startScan := func(t *testing.T) graph.JobInfo {
		t.Helper()
		raw := postGraph(t,
			`mutation Scan($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id status } }`,
			map[string]any{"libraryID": "library-local", "root": root},
		)
		var resp struct {
			Data struct {
				ScanLibrary graph.JobInfo `json:"scanLibrary"`
			} `json:"data"`
			Errors []json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal scanLibrary: %v", err)
		}
		if len(resp.Errors) != 0 {
			t.Fatalf("scanLibrary errors = %s", raw)
		}
		return resp.Data.ScanLibrary
	}

	// 1. Before any scan, sourceHealth is omitted.
	if got := readLocalSourceHealth(t); got != nil {
		t.Fatalf("initial sourceHealth = %+v, want nil", got)
	}

	// 2. Manual scan of a readable root succeeds and sets healthy + lastSuccessAt.
	firstJob := startScan(t)
	if _, err := beamfall.jobs.RunOne(ctx, nil, now); err != nil {
		t.Fatalf("RunOne healthy scan: %v", err)
	}
	// Drain post-scan follow-up sweeps so later RunOne checks observe only scan jobs.
	for {
		if _, err := beamfall.jobs.RunOne(ctx, nil, now); errors.Is(err, jobs.ErrNoRunnable) {
			break
		} else if err != nil {
			t.Fatalf("drain post-scan jobs: %v", err)
		}
	}
	gotJob, err := beamfall.store.Job(ctx, store.JobID(firstJob.ID))
	if err != nil {
		t.Fatalf("Job(%s): %v", firstJob.ID, err)
	}
	if gotJob.Status != store.JobStatusCompleted {
		t.Fatalf("first scan status = %q, want completed", gotJob.Status)
	}
	health := readLocalSourceHealth(t)
	if health == nil || health.State != "healthy" || health.LastSuccessAt != now.Format(time.RFC3339) {
		t.Fatalf("healthy sourceHealth = %+v, want healthy at %s", health, now.Format(time.RFC3339))
	}
	firstSuccessAt := now.Format(time.RFC3339)

	// 3. Remove root and run another scan -> fails with scan-root-unavailable and
	// marks sourceHealth notAnswering while preserving lastSuccessAt.
	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	now = now.Add(time.Minute)
	failJob := startScan(t)
	if _, err := beamfall.jobs.RunOne(ctx, nil, now); err != nil {
		t.Fatalf("RunOne failing scan: %v", err)
	}
	gotFail, err := beamfall.store.Job(ctx, store.JobID(failJob.ID))
	if err != nil {
		t.Fatalf("Job(%s): %v", failJob.ID, err)
	}
	if gotFail.Status != store.JobStatusFailed {
		t.Fatalf("failing scan status = %q, want failed", gotFail.Status)
	}
	events, err := beamfall.store.ListJobEvents(ctx, store.JobID(failJob.ID))
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	var sawUnavailable bool
	for _, ev := range events {
		if ev.Type == scan.ScanRootUnavailableEvent {
			sawUnavailable = true
		}
	}
	if !sawUnavailable {
		t.Fatalf("failing scan events = %#v, want %s", events, scan.ScanRootUnavailableEvent)
	}
	health = readLocalSourceHealth(t)
	if health == nil || health.State != "notAnswering" || health.LastSuccessAt != firstSuccessAt {
		t.Fatalf("failing sourceHealth = %+v, want notAnswering with lastSuccessAt %s", health, firstSuccessAt)
	}

	// 4. An immediate retry during the 30s backoff window yields with RunAfter == NextRetry.
	now = now.Add(5 * time.Second)
	backoffJob := startScan(t)
	if _, err := beamfall.jobs.RunOne(ctx, nil, now); err != nil {
		t.Fatalf("RunOne backoff scan: %v", err)
	}
	gotYielded, err := beamfall.store.Job(ctx, store.JobID(backoffJob.ID))
	if err != nil {
		t.Fatalf("Job(%s): %v", backoffJob.ID, err)
	}
	wantRunAfter := beamfall.sourceHealth.Status(root).NextRetry
	if gotYielded.Status != store.JobStatusYielded || !gotYielded.RunAfter.Equal(wantRunAfter) {
		t.Fatalf("backoff job = status %q runAfter %v, want yielded until %v", gotYielded.Status, gotYielded.RunAfter, wantRunAfter)
	}

	// Before NextRetry, RunOne sees no runnable job.
	if _, err := beamfall.jobs.RunOne(ctx, nil, now.Add(10*time.Second)); !errors.Is(err, jobs.ErrNoRunnable) {
		t.Fatalf("RunOne before NextRetry = %v, want ErrNoRunnable", err)
	}

	// 5. Restore root and advance clock past NextRetry -> yielded scan runs and recovers.
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	now = wantRunAfter.Add(time.Second)
	if _, err := beamfall.jobs.RunOne(ctx, nil, now); err != nil {
		t.Fatalf("RunOne recovery scan: %v", err)
	}
	gotRecovered, err := beamfall.store.Job(ctx, store.JobID(backoffJob.ID))
	if err != nil {
		t.Fatalf("Job(%s): %v", backoffJob.ID, err)
	}
	if gotRecovered.Status != store.JobStatusCompleted {
		t.Fatalf("recovered job status = %q, want completed", gotRecovered.Status)
	}
	health = readLocalSourceHealth(t)
	if health == nil || health.State != "healthy" || health.LastSuccessAt != now.Format(time.RFC3339) {
		t.Fatalf("recovered sourceHealth = %+v, want healthy at %s", health, now.Format(time.RFC3339))
	}
}
