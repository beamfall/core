package scan

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var errScanNotRegular = errors.New("scan: not a regular file")

// approvedScanDirs tracks symlinked folders verified and approved by a scan
// walk (virtualPath -> resolved realDir) so downstream file opens can confine
// every path component via os.Root without rejecting approved external folders.
type approvedScanDirs struct {
	mu   sync.Mutex
	dirs map[string]string
}

func newApprovedScanDirs() *approvedScanDirs {
	return &approvedScanDirs{dirs: map[string]string{}}
}

func (a *approvedScanDirs) allow(virtualPath, realDir string) {
	if a == nil {
		return
	}
	v := filepath.Clean(virtualPath)
	r := filepath.Clean(realDir)
	a.mu.Lock()
	a.dirs[v] = r
	a.mu.Unlock()
}

func (a *approvedScanDirs) resolve(rootDir, path string) (openBase, rel string, ok bool) {
	cleanPath := filepath.Clean(path)
	if a != nil {
		var bestVirtual, bestReal string
		a.mu.Lock()
		for virtual, real := range a.dirs {
			if cleanPath == virtual || strings.HasPrefix(cleanPath, rootPrefix(virtual)) {
				if len(virtual) > len(bestVirtual) {
					bestVirtual, bestReal = virtual, real
				}
			}
		}
		a.mu.Unlock()
		if bestVirtual != "" {
			relPath, err := filepath.Rel(bestVirtual, cleanPath)
			if err == nil && relPath != ".." && !strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
				return bestReal, relPath, true
			}
			return "", "", false
		}
	}
	cleanRoot := filepath.Clean(rootDir)
	relPath, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		realRoot = cleanRoot
	}
	return realRoot, relPath, true
}

func openRegularInRoot(root *os.Root, rel string) (*os.File, error) {
	entry, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, errScanNotRegular
	}
	// Open nonblocking so a FIFO swapped in between Lstat and Open fails
	// immediately instead of stalling the scan worker; restore blocking mode
	// once the opened fd is verified regular.
	f, err := root.OpenFile(rel, scanFileOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		_ = f.Close()
		return nil, errScanNotRegular
	}
	if err := clearScanFileNonblock(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func openRegularScanFileInRoot(rootDir string, approved *approvedScanDirs, path string) (*os.File, error) {
	if rootDir == "" {
		return openRegularScanFile(path)
	}
	openBase, rel, ok := approved.resolve(rootDir, path)
	if !ok {
		return nil, errScanNotRegular
	}
	root, err := os.OpenRoot(openBase)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openRegularInRoot(root, rel)
}

func openRegularScanFileInRoots(roots []string, approved *approvedScanDirs, path string) (*os.File, error) {
	if len(roots) == 0 {
		return nil, errScanNotRegular
	}
	var lastErr error
	for _, rootDir := range roots {
		if rootDir == "" {
			continue
		}
		openBase, rel, ok := approved.resolve(rootDir, path)
		if !ok {
			continue
		}
		root, err := os.OpenRoot(openBase)
		if err != nil {
			lastErr = err
			continue
		}
		f, err := openRegularInRoot(root, rel)
		_ = root.Close()
		if err == nil {
			return f, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errScanNotRegular
}

// statScanFileInRoot stats a regular file that opens below the approved root.
func statScanFileInRoot(rootDir string, approved *approvedScanDirs, path string) (os.FileInfo, error) {
	f, err := openRegularScanFileInRoot(rootDir, approved, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func openRegularScanFile(path string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openRegularInRoot(root, filepath.Base(path))
}

// oshashChunkSize is the window the OpenSubtitles-style hash sums at each end
// of the file.
const oshashChunkSize = 64 * 1024

// OSHash computes the OpenSubtitles-style 64-bit content hash (ADR-0027 D2
// §7): file size plus the wrapping sum of the first and last 64KiB read as
// little-endian uint64 words, as a lowercase 16-hex string. Files smaller
// than the window sum their whole content twice (head and tail overlap); a
// trailing partial word is zero-padded. Pure file I/O — no FFmpeg.
func OSHash(path string) (string, error) {
	f, err := openRegularScanFile(path)
	if err != nil {
		return "", err
	}
	return osHashFile(f)
}

func osHashInRoot(rootDir string, approved *approvedScanDirs, path string) (string, error) {
	f, err := openRegularScanFileInRoot(rootDir, approved, path)
	if err != nil {
		return "", err
	}
	return osHashFile(f)
}

func osHashFile(f *os.File) (string, error) {
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	window := size
	if window > oshashChunkSize {
		window = oshashChunkSize
	}
	hash := uint64(size)
	head := make([]byte, window)
	if _, err := io.ReadFull(f, head); err != nil {
		return "", err
	}
	hash += wordSum(head)
	tail := make([]byte, window)
	if _, err := f.ReadAt(tail, size-window); err != nil && err != io.EOF {
		return "", err
	}
	hash += wordSum(tail)
	return fmt.Sprintf("%016x", hash), nil
}

// wordSum adds data's little-endian uint64 words with wrapping overflow,
// zero-padding a trailing partial word.
func wordSum(data []byte) uint64 {
	var sum uint64
	for len(data) >= 8 {
		sum += binary.LittleEndian.Uint64(data)
		data = data[8:]
	}
	if len(data) > 0 {
		var word [8]byte
		copy(word[:], data)
		sum += binary.LittleEndian.Uint64(word[:])
	}
	return sum
}
