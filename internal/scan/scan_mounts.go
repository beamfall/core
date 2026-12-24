package scan

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/beamfall/core/internal/store"
)

// A Library can span drives mounted at or below its folders, and a drive that
// is away must not turn its files missing (CORE-5048). So a scan records the
// mount point of each file before cataloguing it, and the missing pass asks
// every recorded mount what became of it (settleMount). Device numbers only
// locate a mount point at one moment: a reboot changes them and another drive
// can take one over, so only placeFiles compares them across scans, once.

// folderDevice and folderFilesystem are how the mount rules read the file
// system. Tests replace them to mount a folder without privileges.
var (
	folderDevice = func(dir string) (int64, error) {
		info, err := os.Stat(dir)
		if err != nil {
			return 0, err
		}
		return fileIdentityOf(info).Device, nil
	}
	folderFilesystem = filesystemID
)

// scanFolder is a folder's device and the mount point its filesystem starts
// at; "" is the top of the tree, which cannot be unmounted.
type scanFolder struct {
	device int64
	mount  string
}

// scanMounts holds the Library's recorded mounts for one scan.
type scanMounts struct {
	// folders caches the walk's lookups; only the walk goroutine uses it.
	folders map[string]scanFolder

	mu       sync.Mutex
	recorded map[string]store.ScanMount
	// kept holds the mounts whose files the walk kept (keepAbsentMount).
	kept map[string]bool
}

// folder finds the mount point of dir: the nearest folder at or above it whose
// device differs from its parent's.
func (m *scanMounts) folder(dir string) (scanFolder, error) {
	if cached, ok := m.folders[dir]; ok {
		return cached, nil
	}
	device, err := folderDevice(dir)
	if err != nil {
		return scanFolder{}, err
	}
	found := scanFolder{device: device}
	// A parent the process may not stat (a sandbox) is where the search ends.
	if parent := filepath.Dir(dir); parent != dir {
		if above, err := m.folder(parent); err == nil {
			found.mount = above.mount
			if above.device != device {
				found.mount = dir
			}
		}
	}
	m.folders[dir] = found
	return found, nil
}

// nearestMount returns the closest of mounts at or above path, "" for none.
func nearestMount(mounts map[string]store.ScanMount, path string) string {
	for len(mounts) > 0 {
		if _, ok := mounts[path]; ok {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	return ""
}

func pathAtOrUnder(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, rootPrefix(dir))
}

// loadMounts reads the Library's recorded mounts. When no scan has recorded
// any, it first places the files already catalogued.
func (s *scanWalkState) loadMounts() error {
	s.mounts = &scanMounts{folders: map[string]scanFolder{}, kept: map[string]bool{}}
	recorded, err := s.st.LibraryScanMounts(s.ctx, s.req.LibraryID)
	if err != nil {
		return err
	}
	if recorded != nil {
		s.mounts.recorded = recorded
		return nil
	}
	files, err := s.catalogedFiles()
	if err != nil {
		return err
	}
	placed, err := placeFiles(s.ctx, s.st, s.req.LibraryID, files, s.req.Root)
	if err != nil {
		return err
	}
	return s.updateMounts(func(mounts map[string]store.ScanMount) {
		if len(mounts) == 0 {
			maps.Copy(mounts, placed)
		}
	})
}

// updateMounts changes the stored mounts and this scan's view of them.
func (s *scanWalkState) updateMounts(update func(mounts map[string]store.ScanMount)) error {
	recorded, err := s.st.UpdateLibraryScanMounts(s.ctx, s.req.LibraryID, update)
	if err != nil {
		return err
	}
	s.mounts.mu.Lock()
	defer s.mounts.mu.Unlock()
	s.mounts.recorded = recorded
	return nil
}

// noteMount records the mount that holds path. It runs before the file can
// reach the catalog, so no crash, yield or refused import leaves a catalogued
// file on an unrecorded drive. What a mount's record says of its drive is for
// settleMount to change.
func (s *scanWalkState) noteMount(path string) error {
	folder, err := s.mounts.folder(filepath.Dir(path))
	if err != nil || folder.mount == "" {
		return err
	}
	if mount, _ := s.mounts.at(folder.mount); mount == folder.mount {
		return nil
	}
	filesystem, err := folderFilesystem(folder.mount)
	if err != nil {
		return err
	}
	return s.updateMounts(func(mounts map[string]store.ScanMount) {
		if _, ok := mounts[folder.mount]; !ok {
			mounts[folder.mount] = store.ScanMount{Filesystem: filesystem}
		}
	})
}

// at returns the nearest recorded mount at or above path, "" for none.
func (m *scanMounts) at(path string) (string, store.ScanMount) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mount := nearestMount(m.recorded, path)
	return mount, m.recorded[mount]
}

