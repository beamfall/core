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
	// These tests scan when they mean to. A watched folder starts a scan of its
	// own while a plan moves files, which can import one again at its old path.
	t.Setenv("BEAMFALL_WATCHER_DISABLED", "1")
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

// TestFilmTVFilePlanNumbersParts (CORE-5042): the discs of a film are numbered
// from 1, so a rename, a rescan and a second plan agree.
func TestFilmTVFilePlanNumbersParts(t *testing.T) {
	want := map[string]string{
		"in/Alien (1979) cd1.avi": "Alien (1979)/Alien (1979) - cd1.avi",
		"in/Alien (1979) cd2.avi": "Alien (1979)/Alien (1979) - cd2.avi",
		"in/Heat.1995.cd1.avi":    "Heat (1995)/Heat (1995) - cd1.avi",
		"in/Heat.1995.cd2.avi":    "Heat (1995)/Heat (1995) - cd2.avi",
		"in/Heat.1995.cd3.avi":    "Heat (1995)/Heat (1995) - cd3.avi",
		"in/Inception.2010.mkv":   "Inception (2010)/Inception (2010).mkv",
	}
	addr := filePlanServer(t)
	root := writeFilePlanTree(t, slices.Collect(maps.Keys(want)))
	library := createFilePlanLibrary(t, addr, "films", root)
	plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
	if !maps.Equal(moves, want) || len(skips) != 0 {
		t.Fatalf("plan moves = %#v, skips %v; want %#v", moves, skips, want)
	}
	if applied, _ := applyFilePlan(t, addr, library, plan.PlanHash); applied != len(want) {
		t.Fatalf("applied %d, want %d", applied, len(want))
	}
	scanFilePlanLibrary(t, addr, library)
	if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
		t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
	}

	fresh := filePlanServer(t)
	copied := writeFilePlanTree(t, slices.Collect(maps.Values(want)))
	freshLibrary := createFilePlanLibrary(t, fresh, "films", copied)
	if _, moves, skips := previewFilePlan(t, fresh, freshLibrary, copied, "organize", ""); len(moves)+len(skips) != 0 {
		t.Fatalf("plan of correctly named files = %#v, skips %v; want no changes", moves, skips)
	}
}

// TestFilmTVFilePlanInPlaceKeepsIdentity (CORE-5042): a name that a rescan of
// the same folder would read as something else is not proposed.
func TestFilmTVFilePlanInPlaceKeepsIdentity(t *testing.T) {
	addr := filePlanServer(t)
	unsafe := []string{
		"Downloads/One.Piece.S21E1071.mkv",
		"Downloads/[SubsPlease] Frieren - 05 (1080p) [ABCD1234].mkv",
	}
	root := writeFilePlanTree(t, append([]string{"Downloads/Breaking.Bad.S02E04.mkv", "One Piece/One.Piece.S21E1072.mkv"}, unsafe...))
	library := createFilePlanLibrary(t, addr, "mixed", root)
	template := ""
	for _, preset := range filmtv.Bundle().FileManagement.Presets {
		if preset.Default {
			template = preset.Template[strings.LastIndex(preset.Template, "/")+1:]
		}
	}
	_, moves, skips := previewFilePlan(t, addr, library, root, "rename", template)
	wantMoves := map[string]string{
		"Downloads/Breaking.Bad.S02E04.mkv": "Downloads/Breaking Bad - S02E04.mkv",
		"One Piece/One.Piece.S21E1072.mkv":  "One Piece/One Piece - 1072.mkv",
	}
	if !maps.Equal(moves, wantMoves) || !slices.Equal(skips, unsafe) {
		t.Fatalf("in place = %#v, skips %v; want %#v, %v", moves, skips, wantMoves, unsafe)
	}

	// Under their show's folder the same names read back, so organizing works.
	plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
	if len(moves) != 4 || len(skips) != 0 {
		t.Fatalf("organize = %#v, skips %v; want 4 moves", moves, skips)
	}
	applyFilePlan(t, addr, library, plan.PlanHash)
	scanFilePlanLibrary(t, addr, library)
	if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
		t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
	}
}

// TestFilmTVFilePlanKeepsWhatTheFileSays (CORE-5042): an NFO's air date and a
// title shared by two shows do not change what a file is named for.
func TestFilmTVFilePlanKeepsWhatTheFileSays(t *testing.T) {
	want := map[string]string{
		"One Piece/One Piece - 063.mkv":            "One Piece/Season 01/One Piece - 063.mkv",
		"Synthetic Daily 2024-03-18.mkv":           "Synthetic Daily/Season 2024/Synthetic Daily - 2024-03-18.mkv",
		"BG (1978)/Season 1/BG (1978) S01E01.mkv":  "BG (1978)/Season 01/BG (1978) - S01E01.mkv",
		"BG (2003)/Season 1/BG (2003) S01E01.mkv":  "BG (2003)/Season 01/BG (2003) - S01E01.mkv",
		"Plain/Season 01/Plain - S01E01 extra.mkv": "Plain/Season 01/Plain - S01E01 - extra.mkv",
	}
	addr := filePlanServer(t)
	root := writeFilePlanTree(t, append(slices.Collect(maps.Keys(want)), "Named/Season 01/Named - S01E01.mkv"))
	for name, aired := range map[string]string{
		"One Piece/One Piece - 063":           "2001-02-21",
		"Synthetic Daily 2024-03-18":          "2024-03-17",
		"Named/Season 01/Named - S01E01":      "2011-04-17",
		"BG (2003)/Season 1/BG (2003) S01E01": "2004-10-18",
	} {
		nfo := "<episodedetails><aired>" + aired + "</aired></episodedetails>"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)+".nfo"), []byte(nfo), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	library := createFilePlanLibrary(t, addr, "mixed", root)
	plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
	if !maps.Equal(moves, want) || len(skips) != 0 {
		t.Fatalf("plan moves = %#v, skips %v; want %#v", moves, skips, want)
	}
	applyFilePlan(t, addr, library, plan.PlanHash)
	scanFilePlanLibrary(t, addr, library)
	if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
		t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
	}
}

