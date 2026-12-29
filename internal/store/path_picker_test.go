package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPathPickerAllowedRootsRejectBlocklistOnOpen(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), migratedDataDir(t), Options{AllowedRoots: []string{"/etc"}})
	if !errors.Is(err, ValidationError("path is blocklisted")) {
		t.Fatalf("Open err = %v, want blocklisted validation", err)
	}
}

func TestPathPickerAddRootPersistsCanonicalRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := migratedDataDir(t)
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "media-link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	canonicalRoot, err := canonicalExistingPath(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.AddPathPickerRoot(ctx, link)
	if err != nil {
		t.Fatalf("AddPathPickerRoot: %v", err)
	}
	if added.Path != canonicalRoot {
		t.Fatalf("added.Path = %q, want canonical %q", added.Path, canonicalRoot)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	picker, err := reopened.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot})
	if err != nil {
		t.Fatalf("PathPicker: %v", err)
	}
	if !pathPickerRootContains(picker.Roots, canonicalRoot) {
		t.Fatalf("roots = %#v, want persisted %q", picker.Roots, canonicalRoot)
	}
}

func TestPathPickerAddRootRejectsSwapBeforeOpenRoot(t *testing.T) {
	ctx := context.Background()
	dataDir := migratedDataDir(t)
	root := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	canonicalRoot, err := canonicalExistingPath(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	oldOpenRoot := pathPickerOpenRoot
	pathPickerOpenRoot = func(name string) (*os.Root, error) {
		if name == canonicalRoot {
			if err := os.RemoveAll(canonicalRoot); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(canonicalRoot, []byte("not a directory"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return oldOpenRoot(name)
	}
	t.Cleanup(func() { pathPickerOpenRoot = oldOpenRoot })

	if _, err := st.AddPathPickerRoot(ctx, root); err == nil {
		t.Fatal("AddPathPickerRoot succeeded after root was swapped before open")
	}
	picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot})
	if err != nil {
		t.Fatalf("PathPicker: %v", err)
	}
	if pathPickerRootContains(picker.Roots, canonicalRoot) {
		t.Fatalf("roots = %#v, swapped root was persisted", picker.Roots)
	}
}

func TestPathPickerAddRootRejectsDirectorySwapBeforeOpenRoot(t *testing.T) {
	ctx := context.Background()
	dataDir := migratedDataDir(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "media")
	replacement := filepath.Join(parent, "replacement")
	for _, dir := range []string{root, replacement} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	canonicalRoot, err := canonicalExistingPath(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, dataDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	oldOpenRoot := pathPickerOpenRoot
	pathPickerOpenRoot = func(name string) (*os.Root, error) {
		if name == canonicalRoot {
			if err := os.RemoveAll(canonicalRoot); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, canonicalRoot); err != nil {
				t.Fatal(err)
			}
		}
		return oldOpenRoot(name)
	}
	t.Cleanup(func() { pathPickerOpenRoot = oldOpenRoot })

	if _, err := st.AddPathPickerRoot(ctx, root); !errors.Is(err, ValidationError("folder changed while adding root")) {
		t.Fatalf("AddPathPickerRoot err = %v, want folder changed validation", err)
	}
	picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot})
	if err != nil {
		t.Fatalf("PathPicker: %v", err)
	}
	if pathPickerRootContains(picker.Roots, canonicalRoot) {
		t.Fatalf("roots = %#v, swapped root was persisted", picker.Roots)
	}
}

func pathPickerRootContains(roots []PathPickerRoot, path string) bool {
	for _, root := range roots {
		if root.Path == path {
			return true
		}
	}
	return false
}