// keepAbsentMount keeps a drive's files listed when the walk finds it gone at
// path. The check at the end of the scan would miss a drive that is back by
// then, although the walk could not see its files.
func (s *scanWalkState) keepAbsentMount(path string) {
	mount, record := s.mounts.at(path)
	if record.Filesystem == "" || s.mounts.isKept(mount) || mountPresent(mount, record.Filesystem) {
		return
	}
	if err := s.settleWalkedMount(mount, record); err != nil {
		slog.Warn("scan: could not check the files of an absent drive", "folder", mount, "error", err.Error())
		s.keepPresentFailed.Store(true)
	}
}

func (m *scanMounts) isKept(mount string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kept[mount]
}

func (s *scanWalkState) settleWalkedMount(mount string, record store.ScanMount) error {
	files, err := s.catalogedFiles()
	if err != nil {
		return err
	}
	var own, all []string
	ignored := 0
	for _, file := range files {
		if !pathAtOrUnder(mount, file.path) {
			continue
		}
		nearest, _ := s.mounts.at(file.path)
		switch {
		case !s.ignores.matcher.RulesSkip(file.path, false):
			all = append(all, file.path)
			if nearest == mount {
				own = append(own, file.path)
			}
		case nearest == mount:
			ignored++
		}
	}
	settled, away := settleMount(mount, record, own, ignored)
	// Saved now, before new files in a bare folder are counted with the drive's.
	if err := s.updateMounts(func(mounts map[string]store.ScanMount) {
		setMount(mounts, mount, settled)
	}); err != nil || !away {
		return err
	}
	s.mounts.mu.Lock()
	s.mounts.kept[mount] = true
	s.mounts.mu.Unlock()
	// A drive mounted inside this one is out of the walk's reach too.
	return s.st.TouchMediaFilesLastSeen(s.ctx, s.req.LibraryID, all, s.seenAt())
}

// setMount records mount, or forgets it when no filesystem is mounted there.
func setMount(mounts map[string]store.ScanMount, mount string, record store.ScanMount) {
	if record.Filesystem == "" {
		delete(mounts, mount)
		return
	}
	mounts[mount] = record
}

// settleMount finds out what became of a recorded drive, given the Library's
// files on it and how many more the operator's rules leave out. A drive that is
// not there is away while most of its files are gone. Otherwise its files have
// moved to what is mounted there now, or to the folder itself when settled
// names no filesystem, and the ones left behind are missing like any other.
func settleMount(mount string, record store.ScanMount, files []string, ignored int) (settled store.ScanMount, away bool) {
	if mountPresent(mount, record.Filesystem) {
		return store.ScanMount{Filesystem: record.Filesystem, Files: len(files)}, false
	}
	// Files that arrived in the bare folder since say nothing about the drive.
	held := len(files)
	if record.Files > ignored {
		held = min(held, record.Files-ignored)
	}
	gone := 0
	for _, path := range files {
		if _, err := os.Lstat(path); err == nil {
			continue
		}
		if gone++; 2*gone > held {
			return store.ScanMount{Filesystem: record.Filesystem, Files: held}, true
		}
	}
	filesystem, err := mountedFilesystem(mount)
	if err != nil {
		filesystem = ""
	}
	return store.ScanMount{Filesystem: filesystem, Files: len(files)}, false
}

