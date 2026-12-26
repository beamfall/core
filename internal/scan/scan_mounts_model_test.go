package scan

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/jobs"
)

// bareFolder names the mount folder itself among the places that hold files.
const bareFolder = "bare"

// driveFiles are the files that each drive can have. Some paths are on both.
var driveFiles = map[string][]string{
	"a": {"1", "2", "3", "old/4", "old/5"},
	"b": {"3", "b1", "b2", "old/5", "old/b3"},
}

// driveModel says which files a Library lists in a folder that drives come and
// go on. It knows files by name, and what the scans saw on each drive.
type driveModel struct {
	holds   map[string]map[string]bool // what each drive and the bare folder have
	mounted string                     // the one to be seen
	ignored map[string]bool            // folders

	listed map[string]bool
	// drives are those the Library's files are on, with the files seen there.
	drives map[string]map[string]bool
	// unplaced are new files that a scan stopped at, before it wrote down where
	// they are.
	unplaced map[string]bool
	missed   map[string]bool // drives
	finished map[string]bool // drives that a scan has reached all files of
	bare     map[string]bool // files last seen in the bare folder
	found    map[string]bool // files listed since the drives were last judged
}

func (m *driveModel) ignores(name string) bool { return m.ignored[path.Dir(name)] }

// onOther reports whether name was seen on a drive that is away.
func (m *driveModel) onOther(name string) bool { return m.onAnother(m.mounted, name) }

func (m *driveModel) onAnother(than, name string) bool {
	for place, files := range m.drives {
		if place != than && files[name] {
			return true
		}
	}
	return false
}

// see takes note of files on what is mounted.
func (m *driveModel) see(names ...string) {
	for _, name := range names {
		m.found[name] = !m.listed[name]
		m.listed[name] = true
		delete(m.unplaced, name)
		if m.bare[name] = m.mounted == bareFolder; !m.bare[name] {
			m.drive()[name] = true
		}
	}
}

func (m *driveModel) drive() map[string]bool {
	if m.drives[m.mounted] == nil {
		m.drives[m.mounted] = map[string]bool{}
		m.missed[m.mounted], m.finished[m.mounted] = false, false
		m.share()
	}
	return m.drives[m.mounted]
}

// share finds out which of the files last seen elsewhere the mounted drive has.
func (m *driveModel) share() {
	files := m.drives[m.mounted]
	for name := range m.listed {
		switch {
		case m.ignores(name) || !m.onOther(name) && !m.bare[name]:
		case !m.holds[m.mounted][name]:
			delete(files, name)
		case m.onOther(name):
			files[name] = true
		}
	}
}

// miss takes note of the drives that are gone, and of the one that is back. A
// listed file that is gone was on the drive first missed now, unless that was
// finished and the file last seen in the bare folder.
func (m *driveModel) miss() {
	there := m.holds[m.mounted]
	known := map[string]bool{}
	for _, files := range m.drives {
		maps.Copy(known, files)
	}
	for place, files := range m.drives {
		for name := range m.listed {
			switch {
			case there[name]:
			case place == m.mounted:
				if m.unplaced[name] || m.bare[name] {
					delete(files, name)
				}
			case !m.missed[place] && !known[name] && (!m.bare[name] || !m.finished[place]):
				files[name] = true
			}
		}
		if place != m.mounted && !m.missed[place] {
			for name := range files {
				delete(m.found, name) // now known to be on it
			}
		}
		m.missed[place] = place != m.mounted
	}
}

// settle gives up the drives that are gone while most of their files are there,
// and reports whether all others are away.
func (m *driveModel) settle() bool {
	m.miss()
	given := map[string]map[string]bool{}
	for place, files := range m.drives {
		balance := 0
		for name := range files {
			if !m.listed[name] || m.ignores(name) {
				continue
			}
			switch {
			case !m.holds[m.mounted][name]:
				balance--
			case !m.onAnother(place, name) || m.found[name]:
				balance++
			}
		}
		if place != m.mounted && balance >= 0 {
			given[place] = files
		}
	}
	for place, files := range given {
		delete(m.drives, place)
		for name := range files {
			if m.mounted != bareFolder && (m.holds[m.mounted][name] || !m.bare[name]) {
				m.drive()[name] = true
			}
		}
	}
	if m.drives[m.mounted] != nil {
		m.share()
		clear(m.found)
	}
	return len(m.drives) > 0 && m.drives[m.mounted] == nil
}

