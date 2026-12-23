//go:build linux || darwin

package encderiv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// socketDirPrefix starts the name of every live run's socket directory:
	// bfo-<pid>-<random>. The pid lets a later start tell a directory whose
	// server is gone from one a sibling process still serves.
	socketDirPrefix = "bfo-"
	// legacySocketDirGrace is how long a directory without a pid in its name
	// (made before the pid was added) must have gone untouched before the
	// sweep takes it for an orphan.
	legacySocketDirGrace = time.Hour
	// maxSocketDirAge bounds any live directory: a run ends at its token's
	// TTL, which is never longer than DefaultTTL. Binding a socket touches the
	// directory, so its modification time is never older than the run.
	// Directories older than this are orphans even if a process now holds the
	// pid they name (pids are reused).
	maxSocketDirAge = DefaultTTL + time.Hour
)

// liveSocketDirs holds the socket directories this process's live runs use, so
// a sweep never removes one (even if its pid is also a dead server's, as when
// a container restarts as pid 1).
var liveSocketDirs sync.Map

// SweepSocketDirs removes the socket directories (bfo-*) that a server which
// crashed or was killed left in the temporary directory. A live run removes
// its own directory when it ends, but a kill -9, a panic or a power loss
// leaves it behind with its sockets. Call it once at startup, before the
// server accepts a session. It touches only a real directory owned by this
// process's user, never a symlink, whose server is gone: the pid in its name
// is dead, or it is older than any run can be. It returns how many it
// removed.
func SweepSocketDirs() (int, error) {
	return sweepSocketDirs(socketDirParents(), os.Geteuid(), processAlive, time.Now())
}

// socketDirParents are the directories unixSocketDir makes its directory in.
func socketDirParents() []string {
	var parents []string
	seen := make(map[string]bool)
	for _, parent := range []string{os.TempDir(), "/tmp"} {
		resolved, err := filepath.EvalSymlinks(parent)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		parents = append(parents, resolved)
	}
	return parents
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func sweepSocketDirs(parents []string, euid int, alive func(pid int) bool, now time.Time) (int, error) {
	var errs []error
	removed := 0
	for _, parent := range parents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), socketDirPrefix) {
				continue
			}
			path := filepath.Join(parent, entry.Name())
			ok, err := orphanedSocketDir(path, entry.Name(), euid, alive, now)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !ok {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				errs = append(errs, err)
				continue
			}
			removed++
		}
	}
	if err := errors.Join(errs...); err != nil {
		return removed, fmt.Errorf("encderiv: sweep socket directories: %w", err)
	}
	return removed, nil
}

// orphanedSocketDir reports whether path is a socket directory nothing serves.
func orphanedSocketDir(path, name string, euid int, alive func(int) bool, now time.Time) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Only a real directory this user made: MkdirTemp makes it 0700, so one
	// another user can write to is not ours to remove.
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false, nil
	}
	if uid, ok := ownerUID(info); !ok || uid != euid {
		return false, nil
	}
	if _, live := liveSocketDirs.Load(path); live {
		return false, nil
	}
	age := now.Sub(info.ModTime())
	if age > maxSocketDirAge {
		return true, nil
	}
	rest := strings.TrimPrefix(name, socketDirPrefix)
	if digits, _, found := strings.Cut(rest, "-"); found {
		pid, err := strconv.Atoi(digits)
		if err != nil || pid <= 0 {
			return false, nil
		}
		return !alive(pid), nil
	}
	// A name without a pid: made by an older build, whose server cannot be
	// told from this one's siblings. Take it only once it is long untouched.
	return age > legacySocketDirGrace, nil
}
