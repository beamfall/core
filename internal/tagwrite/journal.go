package tagwrite

import (
	"errors"
	"fmt"
	"os"
	"path"
)

// Journal compensates atomic replacements in reverse order without re-encoding
// media. The caller must call Finish even when a write or directory sync fails.
type Journal struct {
	entries []replacement
}

type replacement struct {
	root                *os.Root
	name, backup        string
	published, original os.FileInfo
}

// Remove stages deletion of a sidecar created by an earlier batch.
func (j *Journal) Remove(root *os.Root, name string) error {
	id, err := StatIdentity(root, name)
	if err != nil {
		return err
	}
	return j.replace(root, name, "", &id)
}

func (j *Journal) replace(root *os.Root, name, tmp string, expected *FileIdentity) error {
	dir, err := root.OpenRoot(path.Dir(name))
	if err != nil {
		return err
	}
	r := replacement{root: dir, name: path.Base(name)}
	defer func() {
		if dir != nil {
			_ = dir.Close()
		}
	}()
	if tmp != "" {
		tmp = path.Base(tmp)
		r.published, err = dir.Lstat(tmp)
		if err != nil {
			return err
		}
		if !r.published.Mode().IsRegular() {
			return ErrConcurrentModification
		}
	}
	if expected != nil {
		r.backup, err = randomTempName("tag-rollback")
		if err != nil {
			return err
		}
		// Fail before publication on volumes without hard links.
		if err := dir.Link(r.name, r.backup); err != nil {
			return err
		}
		r.original, err = dir.Lstat(r.backup)
		if err != nil || !r.original.Mode().IsRegular() || !fileIdentityMatches(*expected, fileIdentityFromInfo(r.original)) {
			return errors.Join(ErrConcurrentModification, err, dir.Remove(r.backup))
		}
		if tmp == "" {
			err = dir.Remove(r.name)
		} else {
			err = dir.Rename(tmp, r.name)
		}
		if err != nil {
			return errors.Join(err, dir.Remove(r.backup))
		}
	} else if err = dir.Link(tmp, r.name); err != nil {
		return err // never overwrite a concurrently created sidecar
	}
	j.entries = append(j.entries, r)
	dir = nil // owned by the journal, including on subsequent cleanup errors
	if expected == nil {
		return r.root.Remove(tmp)
	}
	return nil
}

func (r replacement) finish(committed bool) error {
	defer r.root.Close()
	if r.original != nil {
		info, err := r.root.Lstat(r.backup)
		if err != nil || !os.SameFile(info, r.original) {
			return errors.Join(ErrConcurrentModification, err)
		}
	}
	if !committed {
		if r.published == nil {
			if err := r.root.Link(r.backup, r.name); err != nil {
				return err
			}
		} else {
			info, err := r.root.Lstat(r.name)
			if err != nil || !os.SameFile(info, r.published) {
				return errors.Join(ErrConcurrentModification, err)
			}
			if r.original == nil {
				return r.root.Remove(r.name)
			}
			return r.root.Rename(r.backup, r.name)
		}
	}
	if r.original != nil {
		return r.root.Remove(r.backup)
	}
	return nil
}

// Finish restores the originals on failure or discards backups after commit.
func (j *Journal) Finish(committed bool) error {
	return j.finishFrom(0, committed)
}

// Len counts the replacements made so far.
func (j *Journal) Len() int { return len(j.entries) }

// RollbackTo restores the originals of all replacements after the first n.
func (j *Journal) RollbackTo(n int) error {
	return j.finishFrom(n, false)
}

func (j *Journal) finishFrom(n int, committed bool) error {
	var result error
	for i := len(j.entries) - 1; i >= n; i-- {
		r := j.entries[i]
		if err := r.finish(committed); err != nil {
			result = errors.Join(result, fmt.Errorf("finish tag replacement %s (backup %s): %w", r.name, r.backup, err))
		}
	}
	j.entries = j.entries[:min(n, len(j.entries))]
	return result
}