// finish takes note of a finished scan on the mounted drive. It can have begun
// before the drive came, and passed over files there.
func (m *driveModel) finish() {
	if m.drives[m.mounted] == nil {
		return
	}
	for name := range m.listed {
		if m.bare[name] && m.holds[m.mounted][name] {
			return
		}
	}
	m.finished[m.mounted] = true
}

// modelScan is what one scan met.
type modelScan struct {
	seen      []string
	stopped   bool // at the last of seen
	elsewhere bool // files outside the folder too
	// change, when set, changes what is mounted and returns the files seen from
	// then on. It comes before the walk reaches the folder or within it.
	change func() []string
	within bool
}

func (m *driveModel) scan(s modelScan) {
	kept := map[string]bool{}
	keep := func(all bool) {
		for name := range m.listed {
			if (all || m.onOther(name)) && !m.ignores(name) {
				kept[name] = true
			}
		}
	}
	away := m.settle()
	keep(away)
	if s.stopped {
		last := s.seen[len(s.seen)-1]
		m.see(s.seen[:len(s.seen)-1]...)
		if m.mounted != bareFolder {
			m.drive()
		}
		switch {
		case m.onOther(last):
			m.see(last)
		case !m.listed[last]:
			m.listed[last], m.unplaced[last] = true, true
		}
		return
	}
	m.see(s.seen...)
	away = away && m.drives[m.mounted] == nil
	seen := s.seen
	if s.change != nil {
		present := m.drives[m.mounted] != nil
		then := s.change()
		// Within the folder, a scan notices the change by a file it meets.
		if present && (!s.within || len(then) > 0) {
			m.miss()
			keep(true)
			away = true
		}
		noted := len(then) > 0 && m.mounted != bareFolder // the drive there now
		if noted {
			m.settle()
		}
		m.see(then...)
		if noted || !away {
			keep(m.settle())
		}
		seen = append(seen, then...)
	}
	m.finish()
	var gone []string
	believed := true
	for name := range m.listed {
		if slices.Contains(seen, name) || kept[name] {
			continue
		}
		gone = append(gone, name)
		// A walk that met no file at all takes none away.
		believed = believed && (s.elsewhere || len(seen) > 0 || m.ignores(name))
	}
	if !believed {
		return
	}
	for _, name := range gone {
		delete(m.listed, name)
		delete(m.unplaced, name)
		delete(m.drives[m.mounted], name)
	}
	if files := m.drives[m.mounted]; files != nil && s.change == nil {
		clear(files)
		m.see(seen...)
	}
}

// driveHistory plays one random history of a mount folder on disk and in the
// model.
type driveHistory struct {
	*driveFixture
	driveModel
	rng    *rand.Rand
	folder string // the mount folder's part that the files are in
	below  bool   // the Library is that part, not a folder above the mount
	last   string // the drive last mounted
	fresh  int64
	log    []string
}

// dir is where a drive or the bare folder is now.
func (h *driveHistory) dir(place string) string {
	if place == h.mounted {
		return h.path("nas")
	}
	return filepath.Join(h.away, place)
}

func (h *driveHistory) name(name string) string { return path.Join(h.folder, name) + ".mp4" }

func (h *driveHistory) add(place string, names []string) {
	for _, name := range names {
		if h.rng.IntN(2) == 0 {
			h.holds[place][name] = true
			writeScanFile(h.t, h.dir(place), strings.TrimPrefix(h.name(name), "nas/"), []byte("bytes of "+h.root+name))
		}
	}
}

func (h *driveHistory) delete(place string) {
	for _, name := range slices.Sorted(maps.Keys(h.holds[place])) {
		if h.rng.IntN(3) == 0 {
			delete(h.holds[place], name)
			if err := os.Remove(filepath.Join(h.dir(place), strings.TrimPrefix(h.name(name), "nas/"))); err != nil {
				h.t.Fatal(err)
			}
		}
	}
}

