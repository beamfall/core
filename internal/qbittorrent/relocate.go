package qbittorrent

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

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
func relocateFile(src, dst string) (RelocateMode, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if dstInfo, err := os.Lstat(dst); err == nil {
		srcInfo, srcErr := os.Stat(src)
		if srcErr != nil {
			return "", srcErr
		}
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
	if err := os.Link(src, dst); err == nil {
		return RelocateHardlink, nil
	} else if !isCrossDevice(err) {
		return "", err
	}
	if err := copyFile(src, dst); err != nil {
		return "", err
	}
	return RelocateCopy, nil
}

// copyFile streams src to a temp file beside dst, then renames into place, so
// the scanner never observes a half-written file (same-filesystem rename is
// atomic). The temp file is removed on any failure.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src) //nolint:gosec // source admitted by importItem's rootGuard to an approved download root; check-to-open race tracked in CORE-4900
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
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
	a, err := os.Open(src) // #nosec G304 -- src is the confined payload member being relocated.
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
// destination wins, and a plain path holding this payload is reused.
func incomingDestination(incoming, id, relPath, src string) (string, error) {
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
	srcInfo, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if os.SameFile(srcInfo, dstInfo) {
		return plain, nil
	}
	same, err := sameRegularContent(src, srcInfo, plain, dstInfo)
	if err != nil {
		return "", err
	}
	if same {
		return plain, nil
	}
	return owned, nil
}
