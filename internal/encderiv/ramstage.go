package encderiv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrStageBudget is returned by RAMStage.Acquire when the staging a job might
// need does not fit the RAM budget. The caller falls back to its disk
// staging directory.
var ErrStageBudget = errors.New("encderiv: RAM staging budget exhausted")

// stageOverheadFloor and stageOverheadShift size a reservation above a job's
// MaxBytes: the staging file is that body encrypted, so it carries a header
// and a tag per chunk.
const (
	stageOverheadFloor = 1 << 20
	stageOverheadShift = 10 // 1/1024 of the body
)

// RAMStage is an opt-in, byte-bounded home for jobs' staging files on a
// RAM-backed directory (tmpfs), which spares the disk the write-once,
// read-twice churn of staging. Only what Job stages goes there, and that is
// ciphertext under the job's ephemeral key: no plaintext ever touches it, so
// ADR-0235 §4 holds as it does for a disk staging directory. The key lives
// only in the server's memory, so a crash that loses the tmpfs loses nothing
// a disk file could have recovered.
//
// The budget is reserved up front at the job's worst case (MaxBytes plus
// encryption overhead), so concurrent jobs cannot together fill the
// filesystem.
type RAMStage struct {
	root  string
	limit int64

	mu   sync.Mutex
	used int64
}

// NewRAMStage prepares root as a RAM staging area bounded to limit bytes. root
// must be an absolute path to a directory this user owns that is not a
// symlink; it is created, private, if absent. It is the caller's job to point
// it at tmpfs (a plain disk directory works but saves nothing).
func NewRAMStage(root string, limit int64) (*RAMStage, error) {
	switch {
	case root == "" || !filepath.IsAbs(root):
		return nil, errors.New("encderiv: RAM staging directory must be absolute")
	case limit <= 0:
		return nil, errors.New("encderiv: RAM staging needs a positive byte budget")
	}
	root = filepath.Clean(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("encderiv: RAM staging directory: %w", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, fmt.Errorf("encderiv: RAM staging directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("encderiv: RAM staging directory must be a real directory")
	}
	if uid, ok := ownerUID(info); ok && uid != os.Geteuid() {
		return nil, errors.New("encderiv: RAM staging directory is not owned by this user")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("encderiv: RAM staging directory is writable by others")
	}
	return &RAMStage{root: root, limit: limit}, nil
}

// Root is the directory the jobs' directories are made in.
func (r *RAMStage) Root() string { return r.root }

// Acquire reserves room for a job whose output is at most maxBytes and makes
// it a private directory to stage in. release removes the directory and its
// contents and returns the reservation; call it after the job's Result is
// closed. It returns ErrStageBudget when the reservation does not fit.
func (r *RAMStage) Acquire(maxBytes int64) (dir string, release func(), err error) {
	if maxBytes <= 0 {
		return "", nil, errors.New("encderiv: RAM staging needs a bounded job")
	}
	need := maxBytes + max(maxBytes>>stageOverheadShift, stageOverheadFloor)
	r.mu.Lock()
	if need > r.limit-r.used {
		r.mu.Unlock()
		return "", nil, ErrStageBudget
	}
	r.used += need
	r.mu.Unlock()
	dir, err = os.MkdirTemp(r.root, "job-")
	if err != nil {
		r.give(need)
		return "", nil, fmt.Errorf("encderiv: RAM staging job directory: %w", err)
	}
	var once sync.Once
	return dir, func() {
		once.Do(func() {
			_ = os.RemoveAll(dir)
			r.give(need)
		})
	}, nil
}

func (r *RAMStage) give(n int64) {
	r.mu.Lock()
	r.used -= n
	r.mu.Unlock()
}

// Sweep removes the job directories a crashed server left in the RAM
// directory (a tmpfs that survived the process). Call it at startup, before
// any job.
func (r *RAMStage) Sweep() error {
	entries, err := os.ReadDir(r.root)
	if err != nil {
		return fmt.Errorf("encderiv: sweep RAM staging: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "job-") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(r.root, entry.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("encderiv: sweep RAM staging: %w", err)
	}
	return nil
}