func (h *driveHistory) mount(place string) {
	if place != h.mounted {
		if err := os.Rename(h.path("nas"), filepath.Join(h.away, h.mounted)); err != nil {
			h.t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(h.away, place), h.path("nas")); err != nil {
			h.t.Fatal(err)
		}
	}
	h.mounted = place
	if place == bareFolder {
		delete(h.driveFixture.drives, h.path("nas"))
		return
	}
	h.last = place
	device := 901 + h.rng.Int64N(3) // a restart, or the slot another drive had
	h.driveFixture.drives[h.path("nas")] = fakeDrive{device, "ef53:" + place}
}

// renumber gives the drive a number that none had. A scan under which the drives
// change tells them apart by that alone.
func (h *driveHistory) renumber() {
	if h.mounted != bareFolder {
		h.fresh++
		h.driveFixture.drives[h.path("nas")] = fakeDrive{1000 + h.fresh, "ef53:" + h.mounted}
	}
}

func (h *driveHistory) ignore() {
	rules := ""
	for _, folder := range []string{"old", "new"} {
		if h.ignored[folder] = h.rng.IntN(3) == 0; h.ignored[folder] {
			rules += "/" + strings.TrimPrefix(path.Join(h.folder, folder), map[bool]string{true: h.folder + "/"}[h.below]) + "/\n"
		}
	}
	dirs := []string{h.root}
	if h.below { // the rules are on whatever is mounted
		dirs = nil
		for place := range h.holds {
			dirs = append(dirs, filepath.Join(h.dir(place), strings.TrimPrefix(h.folder, "nas/")))
		}
	}
	for _, dir := range dirs {
		if err := os.WriteFile(filepath.Join(dir, ".beamfallignore"), []byte(rules), 0o600); err != nil {
			h.t.Fatal(err)
		}
	}
}

// visible lists the files that a scan sees now, in its order.
func (h *driveHistory) visible() (names []string) {
	for name := range h.holds[h.mounted] {
		if !h.ignores(name) {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return compareWalkOrder(h.req.Root, h.path(h.name(a)), h.path(h.name(b)))
	})
	return names
}

// scanChanging mounts next once a scan visits the entry named at.
func (h *driveHistory) scanChanging(scan modelScan, at, next string) {
	h.log = append(h.log, "scan that finds "+next+" mounted from "+at)
	before := h.mounted
	seenFrom := func(changed bool) func(name string) bool {
		return func(name string) bool { return (!scan.within || path.Dir(name) == "old") != changed }
	}
	scan.seen = slices.DeleteFunc(scan.seen, seenFrom(false))
	h.renumber()
	onceVisited(h.t, map[string]func(){at: func() {
		h.mount(next)
		h.renumber()
	}})
	h.driveFixture.scan()
	h.mounted = before
	scan.change = func() []string {
		h.mounted = next
		return slices.DeleteFunc(h.visible(), seenFrom(true))
	}
	h.driveModel.scan(scan)
}

func (h *driveHistory) step() {
	some := []string{"a", "b"}[h.rng.IntN(2)]
	switch h.rng.IntN(17) {
	case 0, 1:
		h.log = append(h.log, "mount "+some)
		h.mount(some)
	case 2, 16:
		next := map[string]string{"a": "b"}[h.last]
		if next == "" {
			next = "a"
		}
		h.log = append(h.log, "change drives to "+next)
		h.mount(next)
	case 3, 4:
		h.log = append(h.log, "unmount")
		h.mount(bareFolder)
	case 5:
		h.log = append(h.log, "change files on drive "+some)
		h.add(some, driveFiles[some])
	case 6:
		h.log = append(h.log, "delete files from drive "+some)
		h.delete(some)
	case 7:
		h.log = append(h.log, "new files in the bare folder")
		h.add(bareFolder, []string{"n1", "n2", "n3", "new/n4", "new/n5", "old/n6"})
	case 8:
		h.log = append(h.log, "some of the drives' files in the bare folder")
		h.add(bareFolder, []string{"1", "old/4"})
	case 9:
		h.log = append(h.log, "edit rules")
		h.ignore()
	default:
		scan := modelScan{seen: h.visible(), elsewhere: !h.below}
		switch h.rng.IntN(6) {
		case 0, 1:
			if scan.stopped = len(scan.seen) > 0; scan.stopped {
				scan.seen = scan.seen[:1+h.rng.IntN(len(scan.seen))]
				last := scan.seen[len(scan.seen)-1]
				h.log = append(h.log, "scan until "+last)
				h.scanUntil(h.name(last), jobs.ErrYielded)
				h.driveModel.scan(scan)
				break
			}
			fallthrough
		case 2:
			// The change comes as the walk reaches a file before the mount folder,
			// or the folder old in it.
			at := "local.mp4"
			if scan.within = h.below || h.rng.IntN(2) == 0; scan.within {
				at = "old"
			}
			next := []string{"a", "b", bareFolder}[h.rng.IntN(3)]
			if !h.ignored["old"] && next != h.mounted {
				h.scanChanging(scan, at, next)
				break
			}
			fallthrough
		default:
			h.log = append(h.log, "scan")
			h.driveFixture.scan()
			h.driveModel.scan(scan)
		}
		h.check()
	}
}

