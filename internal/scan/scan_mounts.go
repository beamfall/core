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
// whatever stands at that path, a new file in the bare folder included. Drives
// can take turns at one mount point, so its record holds each that has files
// listed.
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

	mu sync.Mutex
	// recorded holds the records that this scan has read or written. Scans of the
	// Library's other folders change the stored ones meanwhile, which says nothing
	// of the drives that this walk met: it takes one in where it has to write there.
	recorded map[string]store.ScanMount
	// away holds the mounts where this scan found none of the recorded drives. It
	// keeps all of their files, even if one returns: the walk may have missed it.
	away map[string]bool
	// walked holds the keys of the files met on each drive. Some may still be on
	// their way to the catalog when the drive is lost.
	walked map[driveAt][]uint64
	// undecided holds the device number of each mount where the walk could not
	// tell whether a drive is back. Only the walk goroutine uses it.
	undecided map[string]int64

	losing sync.Mutex // held while a lost drive's files are written down
}

// driveAt is a drive at a mount point.
type driveAt struct{ mount, filesystem string }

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
	s.mounts = &scanMounts{folders: map[string]scanFolder{}, away: map[string]bool{}, walked: map[driveAt][]uint64{}, undecided: map[string]int64{}}
	root := filepath.Clean(s.req.Root)
	catalog := sync.OnceValues(s.catalogedFiles)
	recorded, placed, err := recordedMounts(s.ctx, s.st, s.req.LibraryID, catalog, root)
	if err != nil {
		return err
	}
	if placed {
		if recorded, err = s.st.UpdateLibraryScanMounts(s.ctx, s.req.LibraryID, func(mounts map[string]store.ScanMount) {
			if len(mounts) == 0 {
				maps.Copy(mounts, recorded)
			}
		}); err != nil {
			return err
		}
	}
	s.mounts.recorded = recorded
	if err := s.settleMounts(catalog); err != nil {
		return err
	}
	onAbsentDrive := absentDriveFiles(s.mounts.recorded, s.mounts.away)
	if onAbsentDrive == nil {
		return nil
	}
	files, err := catalog()
	if err != nil {
		return err
	}
	// Kept in the catalog, not in this scan's memory: a scan resumed after the
	// drive returned does not walk its folders again.
	return s.keepUnseen(files, func(path string) bool {
		return pathAtOrUnder(root, path) && onAbsentDrive(path)
	})
}

