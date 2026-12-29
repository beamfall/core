package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/sourcehealth"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestLibraryInfoSourceHealth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)

	rootA := t.TempDir()
	rootB := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{rootA, rootB}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}

	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	tracker := sourcehealth.NewTracker(sourcehealth.Options{
		Now: func() time.Time { return now },
	})
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return now }, nil),
		auth.NewService(st),
		st,
		nil,
		Options{SourceHealth: tracker},
	)

	queryLibraries := func(t *testing.T) map[string]json.RawMessage {
		t.Helper()
		const q = `{"query":"query { libraries { id sourceHealth { state lastSuccessAt } } }"}`
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(q))
		authorizeManager(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data struct {
				Libraries []map[string]json.RawMessage `json:"libraries"`
			} `json:"data"`
			Errors []graphError `json:"errors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal libraries: %v", err)
		}
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %#v", resp.Errors)
		}
		for _, lib := range resp.Data.Libraries {
			var id string
			if err := json.Unmarshal(lib["id"], &id); err == nil && id == "library-local" {
				return lib
			}
		}
		t.Fatalf("library-local not found in %#v", resp.Data.Libraries)
		return nil
	}

	// 1. Unknown roots -> sourceHealth is omitted on the wire.
	lib := queryLibraries(t)
	if raw, ok := lib["sourceHealth"]; ok {
		t.Fatalf("unknown sourceHealth present = %s, want omitted", raw)
	}

	// 2. Nil tracker also omits sourceHealth.
	nilTrackerHandler := newTestHandlerWithStore(st)
	nilReq := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(`{"query":"query { libraries { id sourceHealth { state lastSuccessAt } } }"}`))
	authorizeManager(nilReq)
	nilRec := httptest.NewRecorder()
	nilTrackerHandler.ServeHTTP(nilRec, nilReq)
	if bytes.Contains(nilRec.Body.Bytes(), []byte(`"sourceHealth"`)) {
		t.Fatalf("nil tracker response included sourceHealth: %s", nilRec.Body.String())
	}

	// 3. Healthy root -> state "healthy" with RFC3339 UTC lastSuccessAt.
	tracker.Record(rootA, true)
	lib = queryLibraries(t)
	var health LibrarySourceHealthInfo
	if err := json.Unmarshal(lib["sourceHealth"], &health); err != nil {
		t.Fatalf("unmarshal healthy sourceHealth: %v", err)
	}
	if health.State != "healthy" || health.LastSuccessAt != "2026-07-01T12:00:00Z" {
		t.Fatalf("healthy sourceHealth = %+v, want healthy at 2026-07-01T12:00:00Z", health)
	}

	// 4. Never-succeeded root fails while another root is healthy -> notAnswering wins and omits lastSuccessAt.
	now = now.Add(2 * time.Minute)
	tracker.Record(rootB, false)
	lib = queryLibraries(t)
	var rawHealth map[string]json.RawMessage
	if err := json.Unmarshal(lib["sourceHealth"], &rawHealth); err != nil {
		t.Fatalf("unmarshal raw notAnswering: %v", err)
	}
	if err := json.Unmarshal(lib["sourceHealth"], &health); err != nil {
		t.Fatalf("unmarshal notAnswering: %v", err)
	}
	if health.State != "notAnswering" {
		t.Fatalf("multi-root failing state = %q, want notAnswering", health.State)
	}
	if _, hasLast := rawHealth["lastSuccessAt"]; hasLast {
		t.Fatalf("never-succeeded failing root included lastSuccessAt = %s, want omitted", rawHealth["lastSuccessAt"])
	}

	// 5. Previously-healthy root fails -> notAnswering preserves its lastSuccessAt.
	now = now.Add(3 * time.Minute)
	tracker.Record(rootB, true)
	now = now.Add(4 * time.Minute)
	tracker.Record(rootA, false)
	lib = queryLibraries(t)
	if err := json.Unmarshal(lib["sourceHealth"], &health); err != nil {
		t.Fatalf("unmarshal notAnswering with prior success: %v", err)
	}
	if health.State != "notAnswering" || health.LastSuccessAt != "2026-07-01T12:00:00Z" {
		t.Fatalf("notAnswering sourceHealth = %+v, want notAnswering with lastSuccessAt 2026-07-01T12:00:00Z", health)
	}

	// 6. Recovery -> returns to healthy with the new lastSuccessAt.
	now = now.Add(5 * time.Minute)
	tracker.Record(rootA, true)
	lib = queryLibraries(t)
	if err := json.Unmarshal(lib["sourceHealth"], &health); err != nil {
		t.Fatalf("unmarshal recovered sourceHealth: %v", err)
	}
	if health.State != "healthy" || health.LastSuccessAt != "2026-07-01T12:14:00Z" {
		t.Fatalf("recovered sourceHealth = %+v, want healthy at 2026-07-01T12:14:00Z", health)
	}
}

func TestScanLibraryMissingConfiguredRootStartsJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)

	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	// Manual scan naming the missing configured root must enqueue the scan job so
	// HandlerWithSourceHealth and runScanJob can record source health and emit
	// scan-root-unavailable.
	body, err := json.Marshal(map[string]any{
		"query":     `mutation ScanLibrary($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id kind status } }`,
		"variables": map[string]any{"libraryID": "library-local", "root": root},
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
			ScanLibrary JobInfo `json:"scanLibrary"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal scanLibrary: %v", err)
	}
	if len(resp.Errors) != 0 {
		t.Fatalf("scanLibrary errors = %#v", resp.Errors)
	}
	if resp.Data.ScanLibrary.Kind != string(scan.JobKind) || resp.Data.ScanLibrary.Status != "queued" {
		t.Fatalf("scanLibrary = %#v, want queued scan job", resp.Data.ScanLibrary)
	}

	// Non-configured missing paths must still fail containment checks.
	outsideBody, err := json.Marshal(map[string]any{
		"query":     `mutation ScanLibrary($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id } }`,
		"variables": map[string]any{"libraryID": "library-local", "root": outside},
	})
	if err != nil {
		t.Fatal(err)
	}
	outsideReq := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(outsideBody))
	authorizeManager(outsideReq)
	outsideRec := httptest.NewRecorder()
	handler.ServeHTTP(outsideRec, outsideReq)
	var outsideResp struct {
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(outsideRec.Body.Bytes(), &outsideResp); err != nil {
		t.Fatalf("unmarshal outside scanLibrary: %v", err)
	}
	if len(outsideResp.Errors) == 0 {
		t.Fatal("outside missing path succeeded, want error")
	}
}
