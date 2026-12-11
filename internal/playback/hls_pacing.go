package playback

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// This file is the staged-output publisher of the encode-ahead pacing design
// (CORE-0022 split, L3a). An encoder generation writes only into its private
// stage directory. The server moves each committed fragment into a
// server-only verify directory, validates it from a checked file descriptor,
// and renames it into the public rung directory only when its segment number
// is within the demand limit at that moment. Encoder launch reaches it only
// with staged output switched on (hls_stage.go), which production leaves off.

// maxInitSegmentBytes caps the initialization segment the server copies out of
// a stage.
const maxInitSegmentBytes = 1 << 20

// Generation directory prefixes. None matches rungFileName, so none is served.
const (
	stageDirPrefix  = ".stage-"
	verifyDirPrefix = ".verify-"
	initDirPrefix   = ".init-"
	initTempPrefix  = ".init.mp4.tmp-"
)

var (
	// errStagedOutput marks encoder output the publisher refuses: a symlink,
	// FIFO or hard link, or a fragment whose boxes do not parse.
	errStagedOutput = errors.New("playback: invalid staged encoder output")
	// errInitOversized marks an initialization segment over maxInitSegmentBytes.
	errInitOversized = errors.New("playback: initialization segment exceeds 1 MiB")
)

// stageCommit is one entry of a generation's validated-commit set.
type stageCommit struct {
	// empty marks a fragment with no media. It is consumed privately and
	// never made public.
	empty bool
	// public marks a fragment the public rung directory now serves: renamed
	// there, or an existing valid entry kept in its place.
	public bool
}

// stagePublisher publishes one encoder generation's output into a rung
// directory. It is not safe for concurrent use: its encoderStage's watcher
// goroutine owns it until finish (hls_stage.go).
type stagePublisher struct {
	root    *os.Root // the public rung directory
	gen     int
	stage   string
	verify  string
	initDir string
	commits map[int]stageCommit
	// afterInitStat runs between the init size check and its read (tests).
	afterInitStat func()
}

// newStagePublisher creates generation gen's stage, verify and init
// directories under root. Stale directories from a crash must be purged first.
func newStagePublisher(root *os.Root, gen int) (*stagePublisher, error) {
	suffix := strconv.Itoa(gen)
	p := &stagePublisher{
		root:    root,
		gen:     gen,
		stage:   stageDirPrefix + suffix,
		verify:  verifyDirPrefix + suffix,
		initDir: initDirPrefix + suffix,
		commits: make(map[int]stageCommit),
	}
	for _, dir := range []string{p.stage, p.verify, p.initDir} {
		if err := root.Mkdir(dir, 0o700); err != nil {
			return nil, errors.Join(err, p.Close())
		}
	}
	return p, nil
}

// Close removes the generation's directories and any init temp file.
func (p *stagePublisher) Close() error {
	var errs []error
	for _, name := range []string{p.stage, p.verify, p.initDir, p.initTemp()} {
		errs = append(errs, p.root.RemoveAll(name))
	}
	return errors.Join(errs...)
}