// identified reports whether a filesystem ID tells the volume from any other,
// not just its type.
func identified(filesystem string) bool { return strings.Contains(filesystem, ":") }

// mountPresent reports whether the filesystem recorded at mount is mounted
// there now. One known by type alone must also list something: a container's
// bind mount of an unmounted folder, or a failing network share, is still a
// mount point, but an empty one.
func mountPresent(mount, filesystem string) bool {
	if filesystem == "" {
		return false
	}
	// Listing the folder first makes an automounter mount it. A folder that may
	// be entered but not listed (mode 0711) still leads to its files.
	entries, err := os.ReadDir(mount)
	if err != nil && !(identified(filesystem) && errors.Is(err, fs.ErrPermission)) {
		return false
	}
	if current, err := mountedFilesystem(mount); err != nil || current != filesystem {
		return false
	}
	return identified(filesystem) || slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return !strings.HasPrefix(entry.Name(), ".")
	})
}

// mountedFilesystem names the filesystem mounted at dir, "" when dir is not a
// mount point.
func mountedFilesystem(dir string) (string, error) {
	device, err := folderDevice(dir)
	if err != nil {
		return "", err
	}
	parent, err := folderDevice(filepath.Dir(dir))
	if err != nil || parent == device {
		return "", err
	}
	return folderFilesystem(dir)
}

// catalogedFile is one of the Library's live files as the mount rules and the
// missing pass judge it.
type catalogedFile struct {
	path   string
	device int64
	unseen bool
	// further marks another path of the same bytes. It stands on a drive like
	// any file, but the guards count files, not paths.
	further bool
}

// placeFiles finds the mounts of files catalogued before scans recorded any. A
// file is in place when its folder is on the device it was last seen on, or
// when it is there now. One that is not may be on a drive that is away: it gets
// a mount of unknown filesystem, which no drive matches, so its files stay
// listed until most of them are back or the operator gives them up. That is the
// folder left standing when it holds no catalogued file at all, as an unmounted
// drive leaves it, and otherwise the topmost missing path.
func placeFiles(ctx context.Context, st *store.Store, libraryID store.LibraryID, files []catalogedFile, scanned ...string) (map[string]store.ScanMount, error) {
	roots, err := st.LibraryTrustedRoots(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	roots = append(roots, scanned...)
	mounts := map[string]store.ScanMount{}
	lookup := scanMounts{folders: map[string]scanFolder{}}
	occupied := map[string]bool{}
	var gone []string
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := filepath.Dir(file.path)
		folder, err := lookup.folder(dir)
		if err != nil || folder.device != file.device {
			if _, err := os.Lstat(file.path); err != nil {
				gone = append(gone, file.path)
				continue
			}
		}
		for ; !occupied[dir]; dir = filepath.Dir(dir) {
			occupied[dir] = true
		}
		if folder.mount == "" {
			continue
		}
		record, ok := mounts[folder.mount]
		if !ok {
			// One that cannot be read stays unknown.
			record.Filesystem, _ = folderFilesystem(folder.mount)
		}
		record.Files++
		mounts[folder.mount] = record
	}
	unknown := map[string]store.ScanMount{}
	for _, path := range gone {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A drive inside a root that still has files there is not away.
		if mount := nearestMount(mounts, path); mount != "" && slices.ContainsFunc(roots, func(root string) bool {
			root = filepath.Clean(root)
			return mount != root && pathAtOrUnder(root, mount)
		}) {
			continue
		}
		place, dir := path, filepath.Dir(path)
		for dir != filepath.Dir(dir) {
			if _, err := lookup.folder(dir); err == nil {
				break
			}
			place, dir = dir, filepath.Dir(dir)
		}
		if !occupied[dir] {
			place = dir
		}
		record := unknown[place]
		record.Files++
		unknown[place] = record
	}
	maps.Copy(mounts, unknown)
	return mounts, nil
}