func (h *driveHistory) check() {
	h.t.Helper()
	var want []string
	if !h.below {
		want = append(want, "local.mp4")
	}
	for name := range h.listed {
		want = append(want, h.name(name))
	}
	slices.Sort(want)
	if got := h.present(); !slices.Equal(got, want) {
		h.t.Fatalf("listed files = %q, want %q after\n%s", got, want, strings.Join(h.log, "\n"))
	}
}

// TestScanFollowsDriveModel plays random histories of a mount folder and checks
// every scan against driveModel: drives are mounted, take turns, get other
// numbers, leave, gain and lose files, also change under a scan, the bare folder
// gets some, the operator edits the rules, and scans finish or stop (CORE-5048).
func TestScanFollowsDriveModel(t *testing.T) {
	// Of these histories, 21 fails when files moved from the bare folder to a
	// drive do not count for it before a scan reaches them, 51 when a scan misses
	// the second of two changes of drives, 52 when a path belongs to one drive
	// only, and 55 when files of the bare folder count for the drive that hides
	// them even after a scan of it has finished.
	const first, histories, steps = 21, 35, 40
	f := newDriveFixture(t)
	top := f.root
	for seed := uint64(first); seed < first+histories; seed++ {
		name := fmt.Sprintf("history %d", seed)
		t.Run(name, func(t *testing.T) {
			library, err := f.st.CreateLibrary(context.Background(), name, false, "movies", "profile-default")
			if err != nil {
				t.Fatal(err)
			}
			h := &driveHistory{
				driveFixture: &driveFixture{t: t, st: f.st, dataDir: f.dataDir, root: filepath.Join(top, name), away: filepath.Join(f.away, name), drives: f.drives},
				driveModel: driveModel{
					holds:    map[string]map[string]bool{"a": {}, "b": {}, bareFolder: {}},
					mounted:  bareFolder,
					ignored:  map[string]bool{},
					listed:   map[string]bool{},
					drives:   map[string]map[string]bool{},
					unplaced: map[string]bool{},
					missed:   map[string]bool{},
					finished: map[string]bool{},
					bare:     map[string]bool{},
					found:    map[string]bool{},
				},
				rng:    rand.New(rand.NewPCG(seed, 0)), // #nosec G404 -- a repeatable history.
				folder: "nas",
			}
			h.req = Request{LibraryID: library.ID, Root: h.root}
			if h.below = seed%2 == 1; h.below {
				h.folder = "nas/library"
				h.req.Root = h.path(h.folder)
			}
			for _, dir := range []string{h.path("nas"), filepath.Join(h.away, "a"), filepath.Join(h.away, "b")} {
				if err := os.MkdirAll(filepath.Join(dir, strings.TrimPrefix(h.folder, "nas"), "old"), 0o750); err != nil {
					t.Fatal(err)
				}
			}
			if !h.below {
				writeScanFile(t, h.root, "local.mp4", []byte("bytes of "+name))
			}
			h.add("a", driveFiles["a"])
			h.add("b", driveFiles["b"])
			h.mount("a")
			for range steps {
				h.step()
			}
		})
	}
}
