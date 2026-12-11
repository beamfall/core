package hostmetrics

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupV1Unlimited is the floor above which a v1 limit means "no limit"
// (the kernel reports a page-rounded near-MaxInt64 value).
const cgroupV1Unlimited = 1 << 62

// cgroupMemoryRoomAt resolves the process cgroup from procSelfCgroup (the
// contents path of /proc/self/cgroup) and returns the tightest limit minus
// usage from that cgroup up to the root, under sysfsRoot (/sys/fs/cgroup).
// A path that is absent under the mount (private namespace, host-reported
// path) falls back to the root files.
func cgroupMemoryRoomAt(procSelfCgroup, sysfsRoot string) (uint64, bool) {
	data, err := os.ReadFile(procSelfCgroup) // #nosec G304 -- fixed kernel path, injectable for tests.
	if err != nil {
		return 0, false
	}
	var best uint64
	var found bool
	consider := func(room uint64, ok bool) {
		if ok && (!found || room < best) {
			best, found = room, true
		}
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		cgPath := strings.TrimSuffix(parts[2], " (deleted)")
		switch {
		case parts[0] == "0" && parts[1] == "":
			consider(walkCgroupRoom(sysfsRoot, cgPath, "memory.max", "memory.current", false))
		case containsController(parts[1], "memory"):
			consider(walkCgroupRoom(filepath.Join(sysfsRoot, "memory"), cgPath,
				"memory.limit_in_bytes", "memory.usage_in_bytes", true))
		}
	}
	return best, found
}

func containsController(list, name string) bool {
	for _, c := range strings.Split(list, ",") {
		if c == name {
			return true
		}
	}
	return false
}

func walkCgroupRoom(mount, cgPath, limitFile, usageFile string, v1 bool) (uint64, bool) {
	p := path.Clean("/" + cgPath)
	if _, err := os.Stat(filepath.Join(mount, filepath.FromSlash(p))); err != nil { // #nosec G703 -- p is path.Clean-rooted under the cgroup mount.
		p = "/"
	}
	var best uint64
	var found bool
	for {
		dir := filepath.Join(mount, filepath.FromSlash(p))
		if limit, ok := readCgroupUint(filepath.Join(dir, limitFile)); ok && (!v1 || limit < cgroupV1Unlimited) {
			if usage, ok := readCgroupUint(filepath.Join(dir, usageFile)); ok {
				var room uint64
				if usage < limit {
					room = limit - usage
				}
				if !found || room < best {
					best, found = room, true
				}
			}
		}
		if p == "/" {
			return best, found
		}
		p = path.Dir(p)
	}
}

// readCgroupUint parses a cgroup counter file; "max" fails to parse, which
// reads as unlimited.
func readCgroupUint(name string) (uint64, bool) {
	data, err := os.ReadFile(name) // #nosec G304 G703 -- cgroup file under the mount.
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return v, err == nil
}
