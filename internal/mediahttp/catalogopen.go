package mediahttp

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxCatalogLinks bounds the links one catalog directory walk follows, as the
// kernel's own resolution does (MAXSYMLINKS).
const maxCatalogLinks = 40

// openCatalogedFile opens a cataloged media file the way openRooted opens any
// rooted path, and also refuses a file whose directory is now reached through a
// link that appeared after the catalog last saw the file (CORE-3652).
//
// The catalog records absolute paths, and a scan never descends through a
// linked directory (filepath.WalkDir), so a directory on the way to a cataloged
// file that is a link younger than the file's last sighting was swapped in
// after cataloging: typically a book folder replaced by a link to a directory
// outside the Library. Links older than the sighting are where the file was
// found (a symlinked mount above a Library root, macOS /var) and are followed.
// The check needs no list of permitted roots, so files the server placed
// outside the Library roots, such as promoted proxy-archive files under the data
// directory or downloads a removed Subscription left in its folder, keep
// serving.
//
// The directory the walk ends on must be the very directory os.OpenRoot holds,
// before and after the file is opened, so a swap racing the walk is refused
// too.
func openCatalogedFile(path string, seenAt time.Time) (*os.File, fs.FileInfo, error) {
	return openRootedVerified(rootedFile(path), verifyRootSettled(seenAt))
}

// verifyRootSettled refuses a held root unless its name, walked by
// lstatSettledDir against seenAt, ends on that same directory.
func verifyRootSettled(seenAt time.Time) func(*os.Root, string) error {
	return func(root *os.Root, name string) error {
		held, err := root.Stat(".")
		if err != nil {
			return err
		}
		walked, err := lstatSettledDir(name, seenAt)
		if err != nil {
			return err
		}
		if !os.SameFile(held, walked) {
			return errRootScope
		}
		return nil
	}
}

// lstatSettledDir resolves an absolute directory path one component at a time
// without letting the operating system follow links, and returns the directory
// it ends on. A link is followed only when it last changed no later than
// seenAt; a younger link, or one whose change time the platform cannot report,
// fails closed with errRootScope.
func lstatSettledDir(name string, seenAt time.Time) (fs.FileInfo, error) {
	if !filepath.IsAbs(name) {
		return nil, errRootScope
	}
	volume := filepath.VolumeName(name)
	current := volume + string(filepath.Separator)
	pending := pathComponents(name[len(volume):])
	links := 0
	for len(pending) > 0 {
		component := pending[0]
		pending = pending[1:]
		switch component {
		case "", ".":
			continue
		case "..":
			// current is already free of links, so its lexical parent is
			// its real parent.
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, component)
		info, err := os.Lstat(next)
		if err != nil {
			return nil, err
		}
		// Windows reports a directory junction as irregular rather than as a
		// symlink; both redirect resolution, so both are links here.
		if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			current = next
			continue
		}
		changed, ok := linkChangedAt(info)
		if !ok || changed.After(seenAt) {
			return nil, errRootScope
		}
		if links++; links > maxCatalogLinks {
			return nil, errRootScope
		}
		target, err := os.Readlink(next)
		if err != nil {
			return nil, err
		}
		if targetVolume := filepath.VolumeName(target); targetVolume != "" || strings.HasPrefix(target, string(filepath.Separator)) {
			if targetVolume != "" {
				volume = targetVolume
			}
			current = volume + string(filepath.Separator)
			target = target[len(targetVolume):]
		}
		pending = append(pathComponents(target), pending...)
	}
	info, err := os.Lstat(current)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errRootScope
	}
	return info, nil
}

func pathComponents(path string) []string {
	return strings.Split(filepath.ToSlash(path), "/")
}