func TestPathPickerRoleEligibilityAndPreview(t *testing.T) {
	// Not parallel: the preview has a real 75 ms deadline.
	ctx := context.Background()
	base := t.TempDir()
	libraryRoot := filepath.Join(base, "library")
	sibling := filepath.Join(base, "incoming")
	if err := os.MkdirAll(libraryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < pathPickerMaxPreview+1; i++ {
		if err := os.WriteFile(filepath.Join(libraryRoot, "clip-"+string(rune('a'+i))+".mp4"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetLibraryRoots(ctx, "library-local", []string{libraryRoot}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	inside, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleIncomingFolder, LibraryID: "library-local", Path: libraryRoot, Depth: 1})
	if err != nil {
		t.Fatalf("inside PathPicker: %v", err)
	}
	if len(inside.Entries) != 1 || !inside.Entries[0].Selectable || inside.Entries[0].MediaCount != pathPickerMaxPreview+1 || !inside.Entries[0].Truncated {
		t.Fatalf("inside entry = %#v", inside.Entries)
	}
	if got := len(inside.Entries[0].SampleNames); got != pathPickerMaxPreview {
		t.Fatalf("sample count = %d, want %d", got, pathPickerMaxPreview)
	}
	outside, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleIncomingFolder, LibraryID: "library-local", Path: sibling, Depth: 0})
	if err != nil {
		t.Fatalf("outside PathPicker: %v", err)
	}
	if len(outside.Entries) != 1 || outside.Entries[0].Selectable || outside.Entries[0].ReasonCode != "not-inside-library-root" {
		t.Fatalf("outside entry = %#v, want not-inside-library-root", outside.Entries)
	}
	for _, role := range []string{PathRoleLibraryRoot, PathRoleDownloadDestination, PathRoleBackupDestination} {
		picker, err := st.PathPicker(ctx, PathPickerRequest{Role: role, Path: sibling, Depth: 0})
		if err != nil {
			t.Fatalf("%s PathPicker: %v", role, err)
		}
		if len(picker.Entries) != 1 || !picker.Entries[0].Selectable || picker.Entries[0].ReasonCode != "" {
			t.Fatalf("%s entry = %#v, want selectable without role-specific rejection", role, picker.Entries)
		}
	}
}

func TestPathPickerLibraryRootRefusesFoldersOverlappingAnotherLibrary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()
	tv := filepath.Join(base, "tv")
	season := filepath.Join(tv, "season1")
	free := filepath.Join(base, "music")
	for _, dir := range []string{season, free} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetLibraryRoots(ctx, "library-local", []string{tv}); err != nil {
		t.Fatal(err)
	}
	canonicalBase, err := canonicalExistingPath(base)
	if err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"equal": tv, "parent": base, "child": season} {
		picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: path, Depth: 1})
		if err != nil {
			t.Fatalf("%s PathPicker: %v", name, err)
		}
		if len(picker.Entries) != 1 || picker.Entries[0].Selectable || picker.Entries[0].ReasonCode != "overlaps-library-root" {
			t.Fatalf("%s entry = %#v, want unselectable with overlaps-library-root", name, picker.Entries)
		}
	}
	// The parent's children are judged one by one: the other Library's folder
	// is refused, a free sibling stays selectable.
	parent, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: canonicalBase, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{}
	selectable := map[string]bool{}
	for _, child := range parent.Entries[0].Children {
		reasons[child.Name], selectable[child.Name] = child.ReasonCode, child.Selectable
	}
	if selectable["tv"] || reasons["tv"] != "overlaps-library-root" || !selectable["music"] || reasons["music"] != "" {
		t.Fatalf("children selectable=%v reasons=%v, want tv refused and music selectable", selectable, reasons)
	}
	// Other roles keep browsing library folders.
	picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleBackupDestination, Path: tv, Depth: 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(picker.Entries) != 1 || !picker.Entries[0].Selectable {
		t.Fatalf("backupDestination entry = %#v, want selectable", picker.Entries)
	}
}

