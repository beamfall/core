package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/server"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// uploadTestParser reads "Title (Year) S01E02.ext" names; it stands in for a
// plugin's filename parser.
type uploadTestParser struct{}

var uploadTestName = regexp.MustCompile(`^(.+?) \((\d{4})\)(?: S(\d+)E(\d+))?\.\w+$`)

func (uploadTestParser) Parse(path string, _ scanpkg.ParseProbe) (scanpkg.ParsedMedia, bool) {
	m := uploadTestName.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return scanpkg.ParsedMedia{}, false
	}
	year, _ := strconv.Atoi(m[2])
	index, _ := strconv.Atoi(m[4])
	sequence := ""
	if m[3] != "" {
		sequence = strconv.Itoa(mustAtoi(m[3]))
	}
	return scanpkg.ParsedMedia{Title: m[1], Year: year, Sequence: sequence, Index: index}, true
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func TestMediaUploadPlannerProposesParsedAssignments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	libraries, err := st.Libraries(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	pluginID := ""
	for _, library := range libraries {
		if library.ID == "library-local" && library.PluginID != nil {
			pluginID = *library.PluginID
		}
	}
	if err := st.RegisterEntityKindPolicies(ctx, []store.EntityKindPolicy{{Kind: "widget", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{ID: "entity-harbor", LibraryID: "library-local", Kind: "widget", Title: "Harbor Lights"}); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(canonical, "Harbor Lights (2004)", "Harbor Lights (2004).mkv")
	if err := os.MkdirAll(filepath.Dir(existing), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	var enqueued []store.Job
	planner := &mediaUploadPlanner{
		st:      st,
		parsers: map[string]scanpkg.FilenameParser{pluginID: uploadTestParser{}},
		enqueue: func(_ context.Context, job store.Job) (store.Job, error) {
			enqueued = append(enqueued, job)
			job.Status = store.JobStatusQueued
			return job, nil
		},
		now: func() time.Time { return time.Unix(0, 0).UTC() },
	}
	proposals, err := planner.ProposeMediaUploads(ctx, filter, "library-local", []store.MediaUpload{
		{ID: "u1", FileName: "Harbor Lights (2004).mkv"},
		{ID: "u2", FileName: "Unknown Thing (1999).mkv"},
		{ID: "u3", FileName: "notes.txt", RelativeDir: "Extras"},
	})
	if err != nil {
		t.Fatalf("ProposeMediaUploads: %v", err)
	}
	if len(proposals) != 3 {
		t.Fatalf("proposals = %+v", proposals)
	}
	matched := proposals[0]
	if matched.Target == nil || matched.Target.EntityID != "entity-harbor" || matched.Target.KindLabel != "widget" {
		t.Fatalf("matched target = %+v", matched.Target)
	}
	if matched.Destination != filepath.Dir(existing) || !matched.Conflict {
		t.Fatalf("matched destination = %q conflict=%v", matched.Destination, matched.Conflict)
	}
	if matched.Rescan == nil || matched.Rescan.Title != "Harbor Lights" {
		t.Fatalf("rescan = %+v", matched.Rescan)
	}
	unmatched := proposals[1]
	if unmatched.Target != nil || unmatched.Parsed == nil || unmatched.Destination != filepath.Join(canonical, "Unknown Thing (1999)") || unmatched.Conflict {
		t.Fatalf("unmatched = %+v", unmatched)
	}
	if proposals[2].Parsed != nil || proposals[2].Destination != filepath.Join(canonical, "Extras") {
		t.Fatalf("unparsed = %+v", proposals[2])
	}

	targets, err := planner.SearchMediaUploadTargets(ctx, filter, "library-local", "harb")
	if err != nil || len(targets) != 1 || targets[0].Destination != filepath.Join(canonical, "Harbor Lights") {
		t.Fatalf("targets = %+v, %v", targets, err)
	}
	if err := planner.MediaUploadCommitted(ctx, "library-local", canonical); err != nil || len(enqueued) != 1 {
		t.Fatalf("committed: %v, jobs %d", err, len(enqueued))
	}
	if _, err := planner.ProposeMediaUploads(ctx, store.LibraryFilter{}, "library-local", nil); err == nil {
		t.Fatal("invisible library proposed")
	}
}

func TestMediaUploadDestinationHelpers(t *testing.T) {
	t.Parallel()
	if got := mediaUploadFolderName(" a/b\\c. "); got != "a-b-c" {
		t.Fatalf("folder name = %q", got)
	}
	sep := string(filepath.Separator)
	dirs := []string{sep + "r" + sep + "Show" + sep + "S1", sep + "r" + sep + "Show" + sep + "S2"}
	if got := commonMediaUploadDir(dirs); got != sep+"r"+sep+"Show" {
		t.Fatalf("common = %q", got)
	}
	got := proposeMediaUploadDestination(sep+"r", "", &server.MediaUploadParse{Title: "T", Year: 2000}, nil)
	if got != filepath.Join(sep+"r", "T (2000)") {
		t.Fatalf("destination = %q", got)
	}
}

func TestMediaUploadPlannerMatchesSameTitleByYear(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	const libraryID = "library-local"
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityKindPolicies(ctx, []store.EntityKindPolicy{{Kind: "widget", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	for _, year := range []int{1999, 2004} {
		id := store.EntityID("entity-harbor-" + strconv.Itoa(year))
		if err := st.UpsertEntity(ctx, store.Entity{ID: id, LibraryID: libraryID, Kind: "widget", Title: "Harbor Lights"}); err != nil {
			t.Fatal(err)
		}
		member, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: libraryID, Path: filepath.Join(root, string(id), "part.mkv"),
			Title: "Harbor Lights", Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
			ContentFingerprint: string(id), Year: year,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: id, Name: "holds", ToMediaID: member.ID}); err != nil {
			t.Fatal(err)
		}
	}
	filter := store.LibraryFilter{AllLibraries: true}
	planner := &mediaUploadPlanner{st: st}
	library, err := planner.library(ctx, filter, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	target, err := planner.matchTarget(ctx, library, &server.MediaUploadParse{Title: "Harbor Lights", Year: 2004, Sequence: "1"})
	if err != nil || target == nil || target.EntityID != "entity-harbor-2004" || target.Year != 2004 {
		t.Fatalf("target = %+v, %v", target, err)
	}
}

// A Library rooted at a filesystem or drive root holds every path under it,
// and two folders beneath such a root share it as their common folder.
func TestMediaUploadFilesystemRoot(t *testing.T) {
	t.Parallel()
	sep := string(filepath.Separator)
	root := filepath.VolumeName(t.TempDir()) + sep
	library := mediaUploadLibrary{root: root, roots: []string{root}}
	if !library.within(root) || !library.within(filepath.Join(root, "Show", "S1")) {
		t.Fatalf("paths under root %q not within the Library", root)
	}
	dirs := []string{filepath.Join(root, "Show"), filepath.Join(root, "Other")}
	if got := commonMediaUploadDir(dirs); got != root {
		t.Fatalf("common = %q, want %q", got, root)
	}
}

func TestSmartUploadDestinationPlannerMoviesTVAndFolders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	const libraryID = "library-local"
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pluginID := "demo"
	lib, err := st.CreateLibrary(ctx, "Video", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	const testLibID = ""
	_ = testLibID
	if err := st.SetLibraryRoots(ctx, lib.ID, []string{root}); err != nil {
		t.Fatal(err)
	}
	reg, err := plugin.NewRegistry([]plugin.Bundle{{
		ID:          plugin.ID(pluginID),
		Version:     "0.1.0",
		SDKFloor:    "0.1.0",
		SDKCeiling:  "0.99.0",
		DisplayName: plugin.L("Demo"),
		MediaLabel:  plugin.L("Item"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		EntityKinds: []plugin.EntityKind{
			{Name: "series", Archetype: "container", DisplayName: plugin.L("Series")},
			{
				Name:        "season",
				Archetype:   "container",
				DisplayName: plugin.L("Season"),
				Relations:   []plugin.RelationSpec{{Name: "season_of", ToKind: "series", Cardinality: "one"}},
			},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	targetPhotos := filepath.Join(root, "Photos")
	if err := os.MkdirAll(filepath.Join(root, "Inception (2010)"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Inception (2010)", "Inception (2010).mkv"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(targetPhotos, 0o750); err != nil {
		t.Fatal(err)
	}

	filter := store.LibraryFilter{AllLibraries: true}
	planner := &mediaUploadPlanner{st: st, plugins: reg}
	plans, err := planner.PlanMediaUploads(ctx, filter, lib.ID, "", "auto", []server.MediaUploadPlanInput{
		{ClientID: "c1", FileName: "Inception (2010).mkv"},
		{ClientID: "c2", FileName: "Severance.S02E03.mkv", RelativeDir: "Severance/Season 02"},
		{ClientID: "c3", FileName: "Dune.2021.1080p.mkv"},
		{ClientID: "c4", FileName: "IMG_1024.jpg", RelativeDir: "Trip"},
	})
	if err != nil {
		t.Fatalf("PlanMediaUploads auto: %v", err)
	}
	if len(plans) != 4 {
		t.Fatalf("plans len = %d", len(plans))
	}
	if plans[0].Destination != filepath.Join(root, "Inception (2010)") || plans[0].PlacementKind != "title-year" || !plans[0].Conflict {
		t.Fatalf("movie collision plan = %+v", plans[0])
	}
	if plans[1].Destination != filepath.Join(root, "Severance", "Season 02") || plans[1].PlacementKind != "sequence" || plans[1].Conflict {
		t.Fatalf("tv season plan = %+v", plans[1])
	}
	if plans[2].Destination != filepath.Join(root, "Dune (2021)") || plans[2].PlacementKind != "title-year" {
		t.Fatalf("movie dot-year plan = %+v", plans[2])
	}
	if plans[3].Destination != filepath.Join(root, "Trip") || plans[3].PlacementKind != "folder" {
		t.Fatalf("photo folder plan = %+v", plans[3])
	}

	folderPlans, err := planner.PlanMediaUploads(ctx, filter, lib.ID, targetPhotos, "folder", []server.MediaUploadPlanInput{
		{ClientID: "p1", FileName: "IMG_1025.jpg", RelativeDir: "Summer"},
	})
	if err != nil || folderPlans[0].Destination != filepath.Join(targetPhotos, "Summer") || folderPlans[0].PlacementKind != "folder" {
		t.Fatalf("direct-to-folder plan = %+v, %v", folderPlans, err)
	}

	// Path traversal targetFolder must fail closed.
	if _, err := planner.PlanMediaUploads(ctx, filter, lib.ID, t.TempDir(), "folder", []server.MediaUploadPlanInput{
		{ClientID: "bad", FileName: "x.jpg"},
	}); err == nil {
		t.Fatal("expected refusal for outside targetFolder")
	}
}
