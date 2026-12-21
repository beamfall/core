package qbittorrent

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
)

// errSourceChanged reports that a payload path no longer names the file the
// containment guard admitted, so nothing was linked or copied (CORE-4900).
var errSourceChanged = errors.New("relocate: source changed after containment check")

// admittedFile is a payload file rootGuard.admitFile admitted. Comparing a
// later stat with the admitted identity alone is not enough on unix: once the
// original is deleted its inode number is free, and a replacement created at
// the path can reuse it and pass os.SameFile. On unix the file is therefore
// held open from admission until its relocation finishes; while the handle is
// open the inode stays allocated, so a file swapped in after admission always
// has another inode number (CORE-4900). Elsewhere see holdAdmittedOpen.
type admittedFile struct {
	file *os.File // nil once released, or when holdAdmittedOpen is false
	info os.FileInfo
}

// openAdmission opens rel beneath root and returns it as a candidate admitted
// file, its identity taken from the open handle. The open goes through an
// os.Root on root, so no component of rel, even one swapped after the
// caller's check, can lead outside root. os.Root follows a leaf symlink that
// stays inside root, so the leaf must Lstat as a regular file and the handle
// must name that same file. os.Root opens each directory on the way, so the
// Beamfall user needs read access, not only search access, to the approved
// root and the directories beneath it. The caller still calls stillAt on the
// payload path.
func openAdmission(root, rel string) *admittedFile {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer func() { _ = dir.Close() }()
	pre, err := dir.Lstat(rel)
	if err != nil || !pre.Mode().IsRegular() {
		return nil
	}
	file, err := dir.OpenFile(rel, os.O_RDONLY|sourceOpenFlags, 0)
	if err != nil {
		return nil
	}
	info, err := file.Stat()
	if err != nil || !sameAdmitted(info, pre) {
		_ = file.Close()
		return nil
	}
	if !holdAdmittedOpen {
		_ = file.Close()
		file = nil
	}
	return &admittedFile{file: file, info: info}
}

// stillAt reports whether path, not following a symlink leaf, still names the
// admitted file unchanged.
func (a *admittedFile) stillAt(path string) bool {
	current, err := os.Lstat(path)
	return err == nil && sameAdmitted(a.identity(), current)
}

// identity is the admitted file's Lstat, or nil when nothing was admitted.
func (a *admittedFile) identity() os.FileInfo {
	if a == nil {
		return nil
	}
	return a.info
}

// Close releases the pin; a nil or unpinned admittedFile is a no-op.
func (a *admittedFile) Close() error {
	if a == nil || a.file == nil {
		return nil
	}
	err := a.file.Close()
	a.file = nil
	return err
}

// sameAdmitted reports whether got is the admitted regular file, unchanged:
// the same inode, and the same size and modification time as at admission.
// The size and time comparison is a second line of defence should the pin
// ever be missing (CORE-4900).
func sameAdmitted(admitted, got os.FileInfo) bool {
	return admitted != nil && got != nil && got.Mode().IsRegular() &&
		os.SameFile(admitted, got) &&
		got.Size() == admitted.Size() && got.ModTime().Equal(admitted.ModTime())
}

// RelocateMode records how a payload landed in the Library (visible in status,
// ADR-0020 §2).
type RelocateMode string

const (
	// RelocateHardlink: same filesystem, instant, zero extra disk, seeding
	// undisturbed.
	RelocateHardlink RelocateMode = "hardlink"
	// RelocateCopy: cross-filesystem fallback; the seed copy is untouched.
	RelocateCopy RelocateMode = "copy"
)

// relocateFile links src into dst, preferring a hardlink and falling back to a
// copy across filesystems. It never moves or deletes src (§2). The destination
// directory is created if absent. If dst already points at src, or is a
// finished copy of the same bytes, relocation is a no-op so a partial prior
// import of a multi-file payload can retry member by member (CORE-0701); any
// other pre-existing destination remains an error so a silent clobber is
// impossible.
//
// admitted is the file rootGuard.admitFile admitted for src, held open. The
// path is opened or linked again after that check, so a symlink or file
// swapped in between could name a file outside the approved download roots;
// both the link and the copy therefore prove they reached the admitted inode
// and refuse with errSourceChanged otherwise (CORE-4900).
func relocateFile(src, dst string, admitted *admittedFile) (RelocateMode, error) {
	if admitted == nil || !admitted.info.Mode().IsRegular() {
		return "", errSourceChanged
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if dstInfo, err := os.Lstat(dst); err == nil {
		srcInfo := admitted.info
		if os.SameFile(srcInfo, dstInfo) {
			return RelocateHardlink, nil
		}
		same, err := sameRegularContent(src, srcInfo, dst, dstInfo)
		if err != nil {
			return "", err
		}
		if same {
			return RelocateCopy, nil
		}
		return "", fmt.Errorf("relocate: destination already exists: %s", dst)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// Try a hardlink first. The most common failure is EXDEV (cross-device),
	// which means a copy is required; any other error is real and surfaced.
	if linked, err := linkAdmitted(src, dst, admitted); err == nil || !isCrossDevice(err) {
		if !linked {
			return "", err
		}
		return RelocateHardlink, nil
	}
	if err := copyFile(src, dst, admitted); err != nil {
		return "", err
	}
	return RelocateCopy, nil
}

// linkAdmitted hardlinks src to dst through a short hidden staging name
// beside dst (see linkStagingPath).
// link(2) may follow a symlink leaf, and a swapped parent directory redirects
// it anyway, so the staged link reaches dst only once it is proven to name the
// admitted inode; a mismatch is removed from the staging name and never
// appears at dst. The final link refuses an existing dst, as before. A stale
// staging file from an interrupted attempt is this function's own and is
// replaced (CORE-0701).
func linkAdmitted(src, dst string, admitted *admittedFile) (bool, error) {
	tmp := linkStagingPath(dst)
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.Link(src, tmp); err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp) }()
	staged, err := os.Lstat(tmp)
	if err != nil {
		return false, err
	}
	if !sameAdmitted(admitted.identity(), staged) {
		return false, errSourceChanged
	}
	if err := os.Link(tmp, dst); err != nil {
		return false, err
	}
	return true, nil
}