func TestPathPickerHidesDotChildrenButBrowsesDotPathDirectly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()
	for _, dir := range []string{"Films", ".Trash-99", ".cache", managedFileTrashDir} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, ".hidden.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: base, Depth: 1})
	if err != nil {
		t.Fatalf("PathPicker: %v", err)
	}
	if len(picker.Entries) != 1 {
		t.Fatalf("entries = %#v", picker.Entries)
	}
	var names []string
	for _, child := range picker.Entries[0].Children {
		names = append(names, child.Name)
	}
	if len(names) != 1 || names[0] != "Films" {
		t.Fatalf("children = %v, want only Films", names)
	}
	direct, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: filepath.Join(base, ".cache"), Depth: 0})
	if err != nil {
		t.Fatalf("direct dot PathPicker: %v", err)
	}
	if len(direct.Entries) != 1 || direct.Entries[0].Name != ".cache" || !direct.Entries[0].Selectable {
		t.Fatalf("direct dot entry = %#v, want a selectable .cache", direct.Entries)
	}
}

func TestPathPickerAppStoreSuppressesDownloadNamedRoots(t *testing.T) {
	ctx := context.Background()
	oldGOOS, oldVolumesRoot := pathPickerGOOS, pathPickerVolumesRoot
	t.Cleanup(func() {
		pathPickerGOOS = oldGOOS
		pathPickerVolumesRoot = oldVolumesRoot
	})
	pathPickerGOOS = "darwin"
	pathPickerVolumesRoot = t.TempDir()
	goodRoot := filepath.Join(pathPickerVolumesRoot, "Media Vault")
	downloadRoot := filepath.Join(pathPickerVolumesRoot, "TIDAL-Downloader-NG")
	if err := os.MkdirAll(goodRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	canonicalGoodRoot, err := canonicalExistingPath(goodRoot)
	if err != nil {
		t.Fatal(err)
	}
	canonicalDownloadRoot, err := canonicalExistingPath(downloadRoot)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	normal, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot})
	if err != nil {
		t.Fatalf("normal PathPicker: %v", err)
	}
	if !pathPickerRootContains(normal.Roots, canonicalDownloadRoot) {
		t.Fatalf("normal roots = %#v, want download-named mount visible outside App Store mode", normal.Roots)
	}
	appStore, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, DistributionClass: "appStore"})
	if err != nil {
		t.Fatalf("appStore PathPicker: %v", err)
	}
	if pathPickerRootContains(appStore.Roots, canonicalDownloadRoot) {
		t.Fatalf("appStore roots = %#v, want download-named mount suppressed", appStore.Roots)
	}
	if !pathPickerRootContains(appStore.Roots, canonicalGoodRoot) {
		t.Fatalf("appStore roots = %#v, want unrelated mount retained", appStore.Roots)
	}
	for _, role := range appStore.Roles {
		if role == PathRoleDownloadDestination {
			t.Fatalf("appStore roles = %#v, want downloadDestination suppressed", appStore.Roles)
		}
	}
}

func TestPathPickerPreviewTimeoutTruncates(t *testing.T) {
	oldReadDir, oldTimeout := pathPickerReadDir, pathPickerPreviewTimeoutDuration
	block := make(chan struct{})
	done := make(chan struct{})
	pathPickerReadDir = func(string) ([]os.DirEntry, error) {
		defer close(done)
		<-block
		return nil, nil
	}
	pathPickerPreviewTimeoutDuration = time.Nanosecond
	t.Cleanup(func() {
		close(block)
		<-done
		pathPickerReadDir = oldReadDir
		pathPickerPreviewTimeoutDuration = oldTimeout
	})

	count, samples, truncated := previewPathPickerFolder(context.Background(), t.TempDir())
	if count != 0 || len(samples) != 0 || !truncated {
		t.Fatalf("preview = count %d samples %#v truncated %v, want timeout truncation", count, samples, truncated)
	}
}

