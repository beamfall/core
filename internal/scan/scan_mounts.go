package scan

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/fnv"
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
// mount point of each file before cataloguing it, and before it walks it asks
// every recorded mount what became of it (settleMounts). The files of a drive
// that is away stay listed until a scan starts with the drive there, or with
// most of its files. Which files those are is written down when the drive is
// first missed: a file's row cannot tell, because a scan rewrites it for
// whatever stands at that path, a new file in the bare folder included.
//
// Device numbers change at a restart and pass from one drive to another, so
// they only locate a mount point at one moment, and tell which files were last
// seen together.

// folderDevice, folderFilesystem and walkedIdentity are how the mount rules
// read the file system. Tests replace them to mount a folder without
// privileges.
var (
	folderDevice = func(dir string) (int64, error) {
		info, err := os.Stat(dir)
		if err != nil {
			return 0, err
		}
		return fileIdentityOf(info).Device, nil
	}
	folderFilesystem = filesystemID
	walkedIdentity   = func(_ string, info fs.FileInfo) store.FileIdentity { return fileIdentityOf(info) }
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
	// away holds the mounts whose drive this scan found gone. It keeps all of
	// their files, even if the drive returns: the walk may have missed it.
	away map[string]bool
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

// recordedMounts reads the Library's recorded mounts. When no scan has recorded
// any, it places the files already catalogued instead.
func recordedMounts(ctx context.Context, st *store.Store, libraryID store.LibraryID, catalog func() ([]catalogedFile, error), roots ...string) (mounts map[string]store.ScanMount, placed bool, err error) {
	mounts, err = st.LibraryScanMounts(ctx, libraryID)
	if err != nil || mounts != nil {
		return mounts, false, err
	}
	files, err := catalog()
	if err != nil {
		return nil, false, err
	}
	mounts, err = placeFiles(ctx, st, libraryID, files, roots...)
	return mounts, true, err
}

// loadMounts settles the Library's mounts before the walk can catalog a file
// on one, and keeps the files of the drives that are away. It needs the image
// rule, which decides what the catalog holds.
func (s *scanWalkState) loadMounts() error {
	s.mounts = &scanMounts{folders: map[string]scanFolder{}, away: map[string]bool{}}
	root := filepath.Clean(s.req.Root)
	catalog := sync.OnceValues(s.catalogedFiles)
	recorded, placed, err := recordedMounts(s.ctx, s.st, s.req.LibraryID, catalog, root)
	if err != nil {
		return err
	}
	s.mounts.recorded = recorded
	if placed {
		if err := s.updateMounts(func(mounts map[string]store.ScanMount) {
			if len(mounts) == 0 {
				maps.Copy(mounts, recorded)
			}
		}); err != nil {
			return err
		}
	}
	if err := s.settleMounts(catalog); err != nil || len(s.mounts.away) == 0 {
		return err
	}
	files, err := catalog()
	if err != nil {
		return err
	}
	// Kept in the catalog, not in this scan's memory: a scan resumed after the
	// drive returned does not walk its folders again.
	return s.keepUnseen(files, func(path string) bool {
		return pathAtOrUnder(root, path) && s.mounts.away[nearestMount(s.mounts.recorded, path)]
	})
}

// settleMounts records what became of the mounts that this scan has not found
// gone yet.
func (s *scanWalkState) settleMounts(catalog func() ([]catalogedFile, error)) error {
	recorded := s.mounts.recorded
	settled, away, err := settleMounts(filepath.Clean(s.req.Root), recorded, s.mounts.away, catalog, s.ignores.matcher.RulesSkip)
	if err != nil {
		return err
	}
	s.mounts.away = away
	if maps.EqualFunc(recorded, settled, store.ScanMount.Equal) {
		return nil
	}
	return s.updateMounts(func(mounts map[string]store.ScanMount) {
		for mount, before := range recorded {
			if after, ok := settled[mount]; !ok {
				delete(mounts, mount)
			} else if !after.Equal(before) {
				mounts[mount] = after
			}
		}
	})
}

// keepUnseen keeps the unseen files that match listed, except those the
// operator's rules leave out.
func (s *scanWalkState) keepUnseen(files []catalogedFile, match func(path string) bool) error {
	var keep []string
	for _, file := range files {
		if file.unseen && match(file.path) && !s.ignores.matcher.RulesSkip(file.path, false) {
			keep = append(keep, file.path)
		}
	}
	return s.st.TouchMediaFilesLastSeen(s.ctx, s.req.LibraryID, keep, s.seenAt())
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

// noteMount records the mount that holds path, and the device number the file
// there has now. It runs before the file can reach the catalog, so no crash,
// yield or refused import leaves a catalogued file on an unrecorded drive.
func (s *scanWalkState) noteMount(path string, device int64) error {
	dir := filepath.Dir(path)
	folder, err := s.mounts.folder(dir)
	if err != nil {
		return err
	}
	nearest, _ := s.mounts.at(path)
	if s.mounts.knows(folder.mount, device) && (nearest == folder.mount || s.mounts.isAway(nearest)) {
		return nil
	}
	// A drive mounted or renumbered since the last scan, or a file in the
	// folder that one has left: seldom enough to look again without the cache.
	clear(s.mounts.folders)
	if folder, err = s.mounts.folder(dir); err != nil {
		return err
	}
	s.keepAbsentMount(path)
	if s.mounts.knows(folder.mount, device) {
		return nil
	}
	filesystem, err := folderFilesystem(folder.mount)
	if err != nil {
		return err
	}
	return s.updateMounts(func(mounts map[string]store.ScanMount) {
		record, ok := mounts[folder.mount]
		if !ok {
			record.Filesystem = filesystem
		}
		record.Devices = withDevice(record.Devices, device)
		mounts[folder.mount] = record
	})
}

// knows reports whether a file on mount with that device number needs no new
// record: "" is no mount, and what stands where a drive is away is not its.
func (m *scanMounts) knows(mount string, device int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.recorded[mount]
	return mount == "" || ok && (m.away[mount] || device == 0 || slices.Contains(record.Devices, device))
}

// withDevice adds a device number to a drive's, unless it is there or unknown.
func withDevice(devices []int64, device int64) []int64 {
	if device == 0 || slices.Contains(devices, device) {
		return devices
	}
	return append(slices.Clone(devices), device)
}

// forgetOldDevices drops the numbers a drive had before a restart, once none of
// its files carries them.
func (s *scanWalkState) forgetOldDevices(files []catalogedFile) error {
	carried := map[string][]int64{}
	for mount, record := range s.mounts.recorded {
		if len(record.Devices) > 1 {
			carried[mount] = nil
		}
	}
	if len(carried) == 0 {
		return nil
	}
	for _, file := range files {
		if mount := nearestMount(s.mounts.recorded, file.path); mount != "" {
			carried[mount] = withDevice(carried[mount], file.device)
		}
	}
	return s.updateMounts(func(mounts map[string]store.ScanMount) {
		for mount, record := range mounts {
			if devices := carried[mount]; len(devices) > 0 && len(record.Devices) > 1 {
				record.Devices = slices.DeleteFunc(slices.Clone(record.Devices), func(device int64) bool {
					return !slices.Contains(devices, device)
				})
				mounts[mount] = record
			}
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
	if mount == "" || s.mounts.isAway(mount) || mountPresent(mount, record.Filesystem) {
		return
	}
	if err := s.keepLostMount(mount, record); err != nil {
		slog.Warn("scan: could not check the files of an absent drive", "folder", shownFolder(s.req.Root, mount), "error", err.Error())
		s.keepPresentFailed.Store(true)
	}
}

func (m *scanMounts) isAway(mount string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.away[mount]
}

func (s *scanWalkState) keepLostMount(mount string, record store.ScanMount) error {
	files, err := s.catalogedFiles()
	if err != nil {
		return err
	}
	// Written down now, before the walk catalogs files of the bare folder.
	held := heldFiles{}
	for _, file := range files {
		if nearest, _ := s.mounts.at(file.path); nearest == mount && wasOn(record, file) {
			held.add(file.path)
		}
	}
	if err := s.updateMounts(func(mounts map[string]store.ScanMount) {
		record.Held = held.bytes()
		mounts[mount] = record
	}); err != nil {
		return err
	}
	s.mounts.mu.Lock()
	s.mounts.away[mount] = true
	s.mounts.mu.Unlock()
	// A drive mounted inside this one is out of the walk's reach too.
	return s.keepUnseen(files, func(path string) bool { return pathAtOrUnder(mount, path) })
}

// heldFiles is the set of files a drive held. It goes into the mount's record
// as eight bytes for each path, since a drive can hold a great many.
type heldFiles map[uint64]struct{}

func heldKey(path string) uint64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(path))
	return hash.Sum64()
}

func (h heldFiles) add(path string) { h[heldKey(path)] = struct{}{} }

func (h heldFiles) has(path string) bool {
	_, ok := h[heldKey(path)]
	return ok
}

func (h heldFiles) bytes() []byte {
	out := make([]byte, 0, 8*len(h))
	for _, key := range slices.Sorted(maps.Keys(h)) {
		out = binary.BigEndian.AppendUint64(out, key)
	}
	return out
}

func heldFilesOf(recorded []byte) heldFiles {
	held := heldFiles{}
	for ; len(recorded) >= 8; recorded = recorded[8:] {
		held[binary.BigEndian.Uint64(recorded)] = struct{}{}
	}
	return held
}

// wasOn reports whether a file listed under a mount whose drive is away was on
// that drive: it carries the drive's number, or is gone with it. Any other one
// stands in the bare folder, or was put there without a scan.
func wasOn(record store.ScanMount, file catalogedFile) bool {
	return slices.Contains(record.Devices, file.device) || !fileExists(file.path)
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// settleMounts finds out what became of the recorded drives that files under
// root can be on. One that is not there is away while more of the files it held
// are gone than there. Otherwise its files have moved to what is mounted there
// now, or to the folder itself, which takes its record away, and the ones left
// behind are missing like any other. Files that ignored leaves out do not
// count. Those in known were found away before and stay so. catalog lists the
// whole Library, since a mount can reach past root.
func settleMounts(root string, recorded map[string]store.ScanMount, known map[string]bool, catalog func() ([]catalogedFile, error), ignored func(path string, isDir bool) bool) (settled map[string]store.ScanMount, away map[string]bool, err error) {
	settled, away = maps.Clone(recorded), maps.Clone(known)
	unsettled := map[string][]catalogedFile{}
	for mount, record := range recorded {
		switch {
		case known[mount], !pathAtOrUnder(root, mount) && !pathAtOrUnder(mount, root):
		case !mountPresent(mount, record.Filesystem):
			unsettled[mount] = nil
		case len(record.Held) > 0:
			record.Held = nil
			settled[mount] = record
		}
	}
	if len(unsettled) == 0 {
		return settled, away, nil
	}
	files, err := catalog()
	if err != nil {
		return nil, nil, err
	}
	for _, file := range files {
		mount := nearestMount(recorded, file.path)
		if on, ok := unsettled[mount]; ok {
			unsettled[mount] = append(on, file)
		}
	}
	lookup := scanMounts{folders: map[string]scanFolder{}}
	for mount, files := range unsettled {
		record := recorded[mount]
		held, firstMissed := heldFilesOf(record.Held), len(record.Held) == 0
		gone, there := 0, 0
		for _, file := range files {
			if firstMissed && wasOn(record, file) {
				held.add(file.path)
			}
			if !held.has(file.path) || ignored(file.path, false) {
				continue
			}
			if !fileExists(file.path) {
				gone++
				continue
			}
			// On a drive of its own by now, which the walk will record.
			if folder, err := lookup.folder(filepath.Dir(file.path)); err == nil && folder.mount != mount && pathAtOrUnder(mount, folder.mount) {
				continue
			}
			there++
		}
		if gone > there {
			record.Held = held.bytes()
			settled[mount] = record
			away[mount] = true
			continue
		}
		if filesystem, err := mountedFilesystem(mount); err == nil && filesystem != "" {
			settled[mount] = store.ScanMount{Filesystem: filesystem, Devices: record.Devices}
		} else {
			delete(settled, mount)
		}
	}
	return settled, away, nil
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
// file that is not there was deleted when its folder is on the drive it was
// last seen on, and may otherwise be on a drive that is away. That one gets a
// mount of unknown filesystem, which no drive matches, so its files stay listed
// until most of them are back or the operator gives them up. Its mount point is
// the folder left standing when that holds no catalogued file at all, as an
// unmounted drive leaves it, and otherwise the topmost missing path.
func placeFiles(ctx context.Context, st *store.Store, libraryID store.LibraryID, files []catalogedFile, scanned ...string) (map[string]store.ScanMount, error) {
	roots, err := st.LibraryTrustedRoots(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	roots = append(roots, scanned...)
	lookup := scanMounts{folders: map[string]scanFolder{}}
	occupied := map[string]bool{}
	// devices holds the numbers that the files of each mount were last seen
	// with, "" for those on none. They tell a drive after a restart too, when
	// its own number has changed or gone to another.
	devices := map[string][]int64{}
	standing := map[string]bool{}
	var gone []catalogedFile
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !fileExists(file.path) {
			gone = append(gone, file)
			continue
		}
		dir := filepath.Dir(file.path)
		if folder, err := lookup.folder(dir); err == nil {
			devices[folder.mount] = withDevice(devices[folder.mount], file.device)
			standing[folder.mount] = true
		}
		for ; !occupied[dir]; dir = filepath.Dir(dir) {
			occupied[dir] = true
		}
	}
	insideRoot := func(mount string) bool {
		return slices.ContainsFunc(roots, func(root string) bool {
			root = filepath.Clean(root)
			return mount != root && pathAtOrUnder(root, mount)
		})
	}
	unknown := map[string]store.ScanMount{}
	held := map[string]heldFiles{}
	for _, file := range gone {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		place, dir := file.path, filepath.Dir(file.path)
		folder, err := lookup.folder(dir)
		for err != nil && dir != filepath.Dir(dir) {
			place, dir = dir, filepath.Dir(dir)
			folder, err = lookup.folder(dir)
		}
		deleted := false
		switch known := devices[folder.mount]; {
		case err != nil:
		case file.device == 0:
			// Without a number, only a drive inside a root is told apart.
			deleted = standing[folder.mount] && insideRoot(folder.mount)
		case len(known) > 0:
			deleted = slices.Contains(known, file.device)
		default:
			deleted = folder.device == file.device
		}
		if deleted {
			standing[folder.mount] = true
			continue
		}
		if !occupied[dir] {
			place = dir
		}
		if held[place] == nil {
			held[place] = heldFiles{}
		}
		held[place].add(file.path)
		unknown[place] = store.ScanMount{Devices: withDevice(unknown[place].Devices, file.device)}
	}
	mounts := map[string]store.ScanMount{}
	for mount := range standing {
		if mount != "" {
			// One that cannot be read stays unknown.
			filesystem, _ := folderFilesystem(mount)
			mounts[mount] = store.ScanMount{Filesystem: filesystem, Devices: devices[mount]}
		}
	}
	for place, record := range unknown {
		record.Held = held[place].bytes()
		mounts[place] = record
	}
	return mounts, nil
}

// missingPlan is what the missing pass does with a root's unseen files.
type missingPlan struct {
	root string
	// keep maps a mount to the reason its files stay listed, and kept lists the
	// unseen ones.
	keep map[string]string
	kept []string
	// missing lists the files to mark, unless skip says why to mark none.
	missing []string
	skip    string
}

// planMissing decides which of root's unseen files are gone. walked counts the
// media files the walk came across, away holds the recorded mounts whose drive
// is away, and ignored answers from the operator's rules.
func planMissing(root string, files []catalogedFile, walked int, recorded map[string]store.ScanMount, away map[string]bool, ignored func(path string, isDir bool) bool) missingPlan {
	type judgedFile struct {
		catalogedFile
		mount   string
		ignored bool
	}
	plan := missingPlan{root: root, keep: map[string]string{}}
	for mount := range away {
		plan.keep[mount] = "the drive mounted here is absent or was replaced"
	}
	var judged []judgedFile
	for _, file := range files {
		if pathAtOrUnder(root, file.path) {
			judged = append(judged, judgedFile{file, nearestMount(recorded, file.path), file.unseen && ignored(file.path, false)})
		}
	}

	type tally struct{ present, unseen int }
	tallies := map[string]tally{}
	for _, file := range judged {
		if file.further || file.ignored || plan.keep[file.mount] != "" {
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
		case !file.unseen:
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

// keptFolders says why the plan keeps files, for the first folders it does so
// in, and counts the others.
func (p missingPlan) keptFolders() (named []keptFolder, others int) {
	folders := slices.Sorted(maps.Keys(p.keep))
	for _, mount := range folders[:min(len(folders), maxKeptFolders)] {
		named = append(named, keptFolder{shownFolder(p.root, mount), p.keep[mount]})
	}
	return named, len(folders) - len(named)
}

type keptFolder struct{ path, reason string }

// shownFolder is how a log or preview names a mount: a drive that reaches past
// the Library folder by that folder, because the paths above it are not the
// Library's and the log view removes only paths inside one.
func shownFolder(root, mount string) string {
	if pathAtOrUnder(root, mount) {
		return mount
	}
	return root
}