// linkStagingPath names the hardlink staging file for dst: a dot-name, which
// the scanner skips, of fixed length, so a media filename already near the
// filesystem's name limit still stages. It is derived from dst, so a stale
// staging file from an interrupted attempt is found and replaced.
func linkStagingPath(dst string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(filepath.Base(dst)))
	return filepath.Join(filepath.Dir(dst), fmt.Sprintf(".link-%016x", h.Sum64()))
}

// openAdmitted opens src for reading without following a symlink leaf or
// blocking on a FIFO, and returns it only if it is the admitted regular file.
func openAdmitted(src string, admitted os.FileInfo) (*os.File, os.FileInfo, error) {
	if admitted == nil {
		return nil, nil, errSourceChanged
	}
	in, err := os.OpenFile(src, os.O_RDONLY|sourceOpenFlags, 0) //nolint:gosec // source admitted by importItem's rootGuard; the opened inode must match the admitted one (CORE-4900)
	if err != nil {
		if isNoFollowRefusal(err) {
			return nil, nil, errSourceChanged
		}
		return nil, nil, err
	}
	info, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return nil, nil, err
	}
	if !sameAdmitted(admitted, info) {
		_ = in.Close()
		return nil, nil, errSourceChanged
	}
	return in, info, nil
}

// copyFile streams src to a temp file beside dst, then renames into place, so
// the scanner never observes a half-written file (same-filesystem rename is
// atomic). The temp file is removed on any failure. The opened source must be
// the admitted inode (see relocateFile), or nothing is written.
func copyFile(src, dst string, admitted *admittedFile) (err error) {
	in, info, err := openAdmitted(src, admitted.identity())
	if err != nil {
		return err
	}
	defer in.Close()
	// Ensure the destination directory exists. relocateFile already creates it,
	// but copyFile must not depend on its single caller having done so.
	if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".partial"
	// A partial left by an interrupted copy is this function's own; start
	// it over rather than fail every retry on O_EXCL (CORE-0701).
	if err = os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()) //nolint:gosec // partial beside a destination the caller confined to the incoming directory
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, dst); err != nil {
		return err
	}
	return nil
}

// sameRegularContent reports whether dst is a regular file (not a symlink)
// holding exactly src's bytes: the finished copy of an earlier attempt.
func sameRegularContent(src string, srcInfo os.FileInfo, dst string, dstInfo os.FileInfo) (bool, error) {
	if !dstInfo.Mode().IsRegular() || !srcInfo.Mode().IsRegular() || dstInfo.Size() != srcInfo.Size() {
		return false, nil
	}
	a, _, err := openAdmitted(src, srcInfo)
	if errors.Is(err, errSourceChanged) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := os.Open(dst) // #nosec G304 -- dst is the relocation target under the Library incoming folder.
	if err != nil {
		return false, err
	}
	defer b.Close()
	if opened, err := b.Stat(); err != nil || !os.SameFile(opened, dstInfo) {
		return false, err
	}
	bufA := make([]byte, 64<<10)
	bufB := make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(a, bufA)
		m, errB := io.ReadFull(b, bufB)
		if n != m || !bytes.Equal(bufA[:n], bufB[:m]) {
			return false, nil
		}
		endA := errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)
		endB := errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)
		if errA != nil && !endA {
			return false, errA
		}
		if errB != nil && !endB {
			return false, errB
		}
		if endA || endB {
			return endA && endB, nil
		}
	}
}

// incomingDestination picks the Incoming Folder path for one member file.
// The plain <incoming>/<relPath> path is used unless another torrent's
// different bytes already hold it; then the file goes under a per-torrent
// <incoming>/<id>/<relPath>, so distinct torrents never collide and never
// overwrite. The choice is stable across retries: an existing per-torrent
// destination wins, and a plain path holding this payload is reused. admitted
// is the file the containment guard admitted for src; the content comparison
// reads src only if it is still that inode (CORE-4900).
func incomingDestination(incoming, id, relPath, src string, admitted *admittedFile) (string, error) {
	plain := filepath.Join(incoming, relPath)
	owned := filepath.Join(incoming, filepath.Base(filepath.Clean("/"+id)), relPath)
	if _, err := os.Lstat(owned); err == nil {
		return owned, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	dstInfo, err := os.Lstat(plain)
	if errors.Is(err, os.ErrNotExist) {
		return plain, nil
	}
	if err != nil {
		return "", err
	}
	if admitted == nil {
		return "", errSourceChanged
	}
	if os.SameFile(admitted.info, dstInfo) {
		return plain, nil
	}
	same, err := sameRegularContent(src, admitted.info, plain, dstInfo)
	if err != nil {
		return "", err
	}
	if same {
		return plain, nil
	}
	return owned, nil
}
