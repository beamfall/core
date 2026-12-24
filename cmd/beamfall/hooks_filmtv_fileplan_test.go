package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/config"
	filmtv "github.com/beamfall/plugin-filmtv"
)

// filePlanServer boots a server with the real Film & TV plugin, less its
// scrapers so that nothing leaves the machine.
func filePlanServer(t *testing.T) string {
	t.Helper()
	// The development seed designates an owner, whose session may add Libraries.
	env := map[string]string{
		"BEAMFALL_ADDR":         "127.0.0.1:0",
		"BEAMFALL_DATA_DIR":     t.TempDir(),
		"BEAMFALL_DISCOVERY":    "false",
		"BEAMFALL_SEED_PROFILE": "development",
	}
	cfg, err := config.Load(nil, func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.Discovery.Enabled = false
	bundles := firstPartyBundles()
	for i := range bundles {
		if bundles[i].ID == filmtv.PluginID {
			bundles[i].Scrapers = nil
		}
	}
	server, err := app.New(context.Background(), cfg, discardLogger(), bundles, firstPartyHooks())
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- server.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runErr:
			if err != nil {
				t.Errorf("Run returned error: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Error("Run did not stop within 20s")
		}
	})
	addrCtx, addrCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer addrCancel()
	addr := server.Addr(addrCtx)
	if addr == "" {
		t.Fatal("server did not bind a listener")
	}
	var admin struct{ Active bool }
	filePlanGraphQL(t, addr, `mutation($password:String!){ verifyAdminSession(password:$password,createFirst:true){ active } }`,
		map[string]any{"password": "file-plan-test-password"}, "verifyAdminSession", &admin)
	return addr
}

func filePlanGraphQL(t *testing.T, addr, query string, variables map[string]any, field string, out any) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Data   map[string]json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	// The seeded manager Device, which may apply file plans.
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/graphql", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Beamfall-Session", "session-manager")
	req.Header.Set("X-Beamfall-Device", "device-mac")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
	req.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&resp); err != nil {
		t.Fatalf("%s: status %d: %v", field, response.StatusCode, err)
	}
	if len(resp.Errors) != 0 {
		t.Fatalf("%s: %+v", field, resp.Errors)
	}
	if err := json.Unmarshal(resp.Data[field], out); err != nil {
		t.Fatalf("%s: %v", field, err)
	}
}

func scanFilePlanLibrary(t *testing.T, addr, libraryID string) {
	t.Helper()
	var job struct{ ID, Status string }
	filePlanGraphQL(t, addr, `mutation($libraryID:String!){ scanLibrary(libraryID:$libraryID){ id status } }`,
		map[string]any{"libraryID": libraryID}, "scanLibrary", &job)
	deadline := time.Now().Add(60 * time.Second)
	for job.Status != "completed" {
		if job.Status == "failed" || job.Status == "canceled" || time.Now().After(deadline) {
			t.Fatalf("scan job = %+v", job)
		}
		time.Sleep(20 * time.Millisecond)
		filePlanGraphQL(t, addr, `query($id:String!){ job(id:$id){ id status } }`,
			map[string]any{"id": job.ID}, "job", &job)
	}
}

func createFilePlanLibrary(t *testing.T, addr, scope, root string) string {
	t.Helper()
	var library struct{ ID string }
	filePlanGraphQL(t, addr, `mutation($title:String!,$pluginID:String,$familyScope:String,$roots:[String!]){
		createLibrary(title:$title,pluginID:$pluginID,familyScope:$familyScope,roots:$roots){ id } }`,
		map[string]any{"title": "Plan " + scope, "pluginID": "filmtv", "familyScope": scope, "roots": []string{root}},
		"createLibrary", &library)
	scanFilePlanLibrary(t, addr, library.ID)
	return library.ID
}

type filePlan struct {
	PlanHash     string
	HasConflicts bool
	Actions      []struct{ MediaID, Kind, OldPath, NewPath, ConflictReason string }
}

