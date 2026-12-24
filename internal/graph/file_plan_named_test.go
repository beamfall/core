package graph

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

// The preview the API returns names every file that applying it moves, trashes
// or replaces, and says which of them go to the trash (CORE-5042). Nothing here
// reads the store's own plan, which the user never sees.
func TestFilePlanPreviewNamesEveryFileItChanges(t *testing.T) {
	seeds := 12
	if testing.Short() {
		seeds = 4
	}
	kinds := []string{"fail", "skip", "suffix", "trash-existing", "trash", "move", "rename"}
	for i, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			var changed, trashed int
			for seed := range seeds {
				rng := rand.New(rand.NewPCG(uint64(seed), uint64(i))) //nolint:gosec // repeatable cases, not a secret.
				c, tr := namedFilesCase(t, rng, kind)
				changed, trashed = changed+c, trashed+tr
				if t.Failed() {
					t.Fatalf("seed %d", seed)
				}
			}
			if changed == 0 || (trashed != 0) != strings.HasPrefix(kind, "trash") {
				t.Errorf("%d files changed and %d were trashed in %d cases", changed, trashed, seeds)
			}
		})
	}
}

func namedFilesCase(t *testing.T, rng *rand.Rand, kind string) (changed, trashed int) {
	ctx := t.Context()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	storetest.SetLibraryPlugin(t, dataDir, "library-local", "fixture-files")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	files := 0
	write := func(path string) bool {
		if _, err := os.Lstat(path); err == nil {
			return false
		}
		must(os.MkdirAll(filepath.Dir(path), 0o700))
		files++
		must(os.WriteFile(path, fmt.Appendf(nil, "file %d", files), 0o600))
		return true
	}
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }

	// Two roots, one of them sometimes saved through a link, a Library nested
	// in the first and a folder in it that leads out.
	roots := []string{filepath.Join(base, "one"), filepath.Join(base, "two")}
	inner, outside := filepath.Join(roots[0], "Inner"), filepath.Join(base, "outside")
	for _, dir := range []string{roots[1], inner, outside} {
		must(os.MkdirAll(dir, 0o700))
	}
	must(os.Symlink(outside, filepath.Join(roots[0], "Link")))
	saved := slices.Clone(roots)
	if rng.IntN(3) == 0 {
		saved[1] = filepath.Join(base, "linked")
		must(os.Symlink(roots[1], saved[1]))
	}
	must(st.SetLibraryRoots(ctx, "library-local", saved))
	if _, err := st.CreateLibraryWithRoots(ctx, "Inner", true, "", "profile-default", []string{inner}, ""); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(inner, "A.mp4"))
	write(filepath.Join(outside, "A.mp4"))

	stems := []string{"A", "B", "C", "D"}
	titles := append([]string{"Inner", "Link", ".beamfall-trash"}, stems...)
	folders := []string{"", "in", "Out", "in/deep"}
	var ids, sources []string
	for range 4 + rng.IntN(5) {
		root, folder, stem, title := pick(saved...), pick(folders...), pick(stems...), pick(titles...)
		names := []string{stem}
		if rng.IntN(3) == 0 {
			names = []string{stem + "-pt1", stem + "-pt2"}
		}
		var parts []store.ImportMediaFilePart
		for i, name := range names {
			path := filepath.Join(root, folder, name+".mp4")
			if !write(path) {
				break
			}
			parts = append(parts, store.ImportMediaFilePart{SourceOrdinal: i + 1, File: store.ImportMediaFile{
				LibraryID: "library-local", Path: path, Title: title, Container: "mp4", Codec: "h264",
				Class: store.MediaClassVideo, ContentFingerprint: store.HashMediaFilePath(path), OSHash: path,
			}})
		}
		if len(parts) == 0 {
			continue
		}
		media, _, err := st.ImportMediaFileParts(ctx, parts)
		must(err)
		ids = append(ids, string(media.ID))
		for i, part := range parts {
			sources = append(sources, part.File.Path)
			for _, name := range []string{names[i] + ".srt", names[i] + "-cover.jpg", "group.nfo", "cover.jpg"} {
				if rng.IntN(3) == 0 {
					write(filepath.Join(root, folder, name))
				}
			}
		}
	}
	for range 4 + rng.IntN(4) { // files the catalog does not know, many of them in the way
		write(filepath.Join(pick(roots...), pick("", "in", "Out", "A", "B"), pick(stems...)+pick(".mp4", ".srt")))
	}

	spec := &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
		{Kind: "caption", MatchMode: "stem-dot", Extensions: []string{"srt"}, RenameWithMedia: true},
		{Kind: "artwork", MatchMode: "stem-suffix", Suffixes: []string{"-cover"}, Extensions: []string{"jpg"}, RenameWithMedia: true},
		{Kind: "metadata", MatchMode: "folder-fixed", FixedNames: []string{"group.nfo"}, Extensions: []string{"nfo"}},
		{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"cover"}, Extensions: []string{"jpg"}},
	}}
	registry, err := plugin.NewRegistry([]sdk.Bundle{{
		ID: "fixture-files", Version: "1.0.0", SDKFloor: sdk.Version, SDKCeiling: sdk.Version,
		DisplayName: sdk.LocaleString{"en": "Fixture files"}, MediaLabel: sdk.LocaleString{"en": "Item"}, MediaClasses: []string{"video"},
		Layouts: []sdk.LayoutSpec{{ID: "browse", Role: "browse", Sections: []sdk.SectionSpec{{
			ID: "all", Kind: "grid", Title: sdk.LocaleString{"en": "All"}, ArtworkSlot: "poster", Source: sdk.SourceSpec{Kind: "all-items"},
		}}}},
		FileManagement: spec,
	}})
	must(err)
	openManagerAdminSession(t, st)
	handler := NewHandler(manifest.NewService(st, nil, registry), auth.NewService(st), st, registry)

	some := func(from []string) []string {
		out := slices.DeleteFunc(slices.Clone(from), func(string) bool { return rng.IntN(3) == 0 })
		if len(out) == 0 {
			return from
		}
		return out
	}
	vars := map[string]any{"libraryID": "library-local", "kind": "organize"}
	switch kind {
	case "trash":
		vars["kind"], vars["paths"] = kind, some(sources)
	case "move":
		vars["kind"], vars["paths"], vars["destinationLibraryID"] = kind, some(sources), "library-local"
		vars["destinationFolder"] = filepath.Join(roots[0], "moved")
		must(os.MkdirAll(filepath.Join(roots[0], "moved"), 0o700))
	case "rename":
		source := pick(sources...)
		vars["kind"] = kind
		vars["renames"] = []map[string]any{{"path": source, "name": "New name.mp4"}}
	default:
		vars["mediaIDs"], vars["collisionPolicy"] = ids, kind
		vars["template"] = pick("{title}.{ext}", "Out/{title}.{ext}", "{title}/{title}.{ext}", "{title}/A.{ext}")
	}

	before := filesOnDisk(t, base)
	plan := previewFilePlan(t, handler, vars)
	where := func(path string) string { // the preview may spell a root through its link
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		must(err)
		return filepath.Join(dir, filepath.Base(path))
	}
	var excluded, named, sidecars, toTrash []string
	targets := map[string]string{}
	for _, act := range plan.Actions {
		if act.Conflict || act.Kind == "skip" || rng.IntN(8) == 0 {
			excluded = append(excluded, act.ID)
			continue
		}
		named = append(named, where(act.OldPath))
		for _, path := range act.Sidecars {
			sidecars = append(sidecars, where(path))
		}
		for _, path := range act.TrashedPaths {
			toTrash = append(toTrash, where(path))
		}
		if act.NewPath != "" {
			targets[where(act.OldPath)] = act.NewPath
		}
	}
	named = append(named, sidecars...)
	if len(excluded) == len(plan.Actions) {
		return 0, 0
	}
	if len(slices.Compact(slices.Sorted(slices.Values(toTrash)))) != len(toTrash) {
		t.Errorf("the preview trashes a file twice: %q", toTrash)
	}
	applied := applyFilePlan(t, handler, plan.PlanHash, excluded)

	covers := func(paths []string, path string) bool {
		return slices.ContainsFunc(paths, func(p string) bool { return p == path || strings.HasPrefix(path, p+"/") })
	}
	after := filesOnDisk(t, base)
	now := map[string]string{} // by content
	for path, content := range after {
		now[content] = path
	}
	for path, content := range before {
		at, present := now[content]
		if at == path {
			// A companion stays with a file the user leaves out.
			kept := len(excluded) != 0 && slices.Contains(sidecars, path)
			if covers(toTrash, path) && !kept {
				t.Errorf("%s stayed, but the preview trashes it", path)
			}
			continue
		}
		changed++
		if !covers(named, path) && !covers(toTrash, path) {
			t.Errorf("the preview did not name %s, now %q", path, at)
		}
		if strings.HasPrefix(path, inner+"/") || strings.HasPrefix(path, outside+"/") {
			t.Errorf("%s belongs to another place, now %q", path, at)
		}
		if strings.HasPrefix(at, inner+"/") || strings.HasPrefix(at, outside+"/") {
			t.Errorf("%s left its Library: %s", path, at)
		}
		if !present {
			trashed++
			if !covers(toTrash, path) {
				t.Errorf("the preview did not say that %s goes to the trash", path)
			}
		} else if target := targets[path]; target != "" && where(target) != at {
			t.Errorf("%s went to %s, the preview said %s", path, at, target)
		}
	}
	if len(after)+trashed != len(before) {
		t.Errorf("%d files became %d with %d trashed", len(before), len(after), trashed)
	}
	if t.Failed() {
		t.Logf("before %v\nafter %v\nplan %+v", before, after, plan.Actions)
		return changed, trashed
	}
	if applied.BatchID != "" {
		var undone BatchResultInfo
		execGraph(t, handler, authorizeManager, `mutation($batchID:String!){ undoBatch(batchID:$batchID){ batchID notRestored { path reason } } }`,
			map[string]any{"batchID": applied.BatchID}, "undoBatch", &undone)
		if got := filesOnDisk(t, base); len(undone.NotRestored) != 0 || !maps.Equal(got, before) {
			t.Errorf("after undo files = %v\nwant %v\nnot restored %+v", got, before, undone.NotRestored)
		}
	}
	return changed, trashed
}