// TestFilmTVFilePlanCarriesFolderFiles (CORE-5042): a film's poster and nfo go
// with it, and a show's nfo stays in the show folder when its episodes move
// into season folders.
func TestFilmTVFilePlanCarriesFolderFiles(t *testing.T) {
	addr := filePlanServer(t)
	root := writeFilePlanTree(t, []string{
		"old/Inception.2010.mkv", "old/Inception.2010.srt", "old/movie.nfo", "old/poster.jpg",
		"Show Name/Show.Name.S01E01.mkv", "Show Name/Show.Name.S02E01.mkv", "Show Name/tvshow.nfo",
	})
	library := createFilePlanLibrary(t, addr, "mixed", root)
	plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
	if len(moves) != 3 || len(skips) != 0 {
		t.Fatalf("plan moves = %#v, skips %v; want three moves", moves, skips)
	}
	applyFilePlan(t, addr, library, plan.PlanHash)
	want := []string{
		"Inception (2010)/Inception (2010).mkv", "Inception (2010)/Inception (2010).srt",
		"Inception (2010)/movie.nfo", "Inception (2010)/poster.jpg",
		"Show Name/Season 01/Show Name - S01E01.mkv", "Show Name/Season 02/Show Name - S02E01.mkv", "Show Name/tvshow.nfo",
	}
	if got := libraryFiles(t, root); !slices.Equal(got, want) {
		t.Fatalf("files = %q, want %q", got, want)
	}
	if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
		t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
	}
}

// TestFilmTVFilePlanLeavesShowFiles (CORE-5042): what describes a show or a
// season never goes with an episode, even the only one in the folder. The plan
// lists such files when the folder keeps nothing they describe, and undo
// restores every file.
func TestFilmTVFilePlanLeavesShowFiles(t *testing.T) {
	addr := filePlanServer(t)
	for name, tc := range map[string]struct {
		folder string
		files  []string
		listed bool
	}{
		"into a season folder": {"Show Name", []string{"tvshow.nfo", "poster.jpg"}, false},
		"to another folder": {"old rip", []string{
			"tvshow.nfo", "season.nfo", "poster.jpg", "fanart.jpg", "cover.png", "folder.jpg", "backdrop.jpg",
			"thumb.jpg", "landscape.jpg", "banner.jpg", "clearart.png", "disc.png",
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			episode := tc.folder + "/Show.Name.S01E01"
			before := []string{episode + ".mkv", episode + ".srt", episode + "-thumb.jpg"}
			want := []string{
				"Show Name/Season 01/Show Name - S01E01.mkv", "Show Name/Season 01/Show Name - S01E01.srt",
				"Show Name/Season 01/Show Name - S01E01-thumb.jpg",
			}
			var left []string
			for _, file := range tc.files {
				left = append(left, tc.folder+"/"+file)
			}
			before, want = append(before, left...), append(want, left...)
			slices.Sort(before)
			slices.Sort(want)
			slices.Sort(left)
			if !tc.listed {
				left = nil
			}
			root := writeFilePlanTree(t, before)
			library := createFilePlanLibrary(t, addr, "tvshows", root)

			plan, moves, skips := previewFilePlan(t, addr, library, root, "organize", "")
			if len(moves) != 1 || !slices.Equal(skips, left) {
				t.Fatalf("plan moves = %#v, skips %q; want one move and %q", moves, skips, left)
			}
			var result struct{ BatchID string }
			filePlanGraphQL(t, addr, `mutation($libraryID:String!,$planHash:String!){
				filePlanApply(libraryID:$libraryID,planHash:$planHash){ batchID } }`,
				map[string]any{"libraryID": library, "planHash": plan.PlanHash}, "filePlanApply", &result)
			if got := libraryFiles(t, root); !slices.Equal(got, want) {
				t.Fatalf("files = %q, want %q", got, want)
			}
			if _, moves, skips := previewFilePlan(t, addr, library, root, "organize", ""); len(moves)+len(skips) != 0 {
				t.Fatalf("second plan = %#v, skips %v; want no changes", moves, skips)
			}
			var undone struct{ BatchID string }
			filePlanGraphQL(t, addr, `mutation($batchID:String!){ undoBatch(batchID:$batchID){ batchID } }`,
				map[string]any{"batchID": result.BatchID}, "undoBatch", &undone)
			if got := libraryFiles(t, root); !slices.Equal(got, before) {
				t.Fatalf("files after undo = %q, want %q", got, before)
			}
			for _, file := range before {
				if got, err := os.ReadFile(filepath.Join(root, file)); err != nil || string(got) != file { //nolint:gosec // the test reads its own temporary folder.
					t.Errorf("%s holds %q after undo, %v", file, got, err)
				}
			}
		})
	}
}