// previewFilePlan returns the plan and its moves and skips, relative to root.
func previewFilePlan(t *testing.T, addr, libraryID, root, kind, template string) (filePlan, map[string]string, []string) {
	t.Helper()
	variables := map[string]any{"libraryID": libraryID, "kind": kind}
	if template != "" {
		variables["template"] = template
	}
	var plan filePlan
	filePlanGraphQL(t, addr, `query($libraryID:String!,$kind:String!,$template:String){
		filePlanPreview(libraryID:$libraryID,kind:$kind,template:$template){
			planHash hasConflicts actions{ mediaID kind oldPath newPath conflictReason } } }`,
		variables, "filePlanPreview", &plan)
	moves, skips := map[string]string{}, []string{}
	relative := func(path string) string {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(rel)
	}
	for _, action := range plan.Actions {
		if action.Kind == "skip" {
			if action.OldPath != action.NewPath || action.ConflictReason == "" {
				t.Errorf("skip action = %+v, want its own path and a reason", action)
			}
			skips = append(skips, relative(action.OldPath))
			continue
		}
		moves[relative(action.OldPath)] = relative(action.NewPath)
	}
	slices.Sort(skips)
	if plan.HasConflicts {
		t.Fatalf("plan has conflicts: %+v", plan.Actions)
	}
	return plan, moves, skips
}

func applyFilePlan(t *testing.T, addr, libraryID, hash string) (applied, skipped int) {
	t.Helper()
	var result struct{ AppliedCount, SkippedCount int }
	filePlanGraphQL(t, addr, `mutation($libraryID:String!,$planHash:String!){
		filePlanApply(libraryID:$libraryID,planHash:$planHash){ appliedCount skippedCount } }`,
		map[string]any{"libraryID": libraryID, "planHash": hash}, "filePlanApply", &result)
	return result.AppliedCount, result.SkippedCount
}

func libraryFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

func writeFilePlanTree(t *testing.T, files []string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		// Distinct content keeps each file its own fingerprint.
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		// The scan leaves a just-written file for a later pass.
		settled := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, settled, settled); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestFilmTVFilePlanRenamesAndRescans (CORE-5042): scan, plan, apply and
// rescan with the default preset leave every film and episode named for what it
// is, and a second plan proposes nothing, on the same Library and on a fresh
// scan of the renamed tree.
func TestFilmTVFilePlanRenamesAndRescans(t *testing.T) {
	episodes := map[string]string{
		"in/Breaking.Bad.S02E03.Bit.by.a.Dead.Bee.mkv": "Breaking Bad/Season 02/Breaking Bad - S02E03 - Bit by a Dead Bee.mkv",
		"in/Breaking.Bad.S02E04.mkv":                   "Breaking Bad/Season 02/Breaking Bad - S02E04.mkv",
		"in/Show.Name.S01E01-E02.mkv":                  "Show Name/Season 01/Show Name - S01E01-E02.mkv",
		"in/Show.Name.S00E01.Pilot.mkv":                "Show Name/Season 00/Show Name - S00E01 - Pilot.mkv",
		"in/Synthetic Daily 2024-03-18.mkv":            "Synthetic Daily/Season 2024/Synthetic Daily - 2024-03-18.mkv",
		"One Piece/One Piece - 012.mkv":                "One Piece/Season 01/One Piece - 012.mkv",
	}
	mixed := maps.Clone(episodes)
	mixed["in/Inception.2010.mkv"] = "Inception (2010)/Inception (2010).mkv"

	for scope, want := range map[string]map[string]string{"mixed": mixed, "tvshows": episodes} {
		t.Run(scope, func(t *testing.T) {
			addr := filePlanServer(t)
			root := writeFilePlanTree(t, slices.Collect(maps.Keys(want)))
			library := createFilePlanLibrary(t, addr, scope, root)

			plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
			if !maps.Equal(moves, want) || len(skips) != 0 {
				t.Fatalf("plan moves = %#v, skips %v; want %#v", moves, skips, want)
			}
			if applied, skipped := applyFilePlan(t, addr, library, plan.PlanHash); applied != len(want) || skipped != 0 {
				t.Fatalf("apply = %d applied, %d skipped; want %d, 0", applied, skipped, len(want))
			}
			renamed := slices.Sorted(maps.Values(want))
			if got := libraryFiles(t, root); !slices.Equal(got, renamed) {
				t.Fatalf("files = %q, want %q", got, renamed)
			}

			scanFilePlanLibrary(t, addr, library)
			if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
				t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
			}

			fresh := filePlanServer(t)
			copied := writeFilePlanTree(t, renamed)
			freshLibrary := createFilePlanLibrary(t, fresh, scope, copied)
			if _, moves, skips := previewFilePlan(t, fresh, freshLibrary, copied, "organize", ""); len(moves)+len(skips) != 0 {
				t.Fatalf("plan after a fresh scan = %#v, skips %v; want no changes", moves, skips)
			}
		})
	}
}