// filesOnDisk maps every file below dir to its content, except trashed ones.
func filesOnDisk(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".beamfall-trash" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			raw, err := os.ReadFile(path) //nolint:gosec // the test reads its own temporary folder.
			out[path] = string(raw)
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func previewFilePlan(t *testing.T, handler *Handler, vars map[string]any) FilePlanPreviewInfo {
	t.Helper()
	var plan FilePlanPreviewInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$kind:String!,$mediaIDs:[String!],$paths:[String!],$renames:JSON,$template:String,
			$collisionPolicy:String,$destinationLibraryID:String,$destinationFolder:String){
			filePlanPreview(libraryID:$libraryID,kind:$kind,mediaIDs:$mediaIDs,paths:$paths,renames:$renames,template:$template,
				collisionPolicy:$collisionPolicy,destinationLibraryID:$destinationLibraryID,destinationFolder:$destinationFolder){
				planHash actions { id kind oldPath newPath sidecars trashedPaths conflict conflictReason }
			}
		}`, vars, "filePlanPreview", &plan)
	return plan
}

func applyFilePlan(t *testing.T, handler *Handler, planHash string, excluded []string) FilePlanApplyResultInfo {
	t.Helper()
	var applied FilePlanApplyResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$planHash:String!,$excludedActionIDs:[String!]){
			filePlanApply(libraryID:$libraryID,planHash:$planHash,excludedActionIDs:$excludedActionIDs){ batchID appliedCount }
		}`, map[string]any{"libraryID": "library-local", "planHash": planHash, "excludedActionIDs": excluded}, "filePlanApply", &applied)
	return applied
}
