package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store/storetest"
)

// nfoIDEngine returns two candidates and records which one is looked up.
type nfoIDEngine struct {
	lookedUp *string
}

func (nfoIDEngine) Search(_ context.Context, _ plugin.ScraperSpec, _ string, _ ...scrape.Variables) ([]scrape.Result, error) {
	return []scrape.Result{
		{ID: "603", Fields: map[string]any{"title": "The Matrix"}},
		{ID: "604", Fields: map[string]any{"title": "The Matrix Reloaded"}},
	}, nil
}

func (e nfoIDEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, _ ...scrape.Variables) (scrape.Result, error) {
	*e.lookedUp = id
	return scrape.Result{ID: id, Fields: map[string]any{"title": "The Matrix Reloaded"}}, nil
}

func (nfoIDEngine) ResolveID(_ context.Context, _ plugin.ScraperSpec, _, id string, _ ...scrape.Variables) (string, error) {
	return id, nil
}

// TestScanIdentifierPassesNFOProviderIDs (CORE-0395): the scan adapter hands
// the parser's sidecar NFO provider IDs to identification, so the NFO's ID
// picks its candidate over the better-scored first result.
func TestScanIdentifierPassesNFOProviderIDs(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	clip := filepath.Join(root, "The Matrix.mp4")
	if err := os.WriteFile(clip, []byte("fixture bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(clip, old, old); err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Films", false, "film", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	bundle := singleBundle{
		ID:           "film",
		MediaClasses: []string{"video"},
		Scrapers: []plugin.ScraperSpec{{
			ID: "tmdb-movie", Kind: "http-json", SearchTemplate: "/search?q={query}", CandidateIDPath: "id",
			ImpliedMediaFields: map[string]string{"class": "movie"},
		}},
	}
	var lookedUp string
	service := identify.NewService(nfoIDEngine{lookedUp: &lookedUp}, bundle, st)
	service.SetAutoStores(st, st)
	service.RegisterScorer("film", alwaysMatchScorer{}, 0.5)
	service.BindCandidateIDScheme("film", "tmdb-movie", "tmdb")
	parsers := map[string]scanpkg.FilenameParser{
		"film": fixtureFilenameParser{parsed: scanpkg.ParsedMedia{
			Title: "The Matrix", Class: "movie",
			ProviderIDs: map[string]string{"tmdb": "604"}, HintSource: "nfo",
		}},
	}
	if _, err := scanpkg.Scan(ctx, st, nil, nil, parsers, nil, &scanIdentifier{service: service},
		scanpkg.Request{LibraryID: library.ID, Root: root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if lookedUp != "604" {
		t.Fatalf("looked up %q, want the NFO's 604", lookedUp)
	}
}