// settleMounts records what became of the mounts that this scan has not found
// gone yet.
func (s *scanWalkState) settleMounts(catalog func() ([]catalogedFile, error)) error {
	for {
		recorded := s.mounts.recorded
		settled, away, err := settleMounts(filepath.Clean(s.req.Root), recorded, s.mounts.away, catalog, s.ignores.matcher.RulesSkip)
		if err != nil {
			return err
		}
		stored, stale, err := s.updateMounts(recorded, settled)
		if err != nil {
			return err
		}
		for _, mount := range stale {
			delete(away, mount)
		}
		s.mounts.away = away
		if len(stale) == 0 {
			return nil
		}
		for _, mount := range stale {
			if err := s.takeMount(mount, stored); err != nil {
				return err
			}
		}
	}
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

// updateMounts records the mounts whose record in after differs from the one in
// before that it was worked out from. It leaves out those where another record is
// stored by now, and returns them as stale, with all that is stored.
func (s *scanWalkState) updateMounts(before, after map[string]store.ScanMount) (stored map[string]store.ScanMount, stale []string, err error) {
	if maps.EqualFunc(before, after, store.ScanMount.Equal) {
		s.mounts.take(after, slices.Collect(maps.Keys(after))...)
		return after, nil, nil
	}
	var written []string
	stored, err = s.st.UpdateLibraryScanMounts(s.ctx, s.req.LibraryID, func(mounts map[string]store.ScanMount) {
		all := maps.Clone(before)
		maps.Copy(all, after)
		for mount := range all {
			switch {
			case sameRecord(before, after, mount):
			case !sameRecord(before, mounts, mount):
				stale = append(stale, mount)
			default:
				copyRecord(mounts, after, mount)
				written = append(written, mount)
			}
		}
	})
	if err != nil {
		return nil, nil, err
	}
	s.mounts.take(stored, written...)
	return stored, stale, nil
}

func sameRecord(a, b map[string]store.ScanMount, mount string) bool {
	inA, okA := a[mount]
	inB, okB := b[mount]
	return okA == okB && inA.Equal(inB)
}

func copyRecord(to, from map[string]store.ScanMount, mount string) {
	if record, ok := from[mount]; ok {
		to[mount] = record
	} else {
		delete(to, mount)
	}
}

// take makes the stored records of mounts the ones this scan goes by.
func (m *scanMounts) take(stored map[string]store.ScanMount, mounts ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	recorded := maps.Clone(m.recorded)
	for _, mount := range mounts {
		copyRecord(recorded, stored, mount)
	}
	m.recorded = recorded
}

// takeMount takes in the record that another scan stored for mount. If the drive
// that this one knows there is gone, it first adds the files it met on it.
func (s *scanWalkState) takeMount(mount string, stored map[string]store.ScanMount) error {
	s.mounts.losing.Lock()
	defer s.mounts.losing.Unlock()
	if known, record := s.mounts.at(mount); known == mount && !s.mounts.isAway(mount) && !mountPresent(mount, record.Filesystem) {
		return s.keepLostMount(mount, record)
	}
	s.mounts.take(stored, mount)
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
	for !s.mounts.knows(folder.mount, device) {
		noted, err := s.recordMount(folder.mount, device)
		if noted || err != nil {
			return err
		}
		s.keepAbsentMount(folder.mount)
	}
	return nil
}

// recordMount records that the drive at mount has that device number. It reports
// false when another scan has changed the record, which it takes in instead.
func (s *scanWalkState) recordMount(mount string, device int64) (noted bool, err error) {
	filesystem, err := folderFilesystem(mount)
	if err != nil {
		return false, err
	}
	before := map[string]store.ScanMount{}
	known, record := s.mounts.at(mount)
	if known == mount {
		before[mount] = record
	} else {
		record = store.ScanMount{Filesystem: filesystem}
	}
	if s.mounts.isAway(mount) {
		files, err := s.catalogedFiles()
		if err != nil {
			return false, err
		}
		files = s.mounts.filesOn(mount, files)
		record = store.ScanMount{Filesystem: filesystem, Others: drivesOf(withHeld(mount, record, files))}
		settled, present := settleDrives(mount, record, files, s.ignores.matcher.RulesSkip)
		if !present { // A mount that cannot be listed. The drive may be back or not.
			s.mounts.undecided[mount] = device
			return true, nil
		}
		record = *settled
	}
	record.Devices = withDevice(record.Devices, device)
	stored, stale, err := s.updateMounts(before, map[string]store.ScanMount{mount: record})
	if err != nil {
		return false, err
	}
	if len(stale) > 0 {
		return false, s.takeMount(mount, stored)
	}
	s.mounts.setAway(mount, false)
	return true, nil
}

// knows reports whether a file on mount with that device number needs no new
// record: "" is no mount, and what is mounted where a drive is away is another
// one, even with the same number, unless the walk could not decide that before.
func (m *scanMounts) knows(mount string, device int64) bool {
	if undecided, ok := m.undecided[mount]; ok && undecided == device {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.recorded[mount]
	return mount == "" || ok && !m.away[mount] && (device == 0 || slices.Contains(record.Devices, device))
}

// noteWalked remembers that the walk met path on the drive that is there.
func (m *scanMounts) noteWalked(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mount := nearestMount(m.recorded, path); mount != "" && !m.away[mount] {
		drive := driveAt{mount, m.recorded[mount].Filesystem}
		m.walked[drive] = append(m.walked[drive], heldKey(path))
	}
}

// drivesOf lists the drives recorded at one mount point, the one last seen there
// first. A drive can have two records, which it joins.
func drivesOf(record store.ScanMount) (drives []store.ScanMount) {
	for _, drive := range append([]store.ScanMount{record}, record.Others...) {
		drive.Others = nil
		i := slices.IndexFunc(drives, func(known store.ScanMount) bool { return known.Filesystem == drive.Filesystem })
		if i < 0 {
			drives = append(drives, drive)
			continue
		}
		drives[i].Devices = withDevices(drives[i].Devices, drive.Devices)
		drives[i].Scanned = drives[i].Scanned || drive.Scanned
		drives[i].Held = slices.Concat(drives[i].Held, drive.Held)
	}
	return drives
}

// absentDriveFiles returns a function that tells the files listed because their
// drive is away, nil when none is. They are all files of a mount in away, and
// where another recorded drive is mounted now, those that the others held.
func absentDriveFiles(recorded map[string]store.ScanMount, away map[string]bool) func(path string) bool {
	held := map[string]heldFiles{}
	for mount, record := range recorded {
		if len(record.Others) > 0 {
			held[mount] = heldByOthers(record)
		}
	}
	if len(held)+len(away) == 0 {
		return nil
	}
	return func(path string) bool {
		mount := nearestMount(recorded, path)
		return away[mount] || held[mount].has(path)
	}
}

// withDevice adds a device number to a drive's, unless it is there or unknown.
func withDevice(devices []int64, device int64) []int64 {
	if device == 0 || slices.Contains(devices, device) {
		return devices
	}
	return append(slices.Clone(devices), device)
}

func withDevices(devices, more []int64) []int64 {
	for _, device := range more {
		devices = withDevice(devices, device)
	}
	return devices
}

// finishMounts takes the numbers that a finished scan left the files with to the
// recorded drives. It drops the ones a drive had before a restart, once none of
// its files carries them, and marks the drives with no more files to reach. The
// files say nothing of a drive that this scan missed, or whose record another
// scan has changed. Nor do they of the number that a drive has now: another scan
// may have recorded it and be about to catalog the first file with it.
func (s *scanWalkState) finishMounts(files []catalogedFile) error {
	recorded := s.mounts.recorded
	carried := map[string][]int64{}
	below := map[string]int64{} // the numbers of the folders below those drives
	for mount, record := range recorded {
		if len(record.Devices) > 1 {
			carried[mount] = nil
		}
		if device, err := folderDevice(filepath.Dir(mount)); err == nil && !record.Scanned {
			below[mount] = device
		}
	}
	if len(carried)+len(below) == 0 {
		return nil
	}
	for _, file := range files {
		if mount := nearestMount(recorded, file.path); mount != "" {
			carried[mount] = withDevice(carried[mount], file.device)
			if device, ok := below[mount]; ok && file.device == device && fileExists(file.path) {
				delete(below, mount)
			}
		}
	}
	maps.DeleteFunc(below, func(mount string, _ int64) bool { return !mountPresent(mount, recorded[mount].Filesystem) })
	finished := maps.Clone(recorded)
	for mount, record := range recorded {
		if s.mounts.away[mount] {
			continue
		}
		if _, ok := below[mount]; ok {
			record.Scanned = true
		}
		if devices := carried[mount]; len(devices) > 0 && len(record.Devices) > 1 {
			// The number comes first: it is the drive's if that is there afterwards.
			if now, err := folderDevice(mount); err == nil && mountPresent(mount, record.Filesystem) {
				record.Devices = slices.DeleteFunc(slices.Clone(record.Devices), func(device int64) bool {
					return device != now && !slices.Contains(devices, device)
				})
			}
		}
		finished[mount] = record
	}
	_, _, err := s.updateMounts(recorded, finished)
	return err
}

// at returns the nearest recorded mount at or above path, "" for none.
func (m *scanMounts) at(path string) (string, store.ScanMount) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mount := nearestMount(m.recorded, path)
	return mount, m.recorded[mount]
}

// filesOn returns those of files whose nearest recorded mount is mount.
func (m *scanMounts) filesOn(mount string, files []catalogedFile) []catalogedFile {
	return slices.DeleteFunc(slices.Clone(files), func(file catalogedFile) bool {
		nearest, _ := m.at(file.path)
		return nearest != mount
	})
}

// keepAbsentMount keeps a drive's files listed when the walk finds it gone at
// path. The check at the end of the scan would miss a drive that is back by
// then, although the walk could not see its files.
func (s *scanWalkState) keepAbsentMount(path string) {
	s.mounts.losing.Lock()
	defer s.mounts.losing.Unlock()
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

func (m *scanMounts) setAway(mount string, away bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if away {
		m.away[mount] = true
	} else {
		delete(m.away, mount)
	}
}

func (s *scanWalkState) keepLostMount(mount string, record store.ScanMount) error {
	files, err := s.catalogedFiles()
	if err != nil {
		return err
	}
	// Written down now, before the walk catalogs files of the bare folder.
	met := heldFiles{}
	s.mounts.mu.Lock()
	for _, key := range s.mounts.walked[driveAt{mount, record.Filesystem}] {
		met[key] = struct{}{}
	}
	delete(s.mounts.walked, driveAt{mount, record.Filesystem})
	s.mounts.mu.Unlock()
	before := map[string]store.ScanMount{mount: record}
	for {
		stored, stale, err := s.updateMounts(before, map[string]store.ScanMount{mount: s.withLost(mount, before, record, met, files)})
		if err != nil {
			return err
		}
		if len(stale) == 0 {
			break
		}
		before = map[string]store.ScanMount{}
		copyRecord(before, stored, mount)
	}
	s.mounts.setAway(mount, true)
	// A drive mounted inside this one is out of the walk's reach too.
	return s.keepUnseen(files, func(path string) bool { return pathAtOrUnder(mount, path) })
}

// withLost returns the record of a mount without its drive, given the one stored
// and the files that this scan met on the drive. Where another scan has recorded
// another drive since, it knew the files listed then, but not those.
func (s *scanWalkState) withLost(mount string, stored map[string]store.ScanMount, drive store.ScanMount, met heldFiles, files []catalogedFile) store.ScanMount {
	record, ok := stored[mount]
	if ok && record.Filesystem == drive.Filesystem {
		held := heldBy(mount, record, s.mounts.filesOn(mount, files))
		held.read(record.Held)
		maps.Copy(held, met)
		record.Held = held.bytes()
		return record
	}
	drive.Held, drive.Others = met.bytes(), record.Others
	if !ok {
		return drive
	}
	record.Others = drivesOf(drive)
	return record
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

func (h heldFiles) read(recorded []byte) {
	for ; len(recorded) >= 8; recorded = recorded[8:] {
		h[binary.BigEndian.Uint64(recorded)] = struct{}{}
	}
}

func heldByOthers(record store.ScanMount) heldFiles {
	held := heldFiles{}
	for _, drive := range record.Others {
		held.read(drive.Held)
	}
	return held
}

// heldBy finds out which of the files listed at a mount were on the drive last
// seen there, when that is first missed. The other drives' files are known.
func heldBy(mount string, record store.ScanMount, files []catalogedFile) heldFiles {
	held, others := heldFiles{}, heldByOthers(record)
	for _, file := range files {
		if !others.has(file.path) && wasOn(mount, record, file) {
			held.add(file.path)
		}
	}
	return held
}

// withHeld adds the files that the drive last seen at a mount held, when it is
// gone and no scan has written them down.
func withHeld(mount string, record store.ScanMount, files []catalogedFile) store.ScanMount {
	if len(record.Held) == 0 && !mountPresent(mount, record.Filesystem) {
		record.Held = heldBy(mount, record, files).bytes()
	}
	return record
}

// wasOn reports whether a file listed under a mount whose drive is away was on
// that drive: it carries the drive's number, or is gone. One that was last
// cataloged from the folder below the drive stayed there if a scan has reached
// all files of the drive.
func wasOn(mount string, record store.ScanMount, file catalogedFile) bool {
	if slices.Contains(record.Devices, file.device) {
		return true
	}
	if fileExists(file.path) {
		return false
	}
	if !record.Scanned {
		return true
	}
	below, err := folderDevice(filepath.Dir(mount))
	return err != nil || file.device != below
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
// count, nor do ones that are there but were known to be on another drive too.
// Mounts in known were found without their drives before and stay so.
// catalog lists the whole Library, since a mount can reach past root.
func settleMounts(root string, recorded map[string]store.ScanMount, known map[string]bool, catalog func() ([]catalogedFile, error), ignored func(path string, isDir bool) bool) (settled map[string]store.ScanMount, away map[string]bool, err error) {
	settled, away = maps.Clone(recorded), maps.Clone(known)
	unsettled := map[string][]catalogedFile{}
	for mount, record := range recorded {
		switch {
		case known[mount], !pathAtOrUnder(root, mount) && !pathAtOrUnder(mount, root):
		case len(record.Held)+len(record.Others) > 0, !mountPresent(mount, record.Filesystem):
			unsettled[mount] = nil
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
	for mount, files := range unsettled {
		record, present := settleDrives(mount, recorded[mount], files, ignored)
		if record == nil {
			delete(settled, mount)
			continue
		}
		settled[mount] = *record
		if !present {
			away[mount] = true
		}
	}
	return settled, away, nil
}

// settleDrives does so for the drives of one mount, given the files listed
// there. It returns the mount's new record, nil when it needs none, and whether
// the first drive in it is present. That one gets a second record of the files
// it has that no scan could tell are its: another drive held them too, or they
// were last cataloged from the bare folder.
func settleDrives(mount string, record store.ScanMount, files []catalogedFile, ignored func(path string, isDir bool) bool) (settled *store.ScanMount, present bool) {
	drives := drivesOf(withHeld(mount, record, files))
	var mounted store.ScanMount
	there := slices.IndexFunc(drives, func(drive store.ScanMount) bool { return mountPresent(mount, drive.Filesystem) })
	if there >= 0 {
		mounted = store.ScanMount{Filesystem: drives[there].Filesystem, Devices: drives[there].Devices, Scanned: drives[there].Scanned}
	}
	var absent []store.ScanMount
	also := heldFiles{}
	lookup := &scanMounts{folders: map[string]scanFolder{}}
	for i, drive := range drives {
		held := heldFiles{}
		held.read(drive.Held)
		others := heldByOthers(store.ScanMount{Others: slices.Concat(drives[:i], drives[i+1:])})
		gone, moved, standing := 0, 0, []string(nil)
		for _, file := range files {
			if !held.has(file.path) || ignored(file.path, false) || i == there && wasOn(mount, drive, file) {
				continue
			}
			if !fileExists(file.path) {
				gone++
				continue
			}
			// One on a drive of its own by now is for the walk to record.
			if folder, err := lookup.folder(filepath.Dir(file.path)); err != nil || folder.mount == mount || !pathAtOrUnder(mount, folder.mount) {
				standing = append(standing, file.path)
				if !others.has(file.path) {
					moved++
				}
			}
		}
		switch {
		case i == there:
		case gone > moved:
			absent = append(absent, drive)
		default:
			mounted.Devices = withDevices(mounted.Devices, drive.Devices)
			continue
		}
		for _, path := range standing {
			also.add(path)
		}
	}
	if there < 0 && len(absent) < len(drives) {
		filesystem, err := mountedFilesystem(mount)
		if err == nil && !slices.ContainsFunc(absent, func(drive store.ScanMount) bool { return drive.Filesystem == filesystem }) {
			mounted.Filesystem = filesystem
		}
	}
	if mounted.Filesystem != "" {
		mounted.Others = absent
		if len(also) > 0 {
			mounted.Others = append(absent, store.ScanMount{Filesystem: mounted.Filesystem, Held: also.bytes()})
		}
		return &mounted, true
	}
	if len(absent) == 0 {
		return nil, false
	}
	record = absent[0]
	record.Others = absent[1:]
	return &record, false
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
	if err != nil && (!identified(filesystem) || !errors.Is(err, fs.ErrPermission)) {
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
		mount           string
		ignored, absent bool
	}
	plan := missingPlan{root: root, keep: map[string]string{}}
	onAbsentDrive := absentDriveFiles(recorded, away)
	var judged []judgedFile
	for _, file := range files {
		if !pathAtOrUnder(root, file.path) {
			continue
		}
		mount := nearestMount(recorded, file.path)
		judged = append(judged, judgedFile{
			catalogedFile: file,
			mount:         mount,
			ignored:       file.unseen && ignored(file.path, false),
			// One that was seen is on the drive that is there now, if any is.
			absent: onAbsentDrive != nil && onAbsentDrive(file.path) && (file.unseen || away[mount]),
		})
	}

	type tally struct{ present, unseen int }
	tallies := map[string]tally{}
	for _, file := range judged {
		if file.further || file.ignored || file.absent {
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
		case (file.absent || plan.keep[file.mount] != "") && !file.ignored:
			plan.kept = append(plan.kept, file.path)
		case !file.further:
			plan.missing = append(plan.missing, file.path)
		}
	}
	for mount, record := range recorded {
		related := pathAtOrUnder(root, mount) || pathAtOrUnder(mount, root)
		if related && plan.keep[mount] == "" && (away[mount] || len(drivesOf(record)) > 1) {
			plan.keep[mount] = "the drive mounted here is absent or was replaced"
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