// unpublishedBytes sums the sizes of every regular file under the stage and
// verify directories: the encoder's temp files and sidecars, committed
// fragments not yet moved, and verified fragments not yet public. Each call
// opens and closes its own directory handles, so none is held between polls.
// A file that vanishes mid-walk (renamed by the encoder or the publisher) is
// skipped; the next poll counts it under its new name.
func (p *stagePublisher) unpublishedBytes() (int64, error) {
	var total int64
	tree := p.root.FS()
	for _, dir := range []string{p.stage, p.verify} {
		err := fs.WalkDir(tree, dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			total += info.Size()
			return nil
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// removeUnpublished removes the stage and verify directories with everything
// in them. The init directory, and anything already public, stay.
func (p *stagePublisher) removeUnpublished() error {
	return errors.Join(p.root.RemoveAll(p.stage), p.root.RemoveAll(p.verify))
}

func (p *stagePublisher) initTemp() string { return initTempPrefix + strconv.Itoa(p.gen) }

// commit reports segment n's entry in the validated-commit set.
func (p *stagePublisher) commit(n int) (stageCommit, bool) {
	c, ok := p.commits[n]
	return c, ok
}

// Commit moves segment n from the stage into the verify directory, validates
// it, and records it in the validated-commit set. A fragment without media is
// consumed: removed and recorded, never published. A missing stage entry
// returns an fs.ErrNotExist error; a refused entry returns errStagedOutput.
func (p *stagePublisher) Commit(n int) (empty bool, err error) {
	if _, ok := p.commits[n]; ok {
		return false, fmt.Errorf("playback: segment %d already committed", n)
	}
	name := stagedSegmentName(n)
	candidate := path.Join(p.verify, name)
	if err := p.root.Rename(path.Join(p.stage, name), candidate); err != nil {
		return false, err
	}
	hasMedia, err := p.validateIn(p.verify, name)
	if err != nil {
		return false, errors.Join(fmt.Errorf("%w: %s: %w", errStagedOutput, name, err), p.root.RemoveAll(candidate))
	}
	if !hasMedia {
		if err := p.root.Remove(candidate); err != nil {
			return false, err
		}
	}
	p.commits[n] = stageCommit{empty: !hasMedia}
	return !hasMedia, nil
}

// Publish renames every retained playable commit into the public directory,
// lowest first, while its segment number is at most limit(). limit is read
// before each rename, so a limit that drops mid-call stops the next rename.
func (p *stagePublisher) Publish(limit func() int) error {
	pending := make([]int, 0, len(p.commits))
	for n, c := range p.commits {
		if !c.empty && !c.public {
			pending = append(pending, n)
		}
	}
	slices.Sort(pending)
	for _, n := range pending {
		if n > limit() {
			return nil
		}
		if err := p.publishOne(n); err != nil {
			return err
		}
		p.commits[n] = stageCommit{public: true}
	}
	return nil
}

// publishOne keeps a valid existing public entry and drops the candidate, or
// renames the candidate over a missing or invalid one.
func (p *stagePublisher) publishOne(n int) error {
	name := stagedSegmentName(n)
	candidate := path.Join(p.verify, name)
	if hasMedia, err := p.validateIn(".", name); err == nil && hasMedia {
		return p.root.Remove(candidate)
	}
	return p.root.Rename(candidate, name)
}

// validateIn opens dir/name with the checked open and parses its boxes.
func (p *stagePublisher) validateIn(dir, name string) (hasMedia bool, err error) {
	f, err := p.openChecked(dir, name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	return fragmentHasMedia(f, info.Size())
}

// openChecked opens dir/name relative to the root without following a final
// symlink (os.Root.OpenFile ignores O_NOFOLLOW) and without blocking on a
// FIFO. It accepts only a regular file with one link. A file unlinked between
// open and fstat reads as fs.ErrNotExist, so the caller can retry the name.
func (p *stagePublisher) openChecked(dir, name string) (*os.File, error) {
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		return nil, &os.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	d, err := p.root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	raw, err := d.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var openErr error
	if err := raw.Control(func(dirfd uintptr) {
		fd, openErr = unix.Openat(int(dirfd), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) // #nosec G115 -- a kernel file descriptor fits in an int
	}); err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: openErr}
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	switch {
	case err != nil:
	case uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG:
		err = fmt.Errorf("%w: %s is not a regular file", errStagedOutput, name)
	case st.Nlink == 0:
		err = &os.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	case st.Nlink != 1:
		err = fmt.Errorf("%w: %s has %d links", errStagedOutput, name, st.Nlink)
	default:
		err = unix.SetNonblock(fd, false)
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// CopyInit validates the stage's initialization segment, keeps a copy in the
// generation's init directory, and publishes it atomically.
func (p *stagePublisher) CopyInit() error {
	data, err := p.readInit(p.stage)
	if err != nil {
		return err
	}
	if err := p.writeAtomic(path.Join(p.initDir, initTempPrefix), path.Join(p.initDir, initSegmentName), data); err != nil {
		return err
	}
	return p.writeAtomic(p.initTemp(), initSegmentName, data)
}

// RestoreInit republishes init.mp4 from the generation's copy when the public
// entry is missing. It never touches the stage or the encoder.
func (p *stagePublisher) RestoreInit() error {
	if _, err := p.root.Lstat(initSegmentName); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := p.readInit(p.initDir)
	if err != nil {
		return err
	}
	return p.writeAtomic(p.initTemp(), initSegmentName, data)
}

// readInit reads dir/init.mp4 with the checked open. The size is rejected on
// fstat before any read, and the read stops one byte past the cap because the
// file can grow after fstat.
func (p *stagePublisher) readInit(dir string) ([]byte, error) {
	f, err := p.openChecked(dir, initSegmentName)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > maxInitSegmentBytes {
		return nil, errInitOversized
	}
	if p.afterInitStat != nil {
		p.afterInitStat()
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInitSegmentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInitSegmentBytes {
		return nil, errInitOversized
	}
	if _, err := fragmentHasMedia(bytes.NewReader(data), int64(len(data))); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errStagedOutput, initSegmentName, err)
	}
	return data, nil
}

// writeAtomic writes data to temp and renames it to name, so readers see the
// old bytes or the new ones, never a partial file.
func (p *stagePublisher) writeAtomic(temp, name string, data []byte) error {
	if err := p.root.Remove(temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := p.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		return errors.Join(err, p.root.Remove(temp))
	}
	if err := p.root.Rename(temp, name); err != nil {
		return errors.Join(err, p.root.Remove(temp))
	}
	return nil
}

// purgeStagedOutput removes every generation directory and init temp file a
// crashed run left under root. Public entries are untouched.
func purgeStagedOutput(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	if err = errors.Join(err, dir.Close()); err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		for _, prefix := range []string{stageDirPrefix, verifyDirPrefix, initDirPrefix, initTempPrefix} {
			if strings.HasPrefix(name, prefix) {
				errs = append(errs, root.RemoveAll(name))
				break
			}
		}
	}
	return errors.Join(errs...)
}

func stagedSegmentName(n int) string { return fmt.Sprintf("seg%05d.m4s", n) }

// fragmentHasMedia validates the whole top-level ISO-BMFF box sequence, then
// reports whether any mdat box has a payload. Unlike inspectMediaBoxes it does
// not stop at the first mdat, so trailing garbage is an error.
func fragmentHasMedia(r io.ReaderAt, size int64) (bool, error) {
	if size <= 0 {
		return false, io.ErrUnexpectedEOF
	}
	var hasMedia bool
	var header [16]byte
	for off := int64(0); off < size; {
		if size-off < 8 {
			return false, io.ErrUnexpectedEOF
		}
		if _, err := r.ReadAt(header[:8], off); err != nil {
			return false, err
		}
		boxSize := int64(binary.BigEndian.Uint32(header[:4]))
		headerSize := int64(8)
		switch boxSize {
		case 0: // box extends to end of file
			boxSize = size - off
		case 1: // 64-bit largesize follows the type
			if size-off < 16 {
				return false, io.ErrUnexpectedEOF
			}
			if _, err := r.ReadAt(header[8:16], off+8); err != nil {
				return false, err
			}
			large := binary.BigEndian.Uint64(header[8:16])
			// #nosec G115 -- size-off is positive (loop guard), so it fits in uint64.
			if large > uint64(size-off) {
				return false, io.ErrUnexpectedEOF
			}
			boxSize = int64(large) // #nosec G115 -- large <= size-off, an int64, so it fits.
			headerSize = 16
		}
		if boxSize < headerSize || boxSize > size-off {
			return false, errors.New("invalid MP4 box size")
		}
		if string(header[4:8]) == "mdat" && boxSize > headerSize {
			hasMedia = true
		}
		off += boxSize
	}
	return hasMedia, nil
}