func TestPathPickerRuntimeDetection(t *testing.T) {
	oldDocker, oldPodman, oldCgroup := pathPickerDockerEnv, pathPickerPodmanEnv, pathPickerCgroupPath
	t.Cleanup(func() {
		pathPickerDockerEnv, pathPickerPodmanEnv, pathPickerCgroupPath = oldDocker, oldPodman, oldCgroup
	})
	dir := t.TempDir()
	pathPickerDockerEnv = filepath.Join(dir, "missing-docker")
	pathPickerPodmanEnv = filepath.Join(dir, "missing-podman")
	pathPickerCgroupPath = filepath.Join(dir, "cgroup")
	if err := os.WriteFile(pathPickerCgroupPath, []byte("0::/kubepods.slice"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectPathPickerRuntime(); got != PathPickerRuntimeContainer {
		t.Fatalf("runtime = %q, want container", got)
	}
}

func TestPathPickerListsLinkedFoldersWithoutReadingThem(t *testing.T) {
	ctx := context.Background()
	// Keep the host's own volumes out of the roots: a boot volume link there
	// resolves to "/" and would put every path inside a root.
	oldGOOS, oldVolumesRoot := pathPickerGOOS, pathPickerVolumesRoot
	t.Cleanup(func() {
		pathPickerGOOS = oldGOOS
		pathPickerVolumesRoot = oldVolumesRoot
	})
	pathPickerGOOS = "darwin"
	pathPickerVolumesRoot = t.TempDir()
	base := t.TempDir()
	media := filepath.Join(base, "media")
	inside := filepath.Join(base, "elsewhere")
	outside := t.TempDir()
	for _, dir := range []string{media, inside} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{inside, outside} {
		if err := os.WriteFile(filepath.Join(dir, "clip.mp4"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(media, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"linked-inside": inside, "linked-outside": outside, "linked-file": filepath.Join(media, "notes.txt")}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(media, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: media, Depth: 1})
	if err != nil {
		t.Fatalf("PathPicker: %v", err)
	}
	if len(picker.Entries) != 1 {
		t.Fatalf("entries = %#v", picker.Entries)
	}
	kinds := map[string]PathPickerEntry{}
	for _, child := range picker.Entries[0].Children {
		kinds[child.Name] = child
	}
	for _, name := range []string{"linked-inside", "linked-outside"} {
		child, ok := kinds[name]
		if !ok || child.Kind != "folder" {
			t.Fatalf("%s = %#v, want a folder", name, child)
		}
		if child.MediaCount != 0 || len(child.SampleNames) != 0 || len(child.Children) != 0 {
			t.Fatalf("%s was read through the link: %#v", name, child)
		}
	}
	if kinds["linked-file"].Kind != "file" {
		t.Fatalf("linked-file = %#v, want a file", kinds["linked-file"])
	}
	opened, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: filepath.Join(media, "linked-inside"), Depth: 1})
	if err != nil {
		t.Fatalf("open linked-inside: %v", err)
	}
	if len(opened.Entries) != 1 || opened.Entries[0].MediaCount != 1 || opened.Entries[0].ReasonCode != "" {
		t.Fatalf("linked-inside opened as %#v", opened.Entries)
	}
	refused, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, Path: filepath.Join(media, "linked-outside"), Depth: 1})
	if err != nil {
		t.Fatalf("open linked-outside: %v", err)
	}
	if len(refused.Entries) != 1 || refused.Entries[0].Selectable || refused.Entries[0].ReasonCode != "outside-roots" || refused.Entries[0].MediaCount != 0 {
		t.Fatalf("linked-outside opened as %#v, want outside-roots", refused.Entries)
	}
}

func TestPathPickerLibraryRootIgnoresEditedLibrarysOwnRoots(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()
	tv := filepath.Join(base, "tv")
	season := filepath.Join(tv, "season1")
	if err := os.MkdirAll(season, 0o750); err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetLibraryRoots(ctx, "library-local", []string{tv}); err != nil {
		t.Fatal(err)
	}
	// Editing library-local replaces its roots, so its own folder never blocks.
	for name, path := range map[string]string{"equal": tv, "child": season} {
		picker, err := st.PathPicker(ctx, PathPickerRequest{Role: PathRoleLibraryRoot, LibraryID: "library-local", Path: path, Depth: 1})
		if err != nil {
			t.Fatalf("%s PathPicker: %v", name, err)
		}
		if len(picker.Entries) != 1 || !picker.Entries[0].Selectable || picker.Entries[0].ReasonCode != "" {
			t.Fatalf("%s entry = %#v, want selectable for the edited library", name, picker.Entries)
		}
	}
}
