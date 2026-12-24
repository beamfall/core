package scan

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
)

// A Library can span drives mounted at or below its folders, and a drive that
// is away must not turn its files missing (CORE-5048). So a scan records the
// mount point of each file before cataloguing it, and the missing pass asks
// every recorded mount whether it is still there. Device numbers only locate a
// mount point at one moment: a reboot changes them and another drive can take
// one over, so none is compared across scans.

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
	recorded store.ScanMounts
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

// at returns the nearest recorded mount at or above path and its filesystem.
func (m *scanMounts) at(path string) (mount, filesystem string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mount = nearestMount(m.recorded.Mounts, path)
	return mount, m.recorded.Mounts[mount]
}

func nearestMount(mounts map[string]string, path string) string {
	nearest := ""
	for mount := range mounts {
		if len(mount) > len(nearest) && pathAtOrUnder(mount, path) {
			nearest = mount
		}
	}
	return nearest
}

func pathAtOrUnder(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, rootPrefix(dir))
}

// loadMounts reads the Library's recorded mounts, and on its first scan notes
// when recording began.
func (s *scanWalkState) loadMounts() error {
	recorded, err := s.st.UpdateLibraryScanMounts(s.ctx, s.req.LibraryID, time.Now(), func(map[string]string) {})
	s.mounts = &scanMounts{folders: map[string]scanFolder{}, recorded: recorded}
	return err
}

// updateMounts changes the stored mounts and this scan's view of them.
func (s *scanWalkState) updateMounts(update func(mounts map[string]string)) error {
	recorded, err := s.st.UpdateLibraryScanMounts(s.ctx, s.req.LibraryID, time.Now(), update)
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
// file on an unrecorded drive.
func (s *scanWalkState) noteMount(path string) error {
	folder, err := s.mounts.folder(filepath.Dir(path))
	if err != nil || folder.mount == "" {
		return err
	}
	if mount, filesystem := s.mounts.at(folder.mount); mount == folder.mount && filesystem != "" {
		return nil
	}
	filesystem, err := folderFilesystem(folder.mount)
	if err != nil {
		return err
	}
	return s.updateMounts(func(mounts map[string]string) {
		if mounts[folder.mount] == "" {
			mounts[folder.mount] = filesystem
		}
		// The drive behind these paths is known now (see unplacedFiles).
		maps.DeleteFunc(mounts, func(mount, filesystem string) bool {
			return filesystem == "" && pathAtOrUnder(folder.mount, mount)
		})
	})
}

// keepAbsentMount keeps a drive's files listed when the walk finds it gone at
// path. The check at the end of the scan would miss a drive that is back by
// then, although the walk could not see its files.
func (s *scanWalkState) keepAbsentMount(path string) {
	if mount, filesystem := s.mounts.at(path); filesystem != "" && !mountPresent(mount, filesystem) {
		s.keepPresent(mount)
	}
}

// mountPresent reports whether the filesystem recorded at mount is mounted
// there now. A filesystem known by type alone must also list something: a
// container's bind mount of an unmounted folder, or a failing network share,
// is still a mount point, but an empty one.
func mountPresent(mount, filesystem string) bool {
	if filesystem == "" {
		return false
	}
	// Listing the folder first makes an automounter mount it.
	entries, err := os.ReadDir(mount)
	if err != nil {
		return false
	}
	if current, err := mountedFilesystem(mount); err != nil || current != filesystem {
		return false
	}
	return strings.Contains(filesystem, ":") || slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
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

// catalogedFile is one of a root's live files as the missing pass judges it.
type catalogedFile struct {
	path     string
	device   int64
	lastSeen time.Time
	unseen   bool
}

// missingPlan is what the missing pass does with a root's unseen files.
type missingPlan struct {
	// keep maps a folder to the reason its files stay listed.
	keep map[string]string
	// missing lists the files to mark, unless skip says why to mark none.
	missing []string
	skip    string
	// record and forget are the changes to the Library's recorded mounts.
	record map[string]string
	forget []string
}

// planMissing decides which of root's unseen files are gone. walked counts the
// media files the walk came across, ignored answers from the operator's rules
// and pathsUnder lists the Library's live files below a folder.
func planMissing(root string, files []catalogedFile, walked int, recorded store.ScanMounts, ignored func(path string, isDir bool) bool, pathsUnder func(dir string) ([]string, error)) (missingPlan, error) {
	plan := missingPlan{keep: map[string]string{}, record: unplacedFiles(root, files, recorded)}
	mounts := maps.Clone(recorded.Mounts)
	maps.Copy(mounts, plan.record)
	for _, mount := range slices.Sorted(maps.Keys(mounts)) {
		if !pathAtOrUnder(root, mount) && !pathAtOrUnder(mount, root) {
			continue
		}
		// An operator who ignores a drive's folder is done with the drive.
		if ignored(mount, true) {
			plan.forget = append(plan.forget, mount)
			continue
		}
		if mountPresent(mount, mounts[mount]) {
			continue
		}
		paths, err := pathsUnder(mount)
		if err != nil {
			return missingPlan{}, err
		}
		if slices.ContainsFunc(paths, func(path string) bool {
			_, err := os.Lstat(path)
			return err != nil
		}) {
			plan.keep[mount] = "the drive mounted here is absent or was replaced"
			continue
		}
		// Nothing is lost: the files moved to another drive or to the folder
		// itself, or none are left. Go by what is there now.
		if current, err := mountedFilesystem(mount); err == nil && current != "" {
			plan.record[mount] = current
		} else {
			plan.forget = append(plan.forget, mount)
		}
	}
	for _, mount := range plan.forget {
		delete(mounts, mount)
		delete(plan.record, mount)
	}

	kept := func(path string) bool {
		for folder := range plan.keep {
			if pathAtOrUnder(folder, path) {
				return true
			}
		}
		return false
	}
	type tally struct{ present, unseen int }
	tallies := map[string]tally{}
	for _, file := range files {
		if kept(file.path) || (file.unseen && ignored(file.path, false)) {
			continue
		}
		mount := nearestMount(mounts, file.path)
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
	for _, file := range files {
		if file.unseen && !kept(file.path) {
			plan.missing = append(plan.missing, file.path)
		}
	}
	return plan, nil
}

// unplacedFiles covers files last seen before scans recorded mounts: an unseen
// one whose folder is now on another device than the file was may be on a drive
// that is away. It returns the topmost missing path of each as a mount of
// unknown filesystem, which counts as absent until the files are back, a scan
// finds the drive, or the operator gives them up.
func unplacedFiles(root string, files []catalogedFile, recorded store.ScanMounts) map[string]string {
	unplaced := map[string]string{}
	for _, file := range files {
		if !file.unseen || file.device == 0 || !file.lastSeen.Before(recorded.Since) {
			continue
		}
		if mount := nearestMount(recorded.Mounts, file.path); mount != root && pathAtOrUnder(root, mount) {
			continue
		}
		path, dir := file.path, filepath.Dir(file.path)
		device, err := folderDevice(dir)
		for err != nil && dir != filepath.Dir(dir) {
			path, dir = dir, filepath.Dir(dir)
			device, err = folderDevice(dir)
		}
		if device != file.device {
			unplaced[path] = ""
		}
	}
	return unplaced
}
