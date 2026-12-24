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
// go on. It knows files by name, and what a scan may know of them: the device
// number they were last seen with, 0 for the bare folder's.
type driveModel struct {
	holds   map[string]map[string]bool // what each drive and the bare folder have
	mounted string                     // the one to be seen
	device  int64                      // its device number
	ignored map[string]bool            // folders

	listed map[string]int64
	drives map[string]*modelDrive // those that the Library's files are on
}

type modelDrive struct {
	devices map[int64]bool // the numbers its files were seen with
	// held is what the drive had when it was first missed, nil while it is there.
	held map[string]bool
}

func (m *driveModel) ignores(name string) bool { return m.ignored[path.Dir(name)] }

// onOther reports whether name is known to be on a drive that is away.
func (m *driveModel) onOther(name string) bool {
	for _, drive := range m.drives {
		if drive.held[name] {
			return true
		}
	}
	return false
}

// see returns the mounted drive as one that the Library's files are on.
func (m *driveModel) see() *modelDrive {
	if m.drives[m.mounted] == nil {
		m.drives[m.mounted] = &modelDrive{devices: map[int64]bool{}}
	}
	return m.drives[m.mounted]
}

// settle finds out which drives are away as a scan starts, and reports whether
// they all are.
func (m *driveModel) settle() bool {
	there := m.holds[m.mounted]
	for place, drive := range m.drives {
		if place != m.mounted && drive.held == nil {
			held := map[string]bool{}
			for name, device := range m.listed {
				held[name] = (drive.devices[device] || !there[name]) && !m.onOther(name)
			}
			drive.held = held
		}
	}
	for place, drive := range m.drives {
		if place == m.mounted {
			drive.held = nil
			continue
		}
		balance := 0
		for name, held := range drive.held {
			if _, listed := m.listed[name]; !held || !listed || m.ignores(name) {
				continue
			}
			if there[name] {
				balance++
			} else {
				balance--
			}
		}
		if balance < 0 {
			continue
		}
		// Its files have moved to what is mounted now.
		delete(m.drives, place)
		if m.mounted != bareFolder {
			maps.Copy(m.see().devices, drive.devices)
		}
	}
	return len(m.drives) > 0 && m.drives[m.mounted] == nil
}

// scan follows a scan that saw the files in seen. elsewhere tells whether it
// saw any outside the folder too.
func (m *driveModel) scan(seen []string, finished, elsewhere bool) {
	allAway := m.settle()
	for i, name := range seen {
		// A scan stops before it writes down the number of its last file.
		if finished || i < len(seen)-1 {
			m.listed[name] = m.device
		} else if _, listed := m.listed[name]; !listed {
			m.listed[name] = 0
		}
		if m.mounted != bareFolder {
			m.see().devices[m.device] = true
		}
	}
	if !finished {
		return
	}
	var gone []string
	believed := true
	for name := range m.listed {
		if slices.Contains(seen, name) || (allAway || m.onOther(name)) && !m.ignores(name) {
			continue
		}
		gone = append(gone, name)
		// A walk that met no file at all takes none away.
		believed = believed && (elsewhere || len(seen) > 0 || m.ignores(name))
	}
	for _, name := range gone {
		if believed {
			delete(m.listed, name)
		}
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
		h.device = 0
		delete(h.driveFixture.drives, h.path("nas"))
		return
	}
	h.device = 901 + h.rng.Int64N(3) // a restart, or the slot another drive had
	h.last = place
	h.driveFixture.drives[h.path("nas")] = fakeDrive{h.device, "ef53:" + place}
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
		var seen []string
		for name := range h.holds[h.mounted] {
			if !h.ignores(name) {
				seen = append(seen, name)
			}
		}
		slices.SortFunc(seen, func(a, b string) int {
			return compareWalkOrder(h.req.Root, h.path(h.name(a)), h.path(h.name(b)))
		})
		if stop := h.rng.IntN(3) == 0; stop && len(seen) > 0 {
			seen = seen[:1+h.rng.IntN(len(seen))]
			h.log = append(h.log, "scan until "+seen[len(seen)-1])
			h.scanUntil(h.name(seen[len(seen)-1]), jobs.ErrYielded)
			h.driveModel.scan(seen, false, !h.below)
		} else {
			h.log = append(h.log, "scan")
			h.driveFixture.scan()
			h.driveModel.scan(seen, true, !h.below)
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
// numbers, leave, gain and lose files, the bare folder gets some, the operator
// edits the rules, and scans finish or stop (CORE-5048).
func TestScanFollowsDriveModel(t *testing.T) {
	// Of these histories, 29 fails after a stopped scan and 38 after an edit of
	// the rules when a drive's files are counted instead of named, and others
	// when a mount point has only one drive on record.
	const first, histories, steps = 29, 20, 40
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
					holds:   map[string]map[string]bool{"a": {}, "b": {}, bareFolder: {}},
					mounted: bareFolder,
					ignored: map[string]bool{},
					listed:  map[string]int64{},
					drives:  map[string]*modelDrive{},
				},
				rng:    rand.New(rand.NewPCG(seed, 0)), // #nosec G404 -- a repeatable history.
				folder: "nas",
			}
			h.req = Request{LibraryID: library.ID, Root: h.root}
			if h.below = seed%2 == 1; h.below {
				h.folder = "nas/library"
				h.req.Root = h.path(h.folder)
			}
			for _, dir := range []string{h.path(h.folder), filepath.Join(h.away, "a", "library"), filepath.Join(h.away, "b", "library")} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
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
