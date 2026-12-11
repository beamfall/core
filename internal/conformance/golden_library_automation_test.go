package conformance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/beam"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/server"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// goldenLibraryAutomationDir holds the producer-owned request/response corpus
// for the Library Automation Contract (docs/api/library-automation.md). Each
// case is one file naming the request and pinning the response, so an
// integrator reads the profile's exact wire shapes without running a server.
const goldenLibraryAutomationDir = "testdata/library-automation"

type libraryAutomationGolden struct {
	Request  libraryAutomationGoldenRequest `json:"request"`
	Response libraryAutomationGoldenReply   `json:"response"`
}

type libraryAutomationGoldenRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type libraryAutomationGoldenReply struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// TestGoldenLibraryAutomation drives the Library Automation Contract routes
// over the real HTTP stack against a fixed catalog: a container identifier
// with two members (one later trashed), one member in a Library the caller
// cannot see, and a leaf identifier. Media IDs come from the store's
// fingerprint derivation, so the corpus is deterministic.
// Regenerate with BEAMFALL_UPDATE_GOLDEN=1 go test ./internal/conformance -run TestGoldenLibraryAutomation.
func TestGoldenLibraryAutomation(t *testing.T) {
	srv, st := newV1ContractServer(t)
	ctx := t.Context()
	srv.SetV1ProviderSchemes(map[string][]store.MetadataScraper{
		"example.db": {{PluginID: "plugin.conformance", ScraperID: "by-id"}},
	})
	importMedia := func(library store.LibraryID, path, fingerprint string) store.MediaID {
		t.Helper()
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID:          library,
			Path:               path,
			Title:              "Automation " + filepath.Base(path),
			Container:          "mkv",
			Codec:              "h264",
			ContentFingerprint: fingerprint,
			OSHash:             fingerprint,
		})
		if err != nil {
			t.Fatalf("ImportMediaFile(%s): %v", path, err)
		}
		return media.ID
	}
	first := importMedia("library-local", "/media/local/automation/part-1.mkv", "lac1-conformance-fingerprint")
	second := importMedia("library-local", "/media/local/automation/part-2.mkv", "lac2-conformance-fingerprint")
	hidden := importMedia("library-archive", "/media/archive/automation/part-3.mkv", "lac3-conformance-fingerprint")
	for _, id := range []store.MediaID{first, second, hidden} {
		if err := st.SetMediaMetadataProvenance(ctx, id, "plugin.conformance", "by-id", "container-9"); err != nil {
			t.Fatalf("SetMediaMetadataProvenance: %v", err)
		}
	}
	if err := st.AddMediaExternalID(ctx, first, "example.db", "item-7"); err != nil {
		t.Fatalf("AddMediaExternalID: %v", err)
	}
	_, key, err := st.CreateScopedAPIKey(ctx, "automation", []store.APIScope{store.ScopeReadCatalog}, "profile-managed", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}

	cases := []struct {
		name string
		path string
		// before runs ahead of the request, for the trash cases.
		before func()
	}{
		{name: "lookup-external-id", path: "/v1/media?scheme=example.db&value=item-7"},
		{name: "lookup-path", path: "/v1/lookup/path?path=/media/local/automation/part-1.mkv"},
		{name: "lookup-path-hidden", path: "/v1/lookup/path?path=/media/archive/automation/part-3.mkv"},
		{name: "lookup-path-relative", path: "/v1/lookup/path?path=automation/part-1.mkv"},
		{name: "availability-leaf", path: "/v1/availability?scheme=example.db&value=item-7"},
		{name: "availability-container", path: "/v1/availability?scheme=example.db&value=container-9"},
		{name: "availability-container-partial", path: "/v1/availability?scheme=example.db&value=container-9", before: func() {
			if err := st.TrashMedia(ctx, second, store.LibraryFilter{AllLibraries: true, Revealed: true}); err != nil {
				t.Fatalf("TrashMedia: %v", err)
			}
		}},
		{name: "availability-trashed", path: "/v1/availability?mediaID=" + string(second)},
		{name: "availability-hidden", path: "/v1/availability?mediaID=" + string(hidden)},
		{name: "availability-ambiguous", path: "/v1/availability?scheme=example.db&value=item-7&mediaID=" + string(first)},
	}
	update := os.Getenv("BEAMFALL_UPDATE_GOLDEN") == "1"
	if update {
		if err := os.MkdirAll(goldenLibraryAutomationDir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range cases {
		if tc.before != nil {
			tc.before()
		}
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		var body bytes.Buffer
		if err := json.Compact(&body, rec.Body.Bytes()); err != nil {
			t.Fatalf("%s: response is not JSON (%v): %q", tc.name, err, rec.Body.String())
		}
		live := libraryAutomationGolden{
			Request:  libraryAutomationGoldenRequest{Method: http.MethodGet, Path: tc.path},
			Response: libraryAutomationGoldenReply{Status: rec.Code, Body: body.Bytes()},
		}
		// Keep the request path readable: no & for its ampersands.
		var encoded bytes.Buffer
		enc := json.NewEncoder(&encoded)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(live); err != nil {
			t.Fatal(err)
		}
		pretty := encoded.Bytes()
		path := filepath.Join(goldenLibraryAutomationDir, tc.name+".golden.json")
		if update {
			if err := os.WriteFile(path, pretty, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		committed, err := os.ReadFile(path) // #nosec G304 -- fixed corpus directory and case-table names
		if err != nil {
			t.Fatalf("golden %s missing (%v) — generate with BEAMFALL_UPDATE_GOLDEN=1", path, err)
		}
		if !bytes.Equal(committed, pretty) {
			t.Fatalf("%s drifted from the committed golden.\n"+
				"If intentional: BEAMFALL_UPDATE_GOLDEN=1 go test ./internal/conformance -run TestGoldenLibraryAutomation, "+
				"then record the change in docs/api/library-automation.md.\nlive:\n%s", path, pretty)
		}
	}
	if update {
		t.Logf("library automation corpus updated: %s", goldenLibraryAutomationDir)
		return
	}
	entries, err := os.ReadDir(goldenLibraryAutomationDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(cases) {
		t.Fatalf("%s holds %d files, want the %d corpus cases — remove stale goldens", goldenLibraryAutomationDir, len(entries), len(cases))
	}
}

// newV1ContractServer composes the real HTTP stack with the /v1 catalog
// store wired, on fixed clocks, over a fresh migrated store.
func newV1ContractServer(t *testing.T) (*server.Server, *store.Store) {
	t.Helper()
	st := storetest.Open(t)
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	authService := auth.NewServiceWithClock(st, clock)
	manifests := manifest.NewService(st, clock, nil)
	tokens := streamtoken.NewService([]byte("12345678901234567890123456789012"), clock)
	srv := server.New(
		manifests,
		playback.NewService(st, tokens, clock),
		beam.NewService(st, authService, clock),
		pairing.NewService(st, clock),
		graph.NewHandler(manifests, authService, st, nil),
		mediahttp.NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil)),
		authService,
		st,
	)
	srv.SetV1Store(st)
	return srv, st
}