// missingPlan is what the missing pass does with a root's unseen files.
type missingPlan struct {
	// keep maps a mount to the reason its files stay listed, and kept lists the
	// unseen ones.
	keep map[string]string
	kept []string
	// missing lists the files to mark, unless skip says why to mark none.
	missing []string
	skip    string
	// mounts is what the Library's recorded mounts become.
	mounts map[string]store.ScanMount
}

// planMissing decides which of root's unseen files are gone. files are the
// whole Library's, since a mount can reach past root. walked counts the media
// files the walk came across, and ignored answers from the operator's rules.
func planMissing(root string, files []catalogedFile, walked int, recorded map[string]store.ScanMount, ignored func(path string, isDir bool) bool) missingPlan {
	type judgedFile struct {
		catalogedFile
		mount   string
		ignored bool
	}
	type mountFiles struct {
		paths   []string
		ignored int
	}
	judged := make([]judgedFile, len(files))
	onMount := map[string]*mountFiles{}
	for mount := range recorded {
		if pathAtOrUnder(root, mount) || pathAtOrUnder(mount, root) {
			onMount[mount] = &mountFiles{}
		}
	}
	for i, file := range files {
		judged[i] = judgedFile{file, nearestMount(recorded, file.path), file.unseen && ignored(file.path, false)}
		if on := onMount[judged[i].mount]; on != nil && judged[i].ignored {
			on.ignored++
		} else if on != nil {
			on.paths = append(on.paths, file.path)
		}
	}
	plan := missingPlan{keep: map[string]string{}, mounts: maps.Clone(recorded)}
	moved := map[string]bool{}
	for mount, on := range onMount {
		settled, away := settleMount(mount, recorded[mount], on.paths, on.ignored)
		if away {
			plan.keep[mount] = "the drive mounted here is absent or was replaced"
			plan.mounts[mount] = settled
			continue
		}
		moved[mount] = settled.Filesystem != recorded[mount].Filesystem
		setMount(plan.mounts, mount, settled)
	}

	type tally struct{ present, unseen int }
	tallies := map[string]tally{}
	for i := range judged {
		file := &judged[i]
		inRoot := pathAtOrUnder(root, file.path)
		// A drive that came back during the scan has files the walk missed.
		if moved[file.mount] && inRoot && file.unseen && !file.ignored {
			if _, err := os.Lstat(file.path); err == nil {
				plan.kept = append(plan.kept, file.path)
				file.unseen = false
			}
		}
		file.mount = nearestMount(plan.mounts, file.path)
		if file.further || file.ignored || plan.keep[file.mount] != "" || !inRoot {
			continue
		}
		mount := file.mount
		if !pathAtOrUnder(root, mount) {
			mount = root
		}
		counts := tallies[mount]
		counts.present++
		if file.unseen {
			counts.unseen++
		}
		tallies[mount] = counts
	}
	// A pool or share can stay mounted with part of its files gone, so each
	// mount answers to the ratio guard on its own and is kept on its own.
	var total tally
	for mount, counts := range tallies {
		if reason := missingRatioReason(counts.present, counts.unseen); reason != "" {
			if mount != root {
				plan.keep[mount] = reason
				continue
			}
			plan.skip = reason
		}
		total.present += counts.present
		total.unseen += counts.unseen
	}
	if plan.skip == "" {
		plan.skip = missingPassSkipReason(total.present, total.unseen, walked)
	}

	for _, file := range judged {
		switch {
		case !file.unseen || !pathAtOrUnder(root, file.path):
		case plan.keep[file.mount] != "" && !file.ignored:
			plan.kept = append(plan.kept, file.path)
		case !file.further:
			plan.missing = append(plan.missing, file.path)
		}
	}
	return plan
}

// maxKeptFolders bounds how many kept folders a scan or preview names.
const maxKeptFolders = 10

// keptFolders names the first folders whose files the plan keeps and counts the
// others.
func (p missingPlan) keptFolders() (named []string, others int) {
	folders := slices.Sorted(maps.Keys(p.keep))
	named = folders[:min(len(folders), maxKeptFolders)]
	return named, len(folders) - len(named)
}