// TestFilmTVFilePlanSkipsAndRenamesInPlace (CORE-5042): a chosen TV preset
// leaves films and dated episodes alone and says so, and a rename in place
// keeps each file in its folder.
func TestFilmTVFilePlanSkipsAndRenamesInPlace(t *testing.T) {
	addr := filePlanServer(t)
	root := writeFilePlanTree(t, []string{
		"in/Inception.2010.mkv", "in/Synthetic Daily 2024-03-18.mkv",
		"in/Breaking.Bad.S02E04.mkv", "One Piece/One Piece - 012.mkv",
	})
	library := createFilePlanLibrary(t, addr, "mixed", root)

	// The default preset's file name, as the web client sends it for a rename
	// in place.
	var libraries []struct {
		ID                 string
		FileManagementSpec struct {
			Presets []struct{ ID, Template string }
		}
	}
	filePlanGraphQL(t, addr, `query{ libraries{ id fileManagementSpec{ presets{ id template } } } }`,
		nil, "libraries", &libraries)
	var template string
	for _, candidate := range libraries {
		if candidate.ID == library {
			template = candidate.FileManagementSpec.Presets[0].Template
		}
	}
	_, moves, skips := previewFilePlan(t, addr, library, root, "rename", template[strings.LastIndex(template, "/")+1:])
	wantInPlace := map[string]string{
		"in/Inception.2010.mkv":             "in/Inception (2010).mkv",
		"in/Synthetic Daily 2024-03-18.mkv": "in/Synthetic Daily - 2024-03-18.mkv",
		"in/Breaking.Bad.S02E04.mkv":        "in/Breaking Bad - S02E04.mkv",
		// The absolute episode already has its name.
	}
	if !maps.Equal(moves, wantInPlace) || len(skips) != 0 {
		t.Fatalf("in place = %#v, skips %v; want %#v", moves, skips, wantInPlace)
	}

	var policy struct{ LibraryID string }
	filePlanGraphQL(t, addr, `mutation($libraryID:String!){
		setFileManagementPolicy(libraryID:$libraryID,defaultPresetID:"tv-clean"){ libraryID } }`,
		map[string]any{"libraryID": library}, "setFileManagementPolicy", &policy)
	plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
	wantMoves := map[string]string{
		"in/Breaking.Bad.S02E04.mkv":    "Breaking Bad/Season 02/Breaking Bad - S02E04.mkv",
		"One Piece/One Piece - 012.mkv": "One Piece/Season 01/One Piece - 012.mkv",
	}
	wantSkips := []string{"in/Inception.2010.mkv", "in/Synthetic Daily 2024-03-18.mkv"}
	if !maps.Equal(moves, wantMoves) || !slices.Equal(skips, wantSkips) {
		t.Fatalf("tv-clean = %#v, skips %v; want %#v, %v", moves, skips, wantMoves, wantSkips)
	}
	if applied, skipped := applyFilePlan(t, addr, library, plan.PlanHash); applied != 2 || skipped != 2 {
		t.Fatalf("apply = %d applied, %d skipped; want 2, 2", applied, skipped)
	}
	// Nothing but skips is left: applying it changes nothing.
	scanFilePlanLibrary(t, addr, library)
	plan, moves, skips = previewFilePlan(t, addr, library, root, "organize", "")
	if len(moves) != 0 || !slices.Equal(skips, wantSkips) {
		t.Fatalf("second plan = %#v, skips %v; want only %v", moves, skips, wantSkips)
	}
	if applied, skipped := applyFilePlan(t, addr, library, plan.PlanHash); applied != 0 || skipped != 2 {
		t.Fatalf("skip-only apply = %d applied, %d skipped; want 0, 2", applied, skipped)
	}
	for _, name := range wantSkips {
		if !slices.Contains(libraryFiles(t, root), name) {
			t.Errorf("skipped file %q moved", name)
		}
	}
}
